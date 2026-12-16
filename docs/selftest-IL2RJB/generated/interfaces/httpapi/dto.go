// Package httpapi 是接口层：路由与 DTO 由契约逐条生成。
//
// 只做 DDD 基本分层，不做 CQRS：这里没有独立的读模型，读接口直接查仓储。
package httpapi

import (
	"encoding/json"
	"net/http"
)

// GETFeesRequest 是契约「GET /api/fees」的入参骨架（AD 入参摘要：account）。
type GETFeesRequest struct {
	Fields map[string]string `json:"fields,omitempty"`
}

// GETFeesResponse 是契约「GET /api/fees」的出参骨架（AD 出参摘要：id、amount）。
type GETFeesResponse struct {
	API   string           `json:"api"`
	Items []map[string]any `json:"items,omitempty"`
	Data  map[string]any   `json:"data,omitempty"`
}

// POSTFeesGenerateRequest 是契约「POST /api/fees/generate」的入参骨架（AD 入参摘要：account）。
type POSTFeesGenerateRequest struct {
	Fields map[string]string `json:"fields,omitempty"`
}

// POSTFeesGenerateResponse 是契约「POST /api/fees/generate」的出参骨架（AD 出参摘要：id）。
type POSTFeesGenerateResponse struct {
	API   string           `json:"api"`
	Items []map[string]any `json:"items,omitempty"`
	Data  map[string]any   `json:"data,omitempty"`
}

// writeJSON 统一出参编码。
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
