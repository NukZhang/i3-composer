package store

import (
	"reflect"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
)

func TestTagRollupArchivesEarlierCompletedStoriesWithoutOverwritingExistingTags(t *testing.T) {
	const tag3At = "2026-12-10T12:00:00Z"

	// 场景 1：连续提交 1.0.1 (US-01 verified)、1.0.2 (US-02 已打 v1.0.1)、
	// 1.0.3 (US-03 waiting + 2 个子任务)、1.0.6 (US-08 verified)、1.0.8 (US-12 verified)，
	// 在 1.0.8 打 v1.0.3 后，历史已完成未打 tag 的工作项及其子任务一并归档为 v1.0.3，
	// 已有 v1.0.1 的工作项保持不被覆盖。
	scenario1 := []Fact{
		mustFact(t, 1, FactItemCreated, "BA", "2026-12-10T09:00:00Z", ItemCreated{
			Item: Item{
				ID: "US-01", Title: "故事一", Kind: "Story",
				PBC: "fee", St: "done", Run: "verified", Version: "1.0.1", Steps: StepPlan("test"),
			},
		}),
		mustFact(t, 2, FactCommitCreated, "DA", "2026-12-10T09:05:00Z", domain.Commit{No: "1.0.1"}),

		mustFact(t, 3, FactItemCreated, "BA", "2026-12-10T09:10:00Z", ItemCreated{
			Item: Item{
				ID: "US-02", Title: "故事二（已打 v1.0.1）", Kind: "Story",
				PBC: "fee", St: "done", Run: "tagged", Version: "1.0.2", Tag: "v1.0.1", Steps: StepPlan("test"),
			},
		}),
		mustFact(t, 4, FactItemCreated, "PA", "2026-12-10T09:11:00Z", ItemCreated{
			Item: Item{
				ID: "T-021", Parent: "US-02", Title: "US-02 子任务", Kind: "Task",
				PBC: "fee", St: "done", Run: "tagged", Version: "1.0.2", Tag: "v1.0.1",
			},
		}),
		mustFact(t, 5, FactCommitCreated, "DA", "2026-12-10T09:15:00Z", domain.Commit{No: "1.0.2", Tag: "v1.0.1"}),

		mustFact(t, 6, FactItemCreated, "BA", "2026-12-10T09:20:00Z", ItemCreated{
			Item: Item{
				ID: "US-03", Title: "故事三（waiting）", Kind: "Story",
				PBC: "fee", St: "done", Run: "waiting", Version: "1.0.3", Steps: StepPlan("test"),
			},
		}),
		mustFact(t, 7, FactItemCreated, "PA", "2026-12-10T09:21:00Z", ItemCreated{
			Item: Item{
				ID: "T-031", Parent: "US-03", Title: "US-03 子任务一", Kind: "Task",
				PBC: "fee", St: "todo", Run: "idea",
			},
		}),
		mustFact(t, 8, FactItemCreated, "PA", "2026-12-10T09:22:00Z", ItemCreated{
			Item: Item{
				ID: "T-032", Parent: "US-03", Title: "US-03 子任务二", Kind: "Task",
				PBC: "fee", St: "todo", Run: "idea",
			},
		}),
		mustFact(t, 9, FactCommitCreated, "DA", "2026-12-10T09:25:00Z", domain.Commit{No: "1.0.3"}),

		mustFact(t, 10, FactItemCreated, "BA", "2026-12-10T09:30:00Z", ItemCreated{
			Item: Item{
				ID: "US-08", Title: "故事八（verified）", Kind: "Story",
				PBC: "fee", St: "done", Run: "verified", Version: "1.0.6", Steps: StepPlan("test"),
			},
		}),
		mustFact(t, 11, FactCommitCreated, "DA", "2026-12-10T09:35:00Z", domain.Commit{No: "1.0.6"}),

		mustFact(t, 12, FactItemCreated, "BA", "2026-12-10T09:40:00Z", ItemCreated{
			Item: Item{
				ID: "US-12", Title: "故事十二（当前提交）", Kind: "Story",
				PBC: "fee", St: "done", Run: "verified", Version: "1.0.8", Steps: StepPlan("test"),
			},
		}),
		mustFact(t, 13, FactCommitCreated, "DA", "2026-12-10T09:45:00Z", domain.Commit{No: "1.0.8"}),

		mustFact(t, 14, FactTagCreated, "SA", tag3At, map[string]any{
			"commit": "1.0.8", "tag": "v1.0.3",
		}),
	}

	v, err := Project("fee", scenario1)
	if err != nil {
		t.Fatalf("Project failed: %v", err)
	}

	for _, id := range []string{"US-01", "US-03", "US-08", "US-12"} {
		it := v.Items[id]
		if it == nil {
			t.Fatalf("missing item %s", id)
		}
		if it.Tag != "v1.0.3" || it.St != "done" || it.Run != "tagged" {
			t.Fatalf("%s 期望 tag=v1.0.3 st=done run=tagged，实际 tag=%q st=%q run=%q", id, it.Tag, it.St, it.Run)
		}
		last := it.Steps[len(it.Steps)-1]
		if last.K != "tag" || last.St != "done" || last.At != tag3At {
			t.Fatalf("%s 最后一步 tag 闸未收口：%+v", id, last)
		}
	}

	// US-03 两个子任务同步归档为 v1.0.3
	for _, cid := range []string{"T-031", "T-032"} {
		child := v.Items[cid]
		if child == nil {
			t.Fatalf("missing child %s", cid)
		}
		if child.Tag != "v1.0.3" || child.St != "done" || child.Run != "tagged" || child.Version != "1.0.3" {
			t.Fatalf("子任务 %s 期望 tag=v1.0.3 st=done run=tagged version=1.0.3，实际 %+v", cid, child)
		}
	}

	// US-02 及其子任务已有 v1.0.1，绝不被覆盖
	if us02 := v.Items["US-02"]; us02 == nil || us02.Tag != "v1.0.1" || us02.St != "done" || us02.Run != "tagged" {
		t.Fatalf("已有 tag 的 US-02 不应被覆盖：%+v", us02)
	}
	if t021 := v.Items["T-021"]; t021 == nil || t021.Tag != "v1.0.1" || t021.St != "done" || t021.Run != "tagged" {
		t.Fatalf("已有 tag 的子任务 T-021 不应被覆盖：%+v", t021)
	}
}

func TestTagRollupDoesNotIncludeNewerCommitsAndRollsUpSubsequentTag(t *testing.T) {
	const (
		tag3At = "2026-12-10T12:00:00Z"
		tag4At = "2026-12-10T14:00:00Z"
	)
	baseFacts := []Fact{
		mustFact(t, 1, FactItemCreated, "BA", "2026-12-10T09:00:00Z", ItemCreated{
			Item: Item{ID: "US-01", Kind: "Story", PBC: "fee", St: "done", Run: "verified", Version: "1.0.1", Steps: StepPlan("test")},
		}),
		mustFact(t, 2, FactCommitCreated, "DA", "2026-12-10T09:05:00Z", domain.Commit{No: "1.0.1"}),

		mustFact(t, 3, FactItemCreated, "BA", "2026-12-10T09:10:00Z", ItemCreated{
			Item: Item{ID: "US-03", Kind: "Story", PBC: "fee", St: "done", Run: "waiting", Version: "1.0.3", Steps: StepPlan("test")},
		}),
		mustFact(t, 4, FactItemCreated, "PA", "2026-12-10T09:11:00Z", ItemCreated{
			Item: Item{ID: "T-031", Parent: "US-03", Kind: "Task", PBC: "fee", St: "todo", Run: "idea"},
		}),
		mustFact(t, 5, FactCommitCreated, "DA", "2026-12-10T09:15:00Z", domain.Commit{No: "1.0.3"}),

		mustFact(t, 6, FactItemCreated, "BA", "2026-12-10T09:20:00Z", ItemCreated{
			Item: Item{ID: "US-08", Kind: "Story", PBC: "fee", St: "done", Run: "verified", Version: "1.0.6", Steps: StepPlan("test")},
		}),
		mustFact(t, 7, FactCommitCreated, "DA", "2026-12-10T09:25:00Z", domain.Commit{No: "1.0.6"}),

		mustFact(t, 8, FactItemCreated, "BA", "2026-12-10T09:30:00Z", ItemCreated{
			Item: Item{ID: "US-12", Kind: "Story", PBC: "fee", St: "done", Run: "verified", Version: "1.0.8", Steps: StepPlan("test")},
		}),
		mustFact(t, 9, FactCommitCreated, "DA", "2026-12-10T09:35:00Z", domain.Commit{No: "1.0.8"}),

		// 晚于 1.0.8 的后续提交 1.0.9 和 1.0.11 已落账，但在 1.0.8 打 v1.0.3 时绝不能被归档。
		mustFact(t, 10, FactItemCreated, "BA", "2026-12-10T10:00:00Z", ItemCreated{
			Item: Item{ID: "US-13", Kind: "Story", PBC: "fee", St: "done", Run: "verified", Version: "1.0.9", Steps: StepPlan("test")},
		}),
		mustFact(t, 11, FactCommitCreated, "DA", "2026-12-10T10:05:00Z", domain.Commit{No: "1.0.9"}),

		mustFact(t, 12, FactItemCreated, "BA", "2026-12-10T10:10:00Z", ItemCreated{
			Item: Item{ID: "US-19", Kind: "Story", PBC: "fee", St: "done", Run: "verified", Version: "1.0.11", Steps: StepPlan("test")},
		}),
		mustFact(t, 13, FactCommitCreated, "DA", "2026-12-10T10:15:00Z", domain.Commit{No: "1.0.11"}),

		mustFact(t, 14, FactTagCreated, "SA", tag3At, map[string]any{
			"commit": "1.0.8", "tag": "v1.0.3",
		}),
	}

	v1, err := Project("fee", baseFacts)
	if err != nil {
		t.Fatalf("Project after v1.0.3 failed: %v", err)
	}
	for _, id := range []string{"US-01", "US-03", "T-031", "US-08", "US-12"} {
		if got := v1.Items[id]; got == nil || got.Tag != "v1.0.3" || got.St != "done" || got.Run != "tagged" {
			t.Fatalf("%s 在 v1.0.3@1.0.8 后应归档为 v1.0.3，实际 %+v", id, got)
		}
	}
	for _, id := range []string{"US-13", "US-19"} {
		got := v1.Items[id]
		if got == nil || got.Tag != "" || got.Run != "verified" {
			t.Fatalf("晚于 1.0.8 的 %s 不应被 v1.0.3 归档，实际 %+v", id, got)
		}
	}

	// 随后在 1.0.11 打 v1.0.4：仅 US-13 与 US-19 归档为 v1.0.4，先前已打 v1.0.3 的项保持不变。
	withTag4 := append(append([]Fact(nil), baseFacts...),
		mustFact(t, 15, FactTagCreated, "SA", tag4At, map[string]any{
			"commit": "1.0.11", "tag": "v1.0.4",
		}),
	)
	v2, err := Project("fee", withTag4)
	if err != nil {
		t.Fatalf("Project after v1.0.4 failed: %v", err)
	}
	for _, id := range []string{"US-01", "US-03", "T-031", "US-08", "US-12"} {
		if got := v2.Items[id]; got == nil || got.Tag != "v1.0.3" || got.St != "done" || got.Run != "tagged" {
			t.Fatalf("%s 应保持 v1.0.3 不被 v1.0.4 覆盖，实际 %+v", id, got)
		}
	}
	for _, id := range []string{"US-13", "US-19"} {
		got := v2.Items[id]
		if got == nil || got.Tag != "v1.0.4" || got.St != "done" || got.Run != "tagged" {
			t.Fatalf("%s 在 v1.0.4@1.0.11 后应归档为 v1.0.4，实际 %+v", id, got)
		}
		if last := got.Steps[len(got.Steps)-1]; last.St != "done" || last.At != tag4At {
			t.Fatalf("%s tag 步时间未更新：%+v", id, last)
		}
	}
}

func TestTagRollupSkipsAbnormalAndIncompleteStories(t *testing.T) {
	facts := []Fact{
		mustFact(t, 1, FactCommitCreated, "DA", "2026-12-10T09:00:00Z", domain.Commit{No: "1.0.1"}),
		mustFact(t, 2, FactCommitCreated, "DA", "2026-12-10T09:10:00Z", domain.Commit{No: "1.0.2"}),
		mustFact(t, 3, FactCommitCreated, "DA", "2026-12-10T09:20:00Z", domain.Commit{No: "1.0.8"}),

		// 早于 1.0.8 的各种异常/未完成工作项，绝不能被误归档。
		mustFact(t, 4, FactItemCreated, "BA", "2026-12-10T09:01:00Z", ItemCreated{
			Item: Item{ID: "US-BLK", Kind: "Story", PBC: "fee", St: "doing", Run: "blocked", Blocked: "评审未过", Version: "1.0.1", Steps: StepPlan("test")},
		}),
		mustFact(t, 5, FactItemCreated, "PA", "2026-12-10T09:01:10Z", ItemCreated{
			Item: Item{ID: "T-BLK-1", Parent: "US-BLK", Kind: "Task", PBC: "fee", St: "todo", Run: "idea"},
		}),
		mustFact(t, 6, FactItemCreated, "BA", "2026-12-10T09:02:00Z", ItemCreated{
			Item: Item{ID: "US-FAIL", Kind: "Story", PBC: "fee", St: "done", Run: "failed", Failed: "单测失败", Version: "1.0.1", Steps: StepPlan("test")},
		}),
		mustFact(t, 7, FactItemCreated, "BA", "2026-12-10T09:03:00Z", ItemCreated{
			Item: Item{ID: "US-RUN", Kind: "Story", PBC: "fee", St: "doing", Run: "running", Version: "1.0.1", Steps: StepPlan("test")},
		}),
		mustFact(t, 8, FactItemCreated, "BA", "2026-12-10T09:04:00Z", ItemCreated{
			Item: Item{ID: "US-RWK", Kind: "Story", PBC: "fee", St: "doing", Run: "reworking", Version: "1.0.2", Steps: StepPlan("test")},
		}),
		mustFact(t, 9, FactItemCreated, "BA", "2026-12-10T09:05:00Z", ItemCreated{
			Item: Item{ID: "US-IDEA", Kind: "Story", PBC: "fee", St: "todo", Run: "idea", Version: "1.0.2", Steps: StepPlan("test")},
		}),
		mustFact(t, 10, FactItemCreated, "BA", "2026-12-10T09:06:00Z", ItemCreated{
			Item: Item{ID: "US-QUE", Kind: "Story", PBC: "fee", St: "todo", Run: "queued", Version: "1.0.2", Steps: StepPlan("test")},
		}),
		mustFact(t, 11, FactItemCreated, "BA", "2026-12-10T09:07:00Z", ItemCreated{
			Item: Item{ID: "US-PND", Kind: "Story", PBC: "fee", St: "todo", Run: "pending", Version: "1.0.2", Steps: StepPlan("test")},
		}),
		mustFact(t, 12, FactItemCreated, "BA", "2026-12-10T09:08:00Z", ItemCreated{
			Item: Item{ID: "US-TODO", Kind: "Story", PBC: "fee", St: "todo", Run: "", Version: "1.0.2", Steps: StepPlan("test")},
		}),

		// 即使精确等于 q.Commit，明显异常态（blocked / failed / reworking）也不得被归档。
		mustFact(t, 13, FactItemCreated, "BA", "2026-12-10T09:21:00Z", ItemCreated{
			Item: Item{ID: "US-EXACT-FAIL", Kind: "Story", PBC: "fee", St: "done", Run: "failed", Failed: "构建失败", Version: "1.0.8", Steps: StepPlan("test")},
		}),
		mustFact(t, 14, FactItemCreated, "BA", "2026-12-10T09:22:00Z", ItemCreated{
			Item: Item{ID: "US-EXACT-BLK", Kind: "Story", PBC: "fee", St: "doing", Run: "blocked", Blocked: "待确认", Version: "1.0.8", Steps: StepPlan("test")},
		}),

		// 对照组：run 为空但 st=done 的历史完成项应允许随 1.0.8 归档。
		mustFact(t, 15, FactItemCreated, "BA", "2026-12-10T09:09:00Z", ItemCreated{
			Item: Item{ID: "US-DONE-EMPTY-RUN", Kind: "Story", PBC: "fee", St: "done", Run: "", Version: "1.0.2", Steps: StepPlan("test")},
		}),

		mustFact(t, 16, FactTagCreated, "SA", "2026-12-10T10:00:00Z", map[string]any{
			"commit": "1.0.8", "tag": "v1.0.3",
		}),
	}

	v, err := Project("fee", facts)
	if err != nil {
		t.Fatalf("Project failed: %v", err)
	}

	cases := []struct {
		id     string
		wantSt string
		wantRn string
	}{
		{"US-BLK", "doing", "blocked"},
		{"T-BLK-1", "todo", "idea"},
		{"US-FAIL", "done", "failed"},
		{"US-RUN", "doing", "running"},
		{"US-RWK", "doing", "reworking"},
		{"US-IDEA", "todo", "idea"},
		{"US-QUE", "todo", "queued"},
		{"US-PND", "todo", "pending"},
		{"US-TODO", "todo", ""},
		{"US-EXACT-FAIL", "done", "failed"},
		{"US-EXACT-BLK", "doing", "blocked"},
	}
	for _, tc := range cases {
		it := v.Items[tc.id]
		if it == nil {
			t.Fatalf("missing item %s", tc.id)
		}
		if it.Tag != "" || it.St != tc.wantSt || it.Run != tc.wantRn {
			t.Fatalf("%s 不应被归档：期望 tag=\"\" st=%q run=%q，实际 tag=%q st=%q run=%q",
				tc.id, tc.wantSt, tc.wantRn, it.Tag, it.St, it.Run)
		}
	}

	okItem := v.Items["US-DONE-EMPTY-RUN"]
	if okItem == nil || okItem.Tag != "v1.0.3" || okItem.St != "done" || okItem.Run != "tagged" {
		t.Fatalf("run 为空且 st=done 的历史提交工作项应累积归档为 v1.0.3，实际 %+v", okItem)
	}
}

func TestTagRollupOutOfOrderReplaySubtasksAndIdempotency(t *testing.T) {
	const (
		tag3At = "2026-12-10T12:00:00Z"
		tag4At = "2026-12-10T14:00:00Z"
	)
	facts := []Fact{
		mustFact(t, 1, FactItemCreated, "BA", "2026-12-10T09:00:00Z", ItemCreated{
			Item: Item{ID: "US-01", Kind: "Story", PBC: "fee", St: "doing", Run: "running", Steps: StepPlan("test")},
		}),
		mustFact(t, 2, FactItemCreated, "PA", "2026-12-10T09:01:00Z", ItemCreated{
			Item: Item{ID: "T-011", Parent: "US-01", Kind: "Task", PBC: "fee", St: "todo", Run: "idea"},
		}),
		mustFact(t, 3, FactItemCreated, "PA", "2026-12-10T09:02:00Z", ItemCreated{
			Item: Item{ID: "T-012", Parent: "US-01", Kind: "Task", PBC: "fee", St: "done", Run: "tagged", Tag: "v1.0.0"},
		}),
		mustFact(t, 4, FactItemCreated, "BA", "2026-12-10T09:03:00Z", ItemCreated{
			Item: Item{ID: "US-13", Kind: "Story", PBC: "fee", St: "doing", Run: "running", Steps: StepPlan("test")},
		}),
		mustFact(t, 5, FactItemCreated, "BA", "2026-12-10T09:04:00Z", ItemCreated{
			Item: Item{ID: "US-20", Kind: "Story", PBC: "fee", St: "doing", Run: "running", Steps: StepPlan("test")},
		}),

		mustFact(t, 6, FactCommitCreated, "DA", "2026-12-10T09:10:00Z", domain.Commit{No: "1.0.1"}),
		mustFact(t, 7, FactCommitCreated, "DA", "2026-12-10T09:20:00Z", domain.Commit{No: "1.0.8"}),
		mustFact(t, 8, FactCommitCreated, "DA", "2026-12-10T09:30:00Z", domain.Commit{No: "1.0.9"}),
		mustFact(t, 9, FactCommitCreated, "DA", "2026-12-10T09:40:00Z", domain.Commit{No: "1.0.11"}),
		mustFact(t, 10, FactCommitCreated, "DA", "2026-12-10T09:50:00Z", domain.Commit{No: "1.0.12"}),

		// 两次 tag 先于 item.verified 写入账本（乱序边界）。
		mustFact(t, 11, FactTagCreated, "SA", tag3At, map[string]any{"commit": "1.0.8", "tag": "v1.0.3"}),
		mustFact(t, 12, FactTagCreated, "SA", tag4At, map[string]any{"commit": "1.0.11", "tag": "v1.0.4"}),

		// 晚到的 verified：US-01@1.0.1 应命中「最早覆盖 1.0.1」的 v1.0.3（而非 v1.0.4）；
		// US-13@1.0.9 命中 v1.0.4；US-20@1.0.12 晚于全部 tag，应继续待打 tag。
		mustFact(t, 13, FactItemVerified, "DA", "2026-12-10T14:05:00Z", map[string]any{"id": "US-01", "version": "1.0.1"}),
		mustFact(t, 14, FactItemVerified, "DA", "2026-12-10T14:06:00Z", map[string]any{"id": "US-13", "version": "1.0.9"}),
		mustFact(t, 15, FactItemVerified, "DA", "2026-12-10T14:07:00Z", map[string]any{"id": "US-20", "version": "1.0.12"}),
	}

	first, err := Project("fee", facts)
	if err != nil {
		t.Fatalf("Project first run failed: %v", err)
	}
	if us01 := first.Items["US-01"]; us01 == nil || us01.Tag != "v1.0.3" || us01.St != "done" || us01.Run != "tagged" {
		t.Fatalf("乱序重放 US-01@1.0.1 应匹配最早覆盖它的 v1.0.3，实际 %+v", us01)
	}
	if t011 := first.Items["T-011"]; t011 == nil || t011.Tag != "v1.0.3" || t011.St != "done" || t011.Run != "tagged" {
		t.Fatalf("未打 tag 子任务 T-011 应随 US-01 同步为 v1.0.3，实际 %+v", t011)
	}
	if t012 := first.Items["T-012"]; t012 == nil || t012.Tag != "v1.0.0" {
		t.Fatalf("已有旧 tag 的子任务 T-012 应保持 v1.0.0，实际 %+v", t012)
	}
	if us13 := first.Items["US-13"]; us13 == nil || us13.Tag != "v1.0.4" || us13.St != "done" || us13.Run != "tagged" {
		t.Fatalf("乱序重放 US-13@1.0.9 应匹配 v1.0.4，实际 %+v", us13)
	}
	if us20 := first.Items["US-20"]; us20 == nil || us20.Tag != "" || us20.Run != "verified" {
		t.Fatalf("晚于全部 tag 的 US-20@1.0.12 应保持未打 tag，实际 %+v", us20)
	}

	// 幂等重放验证：连续重放多次投影结果完全一致（不受 map 遍历顺序影响）。
	for i := 0; i < 10; i++ {
		again, err := Project("fee", facts)
		if err != nil {
			t.Fatalf("Project replay %d failed: %v", i, err)
		}
		if !reflect.DeepEqual(first.Items, again.Items) {
			t.Fatalf("第 %d 次重放投影与首次不一致：\nfirst=%+v\nagain=%+v", i, first.Items, again.Items)
		}
	}
}

func TestTagRollupFallsBackToExactMatchWhenTaggedCommitMissingFromHistory(t *testing.T) {
	facts := []Fact{
		mustFact(t, 1, FactItemCreated, "BA", "2026-12-10T09:00:00Z", ItemCreated{
			Item: Item{ID: "US-01", Kind: "Story", PBC: "fee", St: "done", Run: "verified", Version: "1.0.1", Steps: StepPlan("test")},
		}),
		mustFact(t, 2, FactItemCreated, "BA", "2026-12-10T09:01:00Z", ItemCreated{
			Item: Item{ID: "US-02", Kind: "Story", PBC: "fee", St: "done", Run: "verified", Version: "1.0.9", Steps: StepPlan("test")},
		}),
		mustFact(t, 3, FactCommitCreated, "DA", "2026-12-10T09:05:00Z", domain.Commit{No: "1.0.1"}),
		// 1.0.9 不在 v.Commits 中，应安全降级为仅精确匹配 1.0.9，不误归档 1.0.1。
		mustFact(t, 4, FactTagCreated, "SA", "2026-12-10T09:10:00Z", map[string]any{
			"commit": "1.0.9", "tag": "v1.0.9",
		}),
	}

	v, err := Project("fee", facts)
	if err != nil {
		t.Fatalf("Project failed: %v", err)
	}
	if us01 := v.Items["US-01"]; us01 == nil || us01.Tag != "" || us01.Run != "verified" {
		t.Fatalf("q.Commit 不在 v.Commits 时应安全降级，US-01@1.0.1 不应被误归档：%+v", us01)
	}
	if us02 := v.Items["US-02"]; us02 == nil || us02.Tag != "v1.0.9" || us02.St != "done" || us02.Run != "tagged" {
		t.Fatalf("精确匹配 q.Commit 的 US-02@1.0.9 仍应打上 v1.0.9：%+v", us02)
	}
}
