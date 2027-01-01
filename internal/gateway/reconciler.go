// Package gateway 将项目清单编译为可按摘要恢复的 APISIX 配置。
package gateway

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
	"go.yaml.in/yaml/v3"
)

const (
	Compose                  = "compose-standalone"
	Kubernetes               = "k8s-crd"
	Stub                     = "passthrough-stub"
	Unknown    GatewayHealth = "unknown"
	Healthy    GatewayHealth = "healthy"
	Unhealthy  GatewayHealth = "unhealthy"
)

type GatewayHealth string
type Reconciler interface {
	Render(ReconcileSpec) (RenderedBundle, error)
	Apply(context.Context, RenderedBundle) (ApplyReceipt, error)
	Rollback(context.Context, string) (ApplyReceipt, error)
	Health(context.Context) GatewayHealth
}
type ReconcileSpec struct {
	ProjectID   string                      `json:"projectId"`
	Env         string                      `json:"env"`
	Mode        string                      `json:"mode"`
	Namespace   string                      `json:"namespace"`
	Host        string                      `json:"host"`
	AuthProfile string                      `json:"authProfile"`
	Manifests   []domain.CapabilityManifest `json:"manifests"`
	Upstreams   map[string]UpstreamTarget   `json:"upstreams"`
	// 仅可信装配方可切换测试身份，HTTP 输入不能设置。
	DevContextSwitchEnabled bool              `json:"-"`
	DevContext              map[string]string `json:"-"`
	KeycloakConfig          map[string]string `json:"-"`
}
type UpstreamTarget struct {
	Host string `json:"host"`
	Port int    `json:"port"`
}
type RenderedBundle struct {
	BundleDigest string                        `json:"bundleDigest"`
	Files        map[string]string             `json:"files"`
	Routes       []domain.ManifestRoute        `json:"routes"`
	Slugs        []string                      `json:"slugs"`
	Conflicts    domain.ManifestConflictReport `json:"conflicts"`
}
type ApplyReceipt struct {
	BundleDigest string `json:"bundleDigest"`
}
type object = map[string]any

var dns = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
var ident = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,62}$`)
var digestPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

func digest(data string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(data))) }
func validHost(host string) bool {
	for _, label := range strings.Split(host, ".") {
		if !dns.MatchString(label) {
			return false
		}
	}
	return len(host) <= 253
}

type unit struct {
	slug   string
	target UpstreamTarget
	routes []object
}

func render(s ReconcileSpec, mode string) (RenderedBundle, error) {
	report := domain.DetectManifestConflicts(s.Manifests)
	b := RenderedBundle{Conflicts: report}
	if len(report.Errors) > 0 || report.Unknown {
		return b, errors.New("清单冲突或为空")
	}
	if s.Mode != mode || !ident.MatchString(s.ProjectID) || !slices.Contains([]string{"SIT", "UAT", "预发", "生产"}, s.Env) || (s.Host != "" && s.Host != "*" && !validHost(s.Host)) || (mode == Kubernetes && !dns.MatchString(s.Namespace)) {
		return b, errors.New("网关目标参数无效")
	}
	auth, err := authPlugins(s)
	if err != nil {
		return b, err
	}
	ms := slices.Clone(s.Manifests)
	slices.SortFunc(ms, func(a, b domain.CapabilityManifest) int { return cmp.Compare(a.Metadata.Slug, b.Metadata.Slug) })
	var units []unit
	ids := map[string]bool{}
	services := map[string]bool{}
	for _, m := range ms {
		slug := m.Metadata.Slug
		t := s.Upstreams[slug]
		if t.Host == "" {
			t.Host = slug
		}
		if t.Port == 0 {
			t.Port = domain.NormalizeCapabilityManifest(m).Runtime.Port
		}
		if mode == Kubernetes {
			t.Host = strings.TrimSuffix(t.Host, "."+s.Namespace+".svc.cluster.local")
		}
		if !dns.MatchString(slug) || !validHost(t.Host) || t.Port < 1 || t.Port > 65535 || (mode == Kubernetes && (!dns.MatchString(t.Host) || services[t.Host])) {
			return b, errors.New("上游地址无效或服务重复")
		}
		services[t.Host] = true
		u := unit{slug: slug, target: t}
		n := m.NorthSouth
		rs := slices.Clone(n.Routes)
		slices.SortFunc(rs, func(a, b domain.ManifestRoute) int {
			return cmp.Or(cmp.Compare(a.ID, b.ID), cmp.Compare(a.ExternalPath, b.ExternalPath))
		})
		for _, r := range rs {
			id := slug + "-" + r.ID
			if !ident.MatchString(r.ID) || ids[id] || len(id) > 64 || !slices.Contains([]string{"GET", "POST", "PUT", "DELETE", "PATCH", "HEAD", "OPTIONS", "ALL"}, r.Method) {
				return b, errors.New("路由标识重复或路由参数无效")
			}
			ids[id] = true
			route, err := makeRoute(s, m, r, t)
			if err != nil {
				return b, err
			}
			u.routes = append(u.routes, route)
			b.Routes = append(b.Routes, r)
		}
		if len(rs) == 0 {
			return b, errors.New("单元没有北向路由")
		}
		units = append(units, u)
		b.Slugs = append(b.Slugs, slug)
	}
	name := "apisix.yaml"
	var data []byte
	if mode == Compose {
		data, err = yaml.Marshal(standalone(auth, units))
	} else {
		name = "apisix-crd.yaml"
		data, err = crds(s, auth, units)
	}
	if err != nil {
		return b, err
	}
	content := string(data) + "#END\n"
	b.Files = map[string]string{name: content}
	b.BundleDigest = digest(content)
	return b, nil
}

// APISIX 前缀匹配只作粗筛。参数只能占一段，保留后缀以区分 /{id}/accept 和 /{id}/visit。
func matchPath(path string) (string, string) {
	parts := strings.Split(path, "/")
	prefix := ""
	for i, p := range parts {
		if strings.HasPrefix(p, ":") || (strings.HasPrefix(p, "{") && strings.HasSuffix(p, "}")) {
			if prefix == "" {
				prefix = strings.Join(strings.Split(path, "/")[:i], "/") + "/*"
			}
			parts[i] = "[^/]+"
		} else if p == "*" {
			parts[i] = ".*"
		} else {
			parts[i] = regexp.QuoteMeta(p)
		}
	}
	if prefix == "" {
		return path, ""
	}
	return prefix, "^" + strings.Join(parts, "/") + "$"
}
func makeRoute(s ReconcileSpec, m domain.CapabilityManifest, r domain.ManifestRoute, t UpstreamTarget) (object, error) {
	n := m.NorthSouth
	prefix := n.Prefix
	if rw := n.Rewrite; rw != nil && rw.StripPrefix {
		prefix = strings.TrimSuffix(rw.UpstreamPrefix, "/")
		if !strings.HasPrefix(rw.UpstreamPrefix, "/") || strings.ContainsAny(prefix, "$\r\n") {
			return nil, errors.New("无效重写前缀")
		}
	}
	plugins := object{"proxy-rewrite": object{"regex_uri": []string{"^" + n.Prefix + "/(.*)$", prefix + "/$1"}}}
	if l := n.RateLimit; l != nil {
		if l.Count <= 0 || l.TimeWindowSec <= 0 {
			return nil, errors.New("无效限流策略")
		}
		plugins["limit-count"] = object{"count": l.Count, "time_window": l.TimeWindowSec, "rejected_code": 429, "key": "remote_addr", "policy": "local"}
	}
	sse := r.SSE || m.Runtime.Protocol == "sse"
	if sse {
		plugins["response-rewrite"] = object{"headers": object{"set": object{"X-Accel-Buffering": "no"}}}
	}
	path, pattern := matchPath(r.ExternalPath)
	match := object{"paths": []string{path}}
	if r.Method != "ALL" {
		match["methods"] = []string{r.Method}
	}
	if s.Host != "" && s.Host != "*" {
		match["hosts"] = []string{s.Host}
	}
	var route object
	if s.Mode == Compose {
		route = object{"id": m.Metadata.Slug + "-" + r.ID, "uris": match["paths"], "upstream_id": "up-" + m.Metadata.Slug, "plugin_config_id": profileID, "plugins": plugins}
		for _, k := range []string{"methods", "hosts"} {
			if match[k] != nil {
				route[k] = match[k]
			}
		}
		if pattern != "" {
			route["vars"] = [][]string{{"uri", "~~", pattern}}
		}
		if sse {
			route["timeout"] = object{"connect": 6, "send": 60, "read": 300}
		}
	} else {
		if pattern != "" {
			match["exprs"] = []object{{"subject": object{"scope": "Path", "name": "uri"}, "op": "RegexMatch", "value": pattern}}
		}
		route = object{"name": r.ID, "match": match, "plugin_config_name": profileID, "plugins": pluginList(plugins), "backends": []object{{"serviceName": t.Host, "servicePort": t.Port}}}
		if sse {
			route["timeout"] = object{"connect": "6s", "send": "60s", "read": "300s"}
		}
	}
	return route, nil
}
