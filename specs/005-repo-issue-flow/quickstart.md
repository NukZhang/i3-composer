# 快速验证

三条可执行路径：纯单测（不依赖网络）、本地假仓库全链路、真仓库人工核对。

## 1. 工程闸

```bash
go vet ./...
go test ./...
npm --prefix web ci
npm --prefix web run build
```

新增用例：

```bash
go test ./internal/scm/ -run 'TestTree|TestIssues|TestCreateReview|TestGetReview' -count=1
go test ./internal/store/ -run TestRepoFlow -count=1
go test ./internal/bff/ -run TestRepoBaseline|TestIssueSync|TestUnitReview -count=1
go test ./internal/wf/ -run TestAutoCommitRepoTargetsDeliveryBranch -count=1
```

## 2. 本地假 GitLab 全链路（无需外网）

启动隔离实例（沿用早期隔离验收做法，原 `docs/selftest-IL0GEU` 已归档清理：独立 daprd、独立 keyPrefix、独立 app-port），再：

```bash
BASE=http://127.0.0.1:9450 RUN_TAG=repo1 SHOTS=/tmp/shots \
  node web/e2e/acceptance_repo_issue.cjs
```

脚本自带一个本地假 GitLab（`httptest` 等价物：Node 侧用 `http.createServer`），覆盖：

1. 建凭据 → 建项目并绑定仓库 → 自动读出现状（断言 `project.repo.baseline`：commit、目录、栈、测试结论）。
2. 假仓库开 3 条 issue（1 功能、1 缺陷、1 无标签）→ 点「从仓库同步」→ 需求池出现 3 项，类型与链接正确。
3. 再同步一次 → 断言 `created=0 / unchanged=3`，账本没有新 `item.created`。
4. 关闭缺陷 issue 再同步 → 断言 `item.source` 落账、`Source.State=closed`，工作项历史不改。
5. 绑定 `AutoPR` 的项目：交付并打 tag → 断言 `project.repo.committed.branch="i3/<unit>/<commit>"` 与 `project.review.opened` 带 `number/url`。
6. 假仓库把该 MR 置为 merged → 读回 → 断言 `state=merged` 并落 `project.review.read`。
7. 假仓库返回 422 模拟分支保护 → 断言 tag 仍在、多一条 `project.review.failed`，页面显示「评审未开成」。

## 3. 真仓库人工核对（可选）

在一个真实的 GitLab 项目（含自建实例）上：

1. 配凭据、建项目、绑定已有仓库 → 现状结论里的 commit 与 `git rev-parse` 一致；文件数与目录可对回。
2. 在 GitLab 上开 issue，点同步 → 需求池条目链接点开就是那条 issue。
3. 用 `AutoPR` 走一次交付 → 仓库里出现 `i3/<unit>/<commit>` 分支与对应 MR；合并后读回状态为 merged。
4. 在仓库外推一个新提交 → 现状结论 `behind=true`，重新读取后 `behind=false`。

## 预期结果

- 所有断言以账本事实为准（`/api/projects`、单元 facts、`project.review.*`），不查 DOM 文案做业务判断。
- 未覆盖的栈（非 Go）在现状里一律 `test.result=unknown` + 原因，不能出现编造的测试条数。
- 验收报告保存于 `docs/selftest-005/`（历史截图与原始 JSON 抓包已从 Git 仓库瘦身清理，保留文字报告结论）。
