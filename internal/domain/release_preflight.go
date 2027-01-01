package domain

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"

	"go.yaml.in/yaml/v3"
)

// 联检使用提交树的清单，不能读取后来保存的工作区版本。
type CapabilityManifestSlice = CapabilityManifest

func ParseReleaseManifest(data []byte) (CapabilityManifestSlice, error) {
	// 兼容早期 events 位置，其余字段仍由 REQ-03-1 严格校验。
	var doc yaml.Node
	d := yaml.NewDecoder(bytes.NewReader(data))
	if d.Decode(&doc) != nil || len(doc.Content) != 1 || d.Decode(&yaml.Node{}) != io.EOF || doc.Content[0].Kind != yaml.MappingNode {
		return CapabilityManifest{}, errors.New("清单格式错误")
	}
	root := doc.Content[0]
	// 裸路径也要参与碰撞判定，不能在单份保存校验时先丢掉冲突证据。
	for i := 0; i < len(root.Content); i += 2 {
		n := root.Content[i+1]
		if root.Content[i].Value != "northSouth" || n.Kind != yaml.MappingNode {
			continue
		}
		found := false
		for j := 0; j < len(n.Content); j += 2 {
			if n.Content[j].Value == "prefix" {
				found = true
				if n.Content[j+1].Kind == yaml.ScalarNode && n.Content[j+1].Value == "" {
					n.Content[j+1] = &yaml.Node{Kind: yaml.ScalarNode, Value: "/"}
				}
			}
		}
		if !found {
			n.Content = append(n.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: "prefix"}, &yaml.Node{Kind: yaml.ScalarNode, Value: "/"})
		}
	}
	data, err := yaml.Marshal(root)
	if err != nil {
		return CapabilityManifest{}, err
	}
	for i := 0; i < len(root.Content); i += 2 {
		if root.Content[i].Value != "events" {
			continue
		}
		var p ManifestPubSub
		raw, err := yaml.Marshal(root.Content[i+1])
		if err != nil {
			return CapabilityManifest{}, err
		}
		dec := yaml.NewDecoder(bytes.NewReader(raw))
		dec.KnownFields(true)
		if dec.Decode(&p) != nil {
			return CapabilityManifest{}, errors.New("events 格式错误")
		}
		root.Content = append(root.Content[:i], root.Content[i+2:]...)
		raw, err = yaml.Marshal(root)
		if err != nil {
			return CapabilityManifest{}, err
		}
		m, err := parseManifest(raw)
		if err != nil {
			return m, err
		}
		if len(m.EastWest.Pubsub.Publishes)+len(m.EastWest.Pubsub.Subscribes) > 0 {
			return m, errors.New("重复声明 pubsub")
		}
		if p.Component == "" {
			p.Component = m.EastWest.Pubsub.Component
		}
		m.EastWest.Pubsub = p
		return m, nil
	}
	return parseManifest(data)
}

type PreflightCheckItem struct {
	Name      string   `json:"name"`
	Status    string   `json:"status"`
	Detail    string   `json:"detail"`
	Conflicts []string `json:"conflicts,omitempty"`
}
type ReleasePreflightReport struct {
	Passed      bool                 `json:"passed"`
	DeployOrder []string             `json:"deployOrder"`
	Checks      []PreflightCheckItem `json:"checks"`
}
type ReleaseCandidate struct {
	ID       string
	Manifest *CapabilityManifestSlice
	Gates    []Gate
}
type ReleasePreflightInput struct {
	Nodes      []BlueprintNode
	Edges      []BlueprintEdge
	Candidates []ReleaseCandidate
	Active     []CapabilityManifestSlice
}

func (c *PreflightCheckItem) block(status, msg string) {
	if c.Status == "pass" {
		c.Detail = ""
		c.Status = status
	}
	if status == "fail" {
		c.Status = status
	}
	if c.Detail != "" {
		c.Detail += "；"
	}
	c.Detail += msg
}

func EvaluateReleasePreflight(in ReleasePreflightInput) ReleasePreflightReport {
	checks := []PreflightCheckItem{
		{Name: "blueprint_topology", Status: "pass", Detail: "依赖完整，拓扑序已锁定"},
		{Name: "route_conflict", Status: "pass", Detail: "对外路由无冲突"},
		{Name: "dapr_topics", Status: "pass", Detail: "订阅均有发布方与死信主题"},
		{Name: "v_stage_gates", Status: "pass", Detail: "必选门禁、tag 和制品均已核对"},
	}
	topo, routes, topics, gates := &checks[0], &checks[1], &checks[2], &checks[3]
	ids := []string{}
	selected := map[string]bool{}
	available := map[string]bool{}
	for _, n := range in.Nodes {
		if !n.Archived {
			available[n.ID] = true
		}
	}
	ms := []CapabilityManifest{}
	if len(in.Candidates) == 0 {
		topo.block("fail", "未选择单元")
	}
	for _, u := range in.Candidates {
		if selected[u.ID] || !available[u.ID] {
			topo.block("fail", u.ID+" 重复、已归档或不属于项目")
		}
		selected[u.ID] = true
		ids = append(ids, u.ID)
		if len(u.Gates) == 0 {
			gates.block("unknown", u.ID+" 缺少门禁证据，判不了")
		}
		for _, g := range u.Gates {
			if g.Unknown {
				gates.block("unknown", u.ID+" "+g.Label+" 判不了 "+g.Detail)
			} else if !g.OK {
				gates.block("fail", u.ID+" "+g.Label+" "+g.Detail)
			}
		}
		if u.Manifest == nil {
			for _, c := range []*PreflightCheckItem{routes, topics} {
				c.block("unknown", u.ID+" 缺少有效 capability-manifest.yaml，判不了")
			}
			continue
		}
		m := *u.Manifest
		// 规范清单的 externalPath 已经带前缀。相对上游的路径按 proxy-rewrite 反推入口。
		n := &m.NorthSouth
		n.Routes = append([]ManifestRoute(nil), n.Routes...)
		for i, r := range n.Routes {
			prefix := strings.TrimSuffix(n.Prefix, "/")
			if prefix != "" && !strings.HasPrefix(r.ExternalPath, prefix+"/") && r.ExternalPath != prefix {
				p := r.ExternalPath
				if rw := n.Rewrite; rw != nil && rw.StripPrefix {
					p = strings.TrimPrefix(p, strings.TrimSuffix(rw.UpstreamPrefix, "/")+"/")
				}
				n.Routes[i].ExternalPath = path.Join(prefix, p)
			}
		}
		ms = append(ms, m)
	}
	plan := PlanBlueprintRelease(in.Nodes, in.Edges, ids)
	for _, b := range plan.Blockers {
		topo.block("fail", b.Text)
	}
	if !plan.Known {
		plan.Order = ids
		for _, e := range in.Edges {
			if selected[e.From] {
				topo.block("fail", e.From+" 依赖未登记单元 "+e.To)
			}
		}
	}
	for _, e := range DetectManifestConflicts(ms).Errors {
		if e.Code == "ROUTE_COLLISION" {
			routes.block("fail", e.UnitID+" "+e.Message)
			routes.Conflicts = append(routes.Conflicts, e.Message)
		}
	}
	type key struct{ component, topic string }
	pubs := map[key]bool{}
	for _, group := range [][]CapabilityManifest{ms, in.Active} {
		for _, m := range group {
			p := m.EastWest.Pubsub
			for _, v := range p.Publishes {
				if strings.TrimSpace(v.Topic) != "" {
					pubs[key{p.Component, v.Topic}] = true
				}
			}
		}
	}
	for _, m := range ms {
		p := m.EastWest.Pubsub
		for _, s := range p.Subscribes {
			label := fmt.Sprintf("%s 订阅 %s", m.Metadata.ID, s.Topic)
			if !pubs[key{p.Component, s.Topic}] && topics.Status != "unknown" {
				topics.block("fail", label+" 没有发布方")
			}
			if strings.TrimSpace(s.DeadLetterTopic) == "" {
				topics.block("fail", label+" 缺少 deadLetterTopic")
			}
		}
	}
	out := ReleasePreflightReport{Passed: true, DeployOrder: plan.Order, Checks: checks}
	for _, c := range checks {
		if c.Status != "pass" {
			out.Passed = false
		}
	}
	return out
}
