package domain

import (
	"fmt"
	"strings"
)

// 本文件是 ISS-17「影子作业与对照度量」的领域规则：同一次任务在新旧两版规则下
// 各跑一份，五项指标并排比较，只有「候选版确有改善」才允许放量。
//
// 为什么规则放在 domain 而不是 BFF：放量闸与对照页必须用同一份判据。
// 两处各写一遍，迟早出现「页面显示改善、闸门却拒绝」或反过来——那时人只会
// 怀疑数据，而真正的问题是两套真相（宪法 II）。
//
// 五项指标（issue 原文）与它们的口径：
//   - 一次通过率：有证据的样本里第一次就通过的比例。分母只算「跑完且判得了」的样本。
//   - 返工次数：同一次任务被退回重做的次数（按事件计，不按任务去重）。
//   - Unknown 次数：判不了的次数。缺证据、证据对不上、执行器没回执都算，
//     它既不是通过也不是失败——混进任何一边都是撒谎。
//   - 人工干预次数：人接手改变结果的次数（L2 拍板、人工 resolve、人工验收改判）。
//   - 交付耗时：有起止时间的样本的平均耗时。缺任一端就不进平均，也不补零。
//
// 「改善」的判据（本 issue 的核心取舍，写在这里供审计回看）：
//  1. 两侧都必须有可核对的数据；任一侧没有样本或没有耗时证据 → Unknown，不放量。
//     这条直接落宪法 II：没有证据时「判不了」不是「可以放」。
//  2. 至少一项显著改善：
//     - 一次通过率提升 ≥ 10 个百分点；
//     - 返工 / Unknown / 人工干预次数下降 ≥ 1 次且相对基线下降 ≥ 10%；
//     - 平均交付耗时下降 ≥ 10%。
//  3. 其余各项不劣化：没有任何一项比基线更差（通过率不降、计数不增、耗时不增）。
//     不劣化用「严格不差」而不是「在某个容差内」：容差会让小幅回退被悄悄放过，
//     而没有证据说明那是噪声（样本量太小，本来就不该放量）。
//
// 为什么不是「加权总分」：五项指标的权重没有客观依据，加权会把「某一项明显变差」
// 摊薄成一个还不错的分数。这里只做「至少一项显著变好、其余都不变差」的偏序判断。

// 影子作业的两个版本。baseline 是现行版（traffic.previous 或当前在跑版本），
// candidate 是待放量的新规则版（traffic.candidate）。
const (
	ShadowBaseline  = "baseline"
	ShadowCandidate = "candidate"
)

// 影子作业的结论。unknown 是「判不了」，不是失败，也不是通过。
const (
	ShadowPassed  = "passed"
	ShadowFailed  = "failed"
	ShadowUnknown = "unknown"
)

// 对照结论。improved 才允许放量；not_improved 与 unknown 都拒绝。
const (
	ShadowImproved       = "improved"
	ShadowNotImproved    = "not_improved"
	ShadowVerdictUnknown = "unknown"
)

// 显著改善的阈值。集中在这里，页面与闸门读同一组常量。
const (
	// ShadowFirstPassGain 是一次通过率的最小提升（百分点，以 0..1 的比例表示）。
	ShadowFirstPassGain = 0.10
	// ShadowCountDrop 是计数类指标的最小相对降幅。
	ShadowCountDrop = 0.10
	// ShadowDurationDrop 是平均交付耗时的最小相对降幅。
	ShadowDurationDrop = 0.10
)

// ShadowMetrics 是一个版本在五项指标上的聚合值。
//
// 它只装算出来的数，不装原始样本：原始样本在 BFF 的视图里（复用既有
// deliveryAttemptMetrics / deliveryFailureMetrics / deliveryDurationMetrics），
// 领域层只判「这些数说明改没改善」，不重复保存证据。
type ShadowMetrics struct {
	// FirstPassPassed / FirstPassTotal 是一次通过率的分子分母。
	FirstPassPassed int `json:"firstPassPassed"`
	FirstPassTotal  int `json:"firstPassTotal"`
	// Rework / Unknown / Interventions 是三次计数指标。
	Rework        int `json:"rework"`
	Unknown       int `json:"unknown"`
	Interventions int `json:"interventions"`
	// DurationCount / DurationAverageMS 是平均交付耗时。Count 为 0 表示没有可核对的耗时。
	DurationCount     int   `json:"durationCount"`
	DurationAverageMS int64 `json:"durationAverageMs"`
}

// Rate 返回一次通过率。没有样本时返回 0 与 false——调用方必须据此判 Unknown，
// 不能把「没有样本」读成 0% 通过率。
func (m ShadowMetrics) Rate() (float64, bool) {
	if m.FirstPassTotal <= 0 {
		return 0, false
	}
	return float64(m.FirstPassPassed) / float64(m.FirstPassTotal), true
}

// Duration 返回平均耗时。没有样本时返回 0 与 false。
func (m ShadowMetrics) Duration() (int64, bool) {
	if m.DurationCount <= 0 {
		return 0, false
	}
	return m.DurationAverageMS, true
}

// ShadowVerdict 是对照结论与它的人话理由。
//
// Reasons 非空时按顺序列出「哪一项没有改善 / 哪一项变差了」，
// 页面与放量拒绝的响应都直接展示它，不让人再猜。
type ShadowVerdict struct {
	Verdict string   `json:"verdict"`
	Reasons []string `json:"reasons"`
	// Improved 列出显著改善的指标名，仅供展示与审计。
	Improved []string `json:"improved"`
}

// CompareShadow 判候选版相对基线版有没有改善。判据见文件头。
//
// 纯函数：不读时钟、不读账本，同样的输入永远得到同样的结论。
func CompareShadow(baseline, candidate ShadowMetrics) ShadowVerdict {
	baselineRate, baselineRateOK := baseline.Rate()
	candidateRate, candidateRateOK := candidate.Rate()
	baselineDuration, baselineDurationOK := baseline.Duration()
	candidateDuration, candidateDurationOK := candidate.Duration()

	if !baselineRateOK || !candidateRateOK {
		return ShadowVerdict{Verdict: ShadowVerdictUnknown, Reasons: []string{
			"至少一个版本没有可核对的一次通过样本，判不了改善",
		}}
	}
	// 耗时是五项之一，缺任一侧就是「判不了」：不能因为耗时不好看就跳过它。
	if !baselineDurationOK || !candidateDurationOK {
		return ShadowVerdict{Verdict: ShadowVerdictUnknown, Reasons: []string{
			"至少一个版本缺少可核对的起止时间，交付耗时判不了",
		}}
	}

	var improved []string
	var reasons []string
	// 显著改善：至少一项。
	if candidateRate-baselineRate >= ShadowFirstPassGain-1e-9 {
		improved = append(improved, "一次通过率")
	}
	for _, item := range []struct {
		name                string
		baseline, candidate int
	}{
		{"返工次数", baseline.Rework, candidate.Rework},
		{"Unknown 次数", baseline.Unknown, candidate.Unknown},
		{"人工干预次数", baseline.Interventions, candidate.Interventions},
	} {
		if droppedEnough(item.baseline, item.candidate) {
			improved = append(improved, item.name)
		}
	}
	if droppedEnough(int(baselineDuration), int(candidateDuration)) {
		improved = append(improved, "交付耗时")
	}

	// 不劣化：任何一项都不许更差。
	if candidateRate < baselineRate {
		reasons = append(reasons, fmt.Sprintf("一次通过率从 %.0f%% 降到 %.0f%%", baselineRate*100, candidateRate*100))
	}
	for _, item := range []struct {
		name                string
		baseline, candidate int
	}{
		{"返工次数", baseline.Rework, candidate.Rework},
		{"Unknown 次数", baseline.Unknown, candidate.Unknown},
		{"人工干预次数", baseline.Interventions, candidate.Interventions},
	} {
		if item.candidate > item.baseline {
			reasons = append(reasons, fmt.Sprintf("%s从 %d 增到 %d", item.name, item.baseline, item.candidate))
		}
	}
	if candidateDuration > baselineDuration {
		reasons = append(reasons, fmt.Sprintf("平均交付耗时从 %dms 增到 %dms", baselineDuration, candidateDuration))
	}

	if len(improved) > 0 && len(reasons) == 0 {
		return ShadowVerdict{Verdict: ShadowImproved, Improved: improved}
	}
	if len(improved) == 0 {
		reasons = append(reasons, "五项指标没有一项达到显著改善的阈值")
	}
	return ShadowVerdict{Verdict: ShadowNotImproved, Improved: improved, Reasons: reasons}
}

// droppedEnough 判计数类指标是否「下降 ≥ 1 次且相对基线下降 ≥ 10%」。
//
// 为什么要求绝对下降 1 次：基数为 0 时相对降幅没有定义（0 不能作分母），
// 而 0 → 0 本来就不是改善。为什么还要求 10%：单次波动在返工这种小基数指标上
// 很容易出现，10% 是这里能给出的最保守的「不是噪声」的下限。
func droppedEnough(baseline, candidate int) bool {
	if baseline <= 0 || candidate >= baseline {
		return false
	}
	if baseline-candidate < 1 {
		return false
	}
	return float64(baseline-candidate)/float64(baseline) >= ShadowCountDrop-1e-9
}

// ValidShadowVariant 判版本取值是否在两种之内。
func ValidShadowVariant(variant string) bool {
	return variant == ShadowBaseline || variant == ShadowCandidate
}

// ValidShadowOutcome 判结论取值是否在三种之内。未知取值一律拒绝，
// 由调用方决定是记 Unknown 还是拒绝请求——领域层不替它猜。
func ValidShadowOutcome(outcome string) bool {
	switch outcome {
	case ShadowPassed, ShadowFailed, ShadowUnknown:
		return true
	}
	return false
}

// NormalizeShadowOutcome 把「声称通过但没有证据」收敛成 Unknown。
//
// 为什么在领域层做：缺证据判绿是这条 issue 最不能犯的错（宪法 II）。
// 客户端可以继续传 passed，但只有带上可核对的证据时它才真的被记成通过。
func NormalizeShadowOutcome(outcome, evidence string) (string, string) {
	outcome = strings.TrimSpace(outcome)
	if outcome == ShadowPassed && strings.TrimSpace(evidence) == "" {
		return ShadowUnknown, "声称通过但没有可核对的证据，按判不了记录"
	}
	return outcome, ""
}
