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
	for step := 0; step < 5; step++ {
		add(FactItemStepDone, "i3-pipeline", "2026-12-11T10:03:00Z", map[string]any{
			"id": item, "step": step, "at": "12-11 10:03",
		})
	}

	// build（第 5/7 步，下标 4）完成后、SpecReview 落账前，应立即推进至第 6/7 步 review(doing)，不提前跳到打 tag。
	v, err := Project("pay", facts)
	if err != nil {
		t.Fatal(err)
	}
	it := v.Items[item]
	if it == nil || len(it.Steps) != 7 {
		t.Fatalf("应投影为 7 步执行链路：%+v", it)
	}
	if it.Run != "running" || it.Step != 5 {
		t.Fatalf("build 后应处于 running 且停在第 6/7 步(step=5)，实际 run=%s step=%d", it.Run, it.Step)
	}
	if it.Steps[5].K != "review" || it.Steps[5].St != "doing" {
		t.Fatalf("build 后 review 步应为 doing，实际 %+v", it.Steps[5])
	}
	if it.Steps[6].K != "tag" || it.Steps[6].St != "todo" {
		t.Fatalf("review 进行中 tag 步应保持 todo，实际 %+v", it.Steps[6])
	}

	// SpecReview 评审通过并写回 review 步完成事实 → 推进至第 7/7 步 tag。
	add(FactItemNote, "ai:deepseek", "2026-12-11T10:04:00Z", ItemNote{
		ID: item, Kind: "ai", Action: "ai_review", Stage: "review",
		Text: "## 1. 评审结论\n结论：通过（可进入 AT 验收打 tag）。",
	})
	add(FactItemStepDone, "i3-pipeline", "2026-12-11T10:04:05Z", map[string]any{
		"id": item, "step": 5, "k": "review", "st": "done", "at": "12-11 10:04",
	})

	v2, err := Project("pay", facts)
	if err != nil {
		t.Fatal(err)
	}
	it2 := v2.Items[item]
	if it2.Step != 6 || it2.Steps[5].St != "done" || it2.Steps[5].At != "12-11 10:04" {
		t.Fatalf("评审通过后应推进到 step=6 且 review=done，实际 step=%d review=%+v", it2.Step, it2.Steps[5])
	}
	if it2.Steps[6].St != "todo" {
		t.Fatalf("未打 tag 前 tag 步应保持 todo，实际 %+v", it2.Steps[6])
	}

	// 收口 + 打 tag
	add(FactItemWaiting, "i3-pipeline", "2026-12-11T10:04:10Z", map[string]any{"id": item})
	add(FactItemVerified, "i3-pipeline", "2026-12-11T10:04:11Z", map[string]any{"id": item, "version": "1.0.1"})
	add(FactTagCreated, "SA", "2026-12-11T10:05:00Z", map[string]any{"tag": "v1.0.1", "commit": "1.0.1"})

	v3, err := Project("pay", facts)
	if err != nil {
		t.Fatal(err)
	}
	it3 := v3.Items[item]
	if it3.Run != "tagged" || it3.Tag != "v1.0.1" || it3.Steps[5].St != "done" || it3.Steps[6].St != "done" {
		t.Fatalf("打 tag 后 review 与 tag 均应 done 且 run=tagged，实际 run=%s tag=%s steps=%+v", it3.Run, it3.Tag, it3.Steps)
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
			ID: "US-01", Kind: "Story", Title: "历史项有通过评审", PBC: "hist", Run: "idea", Steps: legacySixSteps(),
		})
		add(FactItemRunStarted, "DA", "2026-12-09T09:01:00Z", map[string]any{"id": "US-01"})
		add(FactCommitCreated, "i3-pipeline", "2026-12-09T09:02:00Z", CommitCreated{Commit: domain.Commit{No: "1.0.1"}})
		for s := 0; s < 5; s++ {
			add(FactItemStepDone, "i3-pipeline", "2026-12-09T09:03:00Z", map[string]any{"id": "US-01", "step": s, "at": "12-09 09:03"})
		}
		add(FactItemNote, "ai:model", "2026-12-09T09:04:00Z", ItemNote{
			ID: "US-01", Kind: "ai", Action: "ai_review", Stage: "review",
			Text: "## 1. 评审结论\n结论：通过。",
		})
		add(FactItemVerified, "i3-pipeline", "2026-12-09T09:05:00Z", map[string]any{"id": "US-01", "version": "1.0.1"})
		add(FactTagCreated, "SA", "2026-12-09T09:06:00Z", map[string]any{"tag": "v1.0.1", "commit": "1.0.1"})

		v, err := Project("hist", facts)
		if err != nil {
			t.Fatal(err)
		}
		it := v.Items["US-01"]
		if len(it.Steps) != 7 || it.Run != "tagged" || it.Tag != "v1.0.1" || it.Step != 6 {
			t.Fatalf("历史已打 tag 项不能错位或变未完成：run=%s tag=%s step=%d len=%d", it.Run, it.Tag, it.Step, len(it.Steps))
		}
		if it.Steps[5].K != "review" || it.Steps[5].St != "done" || it.Steps[5].At != "2026-12-09T09:04:00Z" {
			t.Fatalf("有 pass 报告时 review 步应推导为 done 含实际时间，实际 %+v", it.Steps[5])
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
		if it.Steps[5].K != "review" || it.Steps[5].St != "skipped" {
			t.Fatalf("无 review 报告的历史已打 tag 项 review 步应为 skipped，实际 %+v", it.Steps[5])
		}
		if it.Steps[6].K != "tag" || it.Steps[6].St != "done" {
			t.Fatalf("tag 步应保持 done，实际 %+v", it.Steps[6])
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
		if it.Steps[5].K != "review" || it.Steps[5].St != "blocked" || it.Steps[5].At != "2026-12-09T11:05:00Z" {
			t.Fatalf("评审结论为 changes_requested 时 review 步应为 blocked，实际 %+v", it.Steps[5])
		}
		if it.Steps[6].K != "tag" || it.Steps[6].St != "todo" {
			t.Fatalf("未打 tag 时 tag 步应保持 todo，实际 %+v", it.Steps[6])
		}
	})
}
