package bff

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/gitcred"
	"github.com/zhangkun/i3-composer/internal/observability"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 明文仅在写入 DTO 内存在，禁止直接把 DTO 当作事实或回执。
type obsInput struct {
	domain.ObsEndpoint
	Token    string `json:"token"`
	Password string `json:"password"`
}

type obsRequest struct {
	domain.ObservabilityProfile
	Middleware struct {
		domain.ObsMiddlewareTarget
		PostgresDSN string `json:"postgresDsn"`
	} `json:"middleware"`
	Prometheus obsInput `json:"prometheus"`
	Grafana    obsInput `json:"grafana"`
	Loki       obsInput `json:"loki"`
}

func (s *Server) observabilityProfiles(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	read := r.Method == http.MethodGet || r.Method == http.MethodHead
	if read {
		if err := c.require(ActView); err != nil {
			return err
		}
	} else if err := opsAdminRole(c); err != nil {
		return err
	}
	ctx := r.Context()
	proj, env := r.PathValue("id"), r.PathValue("env")
	pv, err := s.loadProjects(ctx)
	if err != nil {
		return err
	}
	if _, ok := pv.ProjectByID(proj); !ok {
		return errNotFound
	}
	facts, err := s.Log.Load(ctx, store.ObservabilityLog)
	if err != nil {
		return err
	}
	rows := store.ProjectObservability(facts)[proj]
	p, ok := rows[env]
	if env == "" {
		list := make([]domain.ObservabilityProfile, 0, len(rows))
		for _, row := range rows {
			list = append(list, row)
		}
		sort.Slice(list, func(i, j int) bool { return list[i].Env < list[j].Env })
		writeJSON(w, 200, map[string]any{"profiles": list})
		return nil
	}
	if !ok && r.Method != http.MethodPut {
		return errNotFound
	}
	if read {
		text, err := p.Render(r.URL.Query().Get("format"))
		if err != nil {
			return fmt.Errorf("%w：%v", errBadRequest, err)
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, err = w.Write([]byte(text))
		return err
	}
	actor := c.Role.String()
	typ := store.FactObservabilityProfileSaved
	var payload any
	if r.Method == http.MethodPut {
		var in obsRequest
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536))
		dec.DisallowUnknownFields()
		if dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF {
			return errBadRequest
		}
		next := in.ObservabilityProfile
		next.Middleware = in.Middleware.ObsMiddlewareTarget
		next.Proj, next.Env, next.By, next.At = proj, env, actor, nowStamp()
		next.Prometheus, next.Grafana, next.Loki = in.Prometheus.ObsEndpoint, in.Grafana.ObsEndpoint, in.Loki.ObsEndpoint
		if next.Mode == domain.ObsModeDisabled {
			typ = store.FactObservabilityProfileDisabled
			if next.RuntimeMode == "" {
				next.RuntimeMode = p.RuntimeMode
			}
		}
		next, err = next.Normalize()
		if err != nil {
			return fmt.Errorf("%w：%v", errBadRequest, err)
		}
		for _, item := range []struct {
			dst   *domain.ObsEndpoint
			old   domain.ObsEndpoint
			input obsInput
		}{
			{&next.Prometheus, p.Prometheus, in.Prometheus}, {&next.Grafana, p.Grafana, in.Grafana}, {&next.Loki, p.Loki, in.Loki},
		} {
			if err := s.saveObsSecret(ctx, item.dst, item.old, item.input); err != nil {
				return err
			}
		}
		// DSN 可能同时带用户名和密码，整串加密且掩码不暴露尾部。
		m := &next.Middleware
		m.PostgresCredentialID, m.PostgresCredentialMask = "", ""
		if dsn := in.Middleware.PostgresDSN; dsn != "" {
			id, err := s.storeObsSecret(ctx, "", dsn)
			if err != nil {
				return err
			}
			m.PostgresCredentialID, m.PostgresCredentialMask = id, "****"
		} else if in.Middleware.PostgresCredentialID != "" {
			if in.Middleware.PostgresCredentialID != p.Middleware.PostgresCredentialID {
				return errBadRequest
			}
			m.PostgresCredentialID, m.PostgresCredentialMask = p.Middleware.PostgresCredentialID, p.Middleware.PostgresCredentialMask
		}
		payload = next
	} else {
		if p.Mode == domain.ObsModeDisabled {
			return errBadRequest
		}
		typ = store.FactObservabilityProfileTested
		payload = map[string]any{"proj": proj, "env": env, "results": s.probeObservability(ctx, p)}
	}
	if _, err = s.Log.Append(ctx, store.ObservabilityLog, typ, actor, payload, store.AppendCondition{AfterSeq: len(facts)}); err != nil {
		return err
	}
	s.publish(store.ObservabilityLog, typ, nil)
	writeJSON(w, 200, payload)
	return nil
}

func (s *Server) saveObsSecret(ctx context.Context, e *domain.ObsEndpoint, old domain.ObsEndpoint, in obsInput) error {
	e.CredentialID, e.CredentialMask = "", ""
	token := in.Token
	if in.Password != "" {
		if token != "" || e.AuthType != "basic" {
			return errBadRequest
		}
		token = in.Password
	}
	if e.AuthType == "none" {
		if token != "" {
			return errBadRequest
		}
		return nil
	}
	if token == "" {
		// 只允许沿用同一项目、环境、组件及目标的密钥，防止改址后探针转发原凭据。
		if old.CredentialID == "" || old.BaseURL != e.BaseURL || old.AuthType != e.AuthType || old.Username != e.Username || old.TLSInsecureSkip != e.TLSInsecureSkip || old.TenantHeader != e.TenantHeader {
			return fmt.Errorf("%w：请提供新凭据", errBadRequest)
		}
		e.CredentialID, e.CredentialMask = old.CredentialID, old.CredentialMask
		return nil
	}
	if strings.TrimSpace(token) == "" || strings.ContainsAny(token, "\r\n") {
		return errBadRequest
	}
	id, err := s.storeObsSecret(ctx, e.BaseURL, token)
	if err != nil {
		return err
	}
	e.CredentialID, e.CredentialMask = id, gitcred.Mask(token)
	return nil
}

func (s *Server) storeObsSecret(ctx context.Context, baseURL, token string) (string, error) {
	cs, err := s.gitCredentialStore()
	if err != nil {
		return "", err
	}
	// 独立键避免 CAS 失败时覆盖仍被旧事实引用的密文。
	id := "obs-" + rand.Text()
	if cs.Save(ctx, id, gitcred.ProviderObservability, baseURL, token) != nil {
		return "", errors.New("监控凭据加密保存失败")
	}
	return id, nil
}

func (s *Server) probeObservability(ctx context.Context, p domain.ObservabilityProfile) map[string]observability.Result {
	results := map[string]observability.Result{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for name, e := range map[string]domain.ObsEndpoint{"prometheus": p.Prometheus, "grafana": p.Grafana, "loki": p.Loki} {
		wg.Go(func() {
			result := s.probeComponent(ctx, name, e)
			mu.Lock()
			results[name] = result
			mu.Unlock()
		})
	}
	wg.Wait()
	return results
}

func (s *Server) probeComponent(ctx context.Context, name string, e domain.ObsEndpoint) observability.Result {
	token := ""
	if e.CredentialID != "" {
		failed := observability.Result{Error: "凭据不可用"}
		cs, err := s.gitCredentialStore()
		if err != nil {
			return failed
		}
		rec, err := cs.Load(ctx, e.CredentialID)
		if err != nil || rec.Provider != gitcred.ProviderObservability || rec.BaseURL != e.BaseURL {
			return failed
		}
		token = rec.Token
	}
	return (observability.Client{}).Probe(ctx, name, e, token)
}
