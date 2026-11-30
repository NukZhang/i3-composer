package store

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
)

// at 用来给事实配一个确定时间；投影按 At 排序，测试需要稳定。
func factAt(seq int, at, typ string, payload any) Fact {
	raw, _ := json.Marshal(payload)
	f := Fact{Seq: seq, At: at, Type: typ, Actor: "BA", Payload: raw}
	f.Hash = hashFact(f)
	return f
}

// 同一账本两次投影必须逐字节一致：这是纯函数的部分，宪法 I。
func TestProjectTraceDeterministic(t *testing.T) {
	facts := []Fact{
		factAt(1, "01-01 00:00", FactItemCreated, Item{ID: "US-01", Title: "登录", Kind: "Story"}),
		factAt(2, "01-01 00:01", FactItemRunStarted, map[string]any{"id": "US-01"}),
		factAt(3, "01-01 00:02", FactCommitCreated, CommitCreated{Commit: domain.Commit{No: "1.0.1", Msg: "初版"}}),
		factAt(4, "01-01 00:03", FactTagCreated, map[string]any{"tag": "v1.0.0", "commit": "1.0.1", "digest": "sha256:abcdef0123456789"}),
	}
	a, err := ProjectTrace("fee", facts)
	if err != nil {
		t.Fatal(err)
	}
	b, err := ProjectTrace("fee", facts)
	if err != nil {
		t.Fatal(err)
	}
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	if string(ja) != string(jb) {
		t.Fatalf("两次投影不一致：\n%s\n%s", ja, jb)
	}
	if a.Seq != 4 || len(a.Stations) != 4 {
		t.Fatalf("期望 4 个站点、seq=4，实际 seq=%d 站点=%d", a.Seq, len(a.Stations))
	}
}

// 白名单外的事实不进图（role.switch / event.received 等噪声）。
func TestProjectTraceWhitelist(t *testing.T) {
	facts := []Fact{
		factAt(1, "01-01 00:00", FactCommitCreated, CommitCreated{Commit: domain.Commit{No: "1.0.1"}}),
		factAt(2, "01-01 00:01", FactRoleSwitch, map[string]any{"role": "PA"}),
		factAt(3, "01-01 00:02", FactEventReceived, map[string]any{"topic": "x"}),
		factAt(4, "01-01 00:03", FactContextAssembled, map[string]any{"node": "n"}),
	}
	v, err := ProjectTrace("fee", facts)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Stations) != 1 || v.Stations[0].Kind != "commit" {
		t.Fatalf("只应剩提交站点，实际 %+v", v.Stations)
	}
}

// tag.created.commit 指向提交：有提交站点就画 tag 边；没有就不画。
func TestProjectTraceTagEdgeFromFact(t *testing.T) {
	withTag := []Fact{
		factAt(1, "01-01 00:00", FactCommitCreated, CommitCreated{Commit: domain.Commit{No: "1.0.1"}}),
		factAt(2, "01-01 00:01", FactTagCreated, map[string]any{"tag": "v1.0.0", "commit": "1.0.1"}),
	}
	v, err := ProjectTrace("fee", withTag)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Edges) != 1 || v.Edges[0].Kind != "tag" ||
		v.Stations[v.Edges[0].From].Kind != "commit" || v.Stations[v.Edges[0].To].Kind != "tag" {
		t.Fatalf("应有一条 commit→tag 边，实际 %+v", v.Edges)
	}

	// 提交不在账里：tag 仍成站点，但不凭 tag 上写的 commit 号凭空造一个提交站点。
	noCommit := []Fact{
		factAt(2, "01-01 00:01", FactTagCreated, map[string]any{"tag": "v1.0.0", "commit": "9.9.9"}),
	}
	v, err = ProjectTrace("fee", noCommit)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Stations) != 1 || len(v.Edges) != 0 {
		t.Fatalf("缺提交站点时不应有边，实际 %+v / %+v", v.Stations, v.Edges)
	}
}

// defect.created 与 commit.created 之间没有事实关系时，不按时间猜一条曲线（宪法 II）。
func TestProjectTraceNoGuessedDefectFixEdge(t *testing.T) {
	facts := []Fact{
		factAt(1, "01-01 00:00", FactDefect, domain.Defect{ID: "BUG-118", AC: "AC-1", Sev: "严重"}),
		factAt(2, "01-01 00:01", FactCommitCreated, CommitCreated{Commit: domain.Commit{No: "1.0.2"}}),
	}
	v, err := ProjectTrace("fee", facts)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Stations) != 2 {
		t.Fatalf("缺陷与提交都应是站点，实际 %d", len(v.Stations))
	}
	if len(v.Edges) != 0 {
		t.Fatalf("无依据时不应画边（不按时间猜），实际 %+v", v.Edges)
	}
}

// 落过 defect.fixed 时，缺陷与提交之间连一条「修复」边；两端站点都在窗口里才连。
func TestProjectTraceDefectFixEdgeWithFact(t *testing.T) {
	facts := []Fact{
		factAt(1, "01-01 00:00", FactDefect, domain.Defect{ID: "BUG-118", AC: "AC-1", Sev: "严重", RepairItem: "T-9"}),
		factAt(2, "01-01 00:01", FactCommitCreated, CommitCreated{Commit: domain.Commit{No: "1.0.2"}}),
		factAt(3, "01-01 00:02", FactDefectFixed, DefectFixed{ID: "T-9", Defect: "BUG-118", Commit: "1.0.2", By: "i3-pipeline", At: "01-01 00:02"}),
	}
	v, err := ProjectTrace("fee", facts)
	if err != nil {
		t.Fatal(err)
	}
	// 缺陷、提交、修复三条事实各成站点。
	if len(v.Stations) != 3 {
		t.Fatalf("应有 3 个站点，实际 %d：%+v", len(v.Stations), v.Stations)
	}
	var fixEdges int
	for _, e := range v.Edges {
		if e.Kind == "fix" {
			fixEdges++
			if v.Stations[e.From].Kind != "defect" || v.Stations[e.To].Kind != "commit" {
				t.Fatalf("修复边应是 defect→commit，实际 %s→%s",
					v.Stations[e.From].Kind, v.Stations[e.To].Kind)
			}
		}
	}
	if fixEdges != 1 {
		t.Fatalf("应恰有一条修复边，实际 %d：%+v", fixEdges, v.Edges)
	}
}

// defect.fixed 指向的缺陷不在窗口里时不连边（不凭缺陷号臆造站点）。
func TestProjectTraceDefectFixEdgeNeedsDefectStation(t *testing.T) {
	facts := []Fact{
		factAt(2, "01-01 00:01", FactCommitCreated, CommitCreated{Commit: domain.Commit{No: "1.0.2"}}),
		factAt(3, "01-01 00:02", FactDefectFixed, DefectFixed{ID: "T-9", Defect: "BUG-999", Commit: "1.0.2"}),
	}
	v, err := ProjectTrace("fee", facts)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(v.Edges, []TraceEdge{}) {
		t.Fatalf("缺缺陷站点时不应有边，实际 %+v", v.Edges)
	}
}

// item.parent 写出「Task 拆自哪条 Story」时连边。
func TestProjectTraceParentEdge(t *testing.T) {
	facts := []Fact{
		factAt(1, "01-01 00:00", FactItemCreated, Item{ID: "US-01", Kind: "Story"}),
		factAt(2, "01-01 00:01", FactItemCreated, Item{ID: "T-1", Kind: "Task", Parent: "US-01"}),
	}
	v, err := ProjectTrace("fee", facts)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Edges) != 1 || v.Edges[0].Kind != "parent" {
		t.Fatalf("应有一条 parent 边，实际 %+v", v.Edges)
	}
}

// limit 截断只保留最近的一段，并标出被截断。
func TestMergeTraceLimitTruncates(t *testing.T) {
	var facts []Fact
	for i := 1; i <= 10; i++ {
		facts = append(facts, factAt(i, "01-01 00:0"+string(rune('0'+i)), FactItemStepDone,
			map[string]any{"id": "US-01", "step": i}))
	}
	v, err := MergeTrace([]TraceLine{{ID: "fee", Name: "fee"}},
		[]TraceLedger{{Line: "fee", Facts: facts}}, 3, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !v.Truncated || v.Limit != 3 {
		t.Fatalf("应标记截断且 limit=3，实际 truncated=%v limit=%d", v.Truncated, v.Limit)
	}
	if len(v.Stations) != 3 {
		t.Fatalf("应只留最近 3 个站点，实际 %d", len(v.Stations))
	}
	// 留下的是 seq 8、9、10（最近的）。
	if v.Stations[0].Seq != 8 || v.Stations[2].Seq != 10 {
		t.Fatalf("应保留最近的 8..10，实际 %d..%d", v.Stations[0].Seq, v.Stations[2].Seq)
	}
}

// 项目级：多本账 + 批次把各单元打 tag 的站点合流到批次站点。
func TestMergeTraceCrossLedgerAndRelease(t *testing.T) {
	unitA := []Fact{
		factAt(1, "01-01 00:00", FactCommitCreated, CommitCreated{Commit: domain.Commit{No: "1.0.1"}}),
		factAt(2, "01-01 00:01", FactTagCreated, map[string]any{"tag": "v1.0.0", "commit": "1.0.1"}),
	}
	unitB := []Fact{
		factAt(1, "01-01 00:00", FactCommitCreated, CommitCreated{Commit: domain.Commit{No: "1.0.1"}}),
		factAt(2, "01-01 00:02", FactTagCreated, map[string]any{"tag": "v2.0.0", "commit": "1.0.1"}),
	}
	releases := []Fact{
		factAt(1, "01-01 00:03", FactReleaseBatch, ReleaseBatch{
			ID: "B-1", Proj: "p1", Env: "SIT",
			Units: []ReleaseUnit{{ID: "a", Tag: "v1.0.0"}, {ID: "b", Tag: "v2.0.0"}},
		}),
	}
	v, err := MergeTrace(
		[]TraceLine{{ID: "a", Name: "a"}, {ID: "b", Name: "b"}, {ID: "releases", Name: "发布"}},
		[]TraceLedger{
			{Line: "a", Facts: unitA},
			{Line: "b", Facts: unitB},
			{Line: "releases", Facts: releases},
		}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	// 2 个提交 + 2 个 tag + 1 个批次 = 5 个站点。
	if len(v.Stations) != 5 {
		t.Fatalf("应有 5 个站点，实际 %d：%+v", len(v.Stations), v.Stations)
	}
	var releasesEdges int
	for _, e := range v.Edges {
		if e.Kind == "release" {
			releasesEdges++
		}
	}
	if releasesEdges != 2 {
		t.Fatalf("批次应合流两条 tag（v1.0.0 / v2.0.0），实际 %d：%+v", releasesEdges, v.Edges)
	}
}

// release.batch 锁定一个账本里并不存在的 tag 时，不凭空造站点、也不画边。
func TestMergeTraceReleaseEdgeNeedsTagStation(t *testing.T) {
	releases := []Fact{
		factAt(1, "01-01 00:03", FactReleaseBatch, ReleaseBatch{
			ID: "B-1", Proj: "p1", Env: "SIT", Units: []ReleaseUnit{{ID: "a", Tag: "v9.9.9"}},
		}),
	}
	v, err := MergeTrace([]TraceLine{{ID: "releases", Name: "发布"}},
		[]TraceLedger{{Line: "releases", Facts: releases}}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(v.Edges, []TraceEdge{}) {
		t.Fatalf("缺 tag 站点时不应有边，实际 %+v", v.Edges)
	}
}

// sinceSeq 只收更晚的事实。
func TestMergeTraceSinceSeq(t *testing.T) {
	facts := []Fact{
		factAt(1, "01-01 00:00", FactItemStepDone, map[string]any{"id": "US-01", "step": 0}),
		factAt(2, "01-01 00:01", FactItemStepDone, map[string]any{"id": "US-01", "step": 1}),
		factAt(3, "01-01 00:02", FactItemStepDone, map[string]any{"id": "US-01", "step": 2}),
	}
	v, err := MergeTrace([]TraceLine{{ID: "fee", Name: "fee"}},
		[]TraceLedger{{Line: "fee", Facts: facts}}, 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Stations) != 2 || v.Stations[0].Seq != 2 {
		t.Fatalf("sinceSeq=1 应只留 seq 2、3，实际 %+v", v.Stations)
	}
}

// 空账本：不画空壳，返回空站点 / 空边。
func TestProjectTraceEmpty(t *testing.T) {
	v, err := ProjectTrace("fee", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Stations) != 0 || len(v.Edges) != 0 || len(v.Lines) != 1 {
		t.Fatalf("空账本应返回空站点与空边、单线路，实际 %+v", v)
	}
}
