// Package app 是应用层：用例编排，只依赖领域层的接口。
//
// 只做 DDD 基本分层，不做 CQRS：没有读写模型分离，查询与写入都走同一个仓储。
package app

import "i3/fee3/domain"

// Gateway 承接接口层的调用，把一次请求编排成领域操作。
type Gateway struct {
	store domain.RecordStore
}

// NewGateway 装配应用层。
func NewGateway(store domain.RecordStore) *Gateway {
	return &Gateway{store: store}
}

// Result 是一次用例执行的结果。
type Result struct {
	API  string         `json:"api"`
	Data map[string]any `json:"data,omitempty"`
}

// Execute 执行一次写入型用例。
func (g *Gateway) Execute(api string, body map[string]any) Result {
	return Result{API: api, Data: g.store.Append(api, body)}
}

// Query 执行一次读取型用例。
func (g *Gateway) Query(api string) []map[string]any { return g.store.List(api) }
