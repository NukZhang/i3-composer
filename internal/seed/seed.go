// Package seed 提供可演示的起点数据。
//
// 数据本身来自原型 v2.6（AGENT_META / WORKERS / AG_FLOW / KB_META / VCHECK），
// 这里只做一次性的「把原型演示数据转成事实」的工作：种子必须是事实，
// 不能是前端内存——否则刷新就没了，那正是 v2.1 之前的老问题。
//
// 但种子也必须诚实：
//
//   - 它写的每条事实，actor 都是 seed（不是「张昆」「PA」），
//     页面上一眼能看出「这是演示数据，不是真发生的」。
//   - 制品带真内容：文档有正文，代码是可编译的 Go 模块。
//   - 提交的 digest 是真构建出来的（跑一次 go build 拿二进制摘要），
//     不是拿树摘要拼一个假的 sha256:baseline。
//
// 想从零开始验证全链路：SEED_DEMO=0 —— 账本就是空的，
// 从建单元、建任务到发起、测试、构建、部署、发布全程自己走。
package seed

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"

	"github.com/zhangkun/i3-composer/internal/codegen"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

//go:embed agents.json
var agentsJSON []byte

//go:embed checks.json
var checksJSON []byte

// ActorSeed 是种子事实的作者标记。
//
// 页面据此把「演示数据」和「真发生的事」区分开：种子里的一切都是
// 造出来给人看的起点，不是工作记录。
const ActorSeed = "seed"

// BuildFunc 真的构建一次，返回产物 digest 与「是否产出了可执行文件」。
//
// 种子用它给基线提交一个真 digest：种子说「这棵树构建过」，
// 那 digest 就得是真的构建出来的，而不是树摘要拼的。
type BuildFunc func(ctx context.Context, pbc, commit string, kind domain.UnitKind, files map[string]string) (digest string, binary bool, err error)

// Options 是种子的可选项。
type Options struct {
	// Build 为 nil 时不构建，基线提交就没有 digest（四闸会如实变红）。
	Build BuildFunc
	// Test 为 nil 时基线没有测试事实——打 tag 会如实说「HEAD 没有测试结果」。
	// 传进来的是真跑一遍：PBC 跑 go test，Agent 跑定义校验。
	Test TestFunc
}

// TestFunc 真跑一遍测试，返回真实条数。
type TestFunc func(ctx context.Context, pbc, commit string, kind domain.UnitKind, files map[string]string) (pass, total int, failures []string, err error)

// seedExecution 先取得构建和测试的真实结果。隔离执行器尚不可用时，
// 不推进版本线，避免下次启动将写了一半的单元当作已初始化。
type seedExecution struct {
	digest string
	binary bool
	test   map[string]any
}

func prepareSeedExecution(ctx context.Context, opts Options, scope, pbc, codeVersion, commit string, kind domain.UnitKind, files map[string]string) (seedExecution, error) {
	var evidence seedExecution
	if opts.Test != nil {
		pass, total, failures, err := opts.Test(ctx, pbc, commit, kind, files)
		if err != nil {
			return evidence, fmt.Errorf("%s测试失败（%s）：%w", scope, pbc, err)
		}
		evidence.test = map[string]any{"commit": commit, "pass": pass, "total": total, "failures": failures, "by": "x-qa"}
	}
	if opts.Build != nil {
		digest, binary, err := opts.Build(ctx, pbc, codeVersion, kind, files)
		if err != nil {
			return evidence, fmt.Errorf("%s构建失败（%s）：%w", scope, pbc, err)
		}
		evidence.digest, evidence.binary = digest, binary
	}
	return evidence, nil
}

// Agents 解出 9 名数字员工的定义（7 名平台员工 + 2 个交付 Agent 产物；v2.7 新增独立 X-代码评审官，IL48ZS 新增 X-系统架构师）。
// 返回的是值拷贝，调用方可以随便改。
func Agents() ([]domain.Agent, error) {
	var out []domain.Agent
	if err := json.Unmarshal(agentsJSON, &out); err != nil {
		return nil, fmt.Errorf("解析 seed/agents.json 失败：%w", err)
	}
	for i := range out {
		// 种子代表「已经构建过、评测过」的状态：先算 digest，再把最近一次
		// 评测标在同一 digest 上，否则「评测针对旧版本」的闸会误报。
		d := domain.AgentDigest(out[i])
		out[i].Digest = d
		if len(out[i].Runs) > 0 {
			out[i].Runs[0].Digest = d
		}
	}
	return out, nil
}

// checkSpec 是一个单元的验收清单与历史 bug。
type checkSpec struct {
	Checks  []domain.Check  `json:"checks"`
	Defects []domain.Defect `json:"defects"`
}

// Checks 解出三个单元的真人验收清单（原型 VCHECK / vBugs）。
func Checks() (map[string]checkSpec, error) {
	var out map[string]checkSpec
	if err := json.Unmarshal(checksJSON, &out); err != nil {
		return nil, fmt.Errorf("解析 seed/checks.json 失败：%w", err)
	}
	return out, nil
}

// Unit 是种子里的交付单元登记。进度（提交/tag）由各自的 PBC 日志产生，
// 这里只登记「项目里有哪些单元、各自是什么构成」。
type Unit struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Code    string `json:"code"`
	Kind    string `json:"kind"`
	AgentID string `json:"agentId,omitempty"`
}

// Units 对应原型 v3.2 的四个单元：两个 PBC、两个 Agent 产物。
//
// v3.0 起没有「组合」这种单元：一个单元只有一个 tag，组合是发布编排里的
// 一次勾选，不是单元的属性。催缴被拆成「催缴策略（PBC）」与
// 「催缴话术 Agent（产物）」，两边的交付各自独立。
func Units() []Unit {
	return []Unit{
		{ID: "fee", Name: "收费缴费", Code: "PBC-FEE", Kind: "pbc"},
		{ID: "qa", Name: "交付质检 Agent", Code: "AGENT-QA", Kind: "agent", AgentID: "qa-agent"},
		{ID: "dun", Name: "催缴策略", Code: "PBC-DUN", Kind: "pbc"},
		{ID: "dunx", Name: "催缴话术 Agent", Code: "AGENT-DUN", Kind: "agent", AgentID: "dun-agent"},
	}
}

// removedUnits 是从演示项目里撤掉的单元（工单与收费重复）。
var removedUnits = []string{"ticket"}

// Run 写演示起点。可重复执行：每条日志各自判空，已存在的日志原样保留。
//
// 为什么按日志判空而不是「整体判空」：v2.1 时期只种了 fee，v2.6 又迁了
// 单元与 Agent 定义。整体判空会让老环境的账本永远补不上新结构，
// 而按日志 + 按 OpID 判空既能补新，又不会给已有数据重复种。
func Run(ctx context.Context, log *store.Store, opts Options) error {
	// 先种三个单元自己的日志（制品、基线、提交、工作项），
	// 再种项目级的登记与 BRD —— 顺序反了会让单元日志提前非空、跳过种子。
	if err := seedUnits(ctx, log, opts); err != nil {
		return err
	}
	// v3.0 新增的第四个单元（催缴话术 Agent）：独立 OpID，老账本原地补上。
	if err := seedDunx(ctx, log, opts); err != nil {
		return err
	}
	// 老账本（v2.1/v2.3）里的制品是空壳：没有正文、没有代码。
	// 补一份真内容上去，否则「构建/测试/部署」这三步对着空壳跑，
	// 等于什么都没验证。
	if err := backfillContent(ctx, log, opts); err != nil {
		return err
	}
	if err := seedProject(ctx, log); err != nil {
		return err
	}
	// v2.7：工作空间 → 项目。要先有项目，单元才有地方挂。
	if err := seedProjects(ctx, log); err != nil {
		return err
	}
	if err := seedAgents(ctx, log); err != nil {
		return err
	}
	return seedChecks(ctx, log)
}

// backfillContent 给老账本补真内容。
//
// v2.1/v2.3 时期种子只写了版本号和一句话，内容是空的。现在的执行侧
// 要真的编译、真的跑测试，所以那些制品必须带上真代码与真文档。
//
// 补的方式是一次正常的「变更 + 提交」：新版本带上内容，引用闭合，
// 再真构建一次拿 digest。它是一条事实，不是内存里的补丁。
func backfillContent(ctx context.Context, log *store.Store, opts Options) error {
	for _, u := range Units() {
		facts, err := log.Load(ctx, u.ID)
		if err != nil {
			return err
		}
		if len(facts) == 0 {
			continue // 空日志由 seedUnits 正常种
		}
		v, err := store.Project(u.ID, facts)
		if err != nil {
			return err
		}
		if len(v.Commits) == 0 {
			continue
		}
		head := v.Commits[0]
		codeVer, ok := findVersion(v.Versions, domain.Code, head.Tree[domain.Code])
		if !ok || len(codeVer.Files) > 0 {
			continue // 已经有真内容
		}
		spec := pbcSpec{title: "补齐制品内容：让构建与测试有真实输入", kind: u.Kind}
		if err := writeContentVersion(ctx, log, u, spec, opts); err != nil {
			return err
		}
	}
	return nil
}

// findVersion 在版本线里按版本号找一版。
func findVersion(versions map[domain.Artifact][]domain.Version, t domain.Artifact, v string) (domain.Version, bool) {
	for _, x := range versions[t] {
		if x.V == v {
			return x, true
		}
	}
	return domain.Version{}, false
}

// writeContentVersion 为一个单元写一整套带内容的制品版本 + 一次提交。
func writeContentVersion(ctx context.Context, log *store.Store, u Unit, spec pbcSpec, opts Options) error {
	const at = "11-24 12:00"
	cspec := codegen.Spec{
		UnitID: u.ID, UnitName: u.Name, Kind: u.Kind,
		Title: spec.title, Change: "feature", At: at, DemoBilling: u.Kind == "pbc",
	}
	docs := codegen.Docs(cspec)
	code := map[string]string{}
	if u.Kind == "agent" {
		code = map[string]string{
			"agent/definition.json": codegen.JSON(map[string]any{
				"unit": u.ID, "name": u.Name, "version": "1.0.1",
				"title": spec.title, "generated": at,
				"stages": []string{"方案", "原型", "构建", "验证", "发布"},
			}),
			"agent/README.md": "# " + u.Name + " · Agent 定义\n\n> 演示种子 · " + at + "\n\n" +
				"本单元交付的是一份编排定义，不是一个进程。\n",
		}
	} else {
		for _, f := range codegen.Files(cspec) {
			code[f.Path] = f.Content
		}
	}

	// 新版本号从当前最新版本往后推。
	facts, err := log.Load(ctx, u.ID)
	if err != nil {
		return err
	}
	v, err := store.Project(u.ID, facts)
	if err != nil {
		return err
	}
	newV := map[domain.Artifact]string{}
	for _, t := range domain.Order {
		nv, err := domain.NextVersion(domain.Latest(v.Versions, t))
		if err != nil {
			return err
		}
		newV[t] = nv
	}
	no := "1.0.2"
	if len(v.Commits) > 0 {
		if n, err := domain.NextVersion(v.Commits[0].No); err == nil {
			no = n
		}
	}
	evidence, err := prepareSeedExecution(ctx, opts, "补内容后", u.ID, newV[domain.Code], no, domain.ParseKind(u.Kind), code)
	if err != nil {
		return err
	}
	// 衍生引用按「新版本表」算，保证提交时引用闭合。
	latestOf := func(t domain.Artifact) string { return newV[t] }

	vers := []domain.Version{
		{T: domain.PRD, V: newV[domain.PRD], At: at, By: ActorSeed, Source: "生成", St: domain.StAccepted,
			MD: docs[domain.PRD], Note: spec.title},
		{T: domain.Proto, V: newV[domain.Proto], At: at, By: "x-ui", Source: "生成", St: domain.StAccepted,
			MD: docs[domain.PRD], DF: domain.DeriveRefs(domain.Proto, latestOf), Note: "三屏：列表 / 生成 / 对账"},
		{T: domain.AD, V: newV[domain.AD], At: at, By: "x-fe", Source: "生成", St: domain.StAccepted,
			MD: docs[domain.AD], DF: domain.DeriveRefs(domain.AD, latestOf), Note: "单库设计"},
		{T: domain.AT, V: newV[domain.AT], At: at, By: "x-qa", Source: "生成", St: domain.StAccepted,
			MD: docs[domain.AT], DF: domain.DeriveRefs(domain.AT, latestOf), Note: "5 条 Given/When/Then"},
		{T: domain.Backlog, V: newV[domain.Backlog], At: at, By: "x-ba", Source: "生成", St: domain.StAccepted,
			MD: docs[domain.Backlog], DF: domain.DeriveRefs(domain.Backlog, latestOf), Note: "story / task 拆分"},
		{T: domain.Code, V: newV[domain.Code], At: at, By: "x-fe", Source: "生成", St: domain.StAccepted,
			Files: code, DF: domain.DeriveRefs(domain.Code, latestOf), Note: "基线代码"},
	}
	for _, ver := range vers {
		op := "seed/v26/content/" + u.ID + "/" + ver.T.String()
		if _, err := log.AppendOp(ctx, u.ID, op, store.FactArtifactDrafted, ver.By, ver); err != nil {
			return err
		}
	}
	tree := domain.Tree{}
	for _, t := range domain.Order {
		tree[t] = newV[t]
	}
	c := domain.Commit{
		No: no, Tree: tree, By: ActorSeed, At: at, Msg: spec.title, Type: "feature",
		TreeSHA: domain.TreeSHA(tree), Digest: evidence.digest,
	}
	if _, err := log.AppendOp(ctx, u.ID, "seed/v26/content/"+u.ID+"/commit", store.FactCommitCreated, ActorSeed, c); err != nil {
		return err
	}
	if evidence.digest != "" {
		if _, err := log.AppendOp(ctx, u.ID, "seed/v26/content/"+u.ID+"/build", store.FactBuildSucceeded, ActorSeed,
			map[string]any{"commit": no, "digest": evidence.digest, "binary": evidence.binary}); err != nil {
			return err
		}
	}
	if evidence.test != nil {
		if _, err := log.AppendOp(ctx, u.ID, "seed/v26/content/"+u.ID+"/test", store.FactTestRun, "x-qa", evidence.test); err != nil {
			return err
		}
	}
	return nil
}

// seedUnits 写四个交付单元各自的日志。
//
// 状态与原型 v3.0/v3.2 的当前现场一致：两个 PBC、两个 Agent 产物；
// dun（催缴策略）验收 20/22 且打过 v2.0.0，dunx（话术 Agent）评测 35/38
// 未达 95%、没有 tag——编排页默认打开就是「2 就绪 / 2 阻塞」。
func seedUnits(ctx context.Context, log *store.Store, opts Options) error {
	// fee：验收 1/6，没打 tag → 阻塞。工作项带 story / task 分层。
	if err := seedPBC(ctx, log, "fee", "收费缴费", pbcSpec{
		title: "收费缴费基线",
		items: []store.Item{
			{ID: "US-01", Title: "业主查看并支付账单", PT: 5, St: "done", Owner: "x-fe",
				Kind: "Story", PBC: "fee", Type: "new", Mode: "guided", Env: "test",
				Run: "verified", Version: "1.0.2", By: ActorSeed},
			{ID: "T-011", Parent: "US-01", Title: "缴费单列表页 + 账期筛选", PT: 3, St: "done", Owner: "x-ui",
				Kind: "Task", PBC: "fee", Type: "feature", Mode: "fast", Env: "test", Run: "verified", By: ActorSeed},
			{ID: "T-012", Parent: "US-01", Title: "支付回调与幂等键", PT: 3, St: "doing", Owner: "x-fe",
				Kind: "Task", PBC: "fee", Type: "feature", Mode: "fast", Env: "test", Run: "running", By: ActorSeed},
			{ID: "US-02", Title: "管家批量生成缴费单", PT: 8, St: "doing", Owner: "x-fe",
				Kind: "Story", PBC: "fee", Type: "feature", Mode: "fast", Env: "test",
				Run: "idea", By: ActorSeed},
			{ID: "T-021", Parent: "US-02", Title: "批量生成接口与预览", PT: 5, St: "doing", Owner: "x-fe",
				Kind: "Task", PBC: "fee", Type: "feature", Mode: "fast", Env: "test", Run: "running", By: ActorSeed},
			{ID: "T-022", Parent: "US-02", Title: "生成结果校验与错误回执", PT: 3, St: "todo", Owner: "",
				Kind: "Task", PBC: "fee", Type: "feature", Mode: "fast", Env: "test", Run: "idea", By: ActorSeed},
			{ID: "US-03", Title: "财务查看对账差异并导出", PT: 3, St: "todo", Owner: "BA",
				Kind: "Story", PBC: "fee", Type: "feature", Mode: "fast", Env: "test",
				Run: "idea", By: ActorSeed},
			{ID: "T-031", Parent: "US-03", Title: "差异原因枚举与导出列", PT: 2, St: "todo", Owner: "x-ba",
				Kind: "Task", PBC: "fee", Type: "feature", Mode: "fast", Env: "test", Run: "idea", By: ActorSeed},
			{ID: "T-032", Parent: "US-03", Title: "按账期筛选差异清单", PT: 3, St: "todo", Owner: "",
				Kind: "Task", PBC: "fee", Type: "feature", Mode: "fast", Env: "test", Run: "idea", By: ActorSeed},
			{ID: "T-033", Parent: "US-03", Title: "导出 CSV 的口径对齐", PT: 2, St: "todo", Owner: "x-qa",
				Kind: "Task", PBC: "fee", Type: "feature", Mode: "fast", Env: "test", Run: "idea", By: ActorSeed},
			{ID: "T-101", Title: "补全 BRD §4 收费范围与账期规则", PT: 2, St: "todo", Owner: "BA",
				Kind: "Task", PBC: "fee", Type: "doc", Mode: "fast", Env: "test", Run: "idea", By: ActorSeed},
			{ID: "T-102", Title: "登记对账接口的外部依赖", PT: 1, St: "todo", Owner: "BA",
				Kind: "Task", PBC: "fee", Type: "doc", Mode: "fast", Env: "test", Run: "idea", By: ActorSeed},
		},
	}, opts); err != nil {
		return err
	}

	// qa：Agent 产物。评测 61/64，基线打过 v1.0.0 → 就绪。
	if err := seedPBC(ctx, log, "qa", "交付质检 Agent", pbcSpec{
		title: "质检 Agent 基线",
		kind:  "agent",
		tag:   "v1.0.0",
		items: []store.Item{
			{ID: "US-Q1", Title: "把会话捞出来并标注", PT: 5, St: "done", Owner: "queued",
				Kind: "Story", PBC: "qa", Type: "new", Mode: "fast", Env: "test", Run: "tagged", Tag: "v1.0.0", By: ActorSeed},
			{ID: "T-Q01", Parent: "US-Q1", Title: "会话取数与脱敏", PT: 3, St: "done", Owner: "x-fe",
				Kind: "Task", PBC: "qa", Type: "feature", Mode: "fast", Env: "test", Run: "verified", By: ActorSeed},
			{ID: "T-Q02", Parent: "US-Q1", Title: "风险标签与规则引用", PT: 2, St: "done", Owner: "x-fe",
				Kind: "Task", PBC: "qa", Type: "feature", Mode: "fast", Env: "test", Run: "verified", By: ActorSeed},
			{ID: "US-Q2", Title: "判得出来，也说得清依据", PT: 3, St: "doing", Owner: "queued",
				Kind: "Story", PBC: "qa", Type: "feature", Mode: "fast", Env: "test", Run: "idea", By: ActorSeed},
			{ID: "T-Q03", Parent: "US-Q2", Title: "判定证据与原文定位", PT: 2, St: "doing", Owner: "x-fe",
				Kind: "Task", PBC: "qa", Type: "feature", Mode: "fast", Env: "test", Run: "running", By: ActorSeed},
			{ID: "T-Q04", Parent: "US-Q2", Title: "复核工作台的转发", PT: 2, St: "todo", Owner: "",
				Kind: "Task", PBC: "qa", Type: "feature", Mode: "fast", Env: "test", Run: "idea", By: ActorSeed},
		},
	}, opts); err != nil {
		return err
	}

	// dun：催缴策略（纯 PBC）。服务验收 20/22 —— 故意不是全过：
	// 「服务验完就想发」是这里最该被拦住的事。基线打过 v2.0.0 → 就绪。
	return seedPBC(ctx, log, "dun", "催缴策略", pbcSpec{
		title: "催缴策略：分档 / 派发 / 频次",
		kind:  "pbc",
		tag:   "v2.0.0",
		svc: &domain.SvcVerify{Pass: 20, Total: 22, Fails: []domain.FailGroup{
			{N: "逾期 1-3 天误催", C: 1, Ex: "逾期 2 天仍进入催告模板"},
			{N: "频次控制边界", C: 1, Ex: "7 天内第 4 次触达未被拦截"},
		}},
		items: []store.Item{
			{ID: "US-D1", Title: "分档算出今天该催谁", PT: 5, St: "done", Owner: "x-fe",
				Kind: "Story", PBC: "dun", Type: "new", Mode: "fast", Env: "test", Run: "tagged", Tag: "v2.0.0", By: ActorSeed},
			{ID: "T-D01", Parent: "US-D1", Title: "逾期分档规则", PT: 2, St: "done", Owner: "x-fe",
				Kind: "Task", PBC: "dun", Type: "feature", Mode: "fast", Env: "test", Run: "verified", By: ActorSeed},
			{ID: "T-D02", Parent: "US-D1", Title: "派发任务表与领取", PT: 2, St: "done", Owner: "x-fe",
				Kind: "Task", PBC: "dun", Type: "feature", Mode: "fast", Env: "test", Run: "verified", By: ActorSeed},
			{ID: "US-D2", Title: "频次与转人工的硬约束", PT: 3, St: "doing", Owner: "x-fe",
				Kind: "Story", PBC: "dun", Type: "defect", Mode: "fast", Env: "test", Run: "idea", By: ActorSeed},
			{ID: "T-D03", Parent: "US-D2", Title: "7 天内触达次数拦截", PT: 2, St: "doing", Owner: "x-fe",
				Kind: "Task", PBC: "dun", Type: "defect", Mode: "fast", Env: "test", Run: "running", By: ActorSeed},
			{ID: "T-D04", Parent: "US-D2", Title: "大额与投诉转人工", PT: 2, St: "todo", Owner: "",
				Kind: "Task", PBC: "dun", Type: "defect", Mode: "fast", Env: "test", Run: "idea", By: ActorSeed},
		},
	}, opts)
}

// seedDunx 是催缴话术 Agent：评测 35/38 未达 95%，没有 tag → 阻塞。
// 放在 seedUnits 之外单独写，因为它是 v3.0 新增的第四个单元，
// 老账本里没有它——用独立的 OpID，升级时原地补上。
func seedDunx(ctx context.Context, log *store.Store, opts Options) error {
	return seedPBC(ctx, log, "dunx", "催缴话术 Agent", pbcSpec{
		title: "催缴话术 Agent 基线：分层 prompt + 升级规则",
		kind:  "agent",
		items: []store.Item{
			{ID: "US-X1", Title: "按档位生成话术草稿", PT: 5, St: "done", Owner: "queued",
				Kind: "Story", PBC: "dunx", Type: "new", Mode: "fast", Env: "test", Run: "verified", By: ActorSeed},
			{ID: "T-X01", Parent: "US-X1", Title: "分档 prompt 与话术模板", PT: 3, St: "done", Owner: "x-fe",
				Kind: "Task", PBC: "dunx", Type: "feature", Mode: "fast", Env: "test", Run: "verified", By: ActorSeed},
			{ID: "T-X02", Parent: "US-X1", Title: "只出稿不发送的工具白名单", PT: 2, St: "done", Owner: "x-fe",
				Kind: "Task", PBC: "dunx", Type: "feature", Mode: "fast", Env: "test", Run: "verified", By: ActorSeed},
			{ID: "US-X2", Title: "该升级的时候必须升级", PT: 3, St: "doing", Owner: "queued",
				Kind: "Story", PBC: "dunx", Type: "defect", Mode: "fast", Env: "test", Run: "idea",
				Blocked: "大额那条不过，先补升级规则", BlockedBy: "PA", By: ActorSeed},
			{ID: "T-X03", Parent: "US-X2", Title: "减免 / 投诉 / 大额三类拦截", PT: 2, St: "doing", Owner: "x-fe",
				Kind: "Task", PBC: "dunx", Type: "defect", Mode: "fast", Env: "test", Run: "running", By: ActorSeed},
		},
	}, opts)
}

// pbcSpec 是一个 PBC 的种子内容。
type pbcSpec struct {
	title string // 基线提交说明
	kind  string // 单元构成（决定代码制品是 Go 模块还是 Agent 定义）
	tag   string // 基线打什么 tag；空 = 还没进池（与原型当前状态一致）
	svc   *domain.SvcVerify
	items []store.Item
}

// empty 判定某条日志是否还没有任何事实。日志不存在也算空。
func empty(ctx context.Context, log *store.Store, pbc string) (bool, error) {
	if err := log.Ensure(ctx, pbc); err != nil {
		return false, err
	}
	facts, err := log.Load(ctx, pbc)
	if err != nil {
		return false, err
	}
	return len(facts) == 0, nil
}

func seedPBC(ctx context.Context, log *store.Store, pbc, name string, spec pbcSpec, opts Options) error {
	ok, err := empty(ctx, log, pbc)
	if err != nil || !ok {
		return err
	}
	if err := seedBaseline(ctx, log, pbc, name, spec, opts); err != nil {
		return err
	}
	if spec.svc != nil {
		if _, err := log.Append(ctx, pbc, store.FactSvcVerified, ActorSeed, *spec.svc); err != nil {
			return err
		}
	}
	return seedItems(ctx, log, pbc, spec.items)
}

// seedProject 写交付单元登记与 BRD 版本线（同一条 units 日志）。
//
// 老账本（v2.1/v2.3）里可能还挂着 ticket 单元、qa 单元指向 x-qa：
// 这些用 OpID 幂等的事实就地迁移成 v2.6 的构成。
func seedProject(ctx context.Context, log *store.Store) error {
	facts, err := log.Shared().Load(ctx, "units")
	if err != nil {
		return err
	}
	uv, err := store.ProjectUnits(facts)
	if err != nil {
		return err
	}
	have := map[string]store.Unit{}
	for _, u := range uv.Units {
		have[u.ID] = u
	}
	for _, u := range Units() {
		cur, ok := have[u.ID]
		// PA 的作废和后续登记优先于演示数据迁移，重启时不复活或覆盖。
		if _, removed := uv.Removed[u.ID]; removed || cur.Reregistered ||
			(ok && cur.Kind == u.Kind && cur.AgentID == u.AgentID) {
			continue
		}
		// OpID 里带上构成：构成变了就再落一条（ProjectUnits 按 id 覆盖）。
		op := "seed/v26/unit/" + u.ID + "/" + u.Kind + "/" + u.AgentID
		if _, err := log.AppendOp(ctx, "units", op, store.FactUnitCreated, ActorSeed, map[string]any{
			"id": u.ID, "name": u.Name, "code": u.Code, "kind": u.Kind, "agentId": u.AgentID,
			"proj": store.DefaultProject,
		}); err != nil {
			return err
		}
	}
	for _, id := range removedUnits {
		if current, ok := have[id]; !ok || current.Reregistered {
			continue
		}
		if _, err := log.AppendOp(ctx, "units", "seed/v26/unit/removed/"+id, store.FactUnitRemoved, ActorSeed,
			map[string]any{"id": id}); err != nil {
			return err
		}
	}
	brd, err := store.ProjectBRD(facts, store.DefaultProject)
	if err != nil {
		return err
	}
	if len(brd.Vers) == 0 {
		return seedBRD(ctx, log)
	}
	return nil
}

// seedAgents 写 9 名数字员工的定义与「已构建」状态（7 名平台员工 + 2 个交付 Agent 产物）。
//
// v2.6 的差异：编排（Flow）与知识库（KB）进了定义；qa 单元改挂 qa-agent；
// X-测试工程师回到测试执行。v2.7 新增独立平台员工 x-reviewer（X-代码评审官），
// 使用确定性 OpID "seed/v27/agent/x-reviewer"，确保老 Redis 账本重启升级后自动无损补种。
// IL48ZS 新增第 7 名平台员工 x-architect（X-系统架构师），接续同一套补种做法：
// 确定性 OpID "seed/v28/agent/x-architect"，老账本升级后自动补上，不重建已有人工配置。
func seedAgents(ctx context.Context, log *store.Store) error {
	if err := log.Ensure(ctx, "agents"); err != nil {
		return err
	}
	facts, err := log.Load(ctx, "agents")
	if err != nil {
		return err
	}
	av, err := store.ProjectAgents(facts)
	if err != nil {
		return err
	}
	as, err := Agents()
	if err != nil {
		return err
	}
	for _, a := range as {
		cur := av.Agents[a.ID]
		// x-reviewer（v2.7）与 x-architect（IL48ZS）是后续新增的独立平台员工：
		// 老账本已完成过旧版 seed 时，按投影缺口与确定性 OpID 自动补写，
		// 同时对 built 事实按投影状态判空，避免账本超过 findOp 64 条回溯窗口后重复追加。
		if prefix, ok := retroSeededWorkerPrefix[a.ID]; ok {
			if cur == nil || cur.Flow == nil {
				if _, err := log.AppendOp(ctx, "agents", prefix+"/agent/"+a.ID, store.FactAgentDefined, ActorSeed, a); err != nil {
					return err
				}
			}
			if cur == nil || cur.Flow == nil || cur.BuiltDigest == "" {
				if _, err := log.AppendOp(ctx, "agents", prefix+"/agent/"+a.ID+"/built", store.FactAgentBuilt, ActorSeed,
					map[string]any{"agentId": a.ID, "ver": a.Ver, "digest": a.Digest}); err != nil {
					return err
				}
			}
			continue
		}
		// 没有定义、还是 v2.3 的无编排定义 → 升到 v2.6（OpID 幂等）。
		if cur == nil || cur.Flow == nil {
			if _, err := log.AppendOp(ctx, "agents", "seed/v26/agent/"+a.ID, store.FactAgentDefined, ActorSeed, a); err != nil {
				return err
			}
		}
		// 种子里的 Agent 已经构建过：种子定义的 digest 就是 BuiltDigest。
		// 这一条决定了「digest 一致」闸在演示数据上是绿的。
		if cur == nil || cur.Flow == nil || cur.BuiltDigest == "" {
			if _, err := log.AppendOp(ctx, "agents", "seed/v26/agent/"+a.ID+"/built", store.FactAgentBuilt, ActorSeed,
				map[string]any{"agentId": a.ID, "ver": a.Ver, "digest": a.Digest}); err != nil {
				return err
			}
		}
	}
	// v2.6 只有 X-运维工程师处于「已发布」（五阶段全 done）。
	// 老账本里 x-qa 曾以「质检」身份发布过：撤下它，避免一页上出现
	// 「流程是测试执行、发布记录是质检」的自相矛盾。
	if old := av.Agents["x-qa"]; old != nil && old.Published {
		if _, err := log.AppendOp(ctx, "agents", "seed/v26/agent/x-qa/retire", store.FactAgentRetired, ActorSeed,
			map[string]any{"agentId": "x-qa"}); err != nil {
			return err
		}
	}
	// 有发布生命周期事实时保留用户状态，停用的版本不能因重启再次上线。
	if old := av.Agents["x-ops"]; old == nil || (!old.Published && av.Traffic["x-ops"].PolicySeq == 0) {
		if _, err := log.AppendOp(ctx, "agents", "seed/v26/agent/x-ops/publish", store.FactAgentPublish, ActorSeed,
			map[string]any{"agentId": "x-ops", "ver": "1.2.1", "digest": agentDigestOf(as, "x-ops"), "tag": "v1.2.1"}); err != nil {
			return err
		}
		if _, err := log.AppendOp(ctx, "agents", "seed/v26/agent/x-ops/rollout", store.FactAgentRollout, ActorSeed,
			map[string]any{"agentId": "x-ops", "pct": 100}); err != nil {
			return err
		}
	}
	return nil
}

// retroSeededWorkerPrefix 是「在旧版本 seed 之后新增」的平台员工的确定性补种前缀。
// 用独立前缀而不是复用 seed/v26：v26 那批在旧账本里已有事实，OpID 相同会被当成
// 「已经种过」而跳过，新员工就补不进来。新增员工时在这里加一行即可。
var retroSeededWorkerPrefix = map[string]string{
	"x-reviewer":  "seed/v27",
	"x-architect": "seed/v28",
}

func agentDigestOf(as []domain.Agent, id string) string {
	for _, a := range as {
		if a.ID == id {
			return a.Digest
		}
	}
	return ""
}

// seedBRD 是原型 BRD_MD 的起点：v1.2 草稿，§4 待补。
func seedBRD(ctx context.Context, log *store.Store) error {
	text := `# 悦府物业 · 收费与工单数字化 BRD

> v1.2 · 渐进编写中 · 负责人 BA

## 1. 业务背景
悦府物业现有 14 个在管项目，收费与报修依赖线下台账。

## 2. 业务目标
- 账单可按账期批量生成，规则可配置
- 业主可自助查看与支付账单
- 报修工单全流程可追溯

## 3. 范围（已确认）
### 3.1 收费业务
物业费、车位费、水电分摊三类费用项；支持按账期与楼栋批量生成。
### 3.2 客服工单
报修受理、派单调度、SLA 与回访。

## 4. 收费范围与账期规则（待补）

## 5. 约束
- 需与金蝶财务系统对账口径一致
- 私有化部署，不依赖外部 SaaS`
	for _, v := range []struct{ V, At, Note, St string }{
		{"v1.0", "11-18 10:20", "背景与目标", "accepted"},
		{"v1.1", "11-19 15:40", "补范围 §3", "accepted"},
		{"v1.2", "11-21 09:10", "待补 §4 账期规则", "draft"},
	} {
		op := "seed/brd/" + v.V
		if _, err := log.AppendOp(ctx, "units", op, store.FactBRDSaved, ActorSeed, map[string]any{
			"proj": store.DefaultProject,
			"v":    v.V, "at": v.At, "by": ActorSeed, "st": v.St, "note": v.Note, "text": text,
		}); err != nil {
			return err
		}
	}
	return nil
}

// seedProjects 种 v2.7 的工作空间与项目。
//
// 演示起点仍是「悦府物业 / 收费与工单数字化」这一组；区别是它现在
// 是账本里的一条事实，而不是写死在前端的常量。已有账本不重复种。
func seedProjects(ctx context.Context, log *store.Store) error {
	if err := log.Ensure(ctx, "projects"); err != nil {
		return err
	}
	facts, err := log.Load(ctx, "projects")
	if err != nil {
		return err
	}
	if len(facts) > 0 {
		return nil
	}
	if _, err := log.AppendOp(ctx, "projects", "seed/v27/ws/w1", store.FactWorkspaceCreated, ActorSeed,
		map[string]any{"id": "w1", "name": "悦府物业", "use": "org"}); err != nil {
		return err
	}
	_, err = log.AppendOp(ctx, "projects", "seed/v27/proj/p1", store.FactProjectCreated, ActorSeed,
		map[string]any{
			"id": "p1", "ws": "w1", "name": "收费与工单数字化", "owner": "张昆",
			"brd": map[string]any{"v": "v1.2", "file": "悦府物业收费与工单需求说明书.docx", "size": "2.4 MB", "at": "11-20 14:20"},
		})
	return err
}

// seedBaseline 写 v1.0.1 的制品线与基线提交。//
// 制品带真内容：文档有 markdown 正文，代码是可编译的 Go 模块；
// 基线提交的 digest 是真构建出来的（二进制字节的 sha256），
// 所以「镜像与树一致」这条闸在演示数据上也是真的绿。
func seedBaseline(ctx context.Context, log *store.Store, pbc, name string, spec pbcSpec, opts Options) error {
	const at = "11-20 17:20"
	cspec := codegen.Spec{
		UnitID:      pbc,
		UnitName:    name,
		Kind:        spec.kind,
		Title:       spec.title,
		Change:      "new",
		At:          at,
		DemoBilling: spec.kind == "pbc",
	}
	docs := codegen.Docs(cspec)
	code := map[string]string{}
	for _, f := range codegen.Files(cspec) {
		code[f.Path] = f.Content
	}
	if cspec.Kind == "agent" {
		// Agent 单元的代码制品是编排定义本身（不是 Go 服务）。
		code = map[string]string{
			"agent/definition.json": codegen.JSON(map[string]any{
				"unit": pbc, "name": name, "version": "1.0.1",
				"title": spec.title, "generated": at,
				"stages": []string{"方案", "原型", "构建", "验证", "发布"},
			}),
			"agent/README.md": "# " + name + " · Agent 定义\n\n> 演示种子 · " + at + "\n\n" +
				"本单元交付的是一份编排定义，不是一个进程。\n",
		}
	}

	evidence, err := prepareSeedExecution(ctx, opts, "基线", pbc, "1.0.1", "1.0.1", domain.ParseKind(spec.kind), code)
	if err != nil {
		return err
	}
	if _, err := log.AppendOp(ctx, pbc, "seed/"+pbc+"/baseline/unit", store.FactPBCCreated, ActorSeed, map[string]string{"name": name}); err != nil {
		return err
	}
	vers := []domain.Version{
		{T: domain.PRD, V: "1.0.1", At: at, By: ActorSeed, Source: "生成", St: domain.StAccepted,
			MD: docs[domain.PRD], Note: spec.title},
		{T: domain.Proto, V: "1.0.1", At: at, By: "x-ui", Source: "生成", St: domain.StAccepted,
			MD: docs[domain.PRD], DF: []domain.Ref{{T: domain.PRD, V: "1.0.1"}}, Note: "三屏：列表 / 生成 / 对账"},
		{T: domain.AD, V: "1.0.1", At: at, By: "x-fe", Source: "生成", St: domain.StAccepted,
			MD: docs[domain.AD], DF: []domain.Ref{{T: domain.PRD, V: "1.0.1"}, {T: domain.Proto, V: "1.0.1"}}, Note: "单库设计"},
		{T: domain.AT, V: "1.0.1", At: at, By: "x-qa", Source: "生成", St: domain.StAccepted,
			MD: docs[domain.AT], DF: []domain.Ref{{T: domain.PRD, V: "1.0.1"}, {T: domain.AD, V: "1.0.1"}}, Note: "5 条 Given/When/Then"},
		{T: domain.Backlog, V: "1.0.1", At: at, By: "x-ba", Source: "生成", St: domain.StAccepted,
			MD: docs[domain.Backlog], DF: []domain.Ref{{T: domain.AT, V: "1.0.1"}}, Note: "story / task 拆分"},
		{T: domain.Code, V: "1.0.1", At: at, By: "x-fe", Source: "生成", St: domain.StAccepted,
			Files: code, DF: []domain.Ref{{T: domain.AT, V: "1.0.1"}, {T: domain.Backlog, V: "1.0.1"}}, Note: "基线代码"},
	}
	for _, v := range vers {
		op := "seed/" + pbc + "/baseline/" + v.T.String()
		if _, err := log.AppendOp(ctx, pbc, op, store.FactArtifactDrafted, v.By, v); err != nil {
			return err
		}
	}

	tree := domain.Tree{}
	for _, t := range domain.Order {
		tree[t] = "1.0.1"
	}

	c := domain.Commit{
		No: "1.0.1", Tree: tree, By: ActorSeed, At: at, Msg: spec.title, Type: "new",
		TreeSHA: domain.TreeSHA(tree), Digest: evidence.digest,
	}
	if _, err := log.AppendOp(ctx, pbc, "seed/"+pbc+"/baseline/commit", store.FactCommitCreated, ActorSeed, c); err != nil {
		return err
	}
	if evidence.digest != "" {
		// 构建事实：digest 与「有无独立进程」都记下来，
		// 部署那一步才知道该起进程还是该说「没有独立进程」。
		if _, err := log.AppendOp(ctx, pbc, "seed/"+pbc+"/baseline/build", store.FactBuildSucceeded, ActorSeed,
			map[string]any{"commit": "1.0.1", "digest": evidence.digest, "binary": evidence.binary}); err != nil {
			return err
		}
	}
	if evidence.test != nil {
		if _, err := log.AppendOp(ctx, pbc, "seed/"+pbc+"/baseline/test", store.FactTestRun, "x-qa", evidence.test); err != nil {
			return err
		}
	}
	// 基线 tag 按单元现场给：手段上必须和原型一致——
	// 有的单元打过（dun v2.0.0），有的没打（fee / dunx），编排页才看得出「就绪 / 阻塞」。
	// 基线 tag 只有 tag.created，没有 gate.evaluated：种子写于「打 tag 要留依据」
	// 这条规矩之前。回放对这类基线如实说「当时没记录闸门」，不拿今天的账本
	// 补一组 —— 老账本补不上当时的判定，这件事本身就该被看见。
	if spec.tag != "" {
		if _, err := log.AppendOp(ctx, pbc, "seed/"+pbc+"/baseline/tag", store.FactTagCreated, ActorSeed,
			map[string]any{"tag": spec.tag, "commit": "1.0.1", "digest": evidence.digest}); err != nil {
			return err
		}
	}
	return nil
}

func seedItems(ctx context.Context, log *store.Store, pbc string, items []store.Item) error {
	for _, it := range items {
		if it.Steps == nil {
			it.Steps = store.StepPlan(it.Env)
		}
		for i := range it.Steps {
			switch it.Run {
			case "published":
				if it.Steps[i].K == "review" {
					it.Steps[i].St = "skipped"
				} else {
					it.Steps[i].St = "done"
					it.Steps[i].At = "11-22 15:18"
				}
			case "waiting":
				if it.Steps[i].K == "review" {
					it.Steps[i].St = "skipped"
				} else if it.Steps[i].K != "tag" {
					it.Steps[i].St = "done"
					it.Steps[i].At = "11-22 15:18"
				}
			}
		}
		op := "seed/" + pbc + "/item/" + it.ID
		if _, err := log.AppendOp(ctx, pbc, op, store.FactItemCreated, ActorSeed, it); err != nil {
			return err
		}
	}
	return nil
}

// seedChecks 写真人验收清单与历史 bug（原型 VCHECK / vBugs）。
// 判定归人，种子只给「当前状态」，后续 pass / fail 由 check.decided 事实改写。
//
// 每条都用 OpID 幂等：重复启动不会把清单写两遍。
func seedChecks(ctx context.Context, log *store.Store) error {
	specs, err := Checks()
	if err != nil {
		return err
	}
	for unit, spec := range specs {
		if _, err := log.AppendOp(ctx, unit, "seed/v26/checks/"+unit, store.FactCheckDefined, ActorSeed,
			map[string]any{"items": spec.Checks}); err != nil {
			return err
		}
		for _, d := range spec.Defects {
			if _, err := log.AppendOp(ctx, unit, "seed/v26/defect/"+d.ID, store.FactDefect, ActorSeed,
				d); err != nil {
				return err
			}
		}
	}
	return nil
}
