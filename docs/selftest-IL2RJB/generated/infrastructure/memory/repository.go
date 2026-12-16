// Package memory 是仓储的内存实现：单测与本地演示能跑通，不连真库。
package memory

import (
	"fmt"
	"sync"

	"i3/fee3/domain"
)

// Repo 实现领域层的 RecordStore：按接口名字记下每一次写入。
type Repo struct {
	mu      sync.Mutex
	records map[string][]map[string]any
}

// New 造一个空的仓储。
func New() *Repo {
	return &Repo{records: map[string][]map[string]any{}}
}

var _ domain.RecordStore = (*Repo)(nil)

// Append 把一次写入记在接口名字下，返回本次写入的条目。
func (r *Repo) Append(api string, body map[string]any) map[string]any {
	r.mu.Lock()
	defer r.mu.Unlock()
	row := make(map[string]any, len(body)+1)
	for k, v := range body {
		row[k] = v
	}
	row["api"] = api
	r.records[api] = append(r.records[api], row)
	return row
}

// List 列出某个接口写入过的条目。
func (r *Repo) List(api string) []map[string]any {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]map[string]any, len(r.records[api]))
	copy(out, r.records[api])
	return out
}

// Entity1Repo 是「账单」的内存仓储。
type Entity1Repo struct {
	mu   sync.Mutex
	rows map[string]domain.Entity1
}

// NewEntity1Repo 造一个空的「账单」仓储。
func NewEntity1Repo() *Entity1Repo {
	return &Entity1Repo{rows: map[string]domain.Entity1{}}
}

var _ domain.Entity1Repository = (*Entity1Repo)(nil)

// Save 留下一条「账单」。
func (r *Entity1Repo) Save(entity domain.Entity1) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rows[fmt.Sprintf("%v", entity)] = entity
	return nil
}

// All 返回全部「账单」。
func (r *Entity1Repo) All() []domain.Entity1 {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]domain.Entity1, 0, len(r.rows))
	for _, v := range r.rows {
		out = append(out, v)
	}
	return out
}

// Entity2Repo 是「户号」的内存仓储。
type Entity2Repo struct {
	mu   sync.Mutex
	rows map[string]domain.Entity2
}

// NewEntity2Repo 造一个空的「户号」仓储。
func NewEntity2Repo() *Entity2Repo {
	return &Entity2Repo{rows: map[string]domain.Entity2{}}
}

var _ domain.Entity2Repository = (*Entity2Repo)(nil)

// Save 留下一条「户号」。
func (r *Entity2Repo) Save(entity domain.Entity2) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rows[fmt.Sprintf("%v", entity)] = entity
	return nil
}

// All 返回全部「户号」。
func (r *Entity2Repo) All() []domain.Entity2 {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]domain.Entity2, 0, len(r.rows))
	for _, v := range r.rows {
		out = append(out, v)
	}
	return out
}
