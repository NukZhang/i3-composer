package app_test

import (
	"testing"

	"i3/fee3/app"
	"i3/fee3/infrastructure/memory"
)

// 用例层只依赖领域接口：换成内存实现就能跑一遍写入与查询。
func TestGatewayExecuteThenQuery(t *testing.T) {
	g := app.NewGateway(memory.New())
	api := "POST /api/demo"
	g.Execute(api, map[string]any{"id": "1"})
	items := g.Query(api)
	if len(items) != 1 || items[0]["id"] != "1" {
		t.Fatalf("写入后应能查到同一接口的记录：%v", items)
	}
}
