package bff

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/logsafe"
	"github.com/zhangkun/i3-composer/internal/pipeline"
	"github.com/zhangkun/i3-composer/internal/store"
)

func (s *Server) depAllowed(ctx context.Context, stack string) domain.DepAllowed {
	if stack != unitStackJavaVue || s == nil || s.Log == nil {
		return nil
	}
	facts, err := s.Log.Load(ctx, integrationsLog)
	if err != nil {
		return nil
	}
	return store.ProjectDepWhitelist(facts).Ready
}

func (s *Server) depWhitelist(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := connectorConfigRole(c); err != nil {
		return err
	}
	facts, err := s.Log.Load(r.Context(), integrationsLog)
	if err != nil {
		return err
	}
	view := store.ProjectDepWhitelist(facts)
	if r.Method == "GET" {
		writeJSON(w, 200, view)
		return nil
	}
	e := view[r.PathValue("id")]
	kind := store.FactDepWhitelistProposed
	status := 200
	switch {
	case r.PathValue("id") == "":
		var in struct{ Ecosystem, Coord, Version, License, Reason string }
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
		dec.DisallowUnknownFields()
		if dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF {
			return errBadRequest
		}
		e = store.DepWhitelistEntry{ID: rand.Text(), Ecosystem: in.Ecosystem, Coord: in.Coord, Version: in.Version, License: in.License, Reason: in.Reason}
		if !e.Valid() || logsafe.Text(e.Reason) != e.Reason || logsafe.Text(e.License) != e.License {
			return fmt.Errorf("%w：请核对坐标、精确版本、许可与理由", errBadRequest)
		}
		for _, old := range view {
			if old.Status != "revoked" && old.Dependency() == e.Dependency() {
				return fmt.Errorf("%w：重复提案", errBadRequest)
			}
		}
		status = 201
	case e.ID == "" || e.Status == "revoked":
		return errBadRequest
	case strings.HasSuffix(r.URL.Path, "/approve") && e.Status == "proposed":
		kind = store.FactDepWhitelistApproved
	case strings.HasSuffix(r.URL.Path, "/revoke"):
		kind = store.FactDepWhitelistRevoked
	case strings.HasSuffix(r.URL.Path, "/sync-cache") && e.Status == "approved":
		kind = store.FactDepCacheSynced
		e.SHA256, err = pipeline.SyncDepCache(r.Context(), e)
		if err != nil {
			writeJSON(w, 502, map[string]string{"error": "离线缓存同步失败，请检查运维镜像源、制品与卷配置"})
			return nil
		}
	default:
		return errBadRequest
	}
	f, err := s.Log.Append(r.Context(), integrationsLog, kind, c.Role.String(), e, store.AppendCondition{AfterSeq: len(facts)})
	if err != nil {
		return err
	}
	s.publish(integrationsLog, kind, map[string]any{"id": e.ID})
	writeJSON(w, status, store.ProjectDepWhitelist(append(facts, f))[e.ID])
	return nil
}
