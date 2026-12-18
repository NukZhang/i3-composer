package wf_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dapr/durabletask-go/api/protos"
	"github.com/dapr/durabletask-go/workflow"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"
	"google.golang.org/protobuf/types/known/wrapperspb"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

// inMemoryTaskHubServer 是一个极简纯内存 TaskHubSidecarService gRPC 夹具，
// 直接驱动真实的 durabletask-go workflow.Client.StartWorker 与 wf.Delivery 编排函数，
// 用于无外部依赖地验证 Activity 调度顺序与 Fail-Fast 短路行为（#IL28MS）。
type inMemoryTaskHubServer struct {
	protos.UnimplementedTaskHubSidecarServiceServer

	mu            sync.Mutex
	workCh        chan *protos.WorkItem
	doneCh        chan *protos.CompleteWorkflowAction
	instanceID    string
	pastEvents    []*protos.HistoryEvent
	nextEventID   int32
	pendingTaskID int32
	pendingName   string
	calledActs    []string
}

func newInMemoryTaskHubServer() *inMemoryTaskHubServer {
	return &inMemoryTaskHubServer{
		workCh: make(chan *protos.WorkItem, 64),
		doneCh: make(chan *protos.CompleteWorkflowAction, 1),
	}
}

func (s *inMemoryTaskHubServer) Hello(context.Context, *emptypb.Empty) (*emptypb.Empty, error) {
	return &emptypb.Empty{}, nil
}

func (s *inMemoryTaskHubServer) GetWorkItems(_ *protos.GetWorkItemsRequest, stream protos.TaskHubSidecarService_GetWorkItemsServer) error {
	for {
		select {
		case <-stream.Context().Done():
			return stream.Context().Err()
		case item, ok := <-s.workCh:
			if !ok {
				return nil
			}
			if err := stream.Send(item); err != nil {
				return err
			}
		}
	}
}

func (s *inMemoryTaskHubServer) startWorkflow(instanceID, name string, input any) error {
	raw, err := json.Marshal(input)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.instanceID = instanceID
	s.nextEventID = 1
	startEv := &protos.HistoryEvent{
		EventId:   -1,
		Timestamp: timestamppb.Now(),
		EventType: &protos.HistoryEvent_WorkflowStarted{
			WorkflowStarted: &protos.WorkflowStartedEvent{},
		},
	}
	execEv := &protos.HistoryEvent{
		EventId:   s.nextEventID,
		Timestamp: timestamppb.Now(),
		EventType: &protos.HistoryEvent_ExecutionStarted{
			ExecutionStarted: &protos.ExecutionStartedEvent{
				Name:  name,
				Input: wrapperspb.String(string(raw)),
				WorkflowInstance: &protos.WorkflowInstance{
					InstanceId: instanceID,
				},
			},
		},
	}
	s.nextEventID++
	s.pastEvents = append(s.pastEvents, startEv, execEv)
	s.workCh <- &protos.WorkItem{
		Request: &protos.WorkItem_WorkflowRequest{
			WorkflowRequest: &protos.WorkflowRequest{
				InstanceId: instanceID,
				PastEvents: nil,
				NewEvents:  []*protos.HistoryEvent{startEv, execEv},
			},
		},
	}
	return nil
}

func (s *inMemoryTaskHubServer) CompleteWorkflowTask(_ context.Context, resp *protos.WorkflowResponse) (*protos.CompleteTaskResponse, error) {
	return s.handleWorkflowResponse(resp), nil
}

func (s *inMemoryTaskHubServer) CompleteOrchestratorTask(_ context.Context, resp *protos.WorkflowResponse) (*protos.CompleteTaskResponse, error) {
	return s.handleWorkflowResponse(resp), nil
}

func (s *inMemoryTaskHubServer) handleWorkflowResponse(resp *protos.WorkflowResponse) *protos.CompleteTaskResponse {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, act := range resp.GetActions() {
		switch a := act.GetWorkflowActionType().(type) {
		case *protos.WorkflowAction_ScheduleTask:
			taskID := act.GetId()
			name := a.ScheduleTask.GetName()
			s.calledActs = append(s.calledActs, name)
			s.pendingTaskID = taskID
			s.pendingName = name
			schedEv := &protos.HistoryEvent{
				EventId:   taskID,
				Timestamp: timestamppb.Now(),
				EventType: &protos.HistoryEvent_TaskScheduled{
					TaskScheduled: &protos.TaskScheduledEvent{
						Name:  name,
						Input: a.ScheduleTask.GetInput(),
					},
				},
			}
			s.pastEvents = append(s.pastEvents, schedEv)
			s.workCh <- &protos.WorkItem{
				Request: &protos.WorkItem_ActivityRequest{
					ActivityRequest: &protos.ActivityRequest{
						Name:             name,
						Input:            a.ScheduleTask.GetInput(),
						TaskId:           taskID,
						WorkflowInstance: &protos.WorkflowInstance{InstanceId: s.instanceID},
					},
				},
			}
		case *protos.WorkflowAction_CreateTimer:
			timerID := act.GetId()
			fireAt := a.CreateTimer.GetFireAt()
			if fireAt == nil {
				fireAt = timestamppb.Now()
			}
			createdEv := &protos.HistoryEvent{
				EventId:   timerID,
				Timestamp: timestamppb.Now(),
				EventType: &protos.HistoryEvent_TimerCreated{
					TimerCreated: &protos.TimerCreatedEvent{
						FireAt: fireAt,
						Name:   a.CreateTimer.Name,
					},
				},
			}
			s.pastEvents = append(s.pastEvents, createdEv)
			startEv := &protos.HistoryEvent{
				EventId:   -1,
				Timestamp: timestamppb.Now(),
				EventType: &protos.HistoryEvent_WorkflowStarted{
					WorkflowStarted: &protos.WorkflowStartedEvent{},
				},
			}
			firedEv := &protos.HistoryEvent{
				EventId:   s.nextEventID,
				Timestamp: timestamppb.Now(),
				EventType: &protos.HistoryEvent_TimerFired{
					TimerFired: &protos.TimerFiredEvent{
						FireAt:  fireAt,
						TimerId: timerID,
					},
				},
			}
			s.nextEventID++
			pastCopy := append([]*protos.HistoryEvent(nil), s.pastEvents...)
			newEvs := []*protos.HistoryEvent{startEv, firedEv}
			s.pastEvents = append(s.pastEvents, newEvs...)
			s.workCh <- &protos.WorkItem{
				Request: &protos.WorkItem_WorkflowRequest{
					WorkflowRequest: &protos.WorkflowRequest{
						InstanceId: s.instanceID,
						PastEvents: pastCopy,
						NewEvents:  newEvs,
					},
				},
			}
		case *protos.WorkflowAction_CompleteWorkflow:
			select {
			case s.doneCh <- a.CompleteWorkflow:
			default:
			}
		}
	}
	return &protos.CompleteTaskResponse{}
}

func (s *inMemoryTaskHubServer) CompleteActivityTask(_ context.Context, resp *protos.ActivityResponse) (*protos.CompleteTaskResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	startEv := &protos.HistoryEvent{
		EventId:   -1,
		Timestamp: timestamppb.Now(),
		EventType: &protos.HistoryEvent_WorkflowStarted{
			WorkflowStarted: &protos.WorkflowStartedEvent{},
		},
	}
	var compEv *protos.HistoryEvent
	if resp.GetFailureDetails() != nil {
		compEv = &protos.HistoryEvent{
			EventId:   s.nextEventID,
			Timestamp: timestamppb.Now(),
			EventType: &protos.HistoryEvent_TaskFailed{
				TaskFailed: &protos.TaskFailedEvent{
					TaskScheduledId: resp.GetTaskId(),
					FailureDetails:  resp.GetFailureDetails(),
				},
			},
		}
	} else {
		compEv = &protos.HistoryEvent{
			EventId:   s.nextEventID,
			Timestamp: timestamppb.Now(),
			EventType: &protos.HistoryEvent_TaskCompleted{
				TaskCompleted: &protos.TaskCompletedEvent{
					TaskScheduledId: resp.GetTaskId(),
					Result:          resp.GetResult(),
				},
			},
		}
	}
	s.nextEventID++
	pastCopy := append([]*protos.HistoryEvent(nil), s.pastEvents...)
	newEvs := []*protos.HistoryEvent{startEv, compEv}
	s.pastEvents = append(s.pastEvents, newEvs...)
	s.workCh <- &protos.WorkItem{
		Request: &protos.WorkItem_WorkflowRequest{
			WorkflowRequest: &protos.WorkflowRequest{
				InstanceId: s.instanceID,
				PastEvents: pastCopy,
				NewEvents:  newEvs,
			},
		},
	}
	return &protos.CompleteTaskResponse{}, nil
}

func runDeliveryWorkflowInMemory(t *testing.T, acts *wf.Activities, instanceID string, in wf.Input) (*protos.CompleteWorkflowAction, []string) {
	t.Helper()
	return runWorkflowNamed(t, acts, instanceID, wf.NameDelivery, in)
}

// runWorkflowNamed 用内存 Task Hub 驱动指定的工作流名。
// 阶段设计与交付流水线共用同一个 registry 与同一套调度夹具，只换启动的名字。
func runWorkflowNamed(t *testing.T, acts *wf.Activities, instanceID, name string, in any) (*protos.CompleteWorkflowAction, []string) {
	t.Helper()
	hub := newInMemoryTaskHubServer()
	lis := bufconn.Listen(1 << 20)
	grpcServer := grpc.NewServer()
	protos.RegisterTaskHubSidecarServiceServer(grpcServer, hub)
	go func() { _ = grpcServer.Serve(lis) }()
	defer func() {
		grpcServer.Stop()
		_ = lis.Close()
	}()

	conn, err := grpc.NewClient(
		"passthrough:///bufnet",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		t.Fatalf("grpc dial bufnet failed: %v", err)
	}
	defer conn.Close()

	reg := workflow.NewRegistry()
	if err := wf.Register(reg, acts); err != nil {
		t.Fatalf("wf.Register failed: %v", err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	client := workflow.NewClient(conn)
	if err := client.StartWorker(ctx, reg); err != nil {
		t.Fatalf("StartWorker failed: %v", err)
	}

	if err := hub.startWorkflow(instanceID, name, in); err != nil {
		t.Fatalf("startWorkflow failed: %v", err)
	}

	select {
	case done := <-hub.doneCh:
		hub.mu.Lock()
		calls := append([]string(nil), hub.calledActs...)
		hub.mu.Unlock()
		return done, calls
	case <-ctx.Done():
		hub.mu.Lock()
		calls := append([]string(nil), hub.calledActs...)
		hub.mu.Unlock()
		t.Fatalf("等待工作流 %s 完成超时，已调度活动：%v", name, calls)
		return nil, nil
	}
}

type recordingPub struct {
	mu     sync.Mutex
	events []map[string]any
}

func (p *recordingPub) Publish(_ context.Context, topic string, data any) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	m := map[string]any{"_topic": topic}
	if dm, ok := data.(map[string]any); ok {
		for k, v := range dm {
			m[k] = v
		}
	}
	p.events = append(p.events, m)
	return nil
}

type callbackSpecKitRunner struct {
	specOut   wf.SpecKitOutput
	planOut   wf.SpecKitOutput
	reviewOut wf.SpecKitOutput
	onReview  func(v *store.View)
}

func (c *callbackSpecKitRunner) GenerateSpec(_ context.Context, _, _ string, _ *store.View) (wf.SpecKitOutput, error) {
	return c.specOut, nil
}

func (c *callbackSpecKitRunner) GeneratePlan(_ context.Context, _, _ string, _ *store.View) (wf.SpecKitOutput, error) {
	return c.planOut, nil
}

func (c *callbackSpecKitRunner) GenerateReview(_ context.Context, _, _ string, v *store.View) (wf.SpecKitOutput, error) {
	if c.onReview != nil {
		c.onReview(v)
	}
	return c.reviewOut, nil
}

// TestDeliveryWorkflowReviewBeforeBuildPass 验证完整 Delivery 工作流严格按
// Test → SpecReview(pass) → Build → Verified 顺序执行，并在进入 SpecReview 时广播第 5/7 步 doing 状态（#IL28MS）。
func TestDeliveryWorkflowReviewBeforeBuildPass(t *testing.T) {
	log, pipe, in, cleanup := setupSpecStageFixture(t, "fast")
	defer cleanup()

	var (
		reviewSawDigest string
		reviewSawStep   int
		reviewSawState  string
		buildSawBefore  string
	)
	pub := &recordingPub{}
	runner := &callbackSpecKitRunner{
		specOut: wf.SpecKitOutput{Kind: "ai", Model: "mock-m", Text: "## 1. 业务目标\n按部门筛选。\n## 4. 待澄清问题\n无"},
		planOut: wf.SpecKitOutput{Kind: "ai", Model: "mock-m", Text: "## 1. 方案\n按部门筛选实现。"},
		reviewOut: wf.SpecKitOutput{
			Kind:  "ai",
			Model: "mock-m",
			Text:  "## 1. 评审结论\n结论：通过（可进入构建产物、AT 验收打 tag 与 SIT 部署）。\n<!-- i3-review-json {\"verdict\":\"pass\",\"summary\":\"源码与单测核查通过\"} -->",
		},
		onReview: func(v *store.View) {
			if len(v.Commits) > 0 {
				reviewSawDigest = v.Commits[0].Digest
			}
			if it := v.Items[in.ItemID]; it != nil && len(it.Steps) == 7 {
				reviewSawStep = it.Step
				reviewSawState = it.Steps[4].St
				buildSawBefore = it.Steps[5].St
			}
		},
	}
	acts := &wf.Activities{D: wf.Deps{
		Log:     log,
		Exec:    deliveryFixtureExecutor(t, pipe),
		SpecKit: runner,
		Pub:     pub,
	}}

	done, calls := runDeliveryWorkflowInMemory(t, acts, "wf-pass-1", in)
	if done.GetOrchestrationStatus() != protos.OrchestrationStatus_ORCHESTRATION_STATUS_COMPLETED {
		t.Fatalf("工作流未正常完成：status=%v failure=%v", done.GetOrchestrationStatus(), done.GetFailureDetails())
	}

	wantOrder := []string{
		wf.ActSpecSpecify,
		wf.ActSpecClarify,
		wf.ActSpecPlan,
		wf.ActGenArtifacts,
		wf.ActConverge,
		wf.ActCommit,
		wf.ActTest,
		wf.ActSpecReview,
		wf.ActBuild,
		wf.ActVerified,
	}
	if !slices.Equal(calls, wantOrder) {
		t.Fatalf("工作流活动执行顺序不符合 Test → SpecReview → Build → Verified：\n实际: %v\n期望: %v", calls, wantOrder)
	}
	if reviewSawDigest != "" {
		t.Fatalf("SpecReview 应在 Build 之前执行（尚未产出 digest），实际已存在 digest=%q", reviewSawDigest)
	}
	if reviewSawStep != 4 || reviewSawState != "doing" || buildSawBefore != "todo" {
		t.Fatalf("进入 SpecReview 时应处于第 5/7 步(step=4, review=doing, build=todo)，实际 step=%d review=%q build=%q", reviewSawStep, reviewSawState, buildSawBefore)
	}

	// 验证广播了 ai_review_started (k=review, step=4, st=doing)
	sawReviewStarted := false
	pub.mu.Lock()
	for _, ev := range pub.events {
		if ev["action"] == "ai_review_started" && ev["k"] == "review" && ev["st"] == "doing" && fmt.Sprint(ev["step"]) == "4" {
			sawReviewStarted = true
			break
		}
	}
	pub.mu.Unlock()
	if !sawReviewStarted {
		t.Fatalf("进入 SpecReview 前应广播 review(doing, step=4) 实时事件，实际事件：%v", pub.events)
	}

	var result map[string]any
	if err := json.Unmarshal([]byte(done.GetResult().GetValue()), &result); err != nil {
		t.Fatalf("解析工作流输出失败：%v raw=%q", err, done.GetResult().GetValue())
	}
	if ok, _ := result["ok"].(bool); !ok {
		t.Fatalf("评审通过路径应返回 ok=true，实际 %+v", result)
	}

	facts, err := log.Load(t.Context(), in.PBC)
	if err != nil {
		t.Fatal(err)
	}
	v, err := store.Project(in.PBC, facts)
	if err != nil {
		t.Fatal(err)
	}
	it := v.Items[in.ItemID]
	if it.Run != "waiting" || it.Step != 6 {
		t.Fatalf("完成后应推进至第 7/7 步 waiting(step=6)，实际 run=%s step=%d", it.Run, it.Step)
	}
	if it.Steps[3].K != "test" || it.Steps[3].St != "done" ||
		it.Steps[4].K != "review" || it.Steps[4].St != "done" ||
		it.Steps[5].K != "build" || it.Steps[5].St != "done" ||
		it.Steps[6].K != "tag" || it.Steps[6].St != "todo" {
		t.Fatalf("完成后 7 步状态应为 test:done → review:done → build:done → tag:todo，实际 %+v", it.Steps)
	}
	if len(v.Commits) == 0 || v.Commits[0].Digest == "" {
		t.Fatalf("评审通过后应执行 Build 并产出真实 digest，实际 commits=%+v", v.Commits)
	}
}

// TestDeliveryWorkflowReviewRejectSkipsBuild 验证 SpecReview 返回 changes_requested 时
// Fail-Fast 拦截：Build 调用次数 == 0、Verified 调用次数 == 0，review 标为 blocked、build 保持 todo、工作项进入 blocked 待整改（#IL28MS）。
func TestDeliveryWorkflowReviewRejectSkipsBuild(t *testing.T) {
	log, pipe, in, cleanup := setupSpecStageFixture(t, "fast")
	defer cleanup()

	runner := &callbackSpecKitRunner{
		specOut: wf.SpecKitOutput{Kind: "ai", Model: "mock-m", Text: "## 1. 业务目标\n按部门筛选。\n## 4. 待澄清问题\n无"},
		planOut: wf.SpecKitOutput{Kind: "ai", Model: "mock-m", Text: "## 1. 方案\n按部门筛选实现。"},
		reviewOut: wf.SpecKitOutput{
			Kind:  "ai",
			Model: "mock-m",
			Text:  "## 1. 评审结论\n结论：需修改。缺少部门筛选查询参数处理。\n<!-- i3-review-json {\"verdict\":\"changes_requested\",\"summary\":\"缺少部门筛选查询参数处理\",\"blockers\":[{\"id\":\"B1\",\"file\":\"main.go\",\"symbol\":\"list\",\"lines\":\"L1-L20\",\"evidence\":\"未读取 department 参数\",\"requirement\":\"按部门筛选\",\"fix\":\"增加 department 过滤\",\"verify\":\"单测按部门筛选\"}]} -->",
		},
	}
	acts := &wf.Activities{D: wf.Deps{
		Log:     log,
		Exec:    deliveryFixtureExecutor(t, pipe),
		SpecKit: runner,
	}}

	done, calls := runDeliveryWorkflowInMemory(t, acts, "wf-reject-1", in)
	if done.GetOrchestrationStatus() != protos.OrchestrationStatus_ORCHESTRATION_STATUS_COMPLETED {
		t.Fatalf("评审拦截应干净结束工作流（非崩溃重试）：status=%v failure=%v", done.GetOrchestrationStatus(), done.GetFailureDetails())
	}

	wantOrder := []string{
		wf.ActSpecSpecify,
		wf.ActSpecClarify,
		wf.ActSpecPlan,
		wf.ActGenArtifacts,
		wf.ActConverge,
		wf.ActCommit,
		wf.ActTest,
		wf.ActSpecReview,
		wf.ActBlocked,
	}
	if !slices.Equal(calls, wantOrder) {
		t.Fatalf("评审打回时必须 Fail-Fast 跳过 Build 直接落 Blocked：\n实际: %v\n期望: %v", calls, wantOrder)
	}
	buildCalls := 0
	for _, c := range calls {
		if c == wf.ActBuild {
			buildCalls++
		}
	}
	if buildCalls != 0 {
		t.Fatalf("评审打回时 Build 调用次数必须为 0，实际 %d", buildCalls)
	}

	var result map[string]any
	if err := json.Unmarshal([]byte(done.GetResult().GetValue()), &result); err != nil {
		t.Fatalf("解析工作流输出失败：%v", err)
	}
	if ok, _ := result["ok"].(bool); ok {
		t.Fatalf("评审打回路径应返回 ok=false，实际 %+v", result)
	}
	if rb, _ := result["reviewBlocked"].(bool); !rb {
		t.Fatalf("评审打回路径应标记 reviewBlocked=true，实际 %+v", result)
	}

	facts, err := log.Load(t.Context(), in.PBC)
	if err != nil {
		t.Fatal(err)
	}
	v, err := store.Project(in.PBC, facts)
	if err != nil {
		t.Fatal(err)
	}
	it := v.Items[in.ItemID]
	if it.Run != "blocked" || it.Step != 4 {
		t.Fatalf("评审拦截后工作项应为 blocked 且停在第 5/7 步(step=4)，实际 run=%s step=%d", it.Run, it.Step)
	}
	if it.Steps[3].K != "test" || it.Steps[3].St != "done" ||
		it.Steps[4].K != "review" || it.Steps[4].St != "blocked" ||
		it.Steps[5].K != "build" || it.Steps[5].St != "todo" ||
		it.Steps[6].K != "tag" || it.Steps[6].St != "todo" {
		t.Fatalf("评审打回后 7 步状态必须为 test:done → review:blocked → build:todo → tag:todo，实际 %+v", it.Steps)
	}
	if len(v.Commits) == 0 || v.Commits[0].Digest != "" {
		t.Fatalf("跳过 Build 后 HEAD 不应产生构建产物 digest，实际 %+v", v.Commits)
	}

	// 验证引导层直接给出「立即让 AI 研发自动整改并复审」主动作，无需二次退回点击
	guidance := domain.BuildItemGuidance(domain.ItemGuidanceInput{
		ID:              it.ID,
		Kind:            it.Kind,
		Run:             it.Run,
		Blocked:         it.Blocked,
		HasWorkflow:     true,
		Admit:           domain.AdmitResult{Pass: true},
		ReviewVerdict:   "changes_requested",
		ReviewSummary:   "缺少部门筛选查询参数处理",
		ModelConfigured: true,
	})
	if guidance.PendingDecision == nil || guidance.PendingDecision.Kind != "rework_pending" {
		t.Fatalf("评审拦截构建后应直接给出 rework_pending 待决卡，实际 %+v", guidance.PendingDecision)
	}
	if !strings.Contains(guidance.PendingDecision.Title, "已拦截构建") {
		t.Fatalf("待决卡标题应明确提示已拦截构建，实际 %q", guidance.PendingDecision.Title)
	}
	hasAIRework := false
	for _, a := range guidance.PendingDecision.Actions {
		if a.Key == "ai_rework" && a.Primary {
			hasAIRework = true
		}
	}
	if !hasAIRework {
		t.Fatalf("待决卡应包含主按钮 ai_rework，实际 %+v", guidance.PendingDecision.Actions)
	}
}
