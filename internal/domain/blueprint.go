package domain

import (
	"fmt"
	"sort"
	"strings"
)

// 蓝图（Gitee #IL2RJ5）：交付单元之间的调用关系与对外接口/事件契约。
//
// 本文件只做判断，不读账本、不读时钟、不访问网络：给同一组已登记的依赖边
// 和每个单元的上线状态，必然得到同一份顺序与同一组环（宪法 II）。
//
// 方向口径（全仓共用一处）：依赖边按「谁调谁」登记——From 调用 To，经 Via
// （某个 API 名或事件主题）。所以发布时被调用方 To 必须先上线。
// 它与 Story/Task 层的 DependsOn 不是一回事：那是单元内部的执行顺序，
// 这里描述的是单元之间的运行期调用。

// BlueprintNode 是蓝图里的一个交付单元。
//
// Online 只认部署事实（deploy.succeeded 且没被撤销）：打了 tag 只是进发布池，
// 不等于线上已经有这个单元。Archived 是已作废/归档的登记，它不再出现在
// 发布顺序里，但「有人还依赖它」这件事必须能被指出来。
type BlueprintNode struct {
	ID       string `json:"id"`
	Name     string `json:"name,omitempty"`
	Online   bool   `json:"online"`
	Archived bool   `json:"archived"`
}

// BlueprintEdge 是一条已登记的依赖边：From 调用 To，经 Via。
type BlueprintEdge struct {
	From string `json:"from"`
	To   string `json:"to"`
	Via  string `json:"via,omitempty"`
}

// BlueprintPlan 是一张蓝图的排序结论。
//
// Order 是依赖在前的顺序（被调用方先发），只含在册（未归档）且不在环上的单元。
// 有环时环上的单元不进 Order：环上的先后关系本来就不存在，硬排一个顺序等于编造。
// Cycles 里每个元素是一条闭环链，首尾是同一个单元，例如 a → b → c → a。
// 环上的单元不进 Order：环上的先后关系本来就不存在，硬排一个顺序等于编造。
type BlueprintPlan struct {
	Order    []string   `json:"order"`
	Cycles   [][]string `json:"cycles"`
	Missing  []string   `json:"missing"` // 依赖指向登记里没有的单元，形如 a->b
	HasCycle bool       `json:"hasCycle"`
	// Edges 是参与排序的依赖边条数（两端都在册）。
	//
	// 单独给这个数是因为：一条边都没登记时，Kahn 也会按 ID 给出一个顺序——
	// 那个顺序只是「没有约束」，不是「依赖顺序」。页面据此写「判不了」，
	// 而不是把字母序说成依赖顺序（宪法 II：缺证据就说缺证据）。
	Edges int `json:"edges"`
}

// BlueprintBlocker 是一条「这一批不能这样发」的证据。
//
// Text 是给人看的一句话：接口拒绝与页面提示用同一句，页面不另写一套解释。
type BlueprintBlocker struct {
	Unit string `json:"unit"`
	Dep  string `json:"dep,omitempty"`
	Via  string `json:"via,omitempty"`
	Text string `json:"text"`
}

// BlueprintRelease 是「这一批按蓝图能不能发」的结论。
//
// Known 说明蓝图里有没有可用的依赖证据：一条都没登记时 Known=false，
// 页面写「判不了」，但不会因此拦下发布——缺证据不是违规（与门禁的
// Unknown 同一条口径）。只有真的看到环、或依赖的单元还没上线，
// 才作为 Blockers 拦下这一批。
type BlueprintRelease struct {
	Order    []string           `json:"order"`
	Cycles   [][]string         `json:"cycles"`
	Missing  []string           `json:"missing"`
	Blockers []BlueprintBlocker `json:"blockers"`
	Notes    []string           `json:"notes"`
	Known    bool               `json:"known"`
}

// BuildBlueprintPlan 归一化节点与依赖边，输出确定性顺序与全部环。
//
// 归一化规则：ID 去两端空白、重复以首次出现为准；节点与邻接表都按 ID 排序，
// 所以同一组输入不会因为 map 遍历顺序给出两种顺序。已归档的单元不参与排序，
// 指向它们的边也不作为约束——归档单元不会被发布，它不该决定别人先发谁。
func BuildBlueprintPlan(nodes []BlueprintNode, edges []BlueprintEdge) BlueprintPlan {
	plan := BlueprintPlan{Order: []string{}, Cycles: [][]string{}, Missing: []string{}}
	active := map[string]bool{}
	known := map[string]bool{}
	archived := map[string]bool{}
	ids := make([]string, 0, len(nodes))
	for _, n := range nodes {
		id := strings.TrimSpace(n.ID)
		if id == "" || known[id] {
			continue
		}
		known[id] = true
		if n.Archived {
			archived[id] = true
			continue
		}
		active[id] = true
		ids = append(ids, id)
	}
	sort.Strings(ids)

	// adj 是「被调用方 → 调用方」的边：拓扑排序时前者先出队。
	adj := map[string][]string{}
	seenConstraint := map[string]bool{}
	seenMissing := map[string]bool{}
	for _, e := range edges {
		from, to := strings.TrimSpace(e.From), strings.TrimSpace(e.To)
		if from == "" || to == "" {
			continue
		}
		// 依赖指向登记里没有的单元：如实记下，不伪造一个悬空节点。
		if !known[to] {
			key := from + "->" + to
			if !seenMissing[key] {
				seenMissing[key] = true
				plan.Missing = append(plan.Missing, key)
			}
			continue
		}
		// 归档单元与未知调用方不参与排序。
		if !active[from] || !active[to] {
			continue
		}
		key := from + "\x00" + to
		if seenConstraint[key] {
			continue
		}
		seenConstraint[key] = true
		adj[to] = append(adj[to], from)
		plan.Edges++
	}
	for id := range adj {
		sort.Strings(adj[id])
	}
	sort.Strings(plan.Missing)
	if len(ids) == 0 {
		return plan
	}

	// 环检测走「调用方 → 被调用方」的正向图：打印出来的链与登记方向一致
	// （a 调 b、b 调 c、c 调 a → 报 a → b → c → a），读的人不用在脑子里反一次。
	// Kahn 用的是反向图 adj（被调用方 → 调用方），它决定谁先出队。
	fwd := map[string][]string{}
	for _, e := range edges {
		from, to := strings.TrimSpace(e.From), strings.TrimSpace(e.To)
		if from == "" || to == "" || !active[from] || !active[to] {
			continue
		}
		fwd[from] = append(fwd[from], to)
	}
	for id := range fwd {
		sort.Strings(fwd[id])
	}

	// 有向图找环：DFS 三色标记，灰色回边即环。
	// 环链从栈里截出来再补回首节点，读起来就是 a → b → c → a。
	state := map[string]int{} // 0 未访问 1 在栈上 2 已完成
	stack := []string{}
	seenCycle := map[string]bool{}
	var cycles [][]string
	var visit func(id string)
	visit = func(id string) {
		state[id] = 1
		stack = append(stack, id)
		for _, next := range fwd[id] {
			switch state[next] {
			case 0:
				visit(next)
			case 1:
				start := -1
				for i := len(stack) - 1; i >= 0; i-- {
					if stack[i] == next {
						start = i
						break
					}
				}
				if start < 0 {
					continue
				}
				cycle := append(append([]string{}, stack[start:]...), next)
				canonical := canonicalCycle(cycle)
				key := strings.Join(canonical, "\x00")
				if !seenCycle[key] {
					seenCycle[key] = true
					cycles = append(cycles, canonical)
				}
			}
		}
		stack = stack[:len(stack)-1]
		state[id] = 2
	}
	for _, id := range ids {
		if state[id] == 0 {
			visit(id)
		}
	}
	plan.Cycles = cycles
	// 接口契约里空集合给空数组而不是 null：调用方不必为「没有环」多写一个判空分支。
	if plan.Cycles == nil {
		plan.Cycles = [][]string{}
	}
	sort.Slice(plan.Cycles, func(i, j int) bool {
		return strings.Join(plan.Cycles[i], "\x00") < strings.Join(plan.Cycles[j], "\x00")
	})
	plan.HasCycle = len(plan.Cycles) > 0
	// 有环时照样跑一遍拓扑：环上的单元与「排在环后面」的单元 indeg 永远不归零，
	// 它们自然留在 remaining 里、不进 Order。这样无环那部分仍能给出确定的先后，
	// 环上的部分则什么都不说——不混成一份「看着像全序」的假顺序。

	// Kahn：按 ID 升序稳定出队，同层顺序可复现。
	indeg := map[string]int{}
	for _, id := range ids {
		indeg[id] = 0
	}
	for _, dependents := range adj {
		for _, from := range dependents {
			indeg[from]++
		}
	}
	remaining := append([]string{}, ids...)
	for len(remaining) > 0 {
		pick := -1
		for i, id := range remaining {
			if indeg[id] == 0 {
				pick = i
				break
			}
		}
		if pick < 0 {
			break
		}
		id := remaining[pick]
		remaining = append(remaining[:pick], remaining[pick+1:]...)
		plan.Order = append(plan.Order, id)
		for _, next := range adj[id] {
			indeg[next]--
		}
	}
	return plan
}

// canonicalCycle 把环旋转到「最小 ID 开头」，让同一条环只出现一次。
func canonicalCycle(cycle []string) []string {
	if len(cycle) < 2 {
		return append([]string{}, cycle...)
	}
	body := cycle[:len(cycle)-1] // 去掉重复的收尾节点
	best := 0
	for i := 1; i < len(body); i++ {
		if body[i] < body[best] {
			best = i
		}
	}
	out := make([]string, 0, len(cycle))
	for i := 0; i < len(body); i++ {
		out = append(out, body[(best+i)%len(body)])
	}
	out = append(out, out[0])
	return out
}

// PlanBlueprintRelease 判「这一批发不发得出去」。
//
// 只有两种证据会拦下一批：
//   - 勾选单元的依赖闭包里出现了环：环上谁先谁后本来就不存在；
//   - 勾选单元依赖的某个单元既不在这一批里、也没有上线事实。
//
// 没有登记任何依赖时 Known=false：页面写「判不了」，但不拦发布——
// 缺证据不是违规。这条口径与门禁的 Unknown 一致，也避免「没登记蓝图
// 就发不出去」把蓝图变成发布的前置门槛。
//
// 环没有碰到勾选单元的依赖闭包时不拦：别的单元之间的环不该替这一批作证。
func PlanBlueprintRelease(nodes []BlueprintNode, edges []BlueprintEdge, selected []string) BlueprintRelease {
	plan := BuildBlueprintPlan(nodes, edges)
	out := BlueprintRelease{
		Order: []string{}, Cycles: plan.Cycles, Missing: plan.Missing,
		Blockers: []BlueprintBlocker{}, Notes: []string{},
	}
	nameOf := map[string]string{}
	online := map[string]bool{}
	archived := map[string]bool{}
	active := map[string]bool{}
	registered := map[string]bool{}
	for _, n := range nodes {
		id := strings.TrimSpace(n.ID)
		if id == "" {
			continue
		}
		registered[id] = true
		if n.Name != "" {
			nameOf[id] = n.Name
		}
		if n.Archived {
			archived[id] = true
			continue
		}
		active[id] = true
		online[id] = n.Online
	}
	display := func(id string) string {
		if n := nameOf[id]; n != "" && n != id {
			return fmt.Sprintf("%s（%s）", n, id)
		}
		return id
	}

	sel := map[string]bool{}
	var selectedOrder []string
	for _, id := range selected {
		id = strings.TrimSpace(id)
		if id == "" || !active[id] || sel[id] {
			continue
		}
		sel[id] = true
		selectedOrder = append(selectedOrder, id)
	}
	sort.Strings(selectedOrder)

	// 依赖闭包：勾选单元自己 + 沿 From→To 追到的全部被依赖方。
	// 环只在这条闭包上才拦，别把无关单元的环算到这一批头上。
	closure := map[string]bool{}
	queue := append([]string{}, selectedOrder...)
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		if closure[id] {
			continue
		}
		closure[id] = true
		for _, e := range edges {
			if strings.TrimSpace(e.From) == id {
				queue = append(queue, strings.TrimSpace(e.To))
			}
		}
	}

	known := false
	for _, e := range edges {
		from, to := strings.TrimSpace(e.From), strings.TrimSpace(e.To)
		if from == "" || to == "" {
			continue
		}
		// 归档的依赖目标也算「登记过依赖」：它恰恰是要被指出来的一种问题。
		if active[from] && registered[to] {
			known = true
		}
	}
	out.Known = known
	if !known {
		out.Notes = append(out.Notes, "蓝图里还没有登记依赖；这一批按勾选顺序发，单元之间谁先谁后判不了")
		return out
	}

	// 环只拦「碰到这一批依赖闭包」的那些：别的单元之间的环不该替这一批作证。
	var relevant [][]string
	for _, cycle := range plan.Cycles {
		for _, id := range cycle {
			if closure[id] {
				relevant = append(relevant, cycle)
				break
			}
		}
	}
	for _, cycle := range relevant {
		out.Cycles = append(out.Cycles, cycle)
		out.Blockers = append(out.Blockers, BlueprintBlocker{
			Unit: cycle[0],
			Text: "蓝图有环：" + strings.Join(cycle, " → ") + "；环上的先后关系不存在，先拆环再发布",
		})
	}
	if len(relevant) > 0 {
		out.Notes = append(out.Notes, "这一批的依赖闭包里有环（"+joinCycles(relevant)+"）：顺序判不了，发布顺序按勾选顺序给")
	} else {
		if plan.HasCycle {
			out.Notes = append(out.Notes, "蓝图里有环（"+joinCycles(plan.Cycles)+"），但它不在这一批的依赖闭包里，不拦这一批")
		}
		for _, id := range plan.Order {
			if sel[id] {
				out.Order = append(out.Order, id)
			}
		}
	}

	// 依赖没上线：只有在「不在这一批里」时才算缺；同批一起发会按依赖顺序排。
	seen := map[string]bool{}
	for _, e := range edges {
		from, to := strings.TrimSpace(e.From), strings.TrimSpace(e.To)
		if !sel[from] || from == to {
			continue
		}
		key := from + "\x00" + to + "\x00" + strings.TrimSpace(e.Via)
		if seen[key] {
			continue
		}
		seen[key] = true
		via := strings.TrimSpace(e.Via)
		viaText := ""
		if via != "" {
			viaText = "（经 " + via + "）"
		}
		switch {
		case archived[to]:
			out.Blockers = append(out.Blockers, BlueprintBlocker{Unit: from, Dep: to, Via: via, Text: fmt.Sprintf(
				"单元 %s 依赖 %s%s，但 %s 已归档；先恢复它或改掉这层依赖，否则这一批发出去会调到不存在的接口",
				display(from), display(to), viaText, display(to))})
		case !active[to]:
			out.Blockers = append(out.Blockers, BlueprintBlocker{Unit: from, Dep: to, Via: via, Text: fmt.Sprintf(
				"单元 %s 依赖 %s%s，但登记里没有这个单元；它上线没上线判不了，先补登记再发",
				display(from), display(to), viaText)})
		case !sel[to] && !online[to]:
			out.Blockers = append(out.Blockers, BlueprintBlocker{Unit: from, Dep: to, Via: via, Text: fmt.Sprintf(
				"单元 %s 依赖 %s%s，而 %s 还没上线；先发布 %s 再发 %s",
				display(from), display(to), viaText, display(to), display(to), display(from))})
		}
	}
	// 不再按文案排序：环的阻断排在最前（它是根因），依赖阻断按边的输入顺序给出。
	// 边在账本投影里已按 From/To/Via 排过，输出顺序确定。
	return out
}

func joinCycles(cycles [][]string) string {
	parts := make([]string, 0, len(cycles))
	for _, c := range cycles {
		parts = append(parts, strings.Join(c, " → "))
	}
	return strings.Join(parts, "；")
}
