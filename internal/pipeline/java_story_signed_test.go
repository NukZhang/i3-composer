package pipeline

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/codegen"
)

func TestIL2GM8SignedStoryPhase(t *testing.T) {
	dir := t.TempDir()
	p := &Pipeline{Work: dir, Store: artifacts.New(filepath.Join(dir, "blob"))}
	in, plan := syntheticJavaList(t, p, false, false)
	in.ADText += "\n| POST `/api/auth/login`、GET `/api/auth/me` | HMAC Bearer 签名凭证 |"
	in.Story.PRD += "\nR-01 可以查询本人记录，R-02 和 R-03 可以查全量。"
	in.Story.Backlog = "## US-44 项目清单\n- R-02/R-03 读取全部项目清单。"
	in.Story.Versions["backlog"] = "1.0.1"
	in.Accept = []string{"R-02/R-03 读取全部项目清单", "R-01 登录后只读身份", "数据库无记录时返回空清单", "匿名访问拒绝"}
	plan.Roles = map[string]string{"R-01": "deny", "R-02": "all", "R-03": "all"}
	plan.Cases = []codegen.JavaListCase{
		{AC: 1, Role: "R-02", Status: 200, IDs: []string{"P1", "P2"}},
		{AC: 1, Role: "R-03", Status: 200, IDs: []string{"P1", "P2"}},
		{AC: 2, Role: "R-01", Status: 403, IDs: []string{}},
		{AC: 3, Role: "R-03", Status: 200, IDs: []string{}, EmptyTable: true},
		{AC: 4, Status: 401, IDs: []string{}},
	}
	setAT := func(p codegen.JavaListPlan) {
		setSyntheticAT(t, &in, p)
		in.Story.AT = "| 阶段验收 | R-01 登录和读取本人身份 | 拒绝返回业务数据 |\n" + in.Story.AT
	}
	setAT(plan)
	files, _, err := p.JavaStoryCode(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	if app := files["frontend/src/App.vue"]; !strings.Contains(app, `/api/auth/me`) || strings.Contains(app, "/api/i3-session/login") {
		t.Fatal("签名应用未按 AD 同步登录与当前身份入口")
	}
	receipt := files["docs/story-inputs/project.json"]
	if !strings.Contains(receipt, `"phaseRules"`) || !strings.Contains(receipt, `"R-01": "deny"`) {
		t.Fatal("生成证据没有保留阶段授权限制")
	}
	plan.Roles["R-01"] = "id"
	setAT(plan)
	if output, _, err := p.JavaStoryCode(t.Context(), in); err == nil || len(output) != 0 || !strings.Contains(err.Error(), "阶段验收范围") {
		t.Fatalf("旧 PRD 的读取范围不得覆盖阶段收窄：%v", err)
	}
	plan.Roles["R-01"] = "deny"
	plan.Roles["R-04"] = "all"
	setAT(plan)
	if output, _, err := p.JavaStoryCode(t.Context(), in); err == nil || len(output) != 0 || !strings.Contains(err.Error(), "未确认的角色") {
		t.Fatalf("模型方案不得增加阶段未授权的角色：%v", err)
	}
	delete(plan.Roles, "R-04")
	setAT(plan)
	in.Story.BaseCode = files
	if updated, _, err := p.JavaStoryCode(t.Context(), in); err != nil || updated["frontend/src/App.vue"] != files["frontend/src/App.vue"] {
		t.Fatalf("签名 Story 整改应复用同一会话契约：%v", err)
	}
	if output := os.Getenv("IL2GM8_OUTPUT"); output != "" {
		built, err := p.Code(t.Context(), in)
		if err != nil {
			t.Fatal(err)
		}
		assertIL2GM8TestAndBuild(t, p, "signed-project", output, built, 6)
	}
}
