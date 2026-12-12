package bff

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/zhangkun/i3-composer/internal/store"
)

func setupCRUDUnit(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t)
	if resp, out := h.do(t, http.MethodPost, "/api/units", map[string]any{
		"id": "crud", "name": "Backlog 增删改测试单元", "kind": "pbc", "proj": "p1",
	}, RolePA); resp.StatusCode != http.StatusCreated {
		t.Fatalf("创建测试单元失败：%d %v", resp.StatusCode, out)
	}
	return h
}

func appendTestItem(t *testing.T, h *harness, unit string, it store.Item) {
	t.Helper()
	if it.PBC == "" {
		it.PBC = unit
	}
	if _, err := h.st.Append(context.Background(), unit, store.FactItemCreated, "BA", store.ItemCreated{Item: it}); err != nil {
		t.Fatalf("写入测试工作项 %s 失败：%v", it.ID, err)
	}
}

func TestUpdateUnstartedItemAllFieldsAndReplay(t *testing.T) {
	h := setupCRUDUnit(t)
	appendTestItem(t, h, "crud", store.Item{
		ID: "US-01", Title: "原标题", PT: 3, St: "todo", Owner: "—", Kind: "Story",
		Type: "feature", Mode: "fast", Env: "test", Run: "idea",
		Accept: []string{"旧口径"}, Data: []string{"old.table"}, AcceptBy: "旧BA", ComplyBy: "旧SA",
	})
	appendTestItem(t, h, "crud", store.Item{
		ID: "T-011", Title: "未开始子任务", PT: 1, St: "todo", Owner: "x-fe", Kind: "Task",
		Parent: "US-01", Type: "task", Mode: "fast", Env: "test", Run: "idea",
	})

	// 1. 全字段修改未开始 Story（包含 title/pt/owner/type/mode/accept/data/acceptBy/complyBy）。
	resp, out := h.do(t, http.MethodPatch, "/api/items/US-01?pbc=crud", map[string]any{
		"title":    "修改后的完整标题",
		"pt":       8,
		"owner":    "x-fe",
		"type":     "defect",
		"mode":     "spec",
		"accept":   []string{"当提交支付单，则幂等落账", "当余额不足，则返回明确提示"},
		"data":     []string{"pay.order", "pay.ledger"},
		"acceptBy": "BA 业务验收",
		"complyBy": "SA 合规审计",
	}, RoleBA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH 未开始 Story 期望 200，实际 %d %v", resp.StatusCode, out)
	}

	// 2. 验证账本追加事实与投影回放 100% 一致。
	facts, err := h.st.Load(context.Background(), "crud")
	if err != nil {
		t.Fatalf("读取账本失败：%v", err)
	}
	var updatedFacts int
	for _, f := range facts {
		if f.Type == store.FactItemUpdated {
			updatedFacts++
		}
	}
	if updatedFacts != 1 {
		t.Fatalf("应追加 1 条 item.updated 事实，实际 %d", updatedFacts)
	}
	v, err := store.Project("crud", facts)
	if err != nil {
		t.Fatalf("投影回放失败：%v", err)
	}
	it := v.Items["US-01"]
	if it == nil {
		t.Fatalf("投影中缺少 US-01")
	}
	if it.Title != "修改后的完整标题" || it.PT != 8 || it.Owner != "x-fe" || it.Type != "defect" || it.Mode != "spec" {
		t.Fatalf("基础字段回放不符：%+v", it)
	}
	if !slices.Equal(it.Accept, []string{"当提交支付单，则幂等落账", "当余额不足，则返回明确提示"}) ||
		!slices.Equal(it.Data, []string{"pay.order", "pay.ledger"}) ||
		it.AcceptBy != "BA 业务验收" || it.ComplyBy != "SA 合规审计" {
		t.Fatalf("准入字段回放不符：%+v", it)
	}
	if it.Run != "idea" || it.St != "todo" || it.Step != 0 {
		t.Fatalf("修改元信息不得改动交付状态：run=%q st=%q step=%d", it.Run, it.St, it.Step)
	}

	// 3. 验证 GET /api/items/US-01 返回更新后的完整字段。
	getResp, getOut := h.do(t, http.MethodGet, "/api/items/US-01?pbc=crud", nil, RoleBA)
	if getResp.StatusCode != http.StatusOK {
		t.Fatalf("GET 更新后工作项失败：%d %v", getResp.StatusCode, getOut)
	}
	itemMap := getOut["item"].(map[string]any)
	if itemMap["t"] != "修改后的完整标题" || itemMap["pt"].(float64) != 8 ||
		itemMap["owner"] != "x-fe" || itemMap["type"] != "defect" || itemMap["mode"] != "spec" ||
		itemMap["acceptBy"] != "BA 业务验收" || itemMap["complyBy"] != "SA 合规审计" {
		t.Fatalf("GET /api/items/US-01 字段不符：%v", itemMap)
	}

	// 4. 验证显式清空可选字段（accept / data / acceptBy / complyBy）。
	clearResp, clearOut := h.do(t, http.MethodPatch, "/api/items/US-01?pbc=crud", map[string]any{
		"title":    "清空可选字段测试",
		"accept":   []string{},
		"data":     []string{},
		"acceptBy": "",
		"complyBy": "",
	}, RolePA)
	if clearResp.StatusCode != http.StatusOK {
		t.Fatalf("清空可选字段期望 200，实际 %d %v", clearResp.StatusCode, clearOut)
	}
	facts2, _ := h.st.Load(context.Background(), "crud")
	v2, _ := store.Project("crud", facts2)
	it2 := v2.Items["US-01"]
	if len(it2.Accept) != 0 || len(it2.Data) != 0 || it2.AcceptBy != "" || it2.ComplyBy != "" {
		t.Fatalf("显式清空的可选字段应回放为空：%+v", it2)
	}

	// 5. 私有账本越权 403、不存在 404、空标题 / 超界点数 / 非法类型 400。
	if r, _ := h.do(t, http.MethodPatch, "/api/items/US-01?pbc="+store.DispatchLedger("g1"), map[string]any{"title": "越权"}, RoleBA); r.StatusCode != http.StatusForbidden {
		t.Fatalf("私有账本 PATCH 期望 403，实际 %d", r.StatusCode)
	}
	if r, _ := h.do(t, http.MethodPatch, "/api/items/US-99?pbc=crud", map[string]any{"title": "不存在"}, RoleBA); r.StatusCode != http.StatusNotFound {
		t.Fatalf("不存在工作项 PATCH 期望 404，实际 %d", r.StatusCode)
	}
	for name, body := range map[string]map[string]any{
		"空标题":  {"title": "   "},
		"点数越界": {"title": "合法标题", "pt": 120},
		"非法类型": {"title": "合法标题", "type": "unknown-type"},
		"非法模式": {"title": "合法标题", "mode": "turbo"},
	} {
		if r, out := h.do(t, http.MethodPatch, "/api/items/US-01?pbc=crud", body, RoleBA); r.StatusCode != http.StatusBadRequest {
			t.Fatalf("%s PATCH 期望 400，实际 %d %v", name, r.StatusCode, out)
		}
	}
}

func TestDeleteUnstartedStoryCascadesAndRemovesFromAllViews(t *testing.T) {
	h := setupCRUDUnit(t)
	appendTestItem(t, h, "crud", store.Item{
		ID: "US-01", Title: "待删 Story", PT: 5, St: "todo", Owner: "BA", Kind: "Story",
		Type: "feature", Mode: "fast", Env: "test", Run: "idea",
	})
	appendTestItem(t, h, "crud", store.Item{
		ID: "T-011", Title: "待删子任务 1", PT: 2, St: "todo", Owner: "x-fe", Kind: "Task",
		Parent: "US-01", Type: "task", Mode: "fast", Env: "test", Run: "idea",
	})
	appendTestItem(t, h, "crud", store.Item{
		ID: "T-012", Title: "待删子任务 2", PT: 3, St: "todo", Owner: "x-qa", Kind: "Task",
		Parent: "US-01", Type: "task", Mode: "fast", Env: "test", Run: "idea",
	})
	appendTestItem(t, h, "crud", store.Item{
		ID: "US-02", Title: "保留 Story", PT: 3, St: "todo", Owner: "BA", Kind: "Story",
		Type: "feature", Mode: "fast", Env: "test", Run: "idea",
	})
	appendTestItem(t, h, "crud", store.Item{
		ID: "T-021", Title: "可单独删除的子任务", PT: 1, St: "todo", Owner: "x-fe", Kind: "Task",
		Parent: "US-02", Type: "task", Mode: "fast", Env: "test", Run: "idea",
	})

	// 私有账本越权 403、不存在 404。
	if r, _ := h.do(t, http.MethodDelete, "/api/items/US-01?pbc="+store.DispatchLedger("g1"), nil, RoleBA); r.StatusCode != http.StatusForbidden {
		t.Fatalf("私有账本 DELETE 期望 403，实际 %d", r.StatusCode)
	}
	if r, _ := h.do(t, http.MethodDelete, "/api/items/US-99?pbc=crud", nil, RoleBA); r.StatusCode != http.StatusNotFound {
		t.Fatalf("不存在工作项 DELETE 期望 404，实际 %d", r.StatusCode)
	}

	// 1. 删除独立未开始子任务 T-021，不影响父 Story US-02。
	delChildResp, delChildOut := h.do(t, http.MethodDelete, "/api/items/T-021?pbc=crud", nil, RoleBA)
	if delChildResp.StatusCode != http.StatusOK {
		t.Fatalf("删除未开始子任务期望 200，实际 %d %v", delChildResp.StatusCode, delChildOut)
	}

	// 2. 删除未开始 Story US-01（含 2 个未开始子任务）。
	delResp, delOut := h.do(t, http.MethodDelete, "/api/items/US-01?pbc=crud", nil, RoleBA)
	if delResp.StatusCode != http.StatusOK {
		t.Fatalf("删除未开始 Story 期望 200，实际 %d %v", delResp.StatusCode, delOut)
	}
	if delOut["deleted"] != true {
		t.Fatalf("DELETE 返回缺少 deleted=true：%v", delOut)
	}
	cascadeRaw, _ := delOut["cascadeIds"].([]any)
	if len(cascadeRaw) != 2 || cascadeRaw[0] != "T-011" || cascadeRaw[1] != "T-012" {
		t.Fatalf("级联删除子任务 ID 列表不符：%v", delOut["cascadeIds"])
	}

	// 3. 验证账本 append-only 且投影中 v.Items / v.ItemOrder 均已移除 US-01、T-011、T-012、T-021，仅保留 US-02。
	facts, err := h.st.Load(context.Background(), "crud")
	if err != nil {
		t.Fatalf("读取账本失败：%v", err)
	}
	var deletedFactCount int
	for _, f := range facts {
		if f.Type == store.FactItemDeleted {
			deletedFactCount++
		}
	}
	if deletedFactCount != 2 {
		t.Fatalf("应追加 2 条 item.deleted 事实，实际 %d", deletedFactCount)
	}
	v, err := store.Project("crud", facts)
	if err != nil {
		t.Fatalf("投影重放失败：%v", err)
	}
	if len(v.Items) != 1 || v.Items["US-02"] == nil {
		t.Fatalf("投影 v.Items 应仅剩 US-02，实际 %+v", v.Items)
	}
	if !slices.Equal(v.ItemOrder, []string{"US-02"}) {
		t.Fatalf("投影 v.ItemOrder 应仅剩 [US-02]，实际 %v", v.ItemOrder)
	}

	// 4. GET /api/items/{deletedId} 均返回 404。
	for _, deletedID := range []string{"US-01", "T-011", "T-012", "T-021"} {
		if r, _ := h.do(t, http.MethodGet, "/api/items/"+deletedID+"?pbc=crud", nil, RoleBA); r.StatusCode != http.StatusNotFound {
			t.Fatalf("已删除项 %s 的 GET /api/items 期望 404，实际 %d", deletedID, r.StatusCode)
		}
	}

	// 5. GET /api/state 不再包含已删除项。
	stateResp, stateOut := h.do(t, http.MethodGet, "/api/state?pbc=crud", nil, RoleBA)
	if stateResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/state 失败：%d %v", stateResp.StatusCode, stateOut)
	}
	stateItems := stateOut["items"].(map[string]any)
	if len(stateItems) != 1 || stateItems["US-02"] == nil {
		t.Fatalf("GET /api/state items 应仅含 US-02，实际 %v", stateItems)
	}

	// 6. GET /api/inbox 不再包含已删除项。
	inboxResp, inboxOut := h.do(t, http.MethodGet, "/api/inbox", nil, RoleBA)
	if inboxResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/inbox 失败：%d %v", inboxResp.StatusCode, inboxOut)
	}
	for _, raw := range inboxOut["items"].([]any) {
		m := raw.(map[string]any)
		if m["pbc"] == "crud" && m["id"] != "US-02" {
			t.Fatalf("GET /api/inbox 仍残留已删除项：%v", m)
		}
	}

	// 7. Super Agent list_items 与 get_unit_state 均不再返回已删除项。
	listOut, err := h.bff.toolListItems(context.Background(), RoleBA, `{"unitId":"crud"}`)
	if err != nil {
		t.Fatalf("Super Agent list_items 失败：%v", err)
	}
	rawList, _ := json.Marshal(listOut.Payload)
	var listPayload struct {
		Count int                     `json:"count"`
		Items []superAgentItemSummary `json:"items"`
	}
	if err := json.Unmarshal(rawList, &listPayload); err != nil {
		t.Fatal(err)
	}
	if listPayload.Count != 1 || len(listPayload.Items) != 1 || listPayload.Items[0].ID != "US-02" {
		t.Fatalf("Super Agent list_items 应仅剩 US-02，实际 %s", string(rawList))
	}

	unitStateOut, err := h.bff.toolGetUnitState(context.Background(), RoleBA, `{"unitId":"crud"}`)
	if err != nil {
		t.Fatalf("Super Agent get_unit_state 失败：%v", err)
	}
	rawUnitState, _ := json.Marshal(unitStateOut.Payload)
	var unitStatePayload struct {
		ItemSummary superAgentItemCounts    `json:"itemSummary"`
		Items       []superAgentItemSummary `json:"items"`
	}
	if err := json.Unmarshal(rawUnitState, &unitStatePayload); err != nil {
		t.Fatal(err)
	}
	if unitStatePayload.ItemSummary.Total != 1 || len(unitStatePayload.Items) != 1 || unitStatePayload.Items[0].ID != "US-02" {
		t.Fatalf("Super Agent get_unit_state 应仅剩 US-02，实际 %s", string(rawUnitState))
	}
}

func TestStartedItemsStrictlyReturn409OnPatchAndDelete(t *testing.T) {
	h := setupCRUDUnit(t)

	// 覆盖全部已开始状态：running / waiting / verified / tagged / blocked / failed / published /
	// st=doing / st=done / step>0 / version!="" / 未开始父 Story + 已开始子 Task / 已开始父 Story + 未开始子 Task。
	cases := []struct {
		name  string
		setup func()
		id    string
	}{
		{
			name: "running",
			id:   "US-RUN",
			setup: func() {
				appendTestItem(t, h, "crud", store.Item{ID: "US-RUN", Title: "执行中", St: "doing", Kind: "Story", Run: "running"})
			},
		},
		{
			name: "waiting",
			id:   "US-WAIT",
			setup: func() {
				appendTestItem(t, h, "crud", store.Item{ID: "US-WAIT", Title: "待打tag", St: "done", Kind: "Story", Run: "waiting", Step: 6})
			},
		},
		{
			name: "verified",
			id:   "US-VER",
			setup: func() {
				appendTestItem(t, h, "crud", store.Item{ID: "US-VER", Title: "已验证", St: "done", Kind: "Story", Run: "verified", Version: "1.0.1"})
			},
		},
		{
			name: "tagged",
			id:   "US-TAG",
			setup: func() {
				appendTestItem(t, h, "crud", store.Item{ID: "US-TAG", Title: "已打tag", St: "done", Kind: "Story", Run: "tagged", Tag: "v1.0.1", Version: "1.0.1"})
			},
		},
		{
			name: "blocked",
			id:   "US-BLK",
			setup: func() {
				appendTestItem(t, h, "crud", store.Item{ID: "US-BLK", Title: "受阻", St: "todo", Kind: "Story", Run: "blocked", Blocked: "等待接口"})
			},
		},
		{
			name: "failed",
			id:   "US-FAIL",
			setup: func() {
				appendTestItem(t, h, "crud", store.Item{ID: "US-FAIL", Title: "失败", St: "done", Kind: "Story", Run: "failed", Failed: "单测未通过"})
			},
		},
		{
			name: "published",
			id:   "US-PUB",
			setup: func() {
				appendTestItem(t, h, "crud", store.Item{ID: "US-PUB", Title: "已发布", St: "done", Kind: "Story", Run: "published", Tag: "v1.0.2", Version: "1.0.2"})
			},
		},
		{
			name: "step_gt_zero",
			id:   "US-STEP",
			setup: func() {
				appendTestItem(t, h, "crud", store.Item{ID: "US-STEP", Title: "已推进一步", St: "todo", Kind: "Story", Run: "idea", Step: 1})
			},
		},
		{
			name: "unstarted_parent_with_started_child",
			id:   "US-P1",
			setup: func() {
				appendTestItem(t, h, "crud", store.Item{ID: "US-P1", Title: "父 Story 看似未开始", St: "todo", Kind: "Story", Run: "idea"})
				appendTestItem(t, h, "crud", store.Item{ID: "T-P1-1", Title: "未开始子任务", St: "todo", Kind: "Task", Parent: "US-P1", Run: "idea"})
				appendTestItem(t, h, "crud", store.Item{ID: "T-P1-2", Title: "已开始子任务", St: "doing", Kind: "Task", Parent: "US-P1", Run: "running"})
			},
		},
		{
			name: "child_under_started_parent",
			id:   "T-P2-1",
			setup: func() {
				appendTestItem(t, h, "crud", store.Item{ID: "US-P2", Title: "已执行父 Story", St: "doing", Kind: "Story", Run: "running"})
				appendTestItem(t, h, "crud", store.Item{ID: "T-P2-1", Title: "父项已执行的子任务", St: "todo", Kind: "Task", Parent: "US-P2", Run: "idea"})
			},
		},
		{
			name: "live_ai_review_running",
			id:   "US-REV",
			setup: func() {
				appendTestItem(t, h, "crud", store.Item{ID: "US-REV", Title: "实时评审中", St: "todo", Kind: "Story", Run: "idea"})
				h.bff.setReviewStage("crud", "US-REV", "正在查证源码…")
			},
		},
		{
			name: "ai_delivery_run_record",
			id:   "US-AIRUN",
			setup: func() {
				appendTestItem(t, h, "crud", store.Item{ID: "US-AIRUN", Title: "已有 AI 交付运行记录", St: "todo", Kind: "Story", Run: "idea"})
				if _, err := h.st.Append(context.Background(), "crud", store.FactBacklogRunRequested, "BA", store.BacklogRunReservation{
					BacklogRunRequest: store.BacklogRunRequest{
						ID:               "run-01",
						ProjectID:        "p1",
						UnitID:           "crud",
						IncludedStoryIDs: []string{"US-AIRUN"},
					},
				}); err != nil {
					t.Fatalf("写入 AI 交付运行记录失败：%v", err)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.setup()
			beforeFacts, err := h.st.Load(context.Background(), "crud")
			if err != nil {
				t.Fatalf("读取前置事实失败：%v", err)
			}

			patchResp, patchOut := h.do(t, http.MethodPatch, "/api/items/"+tc.id+"?pbc=crud", map[string]any{
				"title": "试图篡改已开始工作项",
				"pt":    9,
			}, RoleBA)
			if patchResp.StatusCode != http.StatusConflict {
				t.Fatalf("%s PATCH 期望 409 Conflict，实际 %d %v", tc.name, patchResp.StatusCode, patchOut)
			}
			if patchOut["error"] != errItemStartedReadOnlyMsg {
				t.Fatalf("%s PATCH 错误文案不符：got=%v want=%q", tc.name, patchOut["error"], errItemStartedReadOnlyMsg)
			}

			delResp, delOut := h.do(t, http.MethodDelete, "/api/items/"+tc.id+"?pbc=crud", nil, RoleBA)
			if delResp.StatusCode != http.StatusConflict {
				t.Fatalf("%s DELETE 期望 409 Conflict，实际 %d %v", tc.name, delResp.StatusCode, delOut)
			}
			if delOut["error"] != errItemStartedReadOnlyMsg {
				t.Fatalf("%s DELETE 错误文案不符：got=%v want=%q", tc.name, delOut["error"], errItemStartedReadOnlyMsg)
			}

			// 同时确认 POST /api/items/{id}/inputs 同样拦截且不落账。
			inputsResp, _ := h.do(t, http.MethodPost, "/api/items/"+tc.id+"/inputs?pbc=crud", map[string]any{
				"data": []string{"should.not.write"},
			}, RoleBA)
			if inputsResp.StatusCode == http.StatusOK {
				t.Fatalf("%s POST /inputs 不应放行已开始工作项", tc.name)
			}

			afterFacts, err := h.st.Load(context.Background(), "crud")
			if err != nil {
				t.Fatalf("读取后置事实失败：%v", err)
			}
			if len(afterFacts) != len(beforeFacts) {
				t.Fatalf("%s 拒绝后不得写入任何新事实：before=%d after=%d", tc.name, len(beforeFacts), len(afterFacts))
			}
		})
	}
}

func TestUpdateItemDependsOnAndCycleDetection(t *testing.T) {
	h := setupCRUDUnit(t)
	appendTestItem(t, h, "crud", store.Item{
		ID: "US-01", Title: "基础账单模型", PT: 3, St: "todo", Owner: "—", Kind: "Story",
		Type: "feature", Mode: "fast", Env: "test", Run: "idea",
	})
	appendTestItem(t, h, "crud", store.Item{
		ID: "US-02", Title: "账单明细查询", PT: 3, St: "todo", Owner: "—", Kind: "Story",
		Type: "feature", Mode: "fast", Env: "test", Run: "idea",
	})
	appendTestItem(t, h, "crud", store.Item{
		ID: "US-03", Title: "账单汇总导出", PT: 5, St: "todo", Owner: "—", Kind: "Story",
		Type: "feature", Mode: "fast", Env: "test", Run: "idea",
	})

	// 1. 合法设置前置依赖（允许仅传 dependsOn，省略 title 时保留原标题）。
	r1, out1 := h.do(t, http.MethodPatch, "/api/items/US-02?pbc=crud", map[string]any{
		"dependsOn": []string{"us-01", "US-01"},
	}, RoleBA)
	if r1.StatusCode != http.StatusOK {
		t.Fatalf("合法设置 dependsOn 期望 200，实际 %d %v", r1.StatusCode, out1)
	}
	r2, out2 := h.do(t, http.MethodPatch, "/api/items/US-03?pbc=crud", map[string]any{
		"title":     "账单汇总导出（更新）",
		"dependsOn": []string{"US-02"},
	}, RoleBA)
	if r2.StatusCode != http.StatusOK {
		t.Fatalf("合法设置 US-03 dependsOn 期望 200，实际 %d %v", r2.StatusCode, out2)
	}

	// 验证投影与 GET /api/items/{id} 返回规范化后的 dependsOn。
	getResp, getOut := h.do(t, http.MethodGet, "/api/items/US-02?pbc=crud", nil, RoleBA)
	if getResp.StatusCode != http.StatusOK {
		t.Fatalf("GET US-02 失败：%d %v", getResp.StatusCode, getOut)
	}
	itemMap := getOut["item"].(map[string]any)
	depsRaw, _ := itemMap["dependsOn"].([]any)
	if len(depsRaw) != 1 || depsRaw[0] != "US-01" {
		t.Fatalf("GET /api/items/US-02 dependsOn 不符：%v", itemMap["dependsOn"])
	}

	beforeFacts, _ := h.st.Load(context.Background(), "crud")

	// 2. 自环拦截（US-01 -> US-01）返回 400 + cyclePath。
	selfResp, selfOut := h.do(t, http.MethodPatch, "/api/items/US-01?pbc=crud", map[string]any{
		"dependsOn": []string{"US-01"},
	}, RoleBA)
	if selfResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("自环依赖期望 400，实际 %d %v", selfResp.StatusCode, selfOut)
	}
	if _, ok := selfOut["cyclePath"].([]any); !ok {
		t.Fatalf("自环 400 应返回 cyclePath：%v", selfOut)
	}

	// 3. 三节点间接环拦截（US-01 -> US-03 -> US-02 -> US-01）返回 400 + cyclePath，且不写账本。
	cycResp, cycOut := h.do(t, http.MethodPatch, "/api/items/US-01?pbc=crud", map[string]any{
		"dependsOn": []string{"US-03"},
	}, RoleBA)
	if cycResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("环依赖期望 400，实际 %d %v", cycResp.StatusCode, cycOut)
	}
	cyclePath, _ := cycOut["cyclePath"].([]any)
	if len(cyclePath) < 4 {
		t.Fatalf("三节点环 cyclePath 不符：%v", cycOut)
	}
	afterFacts, _ := h.st.Load(context.Background(), "crud")
	if len(afterFacts) != len(beforeFacts) {
		t.Fatalf("成环拦截不应追加事实：before=%d after=%d", len(beforeFacts), len(afterFacts))
	}

	// 4. 显式清空 dependsOn。
	clearResp, clearOut := h.do(t, http.MethodPatch, "/api/items/US-02?pbc=crud", map[string]any{
		"dependsOn": []string{},
	}, RoleBA)
	if clearResp.StatusCode != http.StatusOK {
		t.Fatalf("清空 dependsOn 期望 200，实际 %d %v", clearResp.StatusCode, clearOut)
	}
	facts2, _ := h.st.Load(context.Background(), "crud")
	v2, _ := store.Project("crud", facts2)
	if len(v2.Items["US-02"].DependsOn) != 0 {
		t.Fatalf("清空后 US-02.DependsOn 应为空，实际 %v", v2.Items["US-02"].DependsOn)
	}
}

func TestBacklogImportDependsOnCreateAndIncrementalUpdate(t *testing.T) {
	h := setupCRUDUnit(t)
	v1MD := `# 依赖贯通测试 Backlog

## US-10 基础数据表建设 [3pt] @x-fe
- 数据范围：orders

## US-11 订单创建接口 [5pt] @x-fe
- 前置依赖：US-10
- 数据范围：orders
`
	resp1, out1 := h.do(t, http.MethodPost, "/api/backlog/import?pbc=crud", map[string]any{
		"file": "backlog.md",
		"text": v1MD,
	}, RoleBA)
	if resp1.StatusCode != http.StatusCreated {
		t.Fatalf("首次导入期望 201，实际 %d %v", resp1.StatusCode, out1)
	}
	facts1, _ := h.st.Load(context.Background(), "crud")
	v1, _ := store.Project("crud", facts1)
	if !slices.Equal(v1.Items["US-11"].DependsOn, []string{"US-10"}) {
		t.Fatalf("首次导入 US-11.DependsOn=%v，期望 [US-10]", v1.Items["US-11"].DependsOn)
	}

	// 增量导入新增 US-12 并更新 US-11 的前置依赖。
	v2MD := `# 依赖贯通测试 Backlog v2

## US-10 基础数据表建设 [3pt] @x-fe
- 数据范围：orders

## US-12 权限校验模块 [2pt] @x-fe

## US-11 订单创建接口 [5pt] @x-fe
- DependsOn: US-10, US-12
- 数据范围：orders
`
	resp2, out2 := h.do(t, http.MethodPost, "/api/backlog/import?pbc=crud", map[string]any{
		"file": "backlog-v2.md",
		"text": v2MD,
	}, RoleBA)
	if resp2.StatusCode != http.StatusCreated {
		t.Fatalf("增量导入期望 201，实际 %d %v", resp2.StatusCode, out2)
	}
	facts2, _ := h.st.Load(context.Background(), "crud")
	v2, _ := store.Project("crud", facts2)
	if !slices.Equal(v2.Items["US-11"].DependsOn, []string{"US-10", "US-12"}) {
		t.Fatalf("增量导入后 US-11.DependsOn=%v，期望 [US-10 US-12]", v2.Items["US-11"].DependsOn)
	}
}
