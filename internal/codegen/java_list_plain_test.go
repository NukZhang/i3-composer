package codegen

import (
	"strings"
	"testing"
)

func TestSignedCollectionFromPlainStory(t *testing.T) {
	src := JavaListSources{
		Story: "US-09", Title: "库存清单", Data: []string{"stock.item_id", "stock.item_name"},
		PRD:       "R-10 可登录。R-11 和 R-12 有权读取清单。",
		AD:        "POST /api/auth/login、GET /api/auth/me 使用 HMAC Bearer。GET /api/stocks 查询库存。",
		Backlog:   "## US-09 库存清单\n- 验收口径：R-11 和 R-12 可查看全部库存清单，显示编号、名称。GET /api/stocks",
		Prototype: `<div class="page-title">库存清单</div><table><th>说明</th></table><script>const html="<table><th>编号</th><th>名称</th><td>${x.id}</td><td>${x.name}</td></table>"</script>`,
		AT:        "| R-11 和 R-12 登录打开清单，至少 3 条 | 看到全部库存清单 |\n| 阶段一 R-10 登录确认身份 | 拒绝读取清单 |\n| 匿名访问 | 匿名返回 401 |\n| 零行查询 | 返回空集合 |",
		Accept:    []string{"R-11 和 R-12 请求 GET /api/stocks 看到全部库存清单", "页面显示编号、名称", "R-10 无权访问，返回 403", "匿名返回 401", "零行时返回空集合"},
	}
	p, ok, err := JavaListFromDocuments(src)
	if err != nil || !ok || p.Route != "/api/stocks" || p.Key != "item_id" || len(p.Rows) != 3 || len(p.Cases) != 5 || p.Roles["R-10"] != "deny" {
		t.Fatalf("解析清单失败 %+v %v", p, err)
	}
	for i, change := range []func(*JavaListSources){
		func(s *JavaListSources) { s.Backlog = strings.ReplaceAll(s.Backlog, "全部", "所属部门全部") },
		func(s *JavaListSources) { s.Backlog += "-other" },
		func(s *JavaListSources) { s.AT = "## US-10 其他故事\n" + s.AT },
		func(s *JavaListSources) { s.Accept = append(s.Accept, "删除记录") },
		func(s *JavaListSources) { s.Accept = []string{"查询全部库存清单并导出"} },
	} {
		altered := src
		change(&altered)
		if _, ok, _ := JavaListFromDocuments(altered); ok {
			t.Fatal("误用其他范围、接口、用例或操作",i)
		}
	}
}
