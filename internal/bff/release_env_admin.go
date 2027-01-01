package bff

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/zhangkun/i3-composer/internal/deployer"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/gitcred"
	"github.com/zhangkun/i3-composer/internal/store"
)

const releaseConfigLog = "release-environments"

type releaseTargets struct {
	*store.ReleaseEnvConfigsView
	names []string
}

func (s *Server) resolveProjectReleaseEnvs(ctx context.Context, project string) (releaseTargets, error) {
	facts, err := s.sharedLog().Load(ctx, releaseConfigLog)
	if err != nil {
		return releaseTargets{}, err
	}
	v, err := store.ProjectReleaseEnvConfigs(facts, project)
	if err != nil {
		return releaseTargets{}, err
	}
	t := releaseTargets{v, []string{}}
	if len(v.Envs) == 0 {
		t.names = ReleaseEnvs
	}
	for _, e := range v.Envs {
		if !e.Disabled {
			t.names = append(t.names, e.Name)
		}
	}
	return t, nil
}

func (t releaseTargets) lookup(name string) (store.ReleaseEnvConfig, bool) {
	if len(t.Envs) == 0 {
		return store.ReleaseEnvConfig{Name: name}, validReleaseEnv(name)
	}
	for _, e := range t.Envs {
		if e.Name == name {
			return e, !e.Disabled
		}
	}
	return store.ReleaseEnvConfig{}, false
}

func (t releaseTargets) rank(name string) (int, bool) {
	i := slices.Index(t.names, name)
	return i, i >= 0
}

// 一次请求固定同一份目标，避免门禁后换用新配置或另一环境的凭据。
type releaseTargetKey struct{}

func withReleaseTarget(r *http.Request, e store.ReleaseEnvConfig) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), releaseTargetKey{}, e))
}

func releaseTarget(ctx context.Context) store.ReleaseEnvConfig {
	e, _ := ctx.Value(releaseTargetKey{}).(store.ReleaseEnvConfig)
	return e
}

type targetSecrets struct {
	Kubeconfig    string `json:"kubeconfig,omitempty"`
	SSHPrivateKey string `json:"sshPrivateKey,omitempty"`
	SSHKnownHosts string `json:"sshKnownHosts,omitempty"`
	RegistryAuth  struct {
		Username string `json:"username,omitempty"`
		Token    string `json:"token,omitempty"`
	} `json:"registryAuth,omitempty"`
	APISIXAdminKey string `json:"apisixAdminKey,omitempty"`
	DBAdminDSN     string `json:"dbAdminDSN,omitempty"`
}

var errTargetSecret = fmt.Errorf("%w：目标凭据不可用", errBadRequest)

func (s *Server) targetCredentials(ctx context.Context, e store.ReleaseEnvConfig) (targetSecrets, error) {
	var x targetSecrets
	if e.CredentialID == "" {
		return x, nil
	}
	cs, err := s.gitCredentialStore()
	if err != nil {
		return x, errTargetSecret
	}
	rec, err := cs.Load(ctx, e.CredentialID)
	if err != nil || rec.Provider != gitcred.ProviderReleaseTarget || json.Unmarshal([]byte(rec.Token), &x) != nil {
		return targetSecrets{}, errTargetSecret
	}
	return x, nil
}

var targetLabel = regexp.MustCompile("^[a-z0-9]([a-z0-9-]{0,48}[a-z0-9])?$")
var targetHost = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9.-]*(:[0-9]{1,5})?$")
var sshAddress = regexp.MustCompile("^([a-zA-Z0-9_][a-zA-Z0-9_-]*@)?[a-zA-Z0-9][a-zA-Z0-9.-]*(:[0-9]{1,5})?$")

func registryOrigin(raw string) string {
	if !strings.Contains(raw, "://") {
		return "https://" + raw
	}
	return strings.TrimRight(raw, "/")
}

func validTarget(e store.ReleaseEnvConfig) bool {
	if !targetLabel.MatchString(e.ID) || e.Name == "" || strings.TrimSpace(e.Name) != e.Name || len(e.Name) > 128 || strings.ContainsAny(e.Name, "/\\\r\n\x00") || !slices.Contains([]string{"dev", "sit", "uat", "staging", "prod"}, e.Tier) || !slices.Contains([]string{"local", "helm", "compose", "ssh"}, e.DeployMode) {
		return false
	}
	if e.Namespace != "" && !targetLabel.MatchString(e.Namespace) || e.Registry.Namespace != "" && !targetLabel.MatchString(e.Registry.Namespace) {
		return false
	}
	origins := []string{e.PublicDomain, e.InternalBaseURL, e.Gateway.AdminURL}
	if e.Registry.URL != "" {
		origins = append(origins, registryOrigin(e.Registry.URL))
	}
	if e.Gateway.Provider != "" && e.PublicDomain == "" && e.InternalBaseURL == "" {
		return false
	}
	if e.Gateway.Provider != "" && e.Gateway.Provider != "apisix" || (e.Gateway.Provider == "") != (e.Gateway.AdminURL == "") || e.Gateway.PortalHost != "" && !targetHost.MatchString(e.Gateway.PortalHost) {
		return false
	}
	if e.Endpoint != "" {
		if e.DeployMode == "ssh" || e.DeployMode == "compose" {
			if !sshAddress.MatchString(strings.TrimPrefix(e.Endpoint, "ssh://")) {
				return false
			}
		} else {
			origins = append(origins, e.Endpoint)
		}
	}
	for _, raw := range origins {
		if raw != "" {
			u, err := url.Parse(raw)
			if err != nil || !releaseOriginOK(u) || u.ForceQuery || u.RawPath != "" {
				return false
			}
		}
	}
	for k, v := range e.MiddlewareBindings {
		if !slices.Contains([]string{"postgresHost", "mysqlHost", "redisAddr", "daprPubSubName", "network", "emqxBroker", "timescaleHost", "minioEndpoint"}, k) || !targetHost.MatchString(v) {
			return false
		}
	}
	return true
}

func decodeTarget(w http.ResponseWriter, r *http.Request, v any) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	d.DisallowUnknownFields()
	return d.Decode(v) == nil && d.Decode(new(any)) == io.EOF
}

func (s *Server) releaseEnvAdmin(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	ctx := r.Context()
	proj, id := r.PathValue("id"), r.PathValue("envID")
	read := r.Method == "GET"
	if c.requireSigned() != nil || !read && connectorConfigRole(c) != nil {
		return ErrForbidden
	}
	pv, err := s.loadProjects(ctx)
	if err != nil {
		return err
	}
	p, ok := pv.ProjectByID(proj)
	if !ok {
		return errNotFound
	}
	if err = checkProjectAccess(pv, proj, c, !read); err != nil {
		return err
	}
	if read && c.Role != RoleSA && c.Role != RolePA && p.Owner != string(c.Role) {
		ws, _ := pv.WorkspaceByID(p.Ws)
		if _, ok := ws.HumanMember(string(c.Role)); !ok {
			return ErrForbidden
		}
	}
	targets, err := s.resolveProjectReleaseEnvs(ctx, proj)
	if err != nil {
		return err
	}
	if read {
		writeJSON(w, 200, targets.ReleaseEnvConfigsView)
		return nil
	}
	var e store.ReleaseEnvConfig
	for _, row := range targets.Envs {
		if row.ID == id {
			e = row
		}
	}
	if id != "" && e.ID == "" {
		return errNotFound
	}
	kind, status := store.FactReleaseEnvSaved, 200
	switch {
	case r.Method == "DELETE":
		e.Disabled = true
		kind = store.FactReleaseEnvDisabled
	case strings.HasSuffix(r.Pattern, "/credentials"):
		var x targetSecrets
		if e.Disabled || !decodeTarget(w, r, &x) || x == (targetSecrets{}) {
			return errTargetSecret
		}
		cs, err := s.gitCredentialStore()
		if err != nil {
			return errTargetSecret
		}
		// 每次轮换写独立密文。账本 CAS 失败不会覆盖仍在使用的旧版本。
		data, _ := json.Marshal(x)
		e.CredentialID = "release-" + rand.Text()
		e.CredentialMask, err = cs.SaveReleaseTarget(ctx, e.CredentialID, data)
		if err != nil {
			return errTargetSecret
		}
	case strings.HasSuffix(r.Pattern, "/test"):
		if e.Disabled {
			return errBadRequest
		}
		x, err := s.targetCredentials(ctx, e)
		if err != nil {
			return err
		}
		writeJSON(w, 200, probeReleaseTarget(ctx, e, x))
		return nil
	default:
		var in store.ReleaseEnvConfig
		if !decodeTarget(w, r, &in) || in.CredentialID != "" || in.CredentialMask != "" || in.Disabled || in.ProjectID != "" && in.ProjectID != proj {
			return errBadRequest
		}
		if in.ID == "" {
			in.ID = id
		}
		if !validTarget(in) {
			return errBadRequest
		}
		if id == "" {
			status = 201
		} else {
			// 历史批次按名称定位，禁止重用生产名称降级授权。
			if in.ID != id || in.Name != e.Name || e.Production() && !in.Production() {
				return errBadRequest
			}
			if e.Endpoint == in.Endpoint && e.Registry == in.Registry && e.Gateway == in.Gateway && e.DeployMode == in.DeployMode && maps.Equal(e.MiddlewareBindings, in.MiddlewareBindings) {
				in.CredentialID, in.CredentialMask = e.CredentialID, e.CredentialMask
			}
		}
		for _, row := range targets.Envs {
			if row.ID != id && (row.ID == in.ID || row.Name == in.Name) {
				return errBadRequest
			}
		}
		in.ProjectID = proj
		e = in
	}
	if _, err = s.sharedLog().Append(ctx, releaseConfigLog, kind, string(c.Role), e, store.AppendCondition{AfterSeq: targets.Seq}); err != nil {
		return err
	}
	s.publish("releases", kind, map[string]any{"proj": proj, "id": e.ID})
	writeJSON(w, status, e)
	return nil
}

var targetHTTP = &http.Client{Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func targetRequest(ctx context.Context, method, address string, data io.Reader, x targetSecrets, admin bool) int {
	req, err := http.NewRequestWithContext(ctx, method, address, data)
	if err != nil {
		return 0
	}
	if admin {
		req.Header.Set("X-API-KEY", x.APISIXAdminKey)
	} else {
		req.SetBasicAuth(x.RegistryAuth.Username, x.RegistryAuth.Token)
	}
	if data != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := targetHTTP.Do(req)
	if err != nil {
		return 0
	}
	res.Body.Close()
	return res.StatusCode
}

type targetProbe struct {
	Target  string `json:"target"`
	Status  string `json:"status"`
	Latency int64  `json:"latencyMs"`
	Detail  string `json:"detail"`
}

func probeReleaseTarget(ctx context.Context, e store.ReleaseEnvConfig, x targetSecrets) any {
	probes := []targetProbe{}
	overall := "pass"
	check := func(name string, configured bool, fn func(context.Context) (bool, string)) {
		start := time.Now()
		p := targetProbe{Target: name, Status: "unknown", Detail: "缺少目标、凭据或探测工具"}
		if configured {
			c, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			ok, detail := fn(c)
			p.Detail = detail
			p.Status = "fail"
			if ok {
				p.Status = "pass"
			}
		}
		p.Latency = time.Since(start).Milliseconds()
		probes = append(probes, p)
		if p.Status == "fail" || overall == "pass" {
			overall = p.Status
		}
	}
	has := func(name string) bool { _, err := exec.LookPath(name); return err == nil }
	switch e.DeployMode {
	case "helm":
		check("k8s_helm", x.Kubeconfig != "" && has("helm") && has("kubectl"), func(c context.Context) (bool, string) {
			dir, err := os.MkdirTemp("", "probe-")
			if err != nil {
				return false, "临时配置失败"
			}
			defer os.RemoveAll(dir)
			cli, err := targetCLI(e, x, dir)
			if err != nil {
				return false, "配置不可用"
			}
			ns := e.Namespace
			if ns == "" {
				ns = "default"
			}
			for _, cmd := range []deployer.Command{{Name: "kubectl", Args: []string{"get", "namespace", ns}}, {Name: "helm", Args: []string{"list", "-n", ns}}} {
				if _, err = cli.Run(c, cmd); err != nil {
					return false, cmd.Name + " 访问失败"
				}
			}
			return true, "namespace " + ns + " reachable"
		})
	case "ssh", "compose":
		check("ssh", e.Endpoint != "" && x.SSHPrivateKey != "" && x.SSHKnownHosts != "", func(c context.Context) (bool, string) {
			dir, err := os.MkdirTemp("", "probe-")
			if err != nil {
				return false, "临时配置失败"
			}
			defer os.RemoveAll(dir)
			_, hosts, err := sshFiles(dir, x)
			if err != nil {
				return false, "配置不可用"
			}
			signer, err := ssh.ParsePrivateKey([]byte(x.SSHPrivateKey))
			if err != nil {
				return false, "SSH 私钥不可用"
			}
			verify, err := knownhosts.New(hosts)
			if err != nil {
				return false, "SSH 主机校验配置不可用"
			}
			u, err := url.Parse(sshURI(e))
			if err != nil {
				return false, "SSH 地址不可用"
			}
			port := u.Port()
			if port == "" {
				port = "22"
			}
			addr := net.JoinHostPort(u.Hostname(), port)
			conn, err := (&net.Dialer{}).DialContext(c, "tcp", addr)
			if err != nil {
				return false, "SSH 连接失败"
			}
			defer conn.Close()
			deadline, _ := c.Deadline()
			conn.SetDeadline(deadline)
			client, _, _, err := ssh.NewClientConn(conn, addr, &ssh.ClientConfig{User: u.User.Username(), Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)}, HostKeyCallback: verify})
			if err != nil {
				return false, "SSH 握手或认证失败"
			}
			client.Close()
			return true, "SSH authenticated"
		})
	}
	httpCheck := func(name, address string, configured, admin bool) {
		check(name, configured, func(c context.Context) (bool, string) {
			status := targetRequest(c, "GET", address, nil, x, admin)
			if status == 0 {
				return false, "连接失败"
			}
			return status >= 200 && status < 300, fmt.Sprintf("HTTP %d", status)
		})
	}
	if e.Registry.URL != "" {
		httpCheck("oci_registry", registryOrigin(e.Registry.URL)+"/v2/", x.RegistryAuth.Username != "" && x.RegistryAuth.Token != "", false)
	}
	if e.Gateway.AdminURL != "" {
		httpCheck("apisix_admin", strings.TrimRight(e.Gateway.AdminURL, "/")+"/apisix/admin/routes", x.APISIXAdminKey != "", true)
	}
	if len(probes) == 0 {
		overall = "unknown"
	}
	return map[string]any{"envId": e.ID, "overall": overall, "probes": probes}
}

func sshURI(e store.ReleaseEnvConfig) string {
	raw := strings.TrimPrefix(e.Endpoint, "ssh://")
	if !strings.Contains(raw, "@") {
		raw = "i3-sit-app@" + raw
	}
	return "ssh://" + raw
}

func sshFiles(dir string, x targetSecrets) (string, string, error) {
	key, hosts := filepath.Join(dir, "identity"), filepath.Join(dir, "known_hosts")
	if x.SSHPrivateKey == "" || x.SSHKnownHosts == "" || os.WriteFile(key, []byte(x.SSHPrivateKey), 0600) != nil || os.WriteFile(hosts, []byte(x.SSHKnownHosts), 0600) != nil {
		return "", "", errTargetSecret
	}
	return key, hosts, nil
}

// 仅注入本次命令的环境，不修改服务进程环境或把密码拼入命令行。
type releaseCLI struct {
	env                    []string
	endpoint, ssh, sshPath string
}

func (cli releaseCLI) Run(ctx context.Context, c deployer.Command) ([]byte, error) {
	if cli.endpoint != "" {
		switch c.Name {
		case "helm":
			c.Args = append(c.Args, "--kube-apiserver", cli.endpoint)
		case "kubectl":
			c.Args = append(c.Args, "--server", cli.endpoint)
		}
	}
	if cli.ssh != "" && c.Name == "curl" {
		// Compose 只把健康端口绑定在远端回环地址，必须在同一主机检查。
		for _, arg := range c.Args {
			if strings.ContainsAny(arg, "'\r\n") {
				return nil, errBadRequest
			}
		}
		c.Name = cli.sshPath
		c.Args = []string{cli.ssh, "curl '" + strings.Join(c.Args, "' '") + "'"}
	}
	cmd := exec.CommandContext(ctx, c.Name, c.Args...)
	cmd.Env = append(os.Environ(), cli.env...)
	cmd.Stdin = c.Stdin
	return cmd.Output()
}

func inlineKubeValues(value any) bool {
	switch v := value.(type) {
	case map[string]any:
		for k, child := range v {
			switch strings.ToLower(k) {
			case "exec", "auth-provider", "client-key", "client-certificate", "certificate-authority", "tokenfile", "proxy-url":
				return false
			}
			if !inlineKubeValues(child) {
				return false
			}
		}
	case []any:
		for _, child := range v {
			if !inlineKubeValues(child) {
				return false
			}
		}
	}
	return true
}

func targetCLI(e store.ReleaseEnvConfig, x targetSecrets, dir string) (releaseCLI, error) {
	var cli releaseCLI
	if e.DeployMode == "helm" {
		path := filepath.Join(dir, "kubeconfig")
		// 只接受内嵌证书和令牌，拒绝调用本机程序、引用服务端文件或代理。
		var doc map[string]any
		if yaml.Unmarshal([]byte(x.Kubeconfig), &doc) != nil || doc["kind"] != "Config" || !inlineKubeValues(doc) {
			return cli, errTargetSecret
		}
		normalized, err := json.Marshal(doc)
		if err != nil || os.WriteFile(path, normalized, 0600) != nil {
			return cli, errTargetSecret
		}
		cli.env = append(cli.env, "KUBECONFIG="+path)
		cli.endpoint = e.Endpoint
	}
	if e.DeployMode == "compose" && e.Endpoint != "" {
		key, hosts, err := sshFiles(dir, x)
		if err != nil {
			return cli, err
		}
		// Docker 的 SSH transport 调用 PATH 中的 ssh，限定本次调用的身份文件与主机指纹。
		script := "#!/bin/sh\nexec /usr/bin/ssh -F /dev/null -o BatchMode=yes -o StrictHostKeyChecking=yes -o IdentitiesOnly=yes -o UserKnownHostsFile=\"$I3_HOSTS\" -i \"$I3_KEY\" \"$@\"\n"
		if os.WriteFile(filepath.Join(dir, "ssh"), []byte(script), 0700) != nil {
			return cli, errTargetSecret
		}
		cli.sshPath = filepath.Join(dir, "ssh")
		cli.ssh = sshURI(e)
		cli.env = append(cli.env, "DOCKER_HOST="+cli.ssh, "DOCKER_CONTEXT=", "I3_HOSTS="+hosts, "I3_KEY="+key, "PATH="+dir+":"+os.Getenv("PATH"))
	}
	if x.DBAdminDSN != "" {
		u, err := url.Parse(x.DBAdminDSN)
		if err != nil || u.User == nil {
			return cli, errTargetSecret
		}
		password, ok := u.User.Password()
		if !ok {
			return cli, errTargetSecret
		}
		cli.env = append(cli.env, "FLYWAY_USER="+u.User.Username(), "FLYWAY_PASSWORD="+password, "PGUSER="+u.User.Username(), "PGPASSWORD="+password, "MYSQL_PWD="+password)
	}
	return cli, nil
}

type GatewaySyncReceipt = store.GatewaySyncReceipt
type PortalGatewayRules struct {
	Redirects  []domain.LegacyRedirectRule
	DeletedIDs []string
}
type GatewaySyncPort interface {
	SyncReleaseRoutes(context.Context, store.ReleaseEnvConfig, store.ReleaseBatch, map[string]domain.CapabilityManifest, PortalGatewayRules) (GatewaySyncReceipt, error)
}
type apisixAdmin struct{ secrets targetSecrets }

var errGatewaySync = errors.New("APISIX 路由未全部同步，未签发预览地址")

func (a apisixAdmin) SyncReleaseRoutes(ctx context.Context, e store.ReleaseEnvConfig, b store.ReleaseBatch, manifests map[string]domain.CapabilityManifest, rules PortalGatewayRules) (GatewaySyncReceipt, error) {
	out := GatewaySyncReceipt{UnitPublicURLs: map[string]string{}, UnitInternalURLs: map[string]string{}}
	if a.secrets.APISIXAdminKey == "" || e.Gateway.AdminURL == "" {
		return out, errGatewaySync
	}
	var hosts []string
	for _, raw := range []string{e.PublicDomain, e.InternalBaseURL} {
		if raw != "" {
			u, err := url.Parse(raw)
			if err != nil || !releaseOriginOK(u) {
				return out, errGatewaySync
			}
			if !slices.Contains(hosts, u.Hostname()) {
				hosts = append(hosts, u.Hostname())
			}
		}
	}
	if len(hosts) == 0 {
		return out, errGatewaySync
	}
	base := func(raw, path string) string {
		if raw == "" {
			return ""
		}
		return strings.TrimRight(raw, "/") + path
	}
	out.PublicPreviewURL = base(e.PublicDomain, "/")
	out.InternalPreviewURL = base(e.InternalBaseURL, "/")
	routeID := func(key string) string { return fmt.Sprintf("i3-%x", sha256.Sum256([]byte(b.Proj+"/"+e.ID+key)))[:35] }
	send := func(key string, route map[string]any) error {
		id := routeID(key)
		route["hosts"] = hosts
		body, _ := json.Marshal(route)
		code := targetRequest(ctx, "PUT", strings.TrimRight(e.Gateway.AdminURL, "/")+"/apisix/admin/routes/"+id, strings.NewReader(string(body)), a.secrets, true)
		if code < 200 || code >= 300 {
			return errGatewaySync
		}
		out.RouteIDs = append(out.RouteIDs, id)
		return nil
	}
	put := func(uri, node, pattern, rewrite string) error {
		headers := []string{"X-Tenant-Id", "X-User-Id", "X-User-Roles", "X-Org-Scope", "X-Project-Id", "X-Agent-Id", "X-Ginloop-Auth-Mode", "X-Trace-Id"}
		proxy := map[string]any{"headers": map[string]any{"remove": headers}}
		if pattern != "" {
			proxy["regex_uri"] = []string{pattern, rewrite}
		}
		return send(uri, map[string]any{"uri": uri, "plugins": map[string]any{"proxy-rewrite": proxy}, "upstream": map[string]any{"type": "roundrobin", "nodes": map[string]int{node: 1}}})
	}
	node := os.Getenv("I3_PORTAL_BFF_NODE")
	if node == "" {
		node = "i3-composer:8080"
	}
	if !targetHost.MatchString(node) || !strings.Contains(node, ":") {
		return out, errGatewaySync
	}
	routes, err := domain.ExportPortalRoutes(configuredPortalEnvironment(b.Proj, e), rules.Redirects, node)
	if err != nil {
		return out, errGatewaySync
	}
	seen := map[string]bool{}
	for _, u := range b.Units {
		slug := manifests[u.ID].Metadata.Slug
		if slug == "" {
			slug = u.ID
		}
		if !targetLabel.MatchString(slug) || seen[slug] {
			return GatewaySyncReceipt{}, errGatewaySync
		}
		seen[slug] = true
	}
	for _, u := range b.Units {
		m := manifests[u.ID]
		slug := m.Metadata.Slug
		if slug == "" {
			slug = u.ID
		}

		node := u.ID + ":8080"
		if e.DeployMode == "helm" {
			name := "ginloop-" + b.Proj + "-" + e.ID
			ns := e.Namespace
			if ns == "" {
				ns = name
			}
			node = name + "-" + u.ID + "." + ns + ".svc.cluster.local:8080"
		}
		path := "/app/" + slug + "/"
		api := "/api/v1/" + slug + "/"
		pattern, rewrite := "", ""
		if rw := m.NorthSouth.Rewrite; rw != nil && rw.StripPrefix {
			pattern = "^" + api + "(.*)$"
			rewrite = strings.TrimRight(rw.UpstreamPrefix, "/") + "/$1"
		}
		if put(api+"*", node, pattern, rewrite) != nil || put(path+"*", node, "^"+path+"(.*)$", "/$1") != nil {
			return GatewaySyncReceipt{}, errGatewaySync
		}
		if e.PublicDomain != "" {
			out.UnitPublicURLs[u.ID] = base(e.PublicDomain, path)
		}
		if e.InternalBaseURL != "" {
			out.UnitInternalURLs[u.ID] = base(e.InternalBaseURL, path)
		}
	}
	portal := e.Gateway.PortalHost
	if portal == "" {
		portal = "ginloop-portal:80"
	} else if !strings.Contains(portal, ":") {
		portal += ":80"
	}
	if err := put("/", portal, "", ""); err != nil {
		return GatewaySyncReceipt{}, err
	}
	for _, route := range routes {
		key := "/portal-manifest.json"
		if name, ok := route["name"].(string); ok {
			key = "/" + name
		}
		if err := send(key, route); err != nil {
			return GatewaySyncReceipt{}, err
		}
	}
	// 已删旧链不能留在网关。重复同步时未找到也表示已收敛。
	for _, id := range rules.DeletedIDs {
		code := targetRequest(ctx, "DELETE", strings.TrimRight(e.Gateway.AdminURL, "/")+"/apisix/admin/routes/"+routeID("/legacy-"+id), nil, a.secrets, true)
		if code != http.StatusNotFound && (code < 200 || code >= 300) {
			return GatewaySyncReceipt{}, errGatewaySync
		}
	}
	return out, nil
}

func (s *Server) syncGateway(ctx context.Context, e store.ReleaseEnvConfig, b store.ReleaseBatch, manifests map[string]domain.CapabilityManifest) error {
	if e.Gateway.Provider != "apisix" {
		return nil
	}
	port := s.GatewaySync
	if port == nil {
		x, err := s.targetCredentials(ctx, e)
		if err != nil {
			return err
		}
		port = apisixAdmin{x}
	}
	facts, err := s.sharedLog().Load(ctx, portalLedger(configuredPortalEnvironment(b.Proj, e)))
	if err != nil {
		return err
	}
	view, err := store.ProjectPortal(facts)
	if err != nil {
		return err
	}
	rules := PortalGatewayRules{Redirects: view.Redirects, DeletedIDs: view.DeletedIDs}
	receipt, err := port.SyncReleaseRoutes(ctx, e, b, manifests, rules)
	if err != nil || len(receipt.RouteIDs) == 0 {
		return errGatewaySync
	}
	_, err = s.sharedLog().AppendOp(ctx, releasesLog, "gateway/"+b.Proj+"/"+b.ID, store.FactReleaseGatewaySynced, b.By, store.ReleaseGatewaySynced{ID: b.ID, Proj: b.Proj, GatewaySyncReceipt: receipt})
	if err == nil {
		s.publish("releases", store.FactReleaseGatewaySynced, map[string]any{"proj": b.Proj, "id": b.ID})
	}
	return err
}
