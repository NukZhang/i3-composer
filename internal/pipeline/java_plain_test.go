package pipeline

import (
	"os"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/domain"
)

func TestIL2GM8PlainDocuments(t *testing.T) {
	for _, tc := range []struct{ table, title, scope, id string }{
		{"asset", "资产清单", "team_id", "A"},
		{"asset", "资产清单", "zone_id", "B"},
		{"supplier", "供应商清单", "team_id", "A"},
	} {
		t.Run(tc.table+"-"+tc.scope, func(t *testing.T) {
			p := &Pipeline{Work: t.TempDir(), Store: artifacts.New(t.TempDir())}
			in, _ := syntheticJavaList(t, p, false, false)
			in.Title = tc.title
			in.Accept = []string{"按登录身份读取清单并校验正常、空、拒绝"}
			route := "/api/" + tc.table + "s"
			in.ADText += "\n" + tc.table + " 所有字段均为文本。\nGET " + route + " 查询 " + tc.table + "，id=编号（文本主键）、name=名称、team_id=团队、zone_id=区域。"
			in.Story.Data = []string{tc.table + ".id", tc.table + ".name", tc.table + ".team_id", tc.table + ".zone_id"}
			in.Story.PRD = tc.title + "。角色 ADMIN 可读取全部清单。角色 READER 只能读取 " + tc.scope + " 等于本人账号的清单。角色 BLOCKED 无权读取清单。"
			in.Story.AT = "| 会话角色 | 账号范围 | 操作 | 预期 |\n| --- | --- | --- | --- |\n| ADMIN | — | 读取清单 | HTTP 200，仅返回 `A`、`B` |\n| READER | east | 读取清单 | HTTP 200，仅返回 `" + tc.id + "` |\n| READER | west | 读取清单 | HTTP 200，空清单 |\n| BLOCKED | — | 读取清单 | HTTP 403，拒绝访问 |"
			digest, _, err := p.Store.Put([]byte("<h1>" + tc.title + "</h1><table><th>编号</th><th>名称</th><th>团队</th><th>区域</th></table>"))
			if err != nil {
				t.Fatal(err)
			}
			in.ProtoDigest = digest
			in.Story.Versions["protoDigest"] = digest
			files, _, err := p.JavaStoryCode(t.Context(), in)
			if err != nil {
				t.Fatal(err)
			}
			var body string
			for path, b := range files {
				body += path + "\n" + b
			}
			for _, want := range []string{route, tc.title, tc.scope} {
				if !strings.Contains(body, want) {
					t.Fatal(want)
				}
			}
			if strings.Contains(strings.ToLower(body), "investment") {
				t.Fatal("混入投资样例")
			}
			if out := os.Getenv("IL2GM8_OUTPUT"); out != "" {
				assertIL2GM8TestAndBuild(t, p, tc.table+"-"+tc.scope, out, files, 4)
			}
			in.ADContract = &domain.ADContract{Confirmed: true, APIs: []domain.ADAPI{{Method: "GET", Path: route + "-other"}}}
			if _, _, err := p.JavaStoryCode(t.Context(), in); err == nil || !strings.Contains(err.Error(), "AD 接口契约") {
				t.Fatal("接口与已确认的契约不符", err)
			}
			in.ADContract = nil
			in.Story.PRD = tc.title
			if _, _, err := p.JavaStoryCode(t.Context(), in); err == nil {
				t.Fatal("权限缺少依据时不应交付")
			}
		})
	}
}
