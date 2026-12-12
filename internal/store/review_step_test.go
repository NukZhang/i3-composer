package store

import (
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
)

func TestSevenStepNewRunningItemReviewTransition(t *testing.T) {
	const item = "US-20"
	var facts []Fact
	add := func(typ, actor, at string, payload any) {
		f := factOf(t, len(facts)+1, typ, payload)
		f.Actor = actor
		f.At = at
		f.Hash = hashFact(f)
		facts = append(facts, f)
	}

	add(FactItemCreated, "BA", "2026-12-11T10:00:00Z", Item{
		ID: item, Kind: "Story", Title: "新增支付对账明细", PBC: "pay", Run: "idea", St: "todo",
	})
	add(FactItemRunStarted, "DA", "2026-12-11T10:01:00Z", map[string]any{"id": item})
	add(FactCommitCreated, "i3-pipeline", "2026-12-11T10:02:00Z", CommitCreated{
		Commit: domain.Commit{No: "1.0.1"},
	})
	for i, key := range []string{"artifacts", "converge", "commit", "test"} {
		add(FactItemStepDone, "i3-pipeline", "2026-12-11T10:03:00Z", map[string]any{
			"id": item, "step": i, "k": key, "at": "12-11 10:03",
		})
	}

	// test（第 4/7 步，下标 3）完成后、SpecReview 落账前，应立即推进至第 5/7 步 review(doing)，build 保持 todo。
	v, err := Project("pay", facts)
	if err != nil {
		t.Fatal(err)
	}
	it := v.Items[item]
	if it == nil || len(it.Steps) != 7 {
		t.Fatalf("应投影为 7 步执行链路：%+v", it)
	}
	if it.Run != "running" || it.Step != 4 {
		t.Fatalf("test 后应处于 running 且停在第 5/7 步(step=4)，实际 run=%s step=%d", it.Run, it.Step)
	}
	if it.Steps[4].K != "review" || it.Steps[4].St != "doing" {
		t.Fatalf("test 后 review 步应为 doing，实际 %+v", it.Steps[4])
	}
	if it.Steps[5].K != "build" || it.Steps[5].St != "todo" {
		t.Fatalf("review 进行中 build 步应保持 todo，实际 %+v", it.Steps[5])
	}
	if it.Steps[6].K != "tag" || it.Steps[6].St != "todo" {
		t.Fatalf("review 进行中 tag 步应保持 todo，实际 %+v", it.Steps[6])
	}

	// SpecReview 评审通过并写回 review 步完成事实 → 推进至第 6/7 步 build(doing)。
	add(FactItemNote, "ai:deepseek", "2026-12-11T10:04:00Z", ItemNote{
		ID: item, Kind: "ai", Action: "ai_review", Stage: "review",
		Text: "## 1. 评审结论\n结论：通过（可进入构建产物与 AT 验收打 tag）。",
	})
	add(FactItemStepDone, "i3-pipeline", "2026-12-11T10:04:05Z", map[string]any{
		"id": item, "step": 4, "k": "review", "st": "done", "at": "12-11 10:04",
	})

	v2, err := Project("pay", facts)
	if err != nil {
		t.Fatal(err)
	}
	it2 := v2.Items[item]
	if it2.Step != 5 || it2.Steps[4].St != "done" || it2.Steps[4].At != "12-11 10:04" {
		t.Fatalf("评审通过后应推进到 step=5 且 review=done，实际 step=%d review=%+v", it2.Step, it2.Steps[4])
	}
	if it2.Steps[5].K != "build" || it2.Steps[5].St != "doing" {
		t.Fatalf("评审通过后 build 步应进入 doing，实际 %+v", it2.Steps[5])
	}
	if it2.Steps[6].St != "todo" {
		t.Fatalf("未构建前 tag 步应保持 todo，实际 %+v", it2.Steps[6])
	}

	// Build 完成 → 推进至第 7/7 步 tag(todo)，收口 waiting + verified + 打 tag → 全部 done。
	add(FactItemStepDone, "i3-pipeline", "2026-12-11T10:04:30Z", map[string]any{
		"id": item, "step": 5, "k": "build", "at": "12-11 10:04",
	})
	add(FactItemWaiting, "i3-pipeline", "2026-12-11T10:04:35Z", map[string]any{"id": item})
	add(FactItemVerified, "i3-pipeline", "2026-12-11T10:04:36Z", map[string]any{"id": item, "version": "1.0.1"})

	vWait, err := Project("pay", facts)
	if err != nil {
		t.Fatal(err)
	}
	itWait := vWait.Items[item]
	if itWait.Run != "verified" || itWait.Step != 6 || itWait.Steps[4].St != "done" || itWait.Steps[5].St != "done" || itWait.Steps[6].St != "todo" {
		t.Fatalf("构建完成后应处于 verified(step=6) 且 review/build=done, tag=todo，实际 run=%s step=%d steps=%+v", itWait.Run, itWait.Step, itWait.Steps)
	}

	add(FactTagCreated, "SA", "2026-12-11T10:05:00Z", map[string]any{"tag": "v1.0.1", "commit": "1.0.1"})

	v3, err := Project("pay", facts)
	if err != nil {
		t.Fatal(err)
	}
	it3 := v3.Items[item]
	if it3.Run != "tagged" || it3.Tag != "v1.0.1" || it3.Steps[4].St != "done" || it3.Steps[5].St != "done" || it3.Steps[6].St != "done" {
		t.Fatalf("打 tag 后 review/build/tag 均应 done 且 run=tagged，实际 run=%s tag=%s steps=%+v", it3.Run, it3.Tag, it3.Steps)
	}
}

func TestSevenStepReviewRejectFailFastProjection(t *testing.T) {
	const item = "US-21"
	var facts []Fact
	add := func(typ, actor, at string, payload any) {
		f := factOf(t, len(facts)+1, typ, payload)
		f.Actor = actor
		f.At = at
		f.Hash = hashFact(f)
		facts = append(facts, f)
	}

	add(FactItemCreated, "BA", "2026-12-11T11:00:00Z", Item{
		ID: item, Kind: "Story", Title: "评审拦截跳过构建验证", PBC: "pay", Run: "idea", St: "todo",
	})
	add(FactItemRunStarted, "DA", "2026-12-11T11:01:00Z", map[string]any{"id": item})
	add(FactCommitCreated, "i3-pipeline", "2026-12-11T11:02:00Z", CommitCreated{
		Commit: domain.Commit{No: "1.0.1"},
	})
	for i, key := range []string{"artifacts", "converge", "commit", "test"} {
		add(FactItemStepDone, "i3-pipeline", "2026-12-11T11:03:00Z", map[string]any{
			"id": item, "step": i, "k": key, "at": "12-11 11:03",
		})
	}
	add(FactItemNote, "ai:deepseek", "2026-12-11T11:04:00Z", ItemNote{
		ID: item, Kind: "ai", Action: "ai_review", Stage: "review",
		Text: "## 1. 评审结论\n结论：需修改。缺少幂等校验。\n<!-- i3-review-json {\"verdict\":\"changes_requested\",\"summary\":\"缺少幂等校验\"} -->",
	})
	add(FactItemStepDone, "i3-pipeline", "2026-12-11T11:04:01Z", map[string]any{
		"id": item, "step": 4, "k": "review", "st": "blocked", "at": "12-11 11:04",
	})
	add(FactItemBlocked, "ai-reviewer", "2026-12-11T11:04:02Z", map[string]any{
		"id": item, "reason": "AI 代码评审未通过（需修改），已拦截构建产物：缺少幂等校验", "by": "ai-reviewer",
	})

	v, err := Project("pay", facts)
	if err != nil {
		t.Fatal(err)
	}
	it := v.Items[item]
	if it == nil || len(it.Steps) != 7 {
		t.Fatalf("应投影为 7 步链路：%+v", it)
	}
	if it.Run != "blocked" || it.Step != 4 {
		t.Fatalf("评审拦截时应处于 blocked 且停在第 5/7 步(step=4)，实际 run=%s step=%d", it.Run, it.Step)
	}
	if it.Steps[3].K != "test" || it.Steps[3].St != "done" {
		t.Fatalf("test 步应为 done，实际 %+v", it.Steps[3])
	}
	if it.Steps[4].K != "review" || it.Steps[4].St != "blocked" {
		t.Fatalf("review 步应为 blocked，实际 %+v", it.Steps[4])
	}
	if it.Steps[5].K != "build" || it.Steps[5].St != "todo" {
		t.Fatalf("评审拦截后 build 步必须保持 todo（未执行），实际 %+v", it.Steps[5])
	}
	if it.Steps[6].K != "tag" || it.Steps[6].St != "todo" {
		t.Fatalf("评审拦截后 tag 步必须保持 todo，实际 %+v", it.Steps[6])
	}
}

func TestLegacySixStepCompatibilityProjection(t *testing.T) {
	legacySixSteps := func() []Step {
		return []Step{
			{K: "artifacts", N: "生成制品", St: "todo"},
			{K: "converge", N: "收敛过期", St: "todo"},
			{K: "commit", N: "原子提交", St: "todo"},
			{K: "test", N: "测试", St: "todo"},
			{K: "build", N: "构建产物", St: "todo"},
			{K: "tag", N: "打 tag 进池", St: "todo", Human: true},
		}
	}

	t.Run("历史已打tag且有pass评审报告", func(t *testing.T) {
		var facts []Fact
		add := func(typ, actor, at string, payload any) {
			f := factOf(t, len(facts)+1, typ, payload)
			f.Actor, f.At = actor, at
			f.Hash = hashFact(f)
			facts = append(facts, f)
		}
		add(FactItemCreated, "BA", "2026-12-09T09:00:00Z", Item{
			ID: "US-11", Kind: "Story", Title: "历史项有通过评审", PBC: "hist", Run: "idea", Steps: legacySixSteps(),
		})
		add(FactItemRunStarted, "DA", "2026-12-09T09:01:00Z", map[string]any{"id": "US-11"})
		add(FactCommitCreated, "i3-pipeline", "2026-12-09T09:02:00Z", CommitCreated{Commit: domain.Commit{No: "1.0.1"}})
		for s := 0; s < 5; s++ {
			add(FactItemStepDone, "i3-pipeline", "2026-12-09T09:03:00Z", map[string]any{"id": "US-11", "step": s, "at": "12-09 09:03"})
		}
		add(FactItemNote, "ai:model", "2026-12-09T09:04:00Z", ItemNote{
			ID: "US-11", Kind: "ai", Action: "ai_review", Stage: "review",
			Text: "## 1. 评审结论\n结论：通过。",
		})
		add(FactItemVerified, "i3-pipeline", "2026-12-09T09:05:00Z", map[string]any{"id": "US-11", "version": "1.0.1"})
		add(FactTagCreated, "SA", "2026-12-09T09:06:00Z", map[string]any{"tag": "v1.0.1", "commit": "1.0.1"})

		v, err := Project("hist", facts)
		if err != nil {
			t.Fatal(err)
		}
		it := v.Items["US-11"]
		if len(it.Steps) != 7 || it.Run != "tagged" || it.Tag != "v1.0.1" || it.Step != 6 {
			t.Fatalf("历史已打 tag 项不能错位或变未完成：run=%s tag=%s step=%d len=%d", it.Run, it.Tag, it.Step, len(it.Steps))
		}
		if it.Steps[3].K != "test" || it.Steps[3].St != "done" {
			t.Fatalf("test 步应为 done，实际 %+v", it.Steps[3])
		}
		if it.Steps[4].K != "review" || it.Steps[4].St != "done" || it.Steps[4].At != "2026-12-09T09:04:00Z" {
			t.Fatalf("有 pass 报告时 review 步应推导为 done 含实际时间，实际 %+v", it.Steps[4])
		}
		if it.Steps[5].K != "build" || it.Steps[5].St != "done" || it.Steps[5].At != "12-09 09:03" {
			t.Fatalf("历史无键 step=4 应准确映射到 build=done，实际 %+v", it.Steps[5])
		}
		if it.Steps[6].K != "tag" || it.Steps[6].St != "done" || it.Steps[6].At != "2026-12-09T09:06:00Z" {
			t.Fatalf("tag 步应保持 done 含打 tag 时间，实际 %+v", it.Steps[6])
		}
	})

	t.Run("历史已打tag且无review报告", func(t *testing.T) {
		var facts []Fact
		add := func(typ, actor, at string, payload any) {
			f := factOf(t, len(facts)+1, typ, payload)
			f.Actor, f.At = actor, at
			f.Hash = hashFact(f)
			facts = append(facts, f)
		}
		add(FactItemCreated, "BA", "2026-12-09T10:00:00Z", Item{
			ID: "US-02", Kind: "Story", Title: "历史项无评审", PBC: "hist", Run: "idea", Steps: legacySixSteps(),
		})
		add(FactItemRunStarted, "DA", "2026-12-09T10:01:00Z", map[string]any{"id": "US-02"})
		add(FactCommitCreated, "i3-pipeline", "2026-12-09T10:02:00Z", CommitCreated{Commit: domain.Commit{No: "1.0.2"}})
		for s := 0; s < 5; s++ {
			add(FactItemStepDone, "i3-pipeline", "2026-12-09T10:03:00Z", map[string]any{"id": "US-02", "step": s, "at": "12-09 10:03"})
		}
		add(FactItemVerified, "i3-pipeline", "2026-12-09T10:04:00Z", map[string]any{"id": "US-02", "version": "1.0.2"})
		add(FactTagCreated, "SA", "2026-12-09T10:05:00Z", map[string]any{"tag": "v1.0.2", "commit": "1.0.2"})

		v, err := Project("hist", facts)
		if err != nil {
			t.Fatal(err)
		}
		it := v.Items["US-02"]
		if len(it.Steps) != 7 || it.Run != "tagged" || it.Tag != "v1.0.2" || it.Step != 6 {
			t.Fatalf("历史无评审已打 tag 项不能错位：run=%s tag=%s step=%d len=%d", it.Run, it.Tag, it.Step, len(it.Steps))
		}
		if it.Steps[4].K != "review" || it.Steps[4].St != "skipped" {
			t.Fatalf("无 review 报告的历史已打 tag 项 review 步应为 skipped，实际 %+v", it.Steps[4])
		}
		if it.Steps[5].K != "build" || it.Steps[5].St != "done" {
			t.Fatalf("build 步应保持 done，实际 %+v", it.Steps[5])
		}
		if it.Steps[6].K != "tag" || it.Steps[6].St != "done" {
			t.Fatalf("tag 步应保持 done，实际 %+v", it.Steps[6])
		}
	})

	t.Run("历史已构建待打tag且无review报告(US-01)", func(t *testing.T) {
		var facts []Fact
		add := func(typ, actor, at string, payload any) {
			f := factOf(t, len(facts)+1, typ, payload)
			f.Actor, f.At = actor, at
			f.Hash = hashFact(f)
			facts = append(facts, f)
		}
		add(FactItemCreated, "BA", "2026-12-09T10:30:00Z", Item{
			ID: "US-01", Kind: "Story", Title: "无评审已构建历史项", PBC: "hist", Run: "idea", Steps: legacySixSteps(),
		})
		add(FactItemRunStarted, "DA", "2026-12-09T10:31:00Z", map[string]any{"id": "US-01"})
		for s := 0; s < 5; s++ {
			add(FactItemStepDone, "i3-pipeline", "2026-12-09T10:33:00Z", map[string]any{"id": "US-01", "step": s, "at": "12-09 10:33"})
		}
		add(FactItemWaiting, "i3-pipeline", "2026-12-09T10:34:00Z", map[string]any{"id": "US-01"})

		v, err := Project("hist", facts)
		if err != nil {
			t.Fatal(err)
		}
		it := v.Items["US-01"]
		if len(it.Steps) != 7 || it.Run != "waiting" || it.Step != 6 {
			t.Fatalf("历史已构建项应停在 waiting(step=6)：run=%s step=%d len=%d", it.Run, it.Step, len(it.Steps))
		}
		if it.Steps[3].St != "done" || it.Steps[4].K != "review" || it.Steps[4].St != "skipped" || it.Steps[5].K != "build" || it.Steps[5].St != "done" || it.Steps[6].K != "tag" || it.Steps[6].St != "todo" {
			t.Fatalf("应投影为 test:done → review:skipped → build:done → tag:todo，实际 %+v", it.Steps)
		}
	})

	t.Run("历史项评审打回changes_requested", func(t *testing.T) {
		var facts []Fact
		add := func(typ, actor, at string, payload any) {
			f := factOf(t, len(facts)+1, typ, payload)
			f.Actor, f.At = actor, at
			f.Hash = hashFact(f)
			facts = append(facts, f)
		}
		add(FactItemCreated, "BA", "2026-12-09T11:00:00Z", Item{
			ID: "US-03", Kind: "Story", Title: "历史项评审需修改", PBC: "hist", Run: "idea", Steps: legacySixSteps(),
		})
		add(FactItemRunStarted, "DA", "2026-12-09T11:01:00Z", map[string]any{"id": "US-03"})
		for s := 0; s < 5; s++ {
			add(FactItemStepDone, "i3-pipeline", "2026-12-09T11:03:00Z", map[string]any{"id": "US-03", "step": s, "at": "12-09 11:03"})
		}
		add(FactItemWaiting, "i3-pipeline", "2026-12-09T11:04:00Z", map[string]any{"id": "US-03"})
		add(FactItemNote, "ai:model", "2026-12-09T11:05:00Z", ItemNote{
			ID: "US-03", Kind: "ai", Action: "ai_review", Stage: "review",
			Text: "## 1. 评审结论\n结论：需修改。缺少幂等性校验。",
		})

		v, err := Project("hist", facts)
		if err != nil {
			t.Fatal(err)
		}
		it := v.Items["US-03"]
		if len(it.Steps) != 7 || it.Run != "waiting" || it.Step != 6 {
			t.Fatalf("waiting 项应保持 step=6 指向 tag：run=%s step=%d len=%d", it.Run, it.Step, len(it.Steps))
		}
		if it.Steps[4].K != "review" || it.Steps[4].St != "blocked" || it.Steps[4].At != "2026-12-09T11:05:00Z" {
			t.Fatalf("评审结论为 changes_requested 时 review 步应为 blocked，实际 %+v", it.Steps[4])
		}
		if it.Steps[5].K != "build" || it.Steps[5].St != "done" {
			t.Fatalf("历史已构建项 build 步应保持 done，实际 %+v", it.Steps[5])
		}
		if it.Steps[6].K != "tag" || it.Steps[6].St != "todo" {
			t.Fatalf("未打 tag 时 tag 步应保持 todo，实际 %+v", it.Steps[6])
		}
	})
}

func TestLegacyOldSevenStepBuildBeforeReviewCompatibilityProjection(t *testing.T) {
	// 上一版 7 步模板（#IL289Z）：build=4, review=5, tag=6。
	oldSevenSteps := func() []Step {
		return []Step{
			{K: "artifacts", N: "生成制品", St: "todo"},
			{K: "converge", N: "收敛过期", St: "todo"},
			{K: "commit", N: "原子提交", St: "todo"},
			{K: "test", N: "测试", St: "todo"},
			{K: "build", N: "构建产物", St: "todo"},
			{K: "review", N: "AI 代码评审", St: "todo"},
			{K: "tag", N: "打 tag 进池", St: "todo", Human: true},
		}
	}

	t.Run("旧7步已打tag且有k=review(step=5)与无键build(step=4)", func(t *testing.T) {
		var facts []Fact
		add := func(typ, actor, at string, payload any) {
			f := factOf(t, len(facts)+1, typ, payload)
			f.Actor, f.At = actor, at
			f.Hash = hashFact(f)
			facts = append(facts, f)
		}
		add(FactItemCreated, "BA", "2026-12-10T09:00:00Z", Item{
			ID: "US-09", Kind: "Story", Title: "旧7步已打tag含评审", PBC: "hist7", Run: "idea", Steps: oldSevenSteps(),
		})
		add(FactItemRunStarted, "DA", "2026-12-10T09:01:00Z", map[string]any{"id": "US-09"})
		add(FactCommitCreated, "i3-pipeline", "2026-12-10T09:02:00Z", CommitCreated{Commit: domain.Commit{No: "1.0.9"}})
		for s := 0; s < 5; s++ {
			add(FactItemStepDone, "i3-pipeline", "2026-12-10T09:03:00Z", map[string]any{"id": "US-09", "step": s, "at": "12-10 09:03"})
		}
		add(FactItemNote, "ai:deepseek", "2026-12-10T09:04:00Z", ItemNote{
			ID: "US-09", Kind: "ai", Action: "ai_review", Stage: "review",
			Text: "## 1. 评审结论\n结论：通过。",
		})
		add(FactItemStepDone, "i3-pipeline", "2026-12-10T09:04:05Z", map[string]any{
			"id": "US-09", "step": 5, "k": "review", "st": "done", "at": "12-10 09:04",
		})
		add(FactItemWaiting, "i3-pipeline", "2026-12-10T09:04:10Z", map[string]any{"id": "US-09"})
		add(FactItemVerified, "i3-pipeline", "2026-12-10T09:04:11Z", map[string]any{"id": "US-09", "version": "1.0.9"})
		add(FactTagCreated, "SA", "2026-12-10T09:05:00Z", map[string]any{"tag": "v1.0.9", "commit": "1.0.9"})

		v, err := Project("hist7", facts)
		if err != nil {
			t.Fatal(err)
		}
		it := v.Items["US-09"]
		if len(it.Steps) != 7 || it.Run != "tagged" || it.Tag != "v1.0.9" || it.Step != 6 {
			t.Fatalf("旧 7 步已打 tag 项不能错位：run=%s tag=%s step=%d len=%d", it.Run, it.Tag, it.Step, len(it.Steps))
		}
		if it.Steps[3].K != "test" || it.Steps[3].St != "done" ||
			it.Steps[4].K != "review" || it.Steps[4].St != "done" || it.Steps[4].At != "12-10 09:04" ||
			it.Steps[5].K != "build" || it.Steps[5].St != "done" || it.Steps[5].At != "12-10 09:03" ||
			it.Steps[6].K != "tag" || it.Steps[6].St != "done" {
			t.Fatalf("旧 7 步账本应平滑映射为 test:done → review:done → build:done → tag:done，实际 %+v", it.Steps)
		}
	})

	t.Run("旧7步已构建无review待打tag", func(t *testing.T) {
		var facts []Fact
		add := func(typ, actor, at string, payload any) {
			f := factOf(t, len(facts)+1, typ, payload)
			f.Actor, f.At = actor, at
			f.Hash = hashFact(f)
			facts = append(facts, f)
		}
		add(FactItemCreated, "BA", "2026-12-10T10:00:00Z", Item{
			ID: "US-10", Kind: "Story", Title: "旧7步无评审待打tag", PBC: "hist7", Run: "idea", Steps: oldSevenSteps(),
		})
		add(FactItemRunStarted, "DA", "2026-12-10T10:01:00Z", map[string]any{"id": "US-10"})
		for s := 0; s < 5; s++ {
			add(FactItemStepDone, "i3-pipeline", "2026-12-10T10:03:00Z", map[string]any{"id": "US-10", "step": s, "at": "12-10 10:03"})
		}
		add(FactItemWaiting, "i3-pipeline", "2026-12-10T10:04:00Z", map[string]any{"id": "US-10"})

		v, err := Project("hist7", facts)
		if err != nil {
			t.Fatal(err)
		}
		it := v.Items["US-10"]
		if it.Run != "waiting" || it.Step != 6 ||
			it.Steps[3].St != "done" ||
			it.Steps[4].K != "review" || it.Steps[4].St != "skipped" ||
			it.Steps[5].K != "build" || it.Steps[5].St != "done" ||
			it.Steps[6].K != "tag" || it.Steps[6].St != "todo" {
			t.Fatalf("旧 7 步无评审已构建项应映射为 test:done → review:skipped → build:done → tag:todo，实际 run=%s step=%d steps=%+v", it.Run, it.Step, it.Steps)
		}
	})
}

func TestLegacyArtifactsStepNameCompatibilityProjection(t *testing.T) {
	// 1. 新建工作项的 StepPlan 应保留内部键 k="artifacts"，展示文案统一为「生成源码」。
	plan := StepPlan("dev")
	if len(plan) != 7 || plan[0].K != "artifacts" || plan[0].N != "生成源码" || plan[0].D != "按变更更新业务源码与配套工程文档" {
		t.Fatalf("StepPlan 第 1 步不符合预期：%+v", plan)
	}

	// 2. 历史 Redis 账本中 item.created 写入了旧文案 steps[0].n="生成制品" 与旧副标题，
	//    投影重放时应自动映射为「生成源码」与新副标题，且保持 k="artifacts" 与步骤完成状态/时间不变。
	var facts []Fact
	add := func(typ, actor, at string, payload any) {
		f := factOf(t, len(facts)+1, typ, payload)
		f.Actor, f.At = actor, at
		f.Hash = hashFact(f)
		facts = append(facts, f)
	}

	add(FactItemCreated, "BA", "2026-12-09T08:00:00Z", Item{
		ID: "US-01", Kind: "Story", Title: "历史旧账本步骤 1 文案兼容", PBC: "legacy-art", Run: "idea", St: "todo",
		Steps: []Step{
			{K: "artifacts", N: "生成制品", D: "X 团队按变更类型产出 PRD / 原型 / AD / AT / Backlog", St: "todo"},
			{K: "converge", N: "收敛过期", St: "todo"},
			{K: "commit", N: "原子提交", St: "todo"},
			{K: "test", N: "测试", St: "todo"},
			{K: "build", N: "构建产物", St: "todo"},
			{K: "tag", N: "打 tag 进池", St: "todo", Human: true},
		},
	})
	add(FactItemRunStarted, "DA", "2026-12-09T08:01:00Z", map[string]any{"id": "US-01"})
	add(FactItemStepDone, "i3-pipeline", "2026-12-09T08:02:00Z", map[string]any{
		"id": "US-01", "step": 0, "k": "artifacts", "at": "12-09 08:02",
	})

	v, err := Project("legacy-art", facts)
	if err != nil {
		t.Fatal(err)
	}
	it := v.Items["US-01"]
	if it == nil || len(it.Steps) != 7 {
		t.Fatalf("应投影为 7 步链路：%+v", it)
	}
	s0 := it.Steps[0]
	if s0.K != "artifacts" || s0.N != "生成源码" || s0.D != "按变更更新业务源码与配套工程文档" || s0.St != "done" || s0.At != "12-09 08:02" {
		t.Fatalf("历史旧账本第 1 步应平滑映射为生成源码且保持 k=artifacts 与完成状态：%+v", s0)
	}
}
