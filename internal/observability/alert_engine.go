package observability

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

type Timer struct{ PendingSince, LastNotifiedAt time.Time }

func ValidRule(r store.AlertRule) bool {
	if !label.MatchString(r.ID) || !label.MatchString(r.Env) || strings.TrimSpace(r.Name) == "" || !slices.Contains([]string{"P1", "P2", "P3"}, r.Severity) || r.ForSeconds < 0 || r.ForSeconds > 31536000 || r.CooldownMinutes < 0 || r.CooldownMinutes > 525600 {
		return false
	}
	if _, err := time.Parse(time.RFC3339, r.MutedUntil); r.MutedUntil != "" && err != nil {
		return false
	}
	if !slices.Contains([]string{"gt", "gte", "lt", "lte", "eq"}, r.Op) {
		return false
	}
	return r.Source == "promql" && strings.TrimSpace(r.Expr) != "" || r.Source == "health_layer" && slices.Contains([]string{"host", "service", "middleware", "platform_ai"}, r.Expr)
}

func Matches(r store.AlertRule, n float64) bool {
	switch r.Op {
	case "gt":
		return n > r.Threshold
	case "gte":
		return n >= r.Threshold
	case "lt":
		return n < r.Threshold
	case "lte":
		return n <= r.Threshold
	case "eq":
		return n == r.Threshold
	}
	return false
}

// 活跃状态由账本提供。断采中断连续超限计时，但不能据此宣布恢复。
func (t *Timer) Step(now time.Time, r store.AlertRule, active bool, value *float64) (state string, notify bool) {
	mute, _ := time.Parse(time.RFC3339, r.MutedUntil)
	if !r.Enabled || now.Before(mute) || value == nil {
		t.PendingSince = time.Time{}
		if active {
			return "firing", false
		}
		return "ok", false
	}
	if !Matches(r, *value) {
		t.PendingSince = time.Time{}
		if active {
			return "resolved", true
		}
		return "ok", false
	}
	if active {
		return "firing", r.CooldownMinutes > 0 && now.Sub(t.LastNotifiedAt) >= time.Duration(r.CooldownMinutes)*time.Minute
	}
	if t.PendingSince.IsZero() {
		t.PendingSince = now
	}
	if now.Sub(t.PendingSince) < time.Duration(r.ForSeconds)*time.Second {
		return "pending", false
	}
	return "firing", true
}

func HeatingRules(p domain.ObservabilityProfile, channels []string) []store.AlertRule {
	expected := p.Middleware.EMQXExpectedPoints
	if expected <= 0 {
		expected = 26200
	}
	// 子条件独立保留标签，避免 or 对相同标签集合只返回左侧；缺测不冒充正常值。
	union := func(parts ...string) string {
		for i, expr := range parts {
			parts[i] = fmt.Sprintf(`label_replace((%s), "condition", "%d", "__name__", ".*")`, expr, i)
		}
		return strings.Join(parts, " or ")
	}
	rule := func(id, name, severity, expr, op string, n float64, seconds int) store.AlertRule {
		return store.AlertRule{ID: id, Proj: p.Proj, Env: p.Env, Name: name, Severity: severity, Source: "promql", Expr: scoped(p, expr), Op: op, Threshold: n, ForSeconds: seconds, CooldownMinutes: 30, Enabled: true, ChannelIDs: channels}
	}
	return []store.AlertRule{
		rule("pbc-probe-down", "PBC 探活失败", "P1", `probe_success{@,ginloop_unit!="",module="http_healthz_2xx"}`, "eq", 0, 60),
		rule("host-disk-high", "磁盘或内存超限", "P2", union(disk, memory, container), "gt", .85, 300),
		rule("mw-pg-redis-pressure", "数据库连接或内存压力", "P1", union("max("+pg+") >= bool 0.85", "max("+redis+") >= bool 0.80"), "gt", 0, 180),
		rule("heating-tsdb-hot-tier-80", "热层磁盘达到 80%，请触发冷热分层扩容预案", "P1", hot(p), "gte", .8, 300),
		rule("heating-emqx-drop-or-disconnect", "EMQX 测点掉线或消息丢包", "P1", union(fmt.Sprintf("sum(emqx_connections_count{@}) / %d < bool 0.95", expected), "sum("+drop+") > bool 0"), "gt", 0, 120),
	}
}
