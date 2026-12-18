package bff

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 本文件补的是对话工作台里四个「人的确认闸门」（Gitee #IL41ZO）：
//   - confirm_brd：确认某一版 BRD；
//   - accept_artifact：把某一版 PRD / AD / AT 接受为当前版；
//   - lock_backlog_inputs：锁定 Backlog 五类输入快照；
//   - propose_release：发起项目级发布批次。
//
// 四者都是 L2：工具只产出一张挂起的确认卡（proposeSessionL2Decision），人批准之后
// 由 executeApprovedDecisionAction 调既有 HTTP 入口真正落账。工具自己一条业务事实都不写。
//
// 为什么不做成低风险直写：
//   - lock_backlog_inputs 本来就是「人对这一组输入的确认」，superagent_delivery.go 里
//     那句话（工具不代锁）不变，只是现在人可以在对话里批准这一下，而不是被迫切到页面；
//   - 确认 BRD、接受制品决定的是「接下来所有交付按哪一版口径做」，发布决定「哪一批上线」，
//     都属于不可逆或影响面大的决定，按宪法与既有口径必须留人的结论。
//
// 权限在提案时就先判：缺对应动作的调用者连卡都挂不出来，账本里也就不会多出一条
// decision.requested 之外的任何东西；批准之后执行时由 HTTP 入口按批准人的角色再判一次，
// 两边同一张动作表（session.go 的 workbenchActs / guestActs）。

// superAgentCanAct 用与 HTTP 入口同一张动作表判权限。
//
// 为什么不另立名单：工具内每次读写都用自己的角色签发内部请求（invokeAsRole），
// 「角色有效」等价于「签名会话」；角色无效时落进 guestActs，与 HTTP 层同一结论。
// 四个闸门在 HTTP 层都要求签名会话（confirmBRD / acceptArtifact / lockBacklogInputs
// 显式 requireSigned，release 要的 ActTag 不在 guestActs 里），所以这里只认签名会话，
// 访客即使有同名动作（如 ActBrd、ActAcceptAT）也不能挂卡。
func superAgentCanAct(role Role, act Act) bool {
	return role.Valid() && reqCtx{Role: role, Signed: true}.can(act)
}

// superAgentActRefusal 是越权时的统一说法：说明缺哪个动作，并说明没有落任何事实。
//
// 动作名按常量名写（ActTag / ActBrd / ActBacklogLock / ActAcceptAT / ActAcceptProto）：
// 人对照代码与日志时能直接搜到那一行，而 Act 的字符串值（tag / brd / …）在别处还当数据用。
func superAgentActRefusal(name string, act Act) error {
	return fmt.Errorf("当前调用者没有 %s 权限，不能执行 %s；本次没有写入任何事实", actName(act), name)
}

// actName 给出动作的常量名。四个闸门用到的动作都列在这里；新增时一并补上，
// 免得拒绝原因里出现一个看不懂的短名。
func actName(act Act) string {
	switch act {
	case ActBrd:
		return "ActBrd"
	case ActPbc:
		return "ActPbc"
	case ActPrd:
		return "ActPrd"
	case ActBacklog:
		return "ActBacklog"
	case ActBacklogLock:
		return "ActBacklogLock"
	case ActAcceptAT:
		return "ActAcceptAT"
	case ActAcceptProto:
		return "ActAcceptProto"
	case ActTag:
		return "ActTag"
	}
	return "Act(" + string(act) + ")"
}

// superAgentGateNav 让四个闸门工具都把用户领到「这件事在交付工作台的哪一页」。
func superAgentGateNav(view, proj, unit, artifact, label string) *store.SessionNavTarget {
	return &store.SessionNavTarget{View: view, ProjectID: proj, UnitID: unit, Artifact: artifact, Label: label}
}

// ---------- confirm_brd ----------

// toolConfirmBRD 提请确认某一版 BRD（L2）。
//
// version 必填：BRD 版本线上可能同时有「已确认的旧版」和「待确认的新版」，
// 不指定就确认最新等于替人猜他要确认哪一版。
func (s *Server) toolConfirmBRD(ctx context.Context, req domain.ProjectSessionRun, raw string) (superAgentToolOutcome, error) {
	var args struct {
		Proj    string `json:"proj"`
		Version string `json:"version"`
		Reason  string `json:"reason"`
	}
	if err := decodeToolArgs(raw, &args); err != nil {
		return superAgentToolOutcome{}, err
	}
	role := Role(strings.TrimSpace(req.Role))
	if !superAgentCanAct(role, ActBrd) {
		return superAgentToolOutcome{}, superAgentActRefusal("confirm_brd", ActBrd)
	}
	proj := strings.TrimSpace(args.Proj)
	if proj == "" {
		proj = strings.TrimSpace(req.ProjectID)
	}
	version := strings.TrimSpace(args.Version)
	reason := strings.TrimSpace(args.Reason)
	if proj == "" {
		return superAgentToolOutcome{}, errors.New("缺少 proj：确认 BRD 需要指明项目")
	}
	if version == "" {
		return superAgentToolOutcome{}, errors.New("缺少 version：确认 BRD 必须指明要确认哪一版，不接受「默认最新」")
	}
	nav := superAgentGateNav("brd", proj, "", "brd", "查看项目 "+proj+" 的 BRD")
	brd, err := s.loadBRD(ctx, proj)
	if err != nil {
		return superAgentToolOutcome{NavTarget: nav}, err
	}
	target := brd.Version(version)
	if target == nil {
		return superAgentToolOutcome{NavTarget: nav}, fmt.Errorf("BRD 版本 %s 不存在；当前最新是 %s", version, brdVersionName(brd.Latest()))
	}
	if target.St == domain.StAccepted {
		return superAgentToolOutcome{NavTarget: nav}, fmt.Errorf("BRD %s 已经是当前确认版本，无需再次确认", version)
	}
	if latest := brd.Latest(); latest == nil || latest.V != version || target.St != domain.StDraft {
		return superAgentToolOutcome{NavTarget: nav}, fmt.Errorf("BRD %s 已不是最新草稿（当前最新是 %s，状态 %s），请刷新后重新选择版本",
			version, brdVersionName(brd.Latest()), target.St)
	}
	// 评审结论为有阻断项时，确认必须留下为什么——判据与 confirmBRD 一致，
	// 提前在这里说清，而不是等批准后由后端拒绝。
	if review := brd.ReviewOf(version); review != nil && review.Verdict == store.BRDVerdictBlock && reason == "" {
		return superAgentToolOutcome{NavTarget: nav}, errors.New("这一版 BRD 的评审结论为有阻断项：确认必须给出 reason 说明为什么仍然确认")
	}
	question := fmt.Sprintf("是否批准确认项目 %s 的 BRD %s 为当前口径？", proj, version)
	if reason != "" {
		question += " 理由：" + reason
	}
	return s.proposeSessionL2Decision(ctx, req, "confirm_brd", question, "artifact", "brd:"+proj, nil,
		map[string]any{"proj": proj, "version": version, "reason": reason},
		map[string]any{"projectId": proj, "version": version, "reason": reason},
		nav,
	)
}

// brdVersionName 用于把「不存在哪一版」说清楚，空版本线给一句人话。
func brdVersionName(v *store.BRDVersion) string {
	if v == nil {
		return "（还没有任何版本）"
	}
	return v.V
}

// ---------- accept_artifact ----------

// toolAcceptArtifact 提请接受指定单元的某一版制品（L2）。
//
// 前置（上游已接受、版本仍在、仍在草稿态）用 checkArtifactAccept 判，
// 与 POST /api/artifacts/accept 同一段代码：对话台与交付台不会给出两种结论。
func (s *Server) toolAcceptArtifact(ctx context.Context, req domain.ProjectSessionRun, raw string) (superAgentToolOutcome, error) {
	var args struct {
		UnitID   string `json:"unitId"`
		Artifact string `json:"artifact"`
		Version  string `json:"version"`
		Reason   string `json:"reason"`
	}
	if err := decodeToolArgs(raw, &args); err != nil {
		return superAgentToolOutcome{}, err
	}
	args.UnitID = strings.TrimSpace(args.UnitID)
	args.Version = strings.TrimSpace(args.Version)
	args.Reason = strings.TrimSpace(args.Reason)
	kindName, ok := normalizeArtifactKind(args.Artifact)
	t := domain.Artifact(kindName)
	if !ok || !acceptArtifactKind(t) {
		return superAgentToolOutcome{}, fmt.Errorf("artifact 只能是 %s，收到 %q", acceptArtifactKindList(), args.Artifact)
	}
	role := Role(strings.TrimSpace(req.Role))
	if !superAgentCanAct(role, actFor(t)) {
		return superAgentToolOutcome{}, superAgentActRefusal("accept_artifact", actFor(t))
	}
	if args.UnitID == "" {
		return superAgentToolOutcome{}, errors.New("缺少 unitId")
	}
	if args.Version == "" {
		return superAgentToolOutcome{}, errors.New("缺少 version：接受制品必须指明要接受哪一版，不接受「默认最新」")
	}
	u, found, err := s.lookupUnitProject(ctx, args.UnitID)
	if err != nil {
		return superAgentToolOutcome{}, err
	}
	nav := superAgentGateNav("plan", "", args.UnitID, strings.ToLower(kindName), "查看单元 "+args.UnitID+" 的 "+artifactAction(t))
	if !found {
		return superAgentToolOutcome{NavTarget: nav}, fmt.Errorf("交付单元 %s 不存在", args.UnitID)
	}
	nav.ProjectID = u.Proj
	facts, err := s.Log.Load(ctx, u.ID)
	if err != nil {
		return superAgentToolOutcome{NavTarget: nav}, err
	}
	v, err := store.Project(u.ID, facts)
	if err != nil {
		return superAgentToolOutcome{NavTarget: nav}, err
	}
	check := checkArtifactAccept(v, t, args.Version)
	if !check.Found {
		return superAgentToolOutcome{NavTarget: nav}, fmt.Errorf("%s；当前最新是 %s", check.Blocked, latestVersionName(v, t))
	}
	if check.Accepted {
		return superAgentToolOutcome{NavTarget: nav}, fmt.Errorf("%s %s 已经是单元 %s 的当前版本，无需再次接受", artifactAction(t), args.Version, u.ID)
	}
	if check.Blocked != "" {
		return superAgentToolOutcome{NavTarget: nav}, errors.New(check.Blocked)
	}
	question := fmt.Sprintf("是否批准接受单元 %s 的 %s %s 为当前版本？（来源：%s）",
		u.ID, artifactAction(t), args.Version, sourceLabel(check.Version))
	if args.Reason != "" {
		question += " 说明：" + args.Reason
	}
	return s.proposeSessionL2Decision(ctx, req, "accept_artifact", question, "artifact", u.ID+":"+string(t), nil,
		map[string]any{
			"unitId": u.ID, "projectId": u.Proj,
			"artifact": string(t), "version": args.Version, "reason": args.Reason,
		},
		map[string]any{
			"projectId": u.Proj, "unitId": u.ID, "artifact": string(t),
			"version": args.Version, "source": check.Version.Source, "reason": args.Reason,
		},
		nav,
	)
}

func latestVersionName(v *store.View, t domain.Artifact) string {
	if ver, ok := domain.LatestVersion(v.Versions, t); ok {
		return ver.V
	}
	return "（没有版本）"
}

// sourceLabel 把来源换成给人看的一句话。AI 草稿被接受之后仍然是 AI 草稿，
// 它不会因为「当前版」这个身份变成人写下的口径。
func sourceLabel(ver domain.Version) string {
	if strings.TrimSpace(ver.Source) == "" {
		return "未标注"
	}
	return ver.Source
}

// ---------- lock_backlog_inputs ----------

// toolLockBacklogInputs 提请锁定 Backlog 输入快照（L2）。
//
// 之前 generate_backlog 遇到未锁定时只能让人去页面点；现在这条确认在对话里就能做完，
// 但仍然是「人批准这一组输入」这件事，工具不代锁。
//
// token 是可选的核对凭据：给了就要求与当前前置检查算出的一致，不一致（输入在此期间变了）
// 直接拒绝并点名——不拿旧快照去锁新输入。
func (s *Server) toolLockBacklogInputs(ctx context.Context, req domain.ProjectSessionRun, raw string) (superAgentToolOutcome, error) {
	var args struct {
		UnitID string `json:"unitId"`
		Token  string `json:"token"`
	}
	if err := decodeToolArgs(raw, &args); err != nil {
		return superAgentToolOutcome{}, err
	}
	args.UnitID = strings.TrimSpace(args.UnitID)
	args.Token = strings.TrimSpace(args.Token)
	role := Role(strings.TrimSpace(req.Role))
	if !superAgentCanAct(role, ActBacklogLock) {
		return superAgentToolOutcome{}, superAgentActRefusal("lock_backlog_inputs", ActBacklogLock)
	}
	if args.UnitID == "" {
		return superAgentToolOutcome{}, errors.New("缺少 unitId")
	}
	u, found, err := s.lookupUnitProject(ctx, args.UnitID)
	if err != nil {
		return superAgentToolOutcome{}, err
	}
	if !found {
		return superAgentToolOutcome{}, fmt.Errorf("交付单元 %s 不存在", args.UnitID)
	}
	nav := superAgentBacklogNav(u)
	pre, err := s.readSuperAgentBacklogInputs(ctx, role, u)
	if err != nil {
		return superAgentToolOutcome{NavTarget: nav}, err
	}
	if !pre.Ready {
		missing := missingBacklogInputs(pre)
		if len(missing) == 0 {
			return superAgentToolOutcome{NavTarget: nav}, errors.New("Backlog 输入未就绪，后端没有给出缺口明细")
		}
		return superAgentToolOutcome{NavTarget: nav}, fmt.Errorf("Backlog 输入还不齐，暂不锁定：%s", strings.Join(missing, "；"))
	}
	if pre.Token == "" {
		return superAgentToolOutcome{NavTarget: nav}, errors.New("前置检查没有给出锁定凭据，无法确认输入是否仍是这一组")
	}
	if args.Token != "" && args.Token != pre.Token {
		return superAgentToolOutcome{NavTarget: nav}, fmt.Errorf("输入在核对之后已经变化（给出的 token %s 与当前 %s 不一致）：请重新核对前置检查再锁定",
			shortDigest(args.Token), shortDigest(pre.Token))
	}
	question := fmt.Sprintf("是否批准锁定单元 %s 的 Backlog 五类输入快照 %s？锁定之后生成的 Backlog 就按这一组输入出草稿。",
		u.ID, shortDigest(pre.Token))
	return s.proposeSessionL2Decision(ctx, req, "lock_backlog_inputs", question, "artifact", u.ID, nil,
		map[string]any{"unitId": u.ID, "projectId": u.Proj, "token": pre.Token},
		map[string]any{"projectId": u.Proj, "unitId": u.ID, "token": pre.Token},
		nav,
	)
}

// ---------- propose_release ----------

// superAgentReleaseArgs 是发布提案的参数。canary 只在 mode=gray 时有意义。
//
// Env 保留在结构里只是为了能让 decodeToolArgs 接住旧调用，它不再被使用：
// 传了非空 env 会被明确拒绝并要求省略（Gitee #IL41ZX）。环境由人在卡片上选，
// 悄悄忽略会让模型以为「我说了发 UAT」，而人看到的卡上其实四个环境都在。
type superAgentReleaseArgs struct {
	Proj   string      `json:"proj"`
	Env    string      `json:"env"`
	Units  []string    `json:"units"`
	Mode   string      `json:"mode"`
	Canary canaryInput `json:"canary"`
	Note   string      `json:"note"`
}

// releaseEnvOptionKeys 把环境名映射成卡片选项的稳定 key。
//
// 为什么 key 用 ASCII 而不是直接用「预发」「生产」：key 要落账本、要被外部工具
// 与命令行原样传来传去（optionKey 走 JSON、走 CLI 参数），中文键在 URL 与日志里
// 容易被转义成另一串字节。Label 仍然是给人看的中文/大写环境名，映射只有这一处。
var releaseEnvOptionKeys = []struct {
	Key   string
	Env   string
	Label string
	Desc  string
}{
	{"sit", "SIT", "SIT", "系统集成测试环境，验证这一批能装起来、冒烟能过"},
	{"uat", "UAT", "UAT", "用户验收环境，业务方按验收清单过一遍"},
	{"staging", "预发", "预发", "生产同构的预发环境，上线前最后一道"},
	{"prod", "生产", "生产", "正式环境：批次锁定 tag 与 digest，只能整批回滚"},
}

// releaseEnvOptions 把发布环境翻译成卡片选项。
func releaseEnvOptions() []domain.DecisionOption {
	out := make([]domain.DecisionOption, 0, len(releaseEnvOptionKeys))
	for _, row := range releaseEnvOptionKeys {
		out = append(out, domain.DecisionOption{Key: row.Key, Label: row.Label, Description: row.Desc})
	}
	return out
}

// releaseEnvOfOption 把选中的 optionKey 还原成发布入口认的环境名。
// 找不到就返回空串：调用方据此拒绝，不拿一个猜出来的环境去发。
func releaseEnvOfOption(optionKey string) string {
	for _, row := range releaseEnvOptionKeys {
		if row.Key == optionKey {
			return row.Env
		}
	}
	return ""
}

// releaseUnitPrecheck 只读核对「这些单元现在能不能进这一批」。
//
// 判据与 release handler 的锁定清单一致：单元属于该项目、HEAD 打过 tag、有 digest。
// 提前核对是为了让人在批准之前就看到「哪一条还差什么」，而不是批准之后执行时才发现。
func (s *Server) releaseUnitPrecheck(ctx context.Context, proj string, units []string) ([]store.Unit, error) {
	uv, err := s.loadUnits(ctx)
	if err != nil {
		return nil, err
	}
	byID := map[string]store.Unit{}
	for _, u := range uv.Units {
		if u.Proj == proj {
			byID[u.ID] = u
		}
	}
	out := make([]store.Unit, 0, len(units))
	for _, id := range units {
		u, ok := byID[id]
		if !ok {
			return nil, fmt.Errorf("单元 %s 不属于项目 %s", id, proj)
		}
		facts, err := s.Log.Load(ctx, id)
		if err != nil {
			return nil, err
		}
		v, err := store.Project(id, facts)
		if err != nil {
			return nil, err
		}
		if len(v.Commits) == 0 {
			return nil, fmt.Errorf("%s 还没有提交，不能进发布批次", id)
		}
		h := v.Commits[0]
		if h.Tag == "" {
			return nil, fmt.Errorf("%s 还没打 tag，不能进发布批次：先在验证页打 tag", u.Name)
		}
		if h.Digest == "" {
			return nil, fmt.Errorf("%s 的 HEAD（%s，tag %s）没有 digest，不能进发布批次", id, h.No, h.Tag)
		}
		out = append(out, u)
	}
	return out, nil
}

// toolProposeRelease 提请发起项目级发布（L2）。
//
// 参数带项目、单元清单、方式；gray 还带分批计划。执行走既有
// POST /api/projects/{id}/orch/release，不在这里新写一套部署逻辑。
//
// 环境不在这里定（Gitee #IL41ZX）：SIT / UAT / 预发 / 生产 作为卡片选项摆给人选，
// 工具传 env 会被拒绝——「发哪个环境」是人的决定，模型只能把选择摆出来，不能替人选。
func (s *Server) toolProposeRelease(ctx context.Context, req domain.ProjectSessionRun, raw string) (superAgentToolOutcome, error) {
	var args superAgentReleaseArgs
	if err := decodeToolArgs(raw, &args); err != nil {
		return superAgentToolOutcome{}, err
	}
	role := Role(strings.TrimSpace(req.Role))
	if !superAgentCanAct(role, ActTag) {
		return superAgentToolOutcome{}, superAgentActRefusal("propose_release", ActTag)
	}
	proj := strings.TrimSpace(args.Proj)
	if proj == "" {
		proj = strings.TrimSpace(req.ProjectID)
	}
	if proj == "" {
		return superAgentToolOutcome{}, errors.New("缺少 proj：发起发布需要指明项目")
	}
	if strings.TrimSpace(args.Env) != "" {
		return superAgentToolOutcome{}, fmt.Errorf("不要传 env：环境由人在卡片上从 %s 中选，工具只负责把选项摆出来",
			strings.Join(ReleaseEnvs, " / "))
	}
	mode := strings.ToLower(strings.TrimSpace(args.Mode))
	if mode == "" {
		mode = "full"
	}
	if mode != "full" && mode != "gray" {
		return superAgentToolOutcome{}, fmt.Errorf("mode 只能是 full（全量）或 gray（分批放量），收到 %q", args.Mode)
	}
	units := make([]string, 0, len(args.Units))
	for _, id := range args.Units {
		if id = strings.TrimSpace(id); id != "" && !slices.Contains(units, id) {
			units = append(units, id)
		}
	}
	if len(units) == 0 {
		return superAgentToolOutcome{}, errors.New("units 至少要有一个单元：发布批次不接受空清单")
	}
	nav := superAgentGateNav("orch", proj, "", "", "查看项目 "+proj+" 的发布编排")
	if mode == "gray" {
		if _, _, err := parseCanary(args.Canary, units); err != nil {
			return superAgentToolOutcome{NavTarget: nav}, err
		}
	}
	if _, err := s.releaseUnitPrecheck(ctx, proj, units); err != nil {
		return superAgentToolOutcome{NavTarget: nav}, err
	}
	args.Note = strings.TrimSpace(args.Note)
	modeLabel := "全量"
	if mode == "gray" {
		modeLabel = fmt.Sprintf("分批放量（%d 批）", len(args.Canary.Batches))
	}
	question := fmt.Sprintf("是否批准把项目 %s 的 %d 个单元（%s）发布出去？方式：%s。发布到哪个环境，请在下面的选项里选一个。",
		proj, len(units), strings.Join(units, "、"), modeLabel)
	if args.Note != "" {
		question += " 说明：" + args.Note
	}
	// payload 里不带 env：环境由人在拍板时选中的 optionKey 补进来（executeApprovedRelease）。
	payload := map[string]any{
		"proj": proj, "units": units, "mode": mode, "note": args.Note,
	}
	if mode == "gray" {
		payload["canary"] = args.Canary
	}
	// meta 会随事实落账再读回，读回是 []any 而不是 []string：这里就按读回的形状放，
	// 否则 store 的内容一致性比对会把「同一份请求」判成冲突（见 RequestDecision）。
	metaUnits := make([]any, 0, len(units))
	for _, id := range units {
		metaUnits = append(metaUnits, id)
	}
	meta := map[string]any{
		"projectId": proj, "units": metaUnits, "mode": mode, "note": args.Note,
	}
	if mode == "gray" {
		meta["canary"] = args.Canary
	}
	return s.proposeSessionL2Decision(ctx, req, "create_release", question, "run", proj,
		releaseEnvOptions(), payload, meta, nav)
}

// ---------- 批准后的执行 ----------

// executeApprovedConfirmBRD 调既有确认入口落一条 brd.confirmed。
func (s *Server) executeApprovedConfirmBRD(ctx context.Context, role Role, proj, version, reason string) (decisionExecutionResult, string) {
	nav := superAgentGateNav("brd", proj, "", "brd", "查看项目 "+proj+" 的 BRD")
	body := map[string]any{}
	if strings.TrimSpace(reason) != "" {
		body["reason"] = reason
	}
	code, resp, err := s.invokeAsRole(ctx, role, http.MethodPost,
		"/api/projects/"+url.PathEscape(proj)+"/brd/versions/"+url.PathEscape(version)+"/confirm", body)
	if err != nil {
		return decisionExecutionResult{OK: false, Summary: fmt.Sprintf("确认 BRD %s 失败：%v", version, err), Error: err.Error(), NavTarget: nav}, ""
	}
	if code != http.StatusOK {
		apiErr := extractAPIError(code, resp)
		return decisionExecutionResult{OK: false, Summary: fmt.Sprintf("确认 BRD %s 未通过：%v", version, apiErr), Error: apiErr.Error(), NavTarget: nav}, ""
	}
	var data map[string]any
	_ = json.Unmarshal(resp, &data)
	return decisionExecutionResult{
		OK:        true,
		Summary:   fmt.Sprintf("已批准并确认项目 %s 的 BRD %s 为当前口径", proj, version),
		Data:      data,
		NavTarget: nav,
	}, unitsLog
}

// executeApprovedAcceptArtifact 调 /api/artifacts/accept 落一条 artifact.accepted。
func (s *Server) executeApprovedAcceptArtifact(ctx context.Context, role Role, unitID string, t domain.Artifact, version, reason string) (decisionExecutionResult, string) {
	u, _, _ := s.lookupUnitProject(ctx, unitID)
	nav := superAgentGateNav("plan", u.Proj, unitID, strings.ToLower(string(t)), "查看单元 "+unitID+" 的 "+artifactAction(t))
	code, resp, err := s.invokeAsRole(ctx, role, http.MethodPost,
		"/api/artifacts/accept?pbc="+url.QueryEscape(unitID), map[string]any{
			"artifact": string(t), "version": version, "reason": reason,
		})
	if err != nil {
		return decisionExecutionResult{OK: false, Summary: fmt.Sprintf("接受 %s %s 失败：%v", artifactAction(t), version, err), Error: err.Error(), NavTarget: nav}, ""
	}
	if code != http.StatusOK {
		apiErr := extractAPIError(code, resp)
		return decisionExecutionResult{OK: false, Summary: fmt.Sprintf("接受 %s %s 未通过：%v", artifactAction(t), version, apiErr), Error: apiErr.Error(), NavTarget: nav}, ""
	}
	var data map[string]any
	_ = json.Unmarshal(resp, &data)
	return decisionExecutionResult{
		OK:        true,
		Summary:   fmt.Sprintf("已批准并接受单元 %s 的 %s %s 为当前版本", unitID, artifactAction(t), version),
		Data:      data,
		NavTarget: nav,
	}, unitID
}

// executeApprovedLockBacklogInputs 调既有锁定入口落一条 backlog.inputs.locked。
func (s *Server) executeApprovedLockBacklogInputs(ctx context.Context, role Role, unitID, proj, token string) (decisionExecutionResult, string) {
	// 老提案里没有 projectId 时按登记补：锁定入口按项目 + 单元定位，缺项目整条路径不成立。
	if strings.TrimSpace(proj) == "" {
		if u, found, err := s.lookupUnitProject(ctx, unitID); err == nil && found {
			proj = u.Proj
		}
	}
	nav := superAgentGateNav("build", proj, unitID, "", "查看单元 "+unitID+" 的 Backlog")
	code, resp, err := s.invokeAsRole(ctx, role, http.MethodPost,
		"/api/projects/"+url.PathEscape(proj)+"/units/"+url.PathEscape(unitID)+"/backlog-inputs",
		map[string]any{"token": token})
	if err != nil {
		return decisionExecutionResult{OK: false, Summary: fmt.Sprintf("锁定单元 %s 的 Backlog 输入失败：%v", unitID, err), Error: err.Error(), NavTarget: nav}, ""
	}
	if code != http.StatusOK && code != http.StatusCreated {
		apiErr := extractAPIError(code, resp)
		return decisionExecutionResult{OK: false, Summary: fmt.Sprintf("锁定单元 %s 的 Backlog 输入未通过：%v", unitID, apiErr), Error: apiErr.Error(), NavTarget: nav}, ""
	}
	var snapshot store.BacklogSnapshot
	_ = json.Unmarshal(resp, &snapshot)
	return decisionExecutionResult{
		OK: true,
		Summary: fmt.Sprintf("已批准并锁定单元 %s 的 Backlog 输入快照（第 %d 条，%s），可直接按它发起生成",
			unitID, snapshot.Seq, shortDigest(snapshot.Hash)),
		Data: map[string]any{
			"unitId": unitID, "projectId": proj,
			"snapshotSeq": snapshot.Seq, "snapshotHash": snapshot.Hash,
		},
		NavTarget: nav,
	}, unitID
}

// executeApprovedRelease 调既有发布入口落一个批次。
func (s *Server) executeApprovedRelease(ctx context.Context, role Role, proj, env, mode string, units []string, canary *canaryInput, note string) (decisionExecutionResult, string) {
	nav := superAgentGateNav("orch", proj, "", "", "查看项目 "+proj+" 的发布编排")
	body := map[string]any{"env": env, "mode": mode, "units": units, "note": note}
	if mode == "gray" && canary != nil {
		body["canary"] = canary
	}
	code, resp, err := s.invokeAsRole(ctx, role, http.MethodPost, "/api/projects/"+url.PathEscape(proj)+"/orch/release", body)
	if err != nil {
		return decisionExecutionResult{OK: false, Summary: fmt.Sprintf("发布到 %s 失败：%v", env, err), Error: err.Error(), NavTarget: nav}, ""
	}
	if code != http.StatusOK && code != http.StatusCreated && code != http.StatusAccepted {
		apiErr := extractAPIError(code, resp)
		return decisionExecutionResult{OK: false, Summary: fmt.Sprintf("发布到 %s 未通过：%v", env, apiErr), Error: apiErr.Error(), NavTarget: nav}, ""
	}
	var data map[string]any
	_ = json.Unmarshal(resp, &data)
	batchID, _ := data["id"].(string)
	return decisionExecutionResult{
		OK:        true,
		Summary:   fmt.Sprintf("已批准并创建项目 %s 到 %s 的发布批次 %s（%d 个单元）", proj, env, batchID, len(units)),
		Data:      data,
		NavTarget: nav,
	}, releasesLog
}
