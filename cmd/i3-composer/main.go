// i3-composer 是原型 i3-composer v2.1 的可运行内核：
//
//	L4  本进程的 /api（BFF 防腐层：协议翻译、会话权限、投影出口）
//	L3  internal/domain（纯判断）+ internal/store（事实日志，唯一权威）
//	    internal/wf（Dapr Workflow 编排：派活 / 等待 / 重试 / 超时）
//	L2  Dapr sidecar 的 durable execution（workflow 引擎 + actors）
//	L1  平台员工模型：服务端接入方舟 Agent Plan
//
// 本进程只做业务；持久化、定时器、重放、并发串行化全部交给 Dapr。
// 不需要 dapr CLI：只要一个 sidecar 监听 HTTP 3500 / gRPC 50001 即可。
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	workflowapi "github.com/dapr/durabletask-go/api"
	"github.com/dapr/durabletask-go/client"
	"github.com/dapr/durabletask-go/workflow"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	"github.com/zhangkun/i3-composer/internal/agentexec"
	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/bff"
	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/dshrunner"
	"github.com/zhangkun/i3-composer/internal/pipeline"
	"github.com/zhangkun/i3-composer/internal/seed"
	"github.com/zhangkun/i3-composer/internal/specgen"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

func env(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}

func main() {
	if err := run(); err != nil {
		slog.Error("退出", "err", err)
		os.Exit(1)
	}
}

func resolveWebDir() (string, error) {
	dir, err := filepath.Abs(env("WEB_DIR", "web/dist"))
	if err != nil {
		return "", fmt.Errorf("解析 WEB_DIR 失败：%w", err)
	}
	indexPath := filepath.Join(dir, "index.html")
	info, err := os.Stat(indexPath)
	if err != nil {
		return "", fmt.Errorf("无法读取前端入口 %q，请先构建前端或设置 WEB_DIR：%w", indexPath, err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("前端入口 %q 不是普通文件", indexPath)
	}
	index, err := os.Open(indexPath)
	if err != nil {
		return "", fmt.Errorf("无法打开前端入口 %q：%w", indexPath, err)
	}
	defer index.Close()
	return dir, nil
}

func waitForPubsubWiring(ctx context.Context, srv *bff.Server) (map[string]any, error) {
	for {
		wiring := srv.CheckPubsubWiring(ctx)
		if wiring["checked"] == true && wiring["ok"] == true {
			return wiring, nil
		}
		if wiring["checked"] == true || srv.LocalPort == 0 {
			return nil, fmt.Errorf("REQUIRE_PUBSUB=1：%v", wiring["detail"])
		}
		timer := time.NewTimer(200 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, fmt.Errorf("REQUIRE_PUBSUB=1：%v（%w）", wiring["detail"], ctx.Err())
		case <-timer.C:
		}
	}
}

func run() error {
	// 必须早于执行器、工作流和回调入口，不能等到 seed.Run 前再拒绝。
	demoConfig, err := privateDemoFromEnv()
	if err != nil {
		return err
	}

	var (
		httpEnd  = env("DAPR_HTTP_ENDPOINT", "http://127.0.0.1:3500")
		grpcEnd  = env("DAPR_GRPC_ENDPOINT", "127.0.0.1:50001")
		stateSt  = env("STATE_STORE", "statestore")
		pubsub   = env("PUBSUB", "pubsub")
		wfComp   = env("WORKFLOW_COMPONENT", "dapr")
		addr     = env("ADDR", ":8080")
		sessKey  = os.Getenv("SESSION_KEY")
		seedDemo = env("SEED_DEMO", "1") == "1"
		workDir  = env("WORK_DIR", "")                   // 执行侧工作区（空则用系统临时目录）
		artDir   = env("ARTIFACT_DIR", "")               // 产物仓库（空则用 ./.i3-artifacts）
		ledger   = env("LEDGER_PREFIX", "")              // 账本前缀：同一套 Dapr 上跑隔离账本时用
		wfName   = env("WORKFLOW_NAME", wf.NameDelivery) // workflow 名：不同名 = 不同 actor 类型
	)
	// 私有演示模式统一使用规范化后的前缀（"<name>/"），防止尾斜线差异导致同一卷重启后键空间漂移。
	if demoConfig != nil {
		ledger = demoConfig.Prefix
	}

	webDir, err := resolveWebDir()
	if err != nil {
		return err
	}
	workerModel, err := loadWorkerModel()
	if err != nil {
		return err
	}
	if workerModel != nil {
		slog.Info("平台员工模型后端", "backend", workerModel.Backend(), "model", workerModel.Name())
	} else {
		slog.Info("平台员工模型后端未配置", "backend", "none", "model", "")
	}
	dc := dapr.New(httpEnd)
	cfg := store.DefaultCheckpointConfig()
	if raw := os.Getenv("I3_CHECKPOINT_ENABLED"); raw != "" {
		enabled, err := strconv.ParseBool(raw)
		if err != nil {
			return fmt.Errorf("I3_CHECKPOINT_ENABLED: %w", err)
		}
		cfg.Enabled = enabled
	}
	if raw := os.Getenv("I3_CHECKPOINT_INTERVAL"); raw != "" {
		interval, err := strconv.Atoi(raw)
		if err != nil || interval < 0 {
			return fmt.Errorf("I3_CHECKPOINT_INTERVAL 必须是非负整数")
		}
		cfg.Interval = interval
	}
	newLog := func(prefix string) *store.Store {
		st := store.New(dc, stateSt, prefix)
		st.SetCheckpointConfig(cfg)
		return st
	}
	log := newLog(ledger)

	srv := bff.NewServer(log, dc, bff.NewSessions([]byte(sessKey)), wfComp)
	srv.ConfigureGatewayFromEnv()
	if err := srv.ConfigureGitLabSIT(); err != nil {
		return err
	}
	if err := srv.ConfigureGiteeWrite(os.Getenv("I3_GITEE_WRITE_TARGET")); err != nil {
		return err
	}
	if err := srv.ConfigureDefaultGitLab(); err != nil {
		return err
	}
	if err := srv.ConfigureSSHSIT(); err != nil {
		return err
	}
	// MCP 端点（Gitee #IL367H）：WorkBuddy 在客户机上出站连到锦程。路径可配，
	// 配错时启动就失败，而不是悄悄回落到默认路径让人猜。
	if err := srv.ConfigureMCP(os.Getenv("I3_MCP_PATH")); err != nil {
		return err
	}
	// initialize 的 serverInfo.version：部署方可给一个版本号，缺省由协议层回落产品版本。
	srv.MCPVersion = strings.TrimSpace(os.Getenv("I3_VERSION"))
	srv.PrototypeRenderSocket = os.Getenv("PROTOTYPE_RENDER_SOCKET")
	srv.WebDir = webDir
	srv.WorkerModel = workerModel
	// 模型白名单（Gitee #IL2D3K）：I3_AGENT_MODELS 逗号分隔，缺省时只提供默认模型。
	// 名单在装配执行器之前装载，执行器的版本摘要只算默认模型，不含名单。
	if raw := strings.TrimSpace(os.Getenv("I3_AGENT_MODELS")); raw != "" {
		var models []string
		for _, name := range strings.Split(raw, ",") {
			if name = strings.TrimSpace(name); name != "" {
				models = append(models, name)
			}
		}
		srv.ConfigureModelCatalogFrom(models, "env")
	} else {
		srv.ConfigureModelCatalogFrom(nil, "default")
	}
	if err := configureAgentSessionsFromEnv(srv, sessKey, webDir, artDir, workDir); err != nil {
		return err
	}
	srv.WfName = wfName
	if appID := strings.TrimSpace(os.Getenv("DAPR_APP_ID")); appID != "" {
		srv.SetAppID(appID)
	}
	// 页面入口（Gitee #IL2RJ4）：写回仓库 Issue 的正文用它拼证据链接。
	// 未配置时正文不写链接，不编地址。
	srv.PublicURL = strings.TrimRight(strings.TrimSpace(os.Getenv("I3_PUBLIC_URL")), "/")
	srv.LocalPort = bff.PortOfAddr(addr)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if env("REQUIRE_PUBSUB", "0") == "1" {
		wiringCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		srv.Pubsub, err = waitForPubsubWiring(wiringCtx, srv)
		cancel()
		if err != nil {
			return err
		}
	}

	// logFor 按前缀给出一本账。
	//
	// 工作项落到哪个进程执行是 Dapr 决定的，所以账本前缀必须由发起方
	// 带进工作项里，activity 再据此选账本——不能靠进程自己那份。
	logFor := func(prefix string) *store.Store {
		if prefix == ledger {
			return log
		}
		return newLog(prefix)
	}

	// worker 和需要强制实例号唯一的调度共享这条 sidecar gRPC 连接。
	conn, err := grpc.NewClient(grpcEnd,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		return fmt.Errorf("连接 sidecar gRPC %s 失败：%w", grpcEnd, err)
	}
	defer conn.Close()
	var privateDemo *demoLease
	if demoConfig != nil {
		if os.Geteuid() != 65532 || os.Getegid() != 65532 {
			return errDemoProof
		}
		privateDemo, err = openDemo(ctx, *demoConfig, log, conn, demoSocket, 0, 65532)
		if err != nil {
			return err
		}
		defer privateDemo.cancel(context.Canceled)
		ctx = privateDemo.ctx
	}

	wfc := workflow.NewClient(conn)
	// 启动自检直接用底层 client：探针要「发起 + 等结束 + 看终态」三步，
	// 这正是它在 gRPC 上做的事。
	probe := client.NewTaskHubGrpcClient(conn, nil)
	scheduleUnique := func(ctx context.Context, name, instanceID string, in any) error {
		if privateDemo != nil {
			var release func()
			ctx, release, err = privateDemo.guardWrite(ctx)
			if err != nil {
				return err
			}
			defer release()
		}
		_, err := probe.ScheduleNewWorkflow(ctx, name,
			workflowapi.WithInstanceID(workflowapi.InstanceID(instanceID)),
			workflowapi.WithInput(in),
			workflowapi.WithEnforceUniqueInstanceID(),
		)
		if status.Code(err) == codes.AlreadyExists {
			return dapr.ErrConflict
		}
		return err
	}
	srv.StartBacklog = func(ctx context.Context, name string, in wf.BacklogGenerationInput) error {
		return scheduleUnique(ctx, name, in.Request.ID, in)
	}
	srv.StartBacklogRuntimeRetry = func(ctx context.Context, name string, in wf.BacklogRunInput) error {
		return scheduleUnique(ctx, name, in.WorkflowID(), in)
	}
	registry := workflow.NewRegistry()
	// 执行侧：真生成制品、真跑测试、真构建、真部署。
	// 以前这里是 mockBuilder——digest 是树摘要拼的，测试条数是编的，
	// 部署 URL 是拼出来的。现在这一层真的干活。
	exec, err := pipeline.New(log, workDir)
	if err != nil {
		return fmt.Errorf("初始化执行侧失败：%w", err)
	}
	if demoConfig != nil && exec.Dep != nil {
		exec.Dep.Scope = ledger
	}
	if artDir != "" {
		exec.Store = artifacts.New(artDir)
	}
	exec.LogFor = logFor
	// 工作流恢复前需要锁定原件与 DSH 制品共用的仓库。
	exec.PlanJavaList = srv.PlanJavaList
	exec.StoryCodegen = srv.GenerateStoryIncrementalCode
	srv.Pipe = exec
	var coding wf.CodingExecutor
	if runner := os.Getenv("I3_DSH_RUNNER_URL"); runner != "" {
		coding, err = dshrunner.NewClient(runner, os.Getenv("I3_DSH_RUNNER_TOKEN"), exec.Store)
		if err != nil {
			return fmt.Errorf("初始化 DSH 执行器：%w", err)
		}
	}
	srv.SpecCoding = coding != nil
	checkBacklogPreview := func(ctx context.Context, id, env, digest string, result pipeline.BacklogImageRun) (wf.BacklogRunImage, error) {
		health, err := exec.ExecuteBacklogPreview(ctx, id, env, result, digest,
			pipeline.BacklogPreviewRequest{Method: http.MethodGet, Path: "/healthz"})
		if err != nil {
			return wf.BacklogRunImage{}, fmt.Errorf("原容器的交互预览检查未通过：%w", err)
		}
		if health.Status != http.StatusOK {
			return wf.BacklogRunImage{}, fmt.Errorf("原容器的交互预览检查返回 HTTP %d", health.Status)
		}
		return wf.BacklogRunImage{ImageDigest: result.ImageDigest, ContainerID: result.ContainerID, PreviewTarget: result.PreviewURL,
			RuntimeHealthStatus: health.Status}, nil
	}
	acts := &wf.Activities{D: wf.Deps{
		Log:                        log,
		GenSpecCode:                specgen.Files,
		GenBacklogCode:             specgen.BacklogFiles,
		BacklogCodeVersion:         specgen.BacklogGeneratorVersion,
		SaveBacklogWorkspace:       exec.SaveBacklogWorkspace,
		LoadBacklogWorkspace:       exec.LoadBacklogWorkspace,
		CheckBacklogSource:         exec.CheckBacklogSource,
		CheckBacklogSourceEvidence: exec.CheckBacklogSourceReport,
		TestBacklogSource:          exec.TestBacklogSource,
		BacklogSources:             srv.BacklogGenerationSources,
		CheckBacklogRunCurrent:     srv.CheckBacklogRunCurrent,
		CheckAndCommitBacklog:      exec.CommitCheckedBacklogSource,
		BuildBacklogSource:         exec.BuildBacklogSource,
		BuildBacklogCommittedImage: exec.BuildBacklogCommittedImage,
		StartBacklogCommittedImage: func(ctx context.Context, id, env string, artifact store.BacklogBuildArtifact) (wf.BacklogRunImage, error) {
			result, err := exec.StartBacklogCommittedImage(ctx, id, env, artifact)
			if err != nil {
				return wf.BacklogRunImage{}, err
			}
			return checkBacklogPreview(ctx, id, env, artifact.BinaryDigest, result)
		},
		ResumeBacklogImage: func(ctx context.Context, id, env string) (string, wf.BacklogRunImage, error) {
			digest, result, err := exec.ResumeBacklogImage(ctx, id, env)
			if err != nil || digest == "" {
				return "", wf.BacklogRunImage{}, err
			}
			image, err := checkBacklogPreview(ctx, id, env, digest, result)
			return digest, image, err
		},
		StartBacklogImage: func(ctx context.Context, id, env, digest string) (wf.BacklogRunImage, error) {
			result, err := exec.StartBacklogImage(ctx, id, env, digest)
			if err != nil {
				return wf.BacklogRunImage{}, err
			}
			return checkBacklogPreview(ctx, id, env, digest, result)
		},
		Coding:        coding,
		Pub:           publisher{dc: dc, pubsub: pubsub},
		Exec:          exec,
		DefaultGitLab: srv.DefaultGitLab(),
		ShouldSkipDirectMainSync: func(unitID, storyID string) bool {
			return srv.StoryHasActiveWorktreeBatch(unitID, storyID) || srv.UnitHasActiveWorktreeBatch(unitID)
		},
		ReadPrototype:   srv.ReadPrototypeBytes,
		SyncUnitRepoDoc: srv.TriggerDefaultGitLabDocSync,
		SpecKit:         srv.SpecKitRunner(),
		// 分阶段架构设计的模型端口（Gitee #IL48ZS T3）：未配置模型网关时该字段为 nil，
		// 阶段 B–F 会落 blocked 并说明「未配置设计模型」，不会假装跑过。
		DesignModel:  srv.DesignModel(),
		BacklogModel: srv.BacklogModel(),
		LogFor:       logFor,
	}}
	if err := wf.RegisterAs(registry, acts, wfName); err != nil {
		return fmt.Errorf("注册 workflow 失败：%w", err)
	}
	// 探针与业务 workflow 注册在同一个 registry 里：worker 能不能认领名字，
	// 看的就是这个 registry。
	if err := wf.RegisterProbe(registry, wf.NameProbe); err != nil {
		return fmt.Errorf("注册启动自检 workflow 失败：%w", err)
	}

	// 专用首启时不接受业务、订阅回调或恢复任务。失败必须退出，不能沿用旧模式的警告后继续。
	if privateDemo != nil {
		if err := privateDemo.initialize(seedOptionsFor(exec, true)); err != nil {
			return fmt.Errorf("私有演示实例初始化失败：%w", err)
		}
	}

	if privateDemo != nil && ctx.Err() != nil {
		return context.Cause(ctx)
	}
	// worker 必须在建实例前连上 sidecar，否则 start 会因「没有 worker」失败。
	go func() {
		slog.Info("workflow worker 启动", "grpc", grpcEnd, "workflow", wfName)
		// 当前 SDK 在监听协程启动后就返回 nil，后续由 ctx 控制它的生命周期。
		if err := wfc.StartWorker(ctx, registry); err != nil && !errors.Is(err, context.Canceled) {
			slog.Error("workflow worker 退出", "err", err)
			if privateDemo != nil {
				privateDemo.revoke()
			}
		}
	}()

	// 监听先于启动自检：sidecar 要能回调本进程（pubsub、活动、状态存储的应用通道）
	// 才会把探针实例认领下去，探针挂在监听之前就会一直等不到回调而超时。
	hs := &http.Server{
		Addr: addr,
		// CORS 只对 CORS_ORIGINS 里显式列出的来源放行；默认空 = 不发 CORS 头（#42）。
		Handler:           bff.NewCORS(srv.Handler(), bff.ParseOrigins(env("CORS_ORIGINS", ""))),
		ReadHeaderTimeout: 10 * time.Second,
	}
	if privateDemo != nil {
		hs.Handler = privateDemo.gate(hs.Handler)
		hs.BaseContext = func(net.Listener) context.Context { return ctx }
		// 失证不能等正常优雅停机。同步封锁写闸门、关闭在途 HTTP 请求并停止 worker，后端仍须独立断写。
		closeOnLoss := context.AfterFunc(ctx, func() { privateDemo.revoke(); _ = hs.Close(); _ = conn.Close() })
		defer closeOnLoss()
		defer hs.Close()
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("监听 %s 失败：%w", addr, err)
	}
	var listenErr error
	go func() {
		slog.Info("BFF 监听", "addr", addr, "stateStore", stateSt, "workflowComponent", wfComp)
		if err := hs.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("http 服务异常", "err", err)
			listenErr = err
			stop()
		}
	}()

	// 普通模式启动自检放在种子之前：名字没被认领时不写任何数据、也不对外服务（#60）。
	// 监听本身已经打开（上面），但自检不过就直接退出，页面与接口都拿不到任何响应。
	// SKIP_PROBE=1 只给「只想验证读路径/页面降级」的隔离实例用（#55 验收）：
	// 它没有自己的 sidecar，探针必然失败。默认仍然要过这关——公共验收跑的是默认值。
	if os.Getenv("SKIP_PROBE") == "1" {
		slog.Warn("SKIP_PROBE=1：跳过启动自检（只用于隔离的只读验证，不要用在验收上）")
	} else if appID, err := checkWiring(ctx, dc, probe, wfName); err != nil {
		return err
	} else if appID != "" && appID != "?" && srv.AppID() == "" {
		srv.SetAppID(appID)
	}

	if privateDemo == nil && seedDemo {
		// 种子跑在 sidecar 起来之后：拿不到账本就一直重试到 ctx 结束，
		// 而不是打一条 warn 就带着空账本对外服务（#43 验证时遇过：sidecar 晚到，
		// 进程照常监听，整轮验收对着空库跑）。
		if err := seed.Run(ctx, log, seedOptionsFor(exec, false)); err != nil && ctx.Err() == nil {
			slog.Warn("种子数据写入失败", "err", err)
		}
	}
	// 启动就把 pubsub 投递地址核对一遍：sidecar 只往它的 app-port 投事件，
	// 本实例监听别的端口时工作流照跑、事件一条也收不到，验收里极难看出原因。
	if srv.Pubsub == nil {
		srv.Pubsub = srv.CheckPubsubWiring(ctx)
	}
	if w, ok := srv.Pubsub["ok"].(bool); ok && !w {
		slog.Warn("pubsub 投递地址不一致", "detail", srv.Pubsub["detail"])
	} else if d, ok := srv.Pubsub["detail"].(string); ok {
		slog.Info("pubsub 投递地址", "detail", d)
	}
	// 每一次事实落链（包括 workflow activity 写的）都通知 SSE：前端收到后重拉全量投影。
	// 这样「页面自动推进」不依赖某个 handler 是否记得调 publish。
	log.Notify = srv.NotifyChange
	waitSessionQueue, err := srv.StartAgentSessionQueue(ctx)
	if err != nil {
		return err
	}
	defer waitSessionQueue()
	go srv.RunGitLabSIT(ctx)
	go srv.RunObservabilityAlerts(ctx)
	<-ctx.Done()
	slog.Info("收尾中…")
	// 部署起的进程归我们收：不停掉的话，进程会在机器上赖着不走。
	exec.StopAll()
	shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := hs.Shutdown(shutCtx); err != nil {
		return err
	}
	// 监听失败（例如端口被占）也是启动失败：以前这里返回 nil、进程退出码 0，
	// 脚本看见「正常退出」就以为服务起过了（#60 自测时遇过）。
	if errors.Is(context.Cause(ctx), errDemoProof) {
		return errDemoProof
	}
	return listenErr
}

func privateDemoGoTestSandboxConfigured() bool {
	return strings.TrimSpace(os.Getenv("BACKLOG_TEST_GO_IMAGE")) != "" ||
		strings.TrimSpace(os.Getenv("BACKLOG_TEST_DOCKER_SOCKET")) != ""
}

// seedOptionsFor 为基线种子装配构建与测试回调。
// 普通部署保持原有口径不变；私有演示实例在未配置隔离测试沙箱时，保留真实 Go 构建（真二进制摘要）
// 与进程内 Agent 定义校验，仅跳过需 Docker 引擎套接字的 Go 测试而不伪造 test.run 事实，
// 避免受限沙箱容器首启即因缺少 Docker 套接字而冻结新卷；一旦显式配置了测试沙箱环境变量，
// 则继续走严格沙箱执行并在配置错误时快速失败。
func seedOptionsFor(exec *pipeline.Pipeline, privateDemo bool) seed.Options {
	return seed.Options{
		Build: func(ctx context.Context, pbc, commit string, kind domain.UnitKind, files map[string]string) (string, bool, error) {
			out, err := exec.Build(ctx, pbc, commit, kind, files)
			if err != nil {
				return "", false, err
			}
			return out.Digest, out.Binary, nil
		},
		Test: func(ctx context.Context, pbc, commit string, kind domain.UnitKind, files map[string]string) (int, int, []string, error) {
			if privateDemo && kind != domain.KindAgent && !privateDemoGoTestSandboxConfigured() {
				return 0, 0, nil, seed.ErrTestSkipped
			}
			out, err := exec.Test(ctx, pbc, commit, kind, files)
			return out.Pass, out.Total, out.Failures, err
		},
	}
}

func configureAgentSessionsFromEnv(srv *bff.Server, sessKey, webDir, artDir, workDir string) error {
	artRoot := artifacts.New(artDir).Root()
	if ingressDigest := os.Getenv("I3_SESSION_INGRESS_SHA256"); ingressDigest != "" {
		if strings.TrimSpace(sessKey) == "" {
			return fmt.Errorf("启用 Agent 会话须设置持久的 SESSION_KEY")
		}
		if err := srv.ConfigureAgentSessions(ingressDigest, os.Getenv("I3_SESSION_TRANSCRIPT_DIR"),
			os.Getenv("I3_SESSION_DRAFT_REVISION"), artRoot); err != nil {
			return fmt.Errorf("配置 Agent 会话：%w", err)
		}
	} else if srv.WorkerModel != nil {
		// 原生工作台模式（#IL26FD / #IL27G6）：未显式设置转录目录时优先落到持久化制品卷
		// ARTIFACT_DIR/.session-transcripts，确保容器重建后历史会话转录不丢失；artRoot 为空时回落 workDir/sessions。
		transcriptDir := env("I3_SESSION_TRANSCRIPT_DIR", "")
		if transcriptDir == "" {
			var rawDir string
			if strings.TrimSpace(artRoot) != "" {
				rawDir = filepath.Join(artRoot, ".session-transcripts")
			} else if strings.TrimSpace(workDir) != "" {
				rawDir = filepath.Join(workDir, "sessions")
			} else {
				rawDir = filepath.Join(os.TempDir(), "i3-composer", "sessions")
			}
			var err error
			transcriptDir, err = filepath.Abs(rawDir)
			if err != nil {
				return fmt.Errorf("解析默认会话转录目录：%w", err)
			}
		}
		revision := env("I3_SESSION_DRAFT_REVISION", "super-agent-v1")
		if err := srv.ConfigureNativeAgentSessions(transcriptDir, revision, artRoot); err != nil {
			return fmt.Errorf("配置原生 Agent 会话：%w", err)
		}
	}
	if path := os.Getenv("I3_SESSION_PROJECT_AUTH_FILE"); path != "" {
		if err := srv.ConfigureAgentSessionProject(path); err != nil {
			return fmt.Errorf("配置项目会话：%w", err)
		}
	} else if srv.AgentSessionsGatewayEnabled() {
		// 演示模式（#IL26T1）：网关与签名会话已接通，但部署方没有为试点下发授权文件。
		// 此时按设计只能拒绝一切项目会话，而演示要求四个工作台角色从各已登记项目
		// 打开对话。放开的是角色与项目名单，签名、网关身份、同源与转录归属照旧。
		// 配置 I3_SESSION_PROJECT_AUTH_FILE 即恢复试点名单校验；原生模式下会话自身
		// 已由签名 Cookie 提供身份，这条分支保持未启用演示。
		if err := srv.EnableAgentSessionDemo(); err != nil {
			return fmt.Errorf("配置会话演示模式：%w", err)
		}
	}
	if path := os.Getenv("I3_SESSION_CLI_PILOT_FILE"); path != "" {
		if err := configureProjectSessionCLI(srv, path, webDir, artRoot,
			os.Getenv("I3_SESSION_TRANSCRIPT_DIR"), workDir); err != nil {
			return fmt.Errorf("配置项目会话执行器：%w", err)
		}
	}
	return nil
}

func loadWorkerModel() (*agentexec.ChatModel, error) {
	return loadWorkerModelFromEnv(os.Getenv, exec.LookPath)
}

// loadWorkerModelFromEnv 是 loadWorkerModel 的可测内核：getenv / lookPath 可替换，便于覆盖
// 环境分支而不碰真实进程环境。
//
// 优先级：
//  1. I3_AGENT_API_KEY_FILE 已设置 → HTTP 网关（方舟 Agent Plan），保持既有默认值；
//  2. I3_AGENT_CLI 为 off / none / 0 → 明确禁用，返回 nil；
//  3. I3_AGENT_CLI 未设置 → 自动探测 claude；探测不到返回 nil（保持「未配置模型网关」）；
//     显式设置了 I3_AGENT_CLI 却找不到二进制 → 启动失败，避免悄悄回落成未配置；
//  4. I3_AGENT_CLI_BIN 可覆盖路径；I3_AGENT_MODEL 只在显式设置时传 --model；
//  5. I3_AGENT_CLI_TIMEOUT 为正整数秒数，缺省由 agentexec 给 10 分钟。
func loadWorkerModelFromEnv(getenv func(string) string, lookPath func(string) (string, error)) (*agentexec.ChatModel, error) {
	get := func(key, def string) string {
		if v := strings.TrimSpace(getenv(key)); v != "" {
			return v
		}
		return def
	}
	if keyFile := get("I3_AGENT_API_KEY_FILE", ""); keyFile != "" {
		key, err := os.ReadFile(keyFile)
		if err != nil {
			return nil, fmt.Errorf("读取平台员工模型密钥失败：%w", err)
		}
		return agentexec.NewChatModel(
			get("I3_AGENT_BASE_URL", "https://ark.cn-beijing.volces.com/api/plan/v3"),
			string(key), get("I3_AGENT_MODEL", "deepseek-v4.1-flash"),
		)
	}

	cliRaw := strings.TrimSpace(getenv("I3_AGENT_CLI"))
	switch strings.ToLower(cliRaw) {
	case "off", "none", "0":
		return nil, nil
	}
	binOverride := strings.TrimSpace(getenv("I3_AGENT_CLI_BIN"))
	explicit := cliRaw != "" || binOverride != ""
	binary := cliRaw
	if binary == "" {
		binary = "claude"
	}
	if binOverride != "" {
		binary = binOverride
	}
	resolved, err := lookPath(binary)
	if err != nil {
		if explicit {
			return nil, fmt.Errorf("I3_AGENT_CLI 指定的 CLI 模型后端 %q 不可用：%w", binary, err)
		}
		slog.Info("未探测到 claude CLI，平台员工模型保持未配置", "binary", binary)
		return nil, nil
	}

	timeout := time.Duration(0)
	if raw := strings.TrimSpace(getenv("I3_AGENT_CLI_TIMEOUT")); raw != "" {
		secs, convErr := strconv.Atoi(raw)
		if convErr != nil || secs <= 0 {
			return nil, fmt.Errorf("I3_AGENT_CLI_TIMEOUT 应为正整数秒数，实际 %q", raw)
		}
		timeout = time.Duration(secs) * time.Second
	}
	// CLI 后端不套 HTTP 默认模型 deepseek-v4.1-flash：未显式设置 I3_AGENT_MODEL 时
	// 不传 --model，沿用本机 claude 的默认模型。
	model, err := agentexec.NewCLIChatModel(resolved, strings.TrimSpace(getenv("I3_AGENT_MODEL")), timeout)
	if err != nil {
		if explicit {
			return nil, fmt.Errorf("初始化 CLI 模型后端失败：%w", err)
		}
		slog.Info("自动探测到的 claude CLI 不可用，平台员工模型保持未配置", "binary", resolved, "err", err)
		return nil, nil
	}
	return model, nil
}

// publisher 把 activity 的事件发到 Dapr pub/sub。占位 topic 由组件 routing 决定去向。
type publisher struct {
	dc     *dapr.Client
	pubsub string
}

func (p publisher) Publish(ctx context.Context, topic string, data any) error {
	return p.dc.Publish(ctx, p.pubsub, topic, data)
}

// checkWiring 确认本进程注册的 workflow 名字已经被 sidecar 认领（#60）。
//
// 注册表挂在 sidecar 的 app-id 名下：换了 WORKFLOW_NAME 却没换 --app-id 时，
// 新名字永远不在册，每次发起都只得到「is not registered」，账本上看起来像业务
// 失败，整轮验收全挂。这里用一次探针实例问清楚：跑不通就拒绝启动，
// 并报出 app-id、名字与改法——不用人去猜是 worker 没起还是名字没注册。
func checkWiring(ctx context.Context, dc *dapr.Client, c wf.ProbeClient, wfName string) (string, error) {
	// sidecar 的 /v1.0/metadata 顶层 id 是 app-id（没有 worker 连上来时也读得到）。
	appID := "?"
	if ac, err := dc.AppConnection(ctx); err == nil && ac.AppID != "" {
		appID = ac.AppID
	}
	// 等一小会儿：sidecar 刚起时注册表可能还没跟上 worker（最多等 5 秒）。
	id := fmt.Sprintf("i3probe_%d", time.Now().UnixNano())
	var err error
	for i := 0; i < 10; i++ {
		pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		err = wf.CheckRegistered(pctx, c, wf.NameProbe, id)
		cancel()
		if err == nil {
			break
		}
		if ctx.Err() != nil {
			return "", fmt.Errorf("启动自检被中断（%w）", ctx.Err())
		}
		time.Sleep(500 * time.Millisecond)
	}
	if err != nil {
		return "", fmt.Errorf("启动自检没通过：workflow 名 %q 在 sidecar（app-id=%s）上跑不起来：%v。"+
			"本进程按 %s 注册了 worker，但发起实例时没有被认领，对外服务也只会得到同样的错误。"+
			"排查顺序：① sidecar（DAPR_GRPC_ENDPOINT=%s / DAPR_HTTP_ENDPOINT）是否跟本进程连的是同一个；"+
			"② WORKFLOW_NAME 是否被改过——换新名字必须同时把 sidecar 的 --app-id 换成新名字重起（注册表挂在 app-id 名下）。",
			wfName, appID, err, wfName, env("DAPR_GRPC_ENDPOINT", "127.0.0.1:50001"))
	}
	slog.Info("启动自检通过", "workflow", wfName, "probe", wf.NameProbe, "app-id", appID)
	return appID, nil
}
