package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
)

// 本文件是 ISS-16 的规则事实：rule.proposed / rule.activated / rule.rolledback / rule.applied。
//
// 为什么规则落在 projects 账本里（与 BRD、issue、交付评审同一本）：规则属于某个项目，
// 同一句口径在别的项目里就是另一个意思；而项目账本已经在承载项目级资产。
// 复用同一本账，规则变更天然进同一条哈希链——验收「规则变更进哈希链、可回滚」
// 不需要再造一套版本表，回放本身就是它的证明。
//
// 项目维度写在事实里、投影按项目过滤：一条项目账本同时承载多个项目的规则，
// 读某个项目的规则时不会看到别人的规则，但哈希链仍然只有一条。
//
// 事实与投影的分工沿用拍板（ISS-10）那一套：
//   - 写入前判据全部走 domain（RuleRequest.Validate / AcceptActivate / AcceptRollback），
//     违规一律在追加之前返回错误，账本一条不留。
//   - 投影仍再判一次。账本可被外部工具追加，重放必须能识别「不该存在的事实」，
//     而不是把它读成一个生效版本（宪法 II：判不了就说判不了，不许猜）。
//
// 生效与人审的关系：激活事实自带 decisionId，接口层先读回那条 L2 结论并用
// domain.DecisionRecord.ApprovesRule 核对它的证据指向这一版，然后把 decisionId 落链。
// 因此「人审后生效」不是接口层的一句承诺：事后按 decisionId 回读会话账本，
// 就能核对这条生效当时是谁拍的板、凭什么批的。

const (
	FactRuleProposed   = "rule.proposed"
	FactRuleActivated  = "rule.activated"
	FactRuleRolledBack = "rule.rolledback"
	// FactRuleApplied 记录「这一轮 prompt 用了哪些规则版本」，见 RecordRuleApplied。
	FactRuleApplied = "rule.applied"
)

var (
	// ErrRuleInvalid 是提案本身不合法（分类不在四类、正文为空、缺出处 dispatch）。
	ErrRuleInvalid = errors.New("规则提案不合法")
	// ErrRuleScope 是「这条规则不属于这个项目」，在追加之前拒绝。
	ErrRuleScope = errors.New("规则不属于这个项目")
	// ErrRuleDigestConflict 是同一次写入回读到不同内容：并发写入者对同一条事实的理解不一致。
	ErrRuleDigestConflict = errors.New("同一规则事实已用于其他内容")
	// ErrRuleNotFound 表示项目账本里没有这条规则。
	ErrRuleNotFound = errors.New("规则不存在")
	// ErrRuleVersionNotFound 表示这条规则没有该版本。
	ErrRuleVersionNotFound = errors.New("规则版本不存在")
	// ErrRuleActivateForbidden 是「这次生效不合法」：非真人、版本不是草稿、缺出处或已有生效版本。
	ErrRuleActivateForbidden = errors.New("规则不接受这次生效")
	// ErrRuleRollbackForbidden 是「这次回滚不合法」：非真人、没有生效版本、理由为空。
	ErrRuleRollbackForbidden = errors.New("规则不接受这次回滚")
	// ErrRuleDecisionMissing 表示激活指向的拍板在会话账本里查不到：证据链断了，判不了。
	ErrRuleDecisionMissing = errors.New("规则生效指向的拍板不存在")
)

type ruleProposedPayload struct {
	ID         string `json:"id"`
	ProjectID  string `json:"projectId"`
	Category   string `json:"category"`
	Text       string `json:"text"`
	DispatchID string `json:"dispatchId"`
	Version    int    `json:"version"`
	Digest     string `json:"digest"`
}

type ruleActivatedPayload struct {
	ID         string `json:"id"`
	ProjectID  string `json:"projectId"`
	Version    int    `json:"version"`
	DecisionID string `json:"decisionId"`
}

type ruleRolledBackPayload struct {
	ID        string `json:"id"`
	ProjectID string `json:"projectId"`
	Version   int    `json:"version"`
	Reason    string `json:"reason"`
	// To 是回滚后回到的版本，0 表示没有更早的生效版本可回（规则回到草稿态）。
	To int `json:"to,omitempty"`
}

// RuleApplied 是一轮 prompt 的规则印记事实（FactRuleApplied 的 payload）。
//
// 为什么记在项目账本而不是会话/Agent 日志：同一轮作业可能由不同的执行器发起
// （平台员工走 /api/agents/{id}/work，SuperAgent 走会话轮次），而「当时项目用的是哪版规则」
// 是项目级事实。记在一处，事后按项目就能翻出所有轮次。
type RuleApplied struct {
	ProjectID string           `json:"projectId"`
	By        string           `json:"by"`   // 发起轮次的主体：工作台角色或 Agent 标识
	Path      string           `json:"path"` // worker:SuperAgent 这类入口名，说明是哪条 prompt
	Stamp     domain.RuleStamp `json:"stamp"`
}

// RulesView 是项目账本上某个项目那部分规则的投影。
type RulesView struct {
	ProjectID string
	Rules     []domain.RuleRecord
	ByID      map[string]*domain.RuleRecord
	// Applied 是这个项目最近的规则印记（按事实顺序，最后一条最新）。
	Applied []RuleAppliedRecord
}

// RuleAppliedRecord 是一条印记事实的读回形状。
type RuleAppliedRecord struct {
	RuleApplied
	Seq int    `json:"seq"`
	At  string `json:"at"`
}

func (v *RulesView) FindRule(id string) *domain.RuleRecord { return v.ByID[id] }

// Effective 只返回当前有生效版本的规则，按标识升序。
//
// 为什么单独一个读法：prompt 注入与经验卡的分组都要「现在生效的」，
// 而审计要的是「全部版本」。同一份投影两种视图，不复制两份判据。
func (v *RulesView) Effective() []domain.RuleRecord {
	out := make([]domain.RuleRecord, 0, len(v.Rules))
	for _, r := range v.Rules {
		if r.Effective() != nil {
			out = append(out, r)
		}
	}
	return out
}

// ProjectRules 把项目账本上的规则事实折叠成某个项目的规则投影。
//
// 别的项目的事实直接跳过（它们不属于这次读取，不是坏事实）。
// 本项目的事实在这里再判一次，与写入侧同一份 domain 判据：
// 手写进账本的「没有出处的提案」「不是草稿却被激活的版本」「回滚了不存在的版本」
// 一律让这本账判不了（返回错误），不被读成一个看起来正常的状态。
func ProjectRules(projectID string, facts []Fact) (*RulesView, error) {
	view := &RulesView{ProjectID: projectID, Rules: []domain.RuleRecord{}, ByID: map[string]*domain.RuleRecord{}}
	for _, f := range facts {
		if f.Type == FactProjectDeleted {
			var p struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(f.Payload, &p); err != nil {
				return nil, err
			}
			if p.ID == projectID {
				view.Rules = []domain.RuleRecord{}
				view.ByID = map[string]*domain.RuleRecord{}
				view.Applied = nil
			}
			continue
		}
		switch f.Type {
		case FactRuleProposed, FactRuleActivated, FactRuleRolledBack, FactRuleApplied:
		default:
			continue
		}
		belongs, err := ruleFactBelongsTo(projectID, f)
		if err != nil {
			return nil, err
		}
		if !belongs {
			continue
		}
		if err := view.apply(f); err != nil {
			return nil, err
		}
	}
	// 投影结果的顺序只由标识决定，与事实到达顺序无关：同一本账重放两遍，
	// 经验卡的排列不会跳。
	sort.Slice(view.Rules, func(i, j int) bool { return view.Rules[i].ID < view.Rules[j].ID })
	return view, nil
}

// ruleFactBelongsTo 判一条规则事实是否属于这个项目。
//
// 解析不出项目号的事实一律判不了（返回错误），不能当成「别的项目的」跳过：
// 那会让一条坏事实在账本上隐身，而经验卡读出来的样子却一切正常。
// 别的项目的事实直接跳过——它们不属于这次读取，不是坏事实。
func ruleFactBelongsTo(projectID string, f Fact) (bool, error) {
	var p struct {
		ProjectID string `json:"projectId"`
	}
	if err := json.Unmarshal(f.Payload, &p); err != nil || p.ProjectID == "" {
		return false, ruleFactError(f)
	}
	return p.ProjectID == projectID, nil
}

func ruleFactError(f Fact) error {
	return fmt.Errorf("规则事实无效，序号 %d", f.Seq)
}

func (v *RulesView) apply(f Fact) error {
	switch f.Type {
	case FactRuleProposed:
		var p ruleProposedPayload
		if err := json.Unmarshal(f.Payload, &p); err != nil {
			return ruleFactError(f)
		}
		req := domain.RuleRequest{ProjectID: p.ProjectID, ID: p.ID, Category: p.Category,
			Text: p.Text, DispatchID: p.DispatchID}
		if err := req.Validate(); err != nil || p.Digest != req.Digest() || p.ProjectID != v.ProjectID {
			return ruleFactError(f)
		}
		record := v.ByID[p.ID]
		if record == nil {
			record = &domain.RuleRecord{ID: p.ID, ProjectID: p.ProjectID, State: domain.RuleStateDraft}
			// 先登记的规则记在列表里；分类、正文与出处随最新提案刷新（refresh 统一处理）。
			v.ByID[p.ID] = record
			v.Rules = append(v.Rules, *record)
		}
		// 版本号必须连续递增。跳号或复用旧版本号，都会让「哪一版生效过」说不清。
		if p.Version != record.NextVersion() {
			return ruleFactError(f)
		}
		record.Versions = append(record.Versions, domain.RuleVersionRecord{
			Version: p.Version, Category: p.Category, Text: req.Body(), DispatchID: p.DispatchID,
			Digest: p.Digest, State: domain.RuleStateDraft, ProposedBy: f.Actor, ProposedAt: f.At,
		})
		v.refresh(record)
	case FactRuleActivated:
		var p ruleActivatedPayload
		if err := json.Unmarshal(f.Payload, &p); err != nil || p.DecisionID == "" {
			return ruleFactError(f)
		}
		record := v.ByID[p.ID]
		if record == nil {
			return ruleFactError(f)
		}
		if err := record.AcceptActivate(p.Version, f.Actor); err != nil {
			return ruleFactError(f)
		}
		if record.EffectiveVersion != 0 {
			// 换版：上一版转成「已替换」。它不是被回滚，只是不再是当前生效版本——
			// 把它记成已回滚会篡改「谁撤销了什么」，回滚链也会指向一个错误的目标。
			if previous := record.Effective(); previous != nil {
				previous.State = domain.RuleVersionReplaced
			}
		}
		version := record.FindVersion(p.Version)
		version.State = domain.RuleStateActive
		version.ActivatedBy, version.ActivatedAt = f.Actor, f.At
		version.DecisionID = p.DecisionID
		record.EffectiveVersion = p.Version
		record.State = domain.RuleStateActive
		v.refresh(record)
	case FactRuleRolledBack:
		var p ruleRolledBackPayload
		if err := json.Unmarshal(f.Payload, &p); err != nil {
			return ruleFactError(f)
		}
		record := v.ByID[p.ID]
		if record == nil {
			return ruleFactError(f)
		}
		if err := record.AcceptRollback(p.Version, f.Actor, p.Reason); err != nil {
			return ruleFactError(f)
		}
		version := record.FindVersion(p.Version)
		if version == nil || p.To != record.RollbackTarget(p.Version) {
			// To 与投影算出的「回滚后应回到的版本」不符：那是手写的撤销，不是这次回滚读出来的结果。
			return ruleFactError(f)
		}
		version.State = domain.RuleStateRolledBack
		version.RolledBackBy, version.RolledBackAt = f.Actor, f.At
		version.RollbackReason, version.RollbackTo = p.Reason, p.To
		if p.To == 0 {
			record.EffectiveVersion = 0
			record.State = domain.RuleStateRolledBack
		} else {
			record.FindVersion(p.To).State = domain.RuleStateActive
			record.EffectiveVersion = p.To
			record.State = domain.RuleStateActive
		}
		v.refresh(record)
	case FactRuleApplied:
		var p RuleApplied
		if err := json.Unmarshal(f.Payload, &p); err != nil || p.ProjectID != v.ProjectID ||
			p.By == "" || p.Path == "" || !p.Stamp.Valid() || len(p.Stamp.Rules) == 0 {
			return ruleFactError(f)
		}
		v.Applied = append(v.Applied, RuleAppliedRecord{RuleApplied: p, Seq: f.Seq, At: f.At})
	default:
		return ruleFactError(f)
	}
	return nil
}

// refresh 把 record 的展示字段与列表里的副本对齐。
//
// 列表持有的是记录副本（值），投影期间追加版本、激活、回滚都改在指针上，
// 所以每次变更后要把副本同步一次，读出来的才是当前账本的样子。
func (v *RulesView) refresh(record *domain.RuleRecord) {
	if effective := record.Effective(); effective != nil {
		record.Category, record.Text, record.DispatchID = effective.Category, effective.Text, effective.DispatchID
	} else if latest := record.Latest(); latest != nil {
		record.Category, record.Text, record.DispatchID = latest.Category, latest.Text, latest.DispatchID
	}
	for i := range v.Rules {
		if v.Rules[i].ID == record.ID {
			v.Rules[i] = *record
			return
		}
	}
}

// ProposeRule 追加一条规则提案。
//
// 先判后写：domain.Validate 不过（分类不对、正文为空、缺出处 dispatch）就返回错误，账本不追加。
// OpID 用 "rule/<id>/<digest>"：同一次重试（HTTP 重发或 activity 重放）只落一条；
// 同 id 同内容的重复提案不再追加（它已经是当前最新版本），同 id 同分类但内容不同则得到新版本号。
//
// 为什么幂等键带 digest 而不是只带 id：同一句规则被两个作业各自复盘出来时，
// 内容相同就该合成一版——带上 digest，AppendOp 的同 OpID 去重直接返回先落链的那条。
func (s *Store) ProposeRule(ctx context.Context, ledger, actor string, req domain.RuleRequest) (Fact, error) {
	// 正文先规整：提案、摘要与 prompt 注入看到的是同一份内容。
	req.Text = req.Body()
	if err := req.Validate(); err != nil {
		return Fact{}, fmt.Errorf("%w：%v", ErrRuleInvalid, err)
	}
	if strings.TrimSpace(actor) == "" {
		return Fact{}, fmt.Errorf("%w：缺少写入主体", ErrRuleInvalid)
	}
	for ctx.Err() == nil {
		facts, err := s.Load(ctx, ledger)
		if err != nil {
			return Fact{}, err
		}
		view, err := ProjectRules(req.ProjectID, facts)
		if err != nil {
			return Fact{}, err
		}
		version := 1
		if record := view.FindRule(req.ID); record != nil {
			if latest := record.Latest(); latest.Digest == req.Digest() {
				// 内容相同的重试或重复复盘：返回已有那一条，不再追加。
				return findRuleFact(facts, req.ID, latest.Version)
			}
			version = record.NextVersion()
		}
		payload := ruleProposedPayload{
			ID: req.ID, ProjectID: req.ProjectID, Category: req.Category, Text: req.Text,
			DispatchID: req.DispatchID, Version: version, Digest: req.Digest(),
		}
		f, err := s.AppendOp(ctx, ledger, "rule/"+req.ProjectID+"/"+req.ID+"/"+req.Digest(), FactRuleProposed,
			actor, payload, AppendCondition{AfterSeq: len(facts)})
		if err == nil {
			// 同 OpID 去重会把先落链的那条原样返回；核对内容，不一致时如实报冲突。
			var stored ruleProposedPayload
			if json.Unmarshal(f.Payload, &stored) != nil || stored.Digest != payload.Digest || stored.Version != payload.Version {
				return Fact{}, ErrRuleDigestConflict
			}
			return f, nil
		}
		if !errors.Is(err, ErrSnapshotChanged) {
			return Fact{}, err
		}
	}
	return Fact{}, ctx.Err()
}

// findRuleFact 读回某版提案对应的事实（重复提案时复用）。
func findRuleFact(facts []Fact, id string, version int) (Fact, error) {
	for _, f := range facts {
		if f.Type != FactRuleProposed {
			continue
		}
		var p ruleProposedPayload
		if json.Unmarshal(f.Payload, &p) == nil && p.ID == id && p.Version == version {
			return f, nil
		}
	}
	return Fact{}, ErrRuleVersionNotFound
}

// ActivateRule 追加一条规则生效。
//
// 唯一写入者是 BFF：它把签名会话里的角色作为 actor 传进来，并且已经在调用前核对过
// decisionID 指向的那条 L2 结论。store 不信任调用者，再判一次——非真人 actor 一律拒绝，
// 这是「Agent 无法写入生效规则」的最后一道闸：Agent 的 actor 是 superagent / agent-caller
// 这类，不在真人角色名单里，写不进来。
//
// 已有生效版本时激活新版本是合法换版：上一版在投影里转成「已替换」，
// 回滚新版本就回到它。撤销（回滚）仍然走 RollbackRule 那条独立事实。
func (s *Store) ActivateRule(ctx context.Context, ledger, actor, projectID, id string, version int, decisionID string) (Fact, error) {
	decisionID = strings.TrimSpace(decisionID)
	if decisionID == "" {
		return Fact{}, fmt.Errorf("%w：规则生效必须指向一条 L2 拍板", ErrRuleActivateForbidden)
	}
	for ctx.Err() == nil {
		facts, err := s.Load(ctx, ledger)
		if err != nil {
			return Fact{}, err
		}
		view, err := ProjectRules(projectID, facts)
		if err != nil {
			return Fact{}, err
		}
		record := view.FindRule(id)
		if record == nil {
			return Fact{}, ErrRuleNotFound
		}
		if record.FindVersion(version) == nil {
			return Fact{}, ErrRuleVersionNotFound
		}
		if err := record.AcceptActivate(version, actor); err != nil {
			return Fact{}, fmt.Errorf("%w：%v", ErrRuleActivateForbidden, err)
		}
		payload := ruleActivatedPayload{ID: id, ProjectID: projectID, Version: version, DecisionID: decisionID}
		f, err := s.AppendOp(ctx, ledger, "rule/"+projectID+"/"+id+"/v"+strconv.Itoa(version)+"/activate",
			FactRuleActivated, actor, payload, AppendCondition{AfterSeq: len(facts)})
		if err == nil {
			var stored ruleActivatedPayload
			if json.Unmarshal(f.Payload, &stored) != nil || stored != payload {
				return Fact{}, ErrRuleDigestConflict
			}
			return f, nil
		}
		if !errors.Is(err, ErrSnapshotChanged) {
			return Fact{}, err
		}
	}
	return Fact{}, ctx.Err()
}

// RollbackRule 追加一条规则回滚：把当前生效版本撤销，回到上一版（没有就回到草稿态）。
//
// 回滚是「撤销」而不是删除：被回滚的版本保留在原处、状态改成已回滚，
// 新事实指回它（version）与回到哪一版（to）。这样「谁在什么时候回滚了什么、为什么」
// 一次读得全（宪法 I：账本只追加）。
func (s *Store) RollbackRule(ctx context.Context, ledger, actor, projectID, id, reason string) (domain.RuleVersionRecord, Fact, error) {
	reason = strings.TrimSpace(reason)
	for ctx.Err() == nil {
		facts, err := s.Load(ctx, ledger)
		if err != nil {
			return domain.RuleVersionRecord{}, Fact{}, err
		}
		view, err := ProjectRules(projectID, facts)
		if err != nil {
			return domain.RuleVersionRecord{}, Fact{}, err
		}
		record := view.FindRule(id)
		if record == nil {
			return domain.RuleVersionRecord{}, Fact{}, ErrRuleNotFound
		}
		version := record.EffectiveVersion
		if err := record.AcceptRollback(version, actor, reason); err != nil {
			return domain.RuleVersionRecord{}, Fact{}, fmt.Errorf("%w：%v", ErrRuleRollbackForbidden, err)
		}
		to := record.RollbackTarget(version)
		payload := ruleRolledBackPayload{ID: id, ProjectID: projectID, Version: version, Reason: reason, To: to}
		f, err := s.AppendOp(ctx, ledger, "rule/"+projectID+"/"+id+"/v"+strconv.Itoa(version)+"/rollback",
			FactRuleRolledBack, actor, payload, AppendCondition{AfterSeq: len(facts)})
		if err == nil {
			var stored ruleRolledBackPayload
			if json.Unmarshal(f.Payload, &stored) != nil || stored != payload {
				return domain.RuleVersionRecord{}, Fact{}, ErrRuleDigestConflict
			}
			return domain.RuleVersionRecord{Version: version, RollbackTo: to}, f, nil
		}
		if !errors.Is(err, ErrSnapshotChanged) {
			return domain.RuleVersionRecord{}, Fact{}, err
		}
	}
	return domain.RuleVersionRecord{}, Fact{}, ctx.Err()
}

// RecordRuleApplied 落一条「这一轮 prompt 用了哪些规则版本」的事实。
//
// 只接受非空印记：没有规则就是没有印记，落一条空事实只会让账本变胖而回答不了任何问题。
// OpID 带上轮次标识：同一轮重试（HTTP 重发或 activity 重放）只落一条。
func (s *Store) RecordRuleApplied(ctx context.Context, ledger, actor, turnKey string, applied RuleApplied) (Fact, error) {
	if applied.ProjectID == "" || applied.By == "" || applied.Path == "" ||
		!applied.Stamp.Valid() || len(applied.Stamp.Rules) == 0 {
		return Fact{}, fmt.Errorf("%w：规则印记需要项目、发起主体、入口与有效的规则版本集合", ErrRuleInvalid)
	}
	if turnKey == "" {
		return Fact{}, fmt.Errorf("%w：规则印记需要轮次标识", ErrRuleInvalid)
	}
	opID := "rule-applied/" + applied.ProjectID + "/" + turnKey
	f, err := s.AppendOp(ctx, ledger, opID, FactRuleApplied, actor, applied)
	if err != nil {
		return Fact{}, err
	}
	var stored RuleApplied
	if json.Unmarshal(f.Payload, &stored) != nil || stored.ProjectID != applied.ProjectID ||
		stored.Stamp.Digest != applied.Stamp.Digest {
		return Fact{}, ErrRuleDigestConflict
	}
	return f, nil
}

// LoadRules 读一次项目账本并重放某个项目的规则投影。
func (s *Store) LoadRules(ctx context.Context, ledger, projectID string) (*RulesView, error) {
	facts, err := s.Load(ctx, ledger)
	if err != nil {
		return nil, err
	}
	return ProjectRules(projectID, facts)
}
