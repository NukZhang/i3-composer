package bff

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/mesh"
	"github.com/zhangkun/i3-composer/internal/store"
)

func (s *Server) projectMesh(r *http.Request, project string, docs []string, cfg mesh.MeshRenderConfig) (mesh.RenderResult, error) {
	var empty mesh.RenderResult
	if err := s.requireProject(r.Context(), project); err != nil {
		return empty, err
	}
	var ms []domain.CapabilityManifest
	if docs != nil {
		for _, doc := range docs {
			m, err := domain.ParseCapabilityManifest([]byte(doc))
			if err != nil {
				return empty, errBadRequest
			}
			ms = append(ms, m)
		}
	} else {
		units, err := s.projectUnits(r.Context(), project)
		if err != nil {
			return empty, err
		}
		for _, u := range units {
			v, err := s.load(r, u.ID)
			if err != nil {
				return empty, err
			}
			if v.CapabilityManifest != nil {
				ms = append(ms, v.CapabilityManifest.Manifest)
			}
		}
	}
	out, err := mesh.Render(ms, cfg)
	if err != nil {
		return empty, fmt.Errorf("%w：%v", errBadRequest, err)
	}
	return out, nil
}

func (s *Server) renderMesh(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	var in struct {
		Config    mesh.MeshRenderConfig `json:"config"`
		Manifests []string              `json:"manifests"`
	}
	body, err := manifestBody(w, r)
	if err != nil {
		return err
	}
	if len(body) > 0 && json.Unmarshal(body, &in) != nil {
		return errBadRequest
	}
	out, err := s.projectMesh(r, c.ItemID, in.Manifests, in.Config)
	if err != nil {
		return err
	}
	writeJSON(w, 200, out)
	return nil
}

func (s *Server) meshTopology(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	out, err := s.projectMesh(r, c.ItemID, nil, mesh.MeshRenderConfig{})
	if err != nil {
		return err
	}
	facts, err := s.Log.Load(r.Context(), projectsLog)
	if err != nil {
		return err
	}
	audit, err := store.ProjectMesh(c.ItemID, facts)
	if err != nil {
		return err
	}
	writeJSON(w, 200, struct {
		mesh.Topology
		Audit store.MeshView `json:"audit"`
	}{out.Topology, audit})
	return nil
}

func (s *Server) replayMeshDLQ(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.requireSigned(); err != nil {
		return err
	}
	if err := c.require(ActDeploy); err != nil {
		return err
	}
	var in struct {
		Topic           string                  `json:"topic"`
		DeadLetterTopic string                  `json:"deadLetterTopic"`
		Event           mesh.CloudEventEnvelope `json:"event"`
	}
	body, err := manifestBody(w, r)
	if err != nil {
		return err
	}
	if json.Unmarshal(body, &in) != nil || in.Event.Validate() != nil ||
		(in.Event.ProjectID != "" && in.Event.ProjectID != c.ItemID) ||
		(in.Event.Topic != "" && in.Event.Topic != in.Topic) {
		return errBadRequest
	}
	// 只认已登记清单的绑定，预览传入的清单不能授权重放。
	out, err := s.projectMesh(r, c.ItemID, nil, mesh.MeshRenderConfig{})
	if err != nil {
		return err
	}
	topic := out.Topology.Topics[in.Topic]
	if topic == nil {
		return errBadRequest
	}
	if in.DeadLetterTopic == "" {
		in.DeadLetterTopic = in.Topic + ".dlq"
	}
	bound := false
	for _, sub := range topic.Consumers {
		if sub.DeadLetterTopic == in.DeadLetterTopic {
			bound = true
			break
		}
	}
	if !bound {
		return errBadRequest
	}
	if s.Dapr == nil || s.Dapr.Publish(r.Context(), mesh.PubSub, in.Topic, in.Event) != nil {
		return errors.New("Dapr 重投失败")
	}
	a := store.MeshAudit{ProjectID: c.ItemID, Topic: in.Topic, DeadLetterTopic: in.DeadLetterTopic, EventIDHash: fmt.Sprintf("%x", sha256.Sum256([]byte(in.Event.ID)))}
	if _, err = s.Log.Append(r.Context(), projectsLog, store.FactMeshDLQReplayed, c.Role.String(), a); err != nil {
		return err
	}
	writeJSON(w, 200, map[string]string{"eventId": in.Event.ID, "topic": in.Topic})
	return nil
}
