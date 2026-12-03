package agentexec

import (
	"context"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
)

// 测试用的编排：质检员（会话 → 读会话 → 检索 → 判定 → 分支 → 人工 → 回执）。
func qcFlow() *domain.Flow {
	return &domain.Flow{
		Nodes: []domain.FlowNode{
			{ID: "n1", N: "会话进入", T: domain.NodeStart,
				Cfg: map[string]any{"vars": []any{
					[]any{"sessionId", "string", "必填", "调度器"},
					[]any{"orderId", "string", "必填", "会话元数据"},
				}}},
			{ID: "n2", N: "读会话", T: domain.NodeTool,
				Cfg: map[string]any{"tool": "session.read", "approve": "不需要（只读）"}},
			{ID: "n3", N: "检索口径", T: domain.NodeKB,
				Cfg: map[string]any{"out": "chunks[]（带出处与文档版本）"}},
			{ID: "n4", N: "合规判定", T: domain.NodeLLM,
				Cfg: map[string]any{"temp": 0, "out": "verdict{risk, hits[]}",
					"prompt": "你是质检员，逐条检查承诺疗效与绝对化用语。"}},
			{ID: "n5", N: "风险分级", T: domain.NodeBranch,
				Cfg: map[string]any{
					"pre":   "先跑 guard.check：医疗承诺 / 疗效保证 / 退费承诺 三类红线",
					"conds": []any{[]any{"risk == \"high\"", "转人工复核"}, []any{"else", "出报告入库"}},
				}},
			{ID: "n6", N: "转人工", T: domain.NodeHITL,
				Cfg: map[string]any{"who": "质检员（人工）", "timeout": "4 小时",
					"onTimeout": "升级给质检组长，不出自动结论"}},
			{ID: "n7", N: "回执入库", T: domain.NodeEnd,
				Cfg: map[string]any{"tool": "report.write"}},
		},
		Edges: [][3]string{
			{"n1", "n2", ""}, {"n2", "n3", ""}, {"n3", "n4", ""}, {"n4", "n5", ""},
			{"n5", "n6", "high"}, {"n5", "n7", "常规"}, {"n6", "n7", ""},
		},
	}
}

// 白名单要和编排对得上：执行器现在按名单拦，没写名单的 Agent 一个工具都调不了。
// 这组用例测的是判定逻辑本身，所以给一份刚好够用的名单。
func qcAgent() *domain.Agent {
	return &domain.Agent{ID: "x-qc", Name: "X-质检员", Flow: qcFlow(),
		Tools: []string{"session.read", "report.write"}}
}

func TestPublishedQAUsesComplianceRules(t *testing.T) {
	a := qcAgent()
	a.ID = "qa-agent"
	run, err := (&Exec{}).Execute(t.Context(), a, map[string]any{"sessionId": "S-20261124-0912"})
	if err != nil {
		t.Fatal(err)
	}
	if run.Output["risk"] != "high" || !run.Escalated {
		t.Fatalf("质检产物没有执行合规判定：%+v", run.Output)
	}
}

// 命中红线的会话应判 high 并走人工分支。
func TestJudgeProducesRealVerdict(t *testing.T) {
	e := &Exec{}
	run, err := e.Execute(context.Background(), qcAgent(), map[string]any{
		"sessionId": "S-20261124-0912",
		"orderId":   "ORD-88213",
	})
	if err != nil {
		t.Fatal(err)
	}
	if run.Output["risk"] != "high" {
		t.Fatalf("「年轻五岁没问题」应判 high，实际 %v", run.Output["risk"])
	}
	hits, _ := run.Output["hits"].([]any)
	if len(hits) == 0 {
		t.Fatal("应给出命中证据")
	}
	first, _ := hits[0].(map[string]any)
	if first["rule"] != "R-03" {
		t.Fatalf("应命中 R-03，实际 %v", first["rule"])
	}
	if !run.Escalated {
		t.Fatal("判 high 应转人工")
	}
	if len(run.Branch) == 0 || run.Branch[0] != "high" {
		t.Fatalf("应走 high 分支，实际 %v", run.Branch)
	}
}

// 正常会话应判 normal 且不出结论，走「出报告入库」。
func TestNormalSessionDoesNotEscalate(t *testing.T) {
	e := &Exec{}
	run, err := e.Execute(context.Background(), qcAgent(), map[string]any{
		"sessionId": "S-20261124-1010", // 「好的谢谢」
		"orderId":   "ORD-88301",
	})
	if err != nil {
		t.Fatal(err)
	}
	if run.Output["risk"] != "normal" {
		t.Fatalf("正常会话应判 normal，实际 %v", run.Output["risk"])
	}
	if run.Escalated {
		t.Fatal("正常会话不该转人工")
	}
	if len(run.Branch) == 0 || run.Branch[0] != "常规" {
		t.Fatalf("应走常规分支，实际 %v", run.Branch)
	}
}

// 关键性质：输入变了，输出必须跟着变——回放做不到这一点。
func TestDifferentInputProducesDifferentOutput(t *testing.T) {
	e := &Exec{}
	bad, err := e.Execute(context.Background(), qcAgent(), map[string]any{"sessionId": "S-20261124-0912"})
	if err != nil {
		t.Fatal(err)
	}
	good, err := e.Execute(context.Background(), qcAgent(), map[string]any{"sessionId": "S-20261124-1010"})
	if err != nil {
		t.Fatal(err)
	}
	if bad.Output["risk"] == good.Output["risk"] {
		t.Fatalf("不同输入应得出不同判定：%v vs %v", bad.Output["risk"], good.Output["risk"])
	}
	if bad.Raw == good.Raw {
		t.Fatal("不同输入的输出内容不应相同（那说明是回放）")
	}
}

// 知识库检索要真命中，并且带出处、库版本与命中分。
func TestKnowledgeSearchReturnsSources(t *testing.T) {
	e := &Exec{}
	chunks, _ := e.search(&domain.Agent{ID: "x-qc"}, "承诺疗效 年轻五岁", 5)
	if len(chunks) == 0 {
		t.Fatal("应检索到文档")
	}
	c := chunks[0]
	if c["lib"] == "" || c["title"] == "" {
		t.Fatalf("检索结果应带出处：%v", c)
	}
	// 验收标准：chunk 带 doc / ver / score。ver 允许为空（语料文档没写、库也没登记），
	// 但字段必须在，且 score 是正整数。
	if _, ok := c["doc"]; !ok {
		t.Fatalf("chunk 应带 doc 字段：%v", c)
	}
	if _, ok := c["ver"]; !ok {
		t.Fatalf("chunk 应带 ver 字段（可为空串，但不能缺）：%v", c)
	}
	if s, ok := c["score"].(int); !ok || s <= 0 {
		t.Fatalf("chunk 的 score 应为正整数：%v", c["score"])
	}
}

// docVer：文档自带 ver 优先，否则按库名到 Agent 的 KB 里取。
func TestDocVerPrefersDocThenLibThenEmpty(t *testing.T) {
	a := &domain.Agent{ID: "x", KB: &domain.KB{Libs: []domain.KBLib{{N: "产品口径字典", V: "2026.11.1"}}}}
	if v := docVer(a, kbDoc{Lib: "产品口径字典", Doc: "热玛吉", Ver: "v9"}); v != "v9" {
		t.Fatalf("文档自带版本应优先，得到 %q", v)
	}
	if v := docVer(a, kbDoc{Lib: "产品口径字典", Doc: "热玛吉"}); v != "2026.11.1" {
		t.Fatalf("没写版本时应回退到库版本，得到 %q", v)
	}
	if v := docVer(a, kbDoc{Lib: "未登记的库", Doc: "x"}); v != "" {
		t.Fatalf("查不到版本时返回空，不编一个，得到 %q", v)
	}
	if v := docVer(nil, kbDoc{Lib: "产品口径字典"}); v != "" {
		t.Fatalf("没有 Agent 时返回空，得到 %q", v)
	}
}

// ctxFlow 是一个最小的「开始 → 检索 → 结束」编排，专门喂一条确定的 query，
// 用来验装配事实本身（不掺会话读取与判定的分支）。
func ctxFlow(query string) *domain.Flow {
	return &domain.Flow{
		Nodes: []domain.FlowNode{
			{ID: "n1", N: "会话进入", T: domain.NodeStart,
				Cfg: map[string]any{"vars": []any{[]any{"sessionText", "string", "必填", "会话"}}}},
			{ID: "n3", N: "检索口径", T: domain.NodeKB,
				Cfg: map[string]any{"topK": 3}},
			{ID: "n4", N: "结束", T: domain.NodeEnd},
		},
		Edges: [][3]string{{"n1", "n3", ""}, {"n3", "n4", ""}},
	}
}

// 装配事实：一次试跑至少一条装配结果，字段可解析，
// 且「载入 N 篇 / 省略 M 篇（原因）」不互相矛盾。
func TestExecuteEmitsContextAssembly(t *testing.T) {
	e := &Exec{}
	// 语料里确有文档命中这几个词（见 TestKnowledgeSearchReturnsSources）。
	a := &domain.Agent{
		ID: "x-qc", Flow: ctxFlow("承诺疗效 年轻五岁"),
		KB: &domain.KB{Libs: []domain.KBLib{{N: "医美合规规则库", V: "2026.10.20"}}},
	}
	run, err := e.Execute(context.Background(), a, map[string]any{"sessionText": "承诺疗效 年轻五岁"})
	if err != nil {
		t.Fatal(err)
	}
	if len(run.Assemblies) == 0 {
		t.Fatal("一次试跑至少要有一条装配结果")
	}
	asm := run.Assemblies[0]
	if asm.Node != "n3" || asm.Query == "" {
		t.Fatalf("装配结果要说清哪个节点、查了什么：%+v", asm)
	}
	if len(asm.Loaded) == 0 {
		t.Fatalf("这条查询应载入文档：%+v", asm)
	}
	for _, c := range asm.Loaded {
		if c.Doc == "" || c.Score <= 0 {
			t.Fatalf("载入项要带 doc 与正分：%+v", c)
		}
		if c.Class == "" {
			t.Fatalf("载入项要标四类边界：%+v", c)
		}
	}
	if asm.Budget.Total != 1.0 {
		t.Fatalf("预算总量应为 1.0：%+v", asm.Budget)
	}
	if asm.Budget.Used <= 0 || asm.Budget.Used > 1.0 {
		t.Fatalf("预算占用应落在 (0,1]：%+v", asm.Budget)
	}
	// 省了就要说清为什么；没省就不该编原因。
	if asm.Omitted.Count > 0 && asm.Omitted.Reason == "" {
		t.Fatalf("有省略时必须给出原因：%+v", asm.Omitted)
	}
	if asm.Omitted.Count == 0 && asm.Omitted.Reason != "" {
		t.Fatalf("没省略却给了原因，是编的：%+v", asm.Omitted)
	}
}

// 一片没命中也要留装配事实：载入 0 篇本身就是「这轮没召回」的证据，
// 不能因为结果为空就什么都不记。此时省略原因必须为空（不是被 topK 截的）。
func TestExecuteRecordsEmptyAssembly(t *testing.T) {
	e := &Exec{}
	a := &domain.Agent{ID: "x-qc", Flow: ctxFlow("完全无关的词")}
	run, err := e.Execute(context.Background(), a, map[string]any{"sessionText": "完全无关的词"})
	if err != nil {
		t.Fatal(err)
	}
	if len(run.Assemblies) != 1 {
		t.Fatalf("命中 0 篇也要有一条装配结果，实际 %d", len(run.Assemblies))
	}
	asm := run.Assemblies[0]
	if len(asm.Loaded) != 0 {
		t.Fatalf("这条查询不该命中：%+v", asm.Loaded)
	}
	if asm.Omitted.Count != 0 || asm.Omitted.Reason != "" {
		t.Fatalf("没命中不是被截断，不该编省略：%+v", asm.Omitted)
	}
	if asm.Budget.Used != 0 {
		t.Fatalf("没载入正文时预算占用应为 0：%+v", asm.Budget)
	}
	// query 读到了、只是没命中，归因要写「没召回」，不能混成「没读到输入」。
	if !strings.Contains(asm.Note, "没召回") || strings.Contains(asm.Note, "没读到输入") {
		t.Fatalf("读到了 query 但没命中，应归因「没召回」：%q", asm.Note)
	}
}

// query 为空 = 根本没读到输入（查都没查），不是「没召回」。
// 两者修法不同：一个去补输入、一个去补知识库，归因必须算出来，不能猜（宪法 II）。
func TestEmptyAssemblyNotesMissingInput(t *testing.T) {
	got := assemblyNote("", 0)
	if !strings.Contains(got, "没读到输入") {
		t.Fatalf("query 为空应归因「没读到输入」：%q", got)
	}
	// 有载入时不归因，留空。
	if n := assemblyNote("热玛吉", 3); n != "" {
		t.Fatalf("有载入时不该归因：%q", n)
	}
}

// topK 截断：把 topK 压到 1，命中多篇时必须如实报「省略 = 命中数 - 1」。
func TestAssemblyReportsTopKTruncation(t *testing.T) {
	e := &Exec{}
	a := qcAgent()
	// 用一个宽查询让多篇命中，再压 topK=1，逼出省略。
	chunks, omitted := e.search(a, "承诺 疗效 规则 样本 年轻", 1)
	if len(chunks) != 1 {
		t.Fatalf("topK=1 只应返回 1 篇，实际 %d", len(chunks))
	}
	if omitted <= 0 {
		t.Fatalf("命中多篇只留 1 篇时，省略数应 >0，实际 %d", omitted)
	}
	// 装配时把省略数与 chunks 一起交给事实：原因要指明是 topK 截断。
	asm := assembleContext("n3", "q", chunks, omitted)
	if asm.Omitted.Count != omitted {
		t.Fatalf("省略数应如实取检索结果（%d），实际 %d", omitted, asm.Omitted.Count)
	}
	if asm.Omitted.Reason == "" || !strings.Contains(asm.Omitted.Reason, "topK") {
		t.Fatalf("省略原因要指明是 topK 截断：%q", asm.Omitted.Reason)
	}
}

// 催缴：欠费 86000 应 escalate（超过 5 万转人工线）。
func TestDunEscalatesLargeAmount(t *testing.T) {
	e := &Exec{}
	flow := &domain.Flow{
		Nodes: []domain.FlowNode{
			{ID: "n1", N: "派发任务", T: domain.NodeStart,
				Cfg: map[string]any{"vars": []any{[]any{"customerId", "string", "必填", "策略引擎"}}}},
			{ID: "n2", N: "读账单", T: domain.NodeTool,
				Cfg: map[string]any{"tool": "bill.read"}},
			{ID: "n3", N: "生成话术", T: domain.NodeLLM,
				Cfg: map[string]any{"temp": 0.3, "out": "draft{text, escalate, reason}"}},
			{ID: "n4", N: "要人工吗", T: domain.NodeBranch,
				Cfg: map[string]any{"conds": []any{
					[]any{"escalate", "转人工处理"}, []any{"else", "出稿等发送"}}}},
			{ID: "n5", N: "转人工", T: domain.NodeHITL,
				Cfg: map[string]any{"who": "管家（人工）", "timeout": "2 小时"}},
			{ID: "n6", N: "出稿待发", T: domain.NodeEnd},
		},
		Edges: [][3]string{
			{"n1", "n2", ""}, {"n2", "n3", ""}, {"n3", "n4", ""},
			{"n4", "n5", "需确认"}, {"n4", "n6", "直接出稿"}, {"n5", "n6", "人处理后"},
		},
	}
	a := &domain.Agent{ID: "x-dun", Name: "X-催缴专员", Flow: flow,
		Tools: []string{"bill.read"}}
	run, err := e.Execute(context.Background(), a, map[string]any{"customerId": "C-40914"})
	if err != nil {
		t.Fatal(err)
	}
	if run.Output["escalate"] != true {
		t.Fatalf("欠费 86000 应升级转人工，实际 %v", run.Output["escalate"])
	}
	if !run.Escalated {
		t.Fatal("应转人工")
	}
	draft, _ := run.Output["draft"].(string)
	if draft == "" {
		t.Fatal("应生成话术草稿")
	}
}

// 越界工具不许执行：闸红了不算数，试跑也不经过闸，执行器自己得拦。
//
// 拦的方式是「这个节点不调工具、留一条 tool.blocked」，不是让整轮失败：
// 试跑的价值是让人看见「这一版编排在哪儿会被拒」，整轮报错反而看不出
// 还有几个节点越界、后面会不会又踩到。被拒节点不许产出该工具的正常输出。
func TestExecuteBlocksToolOutsideAllowlist(t *testing.T) {
	e := &Exec{}
	a := qcAgent()
	a.Tools = []string{"report.write"} // 编排要用 session.read，名单里只给了另一个

	run, err := e.Execute(context.Background(), a, map[string]any{"sessionId": "S-20261124-0912"})
	if err != nil {
		t.Fatalf("越界不该让整轮失败（否则试跑页看不到被拒次数）：%v", err)
	}
	var blocked *NodeRun
	for i := range run.Nodes {
		if run.Nodes[i].ID == "n2" {
			blocked = &run.Nodes[i]
		}
	}
	if blocked == nil {
		t.Fatalf("应记录到 n2 这个节点：%+v", run.Nodes)
	}
	if blocked.Out["blocked"] != true {
		t.Fatalf("n2 应被标成 blocked：%v", blocked.Out)
	}
	if blocked.Out["tool"] != "session.read" {
		t.Fatalf("被拒记录要点名工具：%v", blocked.Out)
	}
	// 真的没调用：会话读取才有的字段一个都不许出现。
	for _, k := range []string{"customerText", "agentText", "account", "silenceMinutes"} {
		if _, leaked := blocked.Out[k]; leaked {
			t.Fatalf("被拒的节点不许产出工具的正常输出，泄漏了 %s：%v", k, blocked.Out)
		}
	}
	if len(blocked.Notes) == 0 || !strings.Contains(strings.Join(blocked.Notes, " "), "tool.blocked") {
		t.Fatalf("要留下可查的 tool.blocked 记录：%v", blocked.Notes)
	}
}

// 白名单为空是「没给权限」，不是「不限制」：每个工具节点都被拦。
func TestExecuteBlocksWhenAllowlistIsEmpty(t *testing.T) {
	e := &Exec{}
	a := qcAgent()
	a.Tools = nil

	run, err := e.Execute(context.Background(), a, map[string]any{"sessionId": "S-20261124-0912"})
	if err != nil {
		t.Fatalf("空名单不该让整轮失败：%v", err)
	}
	blockedCount := 0
	for _, n := range run.Nodes {
		if n.Out != nil && n.Out["blocked"] == true {
			blockedCount++
			if !strings.Contains(strings.Join(n.Notes, " "), "没有工具白名单") {
				t.Fatalf("理由要说清是「没给名单」而不是「名单里没有它」：%v", n.Notes)
			}
		}
	}
	if blockedCount == 0 {
		t.Fatalf("没有白名单时，编排里每个工具节点都该被拦：%+v", run.Nodes)
	}
}

// 编排不合法时要拒绝执行，而不是跑出一堆假结果。
func TestExecuteRejectsInvalidFlow(t *testing.T) {
	e := &Exec{}
	bad := &domain.Agent{ID: "x", Flow: &domain.Flow{
		Nodes: []domain.FlowNode{{ID: "n1", N: "只有结束", T: domain.NodeEnd}},
	}}
	if _, err := e.Execute(context.Background(), bad, nil); err == nil {
		t.Fatal("没有开始节点的编排必须被拒绝")
	}
}

// `.length > 0` 这种写法必须真的能用。
//
// 早先 evalCond 先按 `>` 拆成 "hits.length" 与 "0"，再去上游找一个
// 名叫 "hits.length" 的字段——永远找不到，于是这一半条件永远为假，
// 需要转人工的对话被判成不用转。真实编排里就有
// "escalate || hits.length > 0" 这样的条件。
func TestLengthConditionIsEvaluated(t *testing.T) {
	e := &Exec{}
	outs := map[string]map[string]any{
		"n4": {"hits": []any{map[string]any{"rule": "R-03"}, map[string]any{"rule": "R-05"}},
			"escalate": false},
	}
	// 只有 hits 命中综述时，右侧这半边要顶得住。
	if !e.evalCond("hits.length > 0", outs) {
		t.Fatal("hits 有 2 条，hits.length > 0 应为真")
	}
	if !e.evalCond("escalate || hits.length > 0", outs) {
		t.Fatal("escalate 为假但 hits 非空，整体应为真")
	}
	// 没有命中时不能误判。
	if e.evalCond("hits.length > 0", map[string]map[string]any{"n4": {"hits": []any{}}}) {
		t.Fatal("hits 为空，hits.length > 0 应为假")
	}
	// 字段比较照常。
	outs2 := map[string]map[string]any{"n4": {"risk": "high"}}
	if !e.evalCond(`risk == "high"`, outs2) {
		t.Fatal(`risk == "high" 应为真`)
	}
	if e.evalCond(`risk == "low"`, outs2) {
		t.Fatal(`risk == "low" 应为假`)
	}
}

// 同样的输入必须得到同样的结论：上游有多个节点时，
// 取同名字段不能靠 map 的随机迭代顺序。
func TestLookupIsDeterministic(t *testing.T) {
	e := &Exec{}
	outs := map[string]map[string]any{
		"n9": {"flag": true},
		"n2": {"flag": false},
	}
	for i := 0; i < 50; i++ {
		if got := e.lookup("flag", outs); got != false {
			t.Fatalf("应取节点 id 最小的那个输出（n2=false），第 %d 次得到 %v", i, got)
		}
	}
}
