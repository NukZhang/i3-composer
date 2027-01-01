package bff

import (
	"context"
	"crypto/hmac"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/deployer"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

const (
	pbcRuntimeSuffix = ".pbc.localhost"
	pbcRuntimeStart  = "/_i3/open"
	pbcRuntimeCookie = "i3_pbc_runtime"
	pbcHandoffAge    = time.Minute
	pbcBrowserAge    = 2 * time.Hour
)

// runtimeLabel 仅接受合法的单段 DNS 子域标签：
// - 新版确定性稳定运行域标识：u-<12位小写十六进制>
// - 历史随机运行域标识（向后兼容旧账本/旧进程）：26位小写 base32（rand.Text）
var runtimeLabel = regexp.MustCompile(`^(?:u-[0-9a-f]{12}|[a-z2-7]{26})$`)

// pbcDataBoundary 描述预览/发布运行环境的数据持久化与跨环境隔离边界，
// 随预览状态接口返回给前端显式呈现，避免用户误将验证环境与 SIT 数据混为一谈。
type pbcDataBoundary struct {
	DataScope             string `json:"dataScope"`
	EnvLabel              string `json:"envLabel"`
	StorageBackend        string `json:"storageBackend"`
	PreservesAcrossDeploy bool   `json:"preservesAcrossDeploy"`
	IsolatedFrom          string `json:"isolatedFrom"`
	StableOrigin          bool   `json:"stableOrigin"`
	Summary               string `json:"summary"`
}

func pbcEnvDataBoundary(env string) *pbcDataBoundary {
	if strings.EqualFold(strings.TrimSpace(env), "SIT") {
		return &pbcDataBoundary{
			DataScope:             "SIT",
			EnvLabel:              "SIT 环境（SIT）",
			StorageBackend:        "独立持久化数据卷 / 数据库（含发版滚动快照）",
			PreservesAcrossDeploy: true,
			IsolatedFrom:          "test",
			StableOrigin:          true,
			Summary:               "SIT 环境运行于独立持久化数据卷/数据库，升级自动保留历史数据并留存滚动快照，不共享本地验证环境数据。",
		}
	}
	return &pbcDataBoundary{
		DataScope:             "test",
		EnvLabel:              "验证环境（test）",
		StorageBackend:        "本机持久化目录（按单元与环境隔离）",
		PreservesAcrossDeploy: true,
		IsolatedFrom:          "SIT",
		StableOrigin:          true,
		Summary:               "同单元验证环境换版本自动保留本机持久化数据与浏览器会话，与 SIT 环境数据天然隔离。",
	}
}

type pbcAppView struct {
	PublicPreviewURL   string `json:"publicPreviewUrl,omitempty"`
	InternalPreviewURL string `json:"internalPreviewUrl,omitempty"`

	URL          string           `json:"url,omitempty"`
	StartURL     string           `json:"startUrl,omitempty"`
	StopURL      string           `json:"stopUrl,omitempty"`
	Reason       string           `json:"reason,omitempty"`
	Commit       string           `json:"commit,omitempty"`
	Digest       string           `json:"digest,omitempty"`
	RuntimeID    string           `json:"runtimeId,omitempty"`
	Origin       string           `json:"origin,omitempty"`
	StartedAt    string           `json:"startedAt,omitempty"`
	DataScope    string           `json:"dataScope,omitempty"`
	DataBoundary *pbcDataBoundary `json:"dataBoundary,omitempty"`
}

type pbcRuntimeAccess struct {
	Project   string
	Unit      string
	Batch     string
	Env       string
	Commit    string
	Digest    string
	RuntimeID string
	Host      string
	Use       string
	Until     int64
}

func isGenericPBC(unit store.Unit) bool {
	return unit.Kind == domain.KindPBC.String() && unit.Profile != domain.ProfileMaterialInbound
}

func gatewayPreview(b store.ReleaseBatch, id string) (string, string, string) {
	if b.Status != "active" || b.Remote == nil || b.Remote.GatewaySyncedAt == "" {
		return "", "", ""
	}
	pub, internal := b.Remote.UnitPublicURLs[id], b.Remote.UnitInternalURLs[id]
	link := pub
	if link == "" {
		link = internal
	}
	return pub, internal, link
}
func (s *Server) pbcTestView(r *http.Request, unit store.Unit, view *store.View) pbcAppView {
	boundary := pbcEnvDataBoundary("test")
	// 只展示与当前提交和制品完全相同的已发布入口，绝不通过本机代理转发远端请求。
	if len(view.Commits) > 0 && s.Log != nil {
		head := view.Commits[0]
		if releases, err := s.loadReleases(r.Context()); err == nil {
			for _, b := range releases.Batches {
				if b.Proj != unit.Proj {
					continue
				}
				pub, internal, link := gatewayPreview(b, unit.ID)
				if link != "" && slices.ContainsFunc(b.Units, func(u store.ReleaseUnit) bool {
					return u.ID == unit.ID && u.Commit == head.No && u.Digest == head.Digest
				}) {
					return pbcAppView{URL: link, PublicPreviewURL: pub, InternalPreviewURL: internal, DataScope: b.Env, Commit: head.No, Digest: head.Digest}
				}
			}
		}
	}
	head, reason := pbcTestBuild(view)
	if reason != "" {
		return pbcAppView{
			Reason:       reason,
			DataScope:    boundary.DataScope,
			DataBoundary: boundary,
		}
	}
	port, local := workbenchRuntimePort(r)
	if !local {
		return pbcAppView{
			Reason:       "当前工作台地址未接入独立业务预览域，请从本机地址访问",
			DataScope:    boundary.DataScope,
			DataBoundary: boundary,
		}
	}
	path := "/api/projects/" + url.PathEscape(unit.Proj) + "/units/" + url.PathEscape(unit.ID) + "/test"
	app := pbcAppView{
		Commit:       head.No,
		Digest:       head.Digest,
		DataScope:    boundary.DataScope,
		DataBoundary: boundary,
	}
	instance, reason := s.findPBCTestRuntime(unit.ID, view)
	if reason != "" {
		app.Reason = reason
		if s.Pipe != nil && s.Pipe.Dep != nil {
			app.StartURL = path + "/start?" + url.Values{"commit": {head.No}, "digest": {head.Digest}}.Encode()
			stableID := s.Pipe.Dep.RuntimeIDFor(unit.ID, "test")
			app.RuntimeID = stableID
			app.Origin = "http://" + stableID + pbcRuntimeSuffix + port
		}
		return app
	}
	app.RuntimeID = instance.RuntimeID
	app.StartedAt = instance.StartedAt
	if label := strings.ToLower(instance.RuntimeID); runtimeLabel.MatchString(label) {
		app.Origin = "http://" + label + pbcRuntimeSuffix + port
	}
	app.URL = path + "/open?" + url.Values{"commit": {instance.Commit}, "runtime": {instance.RuntimeID}}.Encode()
	if s.Pipe != nil && s.Pipe.Dep != nil {
		app.StopURL = path + "/stop?" + url.Values{"commit": {instance.Commit}, "runtime": {instance.RuntimeID}}.Encode()
	}
	return app
}

func pbcTestBuild(view *store.View) (domain.Commit, string) {
	if len(view.Commits) == 0 || view.CheckCommit != view.Commits[0].No || len(view.Checks) == 0 {
		return domain.Commit{}, "当前提交还没有对应的验收清单"
	}
	head := view.Commits[0]
	if head.Isolated {
		return domain.Commit{}, "此制品需要独立应用运行环境"
	}
	// 工作区里还有未提交的代码草稿时，HEAD 的测试、镜像和预览都不能冒充「当前代码」：
	// 人改过的源码还没进提交，拿旧产物去验就是在拿另一个版本回答这个问题（#IL0GEU）。
	// 文档草稿（PRD / AD / AT）不动代码树，不挡验证。
	if pending := domain.Drafts(view.Versions); codeDrafts(pending) {
		return domain.Commit{}, "有未提交草稿（" + draftList(pending) + "），先提交再验当前代码"
	}
	if head.Digest == "" || !view.Binaries[head.No] || view.Test == nil || view.Test.Commit != head.No ||
		view.Test.Total == 0 || view.Test.Pass != view.Test.Total || view.Test.Scope == "scaffold" {
		return domain.Commit{}, "待验提交尚无通过机器测试的业务构建"
	}
	return head, ""
}

// draftList 把待提交草稿列成「code 1.0.2」这样的短句，用在失效原因里。
func draftList(drafts []domain.Version) string {
	out := make([]string, 0, len(drafts))
	for _, d := range drafts {
		out = append(out, string(d.T)+" "+d.V)
	}
	return strings.Join(out, "、")
}

// codeDrafts 判断草稿里有没有代码：只有代码草稿会让旧测试、镜像和预览失去意义。
func codeDrafts(drafts []domain.Version) bool {
	return slices.ContainsFunc(drafts, func(d domain.Version) bool { return d.T == domain.Code })
}

func (s *Server) findPBCTestRuntime(unit string, view *store.View) (deployer.Instance, string) {
	head, reason := pbcTestBuild(view)
	if reason != "" {
		return deployer.Instance{}, reason
	}
	if s.Pipe == nil || s.Pipe.Dep == nil {
		return deployer.Instance{}, "当前提交的 test 运行实例未启动"
	}
	instance, ok := s.Pipe.Dep.Instance(unit, "test")
	if !ok || instance.Commit != head.No || instance.Digest != head.Digest || releaseHealthEndpoint(instance.URL) == "" {
		return deployer.Instance{}, "当前提交的 test 运行实例未启动、已停止或已替换"
	}
	if !instance.BrowserReady {
		return deployer.Instance{}, "test 实例未使用部署器分配的地址，业务入口不可用"
	}
	for _, d := range view.Deploys {
		// 旧部署事实没有进程标识，仍然用环境、版本及真实地址关联进程。
		if d.Env == "test" && d.Status == "success" && d.Commit == head.No && d.URL == instance.URL &&
			(d.RuntimeID == "" || d.RuntimeID == instance.RuntimeID) {
			return instance, ""
		}
	}
	return deployer.Instance{}, "当前提交还没有对应的 test 部署记录"
}

func (s *Server) registeredPBCRuntime(r *http.Request, project, id string) (store.Unit, error) {
	unit, err := s.registeredUnit(r.Context(), id)
	if err != nil {
		return store.Unit{}, err
	}
	if unit.Proj != project || !isGenericPBC(unit) {
		return store.Unit{}, fmt.Errorf("%w：该项目没有这个通用 PBC", errNotFound)
	}
	return unit, nil
}

func (s *Server) pbcRuntimeInstance(r *http.Request, access pbcRuntimeAccess) (deployer.Instance, error) {
	unit, err := s.registeredPBCRuntime(r, access.Project, access.Unit)
	if err != nil {
		return deployer.Instance{}, err
	}
	if access.Env == "test" && access.Batch == "" {
		view, err := s.load(r, unit.ID)
		if err != nil {
			return deployer.Instance{}, err
		}
		instance, reason := s.findPBCTestRuntime(unit.ID, view)
		if reason != "" {
			return deployer.Instance{}, fmt.Errorf("%w：%s", errNotFound, reason)
		}
		return instance, nil
	}
	if access.Env != "SIT" || access.Batch == "" {
		return deployer.Instance{}, fmt.Errorf("%w：应用环境", errNotFound)
	}
	releases, err := s.loadReleases(r.Context())
	if err != nil {
		return deployer.Instance{}, err
	}
	for _, batch := range releases.Batches {
		if batch.Proj == access.Project && batch.ID == access.Batch && batch.Env == access.Env {
			for _, candidate := range batch.Units {
				if candidate.ID == unit.ID && candidate.Status == "deployed" {
					if instance, _, ok := s.releaseUnitRuntime(batch, candidate); ok {
						if !instance.BrowserReady {
							return deployer.Instance{}, fmt.Errorf("%w：SIT 实例未使用部署器分配的地址，业务入口不可用", errNotFound)
						}
						return instance, nil
					}
				}
			}
			break
		}
	}
	return deployer.Instance{}, fmt.Errorf("%w：该 SIT 批次的业务进程未运行或已替换", errNotFound)
}

func (s *Server) startPBCTest(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.requireSigned(); err != nil {
		return err
	}
	if _, local := workbenchRuntimePort(r); !local {
		return fmt.Errorf("%w：请从本机工作台地址启动业务页面", errBadRequest)
	}
	if s.Pipe == nil || s.Pipe.Dep == nil {
		return fmt.Errorf("%w：执行侧未接入，无法启动测试实例", errBadRequest)
	}
	// 人工启动只为待验提交增加 test 进程，和工作流五步及环境发布互不替代。
	s.testRuntimeMu.Lock()
	defer s.testRuntimeMu.Unlock()

	unit, err := s.registeredPBCRuntime(r, r.PathValue("id"), r.PathValue("unitID"))
	if err != nil {
		return err
	}
	view, err := s.load(r, unit.ID)
	if err != nil {
		return err
	}
	head, reason := pbcTestBuild(view)
	if reason != "" {
		return fmt.Errorf("%w：%s", errBadRequest, reason)
	}
	if r.URL.Query().Get("commit") != head.No || r.URL.Query().Get("digest") != head.Digest {
		return fmt.Errorf("%w：待验提交已变化，请刷新后启动", store.ErrSnapshotChanged)
	}
	if _, reason := s.findPBCTestRuntime(unit.ID, view); reason == "" {
		writeJSON(w, http.StatusOK, s.pbcTestView(r, unit, view))
		return nil
	}
	const env = "test"
	out, err := s.Pipe.Deploy(r.Context(), unit.ID, env, head.No, head.Digest, true, head.Execution)
	if err != nil {
		return fmt.Errorf("启动 test 业务进程：%w", err)
	}
	deployed := store.Deploy{
		Commit: head.No, URL: out.URL, Env: env, By: string(c.Role), At: stampNow(),
		Status: "success", RuntimeID: out.RuntimeID,
	}
	// 新提交若在启动期间落账，旧进程不能冒充新验收件；只清理自己刚启动的实例（按 RuntimeID + 监听地址精确匹配）。
	if _, err := s.Log.Append(r.Context(), unit.ID, store.FactDeploySucceeded, string(c.Role), deployed,
		store.AppendCondition{AfterSeq: view.Seq}); err != nil {
		s.Pipe.Dep.StopInstance(unit.ID, env, out.RuntimeID, out.URL)
		return err
	}
	view.Deploys = append(view.Deploys, deployed)
	writeJSON(w, http.StatusCreated, s.pbcTestView(r, unit, view))
	return nil
}

// stopPBCTest 停止当前单元 test 预览进程并返回最新预览状态（#IL7LQF）。
func (s *Server) stopPBCTest(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.requireSigned(); err != nil {
		return err
	}
	if s.Pipe == nil || s.Pipe.Dep == nil {
		return fmt.Errorf("%w：执行侧未接入，无法停止测试实例", errBadRequest)
	}
	s.testRuntimeMu.Lock()
	defer s.testRuntimeMu.Unlock()

	unit, err := s.registeredPBCRuntime(r, r.PathValue("id"), r.PathValue("unitID"))
	if err != nil {
		return err
	}
	view, err := s.load(r, unit.ID)
	if err != nil {
		return err
	}
	runtimeID := strings.TrimSpace(r.URL.Query().Get("runtime"))
	if runtimeID != "" {
		s.Pipe.Dep.StopRuntime(unit.ID, "test", runtimeID)
	} else {
		s.Pipe.Dep.Stop(unit.ID, "test")
	}
	writeJSON(w, http.StatusOK, s.pbcTestView(r, unit, view))
	return nil
}

func (s *Server) openPBCTest(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.requireSigned(); err != nil {
		return err
	}
	access := pbcRuntimeAccess{Project: r.PathValue("id"), Unit: r.PathValue("unitID"), Env: "test"}
	instance, err := s.pbcRuntimeInstance(r, access)
	if err != nil {
		return err
	}
	if r.URL.Query().Get("commit") != instance.Commit || r.URL.Query().Get("runtime") != instance.RuntimeID {
		return fmt.Errorf("%w：请刷新后打开当前验收提交的业务页面", errNotFound)
	}
	return s.openPBCRuntime(w, r, access, instance)
}

func (s *Server) openPBCRelease(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.requireSigned(); err != nil {
		return err
	}
	access := pbcRuntimeAccess{
		Project: r.PathValue("id"), Unit: r.PathValue("unitID"), Batch: r.PathValue("batchID"), Env: "SIT",
	}
	instance, err := s.pbcRuntimeInstance(r, access)
	if err != nil {
		return err
	}
	return s.openPBCRuntime(w, r, access, instance)
}

func (s *Server) openPBCRuntime(w http.ResponseWriter, r *http.Request, access pbcRuntimeAccess, instance deployer.Instance) error {
	port, local := workbenchRuntimePort(r)
	label := strings.ToLower(instance.RuntimeID)
	if !local || !runtimeLabel.MatchString(label) {
		return fmt.Errorf("%w：请从本机工作台地址打开业务页面", errNotFound)
	}
	target, _ := url.Parse(instance.URL)
	if !runtimeHasPage(r.Context(), target) {
		return fmt.Errorf("%w：运行实例已启动，但未提供可打开的 HTML 首页", errNotFound)
	}
	// 工作台先用 HEAD 检查实际入口，失败时可在原页提示。只有导航才签发跳转凭证。
	boundary := pbcEnvDataBoundary(access.Env)
	w.Header().Set("X-I3-Data-Scope", boundary.DataScope)
	if r.Method == http.MethodHead {
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
	access.Commit, access.Digest, access.RuntimeID = instance.Commit, instance.Digest, instance.RuntimeID
	access.Host = label + pbcRuntimeSuffix + port
	entry := url.URL{Scheme: "http", Host: access.Host, Path: pbcRuntimeStart,
		RawQuery: url.Values{"ticket": {s.signPBCRuntime(access, "handoff", pbcHandoffAge)}}.Encode()}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	http.Redirect(w, r, entry.String(), http.StatusSeeOther)
	return nil
}

// 从请求保留宿主映射的端口，不能使用容器内固定 app-port 代替，也不接收请求给出的目标主机。
func workbenchRuntimePort(r *http.Request) (string, bool) {
	addr := (&url.URL{Host: r.Host})
	host := strings.ToLower(addr.Hostname())
	if r.TLS != nil || (host != "localhost" && !net.ParseIP(host).IsLoopback()) {
		return "", false
	}
	port := addr.Port()
	if port == "" {
		return "", true
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return "", false
	}
	if n == 80 {
		return "", true
	}
	return ":" + strconv.Itoa(n), true
}

func pbcRuntimeHost(host string) bool {
	host = strings.TrimSuffix(strings.ToLower((&url.URL{Host: host}).Hostname()), ".")
	return strings.HasSuffix(host, pbcRuntimeSuffix) || host == strings.TrimPrefix(pbcRuntimeSuffix, ".")
}

func (s *Server) signPBCRuntime(access pbcRuntimeAccess, purpose string, age time.Duration) string {
	access.Use, access.Until = purpose, time.Now().Add(age).Unix()
	data, _ := json.Marshal(access)
	body := base64.RawURLEncoding.EncodeToString(data)
	return body + "." + s.Sess.sign("pbc-runtime:"+body)
}

func (s *Server) readPBCRuntime(value, host, purpose string) (pbcRuntimeAccess, bool) {
	var access pbcRuntimeAccess
	body, signed, found := strings.Cut(value, ".")
	if !found || !hmac.Equal([]byte(signed), []byte(s.Sess.sign("pbc-runtime:"+body))) {
		return access, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(body)
	if err != nil || json.Unmarshal(raw, &access) != nil || access.Use != purpose ||
		time.Now().Unix() >= access.Until || access.Host != strings.ToLower(host) {
		return pbcRuntimeAccess{}, false
	}
	return access, true
}

func (s *Server) servePBCRuntime(w http.ResponseWriter, r *http.Request, _ reqCtx) error {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "same-origin")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; "+
		"img-src 'self' data: blob:; font-src 'self' data:; object-src 'none'; worker-src 'none'; "+
		"base-uri 'self'; form-action 'self'; frame-src 'none'; frame-ancestors 'none'")

	token, purpose := "", "browser"
	if r.URL.Path == pbcRuntimeStart && r.Method == http.MethodGet {
		token, purpose = r.URL.Query().Get("ticket"), "handoff"
	} else if cookie, err := r.Cookie(pbcRuntimeCookie); err == nil {
		token = cookie.Value
	}
	access, ok := s.readPBCRuntime(token, r.Host, purpose)
	if !ok {
		return ErrForbidden
	}
	if origin := r.Header.Get("Origin"); origin != "" && origin != "http://"+access.Host {
		return ErrForbidden
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Header.Get("Origin") == "" &&
		r.Header.Get("Sec-Fetch-Site") != "same-origin" {
		return ErrForbidden
	}
	instance, err := s.pbcRuntimeInstance(r, access)
	if err != nil {
		return err
	}
	if instance.RuntimeID != access.RuntimeID || instance.Commit != access.Commit || instance.Digest != access.Digest {
		return fmt.Errorf("%w：运行实例已替换，请从工作台重新打开", errNotFound)
	}
	w.Header().Set("X-I3-Data-Scope", pbcEnvDataBoundary(access.Env).DataScope)
	if purpose == "handoff" {
		http.SetCookie(w, &http.Cookie{Name: pbcRuntimeCookie, Value: s.signPBCRuntime(access, "browser", pbcBrowserAge),
			Path: "/", MaxAge: int(pbcBrowserAge.Seconds()), HttpOnly: true, SameSite: http.SameSiteLaxMode})
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return nil
	}
	target, _ := url.Parse(instance.URL)
	return forwardPBCRuntime(w, r, target)
}

// 工作台只访问部署器登记的 loopback 端口。禁用环境代理和自动跳转，避免地址或凭据跨运行环境。
var pbcRuntimeTransport = &http.Transport{
	DialContext:           (&net.Dialer{Timeout: 2 * time.Second}).DialContext,
	DisableKeepAlives:     true,
	ResponseHeaderTimeout: 10 * time.Second,
}

func runtimeHasPage(ctx context.Context, target *url.URL) bool {
	client := &http.Client{Transport: pbcRuntimeTransport, Timeout: 3 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 || req.URL.Scheme != target.Scheme || req.URL.Host != target.Host || req.URL.User != nil {
			return http.ErrUseLastResponse
		}
		return nil
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.ResolveReference(&url.URL{Path: "/"}).String(), nil)
	if err != nil {
		return false
	}
	req.Header.Set("Accept", "text/html")
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	mimeType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	return resp.StatusCode == http.StatusOK && (mimeType == "text/html" || mimeType == "application/xhtml+xml")
}

func forwardPBCRuntime(w http.ResponseWriter, r *http.Request, target *url.URL) error {
	upstream := *target
	upstream.Path, upstream.RawPath, upstream.RawQuery = r.URL.Path, r.URL.RawPath, r.URL.RawQuery
	req, err := http.NewRequestWithContext(r.Context(), r.Method, upstream.String(), r.Body)
	if err != nil {
		return err
	}
	req.ContentLength = r.ContentLength
	// 两端都用显式头部集合：工作台会话不传入应用，应用也不能在浏览器写工作台凭据。
	copyRuntimeHeaders(req.Header, r.Header, "Accept", "Accept-Language", "Content-Type", "Range")
	resp, err := pbcRuntimeTransport.RoundTrip(req)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "业务进程未响应"})
		return nil
	}
	defer resp.Body.Close()
	if location := resp.Header.Get("Location"); location != "" {
		moved, parseErr := upstream.Parse(location)
		if parseErr != nil || moved.Scheme != target.Scheme || moved.Host != target.Host || moved.User != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "业务进程请求跳转到运行域之外"})
			return nil
		}
		// 拒绝浏览器会解释成第二个域的双斜杠路径，再把内部端口换回隔离域。
		if strings.HasPrefix(moved.EscapedPath(), "//") || strings.Contains(moved.Path, "\\") {
			return fmt.Errorf("%w：非法业务跳转地址", errBadRequest)
		}
		moved.Scheme, moved.Host = "", ""
		w.Header().Set("Location", moved.String())
	}
	copyRuntimeHeaders(w.Header(), resp.Header, "Content-Type", "Content-Encoding", "Content-Disposition", "Accept-Ranges", "Content-Range")
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
	return nil
}

func copyRuntimeHeaders(dst, src http.Header, names ...string) {
	for _, name := range names {
		for _, value := range src.Values(name) {
			dst.Add(name, value)
		}
	}
}
