package bff

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

func TestImportBacklogMarkdownAndIncrementalReplay(t *testing.T) {
	h := newHarness(t)
	if resp, out := h.do(t, http.MethodPost, "/api/units", map[string]any{
		"id": "gov", "name": "智慧监管平台", "kind": "pbc", "proj": "p1",
	}, RolePA); resp.StatusCode != http.StatusCreated {
		t.Fatalf("创建测试单元失败：%d %v", resp.StatusCode, out)
	}

	v1MD := `# 智慧监管平台 · Backlog

## US-01 国企资产台账总览 [5pt] @x-fe
- 验收口径：当监管人员按集团筛选资产时，则应返回汇总指标与穿透明细。
- [ ] T-011 资产总览统计接口 [3pt] @x-fe
- [ ] T-012 股权穿透树组件 [2pt] @x-ui

## 人负责的任务（不挂在 Story 下）
- [ ] T-101 确认数据脱敏分级清单 [2pt] @BA
`
	resp, out := h.do(t, http.MethodPost, "/api/backlog/import?pbc=gov", map[string]any{
		"file":            "智慧监管平台-backlog.md",
		"text":            v1MD,
		"note":            "导入初版 backlog.md",
		"defaultData":     []string{"fg_01_invest", "fg_02_version"},
		"defaultAcceptBy": "BA 业务",
		"defaultComplyBy": "SA 系统",
	}, RoleBA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("首次导入状态码=%d，期望 201，返回=%v", resp.StatusCode, out)
	}
	if out["version"] != "1.0.1" || out["file"] != "智慧监管平台-backlog.md" {
		t.Fatalf("版本或文件名不符：%v", out)
	}
	summary := out["summary"].(map[string]any)
	if summary["stories"].(float64) != 1 || summary["tasks"].(float64) != 2 || summary["looseTasks"].(float64) != 1 || summary["added"].(float64) != 4 {
		t.Fatalf("汇总不符：%v", summary)
	}

	// 让 US-01 进入执行中，验证增量再导入不会覆盖执行中工作项。
	if _, err := h.st.Append(context.Background(), "gov", store.FactItemRunStarted, "DA", map[string]any{"id": "US-01"}); err != nil {
		t.Fatalf("写入执行中事实失败：%v", err)
	}

	v2MD := `# 智慧监管平台 · Backlog v2

## US-01 试图改写已执行 Story 标题 [9pt] @PA
- [ ] T-011 资产总览统计接口（支持按行业汇总） [4pt] @x-fe
- [ ] T-012 股权穿透树组件 [2pt] @x-ui
- [ ] T-013 导出穿透清单 [2pt] @x-qa

## 人负责的任务
- [ ] T-101 确认数据脱敏分级清单 [2pt] @BA
`
	resp2, out2 := h.do(t, http.MethodPost, "/api/backlog/import?pbc=gov", map[string]any{
		"file": "智慧监管平台-backlog-v2.md",
		"text": v2MD,
	}, RolePA)
	if resp2.StatusCode != http.StatusCreated {
		t.Fatalf("增量导入状态码=%d，期望 201，返回=%v", resp2.StatusCode, out2)
	}
	if out2["version"] != "1.0.2" {
		t.Fatalf("增量版本=%v，期望 1.0.2", out2["version"])
	}
	s2 := out2["summary"].(map[string]any)
	if s2["added"].(float64) != 1 || s2["updated"].(float64) != 1 || s2["kept"].(float64) != 1 || s2["unchanged"].(float64) != 2 {
		t.Fatalf("增量统计不符：%v", s2)
	}

	// 从账本完整重放投影核对：文档 2 版、US-01 保留原标题与 running 状态、T-011 更新、T-013 新增。
	facts, err := h.st.Load(context.Background(), "gov")
	if err != nil {
		t.Fatalf("读取账本失败：%v", err)
	}
	view, err := store.Project("gov", facts)
	if err != nil {
		t.Fatalf("重放投影失败：%v", err)
	}
	bkVers := view.Versions[domain.Backlog]
	if len(bkVers) != 2 || bkVers[0].St != domain.StSuperseded || bkVers[1].V != "1.0.2" || bkVers[1].St != domain.StDraft {
		t.Fatalf("Backlog 版本线状态不符：%+v", bkVers)
	}
	if us01 := view.Items["US-01"]; us01 == nil || us01.Title != "国企资产台账总览" || us01.Run != "running" || us01.PT != 5 ||
		len(us01.Data) != 2 || us01.AcceptBy != "BA 业务" || us01.ComplyBy != "SA 系统" {
		t.Fatalf("已执行中的 US-01 应保留原值及导入默认准入字段：%+v", us01)
	}
	if t011 := view.Items["T-011"]; t011 == nil || t011.Title != "资产总览统计接口（支持按行业汇总）" || t011.PT != 4 {
		t.Fatalf("未开始的 T-011 应被更新：%+v", t011)
	}
	if t013 := view.Items["T-013"]; t013 == nil || t013.Parent != "US-01" || t013.Owner != "x-qa" {
		t.Fatalf("新增的 T-013 投影不符：%+v", t013)
	}
}

func TestImportBacklogMarkdownDocOnlyAndRejections(t *testing.T) {
	h := newHarness(t)
	if resp, out := h.do(t, http.MethodPost, "/api/units", map[string]any{
		"id": "gov", "name": "智慧监管平台", "kind": "pbc", "proj": "p1",
	}, RolePA); resp.StatusCode != http.StatusCreated {
		t.Fatalf("创建测试单元失败：%d %v", resp.StatusCode, out)
	}

	// 仅存文档不同步工作项
	resp, out := h.do(t, http.MethodPost, "/api/backlog/import?pbc=gov", map[string]any{
		"file":           "draft.md",
		"text":           "## US-99 仅作文档备份 [3pt] @BA\n",
		"syncProjection": false,
	}, RoleBA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("仅存文档状态码=%d，返回=%v", resp.StatusCode, out)
	}
	facts, _ := h.st.Load(context.Background(), "gov")
	view, _ := store.Project("gov", facts)
	if len(view.Items) != 0 || len(view.Versions[domain.Backlog]) != 1 {
		t.Fatalf("仅存文档不应创建工作项：items=%d versions=%d", len(view.Items), len(view.Versions[domain.Backlog]))
	}

	cases := []struct {
		name   string
		path   string
		body   map[string]any
		status int
		substr string
	}{
		{"缺少单元参数", "/api/backlog/import", map[string]any{"file": "a.md", "text": "# x"}, 400, "pbc"},
		{"不存在的单元", "/api/backlog/import?pbc=nope", map[string]any{"file": "a.md", "text": "# x"}, 404, "不存在"},
		{"非 md 文件名", "/api/backlog/import?pbc=gov", map[string]any{"file": "a.docx", "text": "# x"}, 400, "只接受 .md"},
		{"空内容", "/api/backlog/import?pbc=gov", map[string]any{"file": "a.md", "text": "   \n"}, 400, "空白"},
		{"重复工作项编号", "/api/backlog/import?pbc=gov", map[string]any{"file": "a.md", "text": "## US-01 A [1pt]\n- [ ] T-1 x\n- [ ] T-1 y\n"}, 400, "重复"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, res := h.do(t, http.MethodPost, tc.path, tc.body, RoleBA)
			if r.StatusCode != tc.status {
				t.Fatalf("状态码=%d，期望 %d，返回=%v", r.StatusCode, tc.status, res)
			}
			msg, _ := res["error"].(string)
			if tc.substr != "" && !strings.Contains(msg, tc.substr) {
				t.Fatalf("错误信息=%q，期望包含 %q", msg, tc.substr)
			}
		})
	}
}
