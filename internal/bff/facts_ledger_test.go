package bff

import (
	"net/http"
	"testing"

	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 隔离实例（LEDGER_PREFIX 非空）里，单元登记与发布批次写在共享账本上。
// /api/facts 读实例账本只会返回空表：页面看到「账本没有这条事实」，
// 而事实明明写成功了——flow 的「作废留下 unit.removed」就是这样红的。
func TestFactsReadsSharedLedgerForUnits(t *testing.T) {
	h := newHarness(t)
	// 本实例账本带前缀；共享账本（空前缀）是单元登记与发布批次所在。
	h.bff.Log = store.New(dapr.New(h.ds.URL), "fake", "iso/")
	shared := store.New(dapr.New(h.ds.URL), "fake")
	if _, err := shared.Append(t.Context(), unitsLog, store.FactUnitCreated, "PA", map[string]any{
		"id": "iso-u", "name": "隔离单元", "kind": "pbc", "proj": "p1",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := shared.Append(t.Context(), unitsLog, store.FactUnitRemoved, "PA", map[string]any{
		"id": "iso-u", "by": "PA", "why": "",
	}); err != nil {
		t.Fatal(err)
	}
	// 单元的制品事实在实例账本里：两个口各读各的，不能互相顶替。
	if _, err := h.bff.Log.Append(t.Context(), "iso-u", store.FactItemCreated, "BA", store.Item{
		ID: "US-01", Title: "隔离单元的工作项", Kind: "Story", PBC: "iso-u",
	}); err != nil {
		t.Fatal(err)
	}

	resp, body := h.do(t, http.MethodGet, "/api/facts?pbc=units", nil, RolePA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("读单元账本：%d %v", resp.StatusCode, body)
	}
	list, _ := body["facts"].([]any)
	types := map[string]bool{}
	for _, raw := range list {
		if m, ok := raw.(map[string]any); ok {
			types[m["type"].(string)] = true
		}
	}
	if !types[store.FactUnitCreated] || !types[store.FactUnitRemoved] {
		t.Fatalf("单元登记要读共享账本：%v", types)
	}

	resp, body = h.do(t, http.MethodGet, "/api/facts?pbc=iso-u", nil, RolePA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("读单元事实：%d %v", resp.StatusCode, body)
	}
	list, _ = body["facts"].([]any)
	if len(list) == 0 {
		t.Fatalf("单元自己的事实仍要读实例账本：%v", body)
	}
	first, _ := list[0].(map[string]any)
	if first["type"] != store.FactItemCreated {
		t.Fatalf("实例账本里应有那条工作项：%v", first)
	}
}
