package domain

import (
	"strings"
	"testing"
)

// 版本视图（Gitee #IL2RJH）的判断口径：
//   - 里程碑标题归一：1.0 / v1.0 同版；1.0-beta 不硬归；
//   - 计数：已完成 / 已取消 / 进行中 / 未开始 / 阻塞，缺数据一律判不了；
//   - 没同步、里程碑列表没读完、仓库里没有该里程碑，都不能写成 0。

func TestVersionLabelNormalizesOnlyMajorMinor(t *testing.T) {
	for raw, want := range map[string]string{
		"1.0":      "1.0",
		" 2.0 ":    "2.0",
		"v3.0":     "3.0",
		"V1.10":    "1.10",
		"1.0-beta": "1.0-beta",
		"Q1 交付":    "Q1 交付",
		"2027":     "2027",
		"":         "",
	} {
		got, ok := VersionLabel(raw)
		if got != want {
			t.Errorf("VersionLabel(%q) = %q, want %q", raw, got, want)
		}
		if ok != (want == "1.0" || want == "2.0" || want == "3.0" || want == "1.10") {
			t.Errorf("VersionLabel(%q) ok = %v", raw, ok)
		}
	}
}

func sampleSnapshot() *VersionSnapshot {
	return &VersionSnapshot{
		Provider: "gitee", Repo: "team/demo", ReadAt: "2027-01-01T00:00:00Z",
		Milestones: []VersionMilestone{
			{Title: "1.0", Description: "快速开发与部署", State: "open", DueOn: "2027-03-31"},
			// 同一版本登记了两个标题：v1.0 与 1.0 归到同一行，标题都要保留。
			{Title: "v1.0", State: "open"},
			{Title: "2.0", Description: "企业集成", State: "open"},
			{Title: "3.0", Description: "ITSM 与 PLANNER", State: "open"},
		},
		Issues: []VersionIssue{
			{Number: "I-1", Title: "已完成", State: "closed", StateRaw: "已完成", Milestone: "1.0"},
			{Number: "I-2", Title: "进行中", State: "open", StateRaw: "进行中", Milestone: "1.0"},
			{Number: "I-3", Title: "已指派", State: "open", Milestone: "1.0", Assignees: []string{"ba"}},
			{Number: "I-4", Title: "未开工", State: "open", StateRaw: "待办的", Milestone: "v1.0"},
			{Number: "I-5", Title: "取消", State: "rejected", StateRaw: "已取消", Milestone: "1.0"},
			{Number: "I-6", Title: "阻断", State: "open", Milestone: "2.0", Labels: []string{"P0-阻断"}},
			{Number: "I-7", Title: "没挂里程碑", State: "open"},
			{Number: "I-8", Title: "关掉没挂里程碑", State: "closed"},
			{Number: "I-9", Title: "不规范", State: "open", Milestone: "1.0-beta"},
		},
	}
}

func TestBuildVersionViewCountsAndUnknowns(t *testing.T) {
	view := BuildVersionView(sampleSnapshot())
	if !view.Known {
		t.Fatal("有快照时应已知")
	}
	if len(view.Versions) != 3 {
		t.Fatalf("三个基线版本都该列出：%+v", view.Versions)
	}
	one := view.Versions[0]
	if one.Label != "1.0" || !one.Known {
		t.Fatalf("1.0 应已知：%+v", one)
	}
	if one.Total != 5 || one.Done != 1 || one.Cancelled != 1 || one.InProgress != 2 || one.NotStarted != 1 || one.Blocked != 0 {
		t.Fatalf("1.0 计数不对：%+v", one)
	}
	if len(one.Titles) != 2 {
		t.Fatalf("v1.0 与 1.0 归到同一版并保留两个原标题：%+v", one.Titles)
	}
	two := view.Versions[1]
	if two.Total != 1 || two.Blocked != 1 || two.InProgress != 1 {
		t.Fatalf("2.0 的阻断项要单独计数：%+v", two)
	}
	if two.Blocked != 1 || !two.Issues[0].Blocked {
		t.Fatalf("带阻断标签的未关闭项应标 Blocked：%+v", two.Issues)
	}
	three := view.Versions[2]
	if three.Total != 0 || !three.Known {
		t.Fatalf("3.0 有里程碑但没 issue：0 条，不是判不了：%+v", three)
	}
	if view.Unassigned != 1 {
		t.Fatalf("只算还没关的未挂里程碑 issue：%+v", view.Unassigned)
	}
	if len(view.Unclassified) != 1 || view.Unclassified[0].Label != "1.0-beta" || view.Unclassified[0].Total != 1 {
		t.Fatalf("标题不规范的里程碑单列：%+v", view.Unclassified)
	}
}

func TestBuildVersionViewWithoutSnapshotIsUnknownNotZero(t *testing.T) {
	view := BuildVersionView(nil)
	if view.Known {
		t.Fatal("没同步时整体应判不了")
	}
	if len(view.Versions) != len(VersionBaselines) {
		t.Fatalf("没同步也要列出三个基线版本：%+v", view.Versions)
	}
	for _, v := range view.Versions {
		if v.Known {
			t.Errorf("%s 没同步不该是已知", v.Label)
		}
		if v.UnknownReason == "" {
			t.Errorf("%s 判不了要写明原因", v.Label)
		}
	}
}

func TestBuildVersionViewMissingMilestoneIsUnknownUntilPagesRead(t *testing.T) {
	snap := sampleSnapshot()
	snap.Milestones = snap.Milestones[:1] // 只读到 1.0
	snap.MilestoneMore = true
	view := BuildVersionView(snap)
	// 3.0 既没里程碑也没有 issue：列表还没读完时，它在剩余页里才查得到。
	if view.Versions[2].Known || !strings.Contains(view.Versions[2].UnknownReason, "没读完") {
		t.Fatalf("列表没读完时缺的版本要说明可能还在后面：%+v", view.Versions[2])
	}

	snap.MilestoneMore = false
	view = BuildVersionView(snap)
	if view.Versions[2].Known || !strings.Contains(view.Versions[2].UnknownReason, "没有标题为") {
		t.Fatalf("读全了还没有就要明说：%+v", view.Versions[2])
	}
	// 2.0 的里程碑条目没读到，但 issue 上写着 2.0：这是计数证据，仍算得出来。
	if !view.Versions[1].Known || view.Versions[1].Total != 1 {
		t.Fatalf("issue 上带着版本名时计数仍成立：%+v", view.Versions[1])
	}
}

func TestBuildVersionViewIssueWithMilestoneButNoMilestoneEntryStillCounts(t *testing.T) {
	// 里程碑被删了、issue 上还留着归属：这仍是证据，按 issue 计数并标明没有里程碑描述。
	snap := &VersionSnapshot{
		Provider: "gitee", Repo: "team/demo", ReadAt: "r1",
		Milestones: []VersionMilestone{},
		Issues:     []VersionIssue{{Number: "I-1", State: "closed", Milestone: "1.0"}},
	}
	view := BuildVersionView(snap)
	one := view.Versions[0]
	if !one.Known || one.Total != 1 || one.Done != 1 {
		t.Fatalf("issue 上写着 1.0 也是证据：%+v", one)
	}
	if view.Versions[2].Known {
		t.Fatalf("完全没证据的版本仍判不了：%+v", view.Versions[2])
	}
}

func TestBuildVersionViewSortsExtraVersionsNaturally(t *testing.T) {
	snap := &VersionSnapshot{
		ReadAt: "r1",
		Milestones: []VersionMilestone{
			{Title: "1.10"}, {Title: "1.9"}, {Title: "1.0"},
		},
	}
	view := BuildVersionView(snap)
	labels := make([]string, 0, len(view.Versions))
	for _, v := range view.Versions {
		labels = append(labels, v.Label)
	}
	want := "1.0,1.9,1.10,2.0,3.0"
	if got := strings.Join(labels, ","); got != want {
		t.Fatalf("版本顺序 = %s, want %s", got, want)
	}
}

func TestVersionOfIssueDistinguishesUnassignedFromUnknown(t *testing.T) {
	snap := sampleSnapshot()
	if label, known := VersionOfIssue(snap, "I-2"); !known || label != "1.0" {
		t.Fatalf("带有里程碑的 issue：%q %v", label, known)
	}
	if label, known := VersionOfIssue(snap, "I-7"); !known || label != "" {
		t.Fatalf("没挂里程碑要算已知的空版本：%q %v", label, known)
	}
	if _, known := VersionOfIssue(snap, "I-404"); known {
		t.Fatal("快照里没有的 issue 判不了")
	}
	if _, known := VersionOfIssue(nil, "I-2"); known {
		t.Fatal("没快照一律判不了")
	}
}
