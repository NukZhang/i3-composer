package domain

import (
	"fmt"
	"sort"
	"strings"
)

const (
	// StoryEdgeHardDep 表示显式前置依赖：From 必须在 To 启动前完成，强制串行。
	StoryEdgeHardDep = "hard_dep"
	// StoryEdgeSoftConflict 表示隐式共享数据资源冲突：默认允许并行开发，在 Merge Queue 串行 rebase 合入。
	StoryEdgeSoftConflict = "soft_conflict"
)

// StoryNode 表示参与依赖图建模与并行调度的单个 User Story 节点。
type StoryNode struct {
	ID        string   `json:"id"`
	Title     string   `json:"title,omitempty"`
	DependsOn []string `json:"dependsOn,omitempty"`
	Data      []string `json:"data,omitempty"`
	Status    string   `json:"status,omitempty"`
	Done      bool     `json:"done,omitempty"`
	Running   bool     `json:"running,omitempty"`
}

// StoryDAGEdge 表示两个 Story 之间的显式依赖或隐式资源冲突边。
//
// 方向约定：
//   - hard_dep：From 为前置依赖，To 依赖 From（先完成 From，再启动 To）。
//   - soft_conflict：无向共享资源提示，按自然编号序固定 From < To 以保证输出确定性。
type StoryDAGEdge struct {
	From   string `json:"from"`
	To     string `json:"to"`
	Kind   string `json:"kind"` // hard_dep | soft_conflict
	Reason string `json:"reason,omitempty"`
}

// StoryDAGPlan 是 BuildStoryDAG 生成的确定性依赖图与并行波次计划。
type StoryDAGPlan struct {
	Nodes         []StoryNode         `json:"nodes"`
	Edges         []StoryDAGEdge      `json:"edges,omitempty"`
	Waves         [][]string          `json:"waves,omitempty"`
	HasCycle      bool                `json:"hasCycle"`
	CyclePath     []string            `json:"cyclePath,omitempty"`
	MissingDeps   map[string][]string `json:"missingDeps,omitempty"`
	SoftConflicts []StoryDAGEdge      `json:"softConflicts,omitempty"`
}

// BuildStoryDAG 基于输入的 Story 节点列表构建确定性依赖图：
//   - 规范化节点并按自然编号排序，消除上层 map 遍历顺序带来的非确定性；
//   - 识别缺失的前置依赖引用（写入 MissingDeps，不伪造悬空节点）；
//   - 对 hard_dep 执行严格环检测，成环时返回精确环路径（如 ["US-14","US-15","US-14"]）；
//   - 无环时按 Kahn 拓扑分层生成 Parallel Waves（同层按自然编号排序）；
//   - 对不存在串行硬依赖关系的 Story 对分析 Data 数据范围交集，产出 soft_conflict 提示。
func BuildStoryDAG(nodes []StoryNode) StoryDAGPlan {
	plan := StoryDAGPlan{
		Nodes: []StoryNode{},
	}
	if len(nodes) == 0 {
		return plan
	}

	// 1. 清洗并按自然编号确定性排序，同名 ID（不区分大小写）以首次出现为准。
	seenNode := make(map[string]struct{}, len(nodes))
	normalized := make([]StoryNode, 0, len(nodes))
	for _, raw := range nodes {
		id := strings.TrimSpace(raw.ID)
		if id == "" {
			continue
		}
		upper := strings.ToUpper(id)
		if _, dup := seenNode[upper]; dup {
			continue
		}
		seenNode[upper] = struct{}{}
		normalized = append(normalized, StoryNode{
			ID:        id,
			Title:     strings.TrimSpace(raw.Title),
			DependsOn: cleanRawDeps(raw.DependsOn),
			Data:      cleanRawStrings(raw.Data),
			Status:    strings.TrimSpace(raw.Status),
			Done:      raw.Done,
			Running:   raw.Running,
		})
	}
	if len(normalized) == 0 {
		return plan
	}

	sort.Slice(normalized, func(i, j int) bool {
		return compareNaturalID(normalized[i].ID, normalized[j].ID) < 0
	})

	idByUpper := make(map[string]string, len(normalized))
	nodeIDs := make([]string, len(normalized))
	for i, n := range normalized {
		idByUpper[strings.ToUpper(n.ID)] = n.ID
		nodeIDs[i] = n.ID
	}

	// 2. 解析显式前置依赖：存在于图中的构建 hard_dep 边，缺失引用记入 MissingDeps。
	// 不静默丢弃自引用，确保直接传入自环时能被环检测准确拦截。
	adj := make(map[string][]string, len(normalized))
	inDegree := make(map[string]int, len(normalized))
	for _, id := range nodeIDs {
		inDegree[id] = 0
	}

	var hardEdges []StoryDAGEdge
	missingDeps := make(map[string][]string)

	for i := range normalized {
		n := &normalized[i]
		if len(n.DependsOn) == 0 {
			continue
		}
		resolvedDeps := make([]string, 0, len(n.DependsOn))
		seenDep := make(map[string]struct{}, len(n.DependsOn))
		for _, dep := range n.DependsOn {
			upper := strings.ToUpper(dep)
			if _, dup := seenDep[upper]; dup {
				continue
			}
			seenDep[upper] = struct{}{}

			if targetID, ok := idByUpper[upper]; ok {
				resolvedDeps = append(resolvedDeps, targetID)
				adj[targetID] = append(adj[targetID], n.ID)
				inDegree[n.ID]++
				hardEdges = append(hardEdges, StoryDAGEdge{
					From:   targetID,
					To:     n.ID,
					Kind:   StoryEdgeHardDep,
					Reason: fmt.Sprintf("%s 显式依赖 %s", n.ID, targetID),
				})
			} else {
				resolvedDeps = append(resolvedDeps, dep)
				missingDeps[n.ID] = append(missingDeps[n.ID], dep)
			}
		}
		n.DependsOn = resolvedDeps
	}

	for from := range adj {
		sort.Slice(adj[from], func(i, j int) bool {
			return compareNaturalID(adj[from][i], adj[from][j]) < 0
		})
	}
	sort.Slice(hardEdges, func(i, j int) bool {
		if c := compareNaturalID(hardEdges[i].From, hardEdges[j].From); c != 0 {
			return c < 0
		}
		return compareNaturalID(hardEdges[i].To, hardEdges[j].To) < 0
	})

	// 3. 严格环检测；无环时执行 Kahn 分层拓扑排序。
	hasCycle, cyclePath := detectHardDepCycle(nodeIDs, adj)
	var waves [][]string
	if !hasCycle {
		waves = computeTopologicalWaves(nodeIDs, adj, inDegree)
	}

	// 4. 基于 Data 数据范围交集分析隐式资源冲突。
	// 已被 hard_dep（直接或传递）强制串行化的 Story 对不会并发执行，不重复报 soft_conflict。
	reachable := computeHardReachability(nodeIDs, adj)
	dataEntities := make(map[string][]string, len(normalized))
	for _, n := range normalized {
		dataEntities[n.ID] = extractDataEntities(n.Data)
	}

	var softConflicts []StoryDAGEdge
	for i := 0; i < len(normalized); i++ {
		a := normalized[i].ID
		if len(dataEntities[a]) == 0 {
			continue
		}
		for j := i + 1; j < len(normalized); j++ {
			b := normalized[j].ID
			if len(dataEntities[b]) == 0 {
				continue
			}
			if reachable[a][b] || reachable[b][a] {
				continue
			}
			shared := overlappingDataEntities(dataEntities[a], dataEntities[b])
			if len(shared) == 0 {
				continue
			}
			softConflicts = append(softConflicts, StoryDAGEdge{
				From:   a,
				To:     b,
				Kind:   StoryEdgeSoftConflict,
				Reason: fmt.Sprintf("共享数据范围 %s（默认允许并行，将在 Merge Queue 串行 rebase 合入）", strings.Join(shared, "、")),
			})
		}
	}

	edges := make([]StoryDAGEdge, 0, len(hardEdges)+len(softConflicts))
	edges = append(edges, hardEdges...)
	edges = append(edges, softConflicts...)

	plan.Nodes = normalized
	if len(edges) > 0 {
		plan.Edges = edges
	}
	if len(waves) > 0 {
		plan.Waves = waves
	}
	plan.HasCycle = hasCycle
	if len(cyclePath) > 0 {
		plan.CyclePath = cyclePath
	}
	if len(missingDeps) > 0 {
		plan.MissingDeps = missingDeps
	}
	if len(softConflicts) > 0 {
		plan.SoftConflicts = softConflicts
	}
	return plan
}

// ReadyStories 返回当前满足全部 hard_dep（前置依赖均已在 completed 中）、
// 自身未完成且未运行、且不超过剩余并发槽位（maxParallel - len(running)）的待启动 Story ID 列表。
//
// 约束与安全边界：
//   - 若 plan.HasCycle 为 true，采取 fail-closed 策略拒绝调度并返回空列表；
//   - 同时尊重传入的 completed / running 映射以及节点自身 Done / Running 标记；
//   - 存在缺失前置依赖（MissingDeps）的 Story 除非该依赖编号已显式处于 completed，否则不会放行；
//   - soft_conflict 仅作提示，不阻塞并行启动；
//   - 候选节点优先按拓扑波次先后、同层按自然编号排序，保证并发槽位受限时调度顺序确定。
func ReadyStories(plan StoryDAGPlan, completed, running map[string]bool, maxParallel int) []string {
	ready := []string{}
	if plan.HasCycle || len(plan.Nodes) == 0 || maxParallel <= 0 {
		return ready
	}

	effCompleted := make(map[string]bool, len(completed))
	effCompletedUpper := make(map[string]bool, len(completed))
	for id, ok := range completed {
		if !ok {
			continue
		}
		trimmed := strings.TrimSpace(id)
		if trimmed == "" {
			continue
		}
		effCompleted[trimmed] = true
		effCompletedUpper[strings.ToUpper(trimmed)] = true
	}

	effRunning := make(map[string]bool, len(running))
	effRunningUpper := make(map[string]bool, len(running))
	for id, ok := range running {
		if !ok {
			continue
		}
		trimmed := strings.TrimSpace(id)
		if trimmed == "" || effCompleted[trimmed] || effCompletedUpper[strings.ToUpper(trimmed)] {
			continue
		}
		effRunning[trimmed] = true
		effRunningUpper[strings.ToUpper(trimmed)] = true
	}

	for _, n := range plan.Nodes {
		id := strings.TrimSpace(n.ID)
		if id == "" {
			continue
		}
		upper := strings.ToUpper(id)
		if n.Done {
			effCompleted[id] = true
			effCompletedUpper[upper] = true
			delete(effRunning, id)
			delete(effRunningUpper, upper)
		} else if n.Running && !effCompleted[id] && !effCompletedUpper[upper] {
			effRunning[id] = true
			effRunningUpper[upper] = true
		}
	}

	slots := maxParallel - len(effRunningUpper)
	if slots <= 0 {
		return ready
	}

	// 汇总每个节点必须满足的全部硬依赖（来自 hard_dep 边、MissingDeps 以及节点声明的 DependsOn）。
	hardDeps := make(map[string][]string, len(plan.Nodes))
	addDep := func(to, from string) {
		to = strings.TrimSpace(to)
		from = strings.TrimSpace(from)
		if to == "" || from == "" {
			return
		}
		hardDeps[to] = append(hardDeps[to], from)
	}
	for _, e := range plan.Edges {
		if e.Kind == StoryEdgeHardDep {
			addDep(e.To, e.From)
		}
	}
	for id, deps := range plan.MissingDeps {
		for _, dep := range deps {
			addDep(id, dep)
		}
	}
	for _, n := range plan.Nodes {
		for _, dep := range n.DependsOn {
			addDep(n.ID, dep)
		}
	}

	// 确定性候选顺序：优先按 Waves 波次展开，再兜底补充未出现在 Waves 中的节点。
	candidates := make([]string, 0, len(plan.Nodes))
	seenCand := make(map[string]struct{}, len(plan.Nodes))
	nodeSet := make(map[string]struct{}, len(plan.Nodes))
	for _, n := range plan.Nodes {
		if id := strings.TrimSpace(n.ID); id != "" {
			nodeSet[id] = struct{}{}
		}
	}
	for _, wave := range plan.Waves {
		for _, id := range wave {
			if _, inNodes := nodeSet[id]; !inNodes {
				continue
			}
			if _, dup := seenCand[id]; dup {
				continue
			}
			seenCand[id] = struct{}{}
			candidates = append(candidates, id)
		}
	}
	var remaining []string
	for id := range nodeSet {
		if _, seen := seenCand[id]; !seen {
			remaining = append(remaining, id)
		}
	}
	sort.Slice(remaining, func(i, j int) bool {
		return compareNaturalID(remaining[i], remaining[j]) < 0
	})
	candidates = append(candidates, remaining...)

	isDone := func(id string) bool {
		return effCompleted[id] || effCompletedUpper[strings.ToUpper(id)]
	}
	isRunning := func(id string) bool {
		return effRunning[id] || effRunningUpper[strings.ToUpper(id)]
	}

	for _, id := range candidates {
		if isDone(id) || isRunning(id) {
			continue
		}
		allSatisfied := true
		for _, dep := range hardDeps[id] {
			if !isDone(dep) {
				allSatisfied = false
				break
			}
		}
		if !allSatisfied {
			continue
		}
		ready = append(ready, id)
		if len(ready) >= slots {
			break
		}
	}
	return ready
}

// detectHardDepCycle 使用三色 DFS 严格检测有向环，返回去除前导路径并按最小自然编号旋转后的精确闭环。
func detectHardDepCycle(nodeIDs []string, adj map[string][]string) (bool, []string) {
	const (
		unvisited = 0
		visiting  = 1
		visited   = 2
	)
	color := make(map[string]int, len(nodeIDs))
	pos := make(map[string]int, len(nodeIDs))
	stack := make([]string, 0, len(nodeIDs))

	var dfs func(u string) []string
	dfs = func(u string) []string {
		color[u] = visiting
		pos[u] = len(stack)
		stack = append(stack, u)

		for _, v := range adj[u] {
			switch color[v] {
			case visiting:
				loop := append([]string(nil), stack[pos[v]:]...)
				return canonicalizeCyclePath(loop)
			case unvisited:
				if found := dfs(v); len(found) > 0 {
					return found
				}
			}
		}

		stack = stack[:len(stack)-1]
		delete(pos, u)
		color[u] = visited
		return nil
	}

	for _, id := range nodeIDs {
		if color[id] == unvisited {
			if cycle := dfs(id); len(cycle) > 0 {
				return true, cycle
			}
		}
	}
	return false, nil
}

// canonicalizeCyclePath 将简单环按最小自然编号旋转为起点并闭合（首尾相同），保证同一环路输出完全稳定。
func canonicalizeCyclePath(loop []string) []string {
	if len(loop) == 0 {
		return nil
	}
	minIdx := 0
	for i := 1; i < len(loop); i++ {
		if compareNaturalID(loop[i], loop[minIdx]) < 0 {
			minIdx = i
		}
	}
	out := make([]string, 0, len(loop)+1)
	out = append(out, loop[minIdx:]...)
	out = append(out, loop[:minIdx]...)
	out = append(out, out[0])
	return out
}

// computeTopologicalWaves 用 Kahn 分层算法计算最早可并行的波次，每层内部按自然编号排序。
func computeTopologicalWaves(nodeIDs []string, adj map[string][]string, inDegree map[string]int) [][]string {
	deg := make(map[string]int, len(inDegree))
	for k, v := range inDegree {
		deg[k] = v
	}

	current := make([]string, 0, len(nodeIDs))
	for _, id := range nodeIDs {
		if deg[id] == 0 {
			current = append(current, id)
		}
	}

	var waves [][]string
	for len(current) > 0 {
		waves = append(waves, current)
		next := make([]string, 0)
		for _, u := range current {
			for _, v := range adj[u] {
				deg[v]--
				if deg[v] == 0 {
					next = append(next, v)
				}
			}
		}
		sort.Slice(next, func(i, j int) bool {
			return compareNaturalID(next[i], next[j]) < 0
		})
		current = next
	}
	return waves
}

// computeHardReachability 计算每个节点沿 hard_dep 有向边可达的所有下游节点集合。
func computeHardReachability(nodeIDs []string, adj map[string][]string) map[string]map[string]bool {
	reach := make(map[string]map[string]bool, len(nodeIDs))
	for _, start := range nodeIDs {
		visited := make(map[string]bool)
		queue := append([]string(nil), adj[start]...)
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			if visited[cur] {
				continue
			}
			visited[cur] = true
			for _, nxt := range adj[cur] {
				if !visited[nxt] {
					queue = append(queue, nxt)
				}
			}
		}
		reach[start] = visited
	}
	return reach
}

func cleanRawDeps(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		dep := strings.TrimSpace(raw)
		if dep == "" {
			continue
		}
		upper := strings.ToUpper(dep)
		if _, dup := seen[upper]; dup {
			continue
		}
		seen[upper] = struct{}{}
		out = append(out, dep)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func cleanRawStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	for _, raw := range in {
		if s := strings.TrimSpace(raw); s != "" {
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// extractDataEntities 将 Story 的 Data 声明规范化为可比对的数据实体集合（库表粒度）：
//   - 兼容逗号/顿号/分号拼接的单条声明；
//   - 剥离反引号/加粗及尾随括号说明（如 "orders (读写)" -> "orders"）；
//   - 忽略“无 / none / n/a”等占位词；
//   - 将三段式 schema.table.column 归约到表级 schema.table，以捕捉同表不同字段的并发写冲突。
func extractDataEntities(data []string) []string {
	if len(data) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(data))
	out := make([]string, 0, len(data))
	for _, raw := range data {
		parts := strings.FieldsFunc(raw, func(r rune) bool {
			return r == ',' || r == '，' || r == '、' || r == ';' || r == '；'
		})
		for _, p := range parts {
			ent := normalizeDataEntity(p)
			if ent == "" {
				continue
			}
			if _, dup := seen[ent]; dup {
				continue
			}
			seen[ent] = struct{}{}
			out = append(out, ent)
		}
	}
	sort.Strings(out)
	return out
}

func normalizeDataEntity(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	// 去除尾随括号说明，如 "review_record（只读）" 或 "orders (rw)"。
	for _, open := range []string{"(", "（"} {
		if idx := strings.Index(s, open); idx > 0 {
			s = strings.TrimSpace(s[:idx])
		}
	}
	s = strings.TrimSpace(strings.Trim(s, "`*_\"'"))
	s = strings.ToLower(s)
	switch s {
	case "", "无", "暂无", "none", "nil", "null", "n/a", "na", "-", "--", "—":
		return ""
	}
	// schema.table.column -> schema.table，使同表字段级声明能正确命中同一实体。
	if segs := strings.Split(s, "."); len(segs) >= 3 {
		if segs[0] != "" && segs[1] != "" {
			s = segs[0] + "." + segs[1]
		}
	}
	return s
}

// overlappingDataEntities 计算两组规范化数据实体的交集：
// 支持精确同名命中（如 review_record == review_record）以及表与表.字段前缀命中（如 payments 与 payments.amount）。
func overlappingDataEntities(a, b []string) []string {
	if len(a) == 0 || len(b) == 0 {
		return nil
	}
	seen := make(map[string]struct{})
	var shared []string
	add := func(ent string) {
		if _, dup := seen[ent]; dup {
			return
		}
		seen[ent] = struct{}{}
		shared = append(shared, ent)
	}
	for _, x := range a {
		for _, y := range b {
			switch {
			case x == y:
				add(x)
			case strings.HasPrefix(y, x+"."):
				add(x)
			case strings.HasPrefix(x, y+"."):
				add(y)
			}
		}
	}
	sort.Strings(shared)
	return shared
}

// compareNaturalID 按自然编号序比较工作项 ID（如 US-2 < US-10、US-P2-01-2 < US-P2-01-10）。
// 数值段去前导零按位长与字典序比较，避免超大整数溢出；等值时以原始字符串兜底确保严格全序。
func compareNaturalID(a, b string) int {
	if a == b {
		return 0
	}
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		da := isASCIIDigit(a[i])
		db := isASCIIDigit(b[j])
		if da && db {
			iEnd := i
			for iEnd < len(a) && isASCIIDigit(a[iEnd]) {
				iEnd++
			}
			jEnd := j
			for jEnd < len(b) && isASCIIDigit(b[jEnd]) {
				jEnd++
			}
			na := trimLeadingZeros(a[i:iEnd])
			nb := trimLeadingZeros(b[j:jEnd])
			if len(na) != len(nb) {
				if len(na) < len(nb) {
					return -1
				}
				return 1
			}
			if na != nb {
				if na < nb {
					return -1
				}
				return 1
			}
			i, j = iEnd, jEnd
			continue
		}
		ca := asciiLower(a[i])
		cb := asciiLower(b[j])
		if ca != cb {
			if ca < cb {
				return -1
			}
			return 1
		}
		i++
		j++
	}
	if i < len(a) || j < len(b) {
		if len(a)-i < len(b)-j {
			return -1
		}
		return 1
	}
	if a < b {
		return -1
	}
	return 1
}

func isASCIIDigit(c byte) bool {
	return c >= '0' && c <= '9'
}

func asciiLower(c byte) byte {
	if c >= 'A' && c <= 'Z' {
		return c + ('a' - 'A')
	}
	return c
}

func trimLeadingZeros(s string) string {
	i := 0
	for i < len(s)-1 && s[i] == '0' {
		i++
	}
	return s[i:]
}
