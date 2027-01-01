> **归档瘦身说明**：本目录中的历史二进制截图、原始日志与 JSON 抓包已从 Git 仓库瘦身清理，仅保留文字验收结论（原文件路径已改为纯代码文本标注；`docs/selftest-v32/` 中由 README 与 Skill 引用的核心素材完整保留）。

# IL1QXP Gitee 任务分支提交验收

- 代码基线为 Gitee `main` 的 `513d81746ef39f1495efdb3b10f6fdcc05133e30`，包含 !81 的 v32、v26 回归更新及 !82 的构建页变更。
- 真实验收仓库为公开的 `tombegin/i3-composer-gitee-acceptance`，平台 ID `52063615`。独立应用监听 `18156`，专用 Dapr 端口 `18157`、`18158`，账本前缀 `il1qxp-real/`。应用入口为既有的 `POST /api/projects/{id}/repo/commit`，使用已签工作台会话、项目绑定和账本基线。该接口列在 [v32 自测报告](../../selftest-v32/自测报告.md) 的仓库提交约定中。
- 实际以受信配置仅授权单个项目、仓库 ID、绑定凭据和任务引用。使用仅限验收仓库的同一凭据完成 OpenAPI 和 Git HTTPS 鉴权。专用凭据来自本机凭据库，验收证据只记录平台对象与事实。

## 真实应用验收

| 断言 | 结果 |
| --- | --- |
| 访客和默认分支请求被拒绝 | 两次返回 403，项目事实流无新增，临时分支仍不存在。 |
| 以固定基线首次创建临时任务分支 | Git HTTPS 回读 `b46c491becf826e5c30e790612677849d60b2945`，Gitee OpenAPI 回读唯一父提交 `45071498b019885a01f0bec32f8bd423f6b5d62c` 及选定文件内容。 |
| 客户端等待超时后原样重试 | 客户端丢失第一次响应。用原键重试得到同一个 SHA，账本只有一条该操作的已提交事实。Git push 应答丢失和平台 SHA 回读失败分别由本地 HTTPS 夹具覆盖。 |
| 新键沿用旧操作基线 | 同一内容和说明用新键提交，返回 409，任务分支及项目事实流保持原样。 |
| 复用任务分支 | 将任务分支选为绑定基线并读取。用新键提交相同内容和说明，唯一父提交为首次 SHA，新 SHA 为 `8bd599ae37d962fbc9555aadb9a87470a0b252d5`。 |
| 无关文件被并发推进 | 已记录的基线保持原 SHA。另一执行者更新同一任务分支后，应用返回 409，远端继续指向并发提交 `c0cdcbc946175148e360f9a1da9634845ff2f1d3`，项目事实流无新增。 |
| 平台认证拒绝 | 将隔离账本中的凭据修订替换为合成无效值，应用返回 403，任务分支和项目事实流均无变化。 |
| 释放资源 | 精确旧头条件删除本次唯一临时分支 `i3/il1qxp-acceptance/8e7de47862`。再次读取 Git refs 确认临时分支不存在，`master` 仍为 `45071498b019885a01f0bec32f8bd423f6b5d62c`。 |

两条成功事实可从 同轮事实证据（`facts.json`） 核对。浏览器截图显示该独立应用 `/api/facts` 响应中两条实际提交回执，视图仅选取验收所需字段。 浏览器截图（`facts.png`）

## 本地失败边界

- 本地 Git HTTPS 夹具执行真实 Git 引用更新，覆盖合成有效只读身份在写服务返回 403、默认分支身份不符、文件路径冲突、写入窗口内的外部并发推进和提交成功后丢失服务端响应。
- 真实应用的 403 来自 Gitee OpenAPI 拒绝合成无效的认证。协调方另用旧凭据验证了真实 Gitee 写服务发现请求返回 403，属于独立的传输侧证据。
- 已持久领取写入权的旧请求只回读。外部删除新分支或把复用分支退回原 SHA 时，重试结果为不确定，没有再次提交。多个 BFF 实例同时领取只能有一个获得推送权。成功后追加 65 条其他事实，再用两个实例回读，原成功事实保持唯一。删除成功分支后再重放会报告冲突。
- Dapr 夹具允许初始 CAS 并模拟 GET 超时，领取成功不依赖后续 ETag 读取。第二次领取会返回 CAS 冲突。
- Git 子进程取消测试回收整个进程组，避免 helper 留持认证环境和输出管道。成功回读后的账本登记有独立的 8 秒上限，复核绑定与凭据后追加。
- 验收保留 AutoPR 关闭时零自动写入的约定。PR 创建、Gitee Issue 同步和预发及生产评审仍沿用已有边界。应用的权限拒绝和平台认证拒绝均不新增项目业务事实。

## 工程命令

```sh
go vet ./...
go test ./... -count=1
go test -race -count=1 -run 'TestGitee|TestCreateStateAcknowledgesCASWithoutReadingETag|TestProjectRepoBindTestAndCommit|TestAutoCommitRepoTargetsDeliveryBranch|TestVerifiedSkipsRepoForLegacyBindingWithoutAutoPR' ./internal/dapr ./internal/gitcred ./internal/scm ./internal/bff ./internal/wf
npm --prefix web ci
npm --prefix web run build
```

## 通用浏览器回归

候选和未经修改的 `513d817` 分别使用干净账本，按 v32、exec、flow、full、v26 顺序执行当前主干脚本。两轮的 v32 均为 77/78，exec 均为 40/41，flow 均为 43/43，full 均为 22/22。v32 和 exec 各有一条相同的验证页 DOM 断言失败。两轮 v26 均未登记预期的 AR-2，通过项仍是 AR-1，并在查找 AR-3 时超时退出。验证页和五份脚本在候选与基线之间没有差异。

## 启用边界

配置和操作见 [执行说明](../../EXECUTION.md)。Git lease 只约束授权任务引用，Gitee 仓库数字 ID、路径和独立默认分支属于部署期约束。启用期间应保留当前仓库和默认分支，管理侧调整前停用写入。应用会比较 OpenAPI 默认分支和 Git 符号 HEAD。部署可用 `GET /api/v5/repos/{owner}/{repo}`、`GET /api/v5/repos/{owner}/{repo}/branches/{branch}` 和 `git ls-remote --symref <repository> HEAD` 只读核对。 [Gitee 官方 API 契约](https://gitee.com/api/v5/doc_json) [Gitee 分支保护规则](https://help.gitee.com/enterprise/repo/%E8%AE%BE%E7%BD%AE%E4%BF%9D%E6%8A%A4%E5%88%86%E6%94%AF) [Git 引用条件更新](https://git-scm.com/docs/git-push)
