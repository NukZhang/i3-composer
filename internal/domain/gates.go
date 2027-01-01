package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// Gate 是交付闸表里的一条（结构四闸 + #95 的「符合规格」）。原型 L952-957 的 checkCommit 是它的前端版本，
// 这里是唯一权威版本：前端只做展示，服务端不通过就不许打 tag。
type Gate struct {
	Key    string `json:"key"`
	Label  string `json:"label"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
	// Unknown 表示这条闸「判不了」，而不是「没通过」。
	//
	// 差别很重要：视觉比对还没接时，那句「无未处理差异」是猜的，
	// 不是算出来的。旧实现直接按 unhandled==0 判绿，页面就把
	// 「没比对过」显示成「比过了、没差异」。判不了就说判不了。
	//
	// 处置口径按门禁安全级别分两类（与 docs/glossary.md、docs/EXECUTION.md 统一）：
	//   - 未接入能力 / 辅助校验门禁（如原型还原、未启用约定的符合规格）：OK=true, Unknown=true，不阻塞发布；
	//   - 强制准入 / 预发与生产安全门禁（如 EvidenceGates、预发/生产 Git 评审）：OK=false, Unknown=true，安全优先阻塞。
	// 两类均绝不算通过，页面不得画绿勾。
	Unknown bool `json:"unknown,omitempty"`
}

// Commit 是一个原子提交：整棵树落一个版本号，全落或全不落。
type Commit struct {
	No           string         `json:"no"`
	Tree         Tree           `json:"tree"`
	By           string         `json:"by"`
	At           string         `json:"at"`
	Msg          string         `json:"msg"`
	Type         string         `json:"type"`
	Digest       string         `json:"digest,omitempty"` // 构建产物 sha256；空表示尚未构建
	TreeSHA      string         `json:"treeSha"`
	Tag          string         `json:"tag,omitempty"`
	Execution    *ExecutionPlan `json:"execution,omitempty"`
	Isolated     bool           `json:"isolated,omitempty"`
	BuildSandbox string         `json:"buildSandbox,omitempty"`
}

// TreeSHA 计算树摘要。必须是确定性的：key 排序后再哈希，不能依赖 map 迭代序。
func TreeSHA(t Tree) string {
	keys := make([]string, 0, len(t))
	for k := range t {
		keys = append(keys, string(k))
	}
	sort.Strings(keys)
	h := sha256.New()
	for _, k := range keys {
		fmt.Fprintf(h, "%s=%s\n", k, t[Artifact(k)])
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))[:12]
}

// CheckCommit 判定一次提交是否满足交付闸。
//
// unhandled 是「原型还原未处理差异数」，由 BFF 从视觉比对结果传入——
// 本包不做图像比对，只消费它的结论，保持纯函数。
//
// 传 nil 表示「还没比对过」，与「比对过、0 处差异」是两件事：
// 前者这条闸判不了（Unknown），后者才算真的过了。
func CheckCommit(c Commit, versions map[Artifact][]Version, unhandled *int) []Gate {
	// 闸一：引用闭合。树里每个版本都得存在，且它的衍生引用与树一致。
	closed := true
	var miss []string
	for _, t := range Order {
		v, exists := c.Tree[t]
		if !exists || v == "" {
			closed = false
			miss = append(miss, fmt.Sprintf("%s 未入树", t))
			continue
		}
		ver, found := Find(versions, t, v)
		if !found {
			closed = false
			miss = append(miss, fmt.Sprintf("%s %s 不存在", t, v))
			continue
		}
		for _, d := range ver.DF {
			if c.Tree[d.T] != d.V {
				closed = false
				miss = append(miss, fmt.Sprintf("%s→%s %s", t, d.T, d.V))
			}
		}
	}

	// 交付还需要工作区收敛。HEAD 的证据无法覆盖仍在树外的活动草稿。
	allAccepted := true
	for _, t := range Order {
		ver, found := Find(versions, t, c.Tree[t])
		if !found || ver.St != StAccepted {
			allAccepted = false
			break
		}
	}

	detail := func(ok bool, good, bad string) string {
		if ok {
			return good
		}
		return bad
	}
	acceptedDetail := detail(allAccepted, "无草稿", "存在未接受版本")
	digestOK := c.Digest != ""
	digestDetail := detail(digestOK, c.Digest, "未构建，无 digest")
	var pending []string
	for _, draft := range Drafts(versions) {
		pending = append(pending, fmt.Sprintf("%s %s", draft.T, draft.V))
	}
	if len(pending) > 0 {
		allAccepted = false
		acceptedDetail = "待提交草稿：" + strings.Join(pending, "、")
		digestOK = false
		digestDetail = fmt.Sprintf("草稿待提交并重新测试、构建。已有证据对应提交 %s", c.No)
	}

	var firstMiss string
	if len(miss) > 0 {
		firstMiss = miss[0]
	}

	// 闸四：原型还原。没有比对结果就不判——判不了就如实说判不了，
	// 不能拿「未处理差异数默认为 0」假装比过了。
	visual := Gate{Key: "visual", Label: "原型还原", OK: true, Unknown: true,
		Detail: "缺少当前提交与原型的有效比对，判不了"}
	if unhandled != nil {
		visual.OK = *unhandled == 0
		visual.Unknown = false
		visual.Detail = detail(visual.OK, "无未处理差异",
			fmt.Sprintf("还有 %d 处差异未处理", *unhandled))
	}

	return []Gate{
		{Key: "closure", Label: "引用闭合", OK: closed,
			Detail: detail(closed, "无悬空引用", firstMiss)},
		{Key: "accepted", Label: "制品全部 accepted", OK: allAccepted,
			Detail: acceptedDetail},
		{Key: "digest", Label: "镜像与树一致", OK: digestOK, Detail: digestDetail},
		visual,
		specGate(c, versions),
	}
}

// CommitEvidence 是一次作业回传的交付证据里，门禁要看的那一部分（ISS-06）。
//
// 为什么不塞进 Commit 一起判：Commit 描述的是账本内的制品树，六步流程里
// 也有一份这样的提交；四类证据（diff、命令清单、worktree 基线、测试结果）
// 只有真正跑过作业（Backlog 执行）的交付才有。把两条路径混在一起，会让
// 没跑作业的单元凭空多出四条「判不了」的闸，把原本能打的 tag 挡住。
//
// 反过来说，只要这份证据被调用方传进来，缺任何一类都必须输出 Unknown，
// 不能因为「字段是空的」就当成「查过了没问题」——那正是宪法 II 禁止的形状。
type CommitEvidence struct {
	// Files 是提交树里的文件数（diff 清单的载体），ChangeStatus 说明这份清单
	// 是跟哪个基线比出来的：initial / compared 是算出来的，unknown 是基线上
	// 只剩提交包摘要、比不了。
	Files        int
	ChangeStatus string
	// Commands 是执行侧真正跑过的命令，按执行阶段归类。
	Commands []CommitCommand
	// WorktreeBaseSHA 由执行证据的生产方核验同一作业归属后提供。
	WorktreeBaseSHA string
	// TestLogDigest 是把本轮测试结果绑进提交包的那份日志摘要。
	TestLogDigest string
}

// CommitCommand 是一条真实执行过的命令。Stage 取执行阶段（check / test），
// Command 是执行侧记录的命令串，不是门禁事后补出来的。
type CommitCommand struct {
	Stage   string `json:"stage"`
	Command string `json:"command"`
}

var evidenceSHA256 = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
var evidenceGitObject = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)

// EvidenceGates 把四类证据各判成一条闸。
//
// 每类证据单独一条，而不是合成一条总分：缺 diff 和缺命令清单的处置不一样，
// 合成后页面只能显示「证据不足」，人看不出到底缺哪一样、该找谁补。
//
// 缺证据的形状是 OK=false + Unknown=true：页面画灰「判不了」，任何拿
// GatesPass 判「能不能发」的调用方也拿不到通过——缺失不能伪装成通过。
// 证据在但有毛病（摘要格式不对）则是 OK=false 且 Unknown=false：那是真的不对，
// 不是判不了，两种要分得开。
func EvidenceGates(ev CommitEvidence) []Gate {
	const (
		keyDiff     = "diff"
		keyCommands = "commands"
		keyWorktree = "worktree"
		keyTests    = "tests"
	)
	unknown := func(key, label, why string) Gate {
		return Gate{Key: key, Label: label, OK: false, Unknown: true, Detail: "判不了：" + why}
	}

	diff := Gate{Key: keyDiff, Label: "改动清单", OK: false}
	switch {
	case ev.Files == 0:
		diff = unknown(keyDiff, "改动清单", "没有回传提交文件清单，看不出改了哪些文件")
	case ev.ChangeStatus == "":
		diff = unknown(keyDiff, "改动清单", "提交没有记录变更对照结果，判不了改了哪些文件")
	case ev.ChangeStatus == "unknown":
		// 旧账本只留了提交包摘要，文件列表在，但跟哪个基线比、改了哪些都判不了。
		diff = unknown(keyDiff, "改动清单", "对比基线只记录了提交包摘要，判不了改了哪些文件")
	case ev.ChangeStatus == "initial" || ev.ChangeStatus == "compared":
		diff.OK = true
		diff.Detail = fmt.Sprintf("%d 个文件（%s）", ev.Files, ev.ChangeStatus)
	default:
		// 状态不是这三种之一，说明写进账本的证据本身有问题——判不了，但也说不清是不是通过。
		diff = unknown(keyDiff, "改动清单", "提交的变更对照状态无法识别："+ev.ChangeStatus)
	}

	commands := Gate{Key: keyCommands, Label: "命令清单", OK: false}
	var stages []string
	bad := false
	for _, cmd := range ev.Commands {
		if strings.TrimSpace(cmd.Stage) == "" || strings.TrimSpace(cmd.Command) == "" {
			bad = true
			break
		}
		stages = append(stages, cmd.Stage)
	}
	switch {
	case len(ev.Commands) == 0:
		commands = unknown(keyCommands, "命令清单", "作业没有回传执行过的命令，跑过什么无从核对")
	case bad:
		commands.Detail = "命令清单存在空白的阶段或命令"
	default:
		commands.OK = true
		commands.Detail = fmt.Sprintf("%d 条命令：%s", len(ev.Commands), strings.Join(stages, " / "))
	}

	worktree := Gate{Key: keyWorktree, Label: "worktree 基线", OK: false}
	switch {
	case ev.WorktreeBaseSHA == "":
		worktree = unknown(keyWorktree, "worktree 基线", "作业没有回传 worktree 基线提交")
	case !evidenceGitObject.MatchString(ev.WorktreeBaseSHA):
		worktree.Detail = "worktree 基线不是合法的 Git 对象 ID：" + ev.WorktreeBaseSHA
	default:
		worktree.OK = true
		worktree.Detail = ev.WorktreeBaseSHA
	}

	tests := Gate{Key: keyTests, Label: "测试结果", OK: false}
	switch {
	case ev.TestLogDigest == "":
		tests = unknown(keyTests, "测试结果", "提交没有绑定本轮测试日志，测试结果无从核对")
	case !evidenceSHA256.MatchString(ev.TestLogDigest):
		tests.Detail = "测试日志摘要格式非法：" + ev.TestLogDigest
	default:
		tests.OK = true
		tests.Detail = ev.TestLogDigest
	}

	return []Gate{diff, commands, worktree, tests}
}

// acDecl 是一条 AT 正文里声明的验收标准（兼容 AC-xx 与 AT-xx 编号，#IL7LQF）。
var (
	acDeclRe = regexp.MustCompile(`(?m)^###\s*((?:AC|AT)-\d+)\s+(.+)$`)
	acTestRe = regexp.MustCompile(`//\s*\w+：\s*((?:AC|AT)-\d+)`)
)

// specGate 是第五闸「符合规格」（#95）。
//
// 前四闸回答的是「结构齐不齐」：引用闭合、全部 accepted、有 digest、视觉比对。
// 一份模板生成的代码四条都能轻松满足，可它可能跟这个单元的需求毫无关系。
// 这里补的那一维是：**AT 里声明的验收标准，代码里到底有没有对应用例。**
//
// 判据只用账本里已有的两样东西——代码制品依存的 AT 版本（正文里的 `### AC-n`），
// 和代码制品自己的测试文件（`// TestXxx：AC-n`）。不新造事实。
//
// 三种结果分得开：
//   - 拿不到 AT、AT 里没有 AC 声明、代码里一个落点标记都没有 → 判不了（Unknown），
//     因为这套约定可能压根没用上，不能读成「没过」；
//   - 标记在用、但有 AC 没有对应用例 → **真的不过**——这正是「测试全绿、
//     需求没被验」的形状，四闸看不见它；
//   - 每条 AC 都找得到用例 → 才算过。
func specGate(c Commit, versions map[Artifact][]Version) Gate {
	const key, label = "spec", "符合规格"
	unknown := func(why string) Gate {
		return Gate{Key: key, Label: label, OK: true, Unknown: true, Detail: "判不了：" + why}
	}
	ver, found := Find(versions, Code, c.Tree[Code])
	if !found {
		return unknown("树里没有代码制品")
	}
	if len(ver.Files) == 0 {
		return unknown("代码制品没有文件内容")
	}
	// 代码依存的 AT：只在 DF 里找，不拿「当前最新 AT」顶替——
	// 最新 AT 可能已经是另一版需求了（#70 抓过同一类错位）。
	var at Version
	atFound := false
	for _, d := range ver.DF {
		if d.T != AT {
			continue
		}
		if v, ok := Find(versions, AT, d.V); ok {
			at, atFound = v, true
		}
		break
	}
	if !atFound {
		return unknown("代码制品没有声明它依存的 AT 版本")
	}
	var declared []string
	seen := map[string]bool{}
	for _, m := range acDeclRe.FindAllStringSubmatch(at.MD, -1) {
		if !seen[m[1]] {
			seen[m[1]] = true
			declared = append(declared, m[1])
		}
	}
	if len(declared) == 0 {
		return unknown(fmt.Sprintf("AT %s 正文里没有 AC 声明", at.V))
	}
	tested := map[string]bool{}
	for path, body := range ver.Files {
		goTest := c.Execution == nil && strings.HasSuffix(path, "_test.go")
		nodeTest := c.Execution != nil && c.Execution.Executor == NodeLayeredV1 && strings.HasPrefix(path, "test/") && strings.HasSuffix(path, ".test.ts")
		if !goTest && !nodeTest {
			continue
		}
		for _, m := range acTestRe.FindAllStringSubmatch(body, -1) {
			tested[m[1]] = true
		}
	}
	if len(tested) == 0 {
		return unknown("代码里没有 `// TestXxx：AC-n` 落点标记（约定没用上，或根本没写用例）")
	}
	sort.Strings(declared)
	var missing []string
	for _, id := range declared {
		if !tested[id] {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		return Gate{Key: key, Label: label, OK: false,
			Detail: fmt.Sprintf("AT %s 的 %s 没有对应用例（%d/%d 有落点）",
				at.V, strings.Join(missing, "、"), len(declared)-len(missing), len(declared))}
	}
	return Gate{Key: key, Label: label, OK: true,
		Detail: fmt.Sprintf("AT %s 的 %d 条 AC 都有对应用例", at.V, len(declared))}
}

// GatesPass 判定闸表是否全过。
//
// 是否阻塞由每条闸自身的 OK 字段决定（与 docs/glossary.md、docs/EXECUTION.md 统一）：
//   - 辅助/未接入能力闸（OK=true, Unknown=true）：判不了但不阻塞，页面仍标灰问号；
//   - 强制安全/证据闸（OK=false, Unknown=true，如 EvidenceGates 与预发/生产 Git 评审）：判不了即阻塞。
func GatesPass(gs []Gate) bool {
	for _, g := range gs {
		if !g.OK {
			return false
		}
	}
	return true
}

// NextTag 基于已有 tag 列表算出下一个 tag：v1.0.0 → v1.0.1。
//
// 按 (major, minor, patch) 整个元组取最大，再把 patch 进一位。只看 patch 的话，
// 一条手工打的 v2.0.0 会被算成 v1.0.1——比现有 tag 还小，撞上旧号就是「回滚指向不明」。
// tag 是交付凭据，这里只能往前走：结果永远大于列表里的每一个合法 tag。
// 解析不了的 tag 跳过；一个都解析不出来时从 v1.0.0 起。
func NextTag(tags []string) string {
	var best [3]int
	found := false
	for _, t := range tags {
		var major, minor, patch int
		// "v1.2" 这种缺一段的写法 n=2 且 err != nil，正好一并跳过。
		if n, err := fmt.Sscanf(t, "v%d.%d.%d", &major, &minor, &patch); n != 3 || err != nil {
			continue
		}
		if major < 0 || minor < 0 || patch < 0 {
			continue
		}
		v := [3]int{major, minor, patch}
		if !found || lessTuple(best, v) {
			best, found = v, true
		}
	}
	if !found {
		return "v1.0.0"
	}
	return fmt.Sprintf("v%d.%d.%d", best[0], best[1], best[2]+1)
}

// lessTuple 是三元组的字典序比较，避开每个版本号都要 import slices 的麻烦。
func lessTuple(a, b [3]int) bool {
	for i := range a {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return false
}

type E2EEvidence struct {
	Status                     string
	Pass, Total, ConsoleErrors int
	Failures                   []string
}

func E2EGate(e *E2EEvidence) Gate {
	g := Gate{Key: "e2e", Label: "浏览器端到端验收", OK: true, Unknown: true, Detail: "缺少有效浏览器实测，判不了"}
	if e != nil && e.Status == "completed" && e.Total > 0 {
		g.Unknown = false
		g.OK = e.Pass == e.Total && len(e.Failures) == 0 && e.ConsoleErrors == 0
		g.Detail = fmt.Sprintf("通过 %d/%d，失败用例 %d，控制台错误 %d", e.Pass, e.Total, len(e.Failures), e.ConsoleErrors)
	}
	return g
}
func VisualGateDetail(unhandled, pages int, maxRatio float64) string {
	return fmt.Sprintf("还有 %d 页差异未处理（%d 次页面比对，阈值 %.3f%%）", unhandled, pages, maxRatio*100)
}

type MigrationEvidence struct{ Status string }

func MigrationGate(ev *MigrationEvidence, hasMigrations, strict bool) Gate {
	g := Gate{Key: "migration", Label: "双库迁移与种子隔离"}
	switch {
	case !hasMigrations:
		g.OK = true
		g.Detail = "无迁移脚本"
	case ev != nil && ev.Status == "passed":
		g.OK = true
		g.Detail = "迁移与种子隔离验证通过"
	case ev != nil && ev.Status == "failed":
		g.Detail = "迁移或种子隔离验证失败"
	default:
		g.OK = !strict
		g.Unknown = true
		g.Detail = "判不了，缺少真实数据库验证结果"
	}
	return g
}

func ContractDaprGate(ev *ContractDaprEvidence, requireDapr bool) Gate {
	g := Gate{Key: "contract_dapr", Label: "OpenAPI 与 Dapr", OK: !requireDapr, Unknown: true, Detail: "判不了：缺少契约或消息实测"}
	if ev == nil {
		return g
	}
	if ev.Status == "failed" || ev.OpenAPI == "failed" || len(ev.Missing)+len(ev.Extra)+len(ev.SchemaDrifts) > 0 {
		g.OK = false
		g.Unknown = false
		g.Detail = fmt.Sprintf("缺失 %d，多出 %d，漂移 %d，Dapr %s", len(ev.Missing), len(ev.Extra), len(ev.SchemaDrifts), ev.Status)
		return g
	}
	if requireDapr || ev.HasOutbox {
		g.OK = false
		if ev.Status != "passed" || len(ev.Messages) == 0 {
			return g
		}
		for _, m := range ev.Messages {
			if m.SpecVersion != "1.0" || m.Source == "" || m.Topic == "" || m.EventID == "" || m.CloudEventDigest == "" || ev.HasOutbox && !m.OutboxDrained {
				return g
			}
		}
		g.OK = true
	} else if ev.Status != "not_applicable" && ev.Status != "passed" {
		return g
	}
	if ev.OpenAPI != "passed" && ev.OpenAPI != "not_applicable" {
		return g
	}
	g.Unknown = false
	g.Detail = fmt.Sprintf("接口 %d，消息 %d（%s）", len(ev.Matched), len(ev.Messages), ev.Status)
	return g
}

func SecurityScanGate(scan *SecurityScanEvidence, policy SecurityGatePolicy, now string) Gate {
	g := Gate{Key: "security", Label: "安全扫描", OK: !policy.RequireScanBeforeTag, Unknown: true, Detail: "判不了：缺少完整离线扫描"}
	if scan == nil {
		return g
	}
	blocked := 0
	for _, f := range scan.Findings {
		if policy.Waived(f, scan.Unit, now) {
			continue
		}
		switch f.Tool {
		case "trivy-secret":
			if policy.BlockOnSecrets {
				blocked++
			}
		case "semgrep":
			if policy.BlockOnSemgrepError && f.Severity == "ERROR" {
				blocked++
			}
		default:
			if slices.Contains(policy.BlockSeverities, f.Severity) {
				blocked++
			}
		}
	}
	// 部分工具离线也不能抹去另一工具已证实的风险。
	if blocked > 0 {
		g.Unknown = false
		g.OK = false
		g.Detail = fmt.Sprintf("%d 项风险触发阻断策略", blocked)
	} else if scan.Status == "completed" {
		g.OK = true
		g.Unknown = false
		g.Detail = "无未豁免的阻断项"
	}
	return g
}
