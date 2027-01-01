package bff

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	path "path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zhangkun/i3-composer/internal/agentexec"
	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/deployer"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/gateway"
	"github.com/zhangkun/i3-composer/internal/observability"
	"github.com/zhangkun/i3-composer/internal/pipeline"
	"github.com/zhangkun/i3-composer/internal/scm"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

// Server 是 L4 的 HTTP 面。
type Server struct {
	obsSyncMu          sync.Mutex
	obsDashboardMu     sync.Mutex
	alertEngineMu      sync.Mutex
	alertTimers        map[int]observability.Timer
	gatewayMu          sync.Mutex
	gatewayReconcilers map[string]gateway.Reconciler

	Log  *store.Store
	Dapr *dapr.Client
	Sess *Sessions
	Comp string // workflow 组件路径段；Dapr 目前不校验它，但它是路由契约
	// WfName 是 workflow 的名字。名字不同 = Dapr 里不同的 actor 类型，
	// 多套流程可以并存而不抢工作项。
	WfName string
	// PublicURL 是工作台对外的页面入口（如 https://i3.example.com）。
	// 写回仓库 Issue 的正文用它拼证据链接；未配置时正文不带链接——
	// 编一个地址出来，点开是空的，比没有更糟。
	PublicURL string
	// StartBacklog 调度只允许使用一次的 Dapr 实例号。
	StartBacklog func(context.Context, string, wf.BacklogGenerationInput) error
	// 重试实例号锁定对应的失败回执，Dapr 不允许完成后用同一编号覆盖。
	StartBacklogRuntimeRetry func(context.Context, string, wf.BacklogRunInput) error
	// 服务调用凭据由部署端配置，与可切换角色的工作台会话分开。
	agentInvokeDigest []byte
	// Exec 是 Agent 执行器：试跑与对话验收都靠它真跑一遍编排，
	// 不是把定义里存的样例端出来。
	Exec *agentexec.Exec
	// WorkerModel 为平台员工生成任务草稿。未配置时不接受模型任务。
	WorkerModel *agentexec.ChatModel
	// 私有转录的入口只在受信接入层配置后启用。
	agentSessions *agentSessions
	// modelCatalog 是允许每轮切换的模型白名单（Gitee #IL2D3K），
	// modelCatalogSource 说明名单来自部署环境还是默认。
	modelCatalog       []string
	modelCatalogSource string
	// Pipe 是执行侧：发布批次时用它真部署、回滚时用它收进程。
	// 为 nil 时发布编排会明确报错，而不是假装发成功。
	Pipe       *pipeline.Pipeline
	ociBuilder pipeline.OCIBuilder
	SpecCoding bool
	// 本地 Unix socket 只接收原件字节，渲染器与工作台不共享网络、会话或制品目录。
	PrototypeRenderSocket string
	// LocalPort 是本进程实际监听的端口（0 = 未知）。
	// sidecar 把 pubsub 事件投到它配置的 app-port；两者不一致时事件会在别处落地，
	// 验收里只看到「收到 0 条」，看不出原因。见 CheckPubsubWiring。
	LocalPort int
	WebDir    string
	// MCPVersion 是 initialize 回执里 serverInfo.version（Gitee #IL367H）。
	// 装配方给出产品版本；空时协议层回落默认值。
	MCPVersion string
	// mcpPath 是 MCP 端点的实际路径（默认 /mcp，可用 I3_MCP_PATH 覆盖）。
	mcpPath string
	// Pubsub 是启动时算出的投递地址校验结果，/api/health 原样带出。
	Pubsub map[string]any

	mu                    sync.Mutex
	appID                 string                   // 本实例 sidecar 的 app-id，用于隔离 pubsub 事件与 events 账本（#IL3GBJ）
	subs                  map[chan string]struct{} // SSE 订阅者（进程内即可：断线重连是常态）
	migrationRuns         sync.Map
	testRuntimeMu         sync.Mutex
	prototypeSnapshotMu   sync.Mutex
	releaseMu             sync.Mutex
	GatewaySync           GatewaySyncPort
	dynamicSSHMu          sync.Mutex
	jointMu               sync.Mutex
	jointRunner           deployer.CommandRunner
	sshSITMu              sync.Mutex
	strictTestReleases    bool
	gitLabSIT             *gitLabSITTarget
	giteeWrite            *giteeWriteTarget
	webhookDispatcher     func(context.Context, store.GitWebhookConfig, scm.WebhookEvent) webhookDispatchResult
	webhookSlots          chan struct{}
	defaultGitLab         *scm.DefaultGitLab
	sshTargets            map[string]*sshSITTarget
	unitRegistryMu        sync.Mutex
	activeWorkers         map[string]bool                                 // 本进程内正在处理的模型请求。
	reworkMu              sync.Mutex                                      // 保护 AI 自动整改与无人干预开关状态
	aiReworkStages        map[string]string                               // key=pbc+":"+itemID，记录 AI 自动整改闭环当前阶段。
	unitAutoRework        map[string]bool                                 // key=unitID，缺省为 true（默认开启无人干预 AI 自动修复）
	itemAutoRework        map[string]bool                                 // key=pbc+":"+itemID，单次 POST /api/items/{id}/run 的显式覆盖
	autoReworkTriggered   map[string]string                               // key=pbc+":"+itemID -> 最近一次已触发整改的 headCodeVersion（防同代码死循环）
	autoReworkChecking    map[string]bool                                 // key=unitID，异步无人干预检测防重入
	autoReworkCheckQueued map[string]bool                                 // key=unitID，异步无人干预检测尾随合并
	autoReworkLauncher    func(pbc, itemID, actor string, startRound int) // 单测可注入自定义自动修复执行器；生产默认走 runAutonomousAIReworkLoopWithOpts
	reviewMu              sync.Mutex                                      // 保护 aiReviewStages
	aiReviewStages        map[string]string                               // key=pbc+"/"+itemID，记录 AI 代码评审实时阶段（#IL289Z）。
	checkReviewMu         sync.Mutex                                      // 保护 checkReviewStatus
	checkReviewStatus     map[string]*checkAIReviewStatus                 // key=pbc，记录验证页 AI 协助预审实时进度。
	brdReviewMu           sync.Mutex                                      // 保护 brdReviewRuns（Gitee #IL2RJ8）
	brdReviewRuns         map[string]*brdReviewRun                        // key=proj，记录 BRD 评审的后台进度。
	aiDraftMu             sync.Mutex                                      // 保护 aiDraftRuns（Gitee #IL2RJF）
	aiDraftRuns           map[string]*aiDraftRun                          // key=proj/unit/artifact，记录 AI 生成草稿的后台进度。
	storyDAGMu            sync.Mutex                                      // 保护 storyDAG 与 mergeQueue 的懒初始化
	storyDAG              *storyDAGScheduler
	mergeQueue            *StoryMergeQueue
	workerTrackerMu       sync.Mutex // 保护 workerTracker 懒初始化
	workerTracker         *WorkerActivityTracker
	workerHistoryMu       sync.Mutex // 保护平台员工历史回溯 5s 轻量缓存
	workerHistoryCache    *workerHistoryCacheEntry
	workerPersistWG       sync.WaitGroup // 追踪平台员工执行记录异步落账协程
	opsMu                 sync.Mutex     // 串行化运营权限矩阵与成员管理写入（Gitee #IL2RJ6）

	browserVerifyMu     sync.Mutex
	browserVerifyStatus map[string]*browserVerifyStatus
	browserRunner       func(context.Context, pipeline.BrowserJob) (store.VisualDiffResult, store.E2EVerifyResult)

	// canarySleep 是分批放量的批间等待。生产走真实计时；单测注入它来观测
	// 「上一批过完健康门禁之后才等，等到才起下一批」，不靠真实睡眠断言顺序（#IL2RJ2）。
	canarySleep func(context.Context, time.Duration) error

	// 项目与交付单元两阶段彻底删除状态机与进程内写栅栏（#IL7NK9）。
	purgeMu             sync.Mutex
	purgeRunning        map[string]bool
	deletingMu          sync.RWMutex
	deletingProjects    map[string]bool
	deletingUnits       map[string]bool
	deleteGitLabProject func(context.Context, *scm.DefaultGitLab, string) (scm.GitLabDeleteResult, error)
	casGCGrace          time.Duration
}

func NewServer(log *store.Store, d *dapr.Client, sess *Sessions, comp string) *Server {
	s := &Server{webhookSlots: make(chan struct{}, 64), Log: log, Dapr: d, Sess: sess, Comp: comp,
		Exec: &agentexec.Exec{}, agentInvokeDigest: agentInvokeVerifier(os.Getenv("I3_AGENT_INVOKE_TOKEN_SHA256")),
		strictTestReleases: os.Getenv("I3_RELEASE_TEST_REQUIRE_GIT_REVIEW") == "1",
		subs:               map[chan string]struct{}{}, activeWorkers: map[string]bool{},
		aiReworkStages: map[string]string{}, unitAutoRework: map[string]bool{}, itemAutoRework: map[string]bool{},
		autoReworkTriggered: map[string]string{}, autoReworkChecking: map[string]bool{}, autoReworkCheckQueued: map[string]bool{},
		browserVerifyStatus: map[string]*browserVerifyStatus{},
		aiReviewStages:      map[string]string{}, checkReviewStatus: map[string]*checkAIReviewStatus{},
		brdReviewRuns: map[string]*brdReviewRun{}, sshTargets: map[string]*sshSITTarget{},
		aiDraftRuns: map[string]*aiDraftRun{}, purgeRunning: map[string]bool{},
		deletingProjects: map[string]bool{}, deletingUnits: map[string]bool{},
		casGCGrace: 5 * time.Minute}
	s.webhookDispatcher = s.dispatchGitWebhookEvent
	return s
}

// SetAppID 设置本实例的 sidecar app-id，用于隔离跨实例 pubsub 事件与 events 账本（Gitee #IL3GBJ）。
func (s *Server) SetAppID(id string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.appID = strings.TrimSpace(id)
	s.mu.Unlock()
}

// AppID 返回本实例当前识别的 sidecar app-id（空表示未配置/未探测到）。
func (s *Server) AppID() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	id := s.appID
	s.mu.Unlock()
	return id
}

// wfName 是本实例使用的 workflow 名；没配就用默认名。
func (s *Server) wfName() string {
	if s.WfName != "" {
		return s.WfName
	}
	return wf.NameDelivery
}

// instanceID 是 Dapr 侧的 workflow 实例号。
//
// 它带账本前缀：同一套 Dapr 上跑多套账本时，实例号也必须隔开，
// 否则两套账本的工作项会抢同一个 workflow 实例。
// Dapr 只允许字母数字与下划线，所以前缀里的其它字符要换成下划线。
func (s *Server) instanceID(itemID string) string {
	p := s.Log.Prefix()
	if p == "" {
		return itemID
	}
	var b strings.Builder
	for _, r := range p {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_':
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}
	return b.String() + itemID
}

// Handler 装路由。业务接口全部以 /api 开头；其余路径交给静态页（web/）。
func (s *Server) Handler() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /api/health", s.health)
	m.HandleFunc("GET /api/config/runtimes", s.wrap(s.configRuntimes))
	m.HandleFunc("GET /api/state", s.wrap(s.state))
	// 只读在跑投影（ISS-07）：活跃作业、当前阶段、执行者、已耗时、等待对象。
	m.HandleFunc("GET /api/live", s.wrap(s.live))
	m.HandleFunc("GET /api/overview", s.wrap(s.overview))
	m.HandleFunc("GET /api/inbox", s.wrap(s.inbox))
	m.HandleFunc("GET /api/item-decisions", s.wrap(s.listItemDecisions))
	// 工作项统一五步（Gitee #IL2RJC）：定义只有 domain 一处，页面取这一份；
	// 单步重跑走同一套前置判据，缺什么就 400 点名。
	m.HandleFunc("GET /api/item-stages", s.wrap(s.listItemStages))
	m.HandleFunc("POST /api/items/{id}/stages/{stage}/run", s.wrap(s.rerunItemStage))
	m.HandleFunc("GET /api/notifications", s.wrap(s.notifications))
	m.HandleFunc("GET /api/tasks", s.wrap(s.tasks))
	m.HandleFunc("POST /api/tasks", s.wrap(s.createTask))
	m.HandleFunc("GET /api/items/{id}", s.wrap(s.getItem))
	m.HandleFunc("PATCH /api/items/{id}", s.wrap(s.updateItem))
	m.HandleFunc("DELETE /api/items/{id}", s.wrap(s.deleteItem))
	m.HandleFunc("POST /api/items/{id}/run", s.wrap(s.runItem))
	m.HandleFunc("POST /api/items/{id}/assist", s.wrap(s.assistItem))
	m.HandleFunc("GET /api/items/{id}/spec-delivery", s.wrap(s.getSpecDelivery))
	m.HandleFunc("POST /api/items/{id}/spec-delivery", s.wrap(s.postSpecDelivery))
	// 准入被拒后补输入：补的是验收口径 / 数据范围 / 责任人，发起时重判。
	m.HandleFunc("POST /api/items/{id}/inputs", s.wrap(s.admitInputs))
	m.HandleFunc("POST /api/role", s.wrap(s.setRole))
	m.HandleFunc("GET /api/timeline/stream", s.stream)
	m.HandleFunc("POST /api/sessions", s.wrap(s.createAgentSession))
	m.HandleFunc("GET /api/sessions/{id}", s.wrap(s.getAgentSession))
	m.HandleFunc("GET /api/sessions/{id}/turns", s.wrap(s.getAgentSessionTurns))
	m.HandleFunc("POST /api/sessions/{id}/turns", s.wrap(s.appendAgentSessionTurn))
	// 会话附件正文按 digest 回读（Gitee #IL2D3O），与消息正文同一授权入口。
	m.HandleFunc("GET /api/sessions/{id}/attachments/{attachment}", s.wrap(s.sessionAttachmentContent))
	s.registerModelCatalogRoutes(m)
	s.registerAgentSessionMessageRoutes(m)
	s.registerGoalBacklogRoutes(m)

	// v2.3：交付单元 / BRD / Agent / 服务验收 / 批注
	m.HandleFunc("GET /api/units", s.wrap(s.units))
	m.HandleFunc("POST /api/units", s.wrap(s.createUnit))
	m.HandleFunc("DELETE /api/units/{id}", s.wrap(s.removeUnit))
	m.HandleFunc("GET /api/units/{id}/delete-plan", s.wrap(s.unitDeletePlan))
	m.HandleFunc("POST /api/units/{id}/purge", s.wrap(s.purgeUnit))
	m.HandleFunc("GET /api/units/{id}/delete-status", s.wrap(s.unitDeleteStatus))
	m.HandleFunc("POST /api/units/{id}/svcverify", s.wrap(s.svcVerify))
	m.HandleFunc("GET /api/brd", s.wrap(s.brd))
	m.HandleFunc("POST /api/brd", s.wrap(s.saveBRD))
	// 标准 BRD 模板下载与实时模板解析检查（Gitee #IL5685），以及统一标准模板下载（Gitee #IL5X7M）。
	m.HandleFunc("GET /api/brd/template", s.wrap(s.brdTemplate))
	m.HandleFunc("POST /api/brd/check", s.wrap(s.checkBRDTemplate))
	m.HandleFunc("GET /api/templates/{kind}", s.wrap(s.downloadTemplate))
	// v2.7：工作空间 → 项目。项目是承接容器，新建 / 加入已有都进账本。
	m.HandleFunc("GET /api/projects", s.wrap(s.projects))
	m.HandleFunc("POST /api/projects", s.wrap(s.createProject))
	m.HandleFunc("POST /api/projects/join", s.wrap(s.joinProject))
	m.HandleFunc("GET /api/projects/{id}/observability/targets", s.wrap(s.observabilitySync))
	m.HandleFunc("POST /api/projects/{id}/observability/discovery/sync", s.wrap(s.observabilitySync))
	m.HandleFunc("GET /api/projects/{id}/observability/dashboards", s.wrap(s.observabilitySync))
	m.HandleFunc("POST /api/projects/{id}/observability/dashboards/sync", s.wrap(s.observabilitySync))
	m.HandleFunc("GET /api/projects/{id}/observability/dashboards/{key}/json", s.wrap(s.observabilitySync))
	m.HandleFunc("GET /api/projects/{id}/observability/health", s.wrap(s.observabilityHealth))
	m.HandleFunc("GET /api/projects/{id}/observability/logs", s.wrap(s.observabilityLogs))
	m.HandleFunc("GET /api/projects/{id}/observability/alert-rules", s.wrap(s.observabilityAlerts))
	m.HandleFunc("POST /api/projects/{id}/observability/alert-rules", s.wrap(s.observabilityAlerts))
	m.HandleFunc("POST /api/projects/{id}/observability/alert-rules/seed-heating", s.wrap(s.observabilityAlerts))
	m.HandleFunc("PUT /api/projects/{id}/observability/alert-rules/{ruleId}", s.wrap(s.observabilityAlerts))
	m.HandleFunc("DELETE /api/projects/{id}/observability/alert-rules/{ruleId}", s.wrap(s.observabilityAlerts))
	m.HandleFunc("GET /api/projects/{id}/observability/alert-channels", s.wrap(s.observabilityAlerts))
	m.HandleFunc("POST /api/projects/{id}/observability/alert-channels", s.wrap(s.observabilityAlerts))
	m.HandleFunc("POST /api/projects/{id}/observability/alert-channels/{channelId}/test", s.wrap(s.observabilityAlerts))
	m.HandleFunc("DELETE /api/projects/{id}/observability/alert-channels/{channelId}", s.wrap(s.observabilityAlerts))
	m.HandleFunc("GET /api/projects/{id}/observability/alerts", s.wrap(s.observabilityAlerts))
	m.HandleFunc("GET /api/projects/{id}/observability/profiles", s.wrap(s.observabilityProfiles))
	m.HandleFunc("PUT /api/projects/{id}/observability/profiles/{env}", s.wrap(s.observabilityProfiles))
	m.HandleFunc("POST /api/projects/{id}/observability/profiles/{env}/test", s.wrap(s.observabilityProfiles))
	m.HandleFunc("GET /api/projects/{id}/observability/profiles/{env}/render", s.wrap(s.observabilityProfiles))
	m.HandleFunc("POST /api/projects/{id}/gateway/render", s.wrap(s.gatewayRender))
	m.HandleFunc("POST /api/projects/{id}/gateway/reconcile", s.wrap(s.gatewayReconcile))
	m.HandleFunc("POST /api/projects/{id}/gateway/rollback", s.wrap(s.gatewayRollback))
	m.HandleFunc("GET /api/projects/{id}/gateway/status", s.wrap(s.gatewayStatus))
	m.HandleFunc("POST /api/projects/{id}/brd", s.wrap(s.startBRD))
	m.HandleFunc("POST /api/projects/{id}/brd/uploads", s.wrap(s.uploadBRD))
	m.HandleFunc("GET /api/projects/{id}/brd/versions/{version}", s.wrap(s.brdVersion))
	m.HandleFunc("GET /api/projects/{id}/brd/versions/{version}/original", s.wrap(s.brdOriginal))
	m.HandleFunc("POST /api/projects/{id}/brd/versions/{version}/confirm", s.wrap(s.confirmBRD))
	// Gitee #IL2RJ8：BRD 评审只产出意见（brd.reviewed），不改正文、不替人确认。
	// GET 读当前状态（含后台进度），POST 对某个 Draft 版本发起一次评审。
	m.HandleFunc("GET /api/projects/{id}/brd/versions/{version}/review", s.wrap(s.brdReviewStatus))
	m.HandleFunc("POST /api/projects/{id}/brd/versions/{version}/review", s.wrap(s.startBRDReview))
	m.HandleFunc("POST /api/workspaces", s.wrap(s.createWorkspace))
	m.HandleFunc("POST /api/workspaces/join", s.wrap(s.joinWorkspace))
	// 团队工作空间（Gitee #IL2RJE）：首页统一视角、成员（人与 Agent）增删与历史、私有/公开可见性。
	m.HandleFunc("GET /api/workspaces/{id}/home", s.wrap(s.workspaceHome))
	m.HandleFunc("GET /api/workspaces/{id}/members", s.wrap(s.workspaceMembers))
	m.HandleFunc("POST /api/workspaces/{id}/members", s.wrap(s.addWorkspaceMember))
	m.HandleFunc("DELETE /api/workspaces/{id}/members/{kind}/{memberId}", s.wrap(s.removeWorkspaceMember))
	m.HandleFunc("PATCH /api/workspaces/{id}/visibility", s.wrap(s.updateWorkspaceVisibility))
	// 项目 / 工作空间归档与恢复；演示数据可一键清理（#231）。账本只追加，归档是事实。
	m.HandleFunc("POST /api/projects/{id}/archive", s.wrap(s.archiveProject))
	m.HandleFunc("POST /api/projects/{id}/restore", s.wrap(s.restoreProject))
	m.HandleFunc("GET /api/projects/{id}/delete-plan", s.wrap(s.projectDeletePlan))
	m.HandleFunc("POST /api/projects/{id}/delete", s.wrap(s.deleteProject))
	m.HandleFunc("GET /api/projects/{id}/delete-status", s.wrap(s.projectDeleteStatus))
	m.HandleFunc("POST /api/workspaces/{id}/archive", s.wrap(s.archiveWorkspace))
	m.HandleFunc("POST /api/workspaces/{id}/restore", s.wrap(s.restoreWorkspace))
	m.HandleFunc("POST /api/demo/purge", s.wrap(s.purgeDemo))
	// Git 访问凭据（#230）：密文加密进状态存储，账本只留元数据。
	m.HandleFunc("GET /api/integrations/git-credentials", s.wrap(s.gitCredentials))
	m.HandleFunc("POST /api/integrations/git-credentials", s.wrap(s.saveGitCredential))
	m.HandleFunc("DELETE /api/integrations/git-credentials/{id}", s.wrap(s.revokeGitCredential))
	m.HandleFunc("POST /api/integrations/git-credentials/{id}/test", s.wrap(s.testGitCredential))
	m.HandleFunc("GET /api/integrations/git-webhooks", s.wrap(s.listGitWebhooks))
	m.HandleFunc("POST /api/integrations/git-webhooks", s.wrap(s.saveGitWebhook))
	m.HandleFunc("DELETE /api/integrations/git-webhooks/{id}", s.wrap(s.revokeGitWebhook))
	// 平台回调只通过签名认证，不读取工作台会话。
	m.HandleFunc("POST /api/webhooks/git/{provider}/{hookId}", s.handleGitWebhook)

	// 通用连接器（Gitee #IL2RJ7）：登记只落元数据与凭据引用，凭据复用 gitcred 的加密存储。
	// 登记/编辑/停用/测试是平台配置（SA），读列表给 PA；从连接器拉 BRD 挂在项目路径下。
	m.HandleFunc("GET /api/environments/{env}/middlewares", s.wrap(s.listEnvMiddlewares))
	m.HandleFunc("PUT /api/environments/{env}/middlewares/{kind}", s.wrap(s.putEnvMiddleware))
	m.HandleFunc("DELETE /api/environments/{env}/middlewares/{kind}", s.wrap(s.deleteEnvMiddleware))
	m.HandleFunc("POST /api/environments/{env}/middlewares/check", s.wrap(s.checkEnvMiddlewares))

	m.HandleFunc("GET /api/integrations/connectors", s.wrap(s.connectorRead))
	m.HandleFunc("POST /api/integrations/connectors", s.wrap(s.registerConnector))
	m.HandleFunc("PUT /api/integrations/connectors/{id}", s.wrap(s.updateConnector))
	m.HandleFunc("POST /api/integrations/connectors/{id}/disable", s.wrap(s.disableConnector))
	m.HandleFunc("POST /api/integrations/connectors/{id}/test", s.wrap(s.testConnector))
	// MCP 接入（Gitee #IL367H）：WorkBuddy 在客户机上经自定义连接器**出站**连到锦程，
	// 服务器不读客户机文件、不要求客户机开入向端口。令牌绑定项目，只存 SHA-256 摘要。
	// 令牌管理是平台配置（SA），读列表给 PA / SA；/mcp 本体不走 wrap：
	// 它的鉴权是 Bearer 令牌，不是工作台会话 Cookie。
	m.HandleFunc("GET /api/integrations/mcp", s.wrap(s.mcpTokensRead))
	m.HandleFunc("GET /api/integrations/mcp/skills.zip", s.wrap(s.mcpSkillsZip))
	m.HandleFunc("GET /api/integrations/mcp/quickstart", s.wrap(s.mcpQuickstart))
	m.HandleFunc("GET /api/integrations/mcp/quickstart.md", s.wrap(s.mcpQuickstart))
	m.HandleFunc("POST /api/integrations/mcp/tokens", s.wrap(s.mcpTokenIssue))
	m.HandleFunc("DELETE /api/integrations/mcp/tokens/{id}", s.wrap(s.mcpTokenRevoke))
	// 端点路径可配（I3_MCP_PATH），装配时规范化；这里注册实际路径。
	m.HandleFunc("POST "+s.MCPPath(), s.mcpHandler)
	m.HandleFunc("POST /api/projects/{id}/brd/pull", s.wrap(s.brdPull))
	// 项目绑定 Git 仓库（#229）：绑定、解绑、连通性测试与提交。
	m.HandleFunc("GET /api/projects/{id}/repos", s.wrap(s.projectRepos))
	m.HandleFunc("PUT /api/projects/{id}/assembly-repo", s.wrap(s.assemblyRepo))
	m.HandleFunc("DELETE /api/projects/{id}/assembly-repo", s.wrap(s.assemblyRepo))
	m.HandleFunc("PUT /api/units/{id}/repo", s.wrap(s.bindUnitRepo))
	m.HandleFunc("DELETE /api/units/{id}/repo", s.wrap(s.bindUnitRepo))
	m.HandleFunc("POST /api/units/{id}/repo/validate-delivery", s.wrap(s.validateDelivery))
	m.HandleFunc("GET /api/projects/{id}/repo", s.wrap(s.projectRepo))
	m.HandleFunc("POST /api/projects/{id}/repo", s.wrap(s.bindProjectRepo))
	m.HandleFunc("DELETE /api/projects/{id}/repo", s.wrap(s.unbindProjectRepo))
	m.HandleFunc("POST /api/projects/{id}/repo/test", s.wrap(s.testProjectRepo))
	m.HandleFunc("POST /api/projects/{id}/repo/commit", s.wrap(s.commitProjectRepo))
	// ISS-16：企业规则库。提案 → 人审（L2 拍板）→ 生效；回滚是另一条事实。
	// 规则落在项目账本上，变更天然进同一条哈希链。
	s.registerRuleRoutes(m)
	// 005：仓库现状、issue 同步与交付评审。路由先定，handler 在后续任务里替换实现。
	m.HandleFunc("GET /api/projects/{id}/repo/webhook-deliveries", s.wrap(s.webhookDeliveries))
	m.HandleFunc("GET /api/projects/{id}/repo/baseline", s.wrap(s.repoBaseline))
	m.HandleFunc("POST /api/projects/{id}/repo/baseline", s.wrap(s.refreshProjectRepoBaseline))
	m.HandleFunc("POST /api/projects/{id}/issues/sync", s.wrap(s.syncProjectIssues))
	// 缺陷写回仓库 Issue（Gitee #IL2RJ4）：建单、回写交付评论、关闭。
	// 关闭是独立动作——交付完成只评论，关不关由人在仓库里决定。
	m.HandleFunc("GET /api/units/{id}/defect-issue-capability", s.wrap(s.defectIssueCapability))
	m.HandleFunc("GET /api/units/{id}/defects/{defect}/issue", s.wrap(s.readDefectIssue))
	m.HandleFunc("POST /api/units/{id}/defects/{defect}/issue", s.wrap(s.writeDefectIssue))
	m.HandleFunc("POST /api/units/{id}/defects/{defect}/issue/comment", s.wrap(s.commentDefectIssue))
	m.HandleFunc("POST /api/units/{id}/defects/{defect}/issue/close", s.wrap(s.closeDefectIssue))
	// 分阶段架构设计（Gitee #IL48ZS T3）：启动 / 读取 / 取消。本阶段只给 HTTP 面，
	// 工作台呈现留给 P8。单次 AI 草稿（artifacts/{artifact}/ai-draft）保持不动。
	// 项目级整体 AD（Gitee #IL4HNO）：与 BRD 同级的系统上下文只读聚合。
	m.HandleFunc("GET /api/projects/{id}/ad-overview", s.wrap(s.adProjectOverview))
	// 候选 PBC 只读预览与显式确认绑定（Gitee #IL4IIE）：不自动建单元、不自动授权。
	m.HandleFunc("GET /api/projects/{id}/ad-overview/candidate", s.wrap(s.adOverviewCandidateView))
	m.HandleFunc("POST /api/projects/{id}/ad-overview/bind", s.wrap(s.adOverviewBind))
	m.HandleFunc("POST /api/projects/{id}/design/runs", s.wrap(s.startDesignRun))
	m.HandleFunc("GET /api/projects/{id}/design/runs", s.wrap(s.designRuns))
	m.HandleFunc("GET /api/projects/{id}/design/runs/{runID}", s.wrap(s.designRun))
	// 差异预览（Gitee #IL48ZS T5）：只读，给修正预览与版本比较用。
	// 快照不塞进 runs 列表响应，单独按 runID 取。
	m.HandleFunc("GET /api/projects/{id}/design/runs/{runID}/diff", s.wrap(s.designRunDiff))
	m.HandleFunc("POST /api/projects/{id}/design/runs/{runID}/cancel", s.wrap(s.cancelDesignRun))

	m.HandleFunc("GET /api/units/{id}/items/{itemID}/spec-sync", s.wrap(s.getItemSpecSync))
	m.HandleFunc("POST /api/units/{id}/items/{itemID}/spec-sync", s.wrap(s.syncItemSpec))
	m.HandleFunc("GET /api/units/{id}/review", s.wrap(s.unitReview))
	m.HandleFunc("POST /api/units/{id}/review", s.wrap(s.openUnitReview))
	// 交付单元级默认 GitLab 仓库状态、工程文件只读视图与工程文件+源码同步（#IL1RJC / #IL1SA1）。
	m.HandleFunc("GET /api/units/{id}/repo", s.wrap(s.unitRepo))
	m.HandleFunc("GET /api/units/{id}/repo/files", s.wrap(s.unitRepoFiles))
	m.HandleFunc("POST /api/units/{id}/repo/sync", s.wrap(s.syncUnitRepo))
	// User Story DAG 批量并行调度器与单元级串行 Merge Queue（#IL2A49）。
	m.HandleFunc("GET /api/units/{id}/story-dag", s.wrap(s.getUnitStoryDAG))
	m.HandleFunc("POST /api/units/{id}/story-dag/analyze", s.wrap(s.analyzeUnitStoryDAG))
	m.HandleFunc("POST /api/units/{id}/story-dag/batch", s.wrap(s.startUnitStoryDAGBatch))
	m.HandleFunc("PATCH /api/units/{id}/merge-mode", s.wrap(s.setUnitMergeMode))
	m.HandleFunc("PATCH /api/units/{id}/auto-rework", s.wrap(s.setUnitAutoReworkHandler))
	m.HandleFunc("POST /api/units/{id}/merge-queue/{storyId}/merge", s.wrap(s.mergeUnitStoryQueueEntry))
	// v3.2：单元把 tag 打进「发布编排」池；发布是项目级动作，批次只能整批回滚。
	m.HandleFunc("POST /api/units/{id}/tag", s.wrap(s.tagUnit))
	m.HandleFunc("POST /api/units/{id}/material-preview", s.wrap(s.startMaterialPreview))
	m.HandleFunc("POST /api/units/{id}/spec-preview", s.wrap(s.specPreview))
	m.HandleFunc("GET /pbc/{id}/{env}/{rest...}", s.wrap(s.materialRuntime))
	m.HandleFunc("POST /pbc/{id}/{env}/api/inbounds", s.wrap(s.materialRuntime))
	// 只读回放：按 tag.created 的时点重算当时的投影，回答「凭什么能发」。
	m.HandleFunc("GET /api/units/{id}/replay", s.wrap(s.replay))
	// 只读「轨迹」投影（#135）：线路 + 站点 + 有事实依据的分叉/合流。
	m.HandleFunc("GET /api/units/{id}/trace", s.wrap(s.unitTrace))
	m.HandleFunc("GET /api/projects/{id}/trace", s.wrap(s.projectTrace))
	m.HandleFunc("GET /api/projects/{id}/overview", s.wrap(s.projectOverview))
	m.HandleFunc("GET /api/delivery-metrics", s.wrap(s.deliveryMetrics))
	// 版本视图（Gitee #IL2RJH）：里程碑与 issue 归属来自人的显式同步，不做后台轮询。
	// 页面落在交付指标页里的「版本」分区，不新建一级菜单。
	m.HandleFunc("GET /api/versions", s.wrap(s.versions))
	m.HandleFunc("POST /api/versions/sync", s.wrap(s.syncVersions))
	m.HandleFunc("GET /api/projects/{id}/units/{unitID}/backlog-inputs", s.wrap(s.backlogInputs))
	m.HandleFunc("POST /api/projects/{id}/units/{unitID}/backlog-inputs", s.wrap(s.lockBacklogInputs))
	// 单元级 PRD / AD / AT 的 AI 生成草稿（Gitee #IL2RJF）：受理后回 202，
	// 后台调用模型；成功才落一版 Source=AI 生成 / St=draft 的新版本。
	m.HandleFunc("POST /api/projects/{id}/units/{unitID}/artifacts/{artifact}/ai-draft", s.wrap(s.startAIDraft))
	m.HandleFunc("GET /api/projects/{id}/units/{unitID}/artifacts/{artifact}/ai-draft", s.wrap(s.aiDraftStatus))
	m.HandleFunc("GET /api/projects/{id}/units/{unitID}/backlog-inputs/{snapshotSeq}/{kind}", s.wrap(s.readBacklogSnapshotInput))
	m.HandleFunc("GET /api/projects/{id}/units/{unitID}/backlog-generations", s.wrap(s.backlogGenerations))
	m.HandleFunc("POST /api/projects/{id}/units/{unitID}/backlog-generations", s.wrap(s.startBacklogGeneration))
	// 清单 → 明细两级与显式「设为当前版本」（Gitee #IL2RJ9）：
	// 清单一行一版，当前版本只由服务端投影判定，切换落一条独立事实。
	m.HandleFunc("GET /api/projects/{id}/units/{unitID}/backlog-list", s.wrap(s.readBacklogList))
	m.HandleFunc("POST /api/projects/{id}/units/{unitID}/backlog-current", s.wrap(s.setBacklogCurrent))
	m.HandleFunc("GET /api/projects/{id}/units/{unitID}/backlog-generations/{generationID}", s.wrap(s.backlogGeneration))
	m.HandleFunc("GET /api/projects/{id}/units/{unitID}/backlog-generations/{generationID}/audit", s.wrap(s.readBacklogDraftAudit))
	m.HandleFunc("GET /api/projects/{id}/units/{unitID}/backlog-generations/{generationID}/confirmations/{seq}", s.wrap(s.deliveryConfirmationEvidence))
	m.HandleFunc("POST /api/projects/{id}/units/{unitID}/backlog-generations/{generationID}/retry", s.wrap(s.retryBacklogGeneration))
	m.HandleFunc("GET /api/projects/{id}/units/{unitID}/backlog-generations/{generationID}/tasks", s.wrap(s.backlogTasks))
	m.HandleFunc("POST /api/projects/{id}/units/{unitID}/backlog-generations/{generationID}/tasks/{taskID}/completion", s.wrap(s.completeBacklogTask))
	// 集中答复一条待确认项：答复人、时间、文字落账，原上传文件不改写（#159）。
	m.HandleFunc("POST /api/projects/{id}/units/{unitID}/backlog-generations/{generationID}/conflicts/{conflictID}/answer", s.wrap(s.answerBacklogConflict))
	m.HandleFunc("POST /api/projects/{id}/units/{unitID}/backlog-generations/{generationID}/edits", s.wrap(s.editBacklogGeneration))
	m.HandleFunc("POST /api/projects/{id}/units/{unitID}/backlog-generations/{generationID}/confirmation", s.wrap(s.confirmBacklogGeneration))
	// 按已确认草稿生成工作项（Gitee #IL46D0）：确认是前置，幂等、可重跑，逐条报告。
	m.HandleFunc("POST /api/projects/{id}/units/{unitID}/backlog-generations/{generationID}/items", s.wrap(s.materializeBacklogItems))
	m.HandleFunc("POST /api/projects/{id}/units/{unitID}/backlog-generations/{generationID}/rejection", s.wrap(s.rejectBacklogGeneration))
	m.HandleFunc("POST /api/projects/{id}/units/{unitID}/backlog-generations/{generationID}/run-plan", s.wrap(s.previewBacklogRun))
	s.registerBacklogRunRoutes(m)
	for _, route := range []string{"GET /api/ops/deps/whitelist", "POST /api/ops/deps/whitelist", "POST /api/ops/deps/whitelist/{id}/approve", "POST /api/ops/deps/whitelist/{id}/revoke", "POST /api/ops/deps/whitelist/{id}/sync-cache"} {
		m.HandleFunc(route, s.wrap(s.depWhitelist))
	}
	// 只读定位：工作项点「来源」回到生成时锁定版本的原文段落（#158）。
	m.HandleFunc("GET /api/projects/{id}/units/{unitID}/backlog-ref", s.wrap(s.backlogRef))
	m.HandleFunc("GET /api/projects/{id}/units/{unitID}/backlog-generations/{generationID}/tests", s.wrap(s.backlogTests))
	m.HandleFunc("GET /api/projects/{id}/units/{unitID}/backlog-generations/{generationID}/coverage", s.wrap(s.backlogCoverage))
	m.HandleFunc("GET /api/projects/{id}/orch", s.wrap(s.orch))
	// 蓝图（#IL2RJ5）：单元清单 + 接口/事件元数据 + 单元之间的依赖边。
	// 依赖边是项目级的整张图，登记一次写一份全量快照；接口/事件挂在单元上。
	m.HandleFunc("GET /api/units/{id}/manifest", s.wrap(s.getCapabilityManifest))
	m.HandleFunc("PUT /api/units/{id}/manifest", s.wrap(s.putCapabilityManifest))
	m.HandleFunc("POST /api/projects/{id}/mesh/render", s.wrap(s.renderMesh))
	m.HandleFunc("GET /api/projects/{id}/mesh/topology", s.wrap(s.meshTopology))
	m.HandleFunc("POST /api/projects/{id}/mesh/dlq/replay", s.wrap(s.replayMeshDLQ))
	m.HandleFunc("POST /api/projects/{id}/manifests/validate", s.wrap(s.validateCapabilityManifests))
	m.HandleFunc("GET /api/projects/{id}/blueprint", s.wrap(s.blueprint))
	m.HandleFunc("GET /api/projects/{id}/blueprint/release", s.wrap(s.blueprintRelease))
	m.HandleFunc("PUT /api/projects/{id}/blueprint/edges", s.wrap(s.saveBlueprintEdges))
	m.HandleFunc("PUT /api/projects/{id}/units/{unit}/blueprint", s.wrap(s.updateBlueprintUnitMeta))
	m.HandleFunc("GET /api/projects/{id}/releases/{batchID}/units/{unitID}/health", s.wrap(s.releaseUnitHealth))
	m.HandleFunc("POST /api/projects/{id}/units/{unitID}/test/start", s.wrap(s.startPBCTest))
	m.HandleFunc("POST /api/projects/{id}/units/{unitID}/test/stop", s.wrap(s.stopPBCTest))
	m.HandleFunc("GET /api/projects/{id}/units/{unitID}/test/open", s.wrap(s.openPBCTest))
	m.HandleFunc("GET /api/projects/{id}/releases/{batchID}/units/{unitID}/open", s.wrap(s.openPBCRelease))
	m.HandleFunc("POST /api/projects/{id}/orch/preflight", s.wrap(s.releasePreflight))
	m.HandleFunc("POST /api/projects/{id}/orch/release", s.wrap(s.release))
	m.HandleFunc("POST /api/projects/{id}/orch/rollback", s.wrap(s.rollback))
	// 门户清单、旧链接和测试上下文共用项目访问检查。
	m.HandleFunc("GET /portal-manifest.json", s.wrap(s.portal))
	m.HandleFunc("GET /api/portal/manifest", s.wrap(s.portal))
	m.HandleFunc("GET /api/portal/resolve-redirect", s.wrap(s.portal))
	m.HandleFunc("GET /api/portal/test-context/headers", s.wrap(s.portal))
	m.HandleFunc("GET /api/projects/{id}/environments/{envID}/portal-manifest.json", s.wrap(s.portal))
	m.HandleFunc("GET /api/projects/{id}/environments/{envID}/redirects", s.wrap(s.portal))
	m.HandleFunc("POST /api/projects/{id}/environments/{envID}/redirects", s.wrap(s.portal))
	m.HandleFunc("DELETE /api/projects/{id}/environments/{envID}/redirects/{ruleID}", s.wrap(s.portal))
	m.HandleFunc("GET /api/projects/{id}/environments/{envID}/test-context", s.wrap(s.portal))
	m.HandleFunc("PUT /api/projects/{id}/environments/{envID}/test-context", s.wrap(s.portal))
	// 跨环境汇总与晋级（#IL2RJ0）：发布是「构建」链路的最后一环，入口仍在编排页。
	m.HandleFunc("GET /api/projects/{id}/environments", s.wrap(s.releaseEnvAdmin))
	m.HandleFunc("POST /api/projects/{id}/environments", s.wrap(s.releaseEnvAdmin))
	m.HandleFunc("PUT /api/projects/{id}/environments/{envID}", s.wrap(s.releaseEnvAdmin))
	m.HandleFunc("DELETE /api/projects/{id}/environments/{envID}", s.wrap(s.releaseEnvAdmin))
	m.HandleFunc("POST /api/projects/{id}/environments/{envID}/credentials", s.wrap(s.releaseEnvAdmin))
	m.HandleFunc("POST /api/projects/{id}/environments/{envID}/test", s.wrap(s.releaseEnvAdmin))
	m.HandleFunc("GET /api/projects/{id}/release-envs", s.wrap(s.releaseEnvs))
	m.HandleFunc("POST /api/projects/{id}/orch/advance", s.wrap(s.advance))
	// 运营入口（Gitee #IL2RJ6）：发布概况、PPC 单元视图、成员与角色、权限矩阵、高风险生产发布单独授权与配置变更审计。
	m.HandleFunc("GET /api/projects/{id}/ops", s.wrap(s.projectOps))
	m.HandleFunc("GET /api/ops/security-policy", s.wrap(s.opsSecurityPolicy))
	m.HandleFunc("PUT /api/ops/security-policy", s.wrap(s.opsSecurityPolicy))
	for _, route := range []string{"security", "contract-dapr"} {
		m.HandleFunc("GET /api/units/{id}/verify/"+route, s.wrap(s.verifyEvidence))
		m.HandleFunc("POST /api/units/{id}/verify/"+route, s.wrap(s.verifyEvidence))
	}
	m.HandleFunc("GET /api/ops/permissions", s.wrap(s.opsPermissions))
	m.HandleFunc("PUT /api/ops/permissions/roles/{role}", s.wrap(s.updateOpsRolePolicy))
	m.HandleFunc("POST /api/ops/permissions/prod-release", s.wrap(s.grantProdRelease))
	m.HandleFunc("POST /api/ops/permissions/prod-release/revoke", s.wrap(s.revokeProdRelease))
	m.HandleFunc("POST /api/ops/members", s.wrap(s.upsertOpsMember))
	m.HandleFunc("DELETE /api/ops/members/{id}", s.wrap(s.removeOpsMember))
	m.HandleFunc("GET /api/agents", s.wrap(s.agents))
	m.HandleFunc("GET /api/agents/{id}", s.wrap(s.agent))
	m.HandleFunc("POST /api/agents/{id}/work", s.wrap(s.workerRun))
	// 平台员工独立配置与实时运行态观测（#IL2BY7）。
	s.registerWorkerConfigRoutes(m)
	m.HandleFunc("POST /api/agents/{id}/eval", s.wrap(s.agentEval))
	m.HandleFunc("POST /api/agents/{id}/baseline", s.wrap(s.agentBaseline))
	m.HandleFunc("POST /api/agents/{id}/publish", s.wrap(s.agentPublish))
	m.HandleFunc("POST /api/agents/{id}/rollout", s.wrap(s.agentRollout))
	m.HandleFunc("POST /api/agents/{id}/invoke", s.wrap(s.agentInvoke))
	m.HandleFunc("POST /api/agents/{id}/rollback", s.wrap(s.agentRollback))
	// 影子作业与对照度量（ISS-17）：候选版结果只进 @shadow 账本，放量前读同一份对照。
	s.registerShadowRoutes(m)
	m.HandleFunc("POST /api/prototype-imports", s.wrap(s.uploadPrototypeImport))
	m.HandleFunc("POST /api/prototype-deliveries", s.wrap(s.uploadDeliveryPrototype))
	m.HandleFunc("GET /api/prototype-imports/{seq}", s.wrap(s.readPrototypeImport))
	m.HandleFunc("GET /api/prototype-imports/{seq}/snapshot", s.wrap(s.readPrototypeSnapshot))
	m.HandleFunc("GET /api/prototype-imports/{seq}/native", s.wrap(s.readNativePrototypeImport))
	m.HandleFunc("POST /api/annotations", s.wrap(s.addAnnotation))
	m.HandleFunc("POST /api/artifacts", s.wrap(s.saveDraft))
	// 制品文件上传（#143 / #144 / #145）：PRD / AD / AT 的 .md 原件落成新版本；
	// 版本列表按 ?v= 单独取正文，上传后「点任意版本」才看得到那一版。
	m.HandleFunc("POST /api/artifacts/upload", s.wrap(s.uploadArtifact))
	m.HandleFunc("POST /api/backlog/import", s.wrap(s.importBacklogMarkdown))
	// 单元制品的显式「接受为当前版」（Gitee #IL41ZO / #IL3GBL B5）：
	// 在它之前 artifact.accepted 只由「提交即接受」写入，AI 草稿与人工草稿都没有入口。
	m.HandleFunc("POST /api/artifacts/accept", s.wrap(s.acceptArtifact))
	// AT 实时确定性解析体检（Gitee #IL5X7M）：复用 domain.AnalyzeATTemplate，纯只读不落账。
	m.HandleFunc("POST /api/artifacts/at/check", s.wrap(s.checkATTemplate))
	m.HandleFunc("GET /api/artifacts/versions", s.wrap(s.artifactVersions))
	// AD 结构化（Gitee #IL2RJA）：结构视图只读；抽取与确认各落一版新的 AD 草稿。
	m.HandleFunc("GET /api/artifacts/ad-structure", s.wrap(s.adStructure))
	m.HandleFunc("PUT /api/artifacts/ad-structure", s.wrap(s.saveADStructure))
	m.HandleFunc("GET /api/artifacts/ad-structure/version", s.wrap(s.adVersionStructure))
	// AD 授权（Gitee #IL48ZS T6）：授权/撤销各落一条只追加的事实；回退复制出一版新结构。
	// 三者都要求 If-Match 或 expected 前置条件（版本号或 ETag 均可），冲突回 409。
	m.HandleFunc("POST /api/artifacts/ad-structure/authorize", s.wrap(s.adAuthorize))
	m.HandleFunc("POST /api/artifacts/ad-structure/authorize/revoke", s.wrap(s.adRevokeAuthorization))
	m.HandleFunc("POST /api/artifacts/ad-structure/rollback", s.wrap(s.adRollbackStructure))
	// AD 设计视图与编辑（Gitee #IL48ZS P8）：只读聚合视图 + 对象级确认/撤销确认 +
	// 迁移口径转严格口径。编辑走 PUT /api/artifacts/ad-structure 的 action=update。
	m.HandleFunc("GET /api/artifacts/ad-design", s.wrap(s.adDesignWorkbenchView))
	m.HandleFunc("POST /api/artifacts/ad-design/confirm-objects", s.wrap(s.adConfirmObjects))
	m.HandleFunc("POST /api/artifacts/ad-design/revoke-confirm", s.wrap(s.adRevokeConfirm))
	m.HandleFunc("POST /api/artifacts/ad-structure/authorize/transition", s.wrap(s.adAuthorizeTransition))
	// AD 设计独立评测（Gitee #IL48ZS T11）：读八维视图与固定核对项；评审人落一条记录。
	// 程序项由服务端自己跑，请求体只带评审判断；分数/摘要/独立性一律从服务端读。
	m.HandleFunc("GET /api/artifacts/ad-evaluation", s.wrap(s.adEvaluationView))
	m.HandleFunc("POST /api/artifacts/ad-evaluation", s.wrap(s.adEvaluationRecord))
	// AD 构建后反查（Gitee #IL48ZS T12）：GET 现算证据矩阵，POST 落一条记录。
	// 行、计数与结论一律服务端按已授权契约与这一版代码重算，请求体只带案例与备注。
	m.HandleFunc("GET /api/artifacts/ad-traceback", s.wrap(s.adTracebackView))
	m.HandleFunc("POST /api/artifacts/ad-traceback", s.wrap(s.adTracebackRecord))
	// AD 三轮评测的案例登记与跨轮比较（Gitee #IL48ZS T13）：GET 读登记与轮次表，
	// POST 登记案例。摘要、是否用过、封存摘要一律服务端按账本内容算。
	m.HandleFunc("GET /api/artifacts/ad-eval-cases", s.wrap(s.adEvalCaseView))
	m.HandleFunc("POST /api/artifacts/ad-eval-cases", s.wrap(s.adEvalCaseRecord))
	m.HandleFunc("POST /api/ops/ledger/verify-consistency", s.wrap(s.verifyLedger))
	m.HandleFunc("GET /api/facts", s.wrap(s.facts))
	// v2.6：Agent 编排、构建、试跑、沉淀用例；知识库问题单
	m.HandleFunc("PUT /api/agents/{id}/flow", s.wrap(s.agentFlow))
	m.HandleFunc("POST /api/agents/{id}/build", s.wrap(s.agentBuild))
	m.HandleFunc("POST /api/agents/{id}/trial", s.wrap(s.agentTrial))
	m.HandleFunc("POST /api/agents/{id}/cases", s.wrap(s.agentCase))
	m.HandleFunc("POST /api/agents/{id}/kb/{idx}/dispatch", s.wrap(s.kbDispatch))
	// v2.5：真人验收台；#IL1ZDQ 新增 AI 协助预审与批量采纳
	m.HandleFunc("POST /api/units/{id}/verify/migration", s.wrap(s.startMigrationVerify))
	m.HandleFunc("GET /api/units/{id}/verify/migration", s.wrap(s.getMigrationVerify))
	m.HandleFunc("POST /api/checks/ai-review", s.wrap(s.checkAIReview))
	m.HandleFunc("POST /api/checks/batch-decide", s.wrap(s.checkBatchDecide))
	m.HandleFunc("POST /api/checks/{id}/decide", s.wrap(s.checkDecide))
	m.HandleFunc("POST /api/units/{id}/verify/browser", s.wrap(s.startBrowserVerify))
	m.HandleFunc("GET /api/units/{id}/verify/browser", s.wrap(s.getBrowserVerify))
	m.HandleFunc("GET /api/units/{id}/verify/browser/images/{digest}", s.wrap(s.readBrowserVerifyImage))
	m.HandleFunc("POST /api/units/{id}/verify/visual/waive", s.wrap(s.waiveVisualDiff))
	m.HandleFunc("POST /api/units/{id}/chat", s.wrap(s.verifyChat))
	// v2.6：pubsub 收发。/dapr/subscribe 是 sidecar 问订阅的地方；
	// /api/events/{topic} 是事件投递进来的地方。
	m.HandleFunc("GET /dapr/subscribe", s.daprSubscribe)
	m.HandleFunc("POST /api/events/{topic}", s.wrap(s.receiveEvent))
	m.HandleFunc("GET /api/events", s.wrap(s.receivedEvents))
	// ServeMux 里 /api/... 比 / 更具体，优先匹配，静态兜底不会抢接口。
	webDir := s.WebDir
	if webDir == "" {
		webDir = "web/dist"
	}
	m.Handle("/", spa(http.Dir(webDir)))
	runtime := s.wrap(s.servePBCRuntime)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if pbcRuntimeHost(r.Host) {
			runtime(w, r)
			return
		}
		// 即使在同一台机器上，业务域也不能借用用户的工作台会话写操作。
		if origin, err := url.Parse(r.Header.Get("Origin")); err == nil && pbcRuntimeHost(origin.Host) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "业务应用不能访问工作台接口"})
			return
		}
		m.ServeHTTP(w, r)
	})
}

// 请求上下文。
type reqCtx struct {
	Role        Role
	Signed      bool
	PBC         string
	ItemID      string
	AllowedActs []Act // 来自 ops 账本权限矩阵投影（nil 表示未注入，回落默认 workbenchActs）

	// units 是一次请求里已经读出来的单元登记。同一请求里「登记 + 单元事实」这类
	// 组合读取有好几处（权限、作用域、状态），登记账本每页几百条事实，
	// 每处都整本读一遍会让一个请求变成几百次状态往返（#161 验收超时的根因）。
	// 一个请求里登记账本只认第一次读到的样子：同一请求内的读取本来就是一份快照。
	units *store.UnitsView
}

// ErrUnitsLoadTimeout 表示一次请求内的登记账本读取超时，调用方据此回 503。
var ErrUnitsLoadTimeout = errors.New("单元登记读取超时，稍后重试")

// unitsDeadline 是一个请求里留给登记账本的读取时间。登记账本是整本读的，
// 账本越长读得越久；超过这个时限还读不完，宁可回 503 让页面稍后重试，
// 也不让一个请求挂在 open 的读上把其他请求一起拖住（#161 验收超时的根因）。
const unitsDeadline = 10 * time.Second

// unitRegistry 返回本请求的单元登记投影；第一次调用时读账，之后复用。
func (s *Server) unitRegistry(r *http.Request, c *reqCtx) (*store.UnitsView, error) {
	if c.units != nil {
		return c.units, nil
	}
	ctx, cancel := context.WithTimeout(r.Context(), unitsDeadline)
	defer cancel()
	uv, err := s.loadUnits(ctx)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, ErrUnitsLoadTimeout
		}
		return nil, err
	}
	c.units = uv
	return uv, nil
}

type handler func(http.ResponseWriter, *http.Request, reqCtx) error

// wrap 统一：取角色、取 pbc、错误映射。业务 handler 只管业务。
func (s *Server) wrap(h handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		role, signed := s.Sess.read(r)
		pbc := strings.TrimSpace(r.URL.Query().Get("pbc"))
		if pbc == "" {
			pbc = "fee" // 单 PBC 阶段的默认；多 PBC 时由前端显式带
		}
		// 监控与网关账本跨项目，通用单元入口无法逐条执行项目访问检查。
		if pbc == itemNumbersLog || pbc == store.ObservabilityLog || pbc == gatewayLog || strings.HasPrefix(pbc, "portal:") || strings.HasPrefix(r.PathValue("id"), "portal:") {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "单元不存在"})
			return
		}
		id := r.PathValue("id")
		// 通用入口不能用请求方提供的账本名绕过 Webhook 审计和 Agent 私有数据的授权。
		if strings.HasPrefix(pbc, "webhooks:") || strings.HasPrefix(id, "webhooks:") ||
			store.IsPrivateAgentLedger(pbc) || store.IsPrivateAgentLedger(id) ||
			store.IsShadowLedger(pbc) || store.IsShadowLedger(id) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": ErrForbidden.Error()})
			return
		}
		ctx := reqCtx{Role: role, Signed: signed, PBC: pbc, ItemID: id}
		if signed && s.Log != nil {
			acts, err := s.effectiveActsForRole(r.Context(), role)
			if err != nil {
				s.writeWrapError(w, r, role, err)
				return
			}
			ctx.AllowedActs = acts
		}
		err := s.checkRouteWorkspaceAccess(r, &ctx)
		if err == nil {
			err = s.checkDeletionFence(r, &ctx)
		}
		if err == nil {
			err = h(w, r, ctx)
		}
		if err != nil {
			s.writeWrapError(w, r, role, err)
		}
	}
}

func (s *Server) writeWrapError(w http.ResponseWriter, r *http.Request, role Role, err error) {
	// sidecar 失联不是「服务写错了」，是「现在读不到账本」（#55）：
	// 回 503 + retryable，客户端据此保留上一份投影、稍后自动重试，
	// 而不是把 500 当成账本坏了把页面清空。
	if errors.Is(err, dapr.ErrDown) {
		slog.Warn("bff", "path", r.URL.Path, "degraded", "dapr", "err", err)
		w.Header().Set("Retry-After", "2")
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"error":     dapr.FailHint(err),
			"detail":    err.Error(),
			"retryable": true,
			"degraded":  "dapr",
		})
		return
	}
	code := http.StatusInternalServerError
	if errors.Is(err, store.ErrAppendBusy) || errors.Is(err, store.ErrSnapshotChanged) ||
		errors.Is(err, errSpecConflict) || errors.Is(err, wf.ErrOrdinaryStartConflict) ||
		errors.Is(err, dapr.ErrConflict) || errors.Is(err, errDeletingConflict) {
		// 写入没成是「这会儿并发太高」，不是「账本坏了」，更不是「不存在」（#41）。
		code = http.StatusConflict
	} else if errors.Is(err, ErrForbidden) {
		code = http.StatusForbidden
	} else if errors.Is(err, errItemIdempotencyConflict) {
		code = http.StatusConflict
	} else if errors.Is(err, errRepoBaselineSource) {
		code = http.StatusBadGateway
	} else if errors.Is(err, errBadRequest) {
		code = http.StatusBadRequest
	} else if errors.Is(err, errNotFound) {
		code = http.StatusNotFound
	} else if errors.Is(err, errTooLarge) {
		code = http.StatusRequestEntityTooLarge
	} else if errors.Is(err, errModelNotAllowed) {
		// 白名单外的模型是可由页面纠正的选择错误（Gitee #IL2D3K）：回 422 与稳定错误码，
		// 而不是混进「请求不合法」的 400。
		code = http.StatusUnprocessableEntity
	} else if errors.Is(err, errAppendBusy) {
		code = http.StatusConflict
	} else if errors.Is(err, errUnitRegistrationChanged) {
		code = http.StatusConflict
	} else if errors.Is(err, errAgentSessionUnavailable) {
		// 「这个 Agent 现在不能直接对话」是可纠正的选择问题（模型未接入/已停用），
		// 回 409 与稳定错误码，比混进 500 更能说清该换一位还是先去启用（Gitee #IL2RJ3）。
		code = http.StatusConflict
	} else if errors.Is(err, errPrototypeRendererUnavailable) {
		code = http.StatusServiceUnavailable
	} else if errors.Is(err, errPrototypeSnapshotFailed) {
		code = http.StatusUnprocessableEntity
	} else if errors.Is(err, ErrUnitsLoadTimeout) {
		// 登记账本读太久：这是「这会儿读不到」，不是「请求写错了」（#161）。
		// 客户端据此保留上一份投影、稍后重试。
		code = http.StatusServiceUnavailable
	}
	slog.Warn("bff", "path", r.URL.Path, "role", role, "err", err)
	body := map[string]any{"error": err.Error()}
	// 会话入队把具体原因包在哨兵错误外面（哪一条附件、为什么），这里只回剥掉哨兵前缀的正文，
	// 否则用户只看到「请求内容超限」四个字，不知道该删哪份附件。
	if detail, ok := attachmentRejectionDetail(err); ok {
		body["error"] = detail
	}
	if errors.Is(err, errModelNotAllowed) {
		body["code"] = "MODEL_NOT_ALLOWED"
	}
	// 冲突与「登记读超时」都可以刷新后重试；503 里其它原因（渲染器不可用）不承诺重试。
	if code == http.StatusConflict || errors.Is(err, ErrUnitsLoadTimeout) {
		body["retryable"] = true
	}
	writeJSON(w, code, body)
}

var (
	errBadRequest = errors.New("请求不合法")
	errNotFound   = errors.New("不存在")
	errTooLarge   = errors.New("请求内容超限")
	// errAppendBusy 是「两边账本都被别的事实推了一把，重试也不算数」：回 409 + retryable，
	// 让页面重读一遍再提交，而不是把攒出来的内部提示直接抛给人看。
	errAppendBusy = errors.New("账本正在被其他操作更新，请刷新后重试")
)

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// spa 托管 Vite 产物，并对「前端路由」回落到 index.html。
//
// 为什么需要回落：页面路由（/plan、/verify 等）在服务端没有对应文件，
// 直接 404 会让刷新页面变成白屏。判据是「路径里有扩展名」——
// 有扩展名的是静态资源，没有的是前端路由。
//
// 例外是 /api/ 前缀：那是接口，不是前端路由。拼错的路由、用错方法的接口
// 必须如实回 404 / 405，而不是回 200 + 首页——否则客户端 if (resp.ok) 会进成功
// 分支再解析 HTML 失败，错误信息离真正的「接口不存在」很远（宪法 II：拒绝要说得清）。
//
// 缓存策略：入口 index.html 不带内容哈希，服务升级重启后若被浏览器沿用缓存，会继续加载
// 旧版前端 bundle（引起新后端/旧前端错配甚至渲染报错白屏）；因此 /、/index.html 及
// SPA 前端路由回落显式下发禁缓存头，/assets/* 等带内容哈希的静态资源维持默认缓存。
func spa(root http.FileSystem) http.Handler {
	files := http.FileServer(root)
	serveIndex := func(w http.ResponseWriter, r *http.Request) {
		idx, err := root.Open("index.html")
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer idx.Close()
		w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
		w.Header().Set("Pragma", "no-cache")
		http.ServeContent(w, r, "index.html", time.Time{}, idx)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if p == "/" || p == "/index.html" {
			serveIndex(w, r)
			return
		}
		if strings.Contains(path.Ext(p), ".") {
			files.ServeHTTP(w, r)
			return
		}
		// 接口路由到这里说明没匹配上：是「不存在」，不是前端页面。
		if p == "/api" || strings.HasPrefix(p, "/api/") {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "不存在：接口 " + p + " 没有对应路由"})
			return
		}
		serveIndex(w, r)
	})
}

// ---------- 视图 ----------

// Task 是 backlog 行在前端的样子。字段名沿用原型，前端布局不用改。
type Task struct {
	ID        string       `json:"id"`
	Title     string       `json:"t"`
	PT        int          `json:"pt"`
	St        string       `json:"st"`
	Owner     string       `json:"owner"`
	Kind      string       `json:"kind"`
	Parent    string       `json:"parent,omitempty"`
	PBC       string       `json:"pbc"`
	Type      string       `json:"type"`
	Mode      string       `json:"mode"`
	Env       string       `json:"env"`
	Run       string       `json:"run"`
	Step      int          `json:"step"`
	Steps     []store.Step `json:"steps,omitempty"`
	Version   string       `json:"version,omitempty"`
	Tag       string       `json:"tag,omitempty"`
	URL       string       `json:"url,omitempty"`
	By        string       `json:"by,omitempty"`
	Blocked   string       `json:"blocked,omitempty"`
	BlockedBy string       `json:"blockedBy,omitempty"`
	Failed    string       `json:"failed,omitempty"`
	At        string       `json:"at,omitempty"`
	Accept    []string     `json:"accept,omitempty"`
	Data      []string     `json:"data,omitempty"`
	DependsOn []string     `json:"dependsOn,omitempty"`
	AcceptBy  string       `json:"acceptBy,omitempty"`
	ComplyBy  string       `json:"complyBy,omitempty"`
	// Admit 是入口准入的最近一次结论：页面据此挂 waiver 黄条或拒单三行。
	Admit  *store.AdmitInfo `json:"admit,omitempty"`
	Repair *store.RepairRef `json:"repair,omitempty"`
}

func toTask(it *store.Item) Task {
	return Task{
		ID: it.ID, Title: it.Title, PT: it.PT, St: it.St, Owner: it.Owner, Kind: it.Kind,
		Parent: it.Parent,
		PBC:    it.PBC, Type: it.Type, Mode: it.Mode, Env: it.Env, Run: it.Run, Step: it.Step,
		Steps: it.Steps, Version: it.Version, Tag: it.Tag, URL: it.URL, By: it.By,
		Blocked: it.Blocked, BlockedBy: it.BlockedBy, Failed: it.Failed, At: it.At,
		Accept: it.Accept, Data: it.Data, DependsOn: it.DependsOn, AcceptBy: it.AcceptBy, ComplyBy: it.ComplyBy,
		Admit: it.Admit, Repair: it.Repair,
	}
}

// 列表和详情复用来源摘要，页面用同一份事实投影判断正文提示。
type taskWithSource struct {
	ClauseIDs  []string `json:"clauseIds,omitempty"`
	ProtoPages []string `json:"protoPages,omitempty"`
	Task
	Source *itemSourceSummary `json:"source,omitempty"`
}

type itemSourceSummary struct {
	Kind string `json:"kind"`
	// Provider 让需求池来源列说清是哪一家（i3 本机 / GitLab / GitHub），
	// 而不是只给一个编号（Gitee #IL2RJ4）。
	Provider string  `json:"provider,omitempty"`
	Repo     string  `json:"repo,omitempty"`
	Number   string  `json:"number,omitempty"`
	URL      string  `json:"url,omitempty"`
	State    string  `json:"state,omitempty"`
	Reason   *string `json:"reason,omitempty"`
	// Backlog 是「这条工作项由哪一版已确认草稿的哪条 Story 生成」（Gitee #IL46D0），
	// 页面据此说清依据；人工建单与 issue 同步的工作项没有这一段。
	Backlog *store.ItemBacklogRef `json:"backlog,omitempty"`
}

func toTaskWithSource(it *store.Item) taskWithSource {
	out := taskWithSource{Task: toTask(it), ClauseIDs: it.ClauseIDs, ProtoPages: it.ProtoPages}
	if src := it.Source; src != nil {
		out.Source = &itemSourceSummary{
			Kind: src.Kind, Provider: src.Provider, Repo: src.Repo,
			Number: src.Number, URL: src.URL, State: src.State, Reason: src.Reason,
			Backlog: src.Backlog,
		}
	}
	return out
}

func (s *Server) load(r *http.Request, pbc string) (*store.View, error) {
	return s.Log.LoadView(r.Context(), pbc)
}

// state 与 Agent 相关的读取在 v23.go：同一条 /api/state 路由，
// 但 v2.3 起还要把交付单元构成与门禁结论一并带上。

// NotifyChange 由事实日志在每次成功落链后回调，把「某个 PBC 变了」推给 SSE。
// 它不携带账本内容：订阅者收到后重新 GET 全量投影。
func (s *Server) NotifyChange(pbc string) {
	// 公开工作台事件无需知道受限审计账本何时追加；影子账本只服务对照读取。
	if strings.HasPrefix(pbc, "webhooks:") || pbc == agentInvocationsLog || pbc == uploadSecurityLedger || pbc == itemNumbersLog ||
		store.IsPrivateAgentLedger(pbc) || store.IsShadowLedger(pbc) {
		return
	}
	s.invalidateWorkerHistoryCache()
	s.publish(pbc, "fact.appended", nil)
}

// overview 返回当前单元的工作项、会话权限与交付进度。
func (s *Server) overview(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	v, err := s.load(r, c.PBC)
	if err != nil {
		return err
	}
	all := make([]Task, 0, len(v.Items))
	for _, it := range v.Items {
		all = append(all, toTask(effectiveTaskItem(v, it)))
	}
	head := ""
	if len(v.Commits) > 0 {
		head = v.Commits[0].No
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"role":  c.Role,
		"name":  roleNames[c.Role],
		"acts":  c.acts(),
		"pbc":   c.PBC,
		"items": all,
		"progress": map[string]any{
			"pbc":     c.PBC,
			"head":    head,
			"tags":    v.Tags,
			"commits": len(v.Commits),
		},
	})
	return nil
}

// tasks 为旧的只读客户端保留 tab=review，以便查询历史等待记录。
func (s *Server) tasks(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	tab := r.URL.Query().Get("tab")
	v, err := s.load(r, c.PBC)
	if err != nil {
		return err
	}
	out := make([]Task, 0, len(v.Items))
	for _, it := range v.Items {
		eff := effectiveTaskItem(v, it)
		if match(tab, c.Role, eff) {
			out = append(out, toTask(eff))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"tab": tab, "items": out})
	return nil
}

func match(tab string, role Role, it *store.Item) bool {
	switch tab {
	case "review":
		return it.Run == "waiting"
	case "mine":
		return it.By == string(role)
	default: // todo
		return it.Owner == string(role) && it.St != "done" && it.Run != "waiting" && it.Run != "published"
	}
}

// createTask 建一条 backlog。人或飞书卡片都走这里——同一张表。
func (s *Server) createTask(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActBacklog); err != nil {
		return err
	}
	var in taskCreation
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in); err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	it, err := in.item(c.PBC, c.Role)
	if err != nil {
		return err
	}
	op, err := userItemOperation(r, c, "manual", it)
	if err != nil {
		return err
	}
	s.unitRegistryMu.Lock()
	defer s.unitRegistryMu.Unlock()
	units, err := s.loadUnits(r.Context())
	if err != nil {
		return err
	}
	// 旧调用省略 pbc 时仍可写入已登记的 fee。单元账本里的历史事实不足以证明单元仍有效。
	if !slices.ContainsFunc(units.Units, func(unit store.Unit) bool { return unit.ID == c.PBC }) {
		if strings.TrimSpace(r.URL.Query().Get("pbc")) == "" {
			return fmt.Errorf("%w：请选择交付单元（需要 ?pbc=<单元 id>）", errBadRequest)
		}
		return fmt.Errorf("%w：单元 %s 不存在", errNotFound, c.PBC)
	}
	id, _, err := s.appendTask(r.Context(), store.ItemCreated{Item: it}, op, units)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": id})
	return nil
}

type taskCreation struct {
	Title    string   `json:"title"`
	Type     string   `json:"type"`
	Env      string   `json:"env"`
	Mode     string   `json:"mode"`
	Accept   []string `json:"accept"`
	Data     []string `json:"data"`
	AcceptBy string   `json:"acceptBy"`
	ComplyBy string   `json:"complyBy"`
}

func (in taskCreation) item(unit string, role Role) (store.Item, error) {
	in.Title = strings.TrimSpace(in.Title)
	if in.Title == "" || len([]rune(in.Title)) > 80 {
		return store.Item{}, fmt.Errorf("%w：标题必填且不超过 80 字", errBadRequest)
	}
	if in.Type == "" {
		in.Type = "feature"
	}
	if in.Env == "" {
		in.Env = "test"
	}
	if in.Mode == "" {
		in.Mode = "fast"
	}
	// 准入输入随建单一起落账。它们此时可以空——准入是「发起交付」那道门的事，
	// 不是建单的门：需求池允许先记下一句要做什么，再回头补口径。
	// 但写了就要看得见，所以原样进事实，不在这里悄悄丢掉。

	return store.Item{
		Title: in.Title, PT: 3, St: "todo", Owner: "—", Kind: "Story",
		PBC:  unit,
		Type: in.Type, Mode: in.Mode, Env: in.Env, Run: "idea",
		Accept: in.Accept, Data: in.Data,
		AcceptBy: strings.TrimSpace(in.AcceptBy), ComplyBy: strings.TrimSpace(in.ComplyBy),
		By: string(role),
	}, nil
}

// appendTask 共用需求池的编号与 CAS；调用方先完成权限及各入口的写入前置判断。
func (s *Server) appendTask(ctx context.Context, it store.ItemCreated, op itemNumberOperation, units *store.UnitsView) (string, bool, error) {
	floor, err := s.historicalItemNumber(ctx, it.PBC, units)
	if err != nil {
		return "", false, err
	}
	it.ID, err = s.reserveItemNumber(ctx, op, floor, manualItemNumberLimit)
	if err != nil {
		return "", false, err
	}
	it.At = time.Now().Format("01-02 15:04")
	for range itemNumberAttempts {
		facts, err := s.Log.Load(ctx, it.PBC)
		if err != nil {
			return "", false, err
		}
		fact, exists := createdItemFact(facts, op.id)
		if !exists {
			fact, err = s.Log.AppendOp(ctx, it.PBC, op.id, store.FactItemCreated, op.actor, it,
				store.AppendCondition{AfterSeq: len(facts)})
			if errors.Is(err, store.ErrSnapshotChanged) {
				continue
			}
			if err != nil {
				return "", false, err
			}
		}
		var saved store.Item
		if err := json.Unmarshal(fact.Payload, &saved); err != nil {
			return "", false, err
		}
		if !exists {
			s.publish(it.PBC, "item.created", map[string]any{"id": saved.ID, "title": saved.Title})
		}
		return saved.ID, !exists, nil
	}
	return "", false, store.ErrAppendBusy
}

func (s *Server) getItem(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	// 详情页要显示失败原因：先对账，别让「执行中」一直挂着（#53）。
	v, err := s.loadState(r, c.PBC)
	if err != nil {
		return err
	}
	it, ok := v.Items[c.ItemID]
	if !ok {
		return fmt.Errorf("%w：%s", errNotFound, c.ItemID)
	}
	// 事实流：把该 item 相关的事实按时间给出。
	// payload 只给摘要（标量字段），不给正文——制品的代码、文档正文不进这个出口。
	facts, err := s.Log.LoadItemFactSummaries(r.Context(), c.PBC, c.ItemID)
	if err != nil {
		return err
	}
	var fs []store.Fact
	for _, f := range facts {
		redactBacklogFactSummary(f.Type, f.Payload)
		// 评审正文可能超过索引长度上限。只为判定取投影中的原文，不回填到摘要出口。
		var evidence any = f.Payload
		if f.Type == store.FactItemNote && f.Payload["text"] == nil {
			for _, note := range it.Notes {
				if note.Seq == f.Seq {
					evidence = note
					break
				}
			}
		}
		raw, err := json.Marshal(evidence)
		if err != nil {
			return err
		}
		fs = append(fs, store.Fact{Seq: f.Seq, Type: f.Type, Actor: f.Actor, At: f.At, Payload: raw})
	}
	ledger, err := s.itemStatusFromFacts(r.Context(), v, fs)
	if err != nil {
		return err
	}
	// 生成凭据须逐条核对原始哈希，不能用标量摘要替代原件。
	ledger.noGenerationProof = true
	for _, f := range ledger.registry {
		if f.Type == store.FactBacklogGenerationGuard {
			var proof store.AppendProof
			if json.Unmarshal(f.Payload, &proof) == nil && proof.Ledger != "" && proof.Ledger != c.PBC && proof.Ledger != s.Log.Ledger(c.PBC) {
				continue
			}
			ledger.noGenerationProof = false
			ledger.facts, err = s.Log.Load(r.Context(), c.PBC)
			if err != nil {
				return err
			}
			break
		}
	}
	reviewRunning, reviewStage := s.getReviewState(c.PBC, it.ID)
	eff := s.applyLiveReviewState(c.PBC, effectiveTaskItem(v, it))
	status := itemStatus(ledger, eff, c)
	guidance := s.buildItemGuidance(r, ledger, eff, status)
	notes := it.Notes
	if notes == nil {
		notes = []store.ItemNote{}
	}
	out := map[string]any{
		"item":          toTaskWithSource(eff),
		"facts":         facts,
		"status":        status,
		"guidance":      guidance,
		"notes":         notes,
		"reviewRunning": reviewRunning,
		"reviewStage":   reviewStage,
		"autoRework":    s.isAutoReworkEnabled(c.PBC, it.ID),
	}
	if href := s.goalBacklogBacklink(w, r, c, ledger.units, it); href != "" {
		out["conversationHref"] = href
	}
	if it.Repair != nil {
		out["repairInputs"] = map[string]any{
			"accept": it.Accept, "data": it.Data, "acceptBy": it.AcceptBy, "complyBy": it.ComplyBy,
			"reasons": domain.Admit(s.admitInput(v, it)).Reasons,
		}
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

// factScalars 抽事实 payload 里的标量字段。
//
// 事实的正文有时是整份制品（代码树、文档正文），原样返回既臃肿又不该进这个出口；
// 但「测试几条过、digest 是什么、部署在哪」这些结论必须能就地核对，
// 否则账本只是「发生过什么」的目录，看不出「到底发生了什么」。
func factScalars(raw json.RawMessage) map[string]any { return store.FactScalars(raw) }

// runItem 发起一条 backlog 的交付。
//
// 这里最关键的一行是 InstanceID = itemID：Dapr 对同一实例重复 start 返回 409，
// 这就是「同一 backlog 不许并发跑」的锁，不需要自己实现。
func (s *Server) runItem(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	return s.runItemWithHook(w, r, c, nil)
}

func (s *Server) runItemWithHook(w http.ResponseWriter, r *http.Request, c reqCtx, onStarted func(inst string)) error {
	if err := c.require(ActBuild); err != nil {
		return err
	}
	var runIn struct {
		AutoRework *bool `json:"autoRework"`
	}
	if r.Body != nil {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&runIn); err != nil && !errors.Is(err, io.EOF) {
			return fmt.Errorf("%w：%v", errBadRequest, err)
		}
	}
	s.unitRegistryMu.Lock()
	defer s.unitRegistryMu.Unlock()
	units, err := s.unitRegistry(r, &c)
	if err != nil {
		return err
	}
	if _, removed := units.Removed[c.PBC]; removed {
		return fmt.Errorf("%w：单元 %s 已作废", errNotFound, c.PBC)
	}
	v, err := s.load(r, c.PBC)
	if err != nil {
		return err
	}
	it, ok := v.Items[c.ItemID]
	if !ok {
		return fmt.Errorf("%w：%s", errNotFound, c.ItemID)
	}
	if it.SpecDelivery != nil {
		if err := explicitSpecScope(r); err != nil {
			return err
		}
		if it.SpecDelivery.Stage != domain.SpecDraft || it.SpecDelivery.Instance != "" || it.Tag != "" {
			return fmt.Errorf("%w：仅可发起未启动的规格草稿", errSpecConflict)
		}
		if change := it.SpecDelivery.CodeChange; change != nil && change.Mode == domain.CodeRepair &&
			(!v.CodeBaseMatches(*it.SpecDelivery) || !v.RepairFailureCurrent(it)) {
			return fmt.Errorf("%w：HEAD、补丁草稿或失败判定变化，请重新确认补丁", errSpecConflict)
		}
	} else if err := wf.CheckOrdinarySpecRun(v, it); err != nil {
		return err
	}
	// running 只说明发起过；失败的那一轮要当场对账掉，否则人永远等不到重跑（#53）。
	if it.Run == "running" || it.Run == "waiting" {
		return fmt.Errorf("%w：%s 已在执行中（run=%s）", errBadRequest, c.ItemID, it.Run)
	}
	// 已发布的不许再跑：原型只给 blocked 提供「重新发起」，
	// 已上线的工作项要变更就得开新的工作项，否则账本里会出现
	// 「同一项发布了两个 tag」这种无法回溯的歧义。
	if it.Run == "published" {
		return fmt.Errorf("%w：%s 已发布（%s），如需变更请新建工作项", errBadRequest, c.ItemID, it.Tag)
	}
	// failed 可以重跑：上一轮为什么失败写在 item.run.failed 里，重跑开新一轮，旧事实不删（#53）。
	if it.Kind != "Story" || len(it.Steps) == 0 {
		return fmt.Errorf("%w：%s 不是可执行的工作项", errBadRequest, c.ItemID)
	}
	if v.RepairCheckPassed(it) {
		return fmt.Errorf("%w：验收项 %s 已通过，如需继续修复请重新登记失败", errBadRequest, it.Repair.Check)
	}

	// 入口准入：硬项不过就停在这里，不落 item.run.started、不调 sidecar。
	// 与宪法 V「越权不留事实」同一条道理——被拒的发起不该留下半条链，
	// 否则账本里会出现一条「跑过」却没有任何步骤的事实指向不存在的执行。
	adm := domain.Admit(s.admitInput(v, it))
	// 只有已确认的 Backlog 版本可以进入代码执行（#160）：确认之后又保存了修订，
	// 说明人还在改口径，执行要等新版本再确认。与下面那条拦截同一条路径。
	if reason, err := s.backlogUnconfirmed(r, it.PBC, *it); err != nil {
		return err
	} else if reason != nil {
		adm.Pass = false
		for _, text := range reason {
			adm.Reasons = append(adm.Reasons, domain.AdmitCheck{
				Key: "backlog:confirmed", Label: "Backlog 版本", Hard: true, Verdict: "fail",
				Detail:  text,
				Missing: text,
				// 核对不过的原因已经写在 Missing 里，不再给一句笼统的「去点确认」。
				Ask: "项目创建者/PA",
				Fix: "在 Backlog 草稿里逐项处理核对清单，再点确认",
			})
		}
	}
	// 还有没答复的阻塞待确认项时，口径本身没定，准入判得再齐也只是在一套猜测上判：
	// 这里直接拦下，理由落成一块准入缺口，与硬项被拒同一条路径、同样不留半条链（#159）。
	// 只拦点到这次执行验收口径的待确认项：别把某一处口径拖成全项目一起等。
	if conflicts, err := s.backlogBlockingConflicts(r, it.PBC, *it); err != nil {
		return err
	} else if len(conflicts) > 0 {
		adm.Pass = false
		for _, conflict := range conflicts {
			adm.Reasons = append(adm.Reasons, domain.AdmitCheck{
				Key: "conflict:" + conflict.ID, Label: "待确认项", Hard: true, Verdict: "fail",
				Detail:  conflict.Reason,
				Missing: fmt.Sprintf("阻塞待确认项 %s（%s）还没有答复", conflict.ID, conflict.Rule),
				Ask:     "项目创建者/PA",
				Fix:     fmt.Sprintf("先在 Backlog 待确认项里答复 %s（PRD「%s」与 AT「%s」口径不同）再发起执行", conflict.ID, conflict.PRD.Text, conflict.AT.Text),
			})
		}
	}
	if !adm.Pass {
		reasons := admissionReasons(adm)
		// 拒绝也要留痕：账本记「谁在什么时候被哪几项挡住」，页面才解释得清。
		if _, err := s.Log.Append(r.Context(), c.PBC, store.FactItemAdmitRejected, c.Role.String(),
			map[string]any{"id": it.ID, "reasons": reasons, "by": c.Role.String()}); err != nil {
			return err
		}
		s.publish(c.PBC, "item.admit.rejected", map[string]any{"id": it.ID})
		return fmt.Errorf("%w：%s 入口准入没过\n%s", errBadRequest, it.ID, strings.Join(reasons, "\n"))
	}
	// 软项不过放行，但把「哪项没补」落成事实，页面顶部挂黄条——
	// 别把自己卡死，也别假装五项都判过了。
	//
	// 落账放在实例真的起来之后（见下）：409 锁冲突或 sidecar 启动失败时，
	// 这次发起并没有发生，账本里就不该留一条「被准入放行」。

	// Ledger 跟着工作项走：工作项落到哪个进程执行是 Dapr 决定的，
	// 账本前缀必须由发起方带过去，不能由执行方自己猜。
	in := wf.Input{ItemID: it.ID, PBC: it.PBC, Title: it.Title, Type: it.Type, Env: it.Env, Mode: it.Mode,
		Ledger: s.Log.Prefix(), Unit: &wf.UnitInfo{ID: it.PBC, Name: it.PBC, Kind: string(domain.KindPBC)}}
	for _, unit := range units.Units {
		if unit.ID == in.PBC {
			in.Unit = &wf.UnitInfo{ID: unit.ID, Name: unit.Name, Kind: unit.Kind, AgentID: unit.AgentID, Profile: unit.Profile}
			break
		}
	}
	if it.SpecDelivery != nil {
		repair := it.SpecDelivery.CodeChange != nil && it.SpecDelivery.CodeChange.Mode == domain.CodeRepair
		if in.PBC != c.PBC || in.Unit.Kind != string(domain.KindPBC) || (in.Unit.Profile != "" && !repair) {
			return fmt.Errorf("%w：单元登记已不符合规格试点条件", errSpecConflict)
		}
		return s.startSpecDelivery(w, r, c, in, it.SpecDelivery, adm)
	}
	// 实例号 = 账本前缀 + 单元 + 工作项。单元必须进来：不同单元下
	// 各有一份 US-01 是常态，只带工作项号会让两份工作项抢同一个实例。
	inst := s.instanceID(c.PBC + "_" + it.ID)
	claim := &wf.OrdinaryStart{OpID: fmt.Sprintf("%s/ordinary/%d", inst, v.Seq+1), By: c.Role.String(),
		Waivers: adm.Waivers, AfterSeq: v.Seq}
	in.OrdinaryStart = claim
	if it.Repair == nil {
		// 普通 Story 交付开启前置 Spec Kit 阶段，严格按 STEP 1~3 落盘真实产出并同步 GitLab（#IL2326）。
		in.RunSpecStages = true
	}
	if isDAGWorktreeRun(r.Context()) || s.storyHasActiveWorktreeBatch(c.PBC, it.ID) || s.unitHasActiveWorktreeBatch(c.PBC) {
		// DAG Worktree 批次中的 Story 将经由特性分支 + PR + Merge Queue 合入 main，禁止验证收口阶段直推 main（#IL2BP8）。
		in.SkipDirectMainSync = true
	}
	if it.Repair != nil || it.Version != "" || it.Blocked != "" || it.Failed != "" {
		// 修复或整改重跑必须使用本轮独立的 claim.OpID 作为步骤幂等前缀，
		// 避免命中首轮交付的 <inst>/0..5 幂等键导致重跑跳过真实生成/测试/构建（#IL1Y69）。
		in.RepairStart = &wf.RepairStart{OpID: claim.OpID, By: claim.By, Waivers: claim.Waivers}
	}
	err = s.Dapr.StartWorkflow(r.Context(), s.Comp, s.wfName(), inst, in)
	if errors.Is(err, dapr.ErrConflict) {
		return fmt.Errorf("%w：%s 已有一个未结束的实例", errBadRequest, c.ItemID)
	}
	if err != nil {
		return err
	}
	started, err := wf.RecordOrdinaryStart(r.Context(), s.Log, v, in)
	if err != nil {
		return err
	}
	if !started {
		return fmt.Errorf("%w：工作项 %s 未取得启动凭据", wf.ErrOrdinaryStartConflict, it.ID)
	}
	if runIn.AutoRework != nil {
		s.setItemAutoRework(c.PBC, it.ID, *runIn.AutoRework)
	} else {
		s.clearItemAutoRework(c.PBC, it.ID)
	}
	s.clearAutoReworkDedup(c.PBC, it.ID)
	// 单 Story 重新发起交付时，主动清理该项残留的无 PR 过期 failed Merge Queue 条目，
	// 避免重跑过程中页面继续显示过期「合入失败」（#IL2D9H）。
	s.storyDAGMu.Lock()
	mq := s.mergeQueue
	s.storyDAGMu.Unlock()
	if mq != nil {
		mq.RemoveStaleFailed(c.PBC, it.ID)
	}
	if onStarted != nil {
		onStarted(inst)
	}
	s.publish(c.PBC, "item.admitted", map[string]any{"id": it.ID, "waivers": len(adm.Waivers)})
	s.publish(c.PBC, "item.run.started", map[string]any{"id": it.ID})
	writeJSON(w, http.StatusAccepted, map[string]any{
		"id":         it.ID,
		"instance":   inst,
		"autoRework": s.isAutoReworkEnabled(c.PBC, it.ID),
	})
	return nil
}

// setRole 切换会话角色。角色是会话级的，不写进账本。
func (s *Server) setRole(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	var in struct {
		Role string `json:"role"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&in); err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	nr := Role(in.Role)
	if !nr.Valid() {
		return fmt.Errorf("%w：未知角色 %q", errBadRequest, in.Role)
	}
	acts := workbenchActs
	if s.Log != nil {
		var err error
		acts, err = s.effectiveActsForRole(r.Context(), nr)
		if err != nil {
			return err
		}
	}
	s.Sess.Issue(w, nr)
	writeJSON(w, http.StatusOK, map[string]any{"role": nr, "name": roleNames[nr], "acts": acts, "signed": true})
	return nil
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	body := map[string]any{"ok": true, "time": time.Now().UTC().Format(time.RFC3339)}
	if s.Pubsub != nil {
		body["pubsub"] = s.Pubsub
	}
	// health 要真的读一次账本（#55）：以前它只回 ok:true，sidecar 挂了也说自己健康，
	// 前置检查、编排入口、e2e 的「起没起」判断全被这一句骗过去。
	d := s.checkDapr(r.Context())
	body["dapr"] = d
	if d["ok"] != true {
		body["ok"] = false
		writeJSON(w, http.StatusServiceUnavailable, body)
		return
	}
	writeJSON(w, http.StatusOK, body)
}

// checkDapr 探一次账本读：读 headKey 那一格就够（不拉整本账）。
// 探不到时给出 retryable 与一句人话，好让前端挂黄条、e2e 中止而不是继续跑。
func (s *Server) checkDapr(ctx context.Context) map[string]any {
	out := map[string]any{"ok": true}
	if s.Dapr == nil || s.Log == nil {
		out["checked"] = false
		out["detail"] = "未配置 Dapr 客户端或账本，跳过探测"
		return out
	}
	out["checked"] = true
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	// 读一个一定存在的键：账本前缀本身不带 pbc 也会有一格 head；
	// 不存在返回空也不报错——那说明 sidecar 是通的。
	if _, _, err := s.Dapr.GetState(ctx, s.Log.StateStore(), "__health_probe__"); err != nil {
		out["ok"] = false
		out["retryable"] = true
		out["detail"] = dapr.FailHint(err) + "：" + err.Error()
	}
	return out
}

// CheckPubsubWiring 对比 sidecar 的 app-port 与本进程端口。
//
// 为什么要显式校验：sidecar 由 docker-compose 固定 --app-port=8080，
// 事件也只会投到那个端口。把业务进程换个端口起（比如 8090）时，
// 工作流照样能跑（gRPC 由本进程外连）、但 pubsub 一条也收不到——
// 验收脚本只会报「收到 0 条」，看不出根因。把它算成一条结构化结论，
// 启动时打日志、/api/health 带出去，省一次排查。
//
// 读不到 sidecar 元数据时不判红（ok=true, checked=false）：
// 「没配 sidecar」和「配错了」是两件事，不能混成一条告警。
func (s *Server) CheckPubsubWiring(ctx context.Context) map[string]any {
	out := map[string]any{"localPort": s.LocalPort, "checked": false, "ok": true}
	if s.LocalPort == 0 {
		out["detail"] = "本进程监听端口未知（ADDR 里没有端口），跳过投递地址校验"
		return out
	}
	if s.Dapr == nil {
		out["detail"] = "未配置 Dapr 客户端，跳过投递地址校验"
		return out
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	ac, err := s.Dapr.AppConnection(ctx)
	if err != nil {
		out["detail"] = "读不到 sidecar 元数据，无法校验 pubsub 投递地址：" + err.Error()
		return out
	}
	out["checked"] = true
	out["sidecarAppPort"] = ac.Port
	out["sidecarAddress"] = ac.Address
	if strings.TrimSpace(ac.AppID) != "" {
		out["sidecarAppID"] = ac.AppID
		if s.AppID() == "" {
			s.SetAppID(ac.AppID)
		}
	}
	out["ok"] = ac.Port == s.LocalPort
	if ac.Port == s.LocalPort {
		out["detail"] = fmt.Sprintf("sidecar 的 app-port=%d，与本实例一致", ac.Port)
	} else {
		out["detail"] = fmt.Sprintf(
			"sidecar 的 app-port=%d，本实例监听 %d：pubsub 事件只会投到 %d，本实例一条也收不到。"+
				"让本实例监听 sidecar 的 app-port，或为本实例单独起一个 sidecar。",
			ac.Port, s.LocalPort, ac.Port)
	}
	return out
}

// PortOfAddr 从 ":8080" / "127.0.0.1:8080" 这类监听地址里取端口；取不到返回 0。
func PortOfAddr(addr string) int {
	_, value, err := net.SplitHostPort(addr)
	if err != nil {
		return 0
	}
	port, err := strconv.ParseUint(value, 10, 16)
	if err != nil {
		return 0
	}
	return int(port)
}

// ---------- SSE ----------

// stream 把事实变更推给时间线。它只推「有变化了」，不推账本内容——
// 前端收到通知后重新 GET，永远读到的是权威投影。
func (s *Server) stream(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	ch := make(chan string, 8)
	s.mu.Lock()
	s.subs[ch] = struct{}{}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.subs, ch)
		s.mu.Unlock()
	}()

	fmt.Fprint(w, "event: hello\ndata: {}\n\n")
	fl.Flush()

	keep := time.NewTicker(25 * time.Second)
	defer keep.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-keep.C:
			fmt.Fprint(w, ": keepalive\n\n")
			fl.Flush()
		case msg, ok := <-ch:
			if !ok {
				return
			}
			fmt.Fprintf(w, "event: change\ndata: %s\n\n", msg)
			fl.Flush()
		}
	}
}

// publish 通知所有 SSE 订阅者「某个 PBC 变了」。尽力而为：没人听就算了。
func (s *Server) publish(pbc, typ string, payload map[string]any) {
	b, _ := json.Marshal(map[string]any{"pbc": pbc, "type": typ, "data": payload})
	s.mu.Lock()
	for ch := range s.subs {
		select {
		case ch <- string(b):
		default: // 订阅者跟不上就丢，它下次重新 GET 会拿到全量
		}
	}
	s.mu.Unlock()

	// 在释放 s.mu 后先检查无人干预自动修复，再通知 Story DAG 调度器对账工作项终态，避免与 SSE 锁产生顺序环。
	s.onPublishedForAutoRework(pbc, typ, payload)
	s.onPublishedForStoryDAG(pbc, typ)
}

func (r Role) String() string { return string(r) }

func (s *Server) verifyLedger(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := opsAdminRole(c); err != nil {
		return err
	}
	var in struct {
		Ledger string `json:"ledger"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in) != nil || in.Ledger == "" {
		return fmt.Errorf("%w：缺少账本名", errBadRequest)
	}
	st := s.Log
	switch in.Ledger {
	case unitsLog, releasesLog:
		st = s.sharedLog()
	case "projects":
	default:
		if store.IsPrivateAgentLedger(in.Ledger) || store.IsShadowLedger(in.Ledger) {
			return ErrForbidden
		}
		uv, err := s.loadUnits(r.Context())
		if err != nil {
			return err
		}
		i := slices.IndexFunc(uv.Units, func(u store.Unit) bool { return u.ID == in.Ledger })
		if i < 0 {
			return errNotFound
		}
		if err := s.requireProjectAccess(r.Context(), uv.Units[i].Proj, c, false); err != nil {
			return err
		}
	}
	report, err := store.VerifyLedgerConsistency(r.Context(), st, in.Ledger, "")
	status := http.StatusOK
	if err != nil || !report.ByteEqual || !report.IndexEqual {
		status = http.StatusConflict
	}
	writeJSON(w, status, report)
	return nil
}
