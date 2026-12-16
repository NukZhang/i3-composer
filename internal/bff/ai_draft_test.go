package bff

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/zhangkun/i3-composer/internal/agentexec"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 单元级 PRD / AD / AT AI 生成草稿（Gitee #IL2RJF）单测。
//
// 要证明的事，与 BRD 评审（#IL2RJ8）同一套口径：
//  1. 输入未确认 / 不是最新确认版 → 拒绝，账本里没有新版本；
//  2. 依赖缺哪份就点名哪份（AD 要 PRD、AT 要 PRD + AD）；
//  3. 成功落一版 Source=AI 生成、St=draft、DF=输入快照的版本；AD 带
//     Structured 且 Confirmed=false；
//  4. 模型失败 / 空输出 / 拒答 → 返回真实原因，账本里没有新版本；
//  5. 过期是读时判断：BRD 出新确认版后旧草稿 stale=true，同版本时 stale=false；
//  6. 准入拒绝 AI 草稿，理由点名「AI 生成草稿」；
//  7. 越权 403 且账本无新事实；
//  8. 未配置模型网关时直接 400。

// aiDraftLLM 是固定回一段 markdown 的模型桩；可切换成失败、空输出或拒答。
type aiDraftLLM struct {
	mu       sync.Mutex
	reply    string
	fail     bool
	lastBody string
}

func (a *aiDraftLLM) start(t *testing.T) *agentexec.ChatModel {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var body struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(req.Body).Decode(&body)
		var user string
		for _, m := range body.Messages {
			if m.Role == "user" {
				user = m.Content
			}
		}
		a.mu.Lock()
		a.lastBody = user
		reply, fail := a.reply, a.fail
		a.mu.Unlock()
		if fail {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":{"message":"上游模型超时"}}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "req-ai-draft", "model": "mock-ai-draft-model",
			"choices": []map[string]any{{"finish_reason": "stop", "message": map[string]any{"role": "assistant", "content": reply}}},
			"usage":   map[string]any{"total_tokens": 512},
		})
	}))
	t.Cleanup(srv.Close)
	model, err := agentexec.NewChatModel(srv.URL, "test-key", "mock-ai-draft-model")
	if err != nil {
		t.Fatal(err)
	}
	return model
}

func (a *aiDraftLLM) prompt() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.lastBody
}

// 生成成功用的正文：都过得了 domain.AIDraftProblems 的阈值（3 个二级标题 / 300 字）。
const aiDraftPRDReply = `## 1. 业务目标与范围
业主可以在线查询本期账单并完成缴费，减少线下窗口排队。范围只覆盖居民住户的当期账单，
不含滞纳金减免流程。

## 2. 角色与主要流程
业主登录后进入账单页，看到应缴金额与到期日，选择支付方式完成支付；财务在次日对账。
每一步都只读已确认的 BRD，不引入外部系统。

## 3. 业务规则与边界
金额以分为单位存储，展示时保留两位小数；重复支付必须幂等返回同一笔结果；账单状态只能前进。

## 4. 数据口径与权限
账单表按业主编号过滤，客服只能看到自己负责的楼栋。

## 5. 验收要点
- Given 业主已登录，When 进入账单页，Then 看到应缴金额与到期日。
- Given 账单已支付成功，When 业主再次提交支付，Then 返回同一笔结果且不重复扣款。
- Given 账单已过期未缴，When 业主查询账单，Then 看到逾期提示与补缴入口，页面不出现滞纳金减免。
`

const aiDraftATReply = `## 1. 验收范围
覆盖账单查询与在线支付两条主路径，以及重复支付的幂等处理。

## 2. 验收用例
### AT-01 查询账单
- Given 业主已完成登录
- When 进入账单页
- Then 看到本期应缴金额与到期日

### AT-02 重复支付
- Given 同一账单已支付成功
- When 业主再次提交支付
- Then 返回同一笔支付结果且不重复扣款

## 3. 非功能与边界
账单页首屏在 2 秒内返回；金额精度到分。
`

const aiDraftADReply = `## 1. 背景与目标
按已确认 PRD 为收费单元设计服务端与前端组成。

## 2. 组件设计

| 名称 | 类型 | 职责 | 端口 |
| --- | --- | --- | --- |
| fee-api | 后端服务 | 账单查询与支付 | 8080 |
| fee-web | 前端 | 账单页 | 0 |

## 3. 对外接口

| 方法 | 路径 | 说明 | 入参 | 出参 | 错误码 |
| --- | --- | --- | --- | --- | --- |
| GET | /api/bills | 查询账单 | ownerId | Bill | 400 参数错误 |
| POST | /api/bills/{id}/pay | 支付 | amount | Payment | 409 重复支付 |

## 4. 数据模型

| 实体 | 字段 | 关系 |
| --- | --- | --- |
| Bill | id, ownerId, amount, dueDate | 1:n Payment |

## 5. 边界
金额使用整数分；不引入外部支付网关（BRD 未写）。
`

// aiDraftFixture 建一个「项目 + 单元」，返回项目号与单元号。
func aiDraftFixture(t *testing.T, h *harness) (string, string) {
	t.Helper()
	proj := newBRDProject(t, h, "AI 草稿项目")
	unit := "unit-" + proj[len(proj)-4:]
	resp, out := h.do(t, http.MethodPost, "/api/units", map[string]any{
		"id": unit, "name": "收费单元", "kind": "pbc", "proj": proj,
	}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("建单元失败：%d %v", resp.StatusCode, out)
	}
	return proj, unit
}

// aiDraftConfirmedBRD 存一版 BRD 并提交确认，返回版本号。
func aiDraftConfirmedBRD(t *testing.T, h *harness, proj, text string) string {
	t.Helper()
	v := brdText(t, h, proj, text)
	resp, out := h.do(t, http.MethodPost, "/api/projects/"+proj+"/brd/versions/"+v+"/confirm", nil, RoleBA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("确认 BRD 失败：%d %v", resp.StatusCode, out)
	}
	return v
}

// aiDraftAccepted 落一版已确认的制品（提交即接受在投影里的等价形状）。
func aiDraftAccepted(t *testing.T, h *harness, unit string, t2 domain.Artifact, v, md string) {
	t.Helper()
	facts, err := h.st.Load(t.Context(), unit)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), unit, store.FactArtifactDrafted, "PA", domain.Version{
		T: t2, V: v, At: "12-16 10:00", By: "PA", Source: domain.SourceManual,
		St: domain.StAccepted, MD: md,
	}, store.AppendCondition{AfterSeq: len(facts)}); err != nil {
		t.Fatal(err)
	}
}

// aiDraftCount 数单元账本里指定制品的版本条数。
func aiDraftCount(t *testing.T, h *harness, unit string, t2 domain.Artifact) int {
	t.Helper()
	facts, err := h.st.Load(t.Context(), unit)
	if err != nil {
		t.Fatal(err)
	}
	v, err := store.Project(unit, facts)
	if err != nil {
		t.Fatal(err)
	}
	return len(v.Versions[t2])
}

// aiDraftLatest 取单元里指定制品的最新一版。
func aiDraftLatest(t *testing.T, h *harness, unit string, t2 domain.Artifact) domain.Version {
	t.Helper()
	facts, err := h.st.Load(t.Context(), unit)
	if err != nil {
		t.Fatal(err)
	}
	v, err := store.Project(unit, facts)
	if err != nil {
		t.Fatal(err)
	}
	ver, ok := domain.LatestVersion(v.Versions, t2)
	if !ok {
		t.Fatalf("单元 %s 没有 %s 版本", unit, t2)
	}
	return ver
}

// aiDraftWait 等后台生成收尾，返回钩子看到的错误。
func aiDraftWait(t *testing.T, h *harness, call func()) error {
	t.Helper()
	done := make(chan error, 1)
	prev := onAIDraftDone
	onAIDraftDone = func(_, _, _, _ string, err error) { done <- err }
	t.Cleanup(func() { onAIDraftDone = prev })
	call()
	return <-done
}

func aiDraftPath(proj, unit, art string) string {
	return "/api/projects/" + proj + "/units/" + unit + "/artifacts/" + art + "/ai-draft"
}

// BRD 未确认：拒绝，且账本里没有新版本。
func TestAIDraftRejectsUnconfirmedBRD(t *testing.T) {
	h := newHarness(t)
	llm := &aiDraftLLM{reply: aiDraftPRDReply}
	h.bff.WorkerModel = llm.start(t)
	proj, unit := aiDraftFixture(t, h)
	v := brdText(t, h, proj, "# 需求\n\n## 2. 目标\n提升效率")

	code, out := brdRawStatus(t, h, http.MethodPost, aiDraftPath(proj, unit, "prd"),
		map[string]string{"brdVersion": v}, RoleBA)
	msg, _ := out["error"].(string)
	if code != http.StatusBadRequest || !strings.Contains(msg, "还没有确认") {
		t.Fatalf("未确认 BRD 应 400 并说明原因：%d %v", code, out)
	}
	if n := aiDraftCount(t, h, unit, domain.PRD); n != 0 {
		t.Fatalf("被拒的生成不应落版本，实际 %d 条", n)
	}
	if llm.prompt() != "" {
		t.Fatal("输入不合法时不应调用模型")
	}
}

// BRD 不是最新确认版：拒绝并点名当前确认版。
func TestAIDraftRejectsOutdatedConfirmedBRD(t *testing.T) {
	h := newHarness(t)
	h.bff.WorkerModel = (&aiDraftLLM{reply: aiDraftPRDReply}).start(t)
	proj, unit := aiDraftFixture(t, h)
	old := aiDraftConfirmedBRD(t, h, proj, "# 需求\n\n## 2. 目标\n旧版")
	fresh := aiDraftConfirmedBRD(t, h, proj, "# 需求\n\n## 2. 目标\n新版")

	code, out := brdRawStatus(t, h, http.MethodPost, aiDraftPath(proj, unit, "prd"),
		map[string]string{"brdVersion": old}, RoleBA)
	msg, _ := out["error"].(string)
	if code != http.StatusBadRequest || !strings.Contains(msg, fresh) || !strings.Contains(msg, "不是最新确认版") {
		t.Fatalf("旧确认版应被拒并点名当前版 %s：%d %v", fresh, code, out)
	}
	if n := aiDraftCount(t, h, unit, domain.PRD); n != 0 {
		t.Fatalf("被拒的生成不应落版本")
	}
}

// PRD 未 accepted：AD 生成被拒，错误点名缺 PRD；AT 同时缺 AD 时也点名。
func TestAIDraftRequiresAcceptedUpstream(t *testing.T) {
	h := newHarness(t)
	h.bff.WorkerModel = (&aiDraftLLM{reply: aiDraftADReply}).start(t)
	proj, unit := aiDraftFixture(t, h)
	brd := aiDraftConfirmedBRD(t, h, proj, "# 需求\n\n## 2. 目标\n提升效率")
	// 只有一版 PRD 草稿（不是 accepted）。
	facts, _ := h.st.Load(t.Context(), unit)
	if _, err := h.st.Append(t.Context(), unit, store.FactArtifactDrafted, "PA", domain.Version{
		T: domain.PRD, V: "1.0.1", St: domain.StDraft, Source: domain.SourceManual, MD: "# PRD 草稿",
	}, store.AppendCondition{AfterSeq: len(facts)}); err != nil {
		t.Fatal(err)
	}

	code, out := brdRawStatus(t, h, http.MethodPost, aiDraftPath(proj, unit, "ad"),
		map[string]string{"brdVersion": brd, "prdVersion": "1.0.1"}, RolePA)
	msg, _ := out["error"].(string)
	if code != http.StatusBadRequest || !strings.Contains(msg, "PRD") || !strings.Contains(msg, "已确认 PRD") {
		t.Fatalf("PRD 未 accepted 时 AD 生成应被拒并点名 PRD：%d %v", code, out)
	}
	// 不给 prdVersion 也要说清缺的是 PRD（而不是一句「请求不合法」）。
	code, out = brdRawStatus(t, h, http.MethodPost, aiDraftPath(proj, unit, "ad"),
		map[string]string{"brdVersion": brd}, RolePA)
	msg, _ = out["error"].(string)
	if code != http.StatusBadRequest || !strings.Contains(msg, "PRD") {
		t.Fatalf("缺 prdVersion 应点名 PRD：%d %v", code, out)
	}
	if n := aiDraftCount(t, h, unit, domain.AD); n != 0 {
		t.Fatalf("被拒的生成不应落版本")
	}
}

// AT 依赖 PRD 与 AD：PRD 已确认、AD 缺失时点名 AD。
func TestAIDraftATNamesMissingAD(t *testing.T) {
	h := newHarness(t)
	h.bff.WorkerModel = (&aiDraftLLM{reply: aiDraftATReply}).start(t)
	proj, unit := aiDraftFixture(t, h)
	brd := aiDraftConfirmedBRD(t, h, proj, "# 需求\n\n## 2. 目标\n提升效率")
	aiDraftAccepted(t, h, unit, domain.PRD, "1.0.1", "# PRD\n\n## 1. 目标\n账单查询")

	code, out := brdRawStatus(t, h, http.MethodPost, aiDraftPath(proj, unit, "at"),
		map[string]string{"brdVersion": brd, "prdVersion": "1.0.1"}, RolePA)
	msg, _ := out["error"].(string)
	if code != http.StatusBadRequest || !strings.Contains(msg, "AD") || !strings.Contains(msg, "已确认 AD") {
		t.Fatalf("缺 AD 时应点名 AD：%d %v", code, out)
	}
	if n := aiDraftCount(t, h, unit, domain.AT); n != 0 {
		t.Fatalf("被拒的生成不应落版本")
	}
}

// 生成成功：Source / St / DF 与来源说明，AD 带未确认的 Structured。
func TestAIDraftLandsDraftWithInputSnapshot(t *testing.T) {
	h := newHarness(t)
	llm := &aiDraftLLM{reply: aiDraftPRDReply}
	h.bff.WorkerModel = llm.start(t)
	proj, unit := aiDraftFixture(t, h)
	brd := aiDraftConfirmedBRD(t, h, proj, "# 需求\n\n## 2. 目标\n账单查询与缴费")

	err := aiDraftWait(t, h, func() {
		code, out := brdRawStatus(t, h, http.MethodPost, aiDraftPath(proj, unit, "prd"),
			map[string]string{"brdVersion": brd, "note": "偏重移动端"}, RoleBA)
		if code != http.StatusAccepted || out["started"] != true {
			t.Fatalf("发起生成应 202 且 started=true：%d %v", code, out)
		}
	})
	if err != nil {
		t.Fatalf("生成不应失败：%v", err)
	}
	ver := aiDraftLatest(t, h, unit, domain.PRD)
	if ver.Source != domain.SourceAIDraft || ver.St != domain.StDraft || ver.By != "BA" {
		t.Fatalf("落账形状不对：%+v", ver)
	}
	if len(ver.DF) != 1 || ver.DF[0].T != domain.BRDRef || ver.DF[0].V != brd {
		t.Fatalf("DF 必须指向请求里的 BRD 版本 %s：%+v", brd, ver.DF)
	}
	if !strings.Contains(ver.Note, "AI 生成") || !strings.Contains(ver.Note, brd) || !strings.Contains(ver.Note, "偏重移动端") {
		t.Fatalf("来源说明应写清基于哪一版并带上补充要求：%q", ver.Note)
	}
	if !strings.Contains(llm.prompt(), "账单查询与缴费") {
		t.Fatal("提示词应带上已确认 BRD 正文")
	}
}

// AD 生成：Structured 必须带出来，但 Confirmed 一律 false，确认人/时间为空。
func TestAIDraftADCarriesUnconfirmedStructure(t *testing.T) {
	h := newHarness(t)
	h.bff.WorkerModel = (&aiDraftLLM{reply: aiDraftADReply}).start(t)
	proj, unit := aiDraftFixture(t, h)
	brd := aiDraftConfirmedBRD(t, h, proj, "# 需求\n\n## 2. 目标\n账单查询与缴费")
	aiDraftAccepted(t, h, unit, domain.PRD, "1.0.2", "# PRD\n\n## 1. 目标\n账单查询\n## 2. 流程\n登录后查询")

	err := aiDraftWait(t, h, func() {
		code, out := brdRawStatus(t, h, http.MethodPost, aiDraftPath(proj, unit, "ad"),
			map[string]string{"brdVersion": brd, "prdVersion": "1.0.2"}, RolePA)
		if code != http.StatusAccepted {
			t.Fatalf("发起生成应 202：%d %v", code, out)
		}
	})
	if err != nil {
		t.Fatalf("生成不应失败：%v", err)
	}
	ver := aiDraftLatest(t, h, unit, domain.AD)
	if ver.Source != domain.SourceAIDraft || ver.St != domain.StDraft {
		t.Fatalf("AD 草稿形状不对：%+v", ver)
	}
	if len(ver.DF) != 2 || ver.DF[0].T != domain.BRDRef || ver.DF[1].T != domain.PRD || ver.DF[1].V != "1.0.2" {
		t.Fatalf("AD 的 DF 应为 BRD + PRD：%+v", ver.DF)
	}
	if ver.Structured == nil {
		t.Fatal("AD 草稿必须带结构化区块")
	}
	if ver.Structured.Confirmed || ver.Structured.ConfirmedBy != "" || ver.Structured.ConfirmedAt != "" {
		t.Fatalf("AI 生成的结构一律未确认：%+v", ver.Structured)
	}
	if len(ver.Structured.Components) == 0 || len(ver.Structured.APIs) == 0 {
		t.Fatalf("结构化应抽出组件与接口：%+v", ver.Structured)
	}
}

// 模型失败 / 空输出 / 拒答：返回真实原因，账本里没有新版本。
func TestAIDraftModelFailuresLeaveNoVersion(t *testing.T) {
	h := newHarness(t)
	llm := &aiDraftLLM{reply: aiDraftPRDReply}
	h.bff.WorkerModel = llm.start(t)
	proj, unit := aiDraftFixture(t, h)
	brd := aiDraftConfirmedBRD(t, h, proj, "# 需求\n\n## 2. 目标\n账单查询")

	cases := []struct {
		name  string
		reply string
		fail  bool
		want  string
	}{
		{name: "模型失败", fail: true, want: "调用模型失败"},
		// 模型网关把「没有正文」当成调用失败回上来（agentexec 的既有口径），
		// 这里照实原样带回，不换成一句自己编的「输出为空」。
		{name: "空输出", reply: "   \n", want: "未返回完整产出"},
		{name: "拒答", reply: "抱歉，我无法生成这份 PRD。", want: "拒答"},
		{name: "占位", reply: aiDraftPRDReply + "\n此处省略后续章节", want: "占位"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			llm.mu.Lock()
			llm.reply, llm.fail = tc.reply, tc.fail
			llm.mu.Unlock()
			before := aiDraftCount(t, h, unit, domain.PRD)
			err := aiDraftWait(t, h, func() {
				code, out := brdRawStatus(t, h, http.MethodPost, aiDraftPath(proj, unit, "prd"),
					map[string]string{"brdVersion": brd}, RoleBA)
				if code != http.StatusAccepted {
					t.Fatalf("受理应 202：%d %v", code, out)
				}
			})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("应返回真实原因（含 %q）：%v", tc.want, err)
			}
			if after := aiDraftCount(t, h, unit, domain.PRD); after != before {
				t.Fatalf("失败不落版本：%d → %d", before, after)
			}
			// 进度里留着真实错误原文，页面据此显示，不写进账本。
			st := h.bff.getAIDraftRun(aiDraftKey(proj, unit, domain.PRD))
			if st == nil || st.Running || !strings.Contains(st.Error, tc.want) {
				t.Fatalf("进程内进度应带真实错误：%+v", st)
			}
		})
	}
}

// 过期：BRD 出新确认版后旧 AI 草稿 stale=true；同版本时 stale=false。
func TestAIDraftStaleAfterBRDReconfirmation(t *testing.T) {
	h := newHarness(t)
	h.bff.WorkerModel = (&aiDraftLLM{reply: aiDraftPRDReply}).start(t)
	proj, unit := aiDraftFixture(t, h)
	brd := aiDraftConfirmedBRD(t, h, proj, "# 需求\n\n## 2. 目标\n第一版")
	if err := aiDraftWait(t, h, func() {
		if code, out := brdRawStatus(t, h, http.MethodPost, aiDraftPath(proj, unit, "prd"),
			map[string]string{"brdVersion": brd}, RoleBA); code != http.StatusAccepted {
			t.Fatalf("发起生成应 202：%d %v", code, out)
		}
	}); err != nil {
		t.Fatalf("生成不应失败：%v", err)
	}

	rows := aiDraftStateRows(t, h, unit)
	if len(rows) != 1 || rows[0]["stale"] == true || rows[0]["artifact"] != "prd" {
		t.Fatalf("同版本时不应过期：%+v", rows)
	}

	// BRD 再存一版并确认：旧草稿的 DF 指向的 BRD 已不是当前确认版。
	fresh := aiDraftConfirmedBRD(t, h, proj, "# 需求\n\n## 2. 目标\n第二版")
	rows = aiDraftStateRows(t, h, unit)
	if len(rows) != 1 || rows[0]["stale"] != true {
		t.Fatalf("BRD 换确认版后应过期：%+v", rows)
	}
	text, _ := rows[0]["text"].(string)
	if !strings.Contains(text, "基于 BRD "+brd) || !strings.Contains(text, "当前 "+fresh) || !strings.Contains(text, "已过期") {
		t.Fatalf("过期说明要写清基于哪一版、当前是哪一版：%q", text)
	}
	// 账本里不写「过期」：AI 版本仍然是 draft，事实数不变。
	if n := aiDraftCount(t, h, unit, domain.PRD); n != 1 {
		t.Fatalf("读时判定不应产生新版本，实际 %d 条", n)
	}
}

// aiDraftStateRows 读 /api/state 里的 aiDrafts 结论。
func aiDraftStateRows(t *testing.T, h *harness, unit string) []map[string]any {
	t.Helper()
	resp, out := h.do(t, http.MethodGet, "/api/state?pbc="+unit, nil, RolePA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("读 state 失败：%d %v", resp.StatusCode, out)
	}
	raw, _ := out["aiDrafts"].([]any)
	rows := make([]map[string]any, 0, len(raw))
	for _, r := range raw {
		if m, ok := r.(map[string]any); ok {
			rows = append(rows, m)
		}
	}
	return rows
}

// 准入拒绝 AI 草稿，理由点名「AI 生成草稿」而不是一句泛泛的缺项。
func TestAIDraftRejectedByAdmissionWithName(t *testing.T) {
	h := newHarness(t)
	unit := "unit-adm"
	registerUnit(t, h.st, unit)
	facts, _ := h.st.Load(t.Context(), unit)
	// 只有一版 AI 生成的 AT（草稿），没有人写下的验收口径。
	if _, err := h.st.Append(t.Context(), unit, store.FactArtifactDrafted, "BA", domain.Version{
		T: domain.AT, V: "1.0.1", St: domain.StDraft, Source: domain.SourceAIDraft,
		MD: aiDraftATReply,
	}, store.AppendCondition{AfterSeq: len(facts)}); err != nil {
		t.Fatal(err)
	}
	facts, _ = h.st.Load(t.Context(), unit)
	if _, err := h.st.Append(t.Context(), unit, store.FactItemCreated, "BA", store.Item{
		ID: "US-AI", Title: "账单查询", Kind: "Story", PBC: unit, Type: "feature",
		Env: "test", Mode: "fast", Run: "idea",
		Data: []string{"fee.bill.amount"}, AcceptBy: "BA", ComplyBy: "SA",
	}, store.AppendCondition{AfterSeq: len(facts)}); err != nil {
		t.Fatal(err)
	}

	resp, out := h.do(t, http.MethodPost, "/api/items/US-AI/run?pbc="+unit, nil, RoleDA)
	msg, _ := out["error"].(string)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(msg, "AI 生成草稿") || !strings.Contains(msg, "尚未确认") {
		t.Fatalf("准入应点名 AI 生成草稿未确认：%d %v", resp.StatusCode, out)
	}
	// 拒绝不产生执行事实。
	facts, _ = h.st.Load(t.Context(), unit)
	for _, f := range facts {
		if f.Type == store.FactItemRunStarted {
			t.Fatalf("被拒的发起不应落运行事实：%+v", f)
		}
	}
}

// 越权：未签会话没有写制品的权限，403 且账本无新事实。
func TestAIDraftForbiddenForGuest(t *testing.T) {
	h := newHarness(t)
	h.bff.WorkerModel = (&aiDraftLLM{reply: aiDraftPRDReply}).start(t)
	proj, unit := aiDraftFixture(t, h)
	brd := aiDraftConfirmedBRD(t, h, proj, "# 需求\n\n## 2. 目标\n账单查询")
	before, _ := h.st.Load(t.Context(), unit)

	code, out := brdRawStatus(t, h, http.MethodPost, aiDraftPath(proj, unit, "prd"),
		map[string]string{"brdVersion": brd}, "")
	if code != http.StatusForbidden {
		t.Fatalf("访客生成应 403：%d %v", code, out)
	}
	after, _ := h.st.Load(t.Context(), unit)
	if len(after) != len(before) {
		t.Fatalf("越权不应落任何事实：%d → %d", len(before), len(after))
	}
}

// 未配置模型网关：直接 400，说清缺什么，不静默排队。
func TestAIDraftRequiresModelGateway(t *testing.T) {
	h := newHarness(t)
	h.bff.WorkerModel = nil
	proj, unit := aiDraftFixture(t, h)
	brd := aiDraftConfirmedBRD(t, h, proj, "# 需求\n\n## 2. 目标\n账单查询")

	code, out := brdRawStatus(t, h, http.MethodPost, aiDraftPath(proj, unit, "prd"),
		map[string]string{"brdVersion": brd}, RoleBA)
	msg, _ := out["error"].(string)
	if code != http.StatusBadRequest || !strings.Contains(msg, "未配置 AI 模型网关") {
		t.Fatalf("未配置模型应 400 并说明：%d %v", code, out)
	}
	if n := aiDraftCount(t, h, unit, domain.PRD); n != 0 {
		t.Fatalf("未配置模型不应落版本")
	}
}

// 并发：同一单元同一制品第二个请求回 202 + started=false，不重复起生成。
func TestAIDraftSecondRequestWhileRunningReturns202(t *testing.T) {
	h := newHarness(t)
	proj, unit := aiDraftFixture(t, h)
	key := aiDraftKey(proj, unit, domain.PRD)
	if _, started := h.bff.tryBeginAIDraft(key, "prd"); !started {
		t.Fatal("首次抢占应成功")
	}
	defer h.bff.updateAIDraftRun(key, func(st *aiDraftRun) { st.Running = false })
	h.bff.WorkerModel = (&aiDraftLLM{reply: aiDraftPRDReply}).start(t)
	brd := aiDraftConfirmedBRD(t, h, proj, "# 需求\n\n## 2. 目标\n账单查询")

	code, out := brdRawStatus(t, h, http.MethodPost, aiDraftPath(proj, unit, "prd"),
		map[string]string{"brdVersion": brd}, RoleBA)
	if code != http.StatusAccepted || out["started"] != false {
		t.Fatalf("已在跑时应回 202 且 started=false：%d %v", code, out)
	}
}
