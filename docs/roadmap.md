# 锦程 1.0 / 2.0 / 3.0 范围基线

日期：2026-12-16 · 关联 issue：[#IL2RJH](https://gitee.com/tombegin/i3-composer/issues/IL2RJH) · [术语表](glossary.md)

本文是**判断「某个需求属于哪一版、这一版算不算做完了」的唯一依据**。仓库里的 issue
按 Gitee milestone（标题 `1.0` / `2.0` / `3.0`）归版；平台内的版本视图只读这份同步结果，
不自己推一份口径。本文与里程碑不一致时，先改本文与里程碑，再改页面。

口径来自周会（2026-12 已定）：

| 版本 | 一句话范围 | 目标完成时间 |
|---|---|---|
| **1.0** | 快速开发与部署企业应用：专业团队能**快速开发应用与 Agent**，含开发、部署、模型网关 | 一年内（三者合计） |
| **2.0** | 扩展**企业集成**（ERP、监控）与**员工应用的发布 / 沙箱管理** | 同上 |
| **3.0** | 完善 **ITSM**、**PLANNER** | 同上 |

「一年内完成三个版本」是总量目标，不按版本各摊一年；上表不写逐版季度，是因为周会没定
逐版时间点，硬排一个只会在下一次周会上被推翻。里程碑的 `due_on` 是按上表顺序给的占位
顺序（1.0 先、3.0 后），**不是承诺日期**——页面上它只显示为「截止」，不参与任何完成判定。

---

## 1.0 快速开发与部署企业应用

**做什么**

- 专业团队（BA / PA / DA / SA）在同一个工作台上把一份 BRD 拆成交付单元，逐单元走完
  「方案 → 原型 → 构建 → 验证」，最后打 tag 进发布池。
- 应用与 Agent 两种交付物都覆盖：应用能真编译、真跑测试、真起进程预览；Agent 有编排、
  评测集与 digest 证据。
- 部署到测试 / SIT 环境，并能从发布编排按 tag 起批次、整批回滚。
- 模型网关可配、可按轮切换模型（模型服务本身在仓库外，接入状态单列）。
- 对话工作台能完成「建工作空间 → 建项目 → 建单元 → 建 Backlog → 启动交付」的主链路。

**不做什么**

- 不做多租户计费、不做面向最终用户的运行时门户（那是被交付的应用自己的事）。
- 不做 ERP / 监控等外部系统的业务级集成（留给 2.0；1.0 只做通用连接器与仓库/scm 这类
  开发链路上的集成）。
- 不做 ITSM、不做 PLANNER（留给 3.0）。
- 不做灰度放量（留给 2.0），发布只做整批上线与整批回滚。

**判定 1.0 完成的标志**（每一条都要有账本证据或真实执行证据，缺证据写「判不了」）

1. 一个新项目从空账本开始，不碰命令行，靠工作台走完「BRD → 单元 → 四阶段 → 打 tag」。
2. 至少一个 PBC 单元在 SIT 环境跑起来：部署事实（`deploy.succeeded`）、健康检查、
   可打开的预览 URL 三者都在。
3. 至少一个 Agent 单元打了 tag，评测结果在账本里可查。
4. 发布批次能整批上线、整批回滚，回滚有批次证据。
5. 仓库是需求与交付的一等来源：issue 能同步成需求池工作项，交付能推到 `i3/<unit>/<commit>`
   交付分支并开 PR。
6. 模型的接入状态在「配置」页如实显示（可用 / 未配置 / 不可用），不出现「假装能调」。

**当前仓库里已落地的能力（截至 `origin/main` `4ebd0ec`）**

| 能力 | 证据 | issue | 状态 |
|---|---|---|---|
| 对话工作台从零建工作空间 / 项目 / 单元 | `internal/bff/superagent_*.go`、单测 `superagent_tools_test.go` | #IL31O0 | 已合入 |
| 对话工作台附件与按轮模型切换 | `internal/bff/agent_session_attachments_test.go`、`agent_sessions.go` 的模型白名单 | #IL2D3O / #IL2D3K | 已合入 |
| Agent 工厂卡片显示当前任务、可与具体 Agent 对话 | `internal/bff/agent_session_agent.go`、`web/src/views/AgentView.vue` | #IL2RJ3 | 已合入 |
| 问题跟踪：平台缺陷与仓库 Issue 双向同步 | `internal/scm/issues.go`、`internal/bff/defect_issue.go`、`repo_issues.go` | #IL2RJ4 | 已合入 |
| BRD 评审 Agent（结构化意见、按版本失效） | `internal/bff/brd_review.go`、`web/src/views/BRDView.vue` | #IL2RJ8 | 已合入 |
| 蓝图：PPC 清单、API/事件元数据、依赖边与环检测 | `internal/domain/blueprint.go`、`internal/store/blueprint.go`、`internal/bff/blueprint.go` | #IL2RJ5 | 已合入 |
| Backlog 清单 → 明细两级、显式「设为当前版本」 | `internal/bff/backlog_current.go`、`web/src/views/BuildView.vue` | #IL2RJ9 | 已合入 |
| User Story 统一五步（Prepare → Verify） | 提交 `e0dc069` / `36c54ab`、`web/src/views/ItemView.vue` | #IL2RJC | 已合入 |
| Go / TypeScript 测试沙箱与发布环境执行 | `internal/pipeline/*_sandbox*.go`、`internal/pipeline/backlog_run_docker.go` | #IL0GDQ | 已合入 |
| 交付指标（项目创建 / 输入 / Backlog / 执行 / 人工验证） | `internal/bff/delivery_metrics.go`、`web/src/views/DeliveryMetricsView.vue`（提交 `b7099cc`） | #IL0GOZ | 已合入 |
| 版本视图与 issue milestone（本单） | `internal/domain/version_view.go`、`internal/bff/versions.go`、`docs/roadmap.md` | #IL2RJH | 本单交付 |

1.0 仍未完成、已经在 1.0 里程碑里的：AD 结构化（#IL2RJA）、单元级 PRD/AD/AT 的 AI 草稿
（#IL2RJF）、代码生成改 DDD（#IL2RJB）、发布环境状态与晋级（#IL2RJ0）、Super Agent 第二条
交付路径（#IL2RJD、#IL2IHE）、设备管理 Demo 端到端 Dogfood（#IL2RJG）、codegen 停机用例
在高负载下误红（#IL354J）、版本视图本身（#IL2RJH）。这些在平台上都还是 open。

> 「已合入」只写能在 `git log` 里找到、且 issue 在 Gitee 上是 `closed / 已完成` 的；
> 只找得到提交、issue 还开着的，写进「未完成」一栏。

---

## 2.0 扩展企业集成与员工应用

**做什么**

- 企业集成：把 ERP（凭证 / 科目 / 对账这类业务对象）、监控（指标 / 告警）接进来，让交付的
  应用与 Agent 能真的调外部系统，而不只是登记一个连接器名字。
- 员工应用的发布与沙箱管理：面向员工的应用发布、按人/按角色可见、沙箱隔离与回收。
- 团队工作空间：成员（人与 Agent）、统一 Issue / Agent 状态与外部工具集成位（#IL2RJE）。
- 灰度发布：批次按比例分批放量、逐批过健康门禁、可停在已放量比例（#IL2RJ2）。
- 运营入口：发布概况、成员角色与配置变更审计，风险动作单独授权（#IL2RJ6）。

**不做什么**

- 不改 1.0 的交付主链路语义（四阶段、tag、整批回滚）；2.0 只加「怎么放出去、怎么接外面」。
- 不做 ITSM 工单流转、不做 PLANNER 规划（留给 3.0）。
- 不把 ERP / 监控做成仓库内的实现：本仓库只做接入、登记与证据，业务逻辑在外部系统。

**判定 2.0 完成的标志**

1. 至少一个外部集成（ERP 或监控）走通「登记 → 凭据 → 真实调用 → 结果进账本」，
   调用失败有平台原文，且失败不伪造成功。
2. 员工应用能发布、能在沙箱里按人可见，沙箱生命周期有回收证据。
3. 灰度发布：一批能按比例分次放量、逐批过健康门禁，能停在中间比例，能整批回滚。
4. 运营页能回答「谁什么时候改了哪项配置」，风险动作有单独的授权痕迹。

**当前仓库里已落地的能力**

| 能力 | 证据 | issue | 状态 |
|---|---|---|---|
| 通用连接器登记与 WorkBuddy 拉取 BRD 草稿 | `internal/connector/connector.go`、`internal/bff/connectors.go`、`docs/CONNECTORS.md` | #IL2RJ7 | 已合入（见提交 `4ebd0ec`；ERP / 监控的业务级接入、员工应用沙箱都还没有） |
| 锦程侧 MCP 服务器（WorkBuddy 出站连入，读写 BRD） | `internal/mcp/mcp.go`、`internal/bff/mcp.go`、`docs/MCP.md` | #IL367H | 已合入（协议、鉴权、三工具与配置页；未与真实 WorkBuddy 联调，不做 SSE / OAuth / 多租户） |

2.0 剩下的部分在仓库里**没有实现**：仓库里找不到 ERP / 监控的业务级接入（只有通用连接器与
拉取 BRD 这一条路），也找不到员工应用的发布与沙箱管理。这一栏如实为空，不拿连接器登记去冒充。

---

## 3.0 完善 ITSM 与 PLANNER

**做什么**

- ITSM：事件 / 问题 / 变更这类工单流转接入，让平台交付的应用能被纳入企业的服务管理。
- PLANNER：规划与排程（资源、时间、依赖），把交付计划从「一批一次」推进到可排期。

**不做什么**

- 不在 3.0 重做 1.0 / 2.0 的交付与发布链路。
- 不把 ITSM / PLANNER 做成平台内置的完整套件：对接企业已有的系统优先。

**判定 3.0 完成的标志**

- 口径未定。周会只给了方向「完善 ITSM、PLANNER」，没有给出可验收的判定标准。
- 因此 3.0 的里程碑**只建、不归类任何 issue**：现在仓库里没有任何 ITSM / PLANNER 的实现或
  open issue，编一条 scope 进去只会让「完成度」变成假的。等方向细化后再补「做什么 / 不做什么
  / 判定完成的标志」并往里程碑里挂 issue。

**当前仓库里已落地的能力**

无。仓库里没有 ITSM 或 PLANNER 相关实现（`grep -ri "itsm\|planner"` 只命中代码生成模板里的
无关词）。`internal/domain/version_view.go` 的版本骨架把 3.0 列出来，页面上的 3.0 在同步后会
如实显示「0 条 / 范围内还没有 issue」，而不是一个编出来的百分比。

---

## 版本归属怎么判（与平台同一口径）

1. **来源**：Gitee milestone。仓库上的 issue 打哪个里程碑，就属于哪一版；标题 `v1.0` 与 `1.0`
   归到同一版，`1.0-beta` 这类不规范标题单列，不硬归。
2. **进度**：`已完成` = issue closed；`已取消` = issue rejected（单独计数，不算完成）；
   `进行中` = 未关且（平台标了进行中 或 已指派）；`未开始` = 未关且没有任何开工证据；
   `阻塞` = 未关且带阻断类标签（`P0-阻断` / `blocked` / `阻塞` / `needs-human` /
   `waiting-for-decision`）。
3. **判不了**：还没同步、里程碑列表没读完、仓库里没有该里程碑，都写「判不了」，不写 0。
4. **同步是显式动作**：人在「交付指标 → 版本」点「同步版本数据」才读仓库，不做后台轮询；
   失败回显平台原文（token 缺失 / 无权限 / 网络），且不落任何事实。

> 为什么「有指派就算开工」：团队只在真动手时才指派。平台给了状态原文（Gitee 的
> `issue_state`）时优先信它，缺失时才退回这条推定。