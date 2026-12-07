# Gitee issue 映射（005）

`tasks.md` 的 56 个任务已逐条提交为 Gitee issue（上游 `tombegin/i3-composer`，issue 编号形如 `IL0Z…`）。
每条 issue 的正文另带阶段、故事、前置依赖与设计文档链接；这里只做编号对照，任务原文以 `tasks.md` 为准。

生成方式：`speckit-taskstoissues` 的 Gitee 适配——创建走 `POST /api/v5/repos/{owner}/issues` 并把仓库名放在表单字段 `repo`，
修改走 `PATCH /api/v5/repos/{owner}/issues/{number}`；文档所列的 `/repos/{owner}/{repo}/issues` 对个人仓库一律 404 `project or enterprise`。

## 编号对照

### Phase 1 设置（T001–T004）

| 任务 | Gitee | 任务原文 |
|---|---|---|
| T001 | [#IL0Z0W](https://gitee.com/tombegin/i3-composer/issues/IL0Z0W) | 在 `internal/store/facts.go` 新增事实常量：`FactRepoBaseline = "project.repo.baseline"`、`FactItemSource = "item.source"`、`FactReviewOpened = "project.review.opened"`、`FactReviewFailed = "project.review.failed"`、`FactReviewRead = "project.review.read"`，并补中文注释说明每条事实回答什么问题 |
| T002 | [#IL0Z5J](https://gitee.com/tombegin/i3-composer/issues/IL0Z5J) | 在 `internal/scm/scm.go` 的 `Ref.do` 旁补一个 `doRaw`（返回 `[]byte` 与响应头），供树分页与文件原文读取使用；保持现有 `do` 行为不变，注释写「为什么需要读头部（GitLab 分页靠 X-Next-Page）」 |
| T003 | [#IL0Z5U](https://gitee.com/tombegin/i3-composer/issues/IL0Z5U) | 在 `internal/scm/scm_test.go` 补 `doRaw` 的表驱动用例（GitHub/GitLab 两种鉴权头、非 2xx 带原文错误），复用现有 httptest 写法 |
| T004 | [#IL0Z5W](https://gitee.com/tombegin/i3-composer/issues/IL0Z5W) | 在 `internal/bff/server.go` 注册 5 条新路由（`GET/POST /api/projects/{id}/repo/baseline`、`POST /api/projects/{id}/issues/sync`、`GET/POST /api/units/{id}/review`），handler 先返回 501「未实现」，保证路由契约先可被测试触达 |

### Phase 2 共用读面（T005–T010）

| 任务 | Gitee | 任务原文 |
|---|---|---|
| T005 | [#IL0Z5X](https://gitee.com/tombegin/i3-composer/issues/IL0Z5X) | 在 `internal/store/repo_flow.go` 新建 `RepoBaselines` 投影：重放 `projects` 账本的 `project.repo.baseline`，按项目保留「最近一条为当前结论、历史全部保留」，返回 `map[projID]*RepoBaseline` |
| T006 | [#IL0Z5Y](https://gitee.com/tombegin/i3-composer/issues/IL0Z5Y) | 在 `internal/store/repo_flow.go` 新建 `ProjectReviews` 投影：重放单元账本的 `project.review.*`，按 (unit, number) 叠加 `opened` → `failed` → `read` 最新状态；返回 `ReviewsView` |
| T007 | [#IL0Z5Z](https://gitee.com/tombegin/i3-composer/issues/IL0Z5Z) | 在 `internal/store/repo_flow_test.go` 写 `RepoBaselines` 与 `ProjectReviews` 的重放测试：同一账本重放两次结果相同、只有 `failed` 时结论为「评审未开成」、`closed` 不得被读成 `merged`（对齐宪法 I 与 II） |
| T008 | [#IL0Z60](https://gitee.com/tombegin/i3-composer/issues/IL0Z60) | 在 `internal/store/project.go` 给 `Item` 加 `Source *ItemSource` 字段，并新增 `ItemSource` 结构（字段见 data-model.md §3）；`item.created` 投影把 payload 里的 `source` 读进 `Item.Source`，老账本无该字段时保持 `nil` |
| T009 | [#IL0Z63](https://gitee.com/tombegin/i3-composer/issues/IL0Z63) | 在 `internal/store/project.go` 增加 `FactItemSource` 投影分支：只覆盖 `Item.Source` 的来源状态/修订字段，不动 `Run/St/Version/Tag`；补测试 `TestItemSourceDoesNotEraseDeliveryHistory` 放 `internal/store/project_test.go` |
| T010 | [#IL0Z64](https://gitee.com/tombegin/i3-composer/issues/IL0Z64) | 在 `internal/store/projects.go` 的 `ProjectRow` 加 `Baseline *RepoBaseline` 与 `Reviews []ReviewRef`（只读汇总，供 `/api/projects` 一次带回）；`ProjectProjects` 重放时把 T005/T006 的结果合并进去 |

### Phase 3 US1 绑仓库读现状（T011–T023）

| 任务 | Gitee | 任务原文 |
|---|---|---|
| T011 | [#IL0Z66](https://gitee.com/tombegin/i3-composer/issues/IL0Z66) | 在 `internal/scm/tree.go` 实现 `Tree(ctx, client, Ref, branch)`：GitHub 走 `git/trees/{sha}?recursive=1`（处理 `truncated`），GitLab 走 `repository/tree?recursive=true&per_page=100` 并按 `X-Next-Page` 分页；返回统一 `TreeResult{Dirs, Files, Sample, Truncated}`，文件条目上限 2000 |
| T012 | [#IL0Z67](https://gitee.com/tombegin/i3-composer/issues/IL0Z67) | 在 `internal/scm/file.go` 实现 `File(ctx, client, Ref, commit, path)`：GitHub `contents?ref=`（base64 解码），GitLab `files/{path}/raw`；单文件上限 1 MiB，超限返回可读错误 |
| T013 | [#IL0Z68](https://gitee.com/tombegin/i3-composer/issues/IL0Z68) | 在 `internal/scm/scm_test.go` 补 `Tree`、`File` 的假服务用例（含 GitHub `truncated=true`、GitLab 两页分页、404 分支无提交） |
| T014 | [#IL0Z69](https://gitee.com/tombegin/i3-composer/issues/IL0Z69) | 在 `internal/bff/repo_baseline.go` 新建 `RepoDefaultBranch`（读仓库元信息拿默认分支）与 `repoHead`（读分支 head）；都走 `credentialFor` 解密凭据，不落账 |
| T015 | [#IL0Z6A](https://gitee.com/tombegin/i3-composer/issues/IL0Z6A) | 在 `internal/bff/repo_baseline.go` 实现 `buildBaseline`：空仓库 → `state=empty`；否则按树识别技术栈（`go.mod`/`package.json`/`Makefile`）、抽模块与关键依赖、识别测试命令 |
| T016 | [#IL0Z6B](https://gitee.com/tombegin/i3-composer/issues/IL0Z6B) | 在 `internal/bff/repo_baseline.go` 实现测试结论：有 `go.mod` 时读 `go.mod` + `*_test.go` 存在性，调用 `internal/pipeline` 的 Go 沙箱真跑 `go test ./...`，把 `pass/total` 写进结论；其他栈 `result="unknown"`、`reason="本轮未接该栈的执行器"` |
| T017 | [#IL0Z6C](https://gitee.com/tombegin/i3-composer/issues/IL0Z6C) | 在 `internal/bff/repo_baseline.go` 实现 `GET`/`POST` handler：`POST` 落 `project.repo.baseline`；`GET` 读投影 + 现查 head 算 `behind`/`checkedAt`/`checkedError`；权限 `ActPbc` |
| T018 | [#IL0Z6E](https://gitee.com/tombegin/i3-composer/issues/IL0Z6E) | 在 `internal/bff/projects.go` 的 `createProject` 里：带 `repo` 建项目成功后同步调一次 baseline 读取，失败写响应字段 `repoBaselineError` 但不回滚项目 |
| T019 | [#IL0Z6F](https://gitee.com/tombegin/i3-composer/issues/IL0Z6F) | 在 `internal/bff/project_repo.go` 的 `bindProjectRepo` 里同样补一次 baseline 读取（项目先绑后建也要有现状） |
| T020 | [#IL0Z6G](https://gitee.com/tombegin/i3-composer/issues/IL0Z6G) | 在 `internal/bff/repo_flow_test.go` 写 `TestRepoBaselineFromFakeGitLab`：假 GitLab 提供元信息/tree/文件/commits，断言落账 payload 与 `GET` 的 `behind`；再写 `TestRepoBaselineEmpty`（空仓库）与 `TestRepoBaselineTruncated`（树被截断不得声称全读） |
| T021 | [#IL0Z6H](https://gitee.com/tombegin/i3-composer/issues/IL0Z6H) | 在 `web/src/components/RepoFlowPanel.vue` 新建「仓库与需求来源」卡片：展示 provider/repo/branch、现状结论（commit、目录、栈、测试 `pass/total` 或 `unknown`+原因）、`behind` 提示与「重新读取」按钮；`data-testid`：`repo-baseline`、`repo-baseline-test`、`repo-behind` |
| T022 | [#IL0Z6I](https://gitee.com/tombegin/i3-composer/issues/IL0Z6I) | 在 `web/src/views/ProjectsView.vue` 挂载 `RepoFlowPanel`；在 `web/src/api.js` 加 `repoBaseline(id)` / `refreshRepoBaseline(id)` |
| T023 | [#IL0Z6J](https://gitee.com/tombegin/i3-composer/issues/IL0Z6J) | 在 `web/e2e/acceptance_repo_issue.cjs` 写场景 1（假 GitLab + 真实 BFF）：绑已有仓库 → 现状 commit 与假仓库一致；绑空仓库 → `state="empty"`；外部改 head → `behind=true` |

### Phase 4 US2 issue 进需求池（T024–T033）

| 任务 | Gitee | 任务原文 |
|---|---|---|
| T024 | [#IL0Z6K](https://gitee.com/tombegin/i3-composer/issues/IL0Z6K) | 在 `internal/scm/issues.go` 实现 `Issues(ctx, client, Ref, page)`：GitHub `GET /repos/{o}/{r}/issues?state=all&per_page=100&page=`（过滤带 `pull_request` 的条目）；GitLab `GET /projects/{id}/issues?state=all&per_page=100&page=`；统一 `Issue{Number, Title, Body, State, Revision(updated_at), Labels, URL}`，返回 `more bool` |
| T025 | [#IL0Z6N](https://gitee.com/tombegin/i3-composer/issues/IL0Z6N) | 在 `internal/scm/issues.go` 加 `IssueType(issue) (typ, typeFrom string)`：标签 `bug\|defect\|bugfix` → defect；GitLab `issue_type=incident` → defect；否则 feature + `typeFrom="default"` |
| T026 | [#IL0Z6O](https://gitee.com/tombegin/i3-composer/issues/IL0Z6O) | 在 `internal/scm/scm_test.go` 补 `Issues` 用例：GitHub 列表混入 PR 必须被过滤、GitLab 分页、标签大小写不敏感、无标签默认 feature |
| T027 | [#IL0Z6P](https://gitee.com/tombegin/i3-composer/issues/IL0Z6P) | 在 `internal/bff/repo_issues.go` 实现 `POST /api/projects/{id}/issues/sync`：校验 `unit` 属于本项目且未作废 → 读一页 → 全部解析成功后再逐条落账 → 返回 `read/limit/more/created/updated/unchanged/skipped` |
| T028 | [#IL0Z6Q](https://gitee.com/tombegin/i3-composer/issues/IL0Z6Q) | 在 `internal/bff/repo_issues.go` 实现幂等与合并：按 `(provider,repo,number)` 查已有 `Item.Source`；新条目 `AppendOp("issues/sync/<unit>/<num>/<revision>", FactItemCreated, Item{Source})`，变化条目落 `FactItemSource`；同 revision 直接计入 `unchanged` |
| T029 | [#IL0Z6V](https://gitee.com/tombegin/i3-composer/issues/IL0Z6V) | 在 `internal/bff/repo_issues.go` 处理边界：标题截断到 80 字但来源保留原文；空正文建单并标「正文缺失」；`more=true` 时响应里带 `limit` 让页面提示「还有剩余」 |
| T030 | [#IL0Z6X](https://gitee.com/tombegin/i3-composer/issues/IL0Z6X) | 在 `internal/bff/repo_flow_test.go` 写 `TestIssueSyncIdempotent`、`TestIssueSyncClosedReflected`、`TestIssueSyncMergesWithManualItems`（3 条断言各一段），验证账本事实而非 DOM |
| T031 | [#IL0Z6Z](https://gitee.com/tombegin/i3-composer/issues/IL0Z6Z) | 在 `web/src/views/ProjectsView.vue` 需求池表头加「来源」列：显示 issue 编号链接、`closed` 标「来源已关闭」；`data-testid="pool-source-<id>"` |
| T032 | [#IL0Z70](https://gitee.com/tombegin/i3-composer/issues/IL0Z70) | 在 `web/src/components/RepoFlowPanel.vue` 加「从仓库同步需求」：选择单元 + 触发按钮 + 结果摘要（`read/created/more`）；`web/src/api.js` 加 `syncIssues(projectId, unit)` |
| T033 | [#IL0Z73](https://gitee.com/tombegin/i3-composer/issues/IL0Z73) | 在 `web/e2e/acceptance_repo_issue.cjs` 写场景 2/3/4：三项出现与类型正确、二次同步无新增、关闭后来源状态更新 |

### Phase 5 US3 交付回写 PR/MR（T034–T046）

| 任务 | Gitee | 任务原文 |
|---|---|---|
| T034 | [#IL0Z74](https://gitee.com/tombegin/i3-composer/issues/IL0Z74) | 在 `internal/scm/reviews.go` 实现 `CreateReview(ctx, client, ReviewRequest)`：GitHub `POST /repos/{o}/{r}/pulls`（title/head/base/body），GitLab `POST /projects/{id}/merge_requests`（source_branch/target_branch/title/description）；返回 `Review{Number,URL}`，失败返回带平台原文的错误 |
| T035 | [#IL0Z76](https://gitee.com/tombegin/i3-composer/issues/IL0Z76) | 在 `internal/scm/reviews.go` 实现 `GetReview(ctx, client, ReviewRef)`：GitHub `pulls/{n}`（`state` + `merged`），GitLab `merge_requests/{iid}`（`state`）并规整成 `open\|merged\|closed` |
| T036 | [#IL0Z77](https://gitee.com/tombegin/i3-composer/issues/IL0Z77) | 在 `internal/scm/scm_test.go` 补 `CreateReview`/`GetReview` 用例：两家平台的请求体形状、422 原文透传、closed 未合并的规整 |
| T037 | [#IL0Z78](https://gitee.com/tombegin/i3-composer/issues/IL0Z78) | 在 `internal/bff/unit_review.go` 实现 `reviewDescription`：从单元投影取 HEAD 的工作项、关联 issue 链接、测试 `pass/total`、digest、tag；生成 Markdown（标题 `交付 <unit> <tag>`） |
| T038 | [#IL0Z7B](https://gitee.com/tombegin/i3-composer/issues/IL0Z7B) | 在 `internal/bff/unit_review.go` 实现 `POST /api/units/{id}/review`：校验 tag 在 HEAD 上、单 PBC 单元、按 `review/open/<tag>` OpID 幂等；成功落 `project.review.opened`，失败落 `project.review.failed`（带原文）并 502 |
| T039 | [#IL0Z7C](https://gitee.com/tombegin/i3-composer/issues/IL0Z7C) | 在 `internal/bff/unit_review.go` 实现 `GET /api/units/{id}/review`：读投影 + 现查平台；状态变化才落 `project.review.read`（OpID `review/read/<number>/<state>`）；失败保留账本结论并带 `checkedError` |
| T040 | [#IL0Z7E](https://gitee.com/tombegin/i3-composer/issues/IL0Z7E) | 在 `internal/bff/release.go` 的 `tagUnit` 成功分支里：读项目 `Repo`，`AutoPR=true` 时调 T038 同款逻辑，结果写进 tag 响应 `review`，失败写 `reviewError` 且不回滚 tag |
| T041 | [#IL0Z7F](https://gitee.com/tombegin/i3-composer/issues/IL0Z7F) | 在 `internal/wf/repo_commit.go` 让 `autoCommitRepo` 在 `AutoPR=true` 时提交到 `i3/<unit>/<commitNo>`（分支已存在且头部相同则复用），payload 增 `delivery` 标记；`AutoPR=false` 保持现有行为 |
| T042 | [#IL0Z7H](https://gitee.com/tombegin/i3-composer/issues/IL0Z7H) | 在 `internal/wf/repo_commit_test.go` 写 `TestAutoCommitRepoTargetsDeliveryBranch`：`AutoPR=true` 提交到交付分支、`AutoPR=false` 提交到绑定分支 |
| T043 | [#IL0Z7J](https://gitee.com/tombegin/i3-composer/issues/IL0Z7J) | 在 `internal/bff/repo_flow_test.go` 写 `TestUnitReviewOpenReadMerge`、`TestUnitReviewClosedNotMergedIsRejected`、`TestTagKeepsWhenReviewFails`（分支保护 422） |
| T044 | [#IL0Z7K](https://gitee.com/tombegin/i3-composer/issues/IL0Z7K) | 在 `web/src/components/RepoFlowPanel.vue` 加评审区：编号链接、状态标签（open/merged/closed→「评审未通过」）、「发起评审」「刷新状态」；`data-testid="unit-review"`、`"review-state"` |
| T045 | [#IL0Z7M](https://gitee.com/tombegin/i3-composer/issues/IL0Z7M) | 在 `web/src/components/AddProjectModal.vue` 加「交付后自动提交评审」勾选，随 `draft.repo.autoPr` 提交；`web/src/api.js` 加 `openReview(unitId, tag)` / `unitReview(unitId)` |
| T046 | [#IL0Z7N](https://gitee.com/tombegin/i3-composer/issues/IL0Z7N) | 在 `web/e2e/acceptance_repo_issue.cjs` 写场景 5/6/7：AutoPR 交付分支与 PR、merged 读回、422 后 tag 仍在且显示「评审未开成」 |

### Phase 6 US4 老流程回归（T047–T051）

| 任务 | Gitee | 任务原文 |
|---|---|---|
| T047 | [#IL0Z7O](https://gitee.com/tombegin/i3-composer/issues/IL0Z7O) | 在 `internal/bff/repo_issues.go` 实现 `backlogIssueRef`：按 Story 标题与 issue 标题的精确匹配返回 issue 链接（不做模糊匹配），只读不写；用于页面展示，不修改 `GenerateBacklogPlan` |
| T048 | [#IL0Z7P](https://gitee.com/tombegin/i3-composer/issues/IL0Z7P) | 在 `internal/bff/backlog_generation.go`（现有读取接口）的 Story 投影里附 `sourceIssue`（有则链接、无则 `null`），不改生成产物本身 |
| T049 | [#IL0Z7S](https://gitee.com/tombegin/i3-composer/issues/IL0Z7S) | 在 `internal/bff/backlog_generation_test.go` 补 `TestBacklogStoryLinksIssue` 与 `TestBacklogStoryWithoutIssueMarksNone` |
| T050 | [#IL0Z7T](https://gitee.com/tombegin/i3-composer/issues/IL0Z7T) | 在 `web/src/components/BacklogStories.vue` 显示来源 issue 链接或「无出处」标签；`data-testid="story-source-<id>"` |
| T051 | [#IL0Z7U](https://gitee.com/tombegin/i3-composer/issues/IL0Z7U) | 回归：跑 `go test ./internal/store/... ./internal/bff/... -count=1`，确认 `GenerateBacklogPlan` 相关既有测试无改动、全通过；记录到自测报告 |

### Phase 7 收尾证据（T052–T056）

| 任务 | Gitee | 任务原文 |
|---|---|---|
| T052 | [#IL0Z7V](https://gitee.com/tombegin/i3-composer/issues/IL0Z7V) | 在 `docs/selftest-005/自测报告.md` 写本轮报告：五套既有 Playwright + 新套件 `acceptance_repo_issue.cjs`，按「每轮干净账本、按顺序各跑一次」的口径 |
| T053 | [#IL0Z7W](https://gitee.com/tombegin/i3-composer/issues/IL0Z7W) | 更新 `AGENTS.md` 项目地图：`internal/scm` 增加「树/issue/评审」、`internal/bff` 增加 `repo_baseline.go`/`repo_issues.go`/`unit_review.go` |
| T054 | [#IL0Z7X](https://gitee.com/tombegin/i3-composer/issues/IL0Z7X) | 全量工程闸：`gofmt -l .` 无输出、`go vet ./...`、`go test ./... -count=1`、`npm --prefix web ci`、`npm --prefix web run build` |
| T055 | [#IL0Z7Y](https://gitee.com/tombegin/i3-composer/issues/IL0Z7Y) | 隔离环境下跑新套件：独立 daprd（独立 app-port/keyPrefix）+ 本地假 GitLab，`BASE=… RUN_TAG=repo1 node web/e2e/acceptance_repo_issue.cjs`，截图落 `docs/selftest-005/shots/` |
| T056 | [#IL0Z7Z](https://gitee.com/tombegin/i3-composer/issues/IL0Z7Z) | 对照 spec.md 的 SC-001..SC-006 逐条记录证据（哪条断言、哪条事实、哪张截图），结论写入自测报告 |

## 校验

- 条数 56，T001–T056 无缺号、无重复（按 issue 标题里的 `Txxx` 去重核对）。
- 每条 issue 正文非空，含完成口径；参考实现指向 fork 分支 `feat/repo-issue-flow`（未合并），仅作参考。
