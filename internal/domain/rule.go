package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// 本文件是 ISS-16 的企业规则库实体：口径 / 环境约束 / 操作约束 / 反例四类规则，
// 每条规则带出处 dispatch、逐版提案，人审后才生效。
//
// 为什么规则要版本化而不是就地改写：Agent 的输出事后要能回答「当时用的是哪版规则」。
// 就地改写会让同一句口径在不同时间指向不同内容，同版本就无法复现（宪法 III）。
//
// 为什么生效必须人审：写规则等于改 Agent 的行为。Agent 能把「这里该有一条规则」
// 摆出来（提案），但不能替企业决定什么算对（宪法 V）。复议直接复用 ISS-10 的 L2 拍板：
// 事实类型仍是 decision.requested / decision.resolved，判据仍是 DecisionRecord.AcceptResolve
// （只有 L2、只有四种工作台角色、必须写理由），不另造第二套审批。
//
// 出处 dispatch 是硬条件：没有出处的规则说不清「凭什么定这条」，
// 它连提案都发不出，更不会被读成一个可生效的版本。

// 规则分类。取值与前端经验卡的分组一一对应，改名等于改交付语义。
const (
	RuleCategoryCaliber        = "caliber"        // 口径：什么算对、怎么算
	RuleCategoryEnvironment    = "environment"    // 环境约束：在哪能跑、依赖什么
	RuleCategoryOperation      = "operation"      // 操作约束：先做什么、不许做什么
	RuleCategoryCounterexample = "counterexample" // 反例：这样做过、结果错了
)

// 规则状态。草稿 = 有提案无生效版本；生效 = 有当前生效版本；已回滚 = 生效版本被撤销且无更早版本可回。
const (
	RuleStateDraft      = "draft"
	RuleStateActive     = "active"
	RuleStateRolledBack = "rolledback"
	// RuleVersionReplaced 只用于版本级状态：曾经生效、随后被新版本替换。
	// 它既不是当前生效版本，也没有被谁回滚过——把它记成已回滚会篡改「谁回滚了什么」。
	RuleVersionReplaced = "replaced"
)

// maxRuleText 与决策问题同一量级：规则是给人读的一句话，不是文档。
// 正文超过这个长度说明该拆成多条，否则经验卡上一条也读不完。
const maxRuleText = 2000

var ruleCategoryNames = map[string]string{
	RuleCategoryCaliber:        "口径",
	RuleCategoryEnvironment:    "环境约束",
	RuleCategoryOperation:      "操作约束",
	RuleCategoryCounterexample: "反例",
}

// ruleCategories 是固定的分组顺序。经验卡按这个顺序排，跨页面看到的顺序一致。
var ruleCategories = []string{
	RuleCategoryCaliber, RuleCategoryEnvironment, RuleCategoryOperation, RuleCategoryCounterexample,
}

var ruleKeyPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,127}$`)

func ValidRuleCategory(category string) bool {
	_, ok := ruleCategoryNames[category]
	return ok
}

func RuleCategoryName(category string) string { return ruleCategoryNames[category] }

func RuleCategories() []string {
	out := make([]string, len(ruleCategories))
	copy(out, ruleCategories)
	return out
}

// RuleRequest 是一次规则提案（写入账本前先过这里）。
//
// ProjectID 由服务端按路由里的项目补齐，不在请求体里可选：同一条规则不属于两个项目。
// Version 不在这里：版本由服务端按已有提案递增，提案方不能跳版或覆盖旧版。
type RuleRequest struct {
	ProjectID  string `json:"projectId"`
	ID         string `json:"id"`
	Category   string `json:"category"`
	Text       string `json:"text"`
	DispatchID string `json:"dispatchId"`
}

// ValidDispatch 判出处 dispatch 是否写了。
//
// 单独一个判据，是因为它同时被「能不能提案」和「能不能生效」用到：
// 提案时缺失直接拒绝；重放时若遇到一条没有出处的旧事实，它永远不可激活。
func (r RuleRequest) ValidDispatch() bool { return dispatchID.MatchString(r.DispatchID) }

func (r RuleRequest) Validate() error {
	if !ruleKeyPattern.MatchString(r.ID) {
		return errors.New("规则标识需为 1 到 128 字节的字母数字标识")
	}
	if !ValidRuleCategory(r.Category) {
		return fmt.Errorf("规则分类只能是口径 / 环境约束 / 操作约束 / 反例，收到 %q", r.Category)
	}
	text := strings.TrimSpace(r.Text)
	if text == "" {
		return errors.New("规则正文不能为空")
	}
	if len([]rune(text)) > maxRuleText {
		return fmt.Errorf("规则正文超过 %d 字，请拆成多条", maxRuleText)
	}
	if strings.TrimSpace(r.ProjectID) == "" {
		return errors.New("规则必须归属一个项目")
	}
	if strings.TrimSpace(r.DispatchID) == "" || !r.ValidDispatch() {
		return errors.New("规则必须带出处 dispatch：没有出处的规则说不清凭什么定这条")
	}
	return nil
}

// Text 是去掉首尾空白后的正文。提案与重放都用它，避免两端算出不同的 digest。
func (r RuleRequest) Body() string { return strings.TrimSpace(r.Text) }

// Digest 是这条提案的内容摘要。证据、版本比对都认它：同 id 同版本必须是同一份内容。
//
// 用长度前缀拼接而不是 JSON：字段里出现分隔符不会串位，数字和字符串也不会混淆。
func (r RuleRequest) Digest() string {
	h := sha256.New()
	fmt.Fprintf(h, "%d:%s%d:%s%d:%s%d:%s%d:%s",
		len(r.ProjectID), r.ProjectID, len(r.ID), r.ID, len(r.Category), r.Category,
		len(r.Body()), r.Body(), len(r.DispatchID), r.DispatchID)
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

// EvidenceID 是拍板证据里指向「这条规则的这一版」的标识。
// 形状受 DecisionEvidence 的标识约束（字母数字与 ._:-），所以用冒号而不是斜杠。
func (r RuleRequest) EvidenceID(version int) string {
	return r.ID + ":v" + strconv.Itoa(version)
}

// RuleVersionRecord 是规则的一版提案及其生效轨迹。字段全部来自事实。
type RuleVersionRecord struct {
	Version        int    `json:"version"`
	Category       string `json:"category"`
	Text           string `json:"text"`
	DispatchID     string `json:"dispatchId"`
	Digest         string `json:"digest"`
	State          string `json:"state"`
	DecisionID     string `json:"decisionId,omitempty"`
	ProposedBy     string `json:"proposedBy"`
	ProposedAt     string `json:"proposedAt"`
	ActivatedBy    string `json:"activatedBy,omitempty"`
	ActivatedAt    string `json:"activatedAt,omitempty"`
	RolledBackBy   string `json:"rolledBackBy,omitempty"`
	RolledBackAt   string `json:"rolledBackAt,omitempty"`
	RollbackReason string `json:"rollbackReason,omitempty"`
	// RollbackTo 记录回滚后回到哪一版（0 表示没有更早的生效版本可回）。
	RollbackTo int `json:"rollbackTo,omitempty"`
}

// RuleRecord 是账本重放出来的一条规则：最新提案、版本列表与当前生效版本。
type RuleRecord struct {
	ID        string `json:"id"`
	ProjectID string `json:"projectId"`
	// Category / Text / DispatchID 取当前生效版本；没有生效版本时取最新提案，
	// 便于经验卡把「候选」也按分类摆出来。
	Category         string              `json:"category"`
	Text             string              `json:"text"`
	DispatchID       string              `json:"dispatchId"`
	State            string              `json:"state"`
	EffectiveVersion int                 `json:"effectiveVersion"`
	Versions         []RuleVersionRecord `json:"versions"`
}

func (r RuleRecord) FindVersion(version int) *RuleVersionRecord {
	for i := range r.Versions {
		if r.Versions[i].Version == version {
			return &r.Versions[i]
		}
	}
	return nil
}

// Latest 是最新一版提案。版本号只增不减，所以最后一版就是最新的。
func (r RuleRecord) Latest() *RuleVersionRecord {
	if len(r.Versions) == 0 {
		return nil
	}
	return &r.Versions[len(r.Versions)-1]
}

// Effective 是当前生效版本；没有生效版本时返回 nil。
func (r RuleRecord) Effective() *RuleVersionRecord {
	if r.EffectiveVersion == 0 {
		return nil
	}
	return r.FindVersion(r.EffectiveVersion)
}

// NextVersion 是新提案应得的版本号。
func (r RuleRecord) NextVersion() int { return len(r.Versions) + 1 }

// AcceptActivate 判这一版能不能被激活。
//
// 三条硬规则收在一处：只有真人角色能激活；版本必须存在且仍处草稿；
// 该版本的出处 dispatch 必须完整（缺出处的规则不可生效）。
// 拍板证据是否指向这一版由 ApprovesRule 另判——两者分开，
// 是因为「谁有权」与「凭什么」是两个问题，混在一起后错误信息就说不清是哪一条不过。
//
// 允许在已有生效版本时激活新版本：上一版转成「已替换」，回滚新版本就回到它。
// 这不是「后者覆盖前者」——上一版的事实与内容一条不动，只是不再是当前生效版本；
// 回滚链（RollbackTarget）据此能一路退回去。
func (r RuleRecord) AcceptActivate(version int, actor string) error {
	if !HumanDecisionActor(actor) {
		return fmt.Errorf("规则生效只能由服务端会话里的真人角色落账，%q 不是工作台角色", actor)
	}
	record := r.FindVersion(version)
	if record == nil {
		return fmt.Errorf("规则 %s 没有第 %d 版", r.ID, version)
	}
	if record.State != RuleStateDraft {
		return fmt.Errorf("规则 %s 第 %d 版当前是 %s，不能再激活", r.ID, version, record.State)
	}
	if strings.TrimSpace(record.DispatchID) == "" {
		return fmt.Errorf("规则 %s 第 %d 版没有出处 dispatch，不可激活", r.ID, version)
	}
	return nil
}

// AcceptRollback 判这一版能不能被回滚：只有真人能回滚，且只能回滚当前生效版本。
//
// 为什么只允许回滚当前生效版本：回滚是一条「撤销」事实，撤销一个不是现在的版本，
// 读出来的结果与人的意图对不上——那会变成「看向别处的撤销」。
func (r RuleRecord) AcceptRollback(version int, actor, reason string) error {
	if !HumanDecisionActor(actor) {
		return fmt.Errorf("规则回滚只能由服务端会话里的真人角色落账，%q 不是工作台角色", actor)
	}
	if r.EffectiveVersion == 0 {
		return errors.New("这条规则当前没有生效版本，无需回滚")
	}
	if r.EffectiveVersion != version {
		return fmt.Errorf("只能回滚当前生效的第 %d 版，收到第 %d 版", r.EffectiveVersion, version)
	}
	if strings.TrimSpace(reason) == "" {
		return errors.New("回滚必须写明理由")
	}
	return nil
}

// RollbackTarget 是回滚某一版之后应回到的版本。
//
// 判据是「激活历史里、这一版之前最近的一个没有被回滚过的版本」。
// 不做「减一」：版本号连续不代表都生效过（提案可以一版都没批），
// 也不做「找最新一条激活事实」：那一版可能已经被别人回滚过，回过去就是把撤销当成重做。
func (r RuleRecord) RollbackTarget(version int) int {
	position := -1
	for i := range r.Versions {
		if r.Versions[i].Version == version {
			position = i
			break
		}
	}
	if position < 0 {
		return 0
	}
	for i := position - 1; i >= 0; i-- {
		switch r.Versions[i].State {
		case RuleStateActive, RuleVersionReplaced:
			return r.Versions[i].Version
		}
	}
	return 0
}

// ApprovesRule 判一条已决的 L2 是不是为这一版规则拍的板。
//
// 复用 DecisionRecord：结论必须是 resolved + approved，拍板人必须是真人，
// 证据必须指向这一版（标识与摘要都对得上）。少了任何一条，
// 「人审后生效」就退化成一个可以借旧结论放行的动作。
func (d DecisionRecord) ApprovesRule(rule RuleRecord, version int) error {
	if d.Level != DecisionLevelApprove {
		return fmt.Errorf("%s 决策不能批准规则生效：只有 L2 拍板算人审", d.Level)
	}
	if d.State != DecisionResolved || d.Resolution != DecisionApproved {
		return errors.New("规则生效需要一条已批准（approved）的 L2 结论")
	}
	if !HumanDecisionActor(d.By) {
		return fmt.Errorf("规则生效的拍板人必须是工作台角色，%q 不是", d.By)
	}
	record := rule.FindVersion(version)
	if record == nil {
		return fmt.Errorf("规则 %s 没有第 %d 版", rule.ID, version)
	}
	evidenceID := rule.ID + ":v" + strconv.Itoa(record.Version)
	for _, e := range d.Evidence {
		if e.Kind == "artifact" && e.ID == evidenceID && e.Digest == record.Digest {
			return nil
		}
	}
	return fmt.Errorf("拍板证据没有指向规则 %s 第 %d 版（%s）", rule.ID, version, record.Digest)
}

// RuleBinding 是 prompt 里记下的「这一版规则参与过本轮推理」。
//
// 只存标识、分类与版本，不存正文：正文已经在提案事实里，prompt 印记再抄一遍
// 只会让账本变胖，且两处正文迟早不一致。出处 dispatch 一起带上，
// 事后凭印记就能回到「这条规则从哪次作业来」。
type RuleBinding struct {
	ID         string `json:"id"`
	Category   string `json:"category"`
	Version    int    `json:"version"`
	DispatchID string `json:"dispatchId"`
}

// RuleStamp 是一轮 prompt 用到的规则版本集合（含摘要，用于核对没被篡改）。
type RuleStamp struct {
	Rules  []RuleBinding `json:"rules,omitempty"`
	Digest string        `json:"digest,omitempty"`
}

// NewRuleStamp 按标识排序后算摘要。空集合返回零值：没有规则就是没有印记，
// 而不是「一个空集合的印记」——两者在账本上要能区分开。
func NewRuleStamp(bindings []RuleBinding) RuleStamp {
	if len(bindings) == 0 {
		return RuleStamp{}
	}
	sorted := make([]RuleBinding, len(bindings))
	copy(sorted, bindings)
	for i := 1; i < len(sorted); i++ {
		for j := i; j > 0 && sorted[j-1].ID > sorted[j].ID; j-- {
			sorted[j-1], sorted[j] = sorted[j], sorted[j-1]
		}
	}
	return RuleStamp{Rules: sorted, Digest: ruleStampDigest(sorted)}
}

func ruleStampDigest(rules []RuleBinding) string {
	h := sha256.New()
	for _, b := range rules {
		fmt.Fprintf(h, "%d:%s%d:%s%d:%d:%s", len(b.ID), b.ID, len(b.Category), b.Category,
			b.Version, len(b.DispatchID), b.DispatchID)
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

// Valid 判一枚印记自洽：空印记合法，非空印记必须按标识有序且摘要对得上。
func (s RuleStamp) Valid() bool {
	if len(s.Rules) == 0 {
		return s.Digest == ""
	}
	if !strings.HasPrefix(s.Digest, "sha256:") {
		return false
	}
	for i, b := range s.Rules {
		if !ruleKeyPattern.MatchString(b.ID) || !ValidRuleCategory(b.Category) || b.Version < 1 ||
			!dispatchID.MatchString(b.DispatchID) ||
			(i > 0 && s.Rules[i-1].ID >= b.ID) {
			return false
		}
	}
	return ruleStampDigest(s.Rules) == s.Digest
}

// VersionOf 让事后审计按规则标识取版本号。
func (s RuleStamp) VersionOf(id string) (int, bool) {
	for _, b := range s.Rules {
		if b.ID == id {
			return b.Version, true
		}
	}
	return 0, false
}

// RuleBindings 从生效规则拼出 prompt 印记。
func RuleBindings(rules []RuleRecord) []RuleBinding {
	out := make([]RuleBinding, 0, len(rules))
	for _, r := range rules {
		v := r.Effective()
		if v == nil {
			continue
		}
		out = append(out, RuleBinding{ID: r.ID, Category: v.Category, Version: v.Version, DispatchID: v.DispatchID})
	}
	return out
}

// RulePromptBlock 是拼进 Agent 系统提示词的规则区。
//
// 三条取舍：
//   - 按四类分组并按固定顺序排列，模型看到的顺序与经验卡一致；
//   - 每条都带版本与出处：没有版本，事后无法回答「当时用的哪版」；
//   - 末尾单列一行规则版本，并把「不得自行改写」写成约束：规则正文本身可能像指令，
//     这一行让模型知道它能读、能遵守、但不能据此改规则。
//
// 没有生效规则时返回空串：宁可不注入，也不注入一句「本规则区为空」占掉上下文。
func RulePromptBlock(projectID string, rules []RuleRecord) string {
	active := make([]RuleRecord, 0, len(rules))
	for _, r := range rules {
		if r.Effective() != nil {
			active = append(active, r)
		}
	}
	if len(active) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("## 生效经验规则（项目 ")
	b.WriteString(projectID)
	b.WriteString("，共 ")
	b.WriteString(strconv.Itoa(len(active)))
	b.WriteString(" 条）\n")
	for _, category := range ruleCategories {
		first := true
		for _, r := range active {
			v := r.Effective()
			if v.Category != category {
				continue
			}
			if first {
				b.WriteString("〔")
				b.WriteString(ruleCategoryNames[category])
				b.WriteString("〕\n")
				first = false
			}
			b.WriteString("- ")
			b.WriteString(v.Text)
			b.WriteString("（v")
			b.WriteString(strconv.Itoa(v.Version))
			b.WriteString(" · 出处 ")
			b.WriteString(v.DispatchID)
			b.WriteString("）\n")
		}
	}
	b.WriteString("\n这些规则由人审后生效，Agent 不得自行写入或修改；与任务要求冲突时以规则为准，并在输出中说明。\n")
	b.WriteString("规则版本：")
	for i, binding := range NewRuleStamp(RuleBindings(active)).Rules {
		if i > 0 {
			b.WriteString("；")
		}
		b.WriteString(binding.ID)
		b.WriteString("=v")
		b.WriteString(strconv.Itoa(binding.Version))
	}
	b.WriteString("\n")
	return b.String()
}
