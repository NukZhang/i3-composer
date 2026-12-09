package bff

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

func TestItemGuidanceAssistAndDecisionsFlow(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()

	// 1. 创建项目、保存 BRD、创建单元，并导入一份缺少数据范围与责任人的 backlog.md。
	if resp, out := h.do(t, http.MethodPost, "/api/units", map[string]any{
		"id": "pbc-gz", "name": "智慧监管平台", "kind": "pbc", "proj": "p1",
	}, RolePA); resp.StatusCode != http.StatusCreated {
		t.Fatalf("创建测试单元失败：%d %v", resp.StatusCode, out)
	}
	if _, err := h.st.Append(ctx, unitsLog, store.FactBRDSaved, "BA", map[string]any{
		"proj": "p1", "v": "0.3", "text": "投资六表元数据建模",
	}); err != nil {
		t.Fatalf("写 BRD 失败：%v", err)
	}

	md := strings.Join([]string{
		"# 智慧监管平台 · Backlog",
		"## US-01 投资六表元数据建模与达梦 DM8 数据库迁移 [8pt] @x-fe",
		"- 验收口径：当系统初始化达梦 DM8 或 H2 时，则应幂等创建 FG-01/02/03 表并保持字段一致。",
		"- [ ] T-011 迁移脚本 [2pt] @x-fe",
	}, "\n")
	if resp, out := h.do(t, http.MethodPost, "/api/backlog/import?pbc=pbc-gz", map[string]any{
		"file": "backlog.md", "text": md, "syncProjection": true,
	}, RoleBA); resp.StatusCode != http.StatusCreated {
		t.Fatalf("导入 backlog.md 失败：%d %v", resp.StatusCode, out)
	}

	// 2. GET /api/items/US-01 应返回 guidance（包含 BRD 就绪、fg_01~fg_03 候选数据范围与 admit 待办）。
	resp, raw := h.do(t, http.MethodGet, "/api/items/US-01?pbc=pbc-gz", nil, RoleBA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET item 失败：%d %v", resp.StatusCode, raw)
	}
	b, _ := json.Marshal(raw)
	var detail struct {
		Guidance domain.ItemGuidance `json:"guidance"`
		Notes    []store.ItemNote    `json:"notes"`
	}
	if err := json.Unmarshal(b, &detail); err != nil {
		t.Fatalf("解析 item 详情失败：%v", err)
	}
	if detail.Guidance.PendingDecision == nil || detail.Guidance.PendingDecision.Kind != "admit" {
		t.Fatalf("应返回 admit 待办，实际为 %+v", detail.Guidance.PendingDecision)
	}
	if !slices.Contains(detail.Guidance.Suggestions.Data, "fg_01") {
		t.Fatalf("应识别候选表 fg_01，实际为 %v", detail.Guidance.Suggestions.Data)
	}
	var brdReady bool
	for _, d := range detail.Guidance.Docs {
		if d.Key == "brd" && d.Ready && d.Version == "0.3" {
			brdReady = true
		}
	}
	if !brdReady {
		t.Fatalf("应展示 BRD v0.3 就绪，实际 docs=%+v", detail.Guidance.Docs)
	}

	// 3. GET /api/item-decisions 应聚合出 US-01 的 admit 待办且标记可一键发起。
	decRespHTTP, decRaw := h.do(t, http.MethodGet, "/api/item-decisions", nil, RoleBA)
	if decRespHTTP.StatusCode != http.StatusOK {
		t.Fatalf("GET item-decisions 失败：%d %v", decRespHTTP.StatusCode, decRaw)
	}
	db, _ := json.Marshal(decRaw)
	var decResp struct {
		Items []itemDecisionTodo `json:"items"`
	}
	if err := json.Unmarshal(db, &decResp); err != nil {
		t.Fatalf("解析 item-decisions 失败：%v", err)
	}
	var found bool
	for _, row := range decResp.Items {
		if row.PBC == "pbc-gz" && row.ItemID == "US-01" && row.Decision.Kind == "admit" && row.CanQuickRun {
			found = true
		}
	}
	if !found {
		t.Fatalf("未在 /api/item-decisions 中找到 US-01 可一键发起的 admit 待办：%+v", decResp.Items)
	}

	// 4. POST /api/items/US-01/assist 发送自然语言消息（带行内字段）应落 item.note 并自动提取准入字段。
	noteHTTP, noteRaw := h.do(t, http.MethodPost, "/api/items/US-01/assist?pbc=pbc-gz", map[string]any{
		"action": "note",
		"mode":   "steer",
		"text":   "补充表与验收人：\n数据范围：dm8.fg_01_invest, dm8.fg_02_partner\n验收人：BA 业务",
	}, RoleBA)
	if noteHTTP.StatusCode != http.StatusOK {
		t.Fatalf("assist note 失败：%d %v", noteHTTP.StatusCode, noteRaw)
	}
	nb, _ := json.Marshal(noteRaw)
	var noteResp struct {
		InputsUpdated bool             `json:"inputsUpdated"`
		Notes         []store.ItemNote `json:"notes"`
	}
	if err := json.Unmarshal(nb, &noteResp); err != nil {
		t.Fatalf("解析 assist note 失败：%v", err)
	}
	if !noteResp.InputsUpdated || len(noteResp.Notes) < 2 {
		t.Fatalf("assist note 应落用户与系统两条消息并更新准入输入：%+v", noteResp)
	}

	// 5. POST /api/items/US-01/assist (admit_and_run) 补齐最后一项合规背责人并一步发起 workflow。
	runHTTP, runRaw := h.do(t, http.MethodPost, "/api/items/US-01/assist?pbc=pbc-gz", map[string]any{
		"action":   "admit_and_run",
		"complyBy": "SA 系统",
		"text":     "合规由 SA 系统负责，请立即发起",
	}, RoleBA)
	if runHTTP.StatusCode != http.StatusAccepted {
		t.Fatalf("assist admit_and_run 期望 202，实际 %d body=%v", runHTTP.StatusCode, runRaw)
	}
	if runRaw["instance"] == nil || runRaw["instance"] == "" {
		t.Fatalf("admit_and_run 应返回真实 workflow 实例号：%v", runRaw)
	}

	// 6. 验证全账本重放后 notes 与输入完整保留。
	facts, err := h.st.Load(ctx, "pbc-gz")
	if err != nil {
		t.Fatalf("加载账本失败：%v", err)
	}
	replayed, err := store.Project("pbc-gz", facts)
	if err != nil {
		t.Fatalf("重放账本失败：%v", err)
	}
	it := replayed.Items["US-01"]
	if it == nil || it.ComplyBy != "SA 系统" || len(it.Notes) < 4 {
		t.Fatalf("重放后 US-01 状态或协作消息不完整：%+v", it)
	}
}
