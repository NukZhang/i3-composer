package bff

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 本文件是 ISS-16 的规则库接口：提案、人审后生效、回滚、读经验卡。
//
// 三条硬语义在这里收口（其余判据在 domain 与 store，同一份规则不复制第二遍）：
//
//  1. Agent 无法写入生效规则。propose / activate / rollback 各自一个动作名，
//     生效与回滚只出现在 workbenchActs 里，并要求签名会话（requireSigned）。
//     访客会话（无签名 Cookie）拿不到 ActRuleActivate / ActRuleRollback，
//     Agent 的接入凭据（X-I3-Session-Key）也不参与这两个动作的鉴权——带着它只会 403。
//     store 再按 actor 判一次（domain.AcceptActivate / AcceptRollback 只认四种工作台角色），
//     连未来某条绕过 BFF 的路径也写不进「superagent 生效规则」。
//
//  2. 人审复用 ISS-10 的 L2 拍板，不另造审批。提案只落 rule.proposed；生效时请求体
//     必须给出拍板所在的派发号与决策号，服务端回读那条 L2，核对结论已批准、
//     拍板人是工作台角色、证据（artifact）指向这一版的规则摘要（domain.DecisionRecord.ApprovesRule）。
//     生效事实记下 decisionID，事后按它回读会话账本即可核对「谁批的、凭什么批的」。
//
//  3. 拒绝一律发生在追加事实之前：越权、缺出处、拍板证据不符都回 4xx 且账本不新增事实
//     （宪法 V：越权 403 且不留业务事实）。
//
// 规则落在 projects 账本上（与项目、BRD、issue 同一本），因此规则变更天然进同一条哈希链。
// 回滚也是一条事实，指回被回滚的版本与回到哪一版——验收「可回滚」不需要另建版本表。

// ruleProject 取路由里的项目号。项目号同时是规则归属与账本条目的过滤键。
func ruleProject(c reqCtx) (string, error) {
	id := strings.TrimSpace(c.ItemID)
	if id == "" {
		return "", errNotFound
	}
	return id, nil
}

type ruleProposeInput struct {
	ID         string `json:"id"`
	Category   string `json:"category"`
	Text       string `json:"text"`
	DispatchID string `json:"dispatchId"`
	// Version 只用于识别「客户端想指定版本号」。非零即拒：版本由服务端按已有提案递增，
	// 允许客户端报版本号，等于允许它覆盖旧版或跳号。
	Version int `json:"version"`
	// ProjectID 只用于识别「客户端想换一个项目」。非空即拒：归属只取路由。
	ProjectID string `json:"projectId"`
}

type ruleActivateInput struct {
	Version int `json:"version"`
	// DispatchID 是拍板所在的协调派发号（super-<sessionId>），DecisionID 是那条 L2。
	// 两者都必填：没有拍板的激活一律不发。
	DispatchID string `json:"dispatchId"`
	DecisionID string `json:"decisionId"`
}

type ruleRollbackInput struct {
	Reason string `json:"reason"`
}

// ruleView 是经验卡与列表的形状：投影里的规则 + 由状态派生的标记。
type ruleView struct {
	domain.RuleRecord
	// Effective 为真表示当前有生效版本；页面据此把候选与生效分开摆。
	Effective bool `json:"effective"`
}

type ruleCategoryView struct {
	Key  string `json:"key"`
	Name string `json:"name"`
}

func toRuleView(record domain.RuleRecord) ruleView {
	return ruleView{RuleRecord: record, Effective: record.Effective() != nil}
}

func ruleCategoryViews() []ruleCategoryView {
	out := make([]ruleCategoryView, 0, len(domain.RuleCategories()))
	for _, key := range domain.RuleCategories() {
		out = append(out, ruleCategoryView{Key: key, Name: domain.RuleCategoryName(key)})
	}
	return out
}

func writeRuleProblem(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]string{"code": code, "error": message})
}

func (s *Server) registerRuleRoutes(m *http.ServeMux) {
	m.HandleFunc("GET /api/projects/{id}/rules", s.wrap(s.listRules))
	m.HandleFunc("POST /api/projects/{id}/rules", s.wrap(s.proposeRule))
	m.HandleFunc("POST /api/projects/{id}/rules/{ruleID}/activate", s.wrap(s.activateRule))
	m.HandleFunc("POST /api/projects/{id}/rules/{ruleID}/rollback", s.wrap(s.rollbackRule))
}

// loadRules 读项目账本并按项目重放规则投影。
func (s *Server) loadRules(ctx context.Context, projectID string) (*store.RulesView, error) {
	return s.Log.LoadRules(ctx, projectsLog, projectID)
}

// rulePrompt 是一轮 prompt 的规则区与对应印记。
//
// 为什么两个字段一起返回：注入什么、事后能查到什么必须是同一份集合。
// 分开两次读，规则可能在两次读之间变了，回答「当时用的哪版」就会指向模型没看到的那版。
type rulePrompt struct {
	Block string
	Stamp domain.RuleStamp
	// Rules 为真表示这一轮带了规则印记，需要落一条 rule.applied 事实。
	Rules bool
}

// projectRulePrompt 按项目拼出当前生效规则的 prompt 区。项目为空或没有生效规则时
// 返回空提示（不注入、不落印记）——宁可不注入，也不注入一句「本规则区为空」占掉上下文。
func (s *Server) projectRulePrompt(ctx context.Context, projectID string) (rulePrompt, error) {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return rulePrompt{}, nil
	}
	view, err := s.loadRules(ctx, projectID)
	if err != nil {
		return rulePrompt{}, err
	}
	effective := view.Effective()
	if len(effective) == 0 {
		return rulePrompt{}, nil
	}
	return rulePrompt{
		Block: domain.RulePromptBlock(projectID, effective),
		Stamp: domain.NewRuleStamp(domain.RuleBindings(effective)),
		Rules: true,
	}, nil
}

// recordRuleApplied 落一条「这一轮用了哪几版规则」的事实。
//
// 失败只记日志、不改接口结果：prompt 已经发出去、回复也已经提交，把印记写失败
// 报成请求失败会让人重试，而重试会再跑一轮模型——代价比「这一轮的印记缺失」大得多。
// 缺失的印记在审计时是「判不了」，不是「没规则」。
func (s *Server) recordRuleApplied(ctx context.Context, actor, turnKey, projectID string, prompt rulePrompt) {
	if !prompt.Rules || s.Log == nil {
		return
	}
	if _, err := s.Log.RecordRuleApplied(ctx, projectsLog, actor, turnKey, store.RuleApplied{
		ProjectID: projectID, By: actor, Path: turnKey, Stamp: prompt.Stamp,
	}); err != nil {
		slog.Warn("规则印记未落账", "project", projectID, "turn", turnKey, "err", err)
	}
}

func (s *Server) listRules(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActView); err != nil {
		return err
	}
	projectID, err := ruleProject(c)
	if err != nil {
		return err
	}
	exists, err := s.projectExists(r.Context(), projectID)
	if err != nil {
		return err
	}
	if !exists {
		return errNotFound
	}
	view, err := s.loadRules(r.Context(), projectID)
	if err != nil {
		return err
	}
	rows := make([]ruleView, 0, len(view.Rules))
	for _, record := range view.Rules {
		rows = append(rows, toRuleView(record))
	}
	// prompt 印记只给最近一条：经验卡需要的是「最近一轮用的是哪几版」，
	// 完整历史按项目账本序号回读即可。
	var applied *store.RuleAppliedRecord
	if len(view.Applied) > 0 {
		last := view.Applied[len(view.Applied)-1]
		applied = &last
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"projectId":  projectID,
		"rules":      rows,
		"categories": ruleCategoryViews(),
		"applied":    applied,
	})
	return nil
}

func (s *Server) proposeRule(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	// 提案是 Agent 与人的共同入口：Agent 经由受信网关（负责人签名 + 接入凭据）提出候选，
	// 人也可以在自己的会话里补一条。因此这里不要求签名会话，但要求归属项目的写入权限。
	// 关键在于：提案不是生效——生效见 activateRule 的签名闸。
	if err := c.require(ActRulePropose); err != nil {
		return err
	}
	projectID, err := ruleProject(c)
	if err != nil {
		return err
	}
	exists, err := s.projectExists(r.Context(), projectID)
	if err != nil {
		return err
	}
	if !exists {
		return errNotFound
	}
	var in ruleProposeInput
	if err := decodeAgentSessionBody(w, r, &in); err != nil {
		return err
	}
	if in.Version != 0 || in.ProjectID != "" {
		// 代填版本号或换项目是越权，不是参数错误：按越权处理，且不落任何事实。
		writeRuleProblem(w, http.StatusForbidden, "RULE_SERVER_ASSIGNED", "版本号与归属项目由服务端决定，请求体不得指定")
		return nil
	}
	req := domain.RuleRequest{ProjectID: projectID, ID: in.ID, Category: in.Category,
		Text: in.Text, DispatchID: in.DispatchID}
	if err := req.Validate(); err != nil {
		code := "RULE_INVALID"
		if strings.TrimSpace(req.DispatchID) == "" {
			code = "RULE_DISPATCH_REQUIRED"
		}
		writeRuleProblem(w, http.StatusUnprocessableEntity, code, err.Error())
		return nil
	}
	f, err := s.Log.ProposeRule(r.Context(), projectsLog, c.Role.String(), req)
	if err != nil {
		return writeRuleStoreError(w, err)
	}
	view, err := s.loadRules(r.Context(), projectID)
	if err != nil {
		return err
	}
	record := view.FindRule(req.ID)
	if record == nil || record.Latest() == nil {
		return errNotFound
	}
	s.publish(projectsLog, store.FactRuleProposed, map[string]any{
		"id": projectID, "ruleId": req.ID, "version": record.Latest().Version,
	})
	writeJSON(w, http.StatusCreated, map[string]any{
		"projectId": projectID, "rule": toRuleView(*record), "seq": f.Seq, "version": record.Latest().Version,
	})
	return nil
}

// approveRule 从会话账本读回一条 L2，并核对它的证据指向规则这一版。
//
// 为什么要读回而不是信请求体里的「已批准」：拍板结论在会话账本上，
// 它的 by 只来自签名会话、证据只来自当时的实际差异。把这条核对放在服务端，
// 「人审后生效」才是一条可复核的事实关系，而不是一句接口层的承诺。
func (s *Server) approveRule(ctx context.Context, dispatchID, decisionID string, rule domain.RuleRecord, version int) error {
	sessionID, coordinator := decisionDispatch(dispatchID)
	if !coordinator {
		return errors.New("规则生效必须指向协调会话的拍板派发号")
	}
	view, err := s.loadAgentSession(ctx, sessionID)
	if err != nil {
		return err
	}
	if view.Session.Binding == nil || view.Session.Binding.DispatchID != dispatchID {
		return store.ErrRuleNotFound
	}
	record := view.FindDecision(decisionID)
	if record == nil {
		return store.ErrRuleDecisionMissing
	}
	return record.ApprovesRule(rule, version)
}

func (s *Server) activateRule(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	// 生效只认工作台签名会话：签名 Cookie 是人的凭证，Agent 的接入凭据不是。
	if err := c.requireSigned(); err != nil {
		return err
	}
	if err := c.require(ActRuleActivate); err != nil {
		return err
	}
	projectID, err := ruleProject(c)
	if err != nil {
		return err
	}
	ruleID := strings.TrimSpace(r.PathValue("ruleID"))
	if ruleID == "" {
		return errBadRequest
	}
	exists, err := s.projectExists(r.Context(), projectID)
	if err != nil {
		return err
	}
	if !exists {
		return errNotFound
	}
	var in ruleActivateInput
	if err := decodeAgentSessionBody(w, r, &in); err != nil {
		return err
	}
	if in.Version < 1 {
		return errBadRequest
	}
	if strings.TrimSpace(in.DispatchID) == "" || strings.TrimSpace(in.DecisionID) == "" {
		writeRuleProblem(w, http.StatusUnprocessableEntity, "RULE_DECISION_REQUIRED",
			"规则生效必须指向一条已批准（approved）的 L2 拍板")
		return nil
	}
	before, err := s.loadRules(r.Context(), projectID)
	if err != nil {
		return err
	}
	record := before.FindRule(ruleID)
	if record == nil {
		return errNotFound
	}
	if err := s.approveRule(r.Context(), in.DispatchID, in.DecisionID, *record, in.Version); err != nil {
		status := http.StatusUnprocessableEntity
		if errors.Is(err, store.ErrRuleNotFound) || errors.Is(err, store.ErrRuleDecisionMissing) {
			status = http.StatusNotFound
		}
		writeRuleProblem(w, status, "RULE_DECISION_MISMATCH", err.Error())
		return nil
	}
	f, err := s.Log.ActivateRule(r.Context(), projectsLog, c.Role.String(), projectID, ruleID, in.Version, in.DecisionID)
	if err != nil {
		return writeRuleStoreError(w, err)
	}
	view, err := s.loadRules(r.Context(), projectID)
	if err != nil {
		return err
	}
	record = view.FindRule(ruleID)
	if record == nil {
		return errNotFound
	}
	s.publish(projectsLog, store.FactRuleActivated, map[string]any{
		"id": projectID, "ruleId": ruleID, "version": in.Version,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"projectId": projectID, "rule": toRuleView(*record), "seq": f.Seq,
	})
	return nil
}

func (s *Server) rollbackRule(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	// 回滚同样是人的动作：它撤销一条已生效的规则，等于改 Agent 的行为。
	if err := c.requireSigned(); err != nil {
		return err
	}
	if err := c.require(ActRuleRollback); err != nil {
		return err
	}
	projectID, err := ruleProject(c)
	if err != nil {
		return err
	}
	ruleID := strings.TrimSpace(r.PathValue("ruleID"))
	if ruleID == "" {
		return errBadRequest
	}
	exists, err := s.projectExists(r.Context(), projectID)
	if err != nil {
		return err
	}
	if !exists {
		return errNotFound
	}
	var in ruleRollbackInput
	if err := decodeAgentSessionBody(w, r, &in); err != nil {
		return err
	}
	if strings.TrimSpace(in.Reason) == "" {
		writeRuleProblem(w, http.StatusUnprocessableEntity, "RULE_REASON_REQUIRED", "回滚必须写明理由")
		return nil
	}
	rolled, f, err := s.Log.RollbackRule(r.Context(), projectsLog, c.Role.String(), projectID, ruleID, in.Reason)
	if err != nil {
		return writeRuleStoreError(w, err)
	}
	view, err := s.loadRules(r.Context(), projectID)
	if err != nil {
		return err
	}
	record := view.FindRule(ruleID)
	if record == nil {
		return errNotFound
	}
	s.publish(projectsLog, store.FactRuleRolledBack, map[string]any{
		"id": projectID, "ruleId": ruleID, "version": rolled.Version, "to": rolled.RollbackTo,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"projectId": projectID, "rule": toRuleView(*record), "seq": f.Seq,
		"rolledBack": rolled.Version, "effectiveVersion": record.EffectiveVersion,
	})
	return nil
}

// writeRuleStoreError 把 store 的拒绝映射成固定状态码与机器可读的 code。
//
// 越权、缺出处与拍板不符都发生在追加之前，所以它们对应的响应也意味着「账本没有变化」。
func writeRuleStoreError(w http.ResponseWriter, err error) error {
	switch {
	case errors.Is(err, store.ErrRuleInvalid):
		writeRuleProblem(w, http.StatusUnprocessableEntity, "RULE_INVALID", err.Error())
	case errors.Is(err, store.ErrRuleScope):
		writeRuleProblem(w, http.StatusForbidden, "RULE_SCOPE_MISMATCH", err.Error())
	case errors.Is(err, store.ErrRuleNotFound):
		writeRuleProblem(w, http.StatusNotFound, "RULE_NOT_FOUND", err.Error())
	case errors.Is(err, store.ErrRuleVersionNotFound):
		writeRuleProblem(w, http.StatusNotFound, "RULE_VERSION_NOT_FOUND", err.Error())
	case errors.Is(err, store.ErrRuleActivateForbidden):
		writeRuleProblem(w, http.StatusForbidden, "RULE_ACTIVATE_FORBIDDEN", err.Error())
	case errors.Is(err, store.ErrRuleRollbackForbidden):
		writeRuleProblem(w, http.StatusForbidden, "RULE_ROLLBACK_FORBIDDEN", err.Error())
	case errors.Is(err, store.ErrRuleDigestConflict):
		writeRuleProblem(w, http.StatusConflict, "RULE_CONFLICT", err.Error())
	default:
		return err
	}
	return nil
}
