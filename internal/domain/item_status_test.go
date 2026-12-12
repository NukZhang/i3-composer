package domain

import (
	"strings"
	"testing"
)

// 工作项执行状态（US-019 / #161）的判据：
//   - 四档阶段与 run 的对应关系写死在这里，页面不再各自映射；
//   - 受阻必须点名卡住的节点与原因，判不出来就说「判不了」，不用空值冒充；
//   - 历史 Backlog 只读，执行状态不回填；
//   - 动作带前置条件，不能点的按钮也给理由。

func statusSteps() []string {
	return []string{"生成源码", "收敛", "提交", "测试", "构建", "打 tag"}
}

// 等打 tag：机器五步跑完、投影给了 St=done，但还在等人打 tag，算「待领取」不算完成，
// 节点停在打 tag 那一步，时间线上也还没有哪一格是「已完成」。
func TestItemStatusOfWaitingIsTodo(t *testing.T) {
	got := ItemStatusOf(ItemStatusInput{
		ID: "US-04", Kind: "Story", Run: "waiting", St: "done", Step: 5, Steps: statusSteps(),
		Owner: "x-fe", UpdatedAt: "12-01 10:00",
	}, ItemStatusOptions{CanBuild: true, CanTag: true})
	if got.Phase != ItemPhaseTodo || got.PhaseText != "待领取" {
		t.Fatalf("等打 tag 应是待领取：%s/%s", got.Phase, got.PhaseText)
	}
	if got.Node != "第 6/6 步 打 tag" {
		t.Fatalf("节点应停在打 tag：%q", got.Node)
	}
	for _, step := range got.Steps {
		if step.State == "done" && step.Index == len(got.Steps)-1 {
			t.Fatalf("打 tag 还没做，时间线不能标完成：%+v", step)
		}
	}
}

func TestItemStatusOfPhases(t *testing.T) {
	cases := []struct {
		run   string
		step  int
		phase ItemPhase
		node  string
	}{
		{"idea", 0, ItemPhaseTodo, "未发起"},
		{"running", 3, ItemPhaseDoing, "第 4/6 步 测试"},
		{"blocked", 2, ItemPhaseStuck, "第 3/6 步 提交"},
		{"failed", 5, ItemPhaseStuck, "第 6/6 步 打 tag"},
		{"verified", 5, ItemPhaseDone, "第 6/6 步 打 tag"},
		{"published", 0, ItemPhaseDone, "第 6/6 步 打 tag"},
	}
	for _, c := range cases {
		got := ItemStatusOf(ItemStatusInput{
			ID: "US-01", Kind: "Story", Run: c.run, Step: c.step, Steps: statusSteps(),
			Owner: "x-fe", UpdatedAt: "12-01 10:00",
		}, ItemStatusOptions{CanBuild: true})
		if got.Phase != c.phase || got.PhaseText != c.phase.Text() {
			t.Fatalf("%s：阶段 %s/%s", c.run, got.Phase, got.PhaseText)
		}
		if got.Node != c.node {
			t.Fatalf("%s：节点 %q，想要 %q", c.run, got.Node, c.node)
		}
		if got.ReadOnly {
			t.Fatalf("%s：没有历史 Backlog 却标了只读", c.run)
		}
	}
}

// 受阻：原因与卡住的节点要点名；账本没记原因时如实说判不了。
func TestItemStatusOfStuckNamesNodeAndReason(t *testing.T) {
	got := ItemStatusOf(ItemStatusInput{
		ID: "US-01", Run: "blocked", Step: 2, Steps: statusSteps(),
		Blocked: "等 SA 确认数据范围", BlockedBy: "BA", UpdatedAt: "12-01 10:00",
	}, ItemStatusOptions{})
	if got.Phase != ItemPhaseStuck {
		t.Fatalf("受阻：%+v", got)
	}
	if !strings.Contains(got.Reason, "等 SA 确认数据范围") || !strings.Contains(got.Reason, "BA") {
		t.Fatalf("受阻原因要点名：%q", got.Reason)
	}
	if !strings.Contains(got.Node, "第 3/6 步 提交") {
		t.Fatalf("受阻节点要点名：%q", got.Node)
	}
	var blocked []string
	for _, step := range got.Steps {
		if step.State == "blocked" {
			blocked = append(blocked, step.Title)
		}
	}
	if len(blocked) != 1 || blocked[0] != "提交" {
		t.Fatalf("时间线上该只有卡住的那一步是 blocked：%+v", got.Steps)
	}
	if !strings.Contains(got.Reason, "受阻") && !strings.Contains(got.Reason, "等 SA") {
		t.Fatalf("原因要成句：%q", got.Reason)
	}

	// 失败且账本没记原因：判不了就说判不了。
	failed := ItemStatusOf(ItemStatusInput{ID: "US-02", Run: "failed", Step: 4, Steps: statusSteps(), UpdatedAt: "12-01 10:00"}, ItemStatusOptions{})
	if !strings.Contains(failed.Reason, "判不了") {
		t.Fatalf("没记原因的失败该说判不了：%q", failed.Reason)
	}
	// 卡在账本没记的步（例如准入被拒、workflow 没起来）：不硬指一步。
	nowhere := ItemStatusOf(ItemStatusInput{ID: "US-03", Run: "blocked", Step: -1, Steps: statusSteps(), Blocked: "准入不过", UpdatedAt: "12-01 10:00"}, ItemStatusOptions{})
	if nowhere.Node != "判不了" {
		t.Fatalf("步号对不上时节点要判不了：%q", nowhere.Node)
	}
}

// 最近更新时间缺失时如实标「判不了」，同时记进 unknown。
func TestItemStatusOfUnknownUpdatedAt(t *testing.T) {
	got := ItemStatusOf(ItemStatusInput{ID: "US-01", Run: "idea"}, ItemStatusOptions{})
	if got.UpdatedAt != "判不了" || !strings.Contains(SortedUnknown(got.Unknown), "最近更新时间") {
		t.Fatalf("缺更新时间要标判不了：%+v", got)
	}
	if got.Responsible != "未指派" {
		t.Fatalf("没负责人时说未指派：%q", got.Responsible)
	}
}

// 历史 Backlog 上的工作项只读：动作一律不给，执行状态不回填。
func TestItemStatusOfHistoricalIsReadOnly(t *testing.T) {
	got := ItemStatusOf(ItemStatusInput{
		ID: "US-01", Run: "running", Step: 1, Steps: statusSteps(),
		Owner: "x-fe", UpdatedAt: "12-01 10:00", Historical: true,
		BacklogRevision: 3, BacklogConfirmed: true,
	}, ItemStatusOptions{CanBuild: true})
	if !got.ReadOnly {
		t.Fatal("历史 Backlog 应当只读")
	}
	if len(got.Actions) != 1 || got.Actions[0].Key != "readonly" {
		t.Fatalf("历史版本只该给只读提示：%+v", got.Actions)
	}
	if !strings.Contains(got.Backlog.Text, "历史 Backlog 第 3 版") || !strings.Contains(got.Backlog.Text, "只读") {
		t.Fatalf("Backlog 版本要说清是历史且只读：%q", got.Backlog.Text)
	}
}

// 动作的前置条件：没权限、Backlog 没确认都要给理由，而不是把按钮藏起来让人猜。
func TestItemStatusOfActionsCarryReasons(t *testing.T) {
	todo := ItemStatusOf(ItemStatusInput{ID: "US-01", Run: "idea", UpdatedAt: "12-01 10:00",
		BacklogRevision: 2, BacklogConfirmed: false}, ItemStatusOptions{CanBuild: true})
	if len(todo.Actions) == 0 || todo.Actions[0].Key != "run" || !strings.Contains(todo.Actions[0].Reason, "还没确认") {
		t.Fatalf("Backlog 没确认时发起要说明原因：%+v", todo.Actions)
	}
	noBuild := ItemStatusOf(ItemStatusInput{ID: "US-01", Run: "idea", UpdatedAt: "12-01 10:00", BacklogConfirmed: true},
		ItemStatusOptions{})
	if len(noBuild.Actions) == 0 || noBuild.Actions[0].Reason == "" {
		t.Fatalf("没有 build 权限也要给理由：%+v", noBuild.Actions)
	}
	done := ItemStatusOf(ItemStatusInput{ID: "US-01", Run: "verified", Step: 5, Steps: statusSteps(), UpdatedAt: "12-01 10:00",
		BacklogConfirmed: true}, ItemStatusOptions{})
	if len(done.Actions) == 0 || done.Actions[0].Key != "verify" || done.Actions[0].Reason == "" {
		t.Fatalf("待打 tag 要给验证动作并说明谁来做：%+v", done.Actions)
	}
	stuck := ItemStatusOf(ItemStatusInput{ID: "US-01", Run: "blocked", Step: 1, Steps: statusSteps(), Blocked: "缺数据范围",
		UpdatedAt: "12-01 10:00", BacklogConfirmed: true}, ItemStatusOptions{})
	var keys []string
	for _, action := range stuck.Actions {
		keys = append(keys, action.Key)
	}
	if strings.Join(keys, ",") != "run,backlog" {
		t.Fatalf("受阻要同时给「重新发起」与「回到 Backlog 处理」：%v", keys)
	}
}

// 不挂在 Backlog 生成记录上（历史环境、非 Story 项）时如实说明，不冒充「未确认」。
func TestItemStatusOfWithoutBacklog(t *testing.T) {
	got := ItemStatusOf(ItemStatusInput{ID: "T-01", Kind: "Task", Run: "idea", UpdatedAt: "12-01 10:00"}, ItemStatusOptions{CanBuild: true})
	if got.Backlog.Revision != 0 || !strings.Contains(got.Backlog.Text, "不挂在") {
		t.Fatalf("没有 Backlog 要如实说：%+v", got.Backlog)
	}
	if len(got.Actions) == 0 || got.Actions[0].Reason != "" {
		t.Fatalf("没有 Backlog 生成记录时不该拿「未确认」拦：%+v", got.Actions)
	}
}

func TestItemStatusOfSevenStepReviewStates(t *testing.T) {
	runningReview := ItemStatusOf(ItemStatusInput{
		ID: "US-10", Kind: "Story", Run: "running", St: "doing", Step: 4,
		StepStates: []string{"done", "done", "done", "done", "doing", "todo", "todo"},
		Owner:      "x-fe", UpdatedAt: "12-11 21:00",
	}, ItemStatusOptions{CanBuild: true})
	if len(runningReview.Steps) != 7 || runningReview.Node != "第 5/7 步 AI 代码评审" || runningReview.Steps[4].State != "doing" || runningReview.Steps[5].State != "todo" {
		t.Fatalf("test 后运行中应停在第 5/7 步 AI 代码评审(doing)：node=%q steps=%+v", runningReview.Node, runningReview.Steps)
	}

	runningBuild := ItemStatusOf(ItemStatusInput{
		ID: "US-10B", Kind: "Story", Run: "running", St: "doing", Step: 5,
		StepStates: []string{"done", "done", "done", "done", "done", "doing", "todo"},
		Owner:      "x-fe", UpdatedAt: "12-11 21:01",
	}, ItemStatusOptions{CanBuild: true})
	if len(runningBuild.Steps) != 7 || runningBuild.Node != "第 6/7 步 构建" || runningBuild.Steps[4].State != "done" || runningBuild.Steps[5].State != "doing" {
		t.Fatalf("review 通过后运行中应停在第 6/7 步 构建(doing)：node=%q steps=%+v", runningBuild.Node, runningBuild.Steps)
	}

	skipped := ItemStatusOf(ItemStatusInput{
		ID: "US-11", Kind: "Story", Run: "tagged", St: "done", Step: 6,
		StepStates: []string{"done", "done", "done", "done", "skipped", "done", "done"},
		Owner:      "x-fe", UpdatedAt: "12-11 21:00", Tag: "v1.0.1",
	}, ItemStatusOptions{CanTag: true})
	if skipped.Steps[4].State != "skipped" || skipped.Steps[5].State != "done" || skipped.Steps[6].State != "done" {
		t.Fatalf("历史无评审已打 tag 项应保留 review=skipped, build=done 与 tag=done：%+v", skipped.Steps)
	}

	blockedBeforeBuild := ItemStatusOf(ItemStatusInput{
		ID: "US-12", Kind: "Story", Run: "blocked", St: "doing", Step: 4,
		StepStates: []string{"done", "done", "done", "done", "blocked", "todo", "todo"},
		Owner:      "x-fe", UpdatedAt: "12-11 21:00", Blocked: "AI 代码评审未通过，已拦截构建",
	}, ItemStatusOptions{CanBuild: true})
	if blockedBeforeBuild.Steps[4].State != "blocked" || blockedBeforeBuild.Steps[5].State != "todo" || blockedBeforeBuild.Steps[6].State != "todo" {
		t.Fatalf("评审拦截构建项应透传 review=blocked 且 build/tag=todo：%+v", blockedBeforeBuild.Steps)
	}
}

func TestItemStatusOfLegacyArtifactsStepTitleCompat(t *testing.T) {
	got := ItemStatusOf(ItemStatusInput{
		ID: "US-01", Kind: "Story", Run: "running", St: "doing", Step: 0,
		Steps: []string{"生成制品", "收敛过期", "原子提交", "测试", "AI 代码评审", "构建产物", "打 tag 进池"},
		Owner: "x-fe", UpdatedAt: "12-12 10:00",
	}, ItemStatusOptions{CanBuild: true})
	if len(got.Steps) != 7 || got.Steps[0].Title != "生成源码" || got.Node != "第 1/7 步 生成源码" {
		t.Fatalf("历史旧文案生成制品应兼容映射为生成源码：node=%q step0=%+v", got.Node, got.Steps[0])
	}
}
