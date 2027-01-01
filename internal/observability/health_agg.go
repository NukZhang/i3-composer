package observability

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
)

type HealthLayerStatus struct {
	Layer   string         `json:"layer"`
	Known   bool           `json:"known"`
	Status  string         `json:"status"`
	Summary string         `json:"summary"`
	Reason  string         `json:"reason,omitempty"`
	Metrics map[string]any `json:"metrics"`
}

type ProjectObservabilityHealth struct {
	Proj         string              `json:"proj"`
	Env          string              `json:"env"`
	Mode         string              `json:"mode"`
	QueriedAt    string              `json:"queriedAt"`
	Overall      string              `json:"overall"`
	ActiveAlerts int                 `json:"activeAlerts"`
	Layers       []HealthLayerStatus `json:"layers"`
}

type Sample struct {
	Unit  string
	Value float64
}

func (c QueryClient) Query(ctx context.Context, expr string) []Sample {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	var r struct {
		Status string
		Data   struct {
			Result []struct {
				Metric map[string]string
				Value  []json.RawMessage
			}
		}
	}
	if c.get(ctx, "/api/v1/query", url.Values{"query": {expr}}, &r) != nil || r.Status != "success" {
		return nil
	}
	var out []Sample
	for _, row := range r.Data.Result {
		var raw string
		if len(row.Value) != 2 || json.Unmarshal(row.Value[1], &raw) != nil {
			return nil
		}
		n, err := strconv.ParseFloat(raw, 64)
		if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
			return nil
		}
		out = append(out, Sample{row.Metric["ginloop_unit"], n})
	}
	return out
}

const (
	disk      = "1 - node_filesystem_avail_bytes{@} / node_filesystem_size_bytes{@}"
	memory    = "1 - node_memory_MemAvailable_bytes{@} / node_memory_MemTotal_bytes{@}"
	container = "container_memory_working_set_bytes{@} / (container_spec_memory_limit_bytes{@} > 0)"
	pg        = "sum by(instance)(pg_stat_activity_count{@,state=\"active\"}) / on(instance) max by(instance)(pg_settings_max_connections{@})"
	redis     = "redis_memory_used_bytes{@} / (redis_memory_max_bytes{@} > 0)"
	drop      = "rate(emqx_messages_dropped{@}[5m])"
)

func scoped(p domain.ObservabilityProfile, expr string) string {
	return strings.ReplaceAll(expr, "{@", fmt.Sprintf(`{ginloop_project=%q,ginloop_env=%q`, p.Proj, p.Env))
}

func hot(p domain.ObservabilityProfile) string {
	// 与供热看板采用同一默认挂载点，避免告警和看板指向不同磁盘。
	m := p.Middleware.HotTierMount
	if m == "" {
		m = "/"
	}
	return strings.ReplaceAll(disk, "{@}", `{@,mountpoint=`+strconv.Quote(m)+"}")

}

type measurement struct {
	layer     int
	key, expr string
	scale     float64
	low       bool
}

func measurements(p domain.ObservabilityProfile) []measurement {
	return []measurement{
		{0, "cpuUsagePct", `1 - avg by(instance)(rate(node_cpu_seconds_total{@,mode="idle"}[5m]))`, 100, false},
		{0, "memoryUsagePct", memory, 100, false},
		{0, "diskUsagePct", disk, 100, false},
		{0, "load1", "node_load1{@}", 1, false},
		{0, "containerMemoryPct", container, 100, false},
		{0, "restarts1h", "changes(container_start_time_seconds{@}[1h])", 1, false},
		{0, "oomKills", "increase(container_oom_events_total{@}[1h])", 1, false},
		{1, "probeSuccess", `probe_success{@,ginloop_unit!=""}`, 1, true},
		{1, "availability24hPct", `avg_over_time(probe_success{@,ginloop_unit!="",module="http_healthz_2xx"}[24h])`, 100, true},
		{1, "p95Seconds", `quantile_over_time(0.95,probe_duration_seconds{@,ginloop_unit!="",module="http_healthz_2xx"}[24h])`, 1, false},
		{2, "pgActivePct", pg, 100, false},
		{2, "pgDeadlocks", "increase(pg_stat_database_deadlocks{@}[1h])", 1, false},
		{2, "pgLongestTransactionSeconds", "pg_stat_activity_max_tx_duration{@}", 1, false},
		{2, "redisMemoryPct", redis, 100, false},
		{2, "streamsPending", "redis_stream_group_messages_pending{@}", 1, false},
		{2, "daprSidecar", `up{@,ginloop_component="dapr"}`, 1, true},
		{2, "emqxConnections", "sum(emqx_connections_count{@})", 1, true},
		{2, "emqxDropRate", drop + " / rate(emqx_messages_received{@}[5m])", 1, false},
		{2, "writePointsPerSecond", "sum(rate(timescaledb_points_written_total{@}[5m])) or sum(rate(tdengine_points_written_total{@}[5m]))", 1, false},
		{2, "hotTierDiskUsagePct", hot(p), 100, false},
	}
}

type Platform struct {
	Dapr                   *bool
	Tasks, Success, Tokens int
}

type Evidence struct {
	Units    map[string]string
	Platform Platform
}

func missing() map[string]any {
	return map[string]any{"known": false, "status": "unknown", "reason": "缺少有效样本"}
}

func (l *HealthLayerStatus) raise(status string) {
	if rank(status) > rank(l.Status) {
		l.Status = status
	}
	l.Known = l.Status != "unknown"
}

func rank(s string) int {
	switch s {
	case "critical":
		return 3
	case "warn":
		return 2
	case "unknown":
		return 1
	}
	return 0
}

// 部分缺测时保留已证实的故障；只有证据完整才给绿灯。
func Aggregate(ctx context.Context, p domain.ObservabilityProfile, c QueryClient, local func(context.Context) Evidence) ProjectObservabilityHealth {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	out := ProjectObservabilityHealth{Proj: p.Proj, Env: p.Env, Mode: p.Mode, QueriedAt: time.Now().UTC().Format(time.RFC3339Nano), Overall: "ok"}
	if p.Mode == "" || p.Mode == "disabled" {
		out.Mode = "disabled"
		c = QueryClient{}
	}
	for i, k := range []string{"host", "service", "middleware", "platform_ai"} {
		out.Layers = append(out.Layers, HealthLayerStatus{Layer: k, Known: true, Status: "ok", Summary: []string{"宿主与容器", "服务与端口", "中间件与供热", "平台与 AI"}[i], Metrics: map[string]any{}})
	}
	var wg sync.WaitGroup
	var ev Evidence
	if local != nil {
		wg.Go(func() { ev = local(ctx) })
	}
	ms := measurements(p)
	results := make([][]Sample, len(ms))
	for i, m := range ms {
		wg.Go(func() { results[i] = c.Query(ctx, scoped(p, m.expr)) })
	}
	wg.Wait()
	units := ev.Units
	if units == nil {
		units = map[string]string{}
	}
	unitMetrics := map[string]map[string]float64{}
	for i, m := range ms {
		l := &out.Layers[m.layer]
		rows := results[i]
		if len(rows) == 0 {
			l.Metrics[m.key] = missing()
			l.raise("unknown")
			continue
		}
		n := rows[0].Value * m.scale
		for _, r := range rows {
			v := r.Value * m.scale
			if m.low && v < n || !m.low && v > n {
				n = v
			}
			if m.layer == 1 && r.Unit != "" {
				if unitMetrics[r.Unit] == nil {
					unitMetrics[r.Unit] = map[string]float64{}
				}
				prev, ok := unitMetrics[r.Unit][m.key]
				if !ok || m.low && v < prev || !m.low && v > prev {
					unitMetrics[r.Unit][m.key] = v
				}
			}
		}
		if math.IsInf(n, 0) {
			l.Metrics[m.key] = missing()
			l.raise("unknown")
			continue
		}
		l.Metrics[m.key] = n
		switch m.key {
		case "hotTierDiskUsagePct":
			threshold := p.Middleware.HotTierRedlinePct
			if threshold <= 0 {
				threshold = 80
			}
			l.Metrics["hotTierRedlineBreached"] = n >= threshold
			if n >= threshold {
				l.raise("critical")
			}
		case "emqxConnections":
			expected := p.Middleware.EMQXExpectedPoints
			if expected <= 0 {
				expected = 26200
			}
			l.Metrics["emqxExpectedPoints"] = expected
			l.Metrics["emqxOnlinePct"] = 100 * n / float64(expected)
			if n < 0.95*float64(expected) {
				l.raise("critical")
			}
		case "emqxDropRate", "oomKills", "pgDeadlocks":
			if n > 0 {
				l.raise("critical")
			}
		case "probeSuccess", "daprSidecar":
			if n == 0 {
				l.raise("critical")
			}
		case "availability24hPct":
			if n < 99 {
				l.raise("warn")
			}
		case "redisMemoryPct":
			if n >= 80 {
				l.raise("critical")
			}
		case "pgActivePct":
			if n >= 85 {
				l.raise("critical")
			}
		case "cpuUsagePct", "memoryUsagePct", "containerMemoryPct", "diskUsagePct":
			if n > 85 {
				l.raise("warn")
			}
		}
	}
	service := &out.Layers[1]
	for id, m := range unitMetrics {
		if units[id] == "down" {
			continue
		}
		if v, ok := m["probeSuccess"]; ok && v == 0 {
			units[id] = "down"
		} else if !ok {
			units[id] = "unknown"
		} else if a, ok := m["availability24hPct"]; ok && a < 99 {
			units[id] = "degraded"
		} else {
			units[id] = "ok"
		}
	}
	// 未启用 Prometheus 时，已发布服务的独立实探仍可为 health_layer 提供恢复证据。
	if !c.Endpoint.Enabled && len(units) > 0 {
		service.Status = "ok"
		service.Known = true
	}
	service.Metrics["units"] = units
	service.Metrics["unitMetrics"] = unitMetrics
	for _, s := range units {
		switch s {
		case "down":
			service.raise("critical")
		case "unknown":
			service.raise("unknown")
		case "degraded":
			service.raise("warn")
		}
	}
	platform := &out.Layers[3]
	a := ev.Platform
	if a.Dapr == nil {
		platform.Metrics["dapr"] = missing()
		platform.raise("unknown")
	} else {
		platform.Metrics["dapr"] = *a.Dapr
		if !*a.Dapr {
			platform.raise("critical")
		}
	}
	if a.Tasks > 0 {
		platform.Metrics["successRate24h"] = float64(a.Success) / float64(a.Tasks)
		platform.Metrics["tokens24h"] = a.Tokens
		platform.Metrics["tasks24h"] = a.Tasks
	} else {
		platform.Metrics["successRate24h"] = missing()
		platform.Metrics["tokens24h"] = missing()
		platform.raise("unknown")
	}
	for i := range out.Layers {
		l := &out.Layers[i]
		if !l.Known {
			l.Reason = "缺少有效监测证据，判不了"
		}
		if rank(l.Status) > rank(out.Overall) {
			out.Overall = l.Status
		}
	}
	return out
}
