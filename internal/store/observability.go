package store

import (
	"encoding/json"
	"github.com/zhangkun/i3-composer/internal/domain"
)

const (
	FactObservabilityDiscoverySynced = "observability.discovery.synced"
	FactObservabilityDashboardSynced = "observability.dashboard.synced"
	ObservabilityLog                 = "observability"
	FactObservabilityProfileSaved    = "observability.profile.saved"
	FactObservabilityProfileDisabled = "observability.profile.disabled"
	FactObservabilityProfileTested   = "observability.profile.tested"
)

// 探测事实保留历史证据，不改变配置。停用保留环境行便于审计。
func ProjectObservability(facts []Fact) map[string]map[string]domain.ObservabilityProfile {
	out := map[string]map[string]domain.ObservabilityProfile{}
	for _, f := range facts {
		if f.Type != FactObservabilityProfileSaved && f.Type != FactObservabilityProfileDisabled {
			continue
		}
		var p domain.ObservabilityProfile
		if json.Unmarshal(f.Payload, &p) != nil || p.Proj == "" || p.Env == "" {
			continue
		}
		if f.Type == FactObservabilityProfileDisabled {
			p.Mode = domain.ObsModeDisabled
		}
		if out[p.Proj] == nil {
			out[p.Proj] = map[string]domain.ObservabilityProfile{}
		}
		out[p.Proj][p.Env] = p
	}
	return out
}

// 只投影最新回执，独立于配置重放，兼容无回执的历史账本。
type ObservabilityView struct {
	Discovery json.RawMessage `json:"discovery,omitempty"`
	Dashboard json.RawMessage `json:"dashboard,omitempty"`
}

func ObservabilityReceipts(facts []Fact, proj, env string) (v ObservabilityView) {
	for _, f := range facts {
		if f.Type != FactObservabilityDiscoverySynced && f.Type != FactObservabilityDashboardSynced {
			continue
		}
		var key struct{ Proj, Env string }
		if json.Unmarshal(f.Payload, &key) != nil || key.Proj != proj || key.Env != env {
			continue
		}
		if f.Type == FactObservabilityDiscoverySynced {
			v.Discovery = f.Payload
		} else {
			v.Dashboard = f.Payload
		}
	}
	return
}
