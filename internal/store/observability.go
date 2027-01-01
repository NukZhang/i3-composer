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
		if f.Type == FactProjectDeleted {
			var p struct {
				ID string `json:"id"`
			}
			if json.Unmarshal(f.Payload, &p) == nil && p.ID != "" {
				delete(out, p.ID)
			}
			continue
		}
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
		if f.Type == FactProjectDeleted {
			var p struct {
				ID string `json:"id"`
			}
			if json.Unmarshal(f.Payload, &p) == nil && p.ID == proj {
				v = ObservabilityView{}
			}
			continue
		}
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

const (
	FactAlertRuleSaved        = "alert.rule.saved"
	FactAlertRuleDeleted      = "alert.rule.deleted"
	FactAlertChannelSaved     = "alert.channel.saved"
	FactAlertChannelDeleted   = "alert.channel.deleted"
	FactAlertEventTriggered   = "alert.event.triggered"
	FactAlertEventResolved    = "alert.event.resolved"
	FactAlertDeliveryRecorded = "alert.delivery.recorded"
)

type AlertRule struct {
	ID              string   `json:"id"`
	Proj            string   `json:"proj"`
	Env             string   `json:"env"`
	Name            string   `json:"name"`
	Severity        string   `json:"severity"`
	Source          string   `json:"source"`
	Expr            string   `json:"expr"`
	Op              string   `json:"op"`
	Threshold       float64  `json:"threshold"`
	ForSeconds      int      `json:"forSeconds"`
	CooldownMinutes int      `json:"cooldownMinutes"`
	ChannelIDs      []string `json:"channelIds"`
	Enabled         bool     `json:"enabled"`
	MutedUntil      string   `json:"mutedUntil,omitempty"`
}

type AlertChannel struct {
	ID             string `json:"id"`
	Proj           string `json:"proj"`
	Name           string `json:"name"`
	Provider       string `json:"provider"`
	CredentialID   string `json:"credentialId"`
	CredentialMask string `json:"credentialMask"`
	Enabled        bool   `json:"enabled"`
}

type AlertEvent struct {
	Proj      string   `json:"proj"`
	Env       string   `json:"env"`
	RuleID    string   `json:"ruleId"`
	Name      string   `json:"name"`
	Severity  string   `json:"severity"`
	State     string   `json:"state"`
	At        string   `json:"at"`
	ChannelID string   `json:"channelId,omitempty"`
	Type      string   `json:"type"`
	Delivered *bool    `json:"delivered,omitempty"`
	Value     *float64 `json:"value,omitempty"`
}

type AlertView struct {
	Rules    map[string]AlertRule
	Channels map[string]AlertChannel
	Active   map[string]AlertEvent
	History  []AlertEvent
	// 规则版本隔离删除重建或调整阈值之前的去抖计时。
	Revision map[string]int
}

// 与 ProjectObservability 共用事实流，保留旧调用方按项目、环境索引配置的契约。
func ProjectAlerts(facts []Fact) map[string]*AlertView {
	out := map[string]*AlertView{}
	for _, f := range facts {
		if f.Type == FactProjectDeleted {
			var p struct {
				ID string `json:"id"`
			}
			if json.Unmarshal(f.Payload, &p) == nil && p.ID != "" {
				delete(out, p.ID)
			}
			continue
		}
		// 同账本的发现、看板和配置回执不参与告警重放。
		switch f.Type {
		case FactAlertRuleSaved, FactAlertRuleDeleted, FactAlertChannelSaved, FactAlertChannelDeleted, FactAlertEventTriggered, FactAlertEventResolved, FactAlertDeliveryRecorded:
		default:
			continue
		}
		var e AlertEvent
		if json.Unmarshal(f.Payload, &e) != nil || e.Proj == "" {
			continue
		}
		v := out[e.Proj]
		if v == nil {
			v = &AlertView{Rules: map[string]AlertRule{}, Channels: map[string]AlertChannel{}, Active: map[string]AlertEvent{}, Revision: map[string]int{}}
			out[e.Proj] = v
		}
		switch f.Type {
		case FactAlertRuleSaved, FactAlertRuleDeleted:
			var r AlertRule
			if json.Unmarshal(f.Payload, &r) != nil || r.ID == "" {
				continue
			}
			v.Revision[r.ID] = f.Seq
			if f.Type == FactAlertRuleDeleted {
				delete(v.Rules, r.ID)
				delete(v.Active, r.ID)
			} else {
				v.Rules[r.ID] = r
			}
		case FactAlertChannelSaved, FactAlertChannelDeleted:
			var c AlertChannel
			if json.Unmarshal(f.Payload, &c) != nil || c.ID == "" {
				continue
			}
			if f.Type == FactAlertChannelDeleted {
				delete(v.Channels, c.ID)
			} else {
				v.Channels[c.ID] = c
			}
		case FactAlertEventTriggered, FactAlertEventResolved, FactAlertDeliveryRecorded:
			e.Type = f.Type
			if f.Type == FactAlertEventTriggered {
				v.Active[e.RuleID] = e
			} else if f.Type == FactAlertEventResolved {
				delete(v.Active, e.RuleID)
			}
			v.History = append(v.History, e)
			if len(v.History) > 200 {
				v.History = v.History[1:]
			}
		}
	}
	return out
}
