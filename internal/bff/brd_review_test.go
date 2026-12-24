package bff

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/agentexec"
	"github.com/zhangkun/i3-composer/internal/store"
)

// BRD 评审 Agent（Gitee #IL2RJ8）单测。
//
// 五件必须能证明的事：
//  1. 评审结论三档分级解析与落账，刷新（重新投影）后仍在；
//  2. BRD 出新版本后旧评审显示失效——读时判定，账本里那条事实一个字不改；
//  3. 「有阻断项」时缺理由确认被拒（且不落任何事实），带理由可确认且理由进账本；
//  4. 老账本（无评审事实、确认 payload 无理由字段）重放正常；
//  5. 知识库未接入时页面拿到的标注就是「未做跨系统比对」，不假装比过。

// reviewLLM 起一个回固定评审 JSON 的模型桩，并把请求正文留下来供断言提示词。
type reviewLLM struct {
	mu       sync.Mutex
	reply    string
	fail     bool
	gate     chan struct{} // 非 nil 时阻塞至关闭，供并发受理测试稳定保持「评审中」窗口
	lastBody string
}

// start 起 httptest 桩；reply 为整段模型输出。
func (r *reviewLLM) start(t *testing.T) *agentexec.ChatModel {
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
		r.mu.Lock()
		r.lastBody = user
		reply, fail, gate := r.reply, r.fail, r.gate
		r.mu.Unlock()
		if gate != nil {
			select {
			case <-gate:
			case <-req.Context().Done():
				return
			}
		}
		if fail {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":{"message":"上游模型超时"}}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "req-brd-review", "model": "mock-brd-review-model",
			"choices": []map[string]any{{"finish_reason": "stop", "message": map[string]any{"role": "assistant", "content": reply}}},
			"usage":   map[string]any{"total_tokens": 321},
		})
	}))
	t.Cleanup(srv.Close)
	model, err := agentexec.NewChatModel(srv.URL, "test-key", "mock-brd-review-model")
	if err != nil {
		t.Fatal(err)
	}
	return model
}

func (r *reviewLLM) prompt() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.lastBody
}

// armBRDReviewWait 在发起 POST /review 之前预先注册完成钩子，消除后台评审 goroutine 在
// POST 返回与测试安装钩子之间提前收尾导致的永久阻塞超时（#IL5HV7）。
func armBRDReviewWait(t *testing.T) func() error {
	t.Helper()
	done := make(chan error, 1)
	prev := setBRDReviewDoneHook(func(_ string, _ string, err error) {
		select {
		case done <- err:
		default:
		}
	})
	var once sync.Once
	restore := func() {
		once.Do(func() { setBRDReviewDoneHook(prev) })
	}
	t.Cleanup(restore)
	return func() error {
		defer restore()
		select {
		case err := <-done:
			return err
		case <-time.After(15 * time.Second):
			t.Fatal("等待 BRD 评审完成超时")
			return nil
		}
	}
}

const reviewBlockReply = "```json\n" + `{
  "verdict": "block",
  "items": [
    {"category":"completeness","locator":"## 2. 目标","basis":"只写了「提升效率」，没有可量化的数","advice":"补一句做完之后哪个数会变"},
    {"category":"conflict","locator":"## 4. 关键规则","basis":"与 AD：领料单必须双人复核 冲突","advice":"明确本版是否放宽复核"},
    {"category":"terminology","locator":"## 3. 范围","basis":"前文叫「领料单」，后文叫「出库单」","advice":"统一为一个叫法"}
  ]
}` + "\n```"

const reviewSuggestReply = `{"verdict":"suggest","items":[
  {"category":"terminology","locator":"## 3. 范围","basis":"「工单」与「任务」混用","advice":"统一叫法"}
]}`

const reviewPassReply = `{"verdict":"明确通过","items":[]}`

// 评审从受理到落账的完整链路：POST 异步 → 钩子回执 → 账本多一条 brd.reviewed → 读回仍在。
func TestBRDReviewLandsAndSurvivesRefresh(t *testing.T) {
	llm := &reviewLLM{reply: reviewBlockReply}
	h := newHarness(t)
	h.bff.WorkerModel = llm.start(t)
	project := newBRDProject(t, h, "评审项目")
	brdText(t, h, project, "# 仓库领料\n\n## 2. 目标\n提升效率。\n\n## 3. 范围\n- 领料单\n- 出库单\n\n## 4. 关键规则\n单人复核。")
	root := "/api/projects/" + project + "/brd/versions/v0.1/review"

	wait := armBRDReviewWait(t)
	code, started := brdRawStatus(t, h, http.MethodPost, root, nil, RoleBA)
	if code != http.StatusAccepted || started["started"] != true || started["v"] != "v0.1" {
		t.Fatalf("发起评审应 202 且 started=true：%d %v", code, started)
	}
	if err := wait(); err != nil {
		t.Fatalf("评审不应失败：%v", err)
	}

	facts := brdFacts(t, h)
	last := facts[len(facts)-1]
	if last.Type != store.FactBRDReviewed || last.Actor != "BA" {
		t.Fatalf("应落一条 BA 的 brd.reviewed：%+v", last)
	}
	var payload struct {
		Proj    string                `json:"proj"`
		V       string                `json:"v"`
		Verdict string                `json:"verdict"`
		Model   string                `json:"model"`
		Items   []store.BRDReviewItem `json:"items"`
		Scope   string                `json:"scope"`
		KB      bool                  `json:"knowledgeBase"`
		Note    string                `json:"knowledgeNote"`
	}
	if err := json.Unmarshal(last.Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Proj != project || payload.V != "v0.1" || payload.Verdict != store.BRDVerdictBlock {
		t.Fatalf("payload 版本/分级不对：%+v", payload)
	}
	if payload.Model != "mock-brd-review-model" || len(payload.Items) != 3 || payload.Scope != brdReviewScopeDocs {
		t.Fatalf("payload 模型/条目/范围不对：%+v", payload)
	}
	// 知识库没接：两条落账字段必须如实说「没做」，不能是空壳成功。
	if payload.KB || !strings.Contains(payload.Note, "未做跨系统比对") {
		t.Fatalf("知识库未接入的标注不能丢：%+v", payload)
	}
	// 提示词也不能假装查过知识库。
	if prompt := llm.prompt(); !strings.Contains(prompt, "未接知识库") || !strings.Contains(prompt, "## 4. 关键规则") {
		t.Fatalf("提示词应带 BRD 正文并声明未接知识库：%s", prompt)
	}

	// 刷新 = 重新投影：GET 必须还看得到同一份评审，且当前版本不算失效。
	code, got := brdRawStatus(t, h, http.MethodGet, root, nil, RolePA)
	if code != http.StatusOK || got["review"] == nil {
		t.Fatalf("刷新后评审应仍在：%d %v", code, got)
	}
	review := got["review"].(map[string]any)
	if review["verdict"] != store.BRDVerdictBlock || review["v"] != "v0.1" || got["stale"] != false {
		t.Fatalf("最新版本的评审不应失效：%v", got)
	}
	if got["knowledgeBase"] != false || !strings.Contains(got["knowledgeNote"].(string), "未做跨系统比对") {
		t.Fatalf("回执要写明未接知识库：%v", got)
	}
	// 版本线里的 summary 也带上评审，列表页不用再发一遍请求。
	_, latest := h.do(t, http.MethodGet, "/api/brd?proj="+project, nil, RolePA)
	if _, ok := latest["reviews"]; !ok {
		t.Fatalf("/api/brd 应带出评审：%v", latest)
	}
}

// 三档分级：模型说通过就是通过，说建议就是建议，看不懂的按「有建议」走，不冒充通过。
func TestBRDReviewVerdictTiers(t *testing.T) {
	cases := []struct {
		name    string
		reply   string
		verdict string
		items   int
	}{
		{"通过", reviewPassReply, store.BRDVerdictPass, 0},
		{"有建议", reviewSuggestReply, store.BRDVerdictSuggest, 1},
		{"有阻断项", reviewBlockReply, store.BRDVerdictBlock, 3},
		{"看不懂的结论回落有建议", `{"verdict":"不知道","items":[]}`, store.BRDVerdictSuggest, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			review, err := parseBRDReviewJSON(tc.reply, "m")
			if err != nil {
				t.Fatalf("解析失败：%v", err)
			}
			if review.Verdict != tc.verdict || len(review.Items) != tc.items {
				t.Fatalf("分级/条目不对：%+v", review)
			}
		})
	}
	// 只有一句 block、没有任何具体条目：降级为有建议，并留下「请人工复核」的条目。
	bare, err := parseBRDReviewJSON(`{"verdict":"block","items":[]}`, "m")
	if err != nil {
		t.Fatal(err)
	}
	if bare.Verdict != store.BRDVerdictSuggest || len(bare.Items) != 1 {
		t.Fatalf("无依据的阻断结论不得卡住确认：%+v", bare)
	}
	// 缺条款位置或缺建议的条目没法复核，直接丢弃。
	dropped, err := parseBRDReviewJSON(`{"verdict":"suggest","items":[
		{"category":"completeness","locator":"","basis":"x","advice":"y"},
		{"category":"completeness","locator":"## 1","basis":"x","advice":""},
		{"category":"看不懂","locator":"## 2","basis":"x","advice":"y"}]}`, "m")
	if err != nil {
		t.Fatal(err)
	}
	if len(dropped.Items) != 0 {
		t.Fatalf("不可复核的条目应丢弃：%+v", dropped.Items)
	}
	// 模型没给 JSON：报错，不猜结论。
	if _, err := parseBRDReviewJSON("这一版看起来还行", "m"); err == nil {
		t.Fatal("非 JSON 输出必须报错")
	}
}

// BRD 出新版后旧评审显示「需重评」——读时判定，账本里那条事实一个字不改。
func TestBRDReviewStaleAfterNewVersion(t *testing.T) {
	llm := &reviewLLM{reply: reviewSuggestReply}
	h := newHarness(t)
	h.bff.WorkerModel = llm.start(t)
	project := newBRDProject(t, h, "失效项目")
	brdText(t, h, project, "# 第一版\n\n## 3. 范围\n工单与任务混用。")
	start := "/api/projects/" + project + "/brd/versions/v0.1/review"

	waitFirst := armBRDReviewWait(t)
	if code, out := brdRawStatus(t, h, http.MethodPost, start, nil, RoleBA); code != http.StatusAccepted {
		t.Fatalf("发起评审失败：%d %v", code, out)
	}
	if err := waitFirst(); err != nil {
		t.Fatal(err)
	}
	before := brdFacts(t, h)
	beforeLen, beforeReview := len(before), before[len(before)-1]

	// 新版本落账：只多一条 brd.saved，评审事实不动。
	brdText(t, h, project, "# 第二版\n\n## 3. 范围\n工单。")
	facts := brdFacts(t, h)
	if len(facts) != beforeLen+1 || facts[beforeLen].Type != store.FactBRDSaved {
		t.Fatalf("新版本应只多一条 brd.saved：%+v", facts[beforeLen:])
	}
	if string(facts[beforeLen-1].Payload) != string(beforeReview.Payload) || facts[beforeLen-1].Hash != beforeReview.Hash {
		t.Fatalf("新版本不得改写旧评审事实：%+v → %+v", beforeReview, facts[beforeLen-1])
	}

	code, got := brdRawStatus(t, h, http.MethodGet, start, nil, RolePA)
	if code != http.StatusOK {
		t.Fatalf("读取旧版评审失败：%d %v", code, got)
	}
	// 旧版本自己的评审照旧读得到，但页面对「当前最新版」的结论是需重评。
	if got["review"] == nil || got["stale"] != true {
		t.Fatalf("v0.1 的评审应标记失效：%v", got)
	}
	brd, err := store.ProjectBRD(facts, project)
	if err != nil {
		t.Fatal(err)
	}
	if review, stale := brd.ReviewState(); review == nil || !stale || review.V != "v0.1" {
		t.Fatalf("最新版的评审状态应为「旧版评审 · 需重评」：%+v stale=%v", review, stale)
	}
	// 新版自己还没评审：按版本查是空的。
	if r := brd.ReviewOf("v0.2"); r != nil {
		t.Fatalf("新版不应继承旧评审：%+v", r)
	}

	// 对新版重评之后，失效解除，且同一版本只保留最近一次评审。
	waitSecond := armBRDReviewWait(t)
	if code, out := brdRawStatus(t, h, http.MethodPost, "/api/projects/"+project+"/brd/versions/v0.2/review", nil, RoleBA); code != http.StatusAccepted {
		t.Fatalf("对新版发起评审失败：%d %v", code, out)
	}
	if err := waitSecond(); err != nil {
		t.Fatal(err)
	}
	brd, err = store.ProjectBRD(brdFacts(t, h), project)
	if err != nil {
		t.Fatal(err)
	}
	if review, stale := brd.ReviewState(); review == nil || stale || review.V != "v0.2" {
		t.Fatalf("重评之后不应再失效：%+v stale=%v", review, stale)
	}
	// 旧版评审仍在账本里（历史不改写），只是不再是「当前版本的结论」。
	if old := brd.ReviewOf("v0.1"); old == nil || old.V != "v0.1" {
		t.Fatalf("旧版评审不应被后一次评审覆盖掉：%+v", old)
	}
}

// 有阻断项时确认必须带理由：缺理由被拒且一条事实都不落；带理由可确认，理由进账本并可回放。
func TestBRDConfirmRequiresReasonOnBlock(t *testing.T) {
	llm := &reviewLLM{reply: reviewBlockReply}
	h := newHarness(t)
	h.bff.WorkerModel = llm.start(t)
	project := newBRDProject(t, h, "阻断项目")
	brdText(t, h, project, "# 领料\n\n## 3. 范围\n领料单与出库单混用。")
	root := "/api/projects/" + project + "/brd/versions/v0.1"

	wait := armBRDReviewWait(t)
	if code, out := brdRawStatus(t, h, http.MethodPost, root+"/review", nil, RoleBA); code != http.StatusAccepted {
		t.Fatalf("发起评审失败：%d %v", code, out)
	}
	if err := wait(); err != nil {
		t.Fatal(err)
	}
	prior := len(brdFacts(t, h))

	// 1) 不传 body：老客户端行为，但这一版有阻断项 → 拒绝，且不落事实。
	code, out := brdRawStatus(t, h, http.MethodPost, root+"/confirm", nil, RoleBA)
	if code != http.StatusBadRequest || !strings.Contains(out["error"].(string), "请填写确认理由") {
		t.Fatalf("有阻断项且无理由应 400：%d %v", code, out)
	}
	// 2) 传了空理由：同样拒绝。
	code, out = brdRawStatus(t, h, http.MethodPost, root+"/confirm", map[string]string{"reason": "   "}, RoleBA)
	if code != http.StatusBadRequest {
		t.Fatalf("空白理由应 400：%d %v", code, out)
	}
	// 3) 越权：未签名会话连理由都不用看。
	if code, _ := brdRawStatus(t, h, http.MethodPost, root+"/confirm", map[string]string{"reason": "x"}, ""); code != http.StatusForbidden {
		t.Fatalf("未签名应 403：%d", code)
	}
	if got := len(brdFacts(t, h)); got != prior {
		t.Fatalf("被拒的确认不能落任何事实：%d → %d", prior, got)
	}

	// 4) 带理由：确认通过，理由随确认事实落账。
	code, out = brdRawStatus(t, h, http.MethodPost, root+"/confirm",
		map[string]string{"reason": "阻断项已与业务方口头确认，先按现口径发布"}, RoleBA)
	if code != http.StatusOK || out["reviewed"] != true || out["reviewVerdict"] != store.BRDVerdictBlock {
		t.Fatalf("带理由应可确认并回执评审状态：%d %v", code, out)
	}
	facts := brdFacts(t, h)
	if len(facts) != prior+1 || facts[prior].Type != store.FactBRDConfirmed {
		t.Fatalf("应只落一条确认事实：%+v", facts[prior:])
	}
	var confirm store.BRDConfirmation
	if err := json.Unmarshal(facts[prior].Payload, &confirm); err != nil {
		t.Fatal(err)
	}
	if confirm.Reason != "阻断项已与业务方口头确认，先按现口径发布" || confirm.V != "v0.1" {
		t.Fatalf("理由应随确认事实落账：%+v", confirm)
	}
	// 重新投影：理由仍在版本线上，确认人仍是本次会话角色。
	brd, err := store.ProjectBRD(facts, project)
	if err != nil {
		t.Fatal(err)
	}
	confirmed := brd.Confirmed()
	if confirmed == nil || confirmed.ConfirmReason != confirm.Reason || confirmed.ConfirmedBy != "BA" {
		t.Fatalf("刷新后确认理由应仍在：%+v", confirmed)
	}
	// 重试旧确认：回原结果（含理由），不再追加事实。
	code, out = brdRawStatus(t, h, http.MethodPost, root+"/confirm", nil, RoleBA)
	if code != http.StatusOK || out["reason"] != confirm.Reason {
		t.Fatalf("重试确认应回原理由：%d %v", code, out)
	}
	if got := len(brdFacts(t, h)); got != prior+1 {
		t.Fatalf("重试确认不得再落事实：%d", got)
	}
}

// 未评审也可以确认，但回执必须写明「未评审」，不能给一个看着像通过的结论。
func TestBRDConfirmWithoutReviewStillAllowed(t *testing.T) {
	h := newHarness(t)
	project := newBRDProject(t, h, "未评审项目")
	brdText(t, h, project, "# 未评审\n\n## 1. 背景\n无。")
	root := "/api/projects/" + project + "/brd/versions/v0.1"

	code, out := brdRawStatus(t, h, http.MethodPost, root+"/confirm", nil, RoleBA)
	if code != http.StatusOK {
		t.Fatalf("未评审应仍可确认：%d %v", code, out)
	}
	if out["reviewed"] != false || out["reviewVerdict"] != "" || out["reason"] != "" {
		t.Fatalf("未评审的确认回执必须写明未评审：%v", out)
	}
	// 没有评审结论时，理由不是必填；带了也照样落账（人愿意留痕就该留下）。
	brdText(t, h, project, "# 未评审第二版\n\n## 1. 背景\n无。")
	code, out = brdRawStatus(t, h, http.MethodPost, "/api/projects/"+project+"/brd/versions/v0.2/confirm",
		map[string]string{"reason": "先确认，评审稍后补"}, RoleBA)
	if code != http.StatusOK || out["reason"] != "先确认，评审稍后补" {
		t.Fatalf("未评审时带理由也应落账：%d %v", code, out)
	}
}

// 老账本重放：没有评审事实、确认 payload 没有 reason 字段，重放结果与升级前一致。
//
// 老账本里「已接受」的版本有两种来源：一种是保存事实直接写 st=accepted，
// 一种是先 brd.saved 再 brd.confirmed。用后者构造时确认必须指向当时最新草稿，
// 否则重放本身就报错——那是升级前的规则，与评审无关。这里把已接受的 v1.0 放在
// 前面，再演一条末尾的新草稿，正好覆盖「历史上确认过、后来又改了」的老账本。
func TestLegacyBRDLedgerReplaysWithoutReview(t *testing.T) {
	facts := []store.Fact{
		{Seq: 1, Type: store.FactBRDSaved, Actor: "BA", At: "12-01 10:00",
			Payload: []byte(`{"proj":"p1","v":"v1.0","at":"12-01 10:00","by":"BA","st":"draft","text":"# 旧版"}`)},
		{Seq: 2, Type: store.FactBRDConfirmed, Actor: "BA", At: "12-01 10:05",
			Payload: []byte(`{"proj":"p1","v":"v1.0","draftSeq":1}`)},
		{Seq: 3, Type: store.FactBRDSaved, Actor: "BA", At: "12-02 10:00",
			Payload: []byte(`{"proj":"p1","v":"v1.1","at":"12-02 10:00","by":"BA","st":"draft","text":"# 新版"}`)},
	}
	brd, err := store.ProjectBRD(facts, store.DefaultProject)
	if err != nil {
		t.Fatalf("老账本必须能重放：%v", err)
	}
	if brd.ConfirmedVersion != "v1.0" || brd.Latest().V != "v1.1" {
		t.Fatalf("老账本版本线不对：%+v", brd)
	}
	// 老确认事实没有 reason：空串，不报错、不补写。
	if got := brd.Version("v1.0").ConfirmReason; got != "" {
		t.Fatalf("老确认事实不应凭空多出理由：%q", got)
	}
	// 没有任何评审事实：ReviewState 返回 nil，页面显示「未评审」。
	if review, stale := brd.ReviewState(); review != nil || stale {
		t.Fatalf("老账本不应有评审：%+v stale=%v", review, stale)
	}
	// 老账本上确认（无 review、无 reason）照常可用：确认事实只要不带 reason 就能重放。
	next := append(facts, store.Fact{Seq: 4, Type: store.FactBRDConfirmed, Actor: "PA", At: "12-02 10:05",
		Payload: []byte(`{"proj":"p1","v":"v1.1","draftSeq":3}`)})
	brd, err = store.ProjectBRD(next, store.DefaultProject)
	if err != nil || brd.ConfirmedVersion != "v1.1" || brd.Version("v1.1").ConfirmReason != "" {
		t.Fatalf("无 reason 的老确认事实必须能重放：%+v %v", brd, err)
	}
}

// 评审只接受当前最新版本；对历史版本、空正文或未配置模型都直接拒绝，且不落事实。
func TestBRDReviewRejectsInvalidTargets(t *testing.T) {
	gate := make(chan struct{})
	var closeGateOnce sync.Once
	releaseGate := func() { closeGateOnce.Do(func() { close(gate) }) }
	llm := &reviewLLM{reply: reviewSuggestReply, gate: gate}
	h := newHarness(t)
	project := newBRDProject(t, h, "目标校验项目")
	brdText(t, h, project, "# 第一版")
	brdText(t, h, project, "# 第二版")
	root := "/api/projects/" + project + "/brd/versions/"
	prior := len(brdFacts(t, h))

	// 未配置模型：明确说缺什么，不排队。
	code, out := brdRawStatus(t, h, http.MethodPost, root+"v0.2/review", nil, RoleBA)
	if code != http.StatusBadRequest || !strings.Contains(out["error"].(string), "未配置 AI 模型网关") {
		t.Fatalf("未配置模型应 400：%d %v", code, out)
	}
	h.bff.WorkerModel = llm.start(t)
	t.Cleanup(releaseGate)

	// 越权、项目不存在、版本不存在、项目号对不上、历史版本，都不落事实。
	for _, tc := range []struct {
		name, path string
		body       any
		role       Role
		code       int
	}{
		{"未签名", root + "v0.2/review", nil, "", http.StatusForbidden},
		{"版本不存在", root + "v9.9/review", nil, RoleBA, http.StatusNotFound},
		{"历史版本", root + "v0.1/review", nil, RoleBA, http.StatusBadRequest},
		{"项目不存在", "/api/projects/p-missing/brd/versions/v0.2/review", nil, RoleBA, http.StatusNotFound},
	} {
		if code, out := brdRawStatus(t, h, http.MethodPost, tc.path, tc.body, tc.role); code != tc.code {
			t.Fatalf("%s 应 %d，实际 %d %v", tc.name, tc.code, code, out)
		}
	}
	if got := len(brdFacts(t, h)); got != prior {
		t.Fatalf("被拒的评审不能落事实：%d → %d", prior, got)
	}

	// 当前最新版本可以评审；同一项目并发只有第一个真的开跑，其余回 202 说明现状。
	wait := armBRDReviewWait(t)
	code, out = brdRawStatus(t, h, http.MethodPost, root+"v0.2/review", nil, RoleBA)
	if code != http.StatusAccepted || out["started"] != true {
		t.Fatalf("最新版本应受理：%d %v", code, out)
	}
	if code, out := brdRawStatus(t, h, http.MethodPost, root+"v0.2/review", nil, RoleBA); code != http.StatusAccepted || out["started"] != false {
		t.Fatalf("并发第二次应回 202 started=false：%d %v", code, out)
	}
	releaseGate()
	if err := wait(); err != nil {
		t.Fatal(err)
	}
}

// 模型失败要回显真实错误，且不往账本写一条「看起来像评审」的假结论。
func TestBRDReviewModelFailureExposesRealError(t *testing.T) {
	llm := &reviewLLM{fail: true}
	h := newHarness(t)
	h.bff.WorkerModel = llm.start(t)
	project := newBRDProject(t, h, "失败项目")
	brdText(t, h, project, "# 会失败的一版")
	root := "/api/projects/" + project + "/brd/versions/v0.1/review"
	prior := len(brdFacts(t, h))

	wait := armBRDReviewWait(t)
	if code, out := brdRawStatus(t, h, http.MethodPost, root, nil, RoleBA); code != http.StatusAccepted {
		t.Fatalf("受理失败：%d %v", code, out)
	}
	if err := wait(); err == nil {
		t.Fatal("模型失败必须回错误")
	}
	if got := len(brdFacts(t, h)); got != prior {
		t.Fatalf("评审失败不能落事实：%d → %d", prior, got)
	}
	code, got := brdRawStatus(t, h, http.MethodGet, root, nil, RolePA)
	status, _ := got["status"].(map[string]any)
	if code != http.StatusOK || got["review"] != nil || status == nil || status["running"] != false || status["error"] == "" {
		t.Fatalf("失败必须在进度里回真实错误、且没有评审结论：%d %v", code, got)
	}
}

// 评审期间 BRD 出了新版本：这次结论不落账（它已经不对应当前版本）。真实环境下
// 模型跑得比落一版新 BRD 慢，这里用桩把「落新版」塞进模型调用里制造同一种顺序。
func TestBRDReviewDroppedWhenVersionChangesMidRun(t *testing.T) {
	h := newHarness(t)
	project := newBRDProject(t, h, "竞态项目")
	brdText(t, h, project, "# 第一版\n\n## 3. 范围\n工单。")
	root := "/api/projects/" + project + "/brd/versions/v0.1/review"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		// 模型「思考」期间，另一名 BA 保存了一版新 BRD。
		brdText(t, h, project, "# 第二版\n\n## 3. 范围\n工单。")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "req-brd-review", "model": "mock-brd-review-model",
			"choices": []map[string]any{{"finish_reason": "stop", "message": map[string]any{"role": "assistant", "content": reviewSuggestReply}}},
			"usage":   map[string]any{"total_tokens": 10},
		})
	}))
	defer srv.Close()
	model, err := agentexec.NewChatModel(srv.URL, "test-key", "mock-brd-review-model")
	if err != nil {
		t.Fatal(err)
	}
	h.bff.WorkerModel = model

	wait := armBRDReviewWait(t)

	if code, out := brdRawStatus(t, h, http.MethodPost, root, nil, RoleBA); code != http.StatusAccepted {
		t.Fatalf("受理失败：%d %v", code, out)
	}
	if err := wait(); err == nil || !strings.Contains(err.Error(), "已产生新版本") {
		t.Fatalf("版本变化应丢掉本次结论并说明原因：%v", err)
	}
	for _, f := range brdFacts(t, h) {
		if f.Type == store.FactBRDReviewed {
			t.Fatalf("过期结论不能落账：%+v", f)
		}
	}
}

// brdText 存一版 BRD 草稿并返回版本号。
func brdText(t *testing.T, h *harness, project, text string) string {
	t.Helper()
	resp, out := h.do(t, http.MethodPost, "/api/brd?proj="+project, map[string]string{"text": text}, RoleBA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("保存 BRD 失败：%d %v", resp.StatusCode, out)
	}
	return out["v"].(string)
}

// brdRawStatus 发请求并解 JSON；code 是 HTTP 状态码。
func brdRawStatus(t *testing.T, h *harness, method, path string, body any, role Role) (int, map[string]any) {
	t.Helper()
	resp, out := h.do(t, method, path, body, role)
	return resp.StatusCode, out
}
