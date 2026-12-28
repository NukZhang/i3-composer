package domain

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

// BRD 业务事实抽取（Gitee #IL48ZS T2）。
//
// 这一层只做「BRD Markdown → 结构化业务事实」：需求、参与者、场景、业务规则、
// 待确认问题，外加每条事实在原文里的行号区间与章节定位。它不划分领域、不生成 AD
// 其余各块、不调模型、不碰界面，也不写账本。
//
// 三条写死在实现里的边界：
//
//  1. 纯函数：不读环境、不取当前时间、不联网、不用随机数。同一份输入无论跑几次、
//     在哪台机器上跑，输出的 JSON 都逐字节相同（ID = 前缀 + 按出现顺序的序号）。
//  2. 只认规则能认出来的东西：正则与词表能确定才产出事实；认不出来就留空并提
//     OpenQuestion。宁可少识别，不可造。
//  3. 来源必须是原文里真实存在的行与章节：解析完再跑一遍 ValidateBRDSources，
//     定位不存在的报 BRD_SOURCE_NOT_FOUND（block）。这道闸门抓的不是解析器自己的
//     手误（它生成的就是真实行号），而是事实在阶段之间传递、被人手改、或由上游模型
//     回填 Source 之后仍然要能判。
//
// 与 T1 模型的关系：产出直接填进 ADContract 的 requirements / actors / scenarios /
// businessRules / openQuestions 五块（BRDFactsADContract），其余块留空交给后续阶段。
// 本文件不修改任何 T1 类型定义；只按 T1 的追加规则给 ADSourceLoc 补了行号字段。

// BRDParseOptions 是抽取参数。零值就是「脱敏 + 无文件名」的安全默认。
type BRDParseOptions struct {
	// File 写进每条事实的 Source.File，方便人回查是哪个材料。
	File string
	// KeepSensitivePatterns=true 时不做脱敏。只给「材料本身已脱敏」或测试用；
	// 默认 false，因为漏脱敏的代价远大于多几个星号。
	KeepSensitivePatterns bool
}

// BRD 文档里的章节分类。分类决定「这一节的列表项算什么事实」。
const (
	brdSectionOther        = ""
	brdSectionRequirement  = "requirement"
	brdSectionActor        = "actor"
	brdSectionExternal     = "external_system"
	brdSectionPBCBoundary  = "pbc_boundary"
	brdSectionScenario     = "scenario"
	brdSectionRule         = "rule"
	brdSectionOpenQuestion = "open_question"
	brdSectionIgnore       = "ignore"
)

// BRD 抽取专用的稳定 issue code。沿用 T1 DesignIssue 的「同一判据永远同一个码」。
const (
	// CodeBRDNoRequirements 表示整份材料没有抽出任何需求。
	CodeBRDNoRequirements = "BRD_NO_REQUIREMENTS"
	// CodeBRDNoScenarios 表示没有可识别的业务场景。
	CodeBRDNoScenarios = "BRD_NO_SCENARIOS"
	// CodeBRDEmptySection 表示章节标题存在但正文为空。
	CodeBRDEmptySection = "BRD_EMPTY_SECTION"
	// CodeBRDSectionUnknown 表示章节存在内容，但标题认不出属于哪类事实。
	CodeBRDSectionUnknown = "BRD_SECTION_UNKNOWN"
	// CodeBRDSourceNotFound 表示来源定位指不到原文真实存在的行或章节（block）。
	CodeBRDSourceNotFound = "BRD_SOURCE_NOT_FOUND"
	// CodeBRDSensitiveRedacted 表示文本里识别到敏感信息并做了脱敏。
	CodeBRDSensitiveRedacted = "BRD_SENSITIVE_REDACTED"
	// CodeBRDActorUnresolved 表示动作句里的执行者没有在 actors 里登记。
	CodeBRDActorUnresolved = "ACTOR_UNRESOLVED"
	// CodeBRDRequirementConflict 表示同一件事在两处写法不同。
	CodeBRDRequirementConflict = "BRD_REQUIREMENT_CONFLICT"
	// CodeBRDRequirementDuplicate 表示同一句话在两处逐字重复。
	CodeBRDRequirementDuplicate = "BRD_REQUIREMENT_DUPLICATE"
	// CodeBRDAcceptanceActorMissing 表示提到要验收/审批但没写由谁做。
	CodeBRDAcceptanceActorMissing = "BRD_ACCEPTANCE_ACTOR_MISSING"
	// CodeBRDRoleAmbiguous 表示角色章节里的条目无法确定为单一角色（多个主体、过长或像业务实体）。
	CodeBRDRoleAmbiguous = "BRD_ROLE_AMBIGUOUS"
	// CodeBRDDocumentEmpty 表示材料除标题外没有任何内容。
	CodeBRDDocumentEmpty = "BRD_DOCUMENT_EMPTY"
)

// BRDQuoteLimit 是 Source.Quote 保留的原文长度（按符文数）。
// 保留到 120 是为了能回查，又不至于把整段业务正文复制进结构化事实里。
const BRDQuoteLimit = 120

// BRDRedaction 是一次脱敏的计数：只记类别与条数，不记脱敏前的值。
// 记值等于把敏感信息换个地方存了一遍。
type BRDRedaction struct {
	Kind  string `json:"kind"`
	Count int    `json:"count"`
}

// BRDParseStats 是这次抽取的规模统计，页面与报告用来说明「抽了多少」。
type BRDParseStats struct {
	Lines     int            `json:"lines"`
	Sections  int            `json:"sections"`
	Redaction []BRDRedaction `json:"redaction,omitempty"`
}

// BRDFacts 是从 BRD 抽出的业务事实。
//
// 五个切片就是 ADContract 的五个业务事实块，可直接填进去；没有另外一层转换，
// 避免出现「事实模型」与「设计模型」两套字段各说各话。
type BRDFacts struct {
	Stats           BRDParseStats    `json:"stats"`
	Requirements    []ADRequirement  `json:"requirements,omitempty"`
	Actors          []ADActor        `json:"actors,omitempty"`
	ExternalSystems []ADActor        `json:"externalSystems,omitempty"`
	// PBCBoundaries 记录 BRD「PBC 边界」章节里显式声明的既定 PBC 清单（#IL5685）。
	// 为空时不写入 ADContract.PBCs，保持历史 BRD 行为逐字节一致；非空时由阶段 A 写入并供阶段 B 锁定。
	PBCBoundaries []ADPBC          `json:"pbcBoundaries,omitempty"`
	Scenarios     []ADScenario     `json:"scenarios,omitempty"`
	BusinessRules []ADBusinessRule `json:"businessRules,omitempty"`
	OpenQuestions []ADOpenQuestion `json:"openQuestions,omitempty"`
}

// ---------- 脱敏 ----------

// 敏感信息的识别规则。只认「完整形式」：手机号要 11 位、身份证要 15/18 位、
// 银行卡要 16-19 位纯数字、邮箱要带 @ 和域名。这样做的好处是不会把「1000 元」
// 「2024-01-01」这类业务数字误伤；代价是带分隔符的号码（138-1234-5678）识别不到。
// 这是尽力而为，不是合规保证——见 docs/brd-fact-extraction.md。
var (
	brdSensitiveIDCardRe = regexp.MustCompile(`\b\d{17}[\dXx]\b|\b\d{15}\b`)
	brdSensitivePhoneRe  = regexp.MustCompile(`\b1[3-9]\d{9}\b`)
	brdSensitiveBankRe   = regexp.MustCompile(`\b\d{16,19}\b`)
	brdSensitiveEmailRe  = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
	brdSensitiveLandRe   = regexp.MustCompile(`\b0\d{2,3}-\d{7,8}\b`)
)

// brdRedactor 按固定顺序做脱敏并计数。
//
// 顺序不能换：身份证与银行卡都是纯数字，邮箱与手机也可能相撞。先长后短、
// 先特异后宽泛，才不会出现「18 位身份证先被 16-19 的银行卡规则切成两段」。
type brdRedactor struct {
	enabled bool
	counts  map[string]int
}

func newBRDRedactor(enabled bool) *brdRedactor {
	return &brdRedactor{enabled: enabled, counts: map[string]int{}}
}

// redact 返回脱敏后的文本；保留结构（前后几位、域名），只遮住可识别个体的部分。
func (r *brdRedactor) redact(s string) string {
	if !r.enabled || s == "" {
		return s
	}
	apply := func(re *regexp.Regexp, kind string, mask func(string) string) {
		s = re.ReplaceAllStringFunc(s, func(m string) string {
			r.counts[kind]++
			return mask(m)
		})
	}
	// 邮箱先做：邮箱本地部分可能是一串数字，先做数字规则会被切碎。
	apply(brdSensitiveEmailRe, "email", func(m string) string {
		at := strings.Index(m, "@")
		if at <= 0 {
			return "***"
		}
		head := m[:1]
		return head + "***" + m[at:]
	})
	apply(brdSensitiveIDCardRe, "id_card", func(m string) string {
		if len(m) <= 8 {
			return strings.Repeat("*", len(m))
		}
		return m[:4] + strings.Repeat("*", len(m)-8) + m[len(m)-4:]
	})
	apply(brdSensitiveBankRe, "bank_card", func(m string) string {
		return "****" + m[len(m)-4:]
	})
	apply(brdSensitivePhoneRe, "phone", func(m string) string {
		return m[:3] + "****" + m[len(m)-4:]
	})
	apply(brdSensitiveLandRe, "landline", func(m string) string {
		return m[:3] + "****" + m[len(m)-2:]
	})
	return s
}

// report 把计数变成稳定排序的列表（类别字母序）。
func (r *brdRedactor) report() []BRDRedaction {
	if len(r.counts) == 0 {
		return nil
	}
	kinds := make([]string, 0, len(r.counts))
	for k := range r.counts {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)
	out := make([]BRDRedaction, 0, len(kinds))
	for _, k := range kinds {
		out = append(out, BRDRedaction{Kind: k, Count: r.counts[k]})
	}
	return out
}

// ---------- 入口 ----------

// ParseBRDFacts 从 BRD Markdown 抽出业务事实。纯函数：同样输入同样输出。
//
// 抽不出来就留空：没有需求时 Requirements 为空并给出 OpenQuestion 与
// BRD_NO_REQUIREMENTS，不会因为「一份 BRD 总该有需求」而补一条占位。
func ParseBRDFacts(md string, opts BRDParseOptions) (BRDFacts, []DesignIssue) {
	doc := parseBRDDocument(md)
	red := newBRDRedactor(!opts.KeepSensitivePatterns)

	facts := BRDFacts{
		Stats: BRDParseStats{Lines: len(doc.Lines), Sections: len(doc.Sections)},
	}
	issues := newDesignCollector()

	// sourceOf 生成一条事实的来源定位：文件、章节标题、行号区间、原文引文。
	sourceOf := func(sec *brdSection, b brdBlock) *ADSourceLoc {
		quote := ""
		if b.LineStart >= 1 && b.LineStart <= len(doc.Lines) {
			quote = strings.TrimSpace(doc.Lines[b.LineStart-1])
			quote = red.redact(quote)
			if utf8.RuneCountInString(quote) > BRDQuoteLimit {
				quote = string([]rune(quote)[:BRDQuoteLimit])
			}
		}
		return &ADSourceLoc{
			File:      opts.File,
			Section:   sec.Title,
			Anchor:    fmt.Sprintf("L%d-L%d", b.LineStart, b.LineEnd),
			Quote:     quote,
			LineStart: b.LineStart,
			LineEnd:   b.LineEnd,
		}
	}

	actorIndex := map[string]string{} // 角色名 → ACT ID，供场景与动作句回指
	pbcSeen := map[string]bool{}      // 已登记的锁定 PBC 名称（小写去空白），避免重复
	pbcIDTaken := map[string]bool{}   // 已占用的 PBC ID，确保规范化后唯一
	reqSeq, actSeq, scnSeq, rulSeq, pbcSeq := 0, 0, 0, 0, 0

	for si := range doc.Sections {
		sec := &doc.Sections[si]
		if sec.Top || sec.Kind == brdSectionIgnore {
			continue
		}
		blocks := brdMergeNested(sec.Blocks)

		// 空章节：标题在、正文空、也没有子章节。有子章节时父章节为空是正常的。
		if !brdSectionHasText(sec) && !sec.Children {
			if sec.Pending {
				facts.OpenQuestions = append(facts.OpenQuestions, brdOpenQuestion(
					len(facts.OpenQuestions)+1,
					fmt.Sprintf("《%s》标注为待补充，内容缺失，需要业务方补材料", sec.Title),
					&ADSourceLoc{File: opts.File, Section: sec.Title, Anchor: "L" + fmt.Sprint(sec.Line),
						LineStart: sec.Line, LineEnd: sec.Line},
					nil, false))
			} else {
				issues.add(ADSeverityWarn, CodeBRDEmptySection, fmt.Sprintf("sections[%d]", si),
					fmt.Sprintf("章节《%s》标题存在但正文为空，未产出任何事实", sec.Title),
					"空章节不猜内容；补上正文后重跑，或把它删掉")
			}
			continue
		}
		if sec.Kind == brdSectionOther && brdSectionHasText(sec) {
			issues.add(ADSeverityWarn, CodeBRDSectionUnknown, fmt.Sprintf("sections[%d]", si),
				fmt.Sprintf("章节《%s》有内容，但标题认不出属于需求/角色/场景/规则中的哪一类", sec.Title),
				"把标题改成能读懂的类目（例如「业务规则」），或把内容并入对应章节；本阶段不猜它的类别")
		}

		for bi := range blocks {
			b := &blocks[bi]
			text := red.redact(b.Text)
			if strings.TrimSpace(text) == "" {
				continue
			}
			// 段落默认不算需求：需求章节里的段落只有带要求语气词时才收，
			// 否则背景描述会被当成一条需求（宁少勿造）。
			isParagraph := b.Kind == "para"

			switch {
			case sec.Kind == brdSectionOpenQuestion:
				// 「待确认/待定」章节里的条目本身就是待确认问题：照抄，不解释、不猜答案。
				facts.OpenQuestions = append(facts.OpenQuestions, brdOpenQuestion(
					len(facts.OpenQuestions)+1, text, sourceOf(sec, *b), nil, false))
			case sec.Kind == brdSectionRequirement && (!isParagraph || brdLooksLikeRequirement(text)):
				reqSeq++
				facts.Requirements = append(facts.Requirements, ADRequirement{
					ID:    ADStableID(ADPrefixRequirement, reqSeq),
					Title: brdFactTitle(b, text),
					Text:  text,
					ADMeta: ADMeta{
						Provenance:     ADProvenanceSourceFact,
						DecisionStatus: ADDecisionProposed,
						Source:         sourceOf(sec, *b),
					},
				})
			case sec.Kind == brdSectionActor:
				// 表格行若首列是「类别/分类/序号」而另有一列是「角色/参与方」，按表头取角色列并拆解同格并列角色；
				// 列表项与标准单角色行仍严格走 brdActorNameWithReason，保持歧义拦截口径不变（#IL5685）。
				if rawNames, ok := brdActorTableNames(b); ok {
					for _, rawName := range rawNames {
						cleanName, why := brdValidateActorCandidate(rawName)
						if cleanName != "" {
							if _, dup := actorIndex[cleanName]; dup {
								continue
							}
							actSeq++
							id := ADStableID(ADPrefixActor, actSeq)
							actorIndex[cleanName] = id
							facts.Actors = append(facts.Actors, ADActor{
								ID: id, Name: cleanName,
								ADMeta: ADMeta{
									Provenance:     ADProvenanceSourceFact,
									DecisionStatus: ADDecisionProposed,
									Source:         sourceOf(sec, *b),
								},
							})
						} else {
							src := sourceOf(sec, *b)
							issues.add(ADSeverityConfirm, CodeBRDRoleAmbiguous,
								fmt.Sprintf("sections[%d].actors", si),
								fmt.Sprintf("章节《%s》%s的角色格「%s」无法确定为单一角色：%s",
									sec.Title, brdLineRange(src), brdSnippet(rawName, 40), why),
								"建议按模板每行只写一个角色名称；存在斜杠并列的角色请拆成独立行")
							facts.OpenQuestions = append(facts.OpenQuestions, brdOpenQuestion(
								len(facts.OpenQuestions)+1,
								fmt.Sprintf("材料《%s》%s的角色格「%s」无法确定为单一业务角色（%s）。请确认它是不是角色、名称是什么、拥有什么权限范围；未确认前系统不把它当作角色。",
									sec.Title, brdLineRange(src), brdSnippet(rawName, 80), why),
								src, nil, false))
						}
					}
					continue
				}
				name, why := brdActorNameWithReason(b, text)
				if name != "" {
					if _, dup := actorIndex[name]; dup {
						continue
					}
					actSeq++
					id := ADStableID(ADPrefixActor, actSeq)
					actorIndex[name] = id
					facts.Actors = append(facts.Actors, ADActor{
						ID: id, Name: name,
						ADMeta: ADMeta{
							Provenance:     ADProvenanceSourceFact,
							DecisionStatus: ADDecisionProposed,
							Source:         sourceOf(sec, *b),
						},
					})
				} else {
					// 角色章节里认不出单一角色时不猜、不登记：提待确认问题，避免把
					// 业务实体、多个主体或说明句生造成权限主体。
					src := sourceOf(sec, *b)
					issues.add(ADSeverityConfirm, CodeBRDRoleAmbiguous,
						fmt.Sprintf("sections[%d].actors", si),
						fmt.Sprintf("章节《%s》%s的条目「%s」无法确定为单一角色：%s",
							sec.Title, brdLineRange(src), brdSnippet(text, 40), why),
						"请确认角色名称与权限范围后重跑；未确认前不把它登记为角色")
					facts.OpenQuestions = append(facts.OpenQuestions, brdOpenQuestion(
						len(facts.OpenQuestions)+1,
						fmt.Sprintf("材料《%s》%s的条目「%s」无法确定为单一业务角色（%s）。请确认它是不是角色、名称是什么、拥有什么权限范围；未确认前系统不把它当作角色。",
							sec.Title, brdLineRange(src), brdSnippet(text, 80), why),
						src, nil, false))
				}
			case sec.Kind == brdSectionExternal:
				name, why := brdExternalNameWithReason(b, text)
				if name != "" {
					actSeq++
					id := ADStableID(ADPrefixActor, actSeq)
					facts.ExternalSystems = append(facts.ExternalSystems, ADActor{
						ID: id, Name: name, Kind: "system",
						ADMeta: ADMeta{
							Provenance:     ADProvenanceSourceFact,
							DecisionStatus: ADDecisionProposed,
							Source:         sourceOf(sec, *b),
						},
					})
				} else {
					src := sourceOf(sec, *b)
					issues.add(ADSeverityConfirm, CodeBRDSectionUnknown,
						fmt.Sprintf("sections[%d].externalSystems", si),
						fmt.Sprintf("章节《%s》%s的外部系统条目「%s」无法确定名称：%s",
							sec.Title, brdLineRange(src), brdSnippet(text, 40), why),
						"请确认外部系统名称后重跑；外部系统单列，不登记为业务角色")
				}
			case sec.Kind == brdSectionPBCBoundary:
				// 显式 PBC 边界章节：支持表格行与列表项，规范化为 PBC-001 稳定 ID 并保留来源定位，
				// 供阶段 B 锁定 PBC 数量、ID 与名称（#IL5685）。段落说明不误抽成 PBC。
				if isParagraph {
					continue
				}
				pbc, ok := brdParsePBCBoundary(b, text)
				if !ok {
					continue
				}
				nameKey := strings.ToLower(strings.TrimSpace(pbc.Name))
				if pbcSeen[nameKey] {
					continue
				}
				pbcSeen[nameKey] = true
				id := pbc.ID
				if id == "" || !ADIDWellFormed(id) || pbcIDTaken[id] {
					for {
						pbcSeq++
						cand := ADStableID(ADPrefixPBC, pbcSeq)
						if !pbcIDTaken[cand] {
							id = cand
							break
						}
					}
				}
				pbcIDTaken[id] = true
				pbc.ID = id
				pbc.ADMeta = ADMeta{
					Provenance:     ADProvenanceSourceFact,
					DecisionStatus: ADDecisionProposed,
					Source:         sourceOf(sec, *b),
				}
				facts.PBCBoundaries = append(facts.PBCBoundaries, pbc)
			case sec.Kind == brdSectionScenario:
				scnSeq++
				facts.Scenarios = append(facts.Scenarios, ADScenario{
					ID:   ADStableID(ADPrefixScenario, scnSeq),
					Name: brdScenarioName(b, text),
					Goal: text,
					ADMeta: ADMeta{
						Provenance:     ADProvenanceSourceFact,
						DecisionStatus: ADDecisionProposed,
						Source:         sourceOf(sec, *b),
					},
				})
			case sec.Kind == brdSectionRule:
				rulSeq++
				facts.BusinessRules = append(facts.BusinessRules, ADBusinessRule{
					ID:        ADStableID(ADPrefixBusinessRule, rulSeq),
					Statement: text,
					ADMeta: ADMeta{
						Provenance:     ADProvenanceSourceFact,
						DecisionStatus: ADDecisionProposed,
						Source:         sourceOf(sec, *b),
					},
				})
			}
		}
	}

	// 角色归位：用场景与需求原文里的「X 动作」句回填 ActorIDs，并找出没登记的执行者。
	brdResolveActors(&facts, actorIndex, red, issues)
	// 场景回指需求：只在场景原文与需求原文有明确词面重叠时连，不做语义猜测。
	brdLinkScenarioRequirements(&facts)

	// 冲突与重复：同一标题不同正文算冲突，逐字相同算重复。
	brdReportConflicts(&facts, issues)
	// 需要验收/审批却没写谁来做：提待确认，不猜角色。
	brdReportMissingAcceptanceActors(&facts, issues)
	// 缺场景：没有场景就没法推端到端时序，属于材料缺口。
	if len(facts.Scenarios) == 0 {
		issues.add(ADSeverityWarn, CodeBRDNoScenarios, "scenarios",
			"没有从材料里识别出业务场景（章节缺失或没有写成可识别的条目）",
			"补一节「业务场景」，用「谁 做什么 得到什么结果」写出来")
	}
	// 没有需求：整份材料等于没有可下游的东西。
	if len(facts.Requirements) == 0 {
		issues.add(ADSeverityWarn, CodeBRDNoRequirements, "requirements",
			"没有可识别的需求：材料里没有需求章节，或需求章节没有可抽取的条目",
			"补一节「业务需求」并按条列出；本阶段不会凭空补需求")
		facts.OpenQuestions = append(facts.OpenQuestions, brdOpenQuestion(
			len(facts.OpenQuestions)+1,
			"BRD 没有可识别的需求。请补充需求章节（背景≠需求，目标也需要落到可验证的需求条目）",
			&ADSourceLoc{File: opts.File, Anchor: "L1"}, nil, false))
	}
	if len(doc.Sections) <= 1 && len(facts.Requirements) == 0 && len(facts.Actors) == 0 &&
		len(facts.Scenarios) == 0 && len(facts.BusinessRules) == 0 {
		issues.add(ADSeverityWarn, CodeBRDDocumentEmpty, "document",
			"材料除标题外没有可抽取的内容", "检查上传的 Markdown 是否为空或只有标题")
	}

	// 待确认问题统一补齐 ID 与来源标记。
	for i := range facts.OpenQuestions {
		if strings.TrimSpace(facts.OpenQuestions[i].ID) == "" {
			facts.OpenQuestions[i].ID = ADStableID(ADPrefixOpenQuestion, i+1)
		}
		if facts.OpenQuestions[i].Provenance == "" {
			facts.OpenQuestions[i].Provenance = ADProvenanceOpenQuestion
		}
		if facts.OpenQuestions[i].DecisionStatus == "" {
			facts.OpenQuestions[i].DecisionStatus = ADDecisionOpen
		}
	}

	// 脱敏提示：至少记一条 warn，说明这份事实里的号码类字段已经被遮住了。
	if rep := red.report(); len(rep) > 0 {
		facts.Stats.Redaction = rep
		parts := make([]string, 0, len(rep))
		for _, r := range rep {
			parts = append(parts, fmt.Sprintf("%s×%d", r.Kind, r.Count))
		}
		issues.add(ADSeverityWarn, CodeBRDSensitiveRedacted, "brd",
			"抽取时对疑似敏感信息做了脱敏："+strings.Join(parts, "，"),
			"脱敏是尽力而为的规则匹配，不构成合规保证；经营金额、病历与凭据仍需人工确认是否必要")
	}

	// 最后一道：来源必须在原文里真实存在。
	issues.out = append(issues.out, ValidateBRDSources(md, facts)...)
	return facts, sortDesignIssues(issues.out)
}

// ---------- 事实的判定规则 ----------

// brdLooksLikeRequirement 判断段落是不是在提要求。
//
// 只看语气词：需求章节里的段落常常是「本节描述……」，那是说明不是需求。
// 列表项不走这条判断——列表本身就是逐条列举的写法。
func brdLooksLikeRequirement(text string) bool {
	for _, w := range []string{"需要", "须", "应", "必须", "支持", "允许", "不得", "禁止", "要求", "可自助", "可用"} {
		if strings.Contains(text, w) {
			return true
		}
	}
	return false
}

// brdFactTitle 取事实标题：表格行用首列，其它用第一句，超长截断。
// 标题是给人扫读的索引，正文才是原文，所以截断只影响标题。
func brdFactTitle(b *brdBlock, text string) string {
	t := strings.TrimSpace(b.Title)
	if t == "" {
		t = brdFirstClause(text)
	}
	const maxRunes = 40
	if utf8.RuneCountInString(t) > maxRunes {
		t = strings.TrimSpace(string([]rune(t)[:maxRunes])) + "…"
	}
	return t
}

// brdEntityWords 是「像是业务实体」的后缀：这些词结尾的名字是数据，不是角色。
// 任务书明确要求不能把「订单」「设备」当角色，这里是那条要求的落点。
var brdEntityWords = []string{
	"单", "表", "记录", "信息", "数据", "设备", "订单", "账单", "申请", "项目", "合同",
	"任务", "工单", "费用", "账户", "账号", "报表", "清单", "日志", "凭证", "票据",
	"金额", "编号", "文件", "附件", "消息", "通知", "库存", "品类", "档案", "明细",
	"单据", "流程", "状态", "指标", "报表", "规则", "条款", "预算", "发票",
}

// brdRoleSuffix 是「像人/岗位」的名字后缀。
//
// 为什么坚持「以后缀结尾」而不是「包含角色词」：中文没有分词，包含判断会把
// 「完工后需验收」里的「工」当成岗位词，把「同一申请最多驳回」里的「申请」
// 当成实体词之后又因为「商」匹配到角色。后缀判断的高精确率正是「宁可少识别」。
var brdRoleSuffix = []string{
	"主管", "经理", "管理员", "负责人", "组长", "主任", "监理", "代表", "专员",
	"站长", "护士", "医生", "司机", "用户", "业主", "客户", "承包商", "供应商",
	"采购员", "仓管员", "操作员", "审核员", "管理员", "甲方", "乙方", "秘书",
	"员", "师",
}

// brdRoleStandalone 是可以独立成词的角色名（没有后缀也不带长度上下文）。
var brdRoleStandalone = []string{"监理", "财务", "仓管", "采购", "客服", "平台", "系统"}

// brdLooksLikeRole 判断一个名字像不像人/岗位。
//
// 只认「以后缀结尾」与「独立成词」两种；这是 ACTOR_UNRESOLVED 的入口条件，
// 判宽了就会把业务描述里的动词短语报成缺角色。
func brdLooksLikeRole(name string) bool {
	name = strings.TrimSpace(name)
	if name == "" {
		return false
	}
	for _, w := range brdRoleStandalone {
		if name == w {
			return true
		}
	}
	for _, w := range brdRoleSuffix {
		if len(name) > len(w) && strings.HasSuffix(name, w) {
			return true
		}
	}
	return false
}

// brdEntityStrongWords 是「出现在名字中间也能断定是数据」的几个词。
//
// 只对这几个用包含判断：动作句里的主语可能带宾语前缀（「完工申请被驳回」），
// 只看后缀会把它当成角色。像「记录」这种既是字段名也是岗位名（记录员）的词
// 不放进这张表，免得把真正的角色筛掉。
var brdEntityStrongWords = []string{
	"申请", "订单", "工单", "账单", "设备", "合同", "单据", "发票", "结算单", "申请表",
}

// brdLooksLikeEntity 判断一个名字是不是业务实体（数据），而不是角色。
func brdLooksLikeEntity(name string) bool {
	for _, w := range brdEntityWords {
		if strings.HasSuffix(name, w) {
			return true
		}
	}
	for _, w := range brdEntityStrongWords {
		if strings.Contains(name, w) {
			return true
		}
	}
	return false
}

// brdActorName 从一个角色章节的条目里取出角色名。
//
// 支持三种写法：「承包商」「承包商：负责提交」「承包商（施工方）：……」。只取
// 冒号或括号之前的部分，后面是职责说明，不是名字。实体词结尾的直接丢弃。
func brdActorName(b *brdBlock, text string) string {
	name, _ := brdActorNameWithReason(b, text)
	return name
}

// brdActorNameWithReason 与 brdActorName 相同，同时说明为什么判不出角色。
//
// 判不出的三种情形都交给人确认（BRD_ROLE_AMBIGUOUS / OpenQuestion），不生造主体：
//   - 列出多个主体（名字里带顿号、逗号或斜杠）：不知道是一个角色还是多个；
//   - 名字过长（超过 12 字）：多半是说明句而不是角色名；
//   - 以业务实体词结尾（订单、设备、申请……）：那是数据，不是权限主体。
func brdActorNameWithReason(b *brdBlock, text string) (string, string) {
	candidate, fromPrefix := brdSubjectCandidate(b, text)
	if candidate == "" {
		return "", "条目没有可识别的角色名称"
	}
	if !fromPrefix && b.Kind == "para" {
		return "", "段落没有「角色：职责」的边界，无法区分角色名与说明句"
	}
	return brdValidateActorCandidate(candidate)
}

func brdValidateActorCandidate(candidate string) (string, string) {
	candidate = strings.TrimSpace(candidate)
	if candidate == "" {
		return "", "条目没有可识别的角色名称"
	}
	for _, sep := range []string{"、", "，", ",", "/", "／"} {
		if strings.Contains(candidate, sep) {
			return "", "条目列出多个主体，无法确定是一个角色还是多个"
		}
	}
	if utf8.RuneCountInString(candidate) > 12 {
		return "", "名称过长，不像单一角色名"
	}
	if brdLooksLikeEntity(candidate) {
		return "", "名称以业务实体词结尾，更像数据而不是角色"
	}
	return candidate, ""
}

// brdHeaderIsIndexOrCategory 判断表头是否为序号/类别这类分组列而非主体名列。
func brdHeaderIsIndexOrCategory(h string) bool {
	h = strings.ToLower(strings.TrimSpace(h))
	if h == "" {
		return false
	}
	for _, kw := range []string{"序号", "编号", "类别", "分类", "类型", "分组", "id", "#"} {
		if h == kw || strings.Contains(h, kw) {
			return true
		}
	}
	return false
}

// brdFindTableCol 按表头关键词找列下标，找不到返回 -1。
func brdFindTableCol(headers []string, keywords ...string) int {
	for i, h := range headers {
		lh := strings.ToLower(strings.TrimSpace(h))
		if lh == "" {
			continue
		}
		for _, kw := range keywords {
			if strings.Contains(lh, kw) {
				return i
			}
		}
	}
	return -1
}

// brdActorTableNames 当角色表格首列是「类别/分类/序号」且存在显式「角色/参与方」列时，
// 从角色列取出角色名（支持按「、」「，」「,」「 / 」拆出并列条目），避免把「买方/使用方」等类别当角色名。
func brdActorTableNames(b *brdBlock) ([]string, bool) {
	if b == nil || b.Kind != "table_row" || len(b.Headers) < 2 || len(b.Cells) == 0 {
		return nil, false
	}
	if !brdHeaderIsIndexOrCategory(b.Headers[0]) {
		return nil, false
	}
	col := brdFindTableCol(b.Headers[1:], "角色", "参与方", "参与者", "干系人", "岗位", "名称", "用户")
	if col < 0 {
		return nil, false
	}
	col++ // 补回偏移 1
	if col >= len(b.Cells) {
		return nil, false
	}
	raw := strings.TrimSpace(b.Cells[col])
	if raw == "" {
		return nil, true
	}
	// 先按带空格的 " / " 拆，再按中文顿号/逗号/分号拆；保留紧贴斜杠（如「维修/巡检员」）交给歧义提醒，不强行截断词组。
	spaced := strings.ReplaceAll(raw, " / ", "、")
	spaced = strings.ReplaceAll(spaced, " ／ ", "、")
	parts := strings.FieldsFunc(spaced, func(r rune) bool {
		return r == '、' || r == '，' || r == ',' || r == '；' || r == ';'
	})
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if prefix, ok := brdCutSubjectPrefix(p); ok && prefix != "" {
			p = prefix
		}
		out = append(out, p)
	}
	return out, true
}

// brdExternalNameWithReason 从「外部系统」章节条目里取出系统名。
//
// 外部系统与业务角色分开登记：它们是系统边界外的参与方，不是内部权限主体，
// 因此不套用角色后缀/实体后缀判据，只取冒号或括号前的名称。
// 表格首列为序号/编号/类别时，按表头自动取外部系统/接入端名称列（#IL5685）。
func brdExternalNameWithReason(b *brdBlock, text string) (string, string) {
	candidate := ""
	if b != nil && b.Kind == "table_row" && len(b.Headers) >= 2 && brdHeaderIsIndexOrCategory(b.Headers[0]) {
		col := brdFindTableCol(b.Headers[1:], "外部系统", "接入端", "系统", "终端", "端", "名称", "平台", "入口")
		if col >= 0 && col+1 < len(b.Cells) {
			cell := strings.TrimSpace(b.Cells[col+1])
			if prefix, ok := brdCutSubjectPrefix(cell); ok && prefix != "" {
				candidate = prefix
			} else {
				candidate = cell
			}
		}
	}
	if candidate == "" {
		candidate, _ = brdSubjectCandidate(b, text)
	}
	if candidate == "" {
		return "", "条目没有可识别的系统名称"
	}
	for _, sep := range []string{"、", "，", ",", "/", "／"} {
		if strings.Contains(candidate, sep) {
			return "", "条目列出多个外部系统，无法确定是一个还是多个"
		}
	}
	if utf8.RuneCountInString(candidate) > 24 {
		return "", "名称过长，不像单一系统名"
	}
	return candidate, ""
}

// brdPBCIDRe 识别条目开头的 PBC 编号（支持 PBC-001 / PBC-01 / PBC01）。
var brdPBCIDRe = regexp.MustCompile(`(?i)^PBC[-_ ]?0*(\d{1,4})(?:\b|[ \t：:·—-]+)(.*)$`)

func brdNormalizePBCID(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	re := regexp.MustCompile(`(?i)^PBC[-_ ]?0*(\d{1,4})$`)
	m := re.FindStringSubmatch(raw)
	if m == nil {
		return ""
	}
	seq := 0
	for _, r := range m[1] {
		seq = seq*10 + int(r-'0')
	}
	if seq <= 0 {
		return ""
	}
	return ADStableID(ADPrefixPBC, seq)
}

// brdParsePBCBoundary 从「PBC 边界」章节的一条表格行或列表项解析出既定 PBC 骨架。
func brdParsePBCBoundary(b *brdBlock, text string) (ADPBC, bool) {
	if b != nil && b.Kind == "table_row" && len(b.Cells) > 0 {
		idCol := brdFindTableCol(b.Headers, "编号", "id", "序号")
		nameCol := brdFindTableCol(b.Headers, "pbc名称", "pbc 名称", "名称", "领域", "模块", "pbc")
		if nameCol == idCol {
			nameCol = -1
			for i, h := range b.Headers {
				if i == idCol {
					continue
				}
				lh := strings.ToLower(strings.TrimSpace(h))
				if strings.Contains(lh, "名称") || strings.Contains(lh, "pbc") || strings.Contains(lh, "域") {
					nameCol = i
					break
				}
			}
		}
		respCol := brdFindTableCol(b.Headers, "核心职责", "职责", "能力", "说明", "描述")
		boundCol := brdFindTableCol(b.Headers, "边界", "范围", "包含", "不负责")

		cellAt := func(i int) string {
			if i >= 0 && i < len(b.Cells) {
				return strings.TrimSpace(b.Cells[i])
			}
			return ""
		}
		var explicitID, name, resp, bound string
		if idCol >= 0 {
			explicitID = brdNormalizePBCID(cellAt(idCol))
		}
		if nameCol >= 0 {
			name = cellAt(nameCol)
		} else {
			// 无表头匹配时：若首列是 PBC 编号则第二列为名称，否则首列为名称。
			if nid := brdNormalizePBCID(cellAt(0)); nid != "" && len(b.Cells) >= 2 {
				explicitID = nid
				name = cellAt(1)
				if respCol < 0 && len(b.Cells) >= 3 {
					resp = cellAt(2)
				}
				if boundCol < 0 && len(b.Cells) >= 4 {
					bound = cellAt(3)
				}
			} else {
				name = cellAt(0)
				if respCol < 0 && len(b.Cells) >= 2 {
					resp = cellAt(1)
				}
				if boundCol < 0 && len(b.Cells) >= 3 {
					bound = cellAt(2)
				}
			}
		}
		if resp == "" && respCol >= 0 {
			resp = cellAt(respCol)
		}
		if bound == "" && boundCol >= 0 {
			bound = cellAt(boundCol)
		}
		// 名称列本身写成「PBC-001 设备与物联域」时拆出编号与名称。
		if m := brdPBCIDRe.FindStringSubmatch(name); m != nil {
			if explicitID == "" {
				explicitID = brdNormalizePBCID("PBC-" + m[1])
			}
			name = strings.TrimSpace(m[2])
		}
		name = strings.TrimSpace(name)
		if name == "" {
			return ADPBC{}, false
		}
		return ADPBC{ID: explicitID, Name: name, Responsibility: resp, Boundary: bound}, true
	}

	// 列表项：「PBC-001 设备与物联域：负责设备台账、物模型与运行告警」或「设备与物联域：负责…」
	line := strings.TrimSpace(text)
	if line == "" {
		return ADPBC{}, false
	}
	explicitID := ""
	if m := brdPBCIDRe.FindStringSubmatch(line); m != nil {
		explicitID = brdNormalizePBCID("PBC-" + m[1])
		line = strings.TrimSpace(m[2])
	}
	name, resp := line, ""
	for _, sep := range []string{"：", ":"} {
		if idx := strings.Index(line, sep); idx > 0 {
			name = strings.TrimSpace(line[:idx])
			resp = strings.TrimSpace(line[idx+len(sep):])
			break
		}
	}
	if name == "" {
		return ADPBC{}, false
	}
	return ADPBC{ID: explicitID, Name: name, Responsibility: resp}, true
}

// brdSubjectCandidate 取条目里冒号/括号之前的主体名。fromPrefix 表示真的遇到
// 了分隔符并截出了前缀；列表里的裸名字（没有冒号）也接受。
func brdSubjectCandidate(b *brdBlock, text string) (string, bool) {
	name := strings.TrimSpace(b.Title)
	if name != "" {
		// 表格行的首列本身可能带「名称：说明」，仍按分隔符截一次。
		if candidate, ok := brdCutSubjectPrefix(name); ok {
			return candidate, true
		}
		return name, true
	}
	if candidate, ok := brdCutSubjectPrefix(text); ok {
		return candidate, true
	}
	name = strings.TrimSpace(text)
	// 没有分隔符时，列表项只接受短名称（裸角色名）；过长的交给调用方判为不确定。
	return name, false
}

// brdCutSubjectPrefix 在最早的「名称 + 说明」分隔符处截出前缀。
//
// 必须取最早出现的分隔符而不是按分隔符种类逐个试：「承包商（施工方）：负责」
// 同时有括号和冒号，按种类先找冒号会得到「承包商（施工方）」而不是「承包商」。
func brdCutSubjectPrefix(s string) (string, bool) {
	s = strings.TrimSpace(s)
	cut := -1
	for _, sep := range []string{"：", ":", "（", "(", "—", "-", "，", ","} {
		if i := strings.Index(s, sep); i > 0 && (cut < 0 || i < cut) {
			cut = i
		}
	}
	if cut > 0 {
		return strings.TrimSpace(s[:cut]), true
	}
	return "", false
}

// brdScenarioName 取场景名：列表条目优先用冒号前的阶段名（如「认知」「留房」），
// 其余沿用首句截断。顺序由场景 ID 与来源行保留，不在这里重排。
func brdScenarioName(b *brdBlock, text string) string {
	if b != nil && (b.Kind == "list" || b.Kind == "table_row") {
		if prefix, ok := brdCutSubjectPrefix(text); ok && prefix != "" && utf8.RuneCountInString(prefix) <= 24 {
			return prefix
		}
	}
	return brdFactTitle(b, text)
}

// brdLineRange / brdSnippet 是给待确认问题的定位与截断说明。
func brdLineRange(src *ADSourceLoc) string {
	if src == nil {
		return ""
	}
	switch {
	case src.LineStart > 0 && src.LineEnd > src.LineStart:
		return fmt.Sprintf("第 %d-%d 行", src.LineStart, src.LineEnd)
	case src.LineStart > 0:
		return fmt.Sprintf("第 %d 行", src.LineStart)
	}
	return ""
}

func brdSnippet(s string, maxRunes int) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	rs := []rune(s)
	if len(rs) > maxRunes {
		return string(rs[:maxRunes]) + "…"
	}
	return s
}

// brdActionRe 认「角色 + 动作」句式：主语必须以角色后缀结尾，紧跟一个动作词。
//
// 与「任意 2-6 字 + 动作」的写法相比，这条要求牺牲了覆盖率换来精确率：
// 「承包商重新提交」这种中间插了副词的句子不会命中，但「完工后需验收」
// 「订单生成结算单」这类业务描述也不会被误判成角色缺失。覆盖不到的说法会
// 连同动作词清单一起写进文档（docs/brd-fact-extraction.md），不假装覆盖全。
//
// 主语最多带 10 个字前缀，覆盖「平台管理员」「换热站运行主管」这类带前置修饰的
// 职位；前缀非贪婪，所以「监理签署」取到的就是「监理」而不是更长的片段。
var brdActionRe = regexp.MustCompile(
	`([\p{Han}A-Za-z]{0,10}?(?:` + strings.Join(brdRoleDetectable, "|") + `))(` +
		strings.Join(brdActionWords, "|") + `)`,
)

// brdRoleDetectable 是 ACTOR_UNRESOLVED 判据里允许出现在主语里的角色词。
//
// 在 brdRoleSuffix 之外补上「财务/客服」这类可独立成词的岗位；但排除
// 「平台」「系统」——它们当主语时说的是系统行为，不是某个人的动作，
// 报成缺角色会把每条非功能需求都标红。
var brdRoleDetectable = func() []string {
	out := append([]string{}, brdRoleSuffix...)
	for _, w := range brdRoleStandalone {
		switch w {
		case "平台", "系统":
			continue
		}
		out = append(out, w)
	}
	// 长的先匹配，避免「管理员」被「员」抢先切成半截。
	sort.SliceStable(out, func(i, j int) bool { return len(out[i]) > len(out[j]) })
	return out
}()

// brdActionWords 是认得出的动作词。
//
// 只收「明确由人执行」的动作：系统内部的数据流转（生成、同步、计算）不收，
// 否则「订单生成结算单」这类句子会被当成缺角色。「申请」也不收——它在业务
// 文档里绝大多数是名词（完工申请、采购申请），收了会把「采购申请需审批」
// 读成「采购」这个角色在申请。清单同步写进文档。
var brdActionWords = []string{
	"提交", "审批", "审核", "验收", "录入", "查看", "派发", "驳回", "发起", "确认",
	"修改", "删除", "支付", "开票", "对账", "巡检", "报修", "受理", "派单", "回访",
	"结算", "登记", "归档", "查询", "导出", "导入", "分配", "复核", "签署", "评价",
	"关闭", "撤回", "退回", "上报", "维护", "配置", "授权", "登录", "签收",
}

// brdClauses 按中文标点切句，供逐句找「角色+动作」。
func brdClauses(text string) []string {
	splitter := func(r rune) bool {
		switch r {
		case '，', '。', '；', ';', ',', '！', '!', '？', '?', '、', '\n', '：', ':':
			return true
		}
		return false
	}
	return strings.FieldsFunc(text, splitter)
}

// brdActorMentions 从一段文本里找出「角色 + 动作」句的执行者。
//
// 返回按出现顺序去重的执行者名。只认角色后缀 + 动作词紧邻的写法，因此
// 「由运行主管验收」「运行主管验收」都能命中，「完工后需验收」不会。
func brdActorMentions(text string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, clause := range brdClauses(text) {
		for _, m := range brdActionRe.FindAllStringSubmatch(clause, -1) {
			name := strings.TrimSpace(m[1])
			// 「完工后由运行主管验收」这类把施动标记放在主语前的写法：截到「由」之后，
			// 否则报出去的角色名会带着「完工后由」这种不属于名字的片段。
			if i := strings.LastIndex(name, "由"); i >= 0 && i+len("由") < len(name) {
				name = strings.TrimSpace(name[i+len("由"):])
			}
			// 「系统应允许业务人员查看」这类把系统情态词嵌在主语前面的写法：
			// 截到最后一个情态词之后，报出去的是「业务人员」而不是一整句。
			for _, sep := range []string{"允许", "支持", "需要", "应该", "应", "必须", "需", "让"} {
				if i := strings.LastIndex(name, sep); i >= 0 && i+len(sep) < len(name) {
					if tail := strings.TrimSpace(name[i+len(sep):]); tail != "" {
						name = tail
					}
					break
				}
			}
			// 主语前缀里如果还嵌着另一个角色后缀（「换热站运行主管」取全名），
			// 这里保留全名：登记表里有「运行主管」时由调用方做包含匹配。
			if name == "" || seen[name] || brdLooksLikeEntity(name) {
				continue
			}
			seen[name] = true
			out = append(out, name)
		}
	}
	return out
}

// brdResolveActors 把动作句里的执行者对上已登记的角色，并报告没登记的执行者。
//
// 对不上时只做一次包含匹配（「换热站运行主管」包含已登记的「运行主管」），
// 仍对不上且看起来像角色、也不像业务实体的，报 ACTOR_UNRESOLVED。这是
// issue 里「BRD 写了运行主管验收、模型只识别承包商」那条确定性的一半：
// 不依赖模型，只靠角色登记表与动作句。
func brdResolveActors(facts *BRDFacts, actorIndex map[string]string,
	red *brdRedactor, issues *designCollector) {
	reported := map[string]bool{}
	mentions := map[string]bool{}

	// 按名称长度降序、同长按字典序确定性排列角色，避免 map 随机遍历在包含匹配时产生抖动。
	actorNames := make([]string, 0, len(actorIndex))
	for name := range actorIndex {
		actorNames = append(actorNames, name)
	}
	sort.Slice(actorNames, func(i, j int) bool {
		ri, rj := utf8.RuneCountInString(actorNames[i]), utf8.RuneCountInString(actorNames[j])
		if ri != rj {
			return ri > rj
		}
		return actorNames[i] < actorNames[j]
	})

	scan := func(text string, lineStart int) {
		for _, subject := range brdActorMentions(text) {
			matched := false
			for _, name := range actorNames {
				if subject == name || strings.Contains(subject, name) || strings.Contains(name, subject) {
					mentions[name] = true
					matched = true
					break
				}
			}
			if matched || !brdLooksLikeRole(subject) {
				continue
			}
			key := subject + "\x00" + fmt.Sprint(lineStart)
			if reported[key] {
				continue
			}
			reported[key] = true
			safe := red.redact(subject)
			issues.add(ADSeverityWarn, CodeBRDActorUnresolved, fmt.Sprintf("brd:line-%d", lineStart),
				fmt.Sprintf("第 %d 行的动作句里出现执行者「%s」，但角色章节没有登记它", lineStart, safe),
				"在「角色/参与方」章节补上这个角色；若它其实是业务实体而不是人，改成主谓明确的人称写法")
			// 不猜权限主体：未登记的执行者只提待确认问题，不自动补一个角色。
			facts.OpenQuestions = append(facts.OpenQuestions, brdOpenQuestion(
				len(facts.OpenQuestions)+1,
				fmt.Sprintf("第 %d 行的动作句里出现执行者「%s」，但角色章节没有登记它。请确认它是不是角色、名称是什么、拥有什么权限范围；未确认前不把它当作权限主体。", lineStart, safe),
				&ADSourceLoc{Anchor: fmt.Sprintf("L%d-L%d", lineStart, lineStart), LineStart: lineStart, LineEnd: lineStart},
				nil, false))
		}
	}

	for _, s := range facts.Scenarios {
		line := 0
		if s.Source != nil {
			line = s.Source.LineStart
		}
		scan(s.Goal, line)
	}
	for _, r := range facts.Requirements {
		line := 0
		if r.Source != nil {
			line = r.Source.LineStart
		}
		scan(r.Text, line)
	}

	// 场景回填 ActorIDs：按确定性排序后的角色表遍历，保证输出完全稳定。
	for i := range facts.Scenarios {
		ids := []string{}
		for _, name := range actorNames {
			if mentions[name] && strings.Contains(facts.Scenarios[i].Goal, name) {
				ids = append(ids, actorIndex[name])
			}
		}
		sort.Strings(ids)
		if len(ids) > 0 {
			facts.Scenarios[i].ActorIDs = ids
		}
	}
}

// brdLinkScenarioRequirements 把场景连到需求：只用明确的词面重叠（去掉标点后
// 场景标题出现在需求正文里，或反之），并至少要求 4 个连续汉字相同。
//
// 为什么这么保守：语义相似度属于模型判断，正则做不了；硬连会把「缴费」连到
// 「缴费通知发送失败率」这种不相干的需求上，追溯链一旦错就是错的证据。
func brdLinkScenarioRequirements(facts *BRDFacts) {
	for i := range facts.Scenarios {
		name := brdNormalizeForKey(facts.Scenarios[i].Name)
		if utf8.RuneCountInString(name) < 4 {
			continue
		}
		ids := []string{}
		for _, r := range facts.Requirements {
			if strings.Contains(brdNormalizeForKey(r.Text), name) ||
				strings.Contains(brdNormalizeForKey(r.Title), name) {
				ids = append(ids, r.ID)
			}
		}
		if len(ids) > 0 {
			facts.Scenarios[i].RequirementIDs = ids
		}
	}
}

// brdNormalizeForKey 去掉空白与标点，只留汉字字母数字：比较「同一句话」用。
func brdNormalizeForKey(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r == ' ' || r == '\t' || r == '\n' || r == '\u3000' {
			continue
		}
		if strings.ContainsRune("，。；：、！？!?;:,.\"'“”‘’（）()【】[]《》<>…—-", r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// brdConflictKey 取「同一件事」的比较键：正文第一个分句归一化后的写法。
//
// 为什么不用整条正文：两处冲突通常只在后半句不同（「超过三次后由承包商重新提交」
// 对「超过三次后直接关闭」），整条比较永远不相等。取第一个分句比较，恰好是
// 主题句；两边分句一致而全文不同，才是「同一件事两种说法」。
func brdConflictKey(r *ADRequirement) string {
	clauses := brdClauses(r.Text)
	if len(clauses) == 0 {
		return brdNormalizeForKey(r.Title)
	}
	return brdNormalizeForKey(clauses[0])
}

// brdReportConflicts 找出「同一件事在两处写了不同说法」。
//
// 判据是确定性的：两条需求的标题归一化后相同、正文归一化后不同。标题相同而
// 正文不同，说明材料在两处都在讲同一件事却各写了一遍——这正是需要人拍板的情形。
// 两条都保留（谁对谁错不由解析器判定），另提一条 OpenQuestion 指向两者。
func brdReportConflicts(facts *BRDFacts, issues *designCollector) {
	type first struct {
		id, text string
	}
	seen := map[string]first{}
	dupes := map[string]bool{}

	for i := range facts.Requirements {
		r := &facts.Requirements[i]
		key := brdConflictKey(r)
		if key == "" {
			continue
		}
		prev, ok := seen[key]
		if !ok {
			seen[key] = first{id: r.ID, text: brdNormalizeForKey(r.Text)}
			continue
		}
		if prev.text == brdNormalizeForKey(r.Text) {
			if !dupes[key] {
				dupes[key] = true
				issues.add(ADSeverityWarn, CodeBRDRequirementDuplicate,
					fmt.Sprintf("requirements[%d]", i),
					fmt.Sprintf("需求 %s 与 %s 的内容逐字重复", prev.id, r.ID),
					"保留一条即可；如果两处其实说的不是同一件事，请把标题写明区别", prev.id, r.ID)
			}
			continue
		}
		issues.add(ADSeverityWarn, CodeBRDRequirementConflict,
			fmt.Sprintf("requirements[%d]", i),
			fmt.Sprintf("需求 %s 与 %s 标题相同但正文不同，材料在两处说法不一致", prev.id, r.ID),
			"请业务方确认以哪一处为准；解析器不替你选，两条都保留", prev.id, r.ID)
		facts.OpenQuestions = append(facts.OpenQuestions, brdOpenQuestion(
			len(facts.OpenQuestions)+1,
			fmt.Sprintf("材料对同一件事（%s）写了两处不同说法：%s 与 %s。请确认以哪一处为准，或说明两者的适用条件。",
				r.Title, prev.id, r.ID),
			r.Source, []string{prev.id, r.ID}, false))
	}
}

// brdReportMissingAcceptanceActors 找「需要验收/审批，但没写由谁做」。
//
// 任务书要求：这种情况产出 OpenQuestion，不要猜角色。所以这里只判两件事：
// 句子里有没有验收/审批类动作，以及同一句或前后句有没有出现已登记角色或
// 「由 X 验收」的写法。两件都判不了才算缺口。
func brdReportMissingAcceptanceActors(facts *BRDFacts, issues *designCollector) {
	actors := map[string]bool{}
	for _, a := range facts.Actors {
		actors[a.Name] = true
	}
	acceptWords := []string{"验收", "审批", "审核", "复核", "签署"}
	seen := map[int]bool{}

	check := func(text string, src *ADSourceLoc) {
		if src == nil || seen[src.LineStart] {
			return
		}
		hasAccept := false
		for _, w := range acceptWords {
			if strings.Contains(text, w) {
				hasAccept = true
				break
			}
		}
		if !hasAccept {
			return
		}
		// 已经写了执行者：句子里出现「角色 + 动作」，或直接出现已登记角色名。
		if len(brdActorMentions(text)) > 0 {
			return
		}
		for name := range actors {
			if strings.Contains(text, name) {
				return
			}
		}
		seen[src.LineStart] = true
		issues.add(ADSeverityConfirm, CodeBRDAcceptanceActorMissing,
			fmt.Sprintf("brd:line-%d", src.LineStart),
			fmt.Sprintf("第 %d 行提到验收/审批，但没有写明由谁负责", src.LineStart),
			"补上验收角色与权限；这一步不猜，缺角色就拦住后续有角色起点的时序与权限设计")
		facts.OpenQuestions = append(facts.OpenQuestions, brdOpenQuestion(
			len(facts.OpenQuestions)+1,
			fmt.Sprintf("材料提到验收/审批（第 %d 行），但没有说明谁有验收权。请确认验收角色及其权限范围。", src.LineStart),
			&ADSourceLoc{File: src.File, Section: src.Section, Anchor: src.Anchor,
				LineStart: src.LineStart, LineEnd: src.LineEnd},
			nil, false))
	}

	for _, r := range facts.Requirements {
		check(r.Text, r.Source)
	}
	for _, s := range facts.Scenarios {
		check(s.Goal, s.Source)
	}
}

// brdOpenQuestion 造一条待确认问题；ID 由调用方按追加序号给。
func brdOpenQuestion(seq int, question string, src *ADSourceLoc, refs []string, blocks bool) ADOpenQuestion {
	return ADOpenQuestion{
		ID:                  ADStableID(ADPrefixOpenQuestion, seq),
		Question:            question,
		Refs:                refs,
		BlocksAuthorization: blocks,
		ADMeta: ADMeta{
			Provenance:     ADProvenanceOpenQuestion,
			DecisionStatus: ADDecisionOpen,
			Source:         src,
		},
	}
}

// ---------- 来源校验 ----------

// ValidateBRDSources 校验一组事实的来源定位是否指得到原文。
//
// 判四件事，任一不满足即 BRD_SOURCE_NOT_FOUND（block）：
//   - Source 存在（source_fact 的事实不能没有来源；derived/open_question 允许）；
//   - 章节标题在原文的某个标题行里出现过；
//   - 行号区间落在 1..行数 内且起点不大于终点；
//   - 起点行的原文在脱敏后包含 Source.Quote（引文截断到 120 字符，见 BRDQuoteLimit）。
//
// 这是纯函数：只读传入的 md 与 facts，不查外部状态。
func ValidateBRDSources(md string, facts BRDFacts) []DesignIssue {
	lines := brdSplitLines(md)
	headings := map[string]bool{}
	for _, line := range lines {
		m := brdHeadingRe.FindStringSubmatch(strings.TrimRight(line, " \t"))
		if m == nil {
			continue
		}
		if t := brdCleanInline(m[2]); t != "" {
			headings[t] = true
		}
	}
	issues := newDesignCollector()
	red := newBRDRedactor(true)

	// isFact=true 的条目声明自己是「材料里明确写了的事实」，必须带来源。
	// 待确认问题不在此列：它描述的是材料里没有的东西，可以只有原文出处，
	// 也可以连出处都没有（例如整份材料缺需求）。
	type item struct {
		path   string
		id     string
		src    *ADSourceLoc
		isFact bool
	}
	var all []item
	for i, r := range facts.Requirements {
		all = append(all, item{fmt.Sprintf("requirements[%d]", i), r.ID, r.Source, r.Provenance == ADProvenanceSourceFact})
	}
	for i, r := range facts.Actors {
		all = append(all, item{fmt.Sprintf("actors[%d]", i), r.ID, r.Source, r.Provenance == ADProvenanceSourceFact})
	}
	for i, r := range facts.ExternalSystems {
		all = append(all, item{fmt.Sprintf("externalSystems[%d]", i), r.ID, r.Source, r.Provenance == ADProvenanceSourceFact})
	}
	for i, r := range facts.PBCBoundaries {
		all = append(all, item{fmt.Sprintf("pbcBoundaries[%d]", i), r.ID, r.Source, r.Provenance == ADProvenanceSourceFact})
	}
	for i, r := range facts.Scenarios {
		all = append(all, item{fmt.Sprintf("scenarios[%d]", i), r.ID, r.Source, r.Provenance == ADProvenanceSourceFact})
	}
	for i, r := range facts.BusinessRules {
		all = append(all, item{fmt.Sprintf("businessRules[%d]", i), r.ID, r.Source, r.Provenance == ADProvenanceSourceFact})
	}
	for i, r := range facts.OpenQuestions {
		all = append(all, item{fmt.Sprintf("openQuestions[%d]", i), r.ID, r.Source, false})
	}

	for _, it := range all {
		if it.src == nil {
			if it.isFact {
				issues.add(ADSeverityBlock, CodeBRDSourceNotFound, it.path+".source",
					it.id+" 缺少来源定位", "source_fact 的事实必须写出处：至少给章节标题与行号区间", it.id)
			}
			continue
		}
		if title := strings.TrimSpace(it.src.Section); title != "" && !headings[title] {
			issues.add(ADSeverityBlock, CodeBRDSourceNotFound, it.path+".source.section",
				fmt.Sprintf("%s 的来源章节《%s》不在原文的标题里", it.id, title),
				"章节标题必须逐字等于原文某个标题；改了标题就重新解析", it.id)
		}
		start, end := it.src.LineStart, it.src.LineEnd
		// 没写行号区间就不按区间判：章节级出处（例如待确认问题只点到某一节）
		// 依然是有效定位，不能因为「没细化到行」就判它指不到原文。
		if start == 0 && end == 0 {
			continue
		}
		if start < 1 || end < start || end > len(lines) {
			issues.add(ADSeverityBlock, CodeBRDSourceNotFound, it.path+".source",
				fmt.Sprintf("%s 的来源行号区间 %d-%d 超出原文范围（共 %d 行）", it.id, start, end, len(lines)),
				"行号从 1 起且必须落在原文内；区间起点不能大于终点", it.id)
			continue
		}
		if quote := strings.TrimSpace(it.src.Quote); quote != "" {
			lineText := red.redact(strings.TrimSpace(lines[start-1]))
			if !strings.Contains(lineText, quote) {
				issues.add(ADSeverityBlock, CodeBRDSourceNotFound, it.path+".source.quote",
					fmt.Sprintf("%s 的来源引文在第 %d 行找不到", it.id, start),
					"引文必须是起始行原文的一部分（脱敏后逐字匹配）；手改来源后要重新核对", it.id)
			}
		}
	}
	return issues.out
}

// ---------- 与 T1 模型接线 ----------

// BRDFactsADContract 把业务事实填进 ADContract 的业务事实五块。
//
// 其余各块（领域、PBC、聚合、表、接口、事件、时序、AT）一律留空：它们不是这一阶段
// 的产出，留空表示「判不了」，而不是「没有」。schemaVersion 按 T1 的写库规则标记，
// 因为这里确实写入了 v2 各块。
func BRDFactsADContract(f BRDFacts) ADContract {
	// 外部系统单列在 BRDFacts.ExternalSystems；进契约时按 Actor.Kind=system 登记，
	// 与业务角色区分开，同时满足场景/接口对它们的引用校验。
	actors := append([]ADActor{}, f.Actors...)
	for _, ext := range f.ExternalSystems {
		if ext.Kind == "" {
			ext.Kind = "system"
		}
		actors = append(actors, ext)
	}
	c := ADContract{
		Requirements:  f.Requirements,
		Actors:        actors,
		Scenarios:     f.Scenarios,
		BusinessRules: f.BusinessRules,
		OpenQuestions: f.OpenQuestions,
	}
	if len(f.PBCBoundaries) > 0 {
		c.PBCs = append([]ADPBC(nil), f.PBCBoundaries...)
	}
	return StampADSchemaVersion(c)
}

// ValidateBRDFactsDesign 把业务事实填进契约后跑 T1 的结构层校验。
//
// 本阶段从不产出 PBC / 聚合 / 表，因此这里判的全是「业务事实五块自己有没有
// 制造结构问题」：缺 ID、ID 重复、场景引用了未登记的参与者或需求。调用方在
// 落账前跑一遍，确认解析器没有自己造出阻断项。
func ValidateBRDFactsDesign(f BRDFacts) []DesignIssue {
	return ValidateADDesignModel(BRDFactsADContract(f))
}

// sortDesignIssues 按 code / path / text 稳定排序，与 ValidateADDesignModel 同口径。
func sortDesignIssues(in []DesignIssue) []DesignIssue {
	out := make([]DesignIssue, len(in))
	copy(out, in)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Code != out[j].Code {
			return out[i].Code < out[j].Code
		}
		if out[i].Path != out[j].Path {
			return out[i].Path < out[j].Path
		}
		return out[i].Text < out[j].Text
	})
	return out
}
