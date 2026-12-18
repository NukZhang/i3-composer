package bff

import (
	"context"
	"errors"

	"github.com/zhangkun/i3-composer/internal/agentexec"
	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// ProjectSessionExecutor 的回调先固化原轮映射，后开放向该轮投递。
type ProjectSessionExecutor interface {
	Version() string
	Run(context.Context, domain.ProjectSessionRun, func(domain.SessionRuntimeBinding) error) (string, error)
}

type ProjectSessionSteerer interface {
	Steer(context.Context, domain.ProjectSessionSteer) (domain.ProjectSessionConsumption, error)
}

// ConfigureAgentSessionExecutor 只替换有项目绑定的试点执行器，在调度器启动前调用。
// 演示模式没有试点授权文件，因此 CLI 执行器仍要求配置 I3_SESSION_PROJECT_AUTH_FILE，
// 这条边界不在 #IL26T1 的放开范围内。
func (s *Server) ConfigureAgentSessionExecutor(projectID string, executor ProjectSessionExecutor) error {
	if s.agentSessions == nil || s.agentSessions.project == nil {
		return errors.New("替换执行器需要已启用项目会话试点")
	}
	if s.agentSessions.project.id != projectID {
		return errors.New("执行器项目必须与可信网关的项目授权一致")
	}
	if executor == nil || !artifacts.ValidDigest(executor.Version()) || executor.Version() == s.agentSessions.draft.Version() {
		return errors.New("项目会话执行器需要独立的固定版本摘要")
	}
	s.agentSessions.executor = executor
	return nil
}

// ConfigureNativeSessionExecutor 允许下游（P0-2）在原生模式下挂载具备 Tool Calling 能力的 Super Agent 执行器。
func (s *Server) ConfigureNativeSessionExecutor(executor ProjectSessionExecutor) error {
	if s.agentSessions == nil || !s.agentSessions.native {
		return errors.New("挂载原生执行器需要先启用原生会话模式")
	}
	if executor == nil {
		return errors.New("原生会话执行器不能为空")
	}
	s.agentSessions.executor = executor
	return nil
}

func (a *agentSessions) projectVersion() string {
	if a.executor != nil && artifacts.ValidDigest(a.executor.Version()) {
		return a.executor.Version()
	}
	return a.draft.Version()
}

func (a *agentSessions) runtimeIsActive(id string, runtime domain.SessionRuntimeBinding) bool {
	if runtime.TurnID == "" {
		return false
	}
	executionID, ok := a.activeExecutions.Load(id)
	return ok && executionID == runtime.ExecutionID
}

func (s *Server) runProjectSessionExecutor(ctx context.Context, view store.SessionView, message store.SessionMessageRecord, executionID string,
	history []domain.SessionTranscript, input string, attachments []domain.SessionAttachment, rules string,
) (string, error) {
	projectID := ""
	if view.Session.Binding != nil {
		projectID = view.Session.Binding.ProjectID
	} else if message.PageContext != nil {
		projectID = message.PageContext.ProjectID
	}
	// 系统消息（决策结论）不是人发的：执行角色取结论的拍板人或最近一位发言的人（Gitee #IL41ZH）。
	// 工具权限、审计归因仍按人算，系统消息不会把续跑升级成 Agent 身份的执行。
	role := message.Actor
	if message.IsSystem() && message.TurnRole != "" {
		role = message.TurnRole
	}
	request := domain.TurnRequest{
		SessionID:   view.Session.ID,
		ProjectID:   projectID,
		Role:        role,
		TurnID:      message.ID,
		ThreadID:    view.ThreadID,
		ExecutionID: executionID,
		History:     history,
		Input:       input,
		// 模型取实际值（Gitee #IL2D3K）：入队时已按白名单解析过，默认模型解析为空，
		// 交由执行器沿用部署默认；覆盖模型只有白名单内的值。
		Model:       s.sessionExecutorModel(message.Model),
		Attachments: attachments,
		PageContext: message.PageContext,
		Rules:       rules,
	}
	if s.agentSessions.executor == nil {
		return s.agentSessions.draft.RunTurn(ctx, request)
	}
	// 账本能重放上次绑定，但只有当前进程正在运行的代次可以接受新投递。
	s.agentSessions.activeExecutions.Store(view.Session.ID, executionID)
	defer s.agentSessions.activeExecutions.CompareAndDelete(view.Session.ID, executionID)
	return s.agentSessions.executor.Run(ctx, request, func(runtime domain.SessionRuntimeBinding) error {
		if runtime.ExecutionID != executionID {
			return errors.New("执行器返回的轮次代次不匹配")
		}
		return s.bindAgentSessionRuntime(ctx, view.Session.ID, store.SessionRuntimeBound{TurnID: message.ID, Runtime: runtime})
	})
}

func (s *Server) bindAgentSessionRuntime(ctx context.Context, id string, b store.SessionRuntimeBound) error {
	for ctx.Err() == nil {
		view, err := s.loadAgentSession(ctx, id)
		if err != nil {
			return err
		}
		if !b.ValidFor(view) {
			return errors.New("执行器原线程、轮次或代次不匹配")
		}
		if view.Runtime == b.Runtime {
			return nil
		}
		if view.Runtime.TurnID != "" {
			return errors.New("活动轮次已经绑定其他运行时轮次")
		}
		_, err = s.Log.Append(ctx, store.SessionLedger(id), store.FactSessionRuntimeBound, agentexec.SuperAgentID, b,
			store.AppendCondition{AfterSeq: view.Seq})
		if !errors.Is(err, store.ErrSnapshotChanged) {
			return err
		}
	}
	return ctx.Err()
}
