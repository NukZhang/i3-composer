# Phase 0 研究：仓库读取、issue 同步与评审回写

结论先行：四段能力都走平台 HTTP API，不引入 git 客户端。GitHub 与 GitLab 的接口形状差异收在 `internal/scm`，BFF 只消费「平台无关的结论」。下面每条记下选择、理由与被否掉的替代。

## 1. 现状读取用哪套接口

**决定**：先取仓库元信息拿默认分支，再按分支取提交号与整棵树，最后按路径拉需要读的少量文件（清单文件、`go.mod`、测试入口）。

- GitHub：`GET /repos/{o}/{r}` → `default_branch`；`GET /repos/{o}/{r}/git/ref/heads/{branch}` → commit sha；`GET /repos/{o}/{r}/git/trees/{sha}?recursive=1` 一次拿全树；`GET /repos/{o}/{r}/contents/{path}?ref={sha}` 读单个文件（返回 base64）。
- GitLab：`GET /projects/{id}` → `default_branch`；`GET /projects/{id}/repository/commits?ref_name={branch}&per_page=1` → commit id；`GET /projects/{id}/repository/tree?ref={sha}&recursive=true&per_page=100` 分页拿树（`X-Next-Page`）；`GET /projects/{id}/repository/files/{path}/raw?ref={sha}` 读文件。

**理由**：树接口一次就能给出全部路径，比逐个目录递归快且页数可预期。文件读取只挑「能判断技术栈与测试方式」的少数路径，避免把整仓拉下来。

**否掉的替代**：
- 克隆仓库到本地再读：要装 git、要处理大仓与子模块，还会把凭据落到工作区；与宪法「真实执行链」不冲突但成本高得多。
- 只读 README：无法核对「目录与文件真实存在」，FR-003 要求逐条对回。

**边界**：树条目上限 2000（GitHub 对大仓 `truncated: true` 时如实说明「只读到 N 条」）；单文件上限 1 MiB；拉文件失败按 `unknown` 记账，不阻断整体结论。

## 2. 空仓库怎么判定

**决定**：`GET` 分支引用返回 404（GitHub 分支无提交 / GitLab 仓库无提交）或树为空数组时，绑定照常落 `project.repo.bound`，但**不落** `project.repo.baseline`，改为落一条 `project.repo.baseline` 且 `state="empty"`。首次交付时正常提交即视为「已被交付写过一次」。

**理由**：FR-005 要求「记录绑定但不写入任何提交，并说明首次交付才写入」。把「空」也作为一种现状结论落账，页面不必区分「没读过」与「读出来是空」。

**否掉的替代**：空仓库时连绑定都拒绝——违反 FR-001（允许绑空仓库）。

## 3. issue 读取的范围、分页与去重

**决定**：读取 `state=all`，单轮最多 100 条（1 页 `per_page=100`），按（编号，修订号）去重；`updated_at` 变化才落新事实。

- GitHub 的 issue 列表**会混入 PR**：必须过滤带 `pull_request` 字段的条目，否则 PR 会被当成需求。
- GitLab 的 issue 用 `iid`（项目内编号）作为外部编号；GitHub 用 `number`。
- 「缺陷」判定：优先看标签（`bug` / `defect` / `bugfix`，大小写不敏感），否则按 GitLab `issue_type`；都没有则标 `feature` 并在投影里带 `typeSource="default"`，让页面能看出「这是默认值，不是仓库说的」。
- 幂等 OpID：`issues/sync/<unit>/<issueID>/<updated_at>`。同一 issue 内容没变就不产生事实（FR-008）。

**理由**：一轮一页，结果里如实报 `read=100, more=true`，对应 FR-010 与边缘情况「数百条 issue」。

**否掉的替代**：翻完所有页——请求量不可控，且「没人手动点同步」不成立。

## 4. 同步必须选一个交付单元

**决定**：`POST /api/projects/{id}/issues/sync` 请求体带 `unit`；工作项落在这本 PBC 账上，`Item.Source` 记录来源。

**理由**：现有需求池是「项目下所有单元工作项按 ID 合并」（`inbox` 读的是各单元账本）。工作项要有账本归属才能走准入、发起与交付。不选单元就得发明「项目级工作项」这一新模型，与现有 `store.Project` 投影、编号分配、item status 全都要另开一套。

**否掉的替代**：
- 项目级工作项账本：新模型，准入/发起/打 tag 全要另写，违背「界面操作还是当前设计」。
- 每条 issue 自动建单元：单元是交付边界，一条 bug 不构成交付单元。

## 5. 自动评审时的提交分支策略

**决定**：`AutoPR` 开启时，交付提交推到 `i3/<unit>/<commitNo>`，PR/MR 的 source 是这个分支，target 是绑定分支。关闭（含旧绑定缺省）时遵循 FR-012，仅在账本内完成验证和 tag，操作者在仓库准备相同命名的交付分支后可发起手动评审。历史仓库提交继续保留。

**理由**：GitHub 对「head 与 base 无差异」的 PR 返回 422，GitLab 返回「Another open merge request already exists」或空 diff。既然现在提交直接写目标分支，直接开 PR 在两家平台上都拿不到可评审的变更。改走交付分支后，PR 里有真实 diff，评审状态才有意义。

**否掉的替代**：
- 保留直接提交目标分支，PR 用「反向」分支（目标分支 → 交付分支）：语义颠倒，合并按钮做的事与「合入主干」相反。
- 不开 PR，只推分支：用户明确要 PR/MR 全链路。

**何时落事实**：`tag.created` 落账后（tag 是已发生的事实，不能被后续网络失败抹掉）。PR 失败另落 `project.review.failed`，带平台原文；页面同时显示「已打 tag / 评审未开成」。

## 6. 评审状态怎么读回

**决定**：`POST /api/units/{id}/review` 是「发起」；`GET /api/units/{id}/review` 是「读回」，每次读取现场查平台，返回 `state`（open / merged / closed）、`merged`、`checkedAt`，并以 OpID `review/read/<reviewID>/<state>` 落一条 `project.review.read`，使「读到过什么、什么时候读的」有账可查。

**理由**：FR-013 要求「标注读取时间与所依据的提交」。读回本身也是事实（读了才知道状态），但不该每秒落账——只有状态变化才落新事实，未变化时只在响应里带 `checkedAt`。

**状态映射**：
- GitHub：`state=open` + `merged=false` → open；`merged=true` → merged；`state=closed` + `merged=false` → closed（评审未通过）。
- GitLab：`state=opened/merged/closed` 直接对应；`closed` 且未合并同样标「评审未通过」。

**否掉的替代**：后台轮询——用户已明确「手动触发」，轮询与之一致性冲突且请求量不可控。

## 7. 现状里的测试结论从哪来

**决定**：识别到 `go.mod` 时，把「技术栈=Go 模块」与「测试命令=`go test ./...`」写入结论，并调用现有 `internal/pipeline` 的 Go 沙箱真跑一次，把 `pass/total` 与沙箱镜像写进事实；否则只报识别到的测试命令（读 `package.json` scripts / `Makefile` / 无），`result="unknown"`，`reason="本轮未接该栈的执行器"`。

**理由**：宪法 III 要求真实执行链；做不到的栈要明说「本轮不产出结论」，不能编条数。同时这一条要和现有 PBC 测试区分开——它是「仓库现状体检」，不占用单元的 `test.run`。

**否掉的替代**：所有栈都跑——Node 沙箱需要先装依赖（`npm ci` 需要网络），与现有沙箱「无网络」约束冲突；首轮只做 Go。

## 8. 平台与自建实例

**决定**：GitHub（含 GitHub Enterprise，`baseUrl` 非空即自建）与 GitLab（含自建，必须 `baseUrl`）同轮覆盖，与 `gitcred.NormalizeProvider` / `APIBase` 现有约束一致。鉴权：GitHub `Bearer`，GitLab `PRIVATE-TOKEN`（复用 `Ref.do`）。

**理由**：FR-020 已澄清为两者都做；现有凭据模型已支持两家的自建地址。

## 9. 与 PRD → Backlog 老路径的关系

**决定**：不改 `GenerateBacklogPlan`；只在 `BacklogStory` 已有的 `Sources` 之外，给由 issue 同步生成的 Story 在投影里带 `sourceIssue` 链接（页面显示「来自 #12」），没来源的条目显示「无出处」。老路径的生成逻辑一行不动。

**理由**：FR-016 与已验收的 PRD 流程必须逐字不变（SC-005）。
