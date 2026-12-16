package httpapi

import (
	"encoding/json"
	"io"
	"net/http"

	"i3/fee3/app"
)

// Meta 是服务自述：部署与健康检查按它核对「起的是哪个单元」。
type Meta struct {
	Unit string
	Name string
}

// NewRouter 按契约的接口列表逐条注册路由，并挂上健康检查。
func NewRouter(g *app.Gateway, meta Meta) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "unit": meta.Unit, "name": meta.Name, "layering": "ddd"})
	})
	mux.HandleFunc("GET /api/fees", handleGETFees(g))
	mux.HandleFunc("POST /api/fees/generate", handlePOSTFeesGenerate(g))
	return mux
}

// handleGETFees 对应契约「GET /api/fees」。
func handleGETFees(g *app.Gateway) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req := GETFeesRequest{}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil && err != io.EOF {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		body := map[string]any{}
		for k, v := range req.Fields {
			body[k] = v
		}
		items := g.Query("GET /api/fees")
		writeJSON(w, http.StatusOK, GETFeesResponse{API: "GET /api/fees", Items: items})
	}
}

// handlePOSTFeesGenerate 对应契约「POST /api/fees/generate」。
func handlePOSTFeesGenerate(g *app.Gateway) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req := POSTFeesGenerateRequest{}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil && err != io.EOF {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		body := map[string]any{}
		for k, v := range req.Fields {
			body[k] = v
		}
		result := g.Execute("POST /api/fees/generate", body)
		writeJSON(w, http.StatusOK, POSTFeesGenerateResponse{API: result.API, Data: result.Data})
	}
}
