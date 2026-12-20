package domain

import "strings"

// ADUnitProjectContext 是单元级 PBC AD 页面（GET /api/artifacts/ad-design）需要的
// 项目级上下游上下文（Gitee #IL4IG5）。
//
// 为什么单独给一份：PBC 面板原本只读本单元契约，出站依赖（ADContract.Dependencies
// 指向别的单元）、北向 actor 名称、订阅事件的跨单元生产者都在本项目其它单元里。
// 这里不重写规则，只把 BuildADProjectOverview 已经解析出的项目结论按当前单元过滤，
// 页面就能按「调用方 → 提供方」同时看到入站与出站，且不把本地缺失误当成项目无数据。
type ADUnitProjectContext struct {
	Project       string                   `json:"project,omitempty"`
	Unit          string                   `json:"unit"`
	PBCKeys       map[string]string        `json:"pbcKeys"`
	ActorNames    map[string]string        `json:"actorNames"`
	InboundAPIs   []ADOverviewDependency   `json:"inboundApis"`
	OutboundAPIs  []ADOverviewDependency   `json:"outboundApis"`
	Subscriptions []ADOverviewSubscription `json:"subscriptions"`
	EventFlows    []ADOverviewEventFlow    `json:"eventFlows"`
	Diagnostics   []ADOverviewDiagnostic   `json:"diagnostics"`
	// ProjectTables 是项目内全部 PBC 的表投影：PBC 下钻据此把跨 PBC / 跨域关系标成逻辑引用，
	// 不在单域视图里猜一个跨库外键。
	ProjectTables []ADTable `json:"projectTables,omitempty"`
}

// BuildADUnitProjectContext 从项目整体 AD 视图里取出与某个交付单元有关的上下游关系。
// 纯函数；未解析的 ID 不补造，按诊断原样带给页面。
func BuildADUnitProjectContext(ov ADProjectOverview, unit string) ADUnitProjectContext {
	unit = strings.TrimSpace(unit)
	out := ADUnitProjectContext{
		Unit:          unit,
		PBCKeys:       map[string]string{},
		ActorNames:    map[string]string{},
		InboundAPIs:   []ADOverviewDependency{},
		OutboundAPIs:  []ADOverviewDependency{},
		Subscriptions: []ADOverviewSubscription{},
		EventFlows:    []ADOverviewEventFlow{},
		Diagnostics:   []ADOverviewDiagnostic{},
	}
	keys := map[string]bool{}
	for _, p := range ov.PBCs {
		for _, t := range p.Tables {
			copied := t
			if copied.PBCID == "" {
				copied.PBCID = p.ID
			}
			out.ProjectTables = append(out.ProjectTables, copied)
		}
		if strings.TrimSpace(p.Unit) != unit {
			continue
		}
		keys[p.Key] = true
		if id := strings.TrimSpace(p.ID); id != "" {
			out.PBCKeys[id] = p.Key
		}
	}
	for id, name := range ov.ActorNames {
		out.ActorNames[id] = name
	}
	for _, d := range ov.Dependencies {
		if d.Kind != "api" {
			continue
		}
		fromIn, toIn := keys[d.FromKey], keys[d.ToKey]
		switch {
		case toIn && !fromIn:
			out.InboundAPIs = append(out.InboundAPIs, d)
		case fromIn && !toIn:
			out.OutboundAPIs = append(out.OutboundAPIs, d)
		}
	}
	for _, sub := range ov.EventSubscriptions {
		if keys[sub.ConsumerKey] ||
			(sub.ConsumerKey == "" && (strings.TrimSpace(sub.SourceUnit) == unit || strings.TrimSpace(sub.Unit) == unit)) {
			out.Subscriptions = append(out.Subscriptions, sub)
		}
	}
	for _, f := range ov.EventFlows {
		if keys[f.ProducerKey] || keys[f.ConsumerKey] {
			out.EventFlows = append(out.EventFlows, f)
		}
	}
	for _, d := range ov.Diagnostics {
		if strings.TrimSpace(d.Unit) == unit || keys[d.FromKey] || keys[d.ToKey] {
			out.Diagnostics = append(out.Diagnostics, d)
		}
	}
	return out
}
