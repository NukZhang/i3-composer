# Tasks: Git 仓库作为需求与交付的一等来源

**Input**: Design documents from `/specs/005-repo-issue-flow/`

**Prerequisites**: plan.md, spec.md, research.md, data-model.md, contracts/

**Tests**: 本轮按项目宪法要求写测试（`go test` + Playwright 行为闸），因此每个故事都含测试任务。

**Organization**: 按用户故事分组，每个故事可独立实现与验证。

**Gitee issue**: 本文件的 T001–T056 已逐条提交为上游 issue，编号对照见 [gitee-issues.md](gitee-issues.md)。

## Format: `[ID] [P?] [Story] Description`

- **[P]**: 可并行（不同文件、无未完成依赖）
- **[Story]**: US1 / US2 / US3 / US4
- 所有路径相对仓库根

---

## Phase 1: Setup (Shared Infrastructure)

**Purpose**: 先把契约里出现的事实名、类型与路由骨架定下来，后面各故事都在同一套命名上工作。

- [ ] T001 在 `internal/store/facts.go` 新增事实常量：`FactRepoBaseline = "project.repo.baseline"`、`FactItemSource = "item.source"`、`FactReviewOpened = "project.review.opened"`、`FactReviewFailed = "project.review.failed"`、`FactReviewRead = "project.review.read"`，并补中文注释说明每条事实回答什么问题
- [ ] T002 [P] 在 `internal/scm/scm.go` 的 `Ref.do` 旁补一个 `doRaw`（返回 `[]byte` 与响应头），供树分页与文件原文读取使用；保持现有 `do` 行为不变，注释写「为什么需要读头部（GitLab 分页靠 X-Next-Page）」
- [ ] T003 [P] 在 `internal/scm/scm_test.go` 补 `doRaw` 的表驱动用例（GitHub/GitLab 两种鉴权头、非 2xx 带原文错误），复用现有 httptest 写法
- [ ] T004 在 `internal/bff/server.go` 注册 5 条新路由（`GET/POST /api/projects/{id}/repo/baseline`、`POST /api/projects/{id}/issues/sync`、`GET/POST /api/units/{id}/review`），handler 先返回 501「未实现」，保证路由契约先可被测试触达

---

## Phase 2: Foundational (Blocking Prerequisites)

**Purpose**: 三个纯投影 + 一个 DTO 是所有故事共用的读面；没有它们，各故事的断言无法落到账本。

- [ ] T005 在 `internal/store/repo_flow.go` 新建 `RepoBaselines` 投影：重放 `projects` 账本的 `project.repo.baseline`，按项目保留「最近一条为当前结论、历史全部保留」，返回 `map[projID]*RepoBaseline`
- [ ] T006 在 `internal/store/repo_flow.go` 新建 `ProjectReviews` 投影：重放单元账本的 `project.review.*`，按 (unit, number) 叠加 `opened` → `failed` → `read` 最新状态；返回 `ReviewsView`
- [ ] T007 [P] 在 `internal/store/repo_flow_test.go` 写 `RepoBaselines` 与 `ProjectReviews` 的重放测试：同一账本重放两次结果相同、只有 `failed` 时结论为「评审未开成」、`closed` 不得被读成 `merged`（对齐宪法 I 与 II）
- [ ] T008 [P] 在 `internal/store/project.go` 给 `Item` 加 `Source *ItemSource` 字段，并新增 `ItemSource` 结构（字段见 data-model.md §3）；`item.created` 投影把 payload 里的 `source` 读进 `Item.Source`，老账本无该字段时保持 `nil`
- [ ] T009 在 `internal/store/project.go` 增加 `FactItemSource` 投影分支：只覆盖 `Item.Source` 的来源状态/修订字段，不动 `Run/St/Version/Tag`；补测试 `TestItemSourceDoesNotEraseDeliveryHistory` 放 `internal/store/project_test.go`
- [ ] T010 [P] 在 `internal/store/projects.go` 的 `ProjectRow` 加 `Baseline *RepoBaseline` 与 `Reviews []ReviewRef`（只读汇总，供 `/api/projects` 一次带回）；`ProjectProjects` 重放时把 T005/T006 的结果合并进去

---

## Phase 3: User Story 1 — 项目从第一天就绑定仓库，并先读懂已有代码 (P1)

**Goal**: 建项目时绑定仓库；已有仓库产出可核对的「项目现状」；空仓库只记录、不写入；仓库更新后能标「落后」并重读。

**Independent Test**: 新建项目绑定假仓库 → `GET baseline` 能对回真实 commit/目录/栈/测试结论；绑定空仓库 → `state="empty"` 且无任何提交；外部推新提交后 `behind=true`。

### 实现

- [ ] T011 [US1] 在 `internal/scm/tree.go` 实现 `Tree(ctx, client, Ref, branch)`：GitHub 走 `git/trees/{sha}?recursive=1`（处理 `truncated`），GitLab 走 `repository/tree?recursive=true&per_page=100` 并按 `X-Next-Page` 分页；返回统一 `TreeResult{Dirs, Files, Sample, Truncated}`，文件条目上限 2000
- [ ] T012 [P] [US1] 在 `internal/scm/file.go` 实现 `File(ctx, client, Ref, commit, path)`：GitHub `contents?ref=`（base64 解码），GitLab `files/{path}/raw`；单文件上限 1 MiB，超限返回可读错误
- [ ] T013 [P] [US1] 在 `internal/scm/scm_test.go` 补 `Tree`、`File` 的假服务用例（含 GitHub `truncated=true`、GitLab 两页分页、404 分支无提交）
- [ ] T014 [US1] 在 `internal/bff/repo_baseline.go` 新建 `RepoDefaultBranch`（读仓库元信息拿默认分支）与 `repoHead`（读分支 head）；都走 `credentialFor` 解密凭据，不落账
- [ ] T015 [US1] 在 `internal/bff/repo_baseline.go` 实现 `buildBaseline`：空仓库 → `state=empty`；否则按树识别技术栈（`go.mod`/`package.json`/`Makefile`）、抽模块与关键依赖、识别测试命令
- [ ] T016 [US1] 在 `internal/bff/repo_baseline.go` 实现测试结论：有 `go.mod` 时读 `go.mod` + `*_test.go` 存在性，调用 `internal/pipeline` 的 Go 沙箱真跑 `go test ./...`，把 `pass/total` 写进结论；其他栈 `result="unknown"`、`reason="本轮未接该栈的执行器"`
- [ ] T017 [US1] 在 `internal/bff/repo_baseline.go` 实现 `GET`/`POST` handler：`POST` 落 `project.repo.baseline`；`GET` 读投影 + 现查 head 算 `behind`/`checkedAt`/`checkedError`；权限 `ActPbc`
- [ ] T018 [US1] 在 `internal/bff/projects.go` 的 `createProject` 里：带 `repo` 建项目成功后同步调一次 baseline 读取，失败写响应字段 `repoBaselineError` 但不回滚项目
- [ ] T019 [US1] 在 `internal/bff/project_repo.go` 的 `bindProjectRepo` 里同样补一次 baseline 读取（项目先绑后建也要有现状）
- [ ] T020 [US1] 在 `internal/bff/repo_flow_test.go` 写 `TestRepoBaselineFromFakeGitLab`：假 GitLab 提供元信息/tree/文件/commits，断言落账 payload 与 `GET` 的 `behind`；再写 `TestRepoBaselineEmpty`（空仓库）与 `TestRepoBaselineTruncated`（树被截断不得声称全读）
- [ ] T021 [P] [US1] 在 `web/src/components/RepoFlowPanel.vue` 新建「仓库与需求来源」卡片：展示 provider/repo/branch、现状结论（commit、目录、栈、测试 `pass/total` 或 `unknown`+原因）、`behind` 提示与「重新读取」按钮；`data-testid`：`repo-baseline`、`repo-baseline-test`、`repo-behind`
- [ ] T022 [US1] 在 `web/src/views/ProjectsView.vue` 挂载 `RepoFlowPanel`；在 `web/src/api.js` 加 `repoBaseline(id)` / `refreshRepoBaseline(id)`
- [ ] T023 [P] [US1] 在 `web/e2e/acceptance_repo_issue.cjs` 写场景 1（假 GitLab + 真实 BFF）：绑已有仓库 → 现状 commit 与假仓库一致；绑空仓库 → `state="empty"`；外部改 head → `behind=true`

---

## Phase 4: User Story 2 — Issue 就是需求池 (P1)

**Goal**: 手动同步把绑定仓库的开放 issue 读成指定单元的工作项；类型区分功能/缺陷；重复同步不重复建单；关闭/重开如实反映；与 i3 手工工作项共存。

**Independent Test**: 假仓库开 3 条 issue（功能/缺陷/无标签）→ 同步 → 需求池 3 项；再同步 `created=0/unchanged=3`；关闭一条再同步 → `Source.State=closed` 且交付历史不变。

### 实现

- [ ] T024 [US2] 在 `internal/scm/issues.go` 实现 `Issues(ctx, client, Ref, page)`：GitHub `GET /repos/{o}/{r}/issues?state=all&per_page=100&page=`（过滤带 `pull_request` 的条目）；GitLab `GET /projects/{id}/issues?state=all&per_page=100&page=`；统一 `Issue{Number, Title, Body, State, Revision(updated_at), Labels, URL}`，返回 `more bool`
- [ ] T025 [US2] 在 `internal/scm/issues.go` 加 `IssueType(issue) (typ, typeFrom string)`：标签 `bug|defect|bugfix` → defect；GitLab `issue_type=incident` → defect；否则 feature + `typeFrom="default"`
- [ ] T026 [P] [US2] 在 `internal/scm/scm_test.go` 补 `Issues` 用例：GitHub 列表混入 PR 必须被过滤、GitLab 分页、标签大小写不敏感、无标签默认 feature
- [ ] T027 [US2] 在 `internal/bff/repo_issues.go` 实现 `POST /api/projects/{id}/issues/sync`：校验 `unit` 属于本项目且未作废 → 读一页 → 全部解析成功后再逐条落账 → 返回 `read/limit/more/created/updated/unchanged/skipped`
- [ ] T028 [US2] 在 `internal/bff/repo_issues.go` 实现幂等与合并：按 `(provider,repo,number)` 查已有 `Item.Source`；新条目 `AppendOp("issues/sync/<unit>/<num>/<revision>", FactItemCreated, Item{Source})`，变化条目落 `FactItemSource`；同 revision 直接计入 `unchanged`
- [ ] T029 [US2] 在 `internal/bff/repo_issues.go` 处理边界：标题截断到 80 字但来源保留原文；空正文建单并标「正文缺失」；`more=true` 时响应里带 `limit` 让页面提示「还有剩余」
- [ ] T030 [US2] 在 `internal/bff/repo_flow_test.go` 写 `TestIssueSyncIdempotent`、`TestIssueSyncClosedReflected`、`TestIssueSyncMergesWithManualItems`（3 条断言各一段），验证账本事实而非 DOM
- [ ] T031 [P] [US2] 在 `web/src/views/ProjectsView.vue` 需求池表头加「来源」列：显示 issue 编号链接、`closed` 标「来源已关闭」；`data-testid="pool-source-<id>"`
- [ ] T032 [US2] 在 `web/src/components/RepoFlowPanel.vue` 加「从仓库同步需求」：选择单元 + 触发按钮 + 结果摘要（`read/created/more`）；`web/src/api.js` 加 `syncIssues(projectId, unit)`
- [ ] T033 [P] [US2] 在 `web/e2e/acceptance_repo_issue.cjs` 写场景 2/3/4：三项出现与类型正确、二次同步无新增、关闭后来源状态更新

---

## Phase 5: User Story 3 — 交付结果回写为 PR/MR，评审状态读回 (P2)

**Goal**: 一次交付打 tag 后按 `AutoPR` 开一个 PR/MR（head 是交付分支、base 是绑定分支），描述含工作项与 issue；能读回评审/合并状态；关闭未合并如实标「评审未通过」；失败带仓库原文且不撤 tag。

**Independent Test**: `AutoPR` 项目走一次交付 → `project.repo.committed.branch="i3/<unit>/<commit>"` 且 `project.review.opened` 带 number/url；假仓库置 merged → 读回 `state=merged`；假仓库 422 → tag 仍在 + `project.review.failed`。

### 实现

- [ ] T034 [US3] 在 `internal/scm/reviews.go` 实现 `CreateReview(ctx, client, ReviewRequest)`：GitHub `POST /repos/{o}/{r}/pulls`（title/head/base/body），GitLab `POST /projects/{id}/merge_requests`（source_branch/target_branch/title/description）；返回 `Review{Number,URL}`，失败返回带平台原文的错误
- [ ] T035 [US3] 在 `internal/scm/reviews.go` 实现 `GetReview(ctx, client, ReviewRef)`：GitHub `pulls/{n}`（`state` + `merged`），GitLab `merge_requests/{iid}`（`state`）并规整成 `open|merged|closed`
- [ ] T036 [P] [US3] 在 `internal/scm/scm_test.go` 补 `CreateReview`/`GetReview` 用例：两家平台的请求体形状、422 原文透传、closed 未合并的规整
- [ ] T037 [US3] 在 `internal/bff/unit_review.go` 实现 `reviewDescription`：从单元投影取 HEAD 的工作项、关联 issue 链接、测试 `pass/total`、digest、tag；生成 Markdown（标题 `交付 <unit> <tag>`）
- [ ] T038 [US3] 在 `internal/bff/unit_review.go` 实现 `POST /api/units/{id}/review`：校验 tag 在 HEAD 上、单 PBC 单元、按 `review/open/<tag>` OpID 幂等；成功落 `project.review.opened`，失败落 `project.review.failed`（带原文）并 502
- [ ] T039 [US3] 在 `internal/bff/unit_review.go` 实现 `GET /api/units/{id}/review`：读投影 + 现查平台；状态变化才落 `project.review.read`（OpID `review/read/<number>/<state>`）；失败保留账本结论并带 `checkedError`
- [ ] T040 [US3] 在 `internal/bff/release.go` 的 `tagUnit` 成功分支里：读项目 `Repo`，`AutoPR=true` 时调 T038 同款逻辑，结果写进 tag 响应 `review`，失败写 `reviewError` 且不回滚 tag
- [ ] T041 [US3] 在 `internal/wf/repo_commit.go` 让 `autoCommitRepo` 在 `AutoPR=true` 时提交到 `i3/<unit>/<commitNo>`（分支已存在且头部相同则复用），payload 增 `delivery` 标记；`AutoPR=false` 保持现有行为
- [ ] T042 [P] [US3] 在 `internal/wf/repo_commit_test.go` 写 `TestAutoCommitRepoTargetsDeliveryBranch`：`AutoPR=true` 提交到交付分支、`AutoPR=false` 提交到绑定分支
- [ ] T043 [US3] 在 `internal/bff/repo_flow_test.go` 写 `TestUnitReviewOpenReadMerge`、`TestUnitReviewClosedNotMergedIsRejected`、`TestTagKeepsWhenReviewFails`（分支保护 422）
- [ ] T044 [P] [US3] 在 `web/src/components/RepoFlowPanel.vue` 加评审区：编号链接、状态标签（open/merged/closed→「评审未通过」）、「发起评审」「刷新状态」；`data-testid="unit-review"`、`"review-state"`
- [ ] T045 [US3] 在 `web/src/components/AddProjectModal.vue` 加「交付后自动提交评审」勾选，随 `draft.repo.autoPr` 提交；`web/src/api.js` 加 `openReview(unitId, tag)` / `unitReview(unitId)`
- [ ] T046 [P] [US3] 在 `web/e2e/acceptance_repo_issue.cjs` 写场景 5/6/7：AutoPR 交付分支与 PR、merged 读回、422 后 tag 仍在且显示「评审未开成」

---

## Phase 6: User Story 4 — 现有 PRD + Backlog 流程不受影响 (P2)

**Goal**: 未绑定仓库的项目照常走 PRD → Backlog；已从 issue 同步的项目，Backlog 条目能指回 issue，没有对应 issue 的标「无出处」。

**Independent Test**: 干净账本走一次老链路，结果与改动前一致（跑 `acceptance_v32.cjs` 等既有套件）；同步过 issue 的项目里 Backlog Story 带来源链接。

### 实现

- [ ] T047 [US4] 在 `internal/bff/repo_issues.go` 实现 `backlogIssueRef`：按 Story 标题与 issue 标题的精确匹配返回 issue 链接（不做模糊匹配），只读不写；用于页面展示，不修改 `GenerateBacklogPlan`
- [ ] T048 [US4] 在 `internal/bff/backlog_generation.go`（现有读取接口）的 Story 投影里附 `sourceIssue`（有则链接、无则 `null`），不改生成产物本身
- [ ] T049 [P] [US4] 在 `internal/bff/backlog_generation_test.go` 补 `TestBacklogStoryLinksIssue` 与 `TestBacklogStoryWithoutIssueMarksNone`
- [ ] T050 [US4] 在 `web/src/components/BacklogStories.vue` 显示来源 issue 链接或「无出处」标签；`data-testid="story-source-<id>"`
- [ ] T051 [US4] 回归：跑 `go test ./internal/store/... ./internal/bff/... -count=1`，确认 `GenerateBacklogPlan` 相关既有测试无改动、全通过；记录到自测报告

---

## Phase 7: Polish & Cross-Cutting Concerns

- [ ] T052 [P] 在 `docs/selftest-005/自测报告.md` 写本轮报告：五套既有 Playwright + 新套件 `acceptance_repo_issue.cjs`，按「每轮干净账本、按顺序各跑一次」的口径
- [ ] T053 [P] 更新 `AGENTS.md` 项目地图：`internal/scm` 增加「树/issue/评审」、`internal/bff` 增加 `repo_baseline.go`/`repo_issues.go`/`unit_review.go`
- [ ] T054 全量工程闸：`gofmt -l .` 无输出、`go vet ./...`、`go test ./... -count=1`、`npm --prefix web ci`、`npm --prefix web run build`
- [ ] T055 隔离环境下跑新套件：独立 daprd（独立 app-port/keyPrefix）+ 本地假 GitLab，`BASE=… RUN_TAG=repo1 node web/e2e/acceptance_repo_issue.cjs`，截图落 `docs/selftest-005/shots/`
- [ ] T056 对照 spec.md 的 SC-001..SC-006 逐条记录证据（哪条断言、哪条事实、哪张截图），结论写入自测报告

---

## Dependencies

```
Phase 1 (T001-T004)
        ↓
Phase 2 (T005-T010)  ← 所有故事的读面
        ↓
US1 (T011-T023) ─────────────┐
US2 (T024-T033) ──┐          │
US3 (T034-T046) ──┤ 需要 US1 的凭据解析与 T014/T015 的分支读取
US4 (T047-T051) ──┘ 只依赖 Phase 2，可与 US3 并行
        ↓
Phase 7 (T052-T056)
```

- US1 与 US2 可并行（文件不重叠；US2 只用到 T014 的 `credentialFor`，已在 Phase 1 之外就位）。
- US3 依赖 US1 的分支默认值读取（T014）与 `internal/wf` 的提交改造（T041）；评审前置是已有 tag。
- US4 与 US2 有共享的 `repo_issues.go`（T047 追加在同一文件），实现时先 T027-T029 再 T047。

## Parallel Execution Examples

**US1 并行组**：T011（tree.go）+ T012（file.go）+ T013（测试）+ T021（前端卡片）可同时做；T014-T017 串行（同一文件）；T020 测试最后。

**US2 并行组**：T024/T025（issues.go）与 T031（前端来源列）可并行；T027-T029 同一文件串行。

**US3 并行组**：T034/T035（reviews.go）+ T042（wf 测试）+ T044（前端评审区）可并行；T037-T040 串行。

## Implementation Strategy

**MVP**：Phase 1 + Phase 2 + US1 + US2 → 已能「绑仓库 → 读现状 → issue 进需求池」，这是用户描述里最核心的两件事。

**增量 2**：US3（PR/MR 全链路）+ US4（老路径回归）→ 交付闭环与不破坏既有流程。

**最后**：Phase 7 证据与自测报告；未接到真仓库时用本地假 GitLab 作为验收夹具，并在报告里写明夹具与真实平台各测了什么。

## Format Validation

全部任务均为 `- [ ] Txxx [P?] [US?] 描述 + 文件路径`；Setup/Foundational/Polish 无 Story 标签，故事阶段全部带 `[USn]`。
