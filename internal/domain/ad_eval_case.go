package domain

import (
	"fmt"
	"sort"
	"strings"
)

// 评测案例登记与三轮评测的跨轮口径（Gitee #IL48ZS T13）。
//
// T11 的评测记录里 CaseID 是自由文本，于是「这个案例用过调教没有」「这一轮是不是
// 升级后的回归」都无从判断。这里补的是登记与判定本身，不改 T11 的记分卡、核对项与
// 构建前置：
//
//   - ADEvalCase 是案例的登记事实（类别、来源、BRD 版本与摘要、封存断言、是否已用过）；
//   - 盲测案例必须在登记时封存至少一条关键路径与一条拒绝或异常断言；
//   - 「已用于调优」的案例不能充当盲测（EVAL_CASE_BLIND_TUNED）；
//   - 模型 / Skill / 规则（spec）升级后，旧案例必须按回归重跑（EVAL_CASE_REGRESSION_REQUIRED）。
//
// 本文件只做纯判定：不读时钟、不读账本、不落事实。登记事实由 store 落，环境证据与
// 「有没有用过」由 BFF 按账本内容算（请求体自报的一律不采信）。

// 评测案例类别。取值写死：页面、账本与报告都按它匹配，不按显示名匹配。
const (
	// ADEvalCaseKindDesignReference 是参考原型（例如医美 / GinSpace 两份设计工作台）。
	ADEvalCaseKindDesignReference = "design_reference"
	// ADEvalCaseKindBusinessBRD 是脱敏业务 BRD（第二轮：仅用它们重新设计）。
	ADEvalCaseKindBusinessBRD = "business_brd"
	// ADEvalCaseKindBlind 是盲测案例（第三轮：规范冻结后由独立评审人提供的新行业 BRD）。
	ADEvalCaseKindBlind = "blind"
)

// 封存断言的类别。三轮评测只认这三类：关键路径、拒绝、异常。
const (
	ADEvalAssertionCriticalPath = "critical_path"
	ADEvalAssertionRejection    = "rejection"
	ADEvalAssertionException    = "exception"
)

// 案例登记与跨轮比较的稳定 code。同一判据永远同一个码，页面与测试按它匹配。
const (
	// CodeEvalCaseBlindTuned 表示盲测案例已被用过：不能再当成陌生盲测。
	CodeEvalCaseBlindTuned = "EVAL_CASE_BLIND_TUNED"
	// CodeEvalCaseSealMissing 表示盲测案例的封存断言不完整（缺关键路径或缺拒绝/异常）。
	CodeEvalCaseSealMissing = "EVAL_CASE_SEAL_MISSING"
	// CodeEvalCaseAssertionDuplicate 表示封存断言 ID 重复登记。
	CodeEvalCaseAssertionDuplicate = "EVAL_CASE_ASSERTION_DUPLICATE"
	// CodeEvalCaseRegressionRequired 表示模型 / Skill / 规则升级或 BRD 换版后必须重跑。
	CodeEvalCaseRegressionRequired = "EVAL_CASE_REGRESSION_REQUIRED"
	// CodeEvalCaseBRDMismatch 表示盲测记录绑定的 BRD 与案例封存的那一份不是同一份
	// （或这次评测读不到 BRD 摘要，判不了评的是哪份输入）。
	CodeEvalCaseBRDMismatch = "EVAL_CASE_BRD_MISMATCH"
	// 以下是登记本身的格式问题（与上面四条同属案例口径）。
	CodeEvalCaseIDMissing           = "EVAL_CASE_ID_MISSING"
	CodeEvalCaseKindInvalid         = "EVAL_CASE_KIND_INVALID"
	CodeEvalCaseBRDMissing          = "EVAL_CASE_BRD_MISSING"
	CodeEvalCaseAssertionIDMissing  = "EVAL_CASE_ASSERTION_ID_MISSING"
	CodeEvalCaseAssertionKindBad    = "EVAL_CASE_ASSERTION_KIND_INVALID"
	CodeEvalCaseAssertionIncomplete = "EVAL_CASE_ASSERTION_INCOMPLETE"
	// CodeEvalCaseNotRegistered 表示评测引用的案例没有登记（BFF 用）。
	CodeEvalCaseNotRegistered = "EVAL_CASE_NOT_REGISTERED"
	// CodeEvalCaseRegressionUnknown 表示回归指向的旧记录不存在或不属于同一案例（BFF 用）。
	CodeEvalCaseRegressionUnknown = "EVAL_CASE_REGRESSION_UNKNOWN"
)

// ADSealedAssertion 是一条预先封存的断言。
//
// 为什么要在设计之前封存：第三轮要求「先封存关键路径、拒绝与异常断言，再生成参考 AD」。
// 顺序反过来就变成「看完答案再出题」——断言会被生成结果牵着走，盲测就不盲了。
type ADSealedAssertion struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	Statement   string `json:"statement"`
	Expectation string `json:"expectation"`
}

// ADSealedAssertions 是一组封存断言与它们的摘要。
//
// Digest 覆盖全部断言的内容（排序后规范化再摘要），所以「封存之后偷改一条断言」
// 会让摘要变化——报告里贴的摘要与账本里的对不上，就说明断言被改过。
type ADSealedAssertions struct {
	Digest   string              `json:"digest"`
	Items    []ADSealedAssertion `json:"items"`
	SealedAt string              `json:"sealedAt,omitempty"`
	SealedBy string              `json:"sealedBy,omitempty"`
}

// ADEvalCase 是一条评测案例登记（ad.eval.case.registered 的载荷）。
//
// 只追加：同一 ID 重新登记会追加一条新记录（案例版本 +1），旧记录仍可读。
// Tuned 的语义是「这份案例已经在本项目里用过」：BRD 摘要已经在设计运行或评测里出现过。
// 具体怎么算由 BFF 按账本内容核对（见 internal/bff/ad_eval_case.go），请求体自报不采信。
type ADEvalCase struct {
	// Unit 是案例所属的交付单元（与评测记录同一本账）。
	Unit string `json:"unit,omitempty"`
	ID   string `json:"id"`
	Name string `json:"name"`
	// Kind 取 ADEvalCaseKind* 之一。
	Kind string `json:"kind"`
	// Source 是来源说明：文件、提供人、提供时间——报告要能追到人。
	Source     string `json:"source,omitempty"`
	BRDVersion string `json:"brdVersion,omitempty"`
	// BRDDigest 是 BRD 正文的摘要（ADBRDDigest 算的，与设计运行同一口径）。
	BRDDigest string `json:"brdDigest,omitempty"`
	// Sealed 只在有封存断言时非空；盲测案例必须有。
	Sealed *ADSealedAssertions `json:"sealed,omitempty"`
	// Tuned 表示这份案例已经被用过（设计运行或评测的 BRD 摘要与它相同）。
	Tuned       bool   `json:"tuned"`
	TunedReason string `json:"tunedReason,omitempty"`
	// 环境证据：登记时能读到就记（判不了就留空，不编默认值）。
	Model        string `json:"model,omitempty"`
	SkillVersion string `json:"skillVersion,omitempty"`
	SpecVersion  string `json:"specVersion,omitempty"`
	At           string `json:"at,omitempty"`
	By           string `json:"by,omitempty"`
}

// ADEvalCaseInput 是 NewADEvalCase 的输入。时间由调用方给：本函数不读时钟。
type ADEvalCaseInput struct {
	Unit         string
	ID           string
	Name         string
	Kind         string
	Source       string
	BRDVersion   string
	BRDText      string
	Assertions   []ADSealedAssertion
	SealedAt     string
	SealedBy     string
	Tuned        bool
	TunedReason  string
	Model        string
	SkillVersion string
	SpecVersion  string
	At           string
	By           string
}

// NewADEvalCase 按输入算出一条登记（纯函数）。
//
// BRD 摘要用 ADBRDDigest（与设计运行、评测绑定同一个函数）：案例说的「这份 BRD」
// 与运行记的「这份输入」必须能直接比，不另写一套摘要。
// 封存摘要覆盖全部断言的内容，排序后摘要，所以断言顺序不改变摘要、改内容一定改变。
func NewADEvalCase(in ADEvalCaseInput) ADEvalCase {
	c := ADEvalCase{
		Unit: strings.TrimSpace(in.Unit), ID: strings.TrimSpace(in.ID),
		Name: strings.TrimSpace(in.Name), Kind: strings.TrimSpace(in.Kind),
		Source: strings.TrimSpace(in.Source), BRDVersion: strings.TrimSpace(in.BRDVersion),
		BRDDigest: ADBRDDigest(in.BRDText),
		Tuned:     in.Tuned, TunedReason: strings.TrimSpace(in.TunedReason),
		Model: strings.TrimSpace(in.Model), SkillVersion: strings.TrimSpace(in.SkillVersion),
		SpecVersion: strings.TrimSpace(in.SpecVersion),
		At:          strings.TrimSpace(in.At), By: strings.TrimSpace(in.By),
	}
	if len(in.Assertions) > 0 {
		items := make([]ADSealedAssertion, 0, len(in.Assertions))
		for _, it := range in.Assertions {
			items = append(items, ADSealedAssertion{
				ID: strings.TrimSpace(it.ID), Kind: strings.TrimSpace(it.Kind),
				Statement: normEvalText(it.Statement), Expectation: normEvalText(it.Expectation),
			})
		}
		c.Sealed = &ADSealedAssertions{
			Digest:   ADEvalSealDigest(items),
			Items:    items,
			SealedAt: strings.TrimSpace(in.SealedAt),
			SealedBy: strings.TrimSpace(in.SealedBy),
		}
	}
	return c
}

// normEvalText 把连续空白压成一个空格并去首尾：封存摘要不该因为换行或多余空格变化。
// 中文正文里没有「用空格表达语义」的写法，压缩不会改变含义。
func normEvalText(s string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
}

// ADEvalSealDigest 是一组封存断言的摘要（sha256，与 ADBRDDigest 同一算法形状）。
//
// 先按 ID 排序再摘要：断言书写顺序不改变摘要，改任何一条的内容（含类别、判据、期望）
// 都会改变摘要。ID 为空也照样参与——格式问题由 ValidateADEvalCase 报，不在摘要里掩盖。
func ADEvalSealDigest(items []ADSealedAssertion) string {
	lines := make([]string, 0, len(items))
	for _, it := range items {
		lines = append(lines, strings.Join([]string{
			strings.TrimSpace(it.ID), strings.TrimSpace(it.Kind),
			normEvalText(it.Statement), normEvalText(it.Expectation),
		}, "\x1f"))
	}
	sort.Strings(lines)
	return ADBRDDigest(strings.Join(lines, "\n"))
}

// ADEvalCaseKindValid 判类别取值是否在枚举内。
func ADEvalCaseKindValid(kind string) bool {
	switch strings.TrimSpace(kind) {
	case ADEvalCaseKindDesignReference, ADEvalCaseKindBusinessBRD, ADEvalCaseKindBlind:
		return true
	}
	return false
}

// ADEvalAssertionKindValid 判断言类别是否在枚举内。
func ADEvalAssertionKindValid(kind string) bool {
	switch strings.TrimSpace(kind) {
	case ADEvalAssertionCriticalPath, ADEvalAssertionRejection, ADEvalAssertionException:
		return true
	}
	return false
}

// adEvalSealComplete 判封存是否够盲测用：至少一条关键路径，且至少一条拒绝或异常。
//
// 为什么拒绝与异常合起来算一类：两者都是「不该发生的事必须被挡住」，缺哪一类都
// 说明这份盲测只验了好走的路；但要求三类各一条会把「异常」硬塞进本来没有异常域的
// 行业案例，反而逼人编断言。所以按「关键路径 + 至少一类负向」判。
func adEvalSealComplete(s *ADSealedAssertions) (critical, negative int) {
	if s == nil {
		return 0, 0
	}
	for _, it := range s.Items {
		switch strings.TrimSpace(it.Kind) {
		case ADEvalAssertionCriticalPath:
			critical++
		case ADEvalAssertionRejection, ADEvalAssertionException:
			negative++
		}
	}
	return critical, negative
}

// ValidateADEvalCase 校验一条案例登记（纯函数）。
//
// 拦四条：ID 缺失、类别不认识、盲测缺封存、封存 ID 重复、盲测已被用过。
// 「盲测 + 已用」是阻断而不是提示：它不会因为分数高就变得成立——一份已经参与过
// 调教或设计生成的 BRD，再拿来当陌生案例，结论没有意义。
func ValidateADEvalCase(c ADEvalCase) []DesignIssue {
	d := newDesignCollector()
	if strings.TrimSpace(c.ID) == "" {
		d.add(ADSeverityBlock, CodeEvalCaseIDMissing, "id", "案例没有 ID", "给案例一个能跨轮引用的稳定 ID", "")
	}
	if !ADEvalCaseKindValid(c.Kind) {
		d.add(ADSeverityBlock, CodeEvalCaseKindInvalid, "kind",
			fmt.Sprintf("案例类别 %q 不认识", c.Kind),
			"只认 design_reference / business_brd / blind；写错等于这一轮不算数的类别", c.ID)
	}
	if strings.TrimSpace(c.BRDDigest) == "" {
		d.add(ADSeverityBlock, CodeEvalCaseBRDMissing, "brdDigest",
			"案例没有 BRD 内容摘要", "登记要指向一份真实存在的 BRD 版本，摘要由服务端按正文算", c.ID)
	}
	if c.Tuned && strings.TrimSpace(c.Kind) == ADEvalCaseKindBlind {
		d.add(ADSeverityBlock, CodeEvalCaseBlindTuned, "tuned",
			"盲测案例已被用过（登记为已用于调优 / 已参与设计或评测）",
			"盲测只能用没参与过调教的新案例；已用过的案例记成 business_brd 或 design_reference，不能记成 blind", c.ID)
	}
	if c.Kind == ADEvalCaseKindBlind {
		critical, negative := adEvalSealComplete(c.Sealed)
		if c.Sealed == nil || len(c.Sealed.Items) == 0 {
			d.add(ADSeverityBlock, CodeEvalCaseSealMissing, "sealed",
				"盲测案例没有封存断言", "盲测要在设计之前封存关键路径与拒绝/异常断言，事后再补不算", c.ID)
		} else if critical == 0 || negative == 0 {
			d.add(ADSeverityBlock, CodeEvalCaseSealMissing, "sealed",
				fmt.Sprintf("盲测案例的封存断言不完整：关键路径 %d 条、拒绝/异常 %d 条", critical, negative),
				"至少一条关键路径 + 至少一条拒绝或异常断言；封存后才能生成参考 AD", c.ID)
		}
	}
	if c.Sealed != nil {
		seen := map[string]string{}
		for i, it := range c.Sealed.Items {
			p := fmt.Sprintf("sealed.items[%d]", i)
			id := strings.TrimSpace(it.ID)
			if id == "" {
				d.add(ADSeverityBlock, CodeEvalCaseAssertionIDMissing, p+".id",
					"封存断言没有 ID", "断言 ID 是报告与轮次表的引用键，必须写", c.ID)
			} else if prev, dup := seen[id]; dup {
				d.add(ADSeverityBlock, CodeEvalCaseAssertionDuplicate, p+".id",
					fmt.Sprintf("断言 ID %s 重复登记（已出现在 %s）", id, prev),
					"同一 ID 只能指一条断言，重复会让「哪条没验过」说不清", id)
			} else {
				seen[id] = p
			}
			if !ADEvalAssertionKindValid(it.Kind) {
				d.add(ADSeverityBlock, CodeEvalCaseAssertionKindBad, p+".kind",
					fmt.Sprintf("断言 %q 的类别 %q 不认识", id, it.Kind),
					"只认 critical_path / rejection / exception", id)
			}
			if strings.TrimSpace(it.Statement) == "" || strings.TrimSpace(it.Expectation) == "" {
				d.add(ADSeverityBlock, CodeEvalCaseAssertionIncomplete, p,
					fmt.Sprintf("断言 %q 缺判据或期望结果", id),
					"断言要能独立核对：写清「验什么」与「怎样算通过」", id)
			}
		}
	}
	return d.out
}

// ADEvalBlindCountsAsBlind 判「这条案例在这一轮算不算盲测」。
//
// 页面与报告共用这一处判定，避免两处口径漂移：类别是 blind、没有用过、封存断言
// 覆盖关键路径与拒绝/异常，三条同时成立才算盲测。任何一条不成立都回 false——
// 「判不了」与「不是盲测」都由调用方按 Kind / Tuned 的原文说清，不在这里编第三种值。
func ADEvalBlindCountsAsBlind(c ADEvalCase) bool {
	if c.Kind != ADEvalCaseKindBlind || c.Tuned {
		return false
	}
	critical, negative := adEvalSealComplete(c.Sealed)
	return critical > 0 && negative > 0
}

// ADEvalCaseRegressionRequired 判「这个案例要不要按升级后的回归重跑」。
//
// c 是这次要用的案例登记；model / skillVersion / specVersion 是本次评测读到的当前
// 环境；base 是环境基线（上一版案例登记，或由上一轮评测记录折算出的案例形状）。
// 返回第二项是判定依据：要不要重跑、为什么；读不到可比的证据时返回 false 并写清
// 「判不了」——判不了不阻断，但也不能说成「没升级」。
//
// BRD 换没换直接比 ADBRDDigest 的产物，不另写一套正文比较：登记与评测绑定用的
// 必须是同一个摘要，否则「换了稿」在一个地方看得出来、在另一个地方看不出来。
func ADEvalCaseRegressionRequired(c ADEvalCase, model, skillVersion, specVersion string, base ADEvalCase) (bool, string) {
	var reasons []string
	if a, b := strings.TrimSpace(base.BRDDigest), strings.TrimSpace(c.BRDDigest); a != "" && b != "" && a != b {
		reasons = append(reasons, fmt.Sprintf("BRD 正文已换（%s → %s）", shortDigest(a), shortDigest(b)))
	}
	cmp := func(label, recorded, current string) {
		recorded = strings.TrimSpace(recorded)
		current = strings.TrimSpace(current)
		if recorded == "" || current == "" || recorded == current {
			return
		}
		reasons = append(reasons, fmt.Sprintf("%s 已升级（%s → %s）", label, recorded, current))
	}
	// 案例登记时记的环境优先；没有就用基线（上一轮评测）。
	pick := func(cur, base string) string {
		if strings.TrimSpace(cur) != "" {
			return cur
		}
		return base
	}
	cmp("模型", pick(c.Model, base.Model), model)
	cmp("Skill", pick(c.SkillVersion, base.SkillVersion), skillVersion)
	cmp("规则（spec）", pick(c.SpecVersion, base.SpecVersion), specVersion)
	if len(reasons) > 0 {
		return true, strings.Join(reasons, "；")
	}
	if strings.TrimSpace(pick(c.Model, base.Model)) == "" &&
		strings.TrimSpace(pick(c.SkillVersion, base.SkillVersion)) == "" &&
		strings.TrimSpace(pick(c.SpecVersion, base.SpecVersion)) == "" {
		return false, "案例与环境都没有可比的模型 / Skill / spec 记录，升级与否判不了"
	}
	return false, ""
}

// ADEvalCaseUseIssues 判「拿这份登记去落一条评测记录」成不成立（纯函数）。
//
// 五条，与 T13 的口径一一对应，诊断的 code 就是拒绝理由：
//   - 没有对应登记 → EVAL_CASE_NOT_REGISTERED（path=caseId）；
//   - 登记是盲测但已有过用痕迹 → EVAL_CASE_BLIND_TUNED（path=tuned）；
//   - 盲测记录绑定的 BRD 不是案例封存的那一份（或读不到绑定摘要）→
//     EVAL_CASE_BRD_MISMATCH（path=brdDigest）；
//   - 声明了回归却指不到同案例的旧记录 → EVAL_CASE_REGRESSION_UNKNOWN（path=regressionOf）；
//   - 环境（模型 / Skill / 规则）与登记对不上又没声明回归 → EVAL_CASE_REGRESSION_REQUIRED（path=env）。
//
// brdDigest 是这次评测实际绑定的 BRD 摘要（服务端从项目账本算，不是请求体）。
// 盲测必须与案例同一份输入：第三轮要求「用独立评审人提供的新行业 BRD 重新设计」，
// 评了别的设计却记成「盲测」，等于把陌生案例的结论搬到另一份输入上。判不了（绑定
// 为空）同样拒绝——「不知道评的是哪份 BRD」不能记成盲测。非盲测案例不要求相等：
// 参考原型与脱敏业务 BRD 本来就是别的输入。
//
// 为什么放在领域层而不是 BFF：页面（预览「这一轮能不能提交」）、BFF（拒绝写入）与
// 报告都要用同一套判据；写两处一定会漂移，而这里漂移的代价是盲测被悄悄放行。
func ADEvalCaseUseIssues(c *ADEvalCase, records []ADEvaluation, model, skillVersion, specVersion, brdDigest, regressionOf string) []DesignIssue {
	if c == nil {
		return []DesignIssue{{Code: CodeEvalCaseNotRegistered, Path: "caseId", Severity: ADSeverityBlock,
			Text: "评测引用的案例没有登记", Hint: "先登记案例，再按案例落评测记录"}}
	}
	if c.Kind == ADEvalCaseKindBlind && c.Tuned {
		return []DesignIssue{{Code: CodeEvalCaseBlindTuned, Path: "tuned", Severity: ADSeverityBlock,
			Text: "盲测案例已被用过，不能当作陌生盲测", Hint: "改用没参与过设计与评测的新案例"}}
	}
	if c.Kind == ADEvalCaseKindBlind {
		bound := strings.TrimSpace(brdDigest)
		want := strings.TrimSpace(c.BRDDigest)
		switch {
		case bound == "":
			return []DesignIssue{{Code: CodeEvalCaseBRDMismatch, Path: "brdDigest", Severity: ADSeverityBlock,
				Text: "这次评测读不到 BRD 摘要，判不了评的是哪份输入，不能记成盲测",
				Hint: "先给项目落一份 BRD（或让案例登记带上与评测一致的 BRD 正文）再评"}}
		case want == "":
			return []DesignIssue{{Code: CodeEvalCaseBRDMismatch, Path: "brdDigest", Severity: ADSeverityBlock,
				Text: "案例没有 BRD 摘要，判不了评测的输入是不是它封存的那一份",
				Hint: "重新登记案例并带上 BRD 正文"}}
		case bound != want:
			return []DesignIssue{{Code: CodeEvalCaseBRDMismatch, Path: "brdDigest", Severity: ADSeverityBlock,
				Text: fmt.Sprintf("评测绑定的 BRD（%s）与案例封存的那一份（%s）不是同一份输入", shortDigest(bound), shortDigest(want)),
				Hint: "盲测只能评它封存的那份 BRD 产出的设计；评别的输入请改用非盲测案例"}}
		}
	}
	regressionOf = strings.TrimSpace(regressionOf)
	if regressionOf != "" {
		for _, rec := range records {
			if strings.TrimSpace(rec.ID) == regressionOf && strings.TrimSpace(rec.CaseID) == strings.TrimSpace(c.ID) {
				return nil
			}
		}
		return []DesignIssue{{Code: CodeEvalCaseRegressionUnknown, Path: "regressionOf", Severity: ADSeverityBlock,
			Text: fmt.Sprintf("回归指向 %s，但它不是案例 %s 的评测记录", regressionOf, c.ID),
			Hint: "regressionOf 只能指向同一案例已落账的评测记录"}}
	}
	if need, why := ADEvalCaseRegressionRequired(*c, model, skillVersion, specVersion, ADEvalCase{}); need {
		return []DesignIssue{{Code: CodeEvalCaseRegressionRequired, Path: "env", Severity: ADSeverityBlock,
			Text: why, Hint: "把 regressionOf 指向被重跑的那条旧记录再提交"}}
	}
	return nil
}

// shortDigest 把 sha256:xxxx 截成可读的短串（报告与页面只说「换了」）。
func shortDigest(d string) string {
	d = strings.TrimSpace(d)
	if i := strings.LastIndex(d, ":"); i >= 0 {
		d = d[i+1:]
	}
	if len(d) > 12 {
		return d[:12]
	}
	return d
}
