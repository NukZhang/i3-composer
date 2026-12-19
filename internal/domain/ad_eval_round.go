package domain

import (
	"fmt"
	"sort"
	"strings"
)

// 三轮评测的轮次与跨轮比较（Gitee #IL48ZS T13）。
//
// T13 原文要求记录「首轮与修正后得分、澄清、干预、缺陷和返工」。这些量分两本来处：
//
//   - 评测记录本身已经带着分数、逐项结论、阻断与评审人修正结果，能直接算的是
//     得分、缺陷、返工与人工干预；
//   - 澄清次数没有对应的账本事实（澄清在五步流水线的 item stage 上，不挂在 AD 评测
//     案例上），所以这里不补零，明确写 unknown——补一个 0 会让人以为「这一轮没有
//     澄清」，与「判不了」是两件事。
//
// 本文件是纯函数：不读账本、不读时钟。轮次表由 BFF 用单元账本里的评测记录调它算，
// 页面只展示结果，不自己分组、不自己补分。

// ADEvalFieldUnknown 是「读不到」的统一写法。页面与报告按它显示「判不了」。
const ADEvalFieldUnknown = "unknown"

// ADEvalBlindYes / No / Unknown 是「这一轮算不算盲测」的三态。
//
// 为什么不用 bool：旧记录（T11/T12 落下的评测）没有案例类别，那时根本没有案例登记，
// 把它们说成「不是盲测」就是替历史编了一个结论。三态里 Unknown 只表示「这份记录
// 没带案例类别，判不了」。
const (
	ADEvalBlindYes     = "yes"
	ADEvalBlindNo      = "no"
	ADEvalBlindUnknown = "unknown"
)

// ADEvalRound 是一轮评测在轮次表里的一行。
type ADEvalRound struct {
	Round int `json:"round"`
	// RoundKnown=false 表示记录没有写轮次（旧记录），按账本顺序摆但轮次判不了。
	RoundKnown bool   `json:"roundKnown"`
	RecordID   string `json:"recordId"`
	At         string `json:"at,omitempty"`
	// Score 是该轮得分；ScoreKnown=false 时页面显示 unknown，不显示 0。
	Score      float64 `json:"score"`
	ScoreKnown bool    `json:"scoreKnown"`
	Passed     bool    `json:"passed"`
	// Blind 取 ADEvalBlind* 之一；BlindNote 写清判不了的原因。
	Blind     string `json:"blind"`
	BlindNote string `json:"blindNote,omitempty"`
	// Regression=true 表示这一行是升级后的回归（RegressionOf 指向被重跑的那条记录）。
	Regression   bool   `json:"regression"`
	RegressionOf string `json:"regressionOf,omitempty"`
	// Defects 是这一轮判 fail 或 unknown 的核对项 ID（按注册表顺序）。
	Defects []string `json:"defects"`
	// Blocking 是这一轮的阻断条数。
	Blocking int `json:"blocking"`
	// Interventions 是评审人填了修正结果的项数（这是「人动过手」的可核对证据）。
	Interventions int `json:"interventions"`
	// Rework 表示这一行是不是首轮之后的返工（不含升级回归）。
	Rework bool `json:"rework"`
}

// ADEvalRevisedScore 是某一轮修正后的得分。
type ADEvalRevisedScore struct {
	Round      int     `json:"round"`
	RecordID   string  `json:"recordId"`
	Score      float64 `json:"score"`
	ScoreKnown bool    `json:"scoreKnown"`
	Regression bool    `json:"regression"`
}

// ADEvalRoundTrace 是一个案例的轮次表。
//
// 字段分两类：一类是能算的（每轮得分、缺陷、返工、干预），一类是判不了的
// （澄清次数）。判不了的不补零，列在 Unknown 里说清缺什么。
type ADEvalRoundTrace struct {
	CaseID string `json:"caseId"`
	// CaseVersion 是这些记录里最高的案例版本（记录没有写版本时为 0，VersionKnown=false）。
	CaseVersion  int  `json:"caseVersion"`
	VersionKnown bool `json:"versionKnown"`
	// Rounds 按账本顺序给出（账本顺序就是发生顺序，不按 Round 重排）。
	Rounds []ADEvalRound `json:"rounds"`
	// FirstScore 是账本里第一条记录的得分（首轮）。
	FirstScore      float64 `json:"firstScore"`
	FirstScoreKnown bool    `json:"firstScoreKnown"`
	// Revised 是首轮之后每次非回归重评的得分（每轮修正后得分）。
	Revised []ADEvalRevisedScore `json:"revised"`
	// LatestScore 是账本最后一条记录的得分。
	LatestScore      float64 `json:"latestScore"`
	LatestScoreKnown bool    `json:"latestScoreKnown"`
	// Clarifications 判不了：评测记录没有澄清字段。
	Clarifications      int    `json:"clarifications"`
	ClarificationsKnown bool   `json:"clarificationsKnown"`
	ClarificationsNote  string `json:"clarificationsNote,omitempty"`
	// Interventions 是全部轮次里评审人填了修正结果的项数。
	Interventions int `json:"interventions"`
	// Defects 是全部轮次出现过的缺陷项 ID（去重、按注册表顺序）。
	Defects []string `json:"defects"`
	// Rework 是首轮之后非回归重评的次数。
	Rework int `json:"rework"`
	// Regression=true 表示这个案例有升级后的回归记录；RegressionRounds 列出哪几轮。
	Regression       bool  `json:"regression"`
	RegressionRounds []int `json:"regressionRounds"`
	// Blind 是案例级的三态：最新一条记录说它是盲测才算 yes，任何一条说不是就是 no。
	Blind     string `json:"blind"`
	BlindNote string `json:"blindNote,omitempty"`
	// Unknown 列出判不了的字段名（与 JSON 字段同名），页面据此逐项显示「判不了」。
	Unknown []string `json:"unknown"`
	// Summary 是一句话结论（横幅与报告共用）。
	Summary string `json:"summary"`
}

// BuildADEvaluationRoundTrace 按一个案例的评测记录算轮次表（纯函数）。
//
// records 传该单元的全部评测记录（函数只挑 CaseID 与 caseID 相同的那些，顺序沿用
// 账本顺序）。caseID 为空时返回空表并写清「没有案例 ID，判不了」——不把全单元的
// 记录混成一个案例。
//
// 轮次、返工与回归的口径（写死在这里，页面与报告都按它）：
//   - 首轮 = 账本里这个案例的第一条记录；
//   - 返工 = 首轮之后、RegressionOf 为空的记录（重新设计后再评一次）；
//   - 回归 = RegressionOf 非空的记录（升级模型 / Skill / 规则后按旧案例重跑）；
//   - 缺陷 = 该轮判 fail 或 unknown 的核对项（na 不算缺陷，它不在有效项里）。
func BuildADEvaluationRoundTrace(records []ADEvaluation, caseID string) ADEvalRoundTrace {
	caseID = strings.TrimSpace(caseID)
	tr := ADEvalRoundTrace{CaseID: caseID, Rounds: []ADEvalRound{}, Revised: []ADEvalRevisedScore{},
		Defects: []string{}, RegressionRounds: []int{}, Unknown: []string{}}
	if caseID == "" {
		tr.Blind = ADEvalBlindUnknown
		tr.BlindNote = "没有案例 ID：无法判断这一轮评的是哪个案例"
		tr.Unknown = append(tr.Unknown, "caseId", "rounds", "firstScore", "revised", "clarifications")
		tr.Summary = "判不了：没有案例 ID"
		return tr
	}
	var picked []ADEvaluation
	for _, r := range records {
		if strings.TrimSpace(r.CaseID) == caseID {
			picked = append(picked, r)
		}
	}
	if len(picked) == 0 {
		tr.Blind = ADEvalBlindUnknown
		tr.BlindNote = "这个案例还没有评测记录"
		tr.Unknown = append(tr.Unknown, "rounds", "firstScore", "revised", "latestScore", "clarifications")
		tr.Summary = fmt.Sprintf("判不了：案例 %s 还没有评测记录", caseID)
		return tr
	}

	seenDefect := map[string]bool{}
	blindVotes := map[string]int{}
	maxVersion := 0
	versionKnown := false
	first := picked[0]
	for i, r := range picked {
		round := ADEvalRound{Round: r.Round, RoundKnown: r.Round > 0, RecordID: r.ID, At: r.At,
			Score: r.Total, ScoreKnown: true, Passed: r.Passed, Regression: strings.TrimSpace(r.RegressionOf) != "",
			RegressionOf: strings.TrimSpace(r.RegressionOf), Blocking: len(r.Blocking)}
		if !round.RoundKnown {
			// 旧记录没有轮次：按账本顺序摆，但轮次写 unknown 由 RoundKnown 表达。
			round.Round = 0
		}
		round.Blind, round.BlindNote = adEvalRecordBlind(r)
		blindVotes[round.Blind]++
		for _, it := range r.Items {
			if it.Verdict == ADEvaluationFail || it.Verdict == ADEvaluationUnknown {
				round.Defects = append(round.Defects, it.CheckID)
				seenDefect[it.CheckID] = true
			}
			if strings.TrimSpace(it.Correction) != "" {
				round.Interventions++
			}
		}
		round.Rework = i > 0 && !round.Regression
		tr.Interventions += round.Interventions
		if round.Regression {
			tr.Regression = true
			tr.RegressionRounds = append(tr.RegressionRounds, r.Round)
		}
		if r.CaseVersion > maxVersion {
			maxVersion = r.CaseVersion
			versionKnown = true
		}
		if i > 0 && !round.Regression {
			tr.Revised = append(tr.Revised, ADEvalRevisedScore{
				Round: r.Round, RecordID: r.ID, Score: r.Total, ScoreKnown: true,
			})
			tr.Rework++
		}
		tr.Rounds = append(tr.Rounds, round)
	}
	tr.FirstScore, tr.FirstScoreKnown = first.Total, true
	last := picked[len(picked)-1]
	tr.LatestScore, tr.LatestScoreKnown = last.Total, true
	tr.CaseVersion, tr.VersionKnown = maxVersion, versionKnown

	// 缺陷按注册表顺序排：同一组缺陷在不同轮次出现时，报告里读起来是同一串。
	order := map[string]int{}
	for i, c := range adEvaluationChecks {
		order[c.ID] = i
	}
	for id := range seenDefect {
		tr.Defects = append(tr.Defects, id)
	}
	sort.Slice(tr.Defects, func(i, j int) bool {
		a, oka := order[tr.Defects[i]]
		b, okb := order[tr.Defects[j]]
		if oka && okb {
			return a < b
		}
		return tr.Defects[i] < tr.Defects[j]
	})

	// 澄清次数判不了：账本里没有这条事实。写明缺什么，不补 0。
	tr.ClarificationsKnown = false
	tr.ClarificationsNote = "评测记录没有澄清字段：澄清在五步流水线的 item stage 上，不挂在评测案例上，这里判不了"

	// 案例级盲测：只要有一条记录明确「不是盲测」，案例就不是盲测；全部判不了时也是判不了。
	switch {
	case blindVotes[ADEvalBlindNo] > 0:
		tr.Blind = ADEvalBlindNo
		tr.BlindNote = "有一条评测记录明确不是盲测（案例类别不是 blind，或案例已被用过）"
	case blindVotes[ADEvalBlindYes] > 0:
		tr.Blind = ADEvalBlindYes
	default:
		tr.Blind = ADEvalBlindUnknown
		tr.BlindNote = "这些评测记录没有带案例类别（旧记录），是不是盲测判不了"
	}
	tr.Unknown = append(tr.Unknown, "clarifications")

	tr.Summary = adEvalTraceSummary(tr)
	return tr
}

// adEvalRecordBlind 判一份评测记录当时算不算盲测。
//
// 读的是记录上盖章的 CaseKind / CaseTuned（BFF 在落记录时按登记事实填），不在
// 事后回查登记——登记可以再追加新版本，而「这一轮当时是不是盲测」是一件历史事实。
func adEvalRecordBlind(r ADEvaluation) (string, string) {
	if strings.TrimSpace(r.CaseKind) == "" {
		return ADEvalBlindUnknown, "这条记录没有案例类别（旧记录），是不是盲测判不了"
	}
	if r.CaseKind == ADEvalCaseKindBlind && !r.CaseTuned {
		return ADEvalBlindYes, ""
	}
	if r.CaseKind == ADEvalCaseKindBlind && r.CaseTuned {
		return ADEvalBlindNo, "登记为盲测案例，但落记录时已被用过"
	}
	return ADEvalBlindNo, ""
}

// adEvalTraceSummary 给轮次表一句话结论。
func adEvalTraceSummary(tr ADEvalRoundTrace) string {
	parts := []string{}
	if tr.FirstScoreKnown {
		parts = append(parts, fmt.Sprintf("首轮 %.2f 分", tr.FirstScore))
	}
	if tr.LatestScoreKnown && len(tr.Rounds) > 1 {
		parts = append(parts, fmt.Sprintf("最新 %.2f 分", tr.LatestScore))
	}
	parts = append(parts, fmt.Sprintf("%d 轮", len(tr.Rounds)))
	if tr.Rework > 0 {
		parts = append(parts, fmt.Sprintf("返工 %d 次", tr.Rework))
	}
	if tr.Regression {
		parts = append(parts, "含升级回归")
	}
	parts = append(parts, fmt.Sprintf("缺陷 %d 项", len(tr.Defects)))
	switch tr.Blind {
	case ADEvalBlindYes:
		parts = append(parts, "盲测")
	case ADEvalBlindNo:
		parts = append(parts, "非盲测")
	default:
		parts = append(parts, "盲测判不了")
	}
	parts = append(parts, "澄清判不了")
	return strings.Join(parts, " · ")
}

// ADEvalCaseSentence 是「这条评测属于哪个案例、是不是盲测、是不是回归」的那句话。
//
// 页面横幅、POST 回执与报告都读同一个函数：三处口径不一致时，先露馅的是报告。
// rec 为 nil（还没有评测记录）时只说案例本身。
func ADEvalCaseSentence(rec *ADEvaluation, c *ADEvalCase) string {
	if rec == nil {
		return "还没有评测记录"
	}
	caseID := strings.TrimSpace(rec.CaseID)
	if caseID == "" {
		return "没有案例 ID：这次评测不算盲测，也不能参与跨轮比较"
	}
	parts := []string{"案例 " + caseID}
	if rec.CaseVersion > 0 {
		parts = append(parts, fmt.Sprintf("v%d", rec.CaseVersion))
	}
	switch {
	case rec.CaseKind == "":
		parts = append(parts, "盲测判不了（记录没有案例类别）")
	case rec.CaseKind == ADEvalCaseKindBlind && !rec.CaseTuned:
		parts = append(parts, "盲测")
	case rec.CaseKind == ADEvalCaseKindBlind && rec.CaseTuned:
		parts = append(parts, "不是盲测（案例已被用过）")
	default:
		parts = append(parts, "不是盲测（案例类别 "+rec.CaseKind+"）")
	}
	if rec.Round > 0 {
		parts = append(parts, fmt.Sprintf("第 %d 轮", rec.Round))
	} else {
		parts = append(parts, "轮次判不了")
	}
	if ref := strings.TrimSpace(rec.RegressionOf); ref != "" {
		parts = append(parts, "升级回归（重跑 "+ref+"）")
	} else {
		parts = append(parts, "不是回归")
	}
	if c != nil && !ADEvalBlindCountsAsBlind(*c) && c.Kind == ADEvalCaseKindBlind {
		// 登记本身已经不足以当盲测（例如封存不完整）：在句子里补一句，页面不用再猜。
		parts = append(parts, "登记不是有效盲测")
	}
	return strings.Join(parts, " · ")
}
