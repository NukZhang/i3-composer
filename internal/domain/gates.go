package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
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
		Detail: "视觉比对未接入：这条判不了，别当成证据"}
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

// acDecl 是一条 AT 正文里声明的验收标准。
var (
	acDeclRe = regexp.MustCompile(`(?m)^###\s*(AC-\d+)\s+(.+)$`)
	acTestRe = regexp.MustCompile(`//\s*\w+：\s*(AC-\d+)`)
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
// Unknown 的闸不挡发布：它表示这条「判不了」，不是「没过」。
// 但要让人知道哪几条判不了——Gate.Unknown 就是给这个用的。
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
