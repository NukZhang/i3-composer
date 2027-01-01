package bff

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// AD 设计视图与编辑（Gitee #IL48ZS 阶段 P8）。
//
// 本文件只做三件事：
//   - 读：把「这一版 AD 的设计视图」一次聚合出来（GET /api/artifacts/ad-design），
//     页面不为九个分区各拉一次接口；
//   - 写：编辑与对象级确认/撤销确认都落一版**未确认**的 AD 草稿，与抽取、确认
//     同一张表、同一套 CAS（PUT /api/artifacts/ad-structure?action=update 与两个
//     对象级入口）；
//   - 口径切换：把迁移口径（legacy）的单元显式切到严格口径，此后必须真实授权。
//
// 规则的边界：哪些块判不了、哪些问题拦哪道闸、四类高风险怎么判、追溯表怎么连，
// 全部由 internal/domain 给出；本层只负责选契约、做 CAS、落事实、把结论翻成状态码。

// adDesignView 是 GET /api/artifacts/ad-design 的响应：视图本身 + 按钮可用性。
type adDesignView struct {
	domain.ADDesignWorkbenchView
	// Actions 是页面上「授权 / 撤销 / 回退 / 转严格口径 / 编辑」能不能点，
	// 由服务端按权限与状态算出（前端不自己判权限）。
	Actions domain.ADDesignActions `json:"actions"`
	// Unit 是这次读取的单元（页面不必再从查询串里回填）。
	Unit string `json:"unit"`
	// ETag 是这次读取对应的结构标识，写接口用它做前置条件。
	ETag string `json:"etag"`
	// Blueprint 沿用结构视图同一份依赖核对结论：设计视图与结构化区块说同一句话。
	Blueprint adDependencyCheck `json:"blueprint"`
	// Project 是同一项目内其它单元解析出的上下游上下文（Gitee #IL4IG5）：
	// 出站/入站接口、跨单元事件生产者、actor 名称与未解析诊断。无项目归属时省略。
	Project *domain.ADUnitProjectContext `json:"project,omitempty"`
	// StageScope / SourceVersions / UpstreamDrift / PBCDesign 用于两段式 AD 闭环与防脑裂（#IL5UIB）。
	StageScope     string                  `json:"stageScope,omitempty"`
	SourceVersions *domain.ADSourceVersions `json:"sourceVersions,omitempty"`
	UpstreamDrift  *domain.ADUpstreamDrift `json:"upstreamDrift,omitempty"`
	PBCDesign      *adPBCDesignStatus      `json:"pbcDesign,omitempty"`
}

// adDesignWorkbenchView 是 GET /api/artifacts/ad-design：这一版 AD 的设计视图。
//
// 取哪份契约照 ResolveADStructure 的口径（结构 → 草稿 → 正文预填），不另起一套；
// 三份都没有时回 404 并说清「这一版 AD 没有可展示的结构」，不返一份空结构冒充。
func (s *Server) adDesignWorkbenchView(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := requireExplicitUnit(r); err != nil {
		return err
	}
	unit, err := s.registeredUnit(r.Context(), c.PBC)
	if err != nil {
		return err
	}
	v, err := s.load(r, c.PBC)
	if err != nil {
		return err
	}
	ver, ok := adLatestVersion(v)
	if !ok {
		return fmt.Errorf("%w：%s 还没有 AD 版本", errNotFound, c.PBC)
	}
	av := v.ADAuthorizations()
	prev := adLastConfirmedStructure(v, ver.V)
	view, ok := domain.BuildADDesignWorkbenchView(c.PBC, ver, v.Versions[domain.AD],
		av.Grants, av.Revokes, prev)
	if !ok {
		return fmt.Errorf("%w：AD %s 没有可展示的结构（没有结构化区块，正文里也抽不出接口或事件）",
			errNotFound, ver.V)
	}
	// 决策变化严格与「上一版 AD 的结构」比：view 看的这一版往往就是最新已确认快照，
	// 拿它和「上一份已确认」比会永远得到「没有变化」——那等于把判据说成废话。
	// 上一版没有结构化契约时不退回任何东西：判不了就如实说判不了。
	view.Decisions = domain.BuildADDesignDecisions(*view.Design, adPreviousADStructure(v, ver.V))

	// 依赖核对只对「当前生效的那一份」做：与结构化区块同一口径，同一句结论。
	deps := []domain.ADDependency{}
	if eff := domain.WithADAuthorization(domain.ResolveADStructure(c.PBC, ver), view.Authorization).Effective(); eff != nil {
		deps = eff.Dependencies
	}
	check, err := s.adBlueprintCheck(r, c.PBC, deps)
	if err != nil {
		return err
	}
	var projectCtx *domain.ADUnitProjectContext
	if proj, err := s.adUnitProject(r.Context(), c.PBC); err != nil {
		return err
	} else if proj != "" {
		ov, _, err := s.buildADProjectOverview(r, proj)
		if err != nil {
			return err
		}
		ctx := domain.BuildADUnitProjectContext(ov, c.PBC)
		ctx.Project = proj
		projectCtx = &ctx
	}
	pbcDesign, upstreamDrift := s.buildPBCDesignStatusAndDrift(r, c, unit, v)
	stageScope := ""
	var sourceVersions *domain.ADSourceVersions
	if view.Design != nil {
		stageScope = strings.TrimSpace(view.Design.StageScope)
		sourceVersions = view.Design.SourceVersions
	}
	out := adDesignView{
		ADDesignWorkbenchView: view,
		Unit:                  c.PBC,
		Actions:               domain.ADDesignActionsFor(view, c.can(ActAcceptProto)),
		ETag:                  adStructureETag(ver, av.Writes()),
		Blueprint:             check,
		Project:               projectCtx,
		StageScope:            stageScope,
		SourceVersions:        sourceVersions,
		UpstreamDrift:         upstreamDrift,
		PBCDesign:             pbcDesign,
	}
	writeJSONGzip(w, r, http.StatusOK, out)
	return nil
}

// writeJSONGzip 按请求 Accept-Encoding 对较大 JSON（>=1KB）启用 gzip 压缩，
// 降低公网访问 GET /api/artifacts/ad-design 的首屏传输耗时；不支持 gzip 时退回普通 JSON。
func writeJSONGzip(w http.ResponseWriter, r *http.Request, code int, v any) {
	raw, err := json.Marshal(v)
	if err != nil {
		writeJSON(w, code, v)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Add("Vary", "Accept-Encoding")
	if len(raw) >= 1024 && r != nil && acceptsGzipEncoding(r.Header.Get("Accept-Encoding")) {
		var gzBuf bytes.Buffer
		gz, gerr := gzip.NewWriterLevel(&gzBuf, gzip.BestSpeed)
		if gerr == nil {
			if _, werr := gz.Write(raw); werr == nil && gz.Close() == nil && gzBuf.Len() < len(raw) {
				w.Header().Set("Content-Encoding", "gzip")
				w.Header().Set("Content-Length", strconv.Itoa(gzBuf.Len()))
				w.WriteHeader(code)
				_, _ = w.Write(gzBuf.Bytes())
				return
			}
		}
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	w.WriteHeader(code)
	_, _ = w.Write(raw)
}

// adStructureWrite 是 PUT /api/artifacts/ad-structure 的请求体（抽取 / 确认 / 编辑共用）。
//
// Structure 与 Patch 共用一个 JSON 键（structure）但类型不同，所以先解成原始 JSON
// 再按动作各解一次：确认要的是整份契约，编辑要的是块级补丁（只给被改的那一块）。
// decodeADStructureWrite 负责这次二次解码。
type adStructureWrite struct {
	Action   string          `json:"action"`
	Expected string          `json:"expected"`
	Raw      json.RawMessage `json:"structure"`
	Note     string          `json:"note"`
}

// decodeADStructureWrite 解出写请求体，并按动作把 structure 解成契约。
//
// 只有 extract / confirm 需要整份契约。update 收的是块级补丁（形状随块而变，且
// 允许只给被改的那一条），提前按 ADContract 解会让「块给错形状」变成一句泛泛的
// 「structure 解析失败」；补丁的形状判定交给 domain.MergeADStructure，它知道是哪
// 一块、给出稳定 code。未知动作同样不在这里解契约：要让「action 只能是 …」先说出口。
func decodeADStructureWrite(w http.ResponseWriter, r *http.Request) (adStructureWrite, *domain.ADContract, error) {
	var in adStructureWrite
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil {
		return in, nil, fmt.Errorf("%w：%v", errBadRequest, err)
	}
	if in.Action != "extract" && in.Action != "confirm" {
		return in, nil, nil
	}
	if len(in.Raw) == 0 || string(in.Raw) == "null" {
		return in, nil, nil
	}
	var c domain.ADContract
	if err := json.Unmarshal(in.Raw, &c); err != nil {
		return in, nil, fmt.Errorf("%w：structure 解析失败：%v", errBadRequest, err)
	}
	return in, &c, nil
}

// adUpdateStructure 是 PUT /api/artifacts/ad-structure 的 action=update 分支。
//
// 与 extract / confirm 同一个入口、同一张表，但**自己负责前置条件**：
// saveADStructure 在 action=update 时先分流到这里，由 adWriteContext 做那一处
// CAS 判定（否则同一份 expected 会在两个地方各判一次，后一次是死代码）。
//   - expected 认版本号或 ETag，过期即 409；
//   - 落账前过草稿闸（只记录不拦），把诊断原样回报给页面；
//   - 已确认对象被改动或删除时按 CONFIRMED_OBJECT_CHANGED 拒绝（这是保护，不是提示）；
//   - 内容变化时沿用 adAutoRevokeOnEdit 撤销当前授权，不另写一条撤销逻辑；
//   - 落出的是一版**未确认**的草稿，返回新版本号与新 ETag。
func (s *Server) adUpdateStructure(w http.ResponseWriter, r *http.Request, c reqCtx,
	in adStructureWrite, patch json.RawMessage) error {
	v, cur, auths, done, err := s.adWriteContext(w, r, c, in.Expected)
	if done || err != nil {
		return err
	}
	base, ok := adEditableBase(c.PBC, cur)
	if !ok {
		return fmt.Errorf("%w：AD %s 没有可编辑的结构，先按正文抽取一版", errBadRequest, cur.V)
	}
	next, patchIssues := domain.MergeADStructure(base, patch)
	if blocking := domain.BlockingDesignIssues(patchIssues); len(blocking) > 0 {
		return fmt.Errorf("%w：编辑不成立：%s（%s @ %s）",
			errBadRequest, blocking[0].Text, blocking[0].Code, blocking[0].Path)
	}
	next = domain.NormalizeADContract(next)
	next.Confirmed = false
	next.ConfirmedBy, next.ConfirmedAt = "", ""
	if strings.TrimSpace(next.ExtractedFrom) == "" {
		next.ExtractedFrom = cur.V
	}
	next = domain.StampADSchemaVersion(next)
	// 草稿闸：只记录不拦，诊断原样回报。规则一条都没在这里重写。
	issues := domain.ValidateADDesignForGate(domain.ADGateDraft, c.PBC, next, nil, false)
	// 已确认对象保护：改动/删除上一份已确认快照里的对象一律拒绝。
	if prev := adLastConfirmedStructure(v, cur.V); prev != nil {
		if blocking := domain.ADConfirmedObjectChanged(c.PBC, *prev, next); len(blocking) > 0 {
			return fmt.Errorf("%w：改动或删除了已确认对象：%s（%s @ %s）；先显式撤销确认再改",
				errBadRequest, blocking[0].Text, blocking[0].Code, blocking[0].Path)
		}
	}
	// 删除引用校验（Gitee #IL4HNO）：删掉的对象还被别的对象引用时拒绝整次编辑，
	// 不落一份悬空契约。只判这次删除造成的悬空引用，不混入历史诊断。
	if refBlocking := domain.ADRemovedIDReferences(base, next); len(refBlocking) > 0 {
		return fmt.Errorf("%w：被引用的对象不能直接删除：%s（%s @ %s）；先调整引用再删",
			errBadRequest, refBlocking[0].Text, refBlocking[0].Code, refBlocking[0].Path)
	}
	note := strings.TrimSpace(in.Note)
	if note == "" {
		note = "编辑结构化契约（未确认）"
	}
	nv, revoked, ver, err := s.appendADDraft(r, c, v, cur, next, note)
	if err != nil {
		if errors.Is(err, store.ErrSnapshotChanged) {
			return adWriteConflict(w, cur, auths, firstNonEmpty(r.Header.Get("If-Match"), in.Expected))
		}
		return err
	}
	out := map[string]any{
		"artifact": domain.AD, "version": nv, "confirmed": false,
		"etag":   adStructureETag(ver, auths+1),
		"issues": issues, "blocking": domain.GateBlockingIssues(domain.ADGateDraft, issues),
	}
	// 补丁里没被采纳的诊断（盖章字段被忽略）单独回报：页面要能说清「这一项没生效」，
	// 而不是让人以为 decisionStatus 也一起存了。
	if len(patchIssues) > 0 {
		out["patchIssues"] = patchIssues
	}
	if revoked != nil {
		out["revokedGrantId"] = revoked.GrantID
		out["revokedReason"] = revoked.Reason
	}
	writeJSON(w, http.StatusCreated, out)
	return nil
}

// adConfirmObjects 是 POST /api/artifacts/ad-design/confirm-objects：
// 对象级确认（点名到 ID），落一版新的未确认草稿。
func (s *Server) adConfirmObjects(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActAcceptProto); err != nil {
		return err
	}
	if err := requireExplicitUnit(r); err != nil {
		return err
	}
	if _, err := s.registeredUnit(r.Context(), c.PBC); err != nil {
		return err
	}
	var in struct {
		IDs      []string `json:"ids"`
		Expected string   `json:"expected"`
		Note     string   `json:"note"`
		// By / At 只为兼容调用方习惯而收下，**不采信**：确认是谁做的由会话决定，
		// 与「确认整份」同一约定（见 saveADStructure 的 confirm 分支）。
		By string `json:"by"`
		At string `json:"at"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	v, cur, auths, done, err := s.adWriteContext(w, r, c, in.Expected)
	if done || err != nil {
		return err
	}
	base, ok := adEditableBase(c.PBC, cur)
	if !ok {
		return fmt.Errorf("%w：AD %s 没有可确认的结构，先按正文抽取一版", errBadRequest, cur.V)
	}
	res := domain.ConfirmADDesignObjects(base, in.IDs, s.seat(c), nowStamp())
	if blocking := domain.BlockingDesignIssues(res.Issues); len(blocking) > 0 {
		return fmt.Errorf("%w：对象级确认不成立：%s（%s @ %s）",
			errBadRequest, blocking[0].Text, blocking[0].Code, blocking[0].Path)
	}
	next := domain.NormalizeADContract(res.Design)
	next.Confirmed = false
	next.ConfirmedBy, next.ConfirmedAt = "", ""
	next = domain.StampADSchemaVersion(next)
	note := strings.TrimSpace(in.Note)
	if note == "" {
		note = "对象级确认：" + strings.Join(res.Stamped, "、")
	}
	nv, revoked, ver, err := s.appendADDraft(r, c, v, cur, next, note)
	if err != nil {
		if errors.Is(err, store.ErrSnapshotChanged) {
			return adWriteConflict(w, cur, auths, in.Expected)
		}
		return err
	}
	out := map[string]any{
		"version": nv, "confirmed": false, "etag": adStructureETag(ver, auths+1),
		"stamped": res.Stamped, "issues": res.Issues,
	}
	if revoked != nil {
		out["revokedGrantId"] = revoked.GrantID
		out["revokedReason"] = revoked.Reason
	}
	writeJSON(w, http.StatusCreated, out)
	return nil
}

// adRevokeConfirm 是 POST /api/artifacts/ad-design/revoke-confirm：
// 撤销对象级（或整份）确认。撤销同样是明确动作：who/when/reason 缺一项就不执行。
func (s *Server) adRevokeConfirm(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActAcceptProto); err != nil {
		return err
	}
	if err := requireExplicitUnit(r); err != nil {
		return err
	}
	if _, err := s.registeredUnit(r.Context(), c.PBC); err != nil {
		return err
	}
	var in struct {
		ObjectIDs []string `json:"objectIds"`
		Reason    string   `json:"reason"`
		Expected  string   `json:"expected"`
		Note      string   `json:"note"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	if strings.TrimSpace(in.Reason) == "" {
		return fmt.Errorf("%w：撤销确认必须写原因（reason）", errBadRequest)
	}
	v, cur, auths, done, err := s.adWriteContext(w, r, c, in.Expected)
	if done || err != nil {
		return err
	}
	base, ok := adEditableBase(c.PBC, cur)
	if !ok {
		return fmt.Errorf("%w：AD %s 没有可撤销确认的结构", errBadRequest, cur.V)
	}
	rev := domain.ADConfirmRevocation{
		ObjectIDs: in.ObjectIDs, By: s.seat(c), At: nowStamp(), Reason: strings.TrimSpace(in.Reason),
	}
	next, issues := domain.RevokeADDesignConfirmation(base, rev)
	if blocking := domain.BlockingDesignIssues(issues); len(blocking) > 0 {
		return fmt.Errorf("%w：撤销确认不成立：%s（%s @ %s）",
			errBadRequest, blocking[0].Text, blocking[0].Code, blocking[0].Path)
	}
	next = domain.NormalizeADContract(next)
	next.Confirmed = false
	next.ConfirmedBy, next.ConfirmedAt = "", ""
	next = domain.StampADSchemaVersion(next)
	note := strings.TrimSpace(in.Note)
	if note == "" {
		note = rev.Text()
	}
	nv, revoked, ver, err := s.appendADDraft(r, c, v, cur, next, note)
	if err != nil {
		if errors.Is(err, store.ErrSnapshotChanged) {
			return adWriteConflict(w, cur, auths, in.Expected)
		}
		return err
	}
	out := map[string]any{
		"version": nv, "confirmed": false, "etag": adStructureETag(ver, auths+1),
		"revocation": rev, "issues": issues,
	}
	if revoked != nil {
		out["revokedGrantId"] = revoked.GrantID
		out["revokedReason"] = revoked.Reason
	}
	writeJSON(w, http.StatusCreated, out)
	return nil
}

// adAuthorizeTransition 是 POST /api/artifacts/ad-structure/authorize/transition：
// 把单元从迁移口径（legacy）显式切到严格口径。
//
// 做法只有一条：写一条撤销事实，指向合成 ID ADLegacyGrantID(unit)，reason=manual、
// auto=false。此后这个单元在账本上出现过授权/撤销事实，ADAuthorizationFor 会走严格
// 分支——没有真实授权就是未授权，页面上「已授权」不会再凭「已确认」自动成立。
//
// 只对 authorization.legacy=true 的单元可用：其余单元本来就在严格口径里（或没有
// 可切换的东西），切它等于往账本里写一条无意义的撤销，因此 400 并说清原因。
func (s *Server) adAuthorizeTransition(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActAcceptProto); err != nil {
		return err
	}
	if err := requireExplicitUnit(r); err != nil {
		return err
	}
	if _, err := s.registeredUnit(r.Context(), c.PBC); err != nil {
		return err
	}
	var in struct {
		Expected string `json:"expected"`
		Note     string `json:"note"`
	}
	if r.Body != nil {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil && !errors.Is(err, http.ErrBodyReadAfterClose) {
			// 空请求体是允许的（页面只带 expected 也可以不带）；只拒绝解不出来的 JSON。
			if !strings.Contains(err.Error(), "EOF") {
				return fmt.Errorf("%w：%v", errBadRequest, err)
			}
		}
	}
	v, cur, auths, done, err := s.adWriteContext(w, r, c, in.Expected)
	if done || err != nil {
		return err
	}
	av := v.ADAuthorizations()
	auth := domain.ADAuthorizationFor(c.PBC, cur, v.Versions[domain.AD], av.Grants, av.Revokes)
	if !auth.Legacy {
		// 说清三种「不能切」：已经严格口径、没有结构、结构未确认。
		why := "这个单元已经按严格口径判定（账本里存在授权或撤销事实）"
		if auth.Migration && !auth.Authorized {
			why = "这个单元没有可切换的迁移授权：" + nonEmptyOr(auth.Reason, "结构未确认或过不了授权闸")
		}
		return fmt.Errorf("%w：%s，不需要也不能转严格口径", errBadRequest, why)
	}
	legacyGrant := domain.ADAuthorization{
		Unit: c.PBC, ADVersion: auth.ADVersion, Digest: auth.Digest,
		GrantID: domain.ADLegacyGrantID(c.PBC),
	}
	rev := domain.NewADAuthorizationRevocation(c.PBC, legacyGrant, s.seat(c), nowStamp(),
		domain.ADRevokeReasonManual, false)
	if blocking := domain.BlockingDesignIssues(domain.ValidateADAuthorizationRevocation(rev)); len(blocking) > 0 {
		return fmt.Errorf("%w：撤销记录不完整：%s（%s @ %s）",
			errBadRequest, blocking[0].Text, blocking[0].Code, blocking[0].Path)
	}
	if _, err := s.Log.Append(r.Context(), c.PBC, store.FactADAuthorizationRevoked, s.seat(c), rev,
		store.AppendCondition{AfterSeq: v.Seq}); err != nil {
		if errors.Is(err, store.ErrSnapshotChanged) {
			return adWriteConflict(w, cur, auths, firstNonEmpty(r.Header.Get("If-Match"), in.Expected))
		}
		return err
	}
	s.publish(c.PBC, store.FactADAuthorizationRevoked, map[string]any{
		"grantId": rev.GrantID, "reason": rev.Reason, "transition": "strict",
	})
	// 读回切完之后的结论：页面直接拿它显示「未授权，需重新授权」，不用自己推。
	after := v
	if fresh, err := s.load(r, c.PBC); err == nil {
		after = fresh
	}
	avAfter := after.ADAuthorizations()
	state := domain.ADAuthorizationFor(c.PBC, cur, after.Versions[domain.AD], avAfter.Grants, avAfter.Revokes)
	out := map[string]any{
		"unit": c.PBC, "revokedGrantId": rev.GrantID, "reason": rev.Reason,
		"legacy": false, "authorization": state,
		"etag": adStructureETag(cur, avAfter.Writes()),
	}
	if note := strings.TrimSpace(in.Note); note != "" {
		out["note"] = note
	}
	writeJSON(w, http.StatusCreated, out)
	return nil
}

// adEditableBase 取「编辑要基于的那份契约」：与设计视图同一口径（结构 → 草稿 → 预填）。
//
// 已确认的结构同样可编辑：编辑落出来的是一版**未确认**的新草稿，已确认的那一版
// 一个字节都不动；改动已确认对象由保护判定拦（CONFIRMED_OBJECT_CHANGED）。
func adEditableBase(unit string, cur domain.Version) (domain.ADContract, bool) {
	res := domain.ResolveADStructure(unit, cur)
	switch {
	case res.Structure != nil:
		return *res.Structure, true
	case res.Draft != nil:
		return *res.Draft, true
	case res.Preview != nil:
		return *res.Preview, true
	}
	return domain.ADContract{}, false
}

// adWriteContext 取写接口共用的前置：最新版、授权写次数与 CAS 判定。
//
// done=true 表示已经把冲突响应写出去了（调用方直接 return nil 即可）。
func (s *Server) adWriteContext(w http.ResponseWriter, r *http.Request, c reqCtx, expected string) (
	v *store.View, cur domain.Version, auths int, done bool, err error) {
	v, err = s.load(r, c.PBC)
	if err != nil {
		return nil, domain.Version{}, 0, false, err
	}
	cur, ok := adLatestVersion(v)
	if !ok {
		return nil, domain.Version{}, 0, false,
			fmt.Errorf("%w：%s 还没有 AD 版本，先生成或上传一版 AD", errBadRequest, c.PBC)
	}
	auths = v.ADAuthorizations().Writes()
	if !adETagMatches(r, cur, expected, auths) {
		return nil, cur, auths, true, adWriteConflict(w, cur, auths, firstNonEmpty(r.Header.Get("If-Match"), expected))
	}
	return v, cur, auths, false, nil
}

// appendADDraft 落一版新的 AD 草稿，并在内容变化时自动撤销当前授权。
//
// 与 saveADStructure 的写路径同一套：新版结构 + （必要时）一条撤销事实在同一次
// Append 里落链（Before 共用一次 head CAS），读者不会读到「新内容还挂着旧授权」。
func (s *Server) appendADDraft(r *http.Request, c reqCtx, v *store.View, cur domain.Version,
	next domain.ADContract, note string) (string, *domain.ADAuthorizationRevocation, domain.Version, error) {
	nv, err := domain.NextVersion(cur.V)
	if err != nil {
		return "", nil, domain.Version{}, fmt.Errorf("%w：%v", errBadRequest, err)
	}
	latest := func(x domain.Artifact) string { return domain.Latest(v.Versions, x) }
	at := nowStamp()
	by := s.seat(c)
	md := s.adMarkdownForWrite(r.Context(), c.PBC, cur.MD, nv, by, at, next)
	ver := domain.Version{
		T: domain.AD, V: nv, At: at, By: by,
		Source: domain.SourceManual, DF: domain.DeriveRefs(domain.AD, latest), St: domain.StDraft,
		Note: note, MD: md, Structured: &next,
	}
	revoked := adAutoRevokeOnEdit(v, c.PBC, next, by, domain.ADRevokeReasonContentChanged)
	cond := store.AppendCondition{AfterSeq: v.Seq}
	if revoked != nil {
		cond.Before = []store.PendingFact{{Type: store.FactADAuthorizationRevoked, Payload: *revoked}}
	}
	if _, err := s.Log.Append(r.Context(), c.PBC, store.FactArtifactDrafted, by, ver, cond); err != nil {
		return "", nil, domain.Version{}, err
	}
	s.publish(c.PBC, "artifact.drafted", map[string]any{"artifact": string(domain.AD), "version": nv})
	s.TriggerDefaultGitLabDocSync(c.PBC, by, fmt.Sprintf("同步 AD %s（%s）", nv, note))
	return nv, revoked, ver, nil
}
