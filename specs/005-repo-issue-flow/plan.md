# Implementation Plan: Git 仓库作为需求与交付的一等来源

**Branch**: `005-repo-issue-flow` | **Date**: 2026-12-07 | **Spec**: [spec.md](./spec.md)

**Input**: Feature specification from `/specs/005-repo-issue-flow/spec.md`

## Summary

把已存在的「项目绑定 Git 仓库」（#229 `internal/scm` + `project.repo.bound/committed`）扩成一条闭环：
仓库读得懂（项目现状）、issue 进得来（需求池）、交付回得去（PR/MR）、评审读得回。

四段能力落在现有三处：

1. `internal/scm` 增加只读树、issue 列表、PR/MR 创建与读回，复用现有 `Ref` / `do` / 双提供方分派；GitHub 与 GitLab（含自建）同轮覆盖。
2. `internal/bff` 新增 5 个动作：项目现状读取、issue 同步、PR/MR 手动发起、评审读回；打 tag 时按 `AutoPR` 自动发起。
3. `internal/store` 新增三组事实与纯投影：`project.repo.baseline`、`item.created`（带来源）/`item.source`、`project.review.*`。

关键取舍先写在这里，理由在 research.md：

- **issue 同步必须选一个目标单元**：需求池是「项目下各单元工作项的并集」，工作项必须落在某本 PBC 账上才能走准入、发起与交付。同步请求带 `unit`，界面沿用现有需求池，不新增第二套需求模型。
- **自动评审开启时，交付提交改走交付分支**（`i3/<unit>/<commit>`），PR/MR 目标是绑定分支；关闭时保持现在的「直接提交到绑定分支」。否则「先在目标分支提交、再开 PR」在 GitHub 上必然 422（无差异）。
- **项目现状里的测试结果只对能真跑的栈给结论**：Go 模块走现有沙箱真跑 `go test ./...`；其他语言只报「识别到的测试命令」，结论记 `unknown` 并写明「本轮未接执行器」。
- **打 tag 后开 PR 失败不撤销 tag**：tag 是已发生的事实，PR 失败另落一条 `project.review.failed` 并带仓库原文；页面同时显示「已打 tag / 评审未开成」。

## Technical Context

**Language/Version**: Go 1.24（标准库）；前端 Vue 3.5 + Vite 6

**Primary Dependencies**: 现有 Dapr sidecar（statestore + pubsub + workflow）、`internal/store` 追加事实与纯投影、`internal/gitcred`（AES-GCM 凭据）、`internal/pipeline`（Go/Node 测试沙箱）。不引入新框架、不引入 git 二进制依赖（全程走平台 HTTP API）。

**Storage**: Dapr 状态存储上的 append-only 账本；无新数据库。项目级事实写 `projects` 账本，工作项写对应 PBC 账本。

**Testing**: `go test ./...`（新增 `internal/scm` 与 `internal/bff` 的 httptest 假仓库用例）；Playwright `web/e2e/acceptance_repo_issue.cjs` 起一个本地假 GitLab，经真实 BFF 跑全链路。

**Target Platform**: Linux/macOS 服务器 + 浏览器

**Project Type**: web-service（Go BFF + Vue SPA）

**Performance Goals**: 单次 issue 同步 ≤ 3 个分页请求；项目现状读取文件数上限固定，超限如实报「只读了 N 个文件」。

**Constraints**: 事实日志是唯一权威，投影纯函数；仓库网络调用只出现在 handler/activity，不进投影；凭据继续由 `internal/gitcred` 解密，不落账本。

**Scale/Scope**: 一个项目一个仓库；单项目 issue 单轮最多 100 条；项目现状文件清单上限 2000 条、单文件 1 MiB；一次交付一个 PR/MR。

## Constitution Check

*GATE: Must pass before Phase 0 research. Re-check after Phase 1 design.*

| 原则 | 检查 | 结论 |
|---|---|---|
| I. 事实日志唯一权威 | 现状、来源、评审全部落事实；`GET` 只重放投影。实时 head 与 PR 状态是 handler 现查的只读字段，随响应带 `checkedAt`，不写进投影 | 通过 |
| II. 判不了就说判不了 | 非 Go 仓库的测试结果记 `unknown`；PR 关闭未合并标「评审未通过」；read-back 失败不给假状态 | 通过 |
| III. 真实执行链 | 现状里的测试条数来自沙箱真实 `go test -json`；PR 链接只来自平台返回的 `html_url`，失败带原文 | 通过 |
| IV. 隔离 | 所有新事实走 `Store.Append(AppOp)`；不改 `LEDGER_PREFIX` / `WORKFLOW_NAME` 语义；issue 同步带 OpID 幂等 | 通过 |
| V. 权限只认会话 | 同步需求 `ActBacklog`，现状与 PR 发起 `ActPbc`/`ActTag`；越权 403 不落事实 | 通过 |
| VI. 注释写为什么 | 只写取舍：为什么同步必须选单元、为什么 AutoPR 改走交付分支、为什么 PR 失败不撤 tag | 通过 |
| VII. 验收以账本事实为准 | 新验收断言查 `/api/projects` 与单元 facts；截图与事实同轮 | 通过 |

无违反项，Complexity Tracking 留空。

## Project Structure

### Documentation (this feature)

```text
specs/005-repo-issue-flow/
├── plan.md              # 本文件
├── research.md          # Phase 0：平台 API、分支策略、同步语义
├── data-model.md        # Phase 1：事实、投影、实体
├── quickstart.md        # Phase 1：可执行验收步骤
├── contracts/           # Phase 1：HTTP 契约
│   ├── repo-baseline.md
│   ├── issue-sync.md
│   └── review.md
└── tasks.md             # /speckit-tasks 生成
```

### Source Code (repository root)

```text
internal/scm/
├── scm.go                现有 Ref / TestRepo / Commit（不改语义）
├── tree.go               + Tree（GitHub git/trees?recursive=1；GitLab repository/tree 分页）
├── file.go               + File（GitLab repository/files/{path}/raw；GitHub contents API）
├── issues.go             + Issues / Issue（state=all 分页、labels → 功能/缺陷、closed/reopened）
└── reviews.go            + CreateReview / GetReview（GitHub pulls；GitLab merge_requests）

internal/store/
├── facts.go              + project.repo.baseline / item.source / project.review.* 常量
├── project.go            Item 增加 Source 字段；item.source 投影分支
├── repo_flow.go          + RepoBaselines / ProjectReviews 纯投影
└── repo_flow_test.go     投影重放测试

internal/bff/
├── repo_baseline.go      GET/POST /api/projects/{id}/repo/baseline
├── repo_issues.go        POST /api/projects/{id}/issues/sync
├── unit_review.go        POST/GET /api/units/{id}/review
├── release.go            tagUnit 成功后按 AutoPR 发起 PR/MR 并落事实
├── server.go             注册 5 条路由
└── repo_flow_test.go     httptest 假 GitLab 契约测试（现状 / 同步幂等 / PR 全链路）

internal/wf/repo_commit.go  AutoPR 时提交到交付分支（i3/<unit>/<commit>）
internal/wf/repo_commit_test.go 补交付分支用例

web/src/components/
├── AddProjectModal.vue   + 「交付后自动提交评审」勾选
└── RepoFlowPanel.vue     + 项目页「仓库与需求来源」卡片（现状、重新读取、issue 同步、评审状态）

web/src/views/ProjectsView.vue  挂载 RepoFlowPanel；需求池行显示来源 issue 链接与状态
web/src/api.js                  + baseline / issueSync / review 方法
web/e2e/acceptance_repo_issue.cjs  本地假 GitLab + 真实 BFF 全链路（新套件）
```

**Structure Decision**: 沿用现有单体 Go 服务 + 单 SPA；仓库平台差异收敛在 `internal/scm`，BFF 只编排「读 → 判定 → 落事实」，不改 Dapr workflow 形状。

## Complexity Tracking

无宪法违反项，本表留空。

## Post-Design Constitution Re-check

设计完成后按同一张表复核，结论不变，另补三条落地约束：

- **I**：`baseline.behind`、`review` 实时状态、`checkedAt` 只在响应里现算，不落投影；投影只回答「账本里记过什么」。
- **II**：非 Go 栈的测试结论固定为 `unknown` + 原因；PR 关闭未合并显示「评审未通过」；读回失败保留上次账本结论并带 `checkedError`。
- **III**：现状里的测试条数只来自 `internal/pipeline` 沙箱的真实 `go test -json`；PR 链接只取平台返回的 `url`，失败带平台原文。
- **IV**：issue 同步的 OpID 带 revision，重放不重复建单；AutoPR 的评审 OpID 带 tag，重复打 tag 不会重复开评审。

设计未引入新的账本、新的 workflow 或新的权限档位。

