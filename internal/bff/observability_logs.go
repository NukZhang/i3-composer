package bff

import (
	"context"
	"net/http"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/observability"
	"github.com/zhangkun/i3-composer/internal/store"
)

func (s *Server) obsFacts(r *http.Request, c reqCtx) ([]store.Fact, error) {
	if r.Method == "GET" || r.Method == "HEAD" {
		if err := c.require(ActView); err != nil {
			return nil, err
		}
	} else if err := opsAdminRole(c); err != nil {
		return nil, err
	}
	pv, err := s.loadProjects(r.Context())
	if err != nil {
		return nil, err
	}
	if _, ok := pv.ProjectByID(r.PathValue("id")); !ok {
		return nil, errNotFound
	}
	return s.Log.Load(r.Context(), store.ObservabilityLog)
}

func obsProfile(f []store.Fact, proj, env string) domain.ObservabilityProfile {
	return normalizedProfile(store.ProjectObservability(f)[proj][env], proj, env)
}

func normalizedProfile(p domain.ObservabilityProfile, proj, env string) domain.ObservabilityProfile {
	p.Proj = proj
	p.Env = env
	if p.Mode == "" || p.Mode == "disabled" {
		p.Mode = "disabled"
		p.Prometheus.Enabled = false
		p.Loki.Enabled = false
	}
	return p
}

func (s *Server) obsClient(ctx context.Context, e domain.ObsEndpoint) observability.QueryClient {
	c := observability.QueryClient{Endpoint: e}
	if e.Enabled && e.CredentialID != "" {
		var err error
		c.Secret, err = s.obsToken(ctx, e)
		if err != nil || c.Secret == "" {
			c.Endpoint.Enabled = false
		}
	}
	return c
}

func (s *Server) observabilityLogs(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	w.Header().Set("Cache-Control", "no-store")
	f, err := s.obsFacts(r, c)
	if err != nil {
		return err
	}
	q := r.URL.Query()
	if q.Get("env") == "" {
		return errBadRequest
	}
	p := obsProfile(f, r.PathValue("id"), q.Get("env"))
	if !p.Loki.Enabled {
		writeJSON(w, 503, map[string]string{"error": "Loki 未启用"})
		return nil
	}
	rows, err := s.obsClient(r.Context(), p.Loki).Logs(r.Context(), p.Proj, p.Env, q)
	if err == observability.ErrQuery {
		return errBadRequest
	}
	if err != nil {
		writeJSON(w, 502, map[string]string{"error": "日志查询失败"})
		return nil
	}
	writeJSON(w, 200, map[string]any{"entries": rows})
	return nil
}
