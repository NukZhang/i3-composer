package bff

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 本文件实现 Super Agent 的「在对话里从零开项目」这一层（Gitee #IL31O0）：
// create_workspace / create_project / create_unit 三项工具，以及建好项目后把当前会话
// 补绑到新项目上，让「空对话 → 建项目 → 建单元 → BRD / Backlog」不必切到交付工作台。
//
// 取舍：
//   - 三个工具都严格复用既有 HTTP 入口（POST /api/workspaces、/api/projects、/api/units），
//     不复制它们的校验、准入与落账逻辑；工具只负责把模型参数翻成请求、把结果翻成可回显的摘要。
//   - 权限与 HTTP 入口同源：都按 ActPbc 判定（reqCtx 的动作表）。调用者没有该动作时直接
//     返回拒绝，连写请求都不发，账本里不留事实。原生/演示模式下四种角色共用工作台操作，
//     所以正常会话都能通过；没有有效角色的调用（等价于未签名访客）会被如实拒绝。
//   - 幂等：create_project 的 Idempotency-Key 由「会话 + 归一化请求」稳定派生，同一会话里
//     重试同一句「建一个 X 项目」会复用同一个项目；create_workspace 与 create_unit 的入口
//     没有幂等键，工具层先按同名工作空间 / 同项目同名同构单元判重，命中就沿用并如实说明
//     「已存在」，不重复落账。

// superAgentActPbc 用与 HTTP 入口同一张动作表判定「建项目 / 建工作空间 / 建单元」的权限。
//
// 为什么不另立一份名单：ActPbc 是 PA 的动作名，但演示与原生部署里四角色共用 workbenchActs，
// 访客（未签名）没有它。工具内每次写都会用自己的角色签发内部请求（invokeAsRole），
// 因此「角色有效」等价于「签名会话」：角色无效时 Signed=false，落进 guestActs，
// 这里会和 HTTP 层得到同一个结论。
func superAgentActPbc(role Role) bool {
	return reqCtx{Role: role, Signed: role.Valid()}.can(ActPbc)
}

// superAgentWriteRefusal 是越权时的统一说法：如实说明没有权限，并说明没有落任何事实。
func superAgentWriteRefusal(name string) error {
	return fmt.Errorf("当前调用者没有 ActPbc 权限，不能执行 %s；本次没有写入任何事实", name)
}

// superAgentIdempotencyKey 由「会话 + 工具 + 归一化请求」派生稳定的请求键。
//
// 用请求内容而不是工具调用 ID：用户重发同一条消息会拿到新的 tool call ID，但业务意图没变；
// 只有内容派生才能让「重试」和「真的想再建一个」区别开——同一会话内同名同参数的建项目请求
// 本来就是同一次意图的重试。键长固定 64 字节，落在 createProject 的 128 字节上限内。
func superAgentIdempotencyKey(sessionID, kind string, body any) string {
	raw, _ := json.Marshal(body)
	sum := sha256.Sum256(append([]byte("superagent/"+kind+"/v1\x00"+sessionID+"\x00"), raw...))
	return hex.EncodeToString(sum[:])
}

// superAgentRepoArg 是 create_project 的仓库绑定参数。
//
// 这里只接受 credentialId（凭据引用），不接受 token 明文：模型参数会原样进入会话转录，
// 明文 token 一旦被写进转录就等于把密钥留在了对话里。凭据先在配置页登记，这边只引用。
type superAgentRepoArg struct {
	Provider     string `json:"provider"`
	Repo         string `json:"repo"`
	Branch       string `json:"branch"`
	Subdir       string `json:"subdir"`
	AutoPR       bool   `json:"autoPr"`
	CredentialID string `json:"credentialId"`
}

func (s *Server) toolCreateWorkspace(ctx context.Context, req domain.ProjectSessionRun, raw string) (superAgentToolOutcome, error) {
	var args struct {
		Name string `json:"name"`
		Use  string `json:"use"`
	}
	if err := decodeToolArgs(raw, &args); err != nil {
		return superAgentToolOutcome{}, err
	}
	role := Role(strings.TrimSpace(req.Role))
	if !superAgentActPbc(role) {
		return superAgentToolOutcome{}, superAgentWriteRefusal("create_workspace")
	}
	args.Name = strings.TrimSpace(args.Name)
	args.Use = strings.ToLower(strings.TrimSpace(args.Use))
	if args.Name == "" {
		return superAgentToolOutcome{}, errors.New("name 不能为空")
	}
	if len([]rune(args.Name)) > 40 {
		return superAgentToolOutcome{}, errors.New("工作空间名称不能超过 40 字")
	}
	if args.Use != "" && args.Use != "org" && args.Use != "team" {
		return superAgentToolOutcome{}, fmt.Errorf("use 只能是 org（按客户）或 team（按团队），收到 %q", args.Use)
	}

	// 同名工作空间视为「已存在」：入口没有幂等键，重试不能落第二条 workspace.created。
	pv, err := s.loadProjects(ctx)
	if err != nil {
		return superAgentToolOutcome{}, err
	}
	for _, w := range pv.Workspaces {
		if strings.EqualFold(strings.TrimSpace(w.Name), args.Name) {
			return superAgentToolOutcome{
				Payload: map[string]any{
					"ok": true, "workspaceId": w.ID, "name": w.Name, "use": w.Use,
					"reused": true, "sessionId": req.SessionID,
				},
				Summary: fmt.Sprintf("工作空间「%s」（%s）已存在，直接沿用，没有重复创建", w.Name, w.ID),
				NavTarget: &store.SessionNavTarget{
					View: "projects", Label: "查看工作空间 " + w.Name,
				},
			}, nil
		}
	}
	body := map[string]any{"name": args.Name}
	if args.Use != "" {
		body["use"] = args.Use
	}
	code, respBody, err := s.invokeAsRole(ctx, role, http.MethodPost, "/api/workspaces", body)
	if err != nil {
		return superAgentToolOutcome{}, err
	}
	if code != http.StatusCreated && code != http.StatusOK {
		return superAgentToolOutcome{}, extractAPIError(code, respBody)
	}
	var created struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(respBody, &created); err != nil || created.ID == "" {
		return superAgentToolOutcome{}, errors.New("建工作空间响应缺少 ID")
	}
	return superAgentToolOutcome{
		Payload: map[string]any{
			"ok": true, "workspaceId": created.ID, "name": created.Name, "use": args.Use,
			"reused": false, "sessionId": req.SessionID,
		},
		Summary: fmt.Sprintf("已新建工作空间「%s」（%s），项目可以归入它", created.Name, created.ID),
		NavTarget: &store.SessionNavTarget{
			View: "projects", Label: "查看工作空间 " + created.Name,
		},
	}, nil
}

func (s *Server) toolCreateProject(ctx context.Context, req domain.ProjectSessionRun, raw string) (superAgentToolOutcome, error) {
	var args struct {
		Name  string             `json:"name"`
		Ws    string             `json:"ws"`
		Start string             `json:"start"`
		Repo  *superAgentRepoArg `json:"repo"`
		// token / baseUrl 只用于给出明确的拒绝说明，不参与任何写入。
		Token   string `json:"token"`
		BaseURL string `json:"baseUrl"`
	}
	if err := decodeToolArgs(raw, &args); err != nil {
		return superAgentToolOutcome{}, err
	}
	role := Role(strings.TrimSpace(req.Role))
	if !superAgentActPbc(role) {
		return superAgentToolOutcome{}, superAgentWriteRefusal("create_project")
	}
	args.Name = strings.TrimSpace(args.Name)
	args.Ws = strings.TrimSpace(args.Ws)
	args.Start = strings.ToLower(strings.TrimSpace(args.Start))
	if args.Name == "" {
		return superAgentToolOutcome{}, errors.New("name 不能为空")
	}
	if len([]rune(args.Name)) > 40 {
		return superAgentToolOutcome{}, errors.New("项目名称不能超过 40 字")
	}
	if args.Start != "" && args.Start != "brd" {
		return superAgentToolOutcome{}, fmt.Errorf("start 只支持 brd（建项目时顺带建 0.1 的 BRD 草稿），收到 %q", args.Start)
	}
	plaintextToken := strings.TrimSpace(args.Token) != "" || strings.TrimSpace(args.BaseURL) != ""
	if plaintextToken {
		return superAgentToolOutcome{}, errors.New("仓库绑定只接受 credentialId 引用：token 明文会随对话进入会话转录，" +
			"请先在配置页登记 Git 凭据，再用 credentialId 引用")
	}
	body := map[string]any{"name": args.Name}
	if args.Ws != "" {
		body["ws"] = args.Ws
	}
	if args.Start == "brd" {
		body["start"] = "brd"
	}
	if args.Repo != nil {
		body["repo"] = map[string]any{
			"provider": args.Repo.Provider, "repo": args.Repo.Repo, "branch": args.Repo.Branch,
			"subdir": args.Repo.Subdir, "autoPr": args.Repo.AutoPR, "credentialId": args.Repo.CredentialID,
		}
	}
	key := superAgentIdempotencyKey(req.SessionID, "create_project", body)
	code, respBody, err := s.invokeAsRole(ctx, role, http.MethodPost, "/api/projects", body,
		map[string]string{"Idempotency-Key": key})
	if err != nil {
		return superAgentToolOutcome{}, err
	}
	if code != http.StatusCreated && code != http.StatusOK {
		return superAgentToolOutcome{}, extractAPIError(code, respBody)
	}
	var created struct {
		ID                string `json:"id"`
		Name              string `json:"name"`
		RepoBaselineError string `json:"repoBaselineError"`
	}
	if err := json.Unmarshal(respBody, &created); err != nil || created.ID == "" {
		return superAgentToolOutcome{}, errors.New("建项目响应缺少项目 ID")
	}
	// 建好项目就把当前会话绑过去：下一轮消息才会落到新项目的账本与项目上下文里。
	bound, bindErr := s.bindSessionToProject(ctx, req.SessionID, created.ID, role)
	payload := map[string]any{
		"ok": true, "projectId": created.ID, "name": created.Name, "workspaceId": args.Ws,
		"start": args.Start, "repoBound": args.Repo != nil, "sessionBound": bound, "sessionId": req.SessionID,
	}
	if created.RepoBaselineError != "" {
		payload["repoBaselineError"] = created.RepoBaselineError
	}
	if bindErr != nil {
		// 项目已经建成是发生的事，不能假装没建；绑定失败的原因照实回给模型与页面。
		payload["sessionBindError"] = bindErr.Error()
	}
	summary := fmt.Sprintf("已在对话里新建项目「%s」（%s）", created.Name, created.ID)
	switch {
	case bound:
		summary += "，当前会话已绑定到该项目"
	case bindErr != nil:
		summary += "；当前会话未能绑定到它：" + bindErr.Error()
	}
	if created.RepoBaselineError != "" {
		summary += "；仓库现状没读成：" + created.RepoBaselineError
	}
	return superAgentToolOutcome{
		Payload: payload,
		Summary: summary,
		NavTarget: &store.SessionNavTarget{
			View: "projects", ProjectID: created.ID, Label: "查看项目 " + created.Name,
		},
	}, nil
}

// bindSessionToProject 把当前会话的绑定指向刚建好的项目（补绑）。
//
// 为什么允许「补绑」而不是严格要求建会话时就有项目：主人要求空对话也能从建项目开始（#IL31O0）。
// 绑定的形状仍是 domain.CoordinatorSessionBinding，访问权限照旧来自绑定事实与调用者角色；
// store 的会话投影接受非第二条的绑定事实，并给这类会话打 Rebound 标记，页面据此把
// 「绑定前的单轮转录」与「绑定后的事件流」一起呈现。
//
// 会话已经绑定到别的项目时不改绑：一条对话同时属于两个项目会让意图、规则与拍板归属说不清。
// 这时如实返回原因——新项目已经登记，可以到它下面新开一个会话。
func (s *Server) bindSessionToProject(ctx context.Context, sessionID, projectID string, role Role) (bool, error) {
	if strings.TrimSpace(sessionID) == "" {
		return false, errors.New("缺少会话 ID")
	}
	if !role.Valid() {
		return false, errors.New("调用者角色无效")
	}
	for ctx.Err() == nil {
		view, err := s.loadAgentSession(ctx, sessionID)
		if err != nil {
			return false, err
		}
		if view.Session.ID == "" {
			return false, errNotFound
		}
		if view.Session.AgentID != domain.SuperAgentID {
			return false, ErrForbidden
		}
		if view.Session.Binding != nil {
			if view.Session.Binding.ProjectID == projectID {
				return true, nil
			}
			return false, fmt.Errorf("当前会话已绑定项目 %s，不会改绑到 %s；新项目已登记，可在它下面新建会话",
				view.Session.Binding.ProjectID, projectID)
		}
		exists, active, err := s.sessionProjectStatus(ctx, projectID)
		if err != nil {
			return false, err
		}
		if !exists {
			return false, fmt.Errorf("项目 %s 不存在", projectID)
		}
		if !active {
			return false, fmt.Errorf("项目 %s 已归档", projectID)
		}
		binding := domain.CoordinatorSessionBinding(projectID, sessionID)
		_, err = s.Log.AppendOp(ctx, store.SessionLedger(sessionID), "rebind/"+projectID, store.FactSessionRebound,
			role.String(), binding, store.AppendCondition{AfterSeq: view.Seq})
		if errors.Is(err, store.ErrSnapshotChanged) || errors.Is(err, store.ErrAppendBusy) {
			continue
		}
		if err != nil {
			return false, err
		}
		s.notifyNativeSession(sessionID, projectID, store.FactSessionRebound, map[string]any{
			"goalId": binding.GoalID, "dispatchId": binding.DispatchID,
		})
		return true, nil
	}
	return false, ctx.Err()
}

func (s *Server) toolCreateUnit(ctx context.Context, req domain.ProjectSessionRun, raw string) (superAgentToolOutcome, error) {
	var args struct {
		Proj           string `json:"proj"`
		Name           string `json:"name"`
		Kind           string `json:"kind"`
		ID             string `json:"id"`
		AgentID        string `json:"agentId"`
		Code           string `json:"code"`
		Responsibility string `json:"responsibility"`
	}
	if err := decodeToolArgs(raw, &args); err != nil {
		return superAgentToolOutcome{}, err
	}
	role := Role(strings.TrimSpace(req.Role))
	if !superAgentActPbc(role) {
		return superAgentToolOutcome{}, superAgentWriteRefusal("create_unit")
	}
	args.Proj = strings.TrimSpace(args.Proj)
	args.Name = strings.TrimSpace(args.Name)
	args.Kind = strings.ToLower(strings.TrimSpace(args.Kind))
	if args.Kind == "" {
		args.Kind = domain.KindPBC.String()
	}
	if args.Proj == "" {
		args.Proj = strings.TrimSpace(req.ProjectID)
	}
	if args.Proj == "" {
		return superAgentToolOutcome{}, errors.New("建交付单元需要先有项目：本会话尚未绑定项目，请先用 create_project 建一个")
	}
	if args.Name == "" {
		return superAgentToolOutcome{}, errors.New("name 不能为空")
	}

	// 同项目下同名同构的单元直接沿用：createUnit 对 PBC 同名会回 409，对 agent 单元
	// 没有同名约束；工具层先判重，避免重试把同一个单元登记成两条。
	uv, err := s.loadUnits(ctx)
	if err != nil {
		return superAgentToolOutcome{}, err
	}
	for _, u := range uv.Units {
		if u.Proj == args.Proj && u.Kind == args.Kind && strings.EqualFold(strings.TrimSpace(u.Name), args.Name) {
			return superAgentToolOutcome{
				Payload: map[string]any{
					"ok": true, "unitId": u.ID, "projectId": u.Proj, "kind": u.Kind,
					"reused": true, "sessionId": req.SessionID,
				},
				Summary: fmt.Sprintf("项目 %s 下已有同名交付单元「%s」（%s），直接沿用", u.Proj, u.Name, u.ID),
				NavTarget: &store.SessionNavTarget{
					View: "plan", ProjectID: u.Proj, UnitID: u.ID, Label: "查看单元 " + u.Name,
				},
			}, nil
		}
	}
	body := map[string]any{
		"id": args.ID, "name": args.Name, "kind": args.Kind, "proj": args.Proj,
		"agentId": args.AgentID, "code": args.Code, "responsibility": args.Responsibility,
	}
	code, respBody, err := s.invokeAsRole(ctx, role, http.MethodPost, "/api/units", body)
	if err != nil {
		return superAgentToolOutcome{}, err
	}
	if code != http.StatusCreated && code != http.StatusOK {
		return superAgentToolOutcome{}, extractAPIError(code, respBody)
	}
	var created struct {
		ID   string `json:"id"`
		Proj string `json:"proj"`
		Kind string `json:"kind"`
	}
	if err := json.Unmarshal(respBody, &created); err != nil || created.ID == "" {
		return superAgentToolOutcome{}, errors.New("建单元响应缺少单元 ID")
	}
	return superAgentToolOutcome{
		Payload: map[string]any{
			"ok": true, "unitId": created.ID, "projectId": args.Proj, "kind": created.Kind,
			"reused": false, "sessionId": req.SessionID,
		},
		Summary:    fmt.Sprintf("已在项目 %s 下新建交付单元「%s」（%s）", args.Proj, args.Name, created.ID),
		NotifyUnit: created.ID,
		NavTarget: &store.SessionNavTarget{
			View: "plan", ProjectID: args.Proj, UnitID: created.ID, Label: "查看单元 " + args.Name,
		},
	}, nil
}