package bff

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/zhangkun/i3-composer/internal/gateway"
	"github.com/zhangkun/i3-composer/internal/store"
)

const gatewayLog = "gateway"

func (s *Server) ConfigureGatewayFromEnv() {
	mode := os.Getenv("I3_APISIX_MODE")
	path, url, key := os.Getenv("I3_APISIX_YAML_PATH"), os.Getenv("I3_APISIX_ADMIN_URL"), os.Getenv("I3_APISIX_API_KEY_FILE")
	kube := os.Getenv("I3_KUBECONFIG")
	dir, err := os.UserConfigDir()
	if err == nil {
		dir = filepath.Join(dir, "i3-composer", "gateway", mode)
	}
	s.gatewayReconcilers = map[string]gateway.Reconciler{}
	switch mode {
	case gateway.Compose:
		if (path != "" && url == "") || (path == "" && url != "" && key != "") {
			s.gatewayReconcilers[mode] = &gateway.ComposeStandaloneAdapter{YAMLPath: path, AdminURL: url, APIKeyFile: key, HistoryDir: dir}
		}
	case gateway.Kubernetes:
		if kube != "" {
			s.gatewayReconcilers[mode] = &gateway.K8sCRDAdapter{Applier: gateway.Kubectl{Kubeconfig: kube}, HistoryDir: dir}
		}
	}
}
func (s *Server) gatewayTarget(mode, env string) gateway.Reconciler {
	if a := s.gatewayReconcilers[mode+"/"+env]; a != nil {
		return a
	}
	return s.gatewayReconcilers[mode]
}
func (s *Server) gatewayRender(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	return s.gatewayChange(w, r, c, "")
}
func (s *Server) gatewayReconcile(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	return s.gatewayChange(w, r, c, store.FactGatewayReconciled)
}
func (s *Server) gatewayRollback(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	return s.gatewayChange(w, r, c, store.FactGatewayRolledBack)
}
func (s *Server) gatewayState(ctx context.Context, project, env, mode string) (store.GatewayState, error) {
	facts, err := s.sharedLog().Load(ctx, gatewayLog)
	if err != nil {
		return store.GatewayState{}, err
	}
	return store.ProjectGatewayState(facts, project, env, mode)
}
func (s *Server) gatewayChange(w http.ResponseWriter, r *http.Request, c reqCtx, kind string) error {
	if kind != "" {
		if err := c.requireSigned(); err != nil {
			return err
		}
		if err := c.require(ActDeploy); err != nil {
			return err
		}
	}
	var in struct {
		gateway.ReconcileSpec
		BundleDigest string `json:"bundleDigest"`
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20))
	d.DisallowUnknownFields()
	if d.Decode(&in) != nil || d.Decode(new(any)) != io.EOF {
		writeJSON(w, 400, map[string]string{"error": "网关请求格式错误"})
		return nil
	}
	in.ProjectID = r.PathValue("id")
	if in.Mode != gateway.Kubernetes {
		in.Namespace = ""
	}
	if in.AuthProfile == "" {
		in.AuthProfile = gateway.Stub
	}
	a := s.gatewayTarget(in.Mode, in.Env)
	var b gateway.RenderedBundle
	if kind != store.FactGatewayRolledBack {
		renderer := a
		if renderer == nil {
			if in.Mode == gateway.Kubernetes {
				renderer = &gateway.K8sCRDAdapter{}
			} else {
				renderer = &gateway.ComposeStandaloneAdapter{}
			}
		}
		var err error
		b, err = renderer.Render(in.ReconcileSpec)
		if err != nil {
			writeJSON(w, 400, map[string]any{"error": err.Error(), "conflicts": b.Conflicts})
			return nil
		}
		if kind == "" {
			writeJSON(w, 200, b)
			return nil
		}
	}
	if a == nil {
		writeJSON(w, 503, map[string]string{"error": "网关目标未接入"})
		return nil
	}
	pv, err := s.loadProjects(r.Context())
	if err != nil {
		return err
	}
	if _, ok := pv.ProjectByID(in.ProjectID); !ok {
		writeJSON(w, 404, map[string]string{"error": "项目不存在"})
		return nil
	}
	// 临界区覆盖推送与落账，避免并发请求的事实顺序和实际配置相反。
	s.gatewayMu.Lock()
	defer s.gatewayMu.Unlock()
	v := store.GatewayRecord{ProjectID: in.ProjectID, Mode: in.Mode, Env: in.Env, Namespace: in.Namespace, AuthMode: in.AuthProfile, BundleDigest: b.BundleDigest, Slugs: b.Slugs, RouteCount: len(b.Routes)}
	var receipt gateway.ApplyReceipt
	if kind == store.FactGatewayRolledBack {
		state, e := s.gatewayState(r.Context(), in.ProjectID, in.Env, in.Mode)
		if e != nil {
			return e
		}
		for _, old := range state.History {
			if old.Env == in.Env && old.Mode == in.Mode && old.BundleDigest == in.BundleDigest {
				v = old
				break
			}
		}
		if v.BundleDigest == "" {
			writeJSON(w, 404, map[string]string{"error": "未找到该环境的历史配置"})
			return nil
		}
		receipt, err = a.Rollback(r.Context(), v.BundleDigest)
	} else {
		receipt, err = a.Apply(r.Context(), b)
	}
	if err != nil || receipt.BundleDigest != v.BundleDigest {
		writeJSON(w, 502, map[string]string{"error": "网关推送失败或回执摘要不符"})
		return nil
	}
	v.By = string(c.Role)
	v.At = time.Now().UTC().Format(time.RFC3339Nano)
	// 推送已完成，浏览器断连不能丢失本次执行证据。Append 成功后由 Store.Notify 广播。
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 15*time.Second)
	defer cancel()
	if _, err = s.sharedLog().Append(ctx, gatewayLog, kind, v.By, v); err != nil {
		return errors.New("网关已推送但落账失败，请核对实际配置")
	}
	writeJSON(w, 200, v)
	return nil
}
func (s *Server) gatewayStatus(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	q := r.URL.Query()
	mode, env := q.Get("mode"), q.Get("env")
	state, err := s.gatewayState(r.Context(), r.PathValue("id"), env, mode)
	if err != nil {
		return err
	}
	health := gateway.Unknown
	if state.Latest != nil {
		mode, env = state.Latest.Mode, state.Latest.Env
	}
	if mode == "" {
		mode = os.Getenv("I3_APISIX_MODE")
	}
	if a := s.gatewayTarget(mode, env); a != nil {
		health = a.Health(r.Context())
	}
	writeJSON(w, 200, map[string]any{"latest": state.Latest, "health": health})
	return nil
}
