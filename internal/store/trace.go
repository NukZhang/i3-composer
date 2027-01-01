package store

import (
	"encoding/json"
	"fmt"
	"sort"
)

// 本文件是「轨迹」投影：把账本读成「线路 + 站点」，供右栏「轨迹」tab 与全宽轨迹页使用（#135 / #136）。
//
// 它只做一件事：**读**。不读时钟、不访问网络、不写账本（宪法 I）。同一本账两次投影
// 必须逐字节一致——所以排序带完整、确定的比较键，绝不依赖 map 迭代序或合并顺序。
//
// 与「运行时」（/api/facts 的平铺事实流）的分工：
//   - 运行时回答「刚刚发生了什么」，一行一条事实；
//   - 轨迹回答「哪条线在推进、一次执行落在哪一段、哪里有据可依的分叉与合流」。
//
// 站点只取显式白名单里的事实；role.switch / event.received / credential.expired /
// context.assembled 这类噪声不进图，但仍可在「接口与状态」和事实明细里查到。
// 分叉与合流只画账本里真有依据的关系——没有证据的关系不按时间猜（宪法 II）。

// TraceLine 是一条线路（交付单元），默认线路 id = 单元 id。
type TraceLine struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Kind    string `json:"kind,omitempty"`
	Proj    string `json:"proj,omitempty"`
	AgentID string `json:"agentId,omitempty"`
}

// TraceStation 是一个站点（一条被选中的事实）。
//
// Line + Seq 一起构成「可回到原文」的地址：页面拿 (Line, Seq) 去 /api/facts?pbc=Line
// 找到那条事实的完整 payload。所以 Line 必须是**事实真正所在的那本账**，
// 不能是单元 id 的别名——否则点开站点找不到对应 seq。
type TraceStation struct {
	Seq   int    `json:"seq"`
	Line  string `json:"line"`
	Kind  string `json:"kind"`
	Title string `json:"title"`
	Actor string `json:"actor"`
	At    string `json:"at"`
	Item  string `json:"item,omitempty"`
}

// TraceEdge 指两个站点之间的分叉 / 合流，From / To 是 Stations 的下标。
type TraceEdge struct {
	From int    `json:"from"`
	To   int    `json:"to"`
	Kind string `json:"kind"`
}

// TraceView 是一次轨迹投影的结果。
type TraceView struct {
	// Seq 是这次投影看到的最高账本序号（多本账时取最大），供页面判断是否已追平。
	Seq       int            `json:"seq"`
	Lines     []TraceLine    `json:"lines"`
	Stations  []TraceStation `json:"stations"`
	Edges     []TraceEdge    `json:"edges"`
	Truncated bool           `json:"truncated,omitempty"`
	Limit     int            `json:"limit,omitempty"`
}

// TraceLedger 是喂给多账本投影的一本账：Line 是它对应的线路 id（也是事实所在账本名）。
type TraceLedger struct {
	Line  string
	Facts []Fact
}

// 站点白名单：事实类型 → 站点 kind。未列出的类型不进图（仍是账本里的事实）。
var traceKinds = map[string]string{
	FactArtifactDrafted:  "artifact",
	FactArtifactAccepted: "artifact",
	FactCommitCreated:    "commit",
	FactTagCreated:       "tag",
	FactBuildSucceeded:   "build",
	FactTestRun:          "test",
	FactItemCreated:      "item",
	FactItemUpdated:      "item",
	FactItemDeleted:      "item",
	FactItemNote:         "item",
	FactItemRunStarted:   "run",
	FactItemStepDone:     "step",
	FactItemVerified:     "verified",
	FactItemWaiting:      "waiting",
	FactPublishDecided:   "decision",
	FactItemPublished:    "publish",
	FactItemBlocked:      "blocked",
	FactItemRunFailed:    "failed",
	FactCheckDefined:     "check",
	FactCheckDecided:     "check",
	FactDefect:           "defect",
	FactDefectFixed:      "fixed",
	FactGateEvaluated:    "gate",
	FactDeploySucceeded:  "deploy",
	FactSvcVerified:      "svc",

	FactReleaseBatch:    "release",
	FactReleaseProgress: "release",
	FactReleaseFailed:   "release",
	FactReleaseRollback: "release",
}

// ProjectTrace 是单本账（一个交付单元）的轨迹投影。
//
// 只认 facts，不认别的：线路就是这本账的 id。单元的名字 / 构成不在这本账里，
// 由调用方（BFF）按 units 登记补上——投影本身不跨账读。
func ProjectTrace(pbc string, facts []Fact) (*TraceView, error) {
	return MergeTrace(
		[]TraceLine{{ID: pbc, Name: pbc}},
		[]TraceLedger{{Line: pbc, Facts: facts}},
		0, 0,
	)
}

// MergeTrace 把多本账合成一张项目级轨迹。limit > 0 时只保留**最近** limit 个站点，
// 并在 Truncated 上标出被截断；sinceSeq > 0 时只收每条账里 seq 更大的事实。
func MergeTrace(lines []TraceLine, ledgers []TraceLedger, limit, sinceSeq int) (*TraceView, error) {
	raw, err := collectStations(ledgers, sinceSeq)
	if err != nil {
		return nil, err
	}
	return MergeTraceStations(lines, raw, maxSeq(ledgers), limit)
}

func sortStations(raw []station) {
	// 排序键完整且确定：At → Line → Seq → Hash。Hash 唯一，保证合并顺序不影响结果。
	sort.SliceStable(raw, func(i, j int) bool {
		a, b := raw[i], raw[j]
		if a.At != b.At {
			return a.At < b.At
		}
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		if a.Seq != b.Seq {
			return a.Seq < b.Seq
		}
		return a.Hash < b.Hash
	})
}

func MergeTraceStations(lines []TraceLine, raw []station, seq, limit int) (*TraceView, error) {
	sortStations(raw)
	view := &TraceView{Lines: lines}
	if len(lines) == 0 {
		view.Lines = []TraceLine{}
	}
	view.Seq = seq
	view.Stations = []TraceStation{}
	view.Edges = []TraceEdge{}

	truncated := limit > 0 && len(raw) > limit
	if truncated {
		// 只留最近的一段：轨迹关心的是「现在这条线走到哪」，不是全量考古。
		raw = raw[len(raw)-limit:]
		view.Truncated = true
		view.Limit = limit
	}
	// 截断后才定下标：边只连活下来的站点，被切掉的一端整条边丢弃。
	byKey := make(map[string]int, len(raw))
	for i, s := range raw {
		view.Stations = append(view.Stations, TraceStation{
			Seq: s.Seq, Line: s.Line, Kind: s.Kind, Title: s.Title, Actor: s.Actor, At: s.At, Item: s.Item,
		})
		if s.Ref != "" {
			byKey[s.Ref] = i // 同 key 多条时取最靠后的那条（最近的关系）
		}
	}
	view.Edges = buildEdges(raw, byKey)
	// 空边也序列化成 []，不写成 null：页面按数组消费，不区分「没有」和「空」。
	if view.Edges == nil {
		view.Edges = []TraceEdge{}
	}
	return view, nil
}

// station 是排序、建边之前的工作形态：带上推导边的关键字段。
type station struct {
	Seq        int
	Line       string
	Kind       string
	Title      string
	Actor      string
	At         string
	Item       string
	Hash       string
	FactType   string
	Ref        string   // 这个站点在关系图里的身份键，如 "commit:1.0.4"
	Parent     string   // item.parent 指向的父工作项站点键
	Commit     string   // tag.created / check.defined 指向的提交号
	Tag        string   // tag.created 的 tag 名
	BatchUnits []string // release.batch 锁定的 tag 列表（用于连到各单元的 tag 站点）
	Fixed      string   // defect.fixed 指向的原缺陷号（用于连到缺陷站点）
}

func collectStations(ledgers []TraceLedger, sinceSeq int) ([]station, error) {
	var out []station
	for _, l := range ledgers {
		for _, f := range l.Facts {
			kind, ok := traceKinds[f.Type]
			if !ok {
				continue
			}
			if sinceSeq > 0 && f.Seq <= sinceSeq {
				continue
			}
			s, err := makeStation(f, l.Line, kind)
			if err != nil {
				return nil, err
			}
			out = append(out, s)
		}
	}
	return out, nil
}

func makeStation(f Fact, line, kind string) (station, error) {
	s := station{Seq: f.Seq, Line: line, Kind: kind, Actor: f.Actor, At: f.At,
		Hash: f.Hash, FactType: f.Type}
	dec := func(v any) error {
		if len(f.Payload) == 0 {
			return nil
		}
		return json.Unmarshal(f.Payload, v)
	}
	switch f.Type {
	case FactCommitCreated:
		var p CommitCreated
		if err := dec(&p); err != nil {
			return s, fmt.Errorf("重放 %s 失败：%w", f, err)
		}
		s.Item = commitItemID(f)
		s.Title = "提交 " + p.No
		if p.Msg != "" {
			s.Title += " · " + p.Msg
		}
		s.Ref = commitKey(p.No)
		s.Commit = p.No

	case FactTagCreated:
		var p struct {
			Tag    string `json:"tag"`
			Commit string `json:"commit"`
			Digest string `json:"digest"`
		}
		if err := dec(&p); err != nil {
			return s, fmt.Errorf("重放 %s 失败：%w", f, err)
		}
		s.Title = "打 tag " + p.Tag
		if p.Digest != "" {
			s.Title += " · " + shortDigest(p.Digest)
		}
		s.Ref = tagKey(p.Tag)
		s.Tag = p.Tag
		s.Commit = p.Commit

	case FactBuildSucceeded:
		var p struct {
			Commit string `json:"commit"`
			Digest string `json:"digest"`
			Binary bool   `json:"binary"`
		}
		if err := dec(&p); err != nil {
			return s, fmt.Errorf("重放 %s 失败：%w", f, err)
		}
		s.Title = "构建 " + p.Commit
		if p.Digest != "" {
			s.Title += " · " + shortDigest(p.Digest)
		}
		if !p.Binary {
			s.Title += " · 无独立进程"
		}

	case FactTestRun:
		var p struct {
			ID    string `json:"id"`
			Item  string `json:"itemId"`
			Pass  int    `json:"pass"`
			Total int    `json:"total"`
			Scope string `json:"scope"`
		}
		if err := dec(&p); err != nil {
			return s, fmt.Errorf("重放 %s 失败：%w", f, err)
		}
		s.Item = firstNonEmpty(p.ID, p.Item)
		s.Title = fmt.Sprintf("测试 %d/%d", p.Pass, p.Total)
		if p.Scope != "" {
			s.Title += " · " + p.Scope
		}

	case FactArtifactDrafted, FactArtifactAccepted:
		var p struct {
			T string `json:"t"`
			V string `json:"v"`
		}
		if err := dec(&p); err != nil {
			return s, fmt.Errorf("重放 %s 失败：%w", f, err)
		}
		verb := "草稿"
		if f.Type == FactArtifactAccepted {
			verb = "采纳"
		}
		s.Title = fmt.Sprintf("%s %s %s", verb, p.T, p.V)

	case FactCheckDefined:
		var p struct {
			Commit string `json:"commit"`
			Items  []struct {
				ID string `json:"id"`
			} `json:"items"`
		}
		if err := dec(&p); err != nil {
			return s, fmt.Errorf("重放 %s 失败：%w", f, err)
		}
		s.Title = fmt.Sprintf("验收清单 %d 条", len(p.Items))
		if p.Commit != "" {
			s.Title += " · " + p.Commit
		}
		s.Commit = p.Commit
		s.Ref = checkDefinedKey(p.Commit)

	case FactCheckDecided:
		var p struct {
			ID string `json:"id"`
			ST string `json:"st"`
		}
		if err := dec(&p); err != nil {
			return s, fmt.Errorf("重放 %s 失败：%w", f, err)
		}
		s.Title = fmt.Sprintf("验收 %s → %s", p.ID, p.ST)

	case FactDefect:
		var p struct {
			ID     string `json:"id"`
			AC     string `json:"ac"`
			Sev    string `json:"sev"`
			Repair string `json:"repairItem"`
		}
		if err := dec(&p); err != nil {
			return s, fmt.Errorf("重放 %s 失败：%w", f, err)
		}
		s.Title = "缺陷 " + p.ID
		if p.Sev != "" {
			s.Title += " · " + p.Sev
		}
		s.Ref = defectKey(p.ID)
		s.Item = p.Repair

	case FactDefectFixed:
		var p DefectFixed
		if err := dec(&p); err != nil {
			return s, fmt.Errorf("重放 %s 失败：%w", f, err)
		}
		s.Item = p.ID
		s.Fixed = p.Defect
		s.Commit = p.Commit
		s.Title = "修复 " + p.Defect + " → " + p.Commit
		if p.Tag != "" {
			s.Title += " · " + p.Tag
		}

	case FactGateEvaluated:
		var p struct {
			Tag    string `json:"tag"`
			Commit string `json:"commit"`
		}
		if err := dec(&p); err != nil {
			return s, fmt.Errorf("重放 %s 失败：%w", f, err)
		}
		s.Title = "闸门 " + p.Tag

	case FactDeploySucceeded:
		var p Deploy
		if err := dec(&p); err != nil {
			return s, fmt.Errorf("重放 %s 失败：%w", f, err)
		}
		s.Title = "部署 " + p.Tag
		if p.Env != "" {
			s.Title += " · " + p.Env
		}
		s.Commit = p.Commit

	case FactSvcVerified:
		var p struct {
			Pass  int `json:"pass"`
			Total int `json:"total"`
		}
		if err := dec(&p); err != nil {
			return s, fmt.Errorf("重放 %s 失败：%w", f, err)
		}
		s.Title = fmt.Sprintf("服务验收 %d/%d", p.Pass, p.Total)

	case FactItemCreated:
		var p Item
		if err := dec(&p); err != nil {
			return s, fmt.Errorf("重放 %s 失败：%w", f, err)
		}
		s.Item = p.ID
		s.Title = "工作项 " + p.ID
		if p.Title != "" {
			s.Title += " · " + p.Title
		}
		s.Ref = itemKey(p.ID)
		if p.Parent != "" {
			s.Parent = itemKey(p.Parent)
		}

	case FactItemUpdated:
		var p ItemUpdated
		if err := dec(&p); err != nil {
			return s, fmt.Errorf("重放 %s 失败：%w", f, err)
		}
		s.Item = p.ID
		s.Title = "更新工作项 " + p.ID
		if p.Title != "" {
			s.Title += " · " + p.Title
		}
		s.Ref = itemKey(p.ID)

	case FactItemDeleted:
		var p ItemDeleted
		if err := dec(&p); err != nil {
			return s, fmt.Errorf("重放 %s 失败：%w", f, err)
		}
		s.Item = p.ID
		s.Title = "删除工作项 " + p.ID
		if p.Title != "" {
			s.Title += " · " + p.Title
		}
		s.Ref = itemKey(p.ID)

	case FactItemNote:
		var p ItemNote
		if err := dec(&p); err != nil {
			return s, fmt.Errorf("重放 %s 失败：%w", f, err)
		}
		s.Item = p.ID
		if p.Kind == "system" {
			s.Title = "协作引导 " + p.ID
		} else {
			s.Title = "协作补充 " + p.ID
		}
		s.Ref = itemKey(p.ID)

	case FactItemRunStarted, FactItemWaiting:
		var p struct {
			ID string `json:"id"`
		}
		_ = dec(&p)
		s.Item = p.ID
		if f.Type == FactItemRunStarted {
			s.Title = "发起 " + p.ID
		} else {
			s.Title = "等待 " + p.ID
		}

	case FactPublishDecided:
		var p struct {
			ID string `json:"id"`
		}
		_ = dec(&p)
		s.Item = p.ID
		s.Title = "发布决定 " + p.ID

	case FactItemStepDone:
		var p struct {
			ID   string `json:"id"`
			Step int    `json:"step"`
		}
		if err := dec(&p); err != nil {
			return s, fmt.Errorf("重放 %s 失败：%w", f, err)
		}
		s.Item = p.ID
		s.Title = fmt.Sprintf("第 %d 步完成", p.Step+1)

	case FactItemVerified:
		var p struct {
			ID      string `json:"id"`
			Version string `json:"version"`
		}
		if err := dec(&p); err != nil {
			return s, fmt.Errorf("重放 %s 失败：%w", f, err)
		}
		s.Item = p.ID
		s.Title = "可交付 " + p.ID
		if p.Version != "" {
			s.Title += " · " + p.Version
		}

	case FactItemPublished:
		var p struct {
			ID      string `json:"id"`
			Tag     string `json:"tag"`
			Version string `json:"version"`
		}
		if err := dec(&p); err != nil {
			return s, fmt.Errorf("重放 %s 失败：%w", f, err)
		}
		s.Item = p.ID
		s.Title = "发布 " + p.ID
		if p.Tag != "" {
			s.Title += " · " + p.Tag
		}

	case FactItemBlocked:
		var p struct {
			ID     string `json:"id"`
			Reason string `json:"reason"`
		}
		if err := dec(&p); err != nil {
			return s, fmt.Errorf("重放 %s 失败：%w", f, err)
		}
		s.Item = p.ID
		s.Title = "受阻 " + p.ID
		if p.Reason != "" {
			s.Title += "：" + p.Reason
		}

	case FactItemRunFailed:
		var p struct {
			ID string `json:"id"`
		}
		if err := dec(&p); err != nil {
			return s, fmt.Errorf("重放 %s 失败：%w", f, err)
		}
		s.Item = p.ID
		s.Title = "失败 " + p.ID

	case FactReleaseBatch:
		var p ReleaseBatch
		if err := dec(&p); err != nil {
			return s, fmt.Errorf("重放 %s 失败：%w", f, err)
		}
		s.Title = "批次 " + p.ID + " · " + p.Env
		s.Ref = releaseKey(p.ID)
		for _, u := range p.Units {
			if u.Tag != "" {
				s.BatchUnits = append(s.BatchUnits, u.Tag)
			}
		}

	case FactReleaseProgress:
		var p struct {
			ID   string `json:"id"`
			Unit string `json:"unit"`
		}
		_ = dec(&p)
		s.Title = "批次 " + p.ID + " 上线 " + p.Unit

	case FactReleaseFailed:
		var p struct {
			ID     string `json:"id"`
			Reason string `json:"reason"`
		}
		_ = dec(&p)
		s.Title = "批次 " + p.ID + " 失败"
		if p.Reason != "" {
			s.Title += "：" + p.Reason
		}

	case FactReleaseRollback:
		var p struct {
			ID string `json:"id"`
		}
		_ = dec(&p)
		s.Title = "批次 " + p.ID + " 回滚"

	default:
		s.Title = f.Type
	}
	return s, nil
}

// buildEdges 只画账本里真有依据的关系。「这个缺陷由哪次提交修好」只有在账本里落了
// defect.fixed 时才连边；没有这条事实（或它指向的缺陷 / 提交站点不在本次窗口里）
// 就不按时间猜一条曲线——站点照常排在线路上，但不连边（宪法 II）。
func buildEdges(raw []station, byKey map[string]int) []TraceEdge {
	var edges []TraceEdge
	seen := map[[3]any]bool{}
	add := func(from, to int, kind string) {
		if from == to || from < 0 || to < 0 {
			return
		}
		k := [3]any{from, to, kind}
		if seen[k] {
			return
		}
		seen[k] = true
		edges = append(edges, TraceEdge{From: from, To: to, Kind: kind})
	}
	for _, s := range raw {
		// defect.fixed：缺陷 → 修复提交。两端都要在本次窗口里才连边，
		// 缺任何一端都不画（截断或跨窗时宁可少一条线，也不凭 commit 号臆造站点）。
		if s.FactType == FactDefectFixed {
			from, okFrom := byKey[defectKey(s.Fixed)]
			to, okTo := byKey[commitKey(s.Commit)]
			if okFrom && okTo {
				add(from, to, "fix")
			}
			continue
		}
		to, ok := byKey[s.Ref]
		if !ok {
			continue
		}
		// item.parent：Story → Task 的拆解关系。
		if s.Parent != "" {
			if from, ok := byKey[s.Parent]; ok {
				add(from, to, "parent")
			}
		}
		// tag.created.commit：这条 tag 固化了哪个提交。
		if s.FactType == FactTagCreated && s.Commit != "" {
			if from, ok := byKey[commitKey(s.Commit)]; ok {
				add(from, to, "tag")
			}
		}
		// check.defined.commit：这份清单出自哪个提交。
		if s.FactType == FactCheckDefined && s.Commit != "" {
			if from, ok := byKey[commitKey(s.Commit)]; ok {
				add(from, to, "check")
			}
		}
		// release.batch：批次锁定的 tag → 各单元打 tag 的站点（跨线合流）。
		if s.FactType == FactReleaseBatch {
			for _, tag := range s.BatchUnits {
				if from, ok := byKey[tagKey(tag)]; ok {
					add(from, to, "release")
				}
			}
		}
	}
	// 边的顺序也要确定：按 (From, To, Kind)。
	sort.SliceStable(edges, func(i, j int) bool {
		a, b := edges[i], edges[j]
		if a.From != b.From {
			return a.From < b.From
		}
		if a.To != b.To {
			return a.To < b.To
		}
		return a.Kind < b.Kind
	})
	return edges
}

// 关系身份键。同一种对象用同一个前缀，避免「tag 名恰好等于提交号」这类串键。
func commitKey(no string) string  { return "commit:" + no }
func tagKey(tag string) string    { return "tag:" + tag }
func defectKey(id string) string  { return "defect:" + id }
func itemKey(id string) string    { return "item:" + id }
func releaseKey(id string) string { return "release:" + id }

func checkDefinedKey(commit string) string { return "checkdef:" + commit }

func commitItemID(f Fact) string {
	var p struct {
		ID     string `json:"id"`
		ItemID string `json:"itemId"`
	}
	if json.Unmarshal(f.Payload, &p) != nil {
		return ""
	}
	return firstNonEmpty(p.ID, p.ItemID)
}

func maxSeq(ledgers []TraceLedger) int {
	max := 0
	for _, l := range ledgers {
		for _, f := range l.Facts {
			if f.Seq > max {
				max = f.Seq
			}
		}
	}
	return max
}

func firstNonEmpty(xs ...string) string {
	for _, x := range xs {
		if x != "" {
			return x
		}
	}
	return ""
}

func shortDigest(d string) string {
	if len(d) > 19 {
		return d[:19]
	}
	return d
}
