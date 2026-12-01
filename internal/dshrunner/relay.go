package dshrunner

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"time"
)

const arkCompletions = "https://ark.cn-beijing.volces.com/api/plan/v3/chat/completions"

func Relay(key string) http.Handler {
	upstream := &http.Client{
		Timeout:       2 * time.Minute,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	active := make(chan struct{}, 4)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		if key == "" || r.Header.Get("Authorization") != "Bearer i3-ark-relay" {
			http.Error(w, "unauthorized", http.StatusForbidden)
			return
		}
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2<<20))
		var input struct {
			Model    string `json:"model"`
			Thinking struct {
				Type string `json:"type"`
			} `json:"thinking"`
		}
		if err != nil || json.Unmarshal(data, &input) != nil || input.Model != Model {
			http.Error(w, "invalid model request", http.StatusBadRequest)
			return
		}
		select {
		case active <- struct{}{}:
			defer func() { <-active }()
		case <-r.Context().Done():
			return
		}
		req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, arkCompletions, bytes.NewReader(data))
		if err != nil {
			http.Error(w, "cannot create model request", http.StatusBadGateway)
			return
		}
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "application/json")
		started := time.Now()
		res, err := upstream.Do(req)
		if err != nil {
			slog.Warn("方舟请求失败", "model", Model, "elapsed", time.Since(started), "error", err)

			http.Error(w, "model request failed", http.StatusBadGateway)
			return
		}
		defer res.Body.Close()
		slog.Info("方舟开始响应", "model", Model, "status", res.StatusCode, "elapsed", time.Since(started), "thinking", input.Thinking.Type)
		w.Header().Set("Content-Type", res.Header.Get("Content-Type"))
		w.WriteHeader(res.StatusCode)
		// DSH 消费 SSE 增量。只转发响应体和类型，不转发上游凭据或重定向。
		controller := http.NewResponseController(w)
		buf := make([]byte, 32<<10)
		for {
			n, err := res.Body.Read(buf)
			if n > 0 {
				if _, writeErr := w.Write(buf[:n]); writeErr != nil {
					return
				}
				_ = controller.Flush()
			}
			if err != nil {
				return
			}
		}
	})
	return mux
}
