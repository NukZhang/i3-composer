package bff

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/observability"
	"github.com/zhangkun/i3-composer/internal/store"
)

type opsObservabilitySummary struct {
	Env          string            `json:"env"`
	ActiveAlerts int               `json:"activeAlerts"`
	Layers       map[string]string `json:"layers"`
}

func (s *Server) opsHealth(r *http.Request, proj string) *opsObservabilitySummary {
	f, err := s.Log.Load(r.Context(), store.ObservabilityLog)
	if err != nil {
		return nil
	}
	env := r.URL.Query().Get("env")
	if env == "" {
		env = "SIT"
	}
	v := store.ProjectAlerts(f)[proj]
	if v == nil && len(store.ProjectObservability(f)[proj]) == 0 {
		return nil
	}
	h := s.aggregateHealth(r.Context(), obsProfile(f, proj, env), v)
	out := &opsObservabilitySummary{env, h.ActiveAlerts, map[string]string{}}
	for _, l := range h.Layers {
		out.Layers[l.Layer] = l.Status
	}
	return out
}

func (s *Server) observabilityHealth(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
	defer cancel()
	f, err := s.obsFacts(r.WithContext(ctx), c)
	if err != nil {
		return err
	}
	proj, env := r.PathValue("id"), r.URL.Query().Get("env")
	if env == "" {
		return errBadRequest
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, s.aggregateHealth(ctx, obsProfile(f, proj, env), store.ProjectAlerts(f)[proj]))
	return nil
}

func (s *Server) aggregateHealth(ctx context.Context, p domain.ObservabilityProfile, v *store.AlertView) observability.ProjectObservabilityHealth {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	out := observability.Aggregate(ctx, p, s.obsClient(ctx, p.Prometheus), func(ctx context.Context) observability.Evidence {
		var e observability.Evidence
		var wg sync.WaitGroup
		wg.Go(func() {
			d := s.checkDapr(ctx)
			if d["checked"] == true {
				ok := d["ok"] == true
				e.Platform.Dapr = &ok
			}
		})
		wg.Go(func() {
			history, err := s.workerMetricsHistory(ctx)
			if err != nil {
				return
			}
			now := time.Now()
			for _, runs := range history {
				for _, run := range runs {
					at, ok := parseWorkerTimestamp(run.FinishedAt)
					if !ok || now.Sub(at) > 24*time.Hour || at.After(now) {
						continue
					}
					e.Platform.Tasks++
					e.Platform.Tokens += run.Tokens
					if run.Success {
						e.Platform.Success++
					}
				}
			}
		})
		wg.Go(func() { e.Units = s.liveServices(ctx, p) })
		wg.Wait()
		return e
	})
	if v != nil {
		for _, a := range v.Active {
			if a.Env == p.Env {
				out.ActiveAlerts++
			}
		}
	}
	return out
}

func (s *Server) liveServices(ctx context.Context, p domain.ObservabilityProfile) map[string]string {
	out := map[string]string{}
	rv, err := s.loadReleases(ctx)
	if err != nil {
		return out
	}
	// 与 markCurrentEnvBatches 一致，跳过尚未落地的 pending，不能回退到历史 active。
	for _, b := range rv.Batches {
		if b.Proj != p.Proj || b.Env != p.Env || b.Status == "pending" {
			continue
		}
		if b.Status != "active" {
			break
		}
		var wg sync.WaitGroup
		var mu sync.Mutex
		for _, u := range b.Units {
			if !u.Binary && b.Remote == nil {
				continue
			}
			wg.Go(func() {
				state := "unknown"
				if b.Remote != nil {
					one := b
					one.Units = []store.ReleaseUnit{u}
					req, _ := http.NewRequestWithContext(ctx, "GET", "http://localhost/", nil)
					view := s.releaseBatchView(req, one, nil)
					if len(view.Units) > 0 {
						switch view.Units[0].RuntimeStatus {
						case "running":
							state = "ok"
						case "missing":
							state = "down"
						}
					}
				} else if s.Pipe != nil && s.Pipe.Dep != nil {
					state = "down"
					if _, endpoint, ok := s.releaseUnitRuntime(b, u); ok && remoteSITHealthy(ctx, strings.TrimSuffix(endpoint, "/healthz"), u.ID, u.Commit) {
						state = "ok"
					}
				}
				if ctx.Err() != nil {
					state = "unknown"
				}
				mu.Lock()
				out[u.ID] = state
				mu.Unlock()
			})
		}
		wg.Wait()
		break
	}
	return out
}

// 员工详情页每人只保留最近 200 次。超过上限时按同样的员工、运行 ID 去重，
// 从同一快照补回被截断的记录，避免把高频任务的 24 小时总量算小。
func (s *Server) workerMetricsHistory(ctx context.Context) (map[string][]domain.WorkerRunRecord, error) {
	av, err := s.loadAgents(ctx)
	if err != nil {
		return nil, err
	}
	var truncated bool
	for id, runs := range av.WorkerRunIndex {
		if len(runs) > len(av.WorkerHistory[id]) {
			truncated = true
			break
		}
	}
	if !truncated {
		return av.WorkerHistory, nil
	}
	facts, err := s.Log.Load(ctx, agentsLog)
	if err != nil {
		return nil, err
	}
	history := map[string][]domain.WorkerRunRecord{}
	seen := map[[2]string]bool{}
	for _, f := range facts {
		if f.Seq > av.Seq {
			break
		}
		if f.Type != store.FactWorkerRunRecorded {
			continue
		}
		var rec domain.WorkerRunRecord
		if err := json.Unmarshal(f.Payload, &rec); err != nil {
			return nil, err
		}
		rec.AgentID = strings.TrimSpace(rec.AgentID)
		if !domain.IsPlatformWorker(rec.AgentID) {
			continue
		}
		rec.RunID = strings.TrimSpace(rec.RunID)
		if rec.RunID == "" {
			rec.RunID = fmt.Sprintf("ledger-%d", f.Seq)
		}
		key := [2]string{rec.AgentID, rec.RunID}
		if seen[key] {
			continue
		}
		seen[key] = true
		if strings.TrimSpace(rec.FinishedAt) == "" {
			rec.FinishedAt = f.At
		}
		rec.Tokens = max(0, rec.Tokens)
		history[rec.AgentID] = append(history[rec.AgentID], rec)
	}
	return history, nil
}
