# i3 Composer 开发约定

i3 Composer 把项目 BRD 拆成交付单元。PBC 和 Agent 单元经历方案、原型、构建、验证四阶段，打 tag 后进入项目级发布编排。开发与验收遵循 [项目宪法](.specify/memory/constitution.md)。

## Gitee 提交与合并流程

本仓库后续提交按以下顺序办理。用户已指定 Issue 时复用该单，否则先查重并新建，写清范围、验收项和排除项。

1. 领取 Issue，核对修复负责人，默认指派给当前实际处理账号。将状态改为「进行中」，读回负责人和状态，添加开工评论说明方案与验证计划。
2. 核对远端基线和目标分支，从最新目标提交建立独立分支。只提交本次变更，按影响范围验证。中文提交说明关联 Issue 编号，推送任务分支。
3. 向目标分支发起 PR，关联 Issue，写清变更、验证证据和未验证项。核对差异、检查结果、必要审批和合并条件后合并。仅要求提 PR 或暂停时遵循用户指定的范围。
4. 读回 PR 合并状态并核对目标分支已包含变更。在 Issue 添加收尾评论，记录 PR、合并提交、实测结果和遗留项，再关闭 Issue 并确认状态。遇到阻塞时记录原因，保留未完成状态，不绕过仓库门禁。

## 项目地图

- `cmd/i3-composer` 装配服务。`internal/bff` 管 HTTP、会话权限、SSE 和前端托管。工作空间与项目见 `projects.go`，仓库绑定、现状读取、issue 同步与交付评审见 `project_repo.go` / `repo_baseline.go` / `repo_issues.go` / `unit_review.go`，单元、BRD 和门禁见 `v23.go`，项目级发布见 `release.go`。
- `internal/scm` 是 GitHub / GitLab 的最小客户端：提交、分支与文件（`scm.go`）、树与仓库现状（`tree.go`）、issue 列表与类型判据（`issues.go`）、PR/MR 发起与读回（`reviews.go`）。凭据在 `internal/gitcred`，只在读取时解密。
- `internal/domain` 管领域规则，`internal/store` 管追加事实和确定性投影，`internal/wf` 管 Dapr Workflow 与 Activities。`components/` 配置 Redis 状态存储与 Pub/Sub。
- `internal/pipeline` 串联制品生成、真实 Go 编译与测试、内容寻址和进程健康检查。`internal/agentexec` 执行本地 Agent 规则，模型网关在仓库外。
- `web/src` 使用 Vue 与 Vite，BFF 托管 `web/dist`。执行能力见 [执行说明](docs/EXECUTION.md)，行为验收见 [v3.2 自测](docs/selftest-v32/自测报告.md)。

## 不变量

- 业务写入通过 `Store.Append` 或 `AppendOp` 追加事实，保留账本重放兼容性、ETag CAS、哈希链与落链后的通知。列表提供摘要，正文使用专用读取接口。演示种子保留 `actor=seed`。
- Workflow 保持确定性，网络、时钟和副作用放进 Activity。用 `LEDGER_PREFIX` 隔离账本，用 `WORKFLOW_NAME` 隔离工作流。实例 ID 由前缀、单元与工作项组成，依靠 Dapr 的实例冲突保护避免重复发起。
- 演示期间四个工作台角色共用操作权限。会话 Cookie 提供角色归因，签名会话、服务凭据及私有资源归属继续校验。Vue 写操作走 API，成功后刷新服务端投影，SSE 通知触发刷新。
- 单元的机器五步完成后等待打 tag。项目级发布按 tag 创建批次，批次锁定 tag 与 digest，回滚按批次执行。
- 仓库是需求与交付的一等来源：项目现状依据哪个提交写在事实里，读取仓库只为它判；issue 同步由人在需求池触发，同 revision 不重复建单，关闭只改来源、不改交付历史；AutoPR 时交付提交落到 `i3/<unit>/<commit>` 交付分支，评审失败只落 `project.review.failed`，打 tag 的事实不撤。
- 缺少比对证据时输出 `Unknown`，页面显示「判不了」。测试条数、digest 和部署 URL 必须有真实执行证据。只有定义制品的 Agent 省略独立进程与部署 URL。
- 中文注释记录判断依据、取舍与兼容边界。提交和 PR 描述用中文交代改动及理由，提交元数据仅含项目要求项，省略代理署名和工具尾注。

## 本地运行与验证

- 工作区存在 `../docker-local/compose.yml` 时，沿用该配置运行容器。现有实例通过附加 Compose 文件启动时，使用同一组配置文件。保留 Redis 与制品卷，写入业务数据的验收使用独立 Compose 项目。
- 仓库自带 Compose 用于启动 Dapr，Redis 复用宿主机 6379。用 `go build -o /tmp/i3-composer-bin ./cmd/i3-composer` 构建后直接运行二进制，以便 SIGTERM 触发子进程回收。应用端口须与 daprd 的 `--app-port` 一致，默认 8080。用 `/api/health` 的 `pubsub.ok` 验证接线。
- 工程验证运行 `go vet ./...`、`go test ./...`、`npm --prefix web ci` 和 `npm --prefix web run build`。
- Playwright 套件在 `web/e2e/`。每轮使用新的干净演示账本，按 `acceptance_v32.cjs`、`acceptance_exec.cjs`、`acceptance_flow.cjs`、`acceptance_full.cjs`、`acceptance_v26.cjs` 的顺序各执行一次。v32 会在账本上创建单元，v26 会改动 Agent 编排与评测，不复用已经跑过的账本做下一轮验收。使用 `BASE`、`RUN_TAG`、`SHOTS` 配置目标与输出，容器内用可用的 Chromium 路径运行。
- 业务行为核对事实流，界面行为核对 DOM。改动门禁、部署或账本语义时，同轮更新自测报告、截图和事实证据。外部能力的接入状态单列。

## Spec Kit

从本仓库根目录运行 `.specify/` 脚本。规格、计划与任务存放在同一个 `specs/NNN-name/` 目录。模板在 `.specify/templates/`，当前规格路径见 `.specify/feature.json`。

- Codex 从 `.agents/skills/` 发现技能。对话中用 `$speckit-specify` 写规格，必要时用 `$speckit-clarify` 澄清，再用 `$speckit-plan`、`$speckit-tasks` 和 `$speckit-implement` 推进。
- `$speckit-analyze` 检查规格、计划与任务的一致性，`$speckit-checklist` 检查需求质量，`$speckit-converge` 对照现有实现补齐任务，`$speckit-taskstoissues` 将任务转为 GitHub issues。原则变更使用 `$speckit-constitution`。
- Claude Code 使用 `.claude/skills/` 中的对应技能和 `/speckit-…` 调用形式。共享脚本、模板和现有规格供两种客户端使用。共享脚本提示 `/speckit-…` 时，在 Codex 对话中使用对应的 `$speckit-…`。
