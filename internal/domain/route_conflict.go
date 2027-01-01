package domain

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

type ManifestConflict struct {
	Code    string `json:"code"`
	UnitID  string `json:"unitId"`
	Message string `json:"message"`
}

type ManifestConflictReport struct {
	Errors   []ManifestConflict `json:"errors"`
	Warnings []ManifestConflict `json:"warnings"`
	Unknown  bool               `json:"unknown,omitempty"`
}

func normalizedManifestPath(p string) string {
	parts := strings.Split(p, "/")
	for i, s := range parts {
		if strings.HasPrefix(s, ":") || (strings.HasPrefix(s, "{") && strings.HasSuffix(s, "}")) {
			parts[i] = "{*}"
		}
	}
	return strings.Join(parts, "/")
}

type manifestEndpoint struct{ unit, id, method, path string }

// 只有末尾的 * 吞掉剩余路径，参数占一段。精确路径保留与参数路由并存的能力。
func shadowsRoute(prefix, other string) bool {
	if !strings.HasSuffix(prefix, "*") {
		return false
	}
	for {
		a, rest, more := strings.Cut(prefix, "/")
		b, next, hasNext := strings.Cut(other, "/")
		if !more {
			return strings.HasPrefix(b, strings.TrimSuffix(a, "*")) || b == "{*}"
		}
		if !hasNext || (a != b && a != "{*}" && b != "{*}") {
			return false
		}
		prefix, other = rest, next
	}
}

func (n ManifestNorthSouth) allPublic() bool {
	return len(n.Routes) > 0 && !slices.ContainsFunc(n.Routes, func(r ManifestRoute) bool { return !r.Public })
}

func DetectManifestConflicts(manifests []CapabilityManifest) ManifestConflictReport {
	report := ManifestConflictReport{Errors: []ManifestConflict{}, Warnings: []ManifestConflict{}, Unknown: len(manifests) == 0}
	type subject struct{ component, topic string }
	published := map[subject]bool{}
	slugs, apps := map[string]int{}, map[string]int{}
	var routes []manifestEndpoint
	// 先聚合后判，避免读到订阅时发布者还未出现，也不改变调用方的切片。
	for _, m := range manifests {
		slugs[m.Metadata.Slug]++
		apps[m.Runtime.DaprAppID]++
		p := m.EastWest.Pubsub
		for _, pub := range p.Publishes {
			published[subject{p.Component, pub.Topic}] = true
		}
	}
	for _, m := range manifests {
		id, slug := m.Metadata.ID, m.Metadata.Slug
		fail := func(code, msg string) { report.Errors = append(report.Errors, ManifestConflict{code, id, msg}) }
		warn := func(code, msg string) { report.Warnings = append(report.Warnings, ManifestConflict{code, id, msg}) }
		if m.Metadata.AssetKind == "model" || m.Metadata.AssetKind == "llm" {
			fail("FORBIDDEN_MODEL_IN_BLUEPRINT", "模型仅作为底层资源")
		}
		if slugs[slug] > 1 {
			fail("DUPLICATE_SLUG", slug)
		}
		if apps[m.Runtime.DaprAppID] > 1 {
			fail("DUPLICATE_DAPR_APP_ID", m.Runtime.DaprAppID)
		}
		n := m.NorthSouth
		prefix := "/api/v1/" + slug
		if n.Prefix != prefix {
			fail("NAKED_ROUTE_PREFIX", "请设置 prefix 为 "+prefix+" 并使用 proxy-rewrite")
		}
		for _, r := range n.Routes {
			if !strings.HasPrefix(r.ExternalPath, prefix+"/") || !manifestPath(r.ExternalPath) {
				fail("NAKED_ROUTE_PREFIX", r.ID+" 请改用 "+prefix+"/"+strings.TrimPrefix(strings.TrimPrefix(r.ExternalPath, "/api/"), "/")+" 并使用 proxy-rewrite")
			}
			routes = append(routes, manifestEndpoint{id, r.ID, strings.ToUpper(r.Method), normalizedManifestPath(r.ExternalPath)})
		}
		if n.AuthProfile != manifestAuth && !(n.AuthProfile == "" && n.allPublic()) {
			fail("MISSING_AUTH_PROFILE", "非公开路由必须使用 "+manifestAuth)
		}
		p := m.EastWest.Pubsub
		for _, s := range p.Subscribes {
			if strings.TrimSpace(s.DeadLetterTopic) == "" {
				warn("PUBSUB_MISSING_DLQ", s.Topic)
			}
			if !s.IdempotencyRequired {
				warn("PUBSUB_MISSING_IDEMPOTENCY", s.Topic)
			}
			if !s.ExternalProducer && !published[subject{p.Component, s.Topic}] {
				warn("PUBSUB_ORPHAN_SUBSCRIBER", s.Topic)
			}
		}
	}
	slices.SortFunc(routes, func(a, b manifestEndpoint) int {
		return cmp.Or(cmp.Compare(a.path, b.path), cmp.Compare(a.method, b.method), cmp.Compare(a.unit, b.unit), cmp.Compare(a.id, b.id))
	})
	// 每条被遮蔽路由只报告首个冲突对象，避免重复清单造成平方级报告。
	for i, r := range routes {
		for _, prev := range routes[:i] {
			if r.method != prev.method && r.method != "ALL" && prev.method != "ALL" {
				continue
			}
			if r.path == prev.path || shadowsRoute(prev.path, r.path) || shadowsRoute(r.path, prev.path) {
				msg := fmt.Sprintf("%s %s %s 与 %s/%s %s %s 冲突", r.id, r.method, r.path, prev.unit, prev.id, prev.method, prev.path)
				report.Errors = append(report.Errors, ManifestConflict{"ROUTE_COLLISION", r.unit, msg})
				break
			}
		}
	}
	order := func(a, b ManifestConflict) int {
		return cmp.Or(cmp.Compare(a.Code, b.Code), cmp.Compare(a.UnitID, b.UnitID), cmp.Compare(a.Message, b.Message))
	}
	slices.SortFunc(report.Errors, order)
	slices.SortFunc(report.Warnings, order)
	return report
}
