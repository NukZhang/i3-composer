package bff

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/gitcred"
	"github.com/zhangkun/i3-composer/internal/observability"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 仅将已验证清单的采集参数锁入批次，后续对账不再读取 HEAD 或依赖制品保留期。
func (s *Server) lockObservability(u *store.ReleaseUnit, v *store.View) {
	if !u.Binary {
		return
	}
	var payload []byte
	if s.Pipe != nil && s.Pipe.Store != nil {
		payload, _ = s.Pipe.Store.Get(u.Digest)
	}
	u.ArtifactKind = classifySSHSITArtifactKind(*u, payload)
	if m, _ := releaseManifest(v, *u, payload); m != nil {
		u.DaprEnabled = m.Runtime.DaprAppID != ""
		u.Metrics = m.Observability
	}
}

func (s *Server) obsToken(ctx context.Context, e domain.ObsEndpoint) (string, error) {
	if e.CredentialID == "" {
		return "", nil
	}
	cs, err := s.gitCredentialStore()
	if err == nil {
		rec, err := cs.Load(ctx, e.CredentialID)
		if err == nil && rec.Provider == gitcred.ProviderObservability && rec.BaseURL == e.BaseURL {
			return rec.Token, nil
		}
	}
	return "", errors.New("凭据不可用")
}

func (s *Server) obsSnapshot(ctx context.Context, p domain.ObservabilityProfile) (observability.DiscoverySnapshot, error) {
	view, err := s.loadReleases(ctx)
	if err != nil {
		return observability.DiscoverySnapshot{}, err
	}
	var batches []releaseBatchView
	for _, b := range view.Batches {
		if b.Proj == p.Proj && b.Env == p.Env {
			batches = append(batches, releaseBatchView{ReleaseBatch: b})
		}
	}
	markCurrentEnvBatches(batches)
	var current store.ReleaseBatch
	for _, b := range batches {
		if b.CurrentForEnv {
			current = b.ReleaseBatch
			break
		}
	}
	return observability.Discover(p, current), nil
}

func (s *Server) triggerObservabilitySync(ctx context.Context, proj, env, batch, by string) {
	// 请求返回后仍要记录失败回执。分别执行，Grafana 超时不能拖延回滚摘除。
	for _, dashboard := range []bool{false, true} {
		go func() {
			_, err := s.runObservabilitySync(context.WithoutCancel(ctx), proj, env, batch, by, dashboard, nil)
			if err != nil {
				slog.Warn("监控同步回执未落账", "proj", proj, "env", env, "batch", batch, "dashboard", dashboard)
			}
		}()
	}
}

func (s *Server) runObservabilitySync(ctx context.Context, proj, env, batch, by string, dashboard bool, keys []string) (any, error) {
	// 手工与自动同步串行，拿锁后重新读取当前批次，防止迟到的旧任务覆盖新目标。
	mu := &s.obsSyncMu
	if dashboard {
		mu = &s.obsDashboardMu
	}
	mu.Lock()
	defer mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	facts, err := s.Log.Load(ctx, store.ObservabilityLog)
	if err != nil {
		return nil, err
	}
	p := store.ProjectObservability(facts)[proj][env]
	p.Proj, p.Env = proj, env
	typ := store.FactObservabilityDiscoverySynced
	var payload any
	if dashboard {
		typ = store.FactObservabilityDashboardSynced
		token, err := s.obsToken(ctx, p.Grafana)
		receipt := observability.DashboardReceipt{Proj: proj, Env: env}
		if err == nil {
			receipt = observability.SyncDashboards(ctx, p, token, keys)
		} else {
			receipt.Error = err.Error()
		}
		receipt.By, receipt.At = by, nowStamp()
		payload = receipt
	} else {
		snap, err := s.obsSnapshot(ctx, p)
		receipt := observability.DiscoverySyncReceipt{Proj: proj, Env: env, RuntimeMode: p.RuntimeMode}
		if err != nil {
			receipt.Error = "无法读取发布批次"
		} else if token, err := s.obsToken(ctx, p.Prometheus); err != nil {
			receipt.Error = err.Error()
		} else {
			receipt = snap.Sync(ctx, p, token)
		}
		if receipt.BatchID == "" {
			receipt.BatchID = batch
		}
		receipt.By, receipt.At = by, nowStamp()
		payload = receipt
	}
	if _, err = s.Log.Append(ctx, store.ObservabilityLog, typ, by, payload); err != nil {
		return nil, err
	}
	s.publish(store.ObservabilityLog, typ, map[string]any{"proj": proj, "env": env})
	return payload, nil
}

func (s *Server) observabilitySync(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	write := r.Method == http.MethodPost
	var in struct {
		Env  string   `json:"env"`
		Keys []string `json:"keys"`
	}
	if write {
		if err := opsAdminRole(c); err != nil {
			return err
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		dec.DisallowUnknownFields()
		if dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF {
			return errBadRequest
		}
		for i, k := range in.Keys {
			if !slices.Contains(observability.DashboardKeys, k) || slices.Contains(in.Keys[:i], k) {
				return errBadRequest
			}
		}
	} else {
		if err := c.require(ActView); err != nil {
			return err
		}
		in.Env = r.URL.Query().Get("env")
	}
	proj := r.PathValue("id")
	ctx := r.Context()
	pv, err := s.loadProjects(ctx)
	if err != nil {
		return err
	}
	if _, ok := pv.ProjectByID(proj); !ok {
		return errNotFound
	}
	if !domain.ValidObservabilityScope(proj, in.Env) {
		return errBadRequest
	}
	if write {
		dashboard := strings.HasSuffix(r.Pattern, "/dashboards/sync")
		if !dashboard && len(in.Keys) > 0 {
			return errBadRequest
		}
		receipt, err := s.runObservabilitySync(ctx, proj, in.Env, "", c.Role.String(), dashboard, in.Keys)
		if err != nil {
			return err
		}
		writeJSON(w, 200, receipt)
		return nil
	}
	facts, err := s.Log.Load(ctx, store.ObservabilityLog)
	if err != nil {
		return err
	}
	p := store.ProjectObservability(facts)[proj][in.Env]
	// 未接入监控时仍可查询失败回执、导出默认模板。
	p.Proj, p.Env = proj, in.Env
	last := store.ObservabilityReceipts(facts, proj, in.Env)
	if key := r.PathValue("key"); key != "" {
		if !slices.Contains(observability.DashboardKeys, key) {
			return errNotFound
		}
		doc, err := observability.RenderDashboard(p, key)
		if err != nil {
			return err
		}
		w.Header().Set("Content-Type", "application/json")
		_, err = w.Write(doc)
		return err
	}
	if strings.HasSuffix(r.Pattern, "/targets") {
		snap, err := s.obsSnapshot(ctx, p)
		if err != nil {
			return err
		}
		if r.URL.Query().Get("format") == "yaml" && p.RuntimeMode == "k8s" {
			raw, err := snap.Kubernetes(p)
			if err != nil {
				return err
			}
			w.Header().Set("Content-Type", "application/yaml")
			_, err = w.Write(raw)
			return err
		}
		writeJSON(w, 200, map[string]any{"proj": proj, "env": p.Env, "batchId": snap.BatchID, "targets": snap.Targets, "lastSync": last.Discovery})
	} else {
		writeJSON(w, 200, map[string]any{"proj": proj, "env": p.Env, "keys": observability.DashboardKeys, "lastSync": last.Dashboard})
	}
	return nil
}
