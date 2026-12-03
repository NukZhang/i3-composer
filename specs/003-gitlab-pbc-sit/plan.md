# 实施计划 · PBC 远端 SIT

**分支** `codex/163-gitlab-pbc-sit`
**日期** 2026-11-30
**规格** [spec.md](spec.md)

## 概要

从现有项目发布编排的 SIT 入口受理一个已打 tag 的物资主数据 PBC。i3 先向隔离账本追加冻结批次，再导出该提交的真实 CODE 文件，按批次向私有 GitLab 项目提交不可变 ref，通过 GitLab API 启动并跟踪流水线。Runner 执行 PBC 的 Go 测试和构建，可信部署作业将二进制传至独立目标，目标构建镜像、检查候选运行并切换固定入口。回滚另建批次并核对历史已锁定镜像与来源，在复用专用数据卷后重新验证运行身份。

## 技术背景

- **语言及工具** Go（i3 采用 `go.mod` 工具链）、GitLab CI、Docker、Vue/Vite 和 Playwright。PBC 路径使用其 CODE 快照声明的 Go 模块及目标架构。
- **状态存储** 现有 Dapr/Redis 事实账本和确定性投影，远端操作在隔离账本范围内排队。业务运行数据位于目标机的专用卷。GitLab 保存不可变源码引用、流水线和作业制品，目标机保存可回滚的镜像标识。
- **外部接口** GitLab Commits/Pipelines/Jobs API、受限 SSH 部署通道和固定公网业务入口。远端健康查询仅可访问装配时确定的目标。
- **执行范围** 一个绑定项目、一个物资主数据 PBC、一个独立远端 SIT 目标，一次只切换一个版本。既有本地 PBC 发布、Agent 激活及其他环境沿用已有路径。
- **执行特征** 受理请求独立于 GitLab/SSH 完成，后续经事实、轮询和已有发布刷新机制查进度。每个外部调用有超时，受理批次记录恢复所需的标识。
- **测试** Go 侧验证权限、精确源码、状态投影、API 响应、恢复与回滚身份。CI/目标机验证真实制品及入口切换。隔离实例端到端验证页面、版本、失败保旧和持久化。

## 宪法核对

| 原则 | 对应设计 |
| --- | --- |
| 事实日志是唯一权威 | 通过 `Store.Append` 或 `AppendOp` 记录远端批次和实际进度。远端目标的发布队列、结果和活动代际由事实重放恢复。 |
| 判不了就说判不了 | 流水线、镜像、实际健康或运行身份缺证据时，界面显示实际观察状态，成功入口依赖可核对的证据。 |
| 真实执行 | Runner 真跑 Go 测试和编译，目标机有真实 Docker 镜像身份和运行探测。 |
| 隔离 | 远端验收工作台使用独立 `LEDGER_PREFIX`、`WORKFLOW_NAME`、制品目录和专用数据卷。沿用本地发布读写兼容路径。 |
| 服务端权限 | 复用现有会话和发布权限。配置由服务端决定绑定项目、单元、环境、GitLab 项目和固定目标。 |
| 中文注释 | 记录跨进程恢复、重复执行、固定地址身份判断及持久化兼容边界。 |
| 事实验收 | 同一轮记录事实、GitLab 状态、远端健康和界面截图。公网隔离验收与工程验证各引用自己的证据。 |

设计复核覆盖七项原则。远端批次使用隔离账本的原因见 [research.md](research.md)，既有批次投影继续兼容历史事实。

## 实施顺序

1. 配置私有 GitLab 项目、Runner、固定 URL、独立运行目录和数据卷，确保部署凭证只进入可信作业。
2. 在项目发布入口冻结 i3 提交和 tag，按该提交选择 CODE 版本。建立 `src/` 下的源码树和操作专属 ref。批次受理后才接触 GitLab。
3. 实现 GitLab 项目级提交、触发、查询和回执采集。启动或重启时先根据记录的 GitLab pipeline ID 恢复。未写入 ID 时按 ref 和 SHA 检索，确认后的结果归入同一批次。
4. Runner 的测试构建阶段使用普通隔离执行环境。部署阶段使用可信定义及固定目标，检查二进制和操作身份并经受限通道进入目标机。目标构建镜像，候选验证通过后才启用固定入口。
5. 回滚在相同队列内执行。新批次记录被回滚批次以及欲恢复的历史成功来源和真实镜像身份。切换前先确认活跃版本仍匹配并验证卷兼容性，成功后按实际运行身份更新活动状态。
6. 运行工程验证和 [同轮端到端验收](quickstart.md)，对照发布事实、CI 回执、镜像身份、实际业务页和数据。

## 文件布局

```text
specs/003-gitlab-pbc-sit/
├── spec.md
├── plan.md
├── research.md
├── data-model.md
├── contracts/remote-sit.md
├── quickstart.md
├── checklists/requirements.md
└── tasks.md

cmd/i3-composer/main.go             # 远端发布配置与恢复执行装配
internal/bff/release.go             # 项目级发布与回滚入口
internal/bff/gitlab_release.go      # 远端发布协调和证据归并
internal/bff/release_health.go     # 现有运行检查入口和批次视图
internal/store/releases.go          # 远端批次的账本投影
internal/store/facts.go             # 幂等事实写入与并发条件
internal/gitlab/client.go           # GitLab 源码、流水线、回执接口
deploy/gitlab-sit/receive.sh         # 独立目标镜像构建和固定入口切换
web/src/views/OrchView.vue          # 批次状态、结果证据与产品入口
web/e2e/                           # 发布与兼容验收
docs/EXECUTION.md                   # 运行与配置说明
docs/selftest-*/                    # 同轮验收证据
```

GitLab 客户端和 CI/目标执行模板由远端发布适配层组织。路径与回执字段以实现和 [执行契约](contracts/remote-sit.md) 对照。
