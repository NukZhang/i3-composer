package domain

import "testing"

// 本组用例只核对「改善」这一条判据本身：它是放量闸与对照页共用的唯一真相，
// 所以边界必须写死在这里，而不是散在接口层。
func TestCompareShadowRequiresImprovementWithoutRegression(t *testing.T) {
	baseline := ShadowMetrics{FirstPassPassed: 5, FirstPassTotal: 10, Rework: 4, Unknown: 3, Interventions: 2,
		DurationCount: 10, DurationAverageMS: 2000}
	for _, tt := range []struct {
		name      string
		candidate ShadowMetrics
		want      string
	}{
		{"通过率提升 20 个百分点且其余不变", ShadowMetrics{FirstPassPassed: 7, FirstPassTotal: 10,
			Rework: 4, Unknown: 3, Interventions: 2, DurationCount: 10, DurationAverageMS: 2000}, ShadowImproved},
		{"返工下降一半且其余不变", ShadowMetrics{FirstPassPassed: 5, FirstPassTotal: 10,
			Rework: 2, Unknown: 3, Interventions: 2, DurationCount: 10, DurationAverageMS: 2000}, ShadowImproved},
		{"Unknown 下降且其余不变", ShadowMetrics{FirstPassPassed: 5, FirstPassTotal: 10,
			Rework: 4, Unknown: 1, Interventions: 2, DurationCount: 10, DurationAverageMS: 2000}, ShadowImproved},
		{"人工干预减半且其余不变", ShadowMetrics{FirstPassPassed: 5, FirstPassTotal: 10,
			Rework: 4, Unknown: 3, Interventions: 1, DurationCount: 10, DurationAverageMS: 2000}, ShadowImproved},
		{"耗时下降 10% 以上且其余不变", ShadowMetrics{FirstPassPassed: 5, FirstPassTotal: 10,
			Rework: 4, Unknown: 3, Interventions: 2, DurationCount: 10, DurationAverageMS: 1500}, ShadowImproved},
		// 改善与劣化同时出现：不放量。权重没有客观依据，不能拿一项的好掩盖另一项的坏。
		{"通过率提升但耗时变差", ShadowMetrics{FirstPassPassed: 8, FirstPassTotal: 10,
			Rework: 4, Unknown: 3, Interventions: 2, DurationCount: 10, DurationAverageMS: 2600}, ShadowNotImproved},
		// 完全没变：不是改善。
		{"五项指标完全一致", ShadowMetrics{FirstPassPassed: 5, FirstPassTotal: 10, Rework: 4,
			Unknown: 3, Interventions: 2, DurationCount: 10, DurationAverageMS: 2000}, ShadowNotImproved},
	} {
		verdict := CompareShadow(baseline, tt.candidate)
		if verdict.Verdict != tt.want {
			t.Fatalf("%s：预期 %s，实际 %s（%v）", tt.name, tt.want, verdict.Verdict, verdict.Reasons)
		}
	}
	// 通过率提升 5 个百分点：显著改善的阈值是 10 个点，5 个点不算。
	hundred := ShadowMetrics{FirstPassPassed: 50, FirstPassTotal: 100, Rework: 4, Unknown: 3, Interventions: 2,
		DurationCount: 10, DurationAverageMS: 2000}
	fivePoints := hundred
	fivePoints.FirstPassPassed = 55
	if verdict := CompareShadow(hundred, fivePoints); verdict.Verdict != ShadowNotImproved {
		t.Fatalf("5 个百分点不应算显著改善：%+v", verdict)
	}
}

// TestCompareShadowUnknownWhenEvidenceMissing 核对「缺数据判不了」：
// 没有通过样本或没有耗时证据时，既不是 improved 也不是 not_improved。
func TestCompareShadowUnknownWhenEvidenceMissing(t *testing.T) {
	baseline := ShadowMetrics{FirstPassPassed: 5, FirstPassTotal: 10, DurationCount: 10, DurationAverageMS: 1000}
	for _, candidate := range []ShadowMetrics{
		{},
		{FirstPassPassed: 0, FirstPassTotal: 0, DurationCount: 10, DurationAverageMS: 1000},
		{FirstPassPassed: 8, FirstPassTotal: 10},
	} {
		if verdict := CompareShadow(baseline, candidate); verdict.Verdict != ShadowVerdictUnknown || len(verdict.Reasons) == 0 {
			t.Fatalf("缺证据应判 Unknown 并说明原因：%+v", verdict)
		}
	}
}

// TestNormalizeShadowOutcomeRefusesEvidenceFreePass 核对「声称通过但没有证据按判不了记」。
func TestNormalizeShadowOutcomeRefusesEvidenceFreePass(t *testing.T) {
	if outcome, reason := NormalizeShadowOutcome(ShadowPassed, "  "); outcome != ShadowUnknown || reason == "" {
		t.Fatalf("无证据的通过必须收敛成 Unknown：%s %q", outcome, reason)
	}
	if outcome, _ := NormalizeShadowOutcome(ShadowPassed, "artifact:1"); outcome != ShadowPassed {
		t.Fatalf("有证据的通过应保留：%s", outcome)
	}
	if outcome, _ := NormalizeShadowOutcome(ShadowFailed, ""); outcome != ShadowFailed {
		t.Fatalf("失败不需要证据：%s", outcome)
	}
}
