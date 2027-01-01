package bff

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

func (s *Server) getCapabilityManifest(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := s.requireRegisteredUnit(r.Context(), c.ItemID); err != nil {
		return err
	}
	v, err := s.load(r, c.ItemID)
	if err != nil {
		return err
	}
	if v.CapabilityManifest == nil {
		writeJSON(w, http.StatusOK, map[string]bool{"unknown": true})
		return nil
	}
	writeJSON(w, http.StatusOK, v.CapabilityManifest)
	return nil
}

func manifestBody(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("%w：清单读取失败或超过 1 MiB", errBadRequest)
	}
	return bytes.TrimSpace(data), nil
}

// PUT 接受原始 YAML 或 JSON 包装 {"yaml":"..."}。只保存校验后的结构，
// 避免把注释、客户端角色或未识别的扩展带进账本。
func (s *Server) putCapabilityManifest(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActStore); err != nil {
		return err
	}
	u, err := s.registeredUnit(r.Context(), c.ItemID)
	if err != nil {
		return err
	}
	data, err := manifestBody(w, r)
	if err != nil {
		return err
	}
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		var in struct {
			YAML string `json:"yaml"`
		}
		if json.Unmarshal(data, &in) != nil {
			return errBadRequest
		}
		data = []byte(in.YAML)
	}
	m, err := domain.ParseCapabilityManifest(data)
	if err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	if m.Metadata.ID != u.ID || m.Metadata.AssetKind != u.Kind {
		return fmt.Errorf("%w：清单与登记单元 ID 或类型不一致", errBadRequest)
	}
	record := domain.CapabilityManifestRecord{Manifest: m}
	if _, err = s.Log.Append(r.Context(), u.ID, store.FactCapabilityManifestSaved, c.Role.String(), record); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, record)
	return nil
}

// 省略 manifests 才读取项目登记集，显式空数组不能偷偷切换为线上清单。
func (s *Server) validateCapabilityManifests(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := s.requireProject(r.Context(), c.ItemID); err != nil {
		return err
	}
	data, err := manifestBody(w, r)
	if err != nil {
		return err
	}
	var in struct {
		Manifests []string `json:"manifests"`
	}
	if len(data) > 0 {
		d := json.NewDecoder(bytes.NewReader(data))
		d.DisallowUnknownFields()
		if data[0] != '{' || d.Decode(&in) != nil || d.Decode(new(any)) != io.EOF {
			return errBadRequest
		}
	}
	if in.Manifests != nil {
		report, err := domain.ValidateManifestSet(in.Manifests)
		if err != nil {
			return fmt.Errorf("%w：%v", errBadRequest, err)
		}
		writeJSON(w, http.StatusOK, report)
		return nil
	}
	uv, err := s.unitRegistry(r, &c)
	if err != nil {
		return err
	}
	var manifests []domain.CapabilityManifest
	for _, u := range uv.Units {
		if u.Proj != c.ItemID {
			continue
		}
		v, err := s.load(r, u.ID)
		if err != nil {
			return err
		}
		if v.CapabilityManifest != nil {
			manifests = append(manifests, v.CapabilityManifest.Manifest)
		}
	}
	writeJSON(w, http.StatusOK, domain.DetectManifestConflicts(manifests))
	return nil
}
