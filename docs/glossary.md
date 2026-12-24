# 锦程 · 术语表

日期：2026-12-15 · 关联 [ADR-0001 产品命名](adr/0001-product-name-jincheng.md) · [README](../README.md) · [白皮书](whitepaper.md)

本表是**界面、文档、代码注释共用的唯一口径**。界面上的词以这里为准；这里没写的近义词不要新造。
「代码中的对应物」一栏都是本仓库里真实存在的符号（文件 + 行号指向当前 `main`），不是概念草图。
没有对应物的词，如实写「无」并说明原因。

---

## 一、产品与定位

| 词 | 中文名 | 一句话定义 | 代码中的对应物 |
|---|---|---|---|
| 锦程 | 产品名 | 本产品的正式名称，取自「锦绣前程」；对内对外都这样叫，不再用旧名「i3 构建工作台」。 | 界面文案：`web/src/App.vue:296-297` 顶栏、`web/index.html:6` 页面标题、`web/src/views/ConversationWorkspace.vue:1660` 对话台标题 |
| 智能应用工厂 | 对外说法 | 面向客户讲产品时用的说法，强调「按单元生产、按批次出厂」；与「锦程」是同一个东西，不是两个产品。 | 顶栏副标题 `web/src/App.vue:297`；README 标题。代码里没有同名字段 |
| 智能应用管理平台 | 对外说法（别名） | 客户更关心「管理」时的说法，与「智能应用工厂」同义，二选一即可。 | 无（纯对外措辞） |
| 平台员工 | 平台员工 | 平台自带的 7 名执行者（业务分析、原型、系统架构、全栈、代码评审、测试、运维），**不对外交付、不单独打 tag**。 | `domain.Agent.Product == false`（`internal/domain/agent.go:111`），名册见 `store.ProjectAgents`（`internal/store/agents.go:351`） |
| 交付 Agent | 交付 Agent 产物 | 随交付单元走四阶段、有评测集、能打 tag、**交付给客户**的 Agent。 | `domain.Agent.Product == true`（`internal/domain/agent.go:111`） |
| SuperAgent | 总协调 Agent | 对话工作台的唯一对话主体，负责调度其他 Agent；Worker 对人只读。 | `agentId == "superagent"`：`internal/bff/agent_session_agent.go:90`、`web/src/agentFactory.js:113` |

---

## 二、交付结构

| 词 | 中文名 | 一句话定义 | 代码中的对应物 |
|---|---|---|---|
| 交付单元 | 交付单元（Unit） | 一次交付的最小单位：一组需求、一组制品、一次验收、一个版本号绑在一起。只有 PBC 与 Agent 两种构成。 | `store.Unit`（`internal/store/agents.go:35`）、`domain.UnitKind`（`internal/domain/agent.go:14`）、事实 `unit.created`（`internal/store/facts.go:77`） |
| PBC | 可运行服务单元 | 交付物是一个能跑起来的微服务；合格判据是引用闭合、制品接受、镜像与代码树一致。**代码里叫 `pbc`，蓝图/需求侧文档也写作 PPC**——两者指同一个东西；契约字段名仍是 `pbc`，不改。 | `domain.KindPBC = "pbc"`（`internal/domain/agent.go:20`），展示名由 `UnitKind.Label` 给出（`:44`） |
| Agent 单元 | Agent 单元 | 交付物是一份可执行编排 + 评测集；没有独立进程，所以不部署、不填 URL。 | `domain.KindAgent = "agent"`（`internal/domain/agent.go:21`）；`Agent` 定义在 `internal/domain/agent.go:111` |
| 混合单元 | PBC + Agent | 服务与 Agent 一次 tag 锁两条产物。**新数据已不再产生**（`internal/bff/v23.go:449` 拒绝新建），只作为历史数据重放。 | `domain.KindHybrid = "hybrid"`（`internal/domain/agent.go:22`） |
| 工作空间 | 工作空间 | 只做归集的文件夹（按客户/园区或按团队），不承载交付语义。 | `store.Workspace`（`internal/store/projects.go:23`）、事实 `workspace.created`（`internal/store/facts.go:133`） |
| 项目 | 项目 | 一份 BRD + N 个交付单元的承接容器。 | `store.ProjectRow`（`internal/store/projects.go:57`）、事实 `project.created`（`internal/store/facts.go:135`） |
| BRD | 需求定义书 | 项目的输入文档，有版本线、可确认；确认后才允许拆 Backlog。 | `store.BRDVersion` / `store.ProjectBRD`（`internal/store/agents.go:277`）、事实 `brd.saved` / `brd.confirmed`（`internal/store/facts.go:78-79`） |
| 四阶段 | 方案 → 原型 → 构建 → 验证 | 单元内部固定的四个阶段；发布不在其中，发布是项目级动作。 | `web/src/components/Sidebar.vue:21-26`（`STAGES`） |
| 打 tag | 打 tag | 交付链路跑到最后一格「打 tag 进池」时由人动手；tag 是单元的整体凭据，只认 HEAD。 | 事实 `tag.created`（`internal/store/facts.go:47`）；`domain.CheckBlock` 决定能不能打（`internal/domain/verify.go:77`）；链路定义 `store.StepPlan`（`internal/store/project.go:517`） |
| 发布编排 | 发布编排 | 项目级动作：看就绪/阻塞、勾 tag、按批次上环境。 | `web/src/views/OrchView.vue:182`（页头）；投影 `store.ProjectReleases`（`internal/store/releases.go:100`） |
| 批次 | 发布批次 | 一次发布动作锁定的若干 tag 与 digest，生成后不可改；回滚以批次为单位，不允许只回一半。 | `store.ReleaseBatch`（`internal/store/releases.go:76`）、事实 `release.batch.created` / `release.batch.rolledback`（`internal/store/facts.go:181-182`） |

---

## 三、需求与执行

| 词 | 中文名 | 一句话定义 | 代码中的对应物 |
|---|---|---|---|
| Blueprint | 蓝图 | 模块名：管理本项目交付单元（PPC）清单、对外 API / 事件元数据与单元间依赖边（含环检测），为发布编排提供「先发谁」。入口在顶栏与侧栏同一个视图；发布编排按这张图**阻止**有环或依赖未上线的批次，没登记依赖时只写「判不了」（Gitee #IL2RJ5）。 | 视图 `web/src/views/BlueprintView.vue`（`App.vue` 的 `VIEWS.blueprint`）；事实 `blueprint.edge` / `blueprint.unit.meta`（`internal/store/blueprint.go`）；判断 `domain.BuildBlueprintPlan` / `domain.PlanBlueprintRelease` / `domain.ComposeBlueprintContract`（`internal/domain/blueprint*.go`） |
| AD 结构化 | AD 结构化契约 | 单元 AD 的**完整契约**（与蓝图的项目级摘要分工）：组件、对外 API 的入参/出参/错误码、事件载荷、数据模型实体与关系、依赖谁经哪个接口或事件。与 Markdown 同版本落账（`domain.Version.Structured`），Markdown 仍是一等正文。抽取只预填（`confirmed=false`）；**人确认且校验无阻断**才生效，否则回退 Markdown 并写清原因。AD 页结构视图显示四块计数、冲突与依赖核对（Gitee #IL2RJA）。 | 结构 `domain.ADContract`（`internal/domain/ad_structure.go`）、判定 `domain.ResolveADStructure` / `ValidateADContract` / `CheckADDependencies`；接口 `GET/PUT /api/artifacts/ad-structure`（`internal/bff/ad_structure.go`）；页面 `web/src/views/PlanView.vue` 的 `[data-testid="ad-structure"]` |
| Backlog | 需求池 / Backlog | 从已确认 BRD 生成的需求清单，含 Story / Task / 验收用例；有版本概念，「当前版本」只能由人显式设定。 | `domain.BacklogPlan`（`internal/domain/backlog_generation.go:97`）、`domain.BacklogDraft`（同文件 `:194`）、`domain.BacklogStory`（`:47`）、`domain.BacklogTask`（`:63`）；事实 `backlog.generation.requested`（`internal/store/backlog_generations.go:15`） |
| Backlog 清单 / 版本明细 | 清单 → 明细 | 构建页两级：清单一次一行列版本，点一行进明细；不是两个页面。 | `web/src/views/BuildView.vue:1263`（`backlog-list`）、`:1354`（`backlog-detail`） |
| 工作项 | 工作项（Item） | 可执行的最小排期单位，带执行链状态；Story/Task 都落在这一层。 | 事实 `item.created` / `item.run.started` / `item.waiting`（`internal/store/facts.go:52,62,64`） |
| 工作项五步 | Prepare/Specify → Clarify → Plan → Build → Verify | **人推进的那条轴**：每个 User Story 由内置 Agent 走完五步；中文名依次是「准备与规格 / 业务澄清 / 方案与任务 / 实现与评审 / 验收与打 tag」。键只进展示与归类，历史 `implement` / `review` / `tag` 等旧键按下表映射，账本原值不动。 | `domain.ItemStagePrepare` … `ItemStageVerify`（`internal/domain/item_stage.go:29-33`）、阶段定义表 `itemStageDefs`（同文件 `:52` 起）；`ItemGuidanceStage`（`internal/domain/item_guidance.go:31`） |
| 交付链路七步 | 机器链路 | **流水线跑到哪一格**：生成源码 → 收敛过期 → 原子提交 → 测试 → AI 代码评审 → 构建产物 → 打 tag 进池（最后一步是人）。它与「工作项五步」是两条轴，不互相替换；Build 步内部展示这条链。 | `store.StepPlan`（`internal/store/project.go:517`）；workflow 侧 `ActGenArtifacts` … `ActBuild`（`internal/wf/types.go:141-145`）、`internal/wf/spec_delivery.go:51` |
| Verify | 验证 / 验收与打 tag | 人按清单自己跑一遍判过不过；不过就提 bug。机器自检不算验收。 | `internal/domain/verify.go`（`Check` `:19`、`CheckBlock` `:77`）；页面 `web/src/views/VerifyView.vue`；事实 `check.defined` / `check.decided` / `defect.created`（`internal/store/facts.go:112-115`） |
| 门禁 | 门禁（Gate） | 发布前判据集合，三种答案：通过 / 未通过 / **判不了**。 | `domain.Gate`（`internal/domain/gates.go:14`）、`domain.GatesPass`（`:361`）、`domain.EvidenceGates`（`:193`） |
| 判不了 | Unknown | 能力未接入或证据不足时的答案；绝不算通过，页面不得画绿勾。处置按门禁安全级别分两类（与 [执行说明 · 预发/生产门禁与「判不了」口径](EXECUTION.md#预发生产门禁与判不了口径) 统一口径）：① **未接入能力 / 辅助校验门禁**（如原型还原视觉比对、未启用约定的符合规格、未登记蓝图依赖）`OK=true, Unknown=true`，**不阻塞**打 tag 或发布；② **强制准入 / 预发与生产安全门禁**（如预发/生产及严格测试环境的 Git 评审门禁、作业交付证据门禁）`OK=false, Unknown=true`，**安全优先阻塞（fail-closed）**，整批保留原发布状态。注：项目未绑定仓库属于前置条件明确未满足（`OK=false, Unknown=false`），直接报「未绑定仓库」，不归入「判不了」。 | `Gate.Unknown`（`internal/domain/gates.go:14` 起）、`domain.CheckCommit` / `domain.EvidenceGates`（同文件）、`bff.verifyReleaseGitReviews`（`internal/bff/release_review.go`）、`domain.CheckAIVerdictUnknown = "unknown"`（`internal/domain/verify.go:41`）、前端统一措辞 `UNKNOWN_TEXT`（`web/src/agentFactory.js:8`） |
| 事实账本 | 事实账本 | 只追加、哈希链、可回放的权威日志；界面状态一律由它重放得出。**账本按单元（`pbc` 字段）分线**，批次这类跨单元事实写主账本。 | `store.Fact`（`internal/store/facts.go:218`）、`store.Store.Append` / `AppendOp`（`internal/store/facts.go:380,385`）、跨线写入 `AppendShared`（`:371`） |
| 投影 | 投影 | 从事实重放出视图的纯函数；不持有真相、不做乐观更新。 | 例：`store.Project`（`internal/store/project.go:609`）、`store.ProjectUnits`（`internal/store/agents.go:166`）、`store.ProjectReleases`（`internal/store/releases.go:100`） |
| 会话 | 会话（Session） | 一次与人/Agent 的对话，绑定项目或单元；转录正文外置，账本只记指针与 digest。 | `domain.Session`（`internal/domain/session.go:6`）、`store.ProjectSession`（`internal/store/sessions.go:74`） |
| 派发 | 派发（Dispatch） | 给某个 Agent 的一次作业，有状态机与幂等键。 | `domain.Dispatch`（`internal/domain/dispatch.go:57`）、`domain.DispatchRequest`（`:25`） |
| 连接器 | 连接器（Connector） | 登记一个外部系统的接入事实：名称、类型、Base URL、凭据引用与掩码、声明能力。登记不等于接通；每个能力单独标注接入状态，凭据只存引用、前端只显示掩码。本单只做通用 HTTP 拉取契约，WorkBuddy 是其中一个 **未与真实服务验证** 的 profile（Gitee #IL2RJ7）。 | `store.Connector` / `store.ProjectConnectors`（`internal/store/connectors.go`）、事实 `connector.registered` / `connector.updated` / `connector.disabled` / `connector.tested`（同文件）；契约 `internal/connector/connector.go`；接口 `internal/bff/connectors.go`；页面 `web/src/views/ConfigView.vue` |
| 拉取契约 | 外部文档拉取契约 | 「给定 Base URL + 凭据 + 文档标识，取回 `{id, version, updatedAt, markdown}`」的最小 HTTP 约定：`GET {baseURL}{pullPath}`，`Authorization: Bearer <凭据>`；默认 `pullPath=/api/v1/documents/{id}`，可用登记字段或 `I3_CONNECTOR_PULL_PATH` 覆盖。幂等键是「外部文档 id + 外部版本号」，同一对重复拉取不新增 BRD 版本。 | `connector.DefaultPullPath` / `connector.Client.Fetch`（`internal/connector/connector.go`）；文档 `docs/CONNECTORS.md` |
| MCP 接入 | MCP 接入（MCP Access） | 方向与连接器相反：客户机上的 WorkBuddy 作为 MCP 客户端**出站**连到锦程的 `POST /mcp`（JSON-RPC 2.0 over HTTP，无状态、不做 SSE）。六个工具 `list_projects` / `list_brd_versions` / `get_brd_version` / `submit_brd_draft` / `get_brd_template` / `check_brd_template` 发现已有项目、体检模板并读写项目 BRD（不自动新建项目，提交只落草稿、不自动确认）。鉴权默认采用平台级全项目长期 Bearer 令牌（向下兼容存量单项目令牌），服务端只存 SHA-256 摘要与独立 `lastProject` 路由偏好键（状态存储），账本只有 id、作用域、备注、掩码、人与时间、吊销状态；幂等键是「mcp 通道 + 外部 id + 外部版本」（Gitee #IL367H / #IL5Q0M）。 | `internal/mcp/mcp.go`（协议层）、`internal/bff/mcp.go`（鉴权与工具实现）、`internal/store/mcp_tokens.go`（事实与投影）、`web/src/components/McpAccess.vue`（配置页）；文档 `docs/MCP.md` |
| 拍板 | 拍板（Decision） | 不可逆 / 判不了 / 越权时人做的决定，必须留证据。 | `domain.DecisionRecord`（`internal/domain/decision.go:184`）、`domain.DecisionRequest`（`:102`） |

---

## 四、用词禁区

- 界面文案里**不再出现**「i3 构建工作台」「i3 对话工作台」——旧产品名已废止。
- 代码标识（`i3-composer`、`cmd/i3-composer`、`i3_sess`、`i3/<unit>/<commit>` 交付分支、`i3-delivery` workflow 名）**照旧**，它们是契约，不是品牌；解释见 [ADR-0001](adr/0001-product-name-jincheng.md)。
- 「PPC」与「PBC」在代码与接口里是同一个东西，写文档时说明一次即可，**不要改字段名**。