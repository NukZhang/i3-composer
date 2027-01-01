> **归档瘦身说明**：本目录中的历史二进制截图、原始日志与 JSON 抓包已从 Git 仓库瘦身清理，仅保留文字验收结论（原文件路径已改为纯代码文本标注；`docs/selftest-v32/` 中由 README 与 Skill 引用的核心素材完整保留）。

# IL1QXR Gitee 手动交付评审验收

启动时核对 Gitee `main` 为 `a927da77d4630f678e8ca874c0f80060b270f36e`，!83 已合并，合并树与验收提交树均为 `80cc323f6f257ff22ce95350472b02c661a835fd`。初版在 !84 的 `f44c86d` 上验收。专用仓库真实验收基于 !85 的 `2691dcff0ab768793de6c7379f82d18419356c3e`。最终本地复验基于包含 !86、!87 和 !88 的 `420932b6d1ced6188a9fb867093241a89a505cb4`，主干树为 `8a75e4f411b94a9be3a133ff517e5d7e87ec39f4`。重放后的被测提交 `d8041602ad9ae9e6a4acc08ea89b9f6cf6902050` 与真实验收后的 `5c05991` 补丁一致。 [工单](https://gitee.com/tombegin/i3-composer/issues/IL1QXR) [前置 PR](https://gitee.com/tombegin/i3-composer/pulls/83) [!88](https://gitee.com/tombegin/i3-composer/pulls/88)

复用原已签手动评审接口 `POST /api/units/{id}/review` 和状态接口 `GET /api/units/{id}/review`。部署端仅通过 `reviewBase` 为同一项目、公开仓库数字 ID、凭据和交付任务分支启用 PR。Gitee 创建表单固定传 `close_related_issue=false`。创建端点接收分支名，发出请求前检查源分支 SHA，详情读回仍须核对仓库、分支、交付标识和同一 SHA。 [部署和操作约定](../../EXECUTION.md#gitee-手动交付评审il1qxr) [Gitee 官方契约](https://gitee.com/api/v5/doc_json)

## 本地隔离夹具

| 断言 | 结果 |
| --- | --- |
| 授权控制 | 访客、只启用任务分支提交、仓库数字 ID 不符及任务分支变为默认分支时返回 403。无提交回执时返回 400。这些请求远端 POST 次数为 0，单元事实不变。 |
| 创建与重复登记 | 合成 `i3/gitee-app/1.0.1` 的 SHA 回执与平台分支匹配后创建 PR #8，目标为 `main`。返回 201 及真实回读的夹具编号、链接、源 SHA 和开放状态。重复请求和匹配的已存在 PR 不产生第二次远端 POST。 |
| 平台权限不足 | 夹具返回创建 POST 的 401/403 后，BFF 返回 403，单元事实不变。原请求可 CAS 转换自己仍持有的领取标记。恢复权限后先查回，只有匹配标记可重新领取。所有权变化后返回 502，远端 POST 仍为一次。 |
| 超时和并发 | 丢应答或调用方在平台接单后取消时，仅查回匹配的 PR。列表暂未出现时返回 502，实际发起者记录一条失败事实。两个 BFF 共用同一模拟 Dapr CAS，只有一个向 Gitee 夹具 POST，后续回读只登记一条 opened 事实。 |
| 精确复用与去重 | 既有开放 PR 在源、目标分支同 SHA 时正常读取。按详情确认候选，列表显示不同源 SHA 的关闭 PR 在详情精确匹配时仍可复用，历史的不同 SHA 详情不遮挡唯一精确结果。两个请求分别看到开放和关闭时都拿到实际落账的开放记录，单元事实与 opened 通知各一条。 |
| 源分支推进与回读错配 | 创建前已推进时返回 409，远端 POST 次数为 0。创建窗口内推进、详情目标分支改变或源仓库 ID 来自 fork 时返回 409，不登记 PR 证据。 |
| 状态和门禁 | 开放、关闭、重新开放、合并和未知状态按实际详情投影。开放且缺 `mergeable` 时显示「可合并性判不了」。生产评审门禁对照活动项目最新有效回执、PR 合并详情和固定 SHA 下的交付文件。产生新回执时旧 PR 返回 Unknown，归档项目的合并 PR 也无法放行。合并后清理源分支仍可用相符的固定 SHA 作证。 |
| 投影兼容 | Gitee 状态事实按项目、仓库 ID、tag 和 PR 编号归并。旧 GitLab 评审与 Gitee PR 编号相同的情况下，两条记录分别重放。 |

接口及发布门禁事实（`gitee-review-facts.json`） · 浏览器同轮事实（`browser-facts.json`） · PR 开放截图（`gitee-pr-open.png`） · 源提交变化截图（`gitee-pr-source-changed.png`）

!88 基线上的候选通过 `go vet ./...`、`go test ./... -count=1`、`npm --prefix web ci` 和 `npm --prefix web run build`。BFF、SCM、凭据、账本和 Workflow 专项竞态检查通过，使用 `I3_GITEE_REVIEW_EVIDENCE`、`NODE_PATH` 和 `CHROMIUM_PATH` 保存本轮浏览器证据。定向回归包括 !86 新增的仓库工程文件只读入口、GitLab 默认托管和同步、GitLab 发起失败后的回查与失败记录、AutoPR 交付分支、签名 Gitee 提交回执，以及原发布门禁。

单键领取转换另外通过隔离的 Dapr 1.19.0 与 Redis 验证。初始领取、由原所有者标记拒绝和新所有者重新领取均返回 204。旧 ETag 返回 500 事务冲突，状态保留新所有者。 Dapr CAS 回执（`dapr-cas.json`）

## !84 共用路径

!84 的默认托管入口面向未绑定外部仓库的单元，账本记录仍来自 GitLab。已绑定 Gitee 的项目创建单元时不进入默认托管。构建页原通用同步入口仍可能出现，其 `/api/units/{id}/repo/sync` 接口拒绝 Gitee。Gitee PR 只取项目账本里带任务分支写入操作标识和仓库数字 ID 的 Gitee 提交回执。GitLab 默认建仓与同步、旧绑定关闭 AutoPR、AutoPR 从绑定目标派生交付分支、Gitee 提交重放及发布门禁的针对性测试均有独立用例。

相对初版 `3359135`，修订了 Gitee 领取恢复、最新回执、归档项目门禁及精确复用和并发登记。GitHub 和 GitLab 的 401/403 创建应答仍进入原先的回查，缺少匹配评审时仍落失败事实并返回 502。专门的 GitLab 回归核对了创建前后各一次匹配查询和同一条失败事实。!85 的 `BuildView.vue` 接入源码浏览，`app.css` 调整通用页头换行和 GitLab 链接，以上两处属于主线改动，在 IL1QXR 净差异之外。 [!85](https://gitee.com/tombegin/i3-composer/pulls/85)

## 通用浏览器回归

主线与候选各用独立 Compose、Dapr、Redis、端口与干净账本。种子登记取服务共享账本，故独立 Redis 以各自默认前缀启动，等四个种子单元可见且 `pubsub.ok=true` 后依次执行五份脚本。

| 套件 | `f44c86d` 主线 | 初版候选 | 复核候选在 !84 上的对照 |
| --- | --- | --- | --- |
| v32 | 77/78 | 77/78 | 77/78，同一通用 PBC 脚手架待验 DOM 断言失败 |
| exec | 40/41 | 40/41 | 40/41，同一「前往验证」打开验收清单与交付物的 DOM 断言失败 |
| flow | 43/43 | 43/43 | 43/43 |
| full | 22/22 | 22/22 | 14/22，工具链账本记载无法确认自动测试沙箱已回收，工作流在测试阶段停止 |
| v26 | 35 条通过后退出 | 35 条通过后退出 | 35 条通过后退出，AR-2 仍为 `todo`，等待 AR-3 控件超时 |

!85 上的主线与候选启动预检均因 `dun` 基线自动测试无法确认沙箱回收，未写完演示种子，五套尚未启动。这些阻塞及失败均未计作行为闸通过。!86 在 `89c19ee` 新增 `GET /api/units/{id}/repo/files` 并复用 GitLab 同步的交付文件，改动构建页目录树和共享页头样式。签名评审路由仍在原路径。!88 更新的 v32、exec 和 v26 脚本直接用于最终主干与候选。最终复验使用同一隔离引擎里的 Go 1.26.1、Node 24.22.3 与原锁文件的 TypeScript 工具链。主干与候选依次运行，主干使用 `18262`，候选使用 `18263`，各自从四个种子单元和零发布批次开始。 [!86](https://gitee.com/tombegin/i3-composer/pulls/86)

| !88 最终复验 | `420932b` 主干 | `d804160` 候选 |
| --- | --- | --- |
| v32 | 78/78 | 78/78 |
| exec | 41/41 | 41/41 |
| flow | 43/43 | 43/43 |
| full | 22/22 | 22/22 |
| v26 | 80/80 | 80/80 |

两边五套均以 0 退出，行为闸通过。最终提交在被测代码上更新本轮验收证据。净差异包括 Gitee 交付评审的授权、创建、回读、事实投影、发布门禁、工作台入口及专项验收。构建目录树、全局样式、GitLab 工程文件路由和通用五套脚本均取自这版主干。 五套退出码、断言与被测树（`browser-gate.json`）

## 真实 Gitee 验收范围

公开平台读取核对了官方 OpenAPI、!83 的同仓库编号及 `merged` / `merged_at`、关闭 PR 的 `closed` 状态，以及列表的 `total_page` 和 `Link` 分页头。

获授权的验收仓库为 `tombegin/i3-composer-gitee-acceptance`（ID `52063615`）。本地独立应用 `18259`、Dapr `18260/18261` 使用单独 Redis，两轮各有独立账本和专用源、目标分支。

旧令牌验收中，签名入口实际提交并回读 `76f9faf4f003d8fb6dcd72ffd2484fb2ec66ff92`，准备状态返回 200 `ready`。唯一的创建 POST 被平台明确拒绝，BFF 返回 403，Dapr 标记为已拒绝，评审事实为零。 真实拒绝现场与清理证据（`gitee-real-denied.json`）

具 PR 权限的专用短期令牌验收使用 !85 上的修订应用。签名入口提交并回读 `7d52e13a30c58834c8d3bbaa291133d1abae5311` 后，创建请求返回 201，Gitee 详情显示 !1 开放、源 SHA 相符、`close_related_issue=0`。重复请求返回同一个 !1。实际关闭后，签名 GET 返回 200 和 `closed`。源分支产生了更晚的合规回执 `e1ebdbbcd7c37a46b0e154ac215fa8a9132a10b1`，旧 tag 的 GET 返回 `unknown`，POST 返回 409。账本保留一条登记、一条关闭回读，以及原 tag。 [验收 PR !1](https://gitee.com/tombegin/i3-composer-gitee-acceptance/pulls/1) 真实创建、复用、关闭与冲突证据（`gitee-real-positive.json`）

两轮验收结束后，各自的两个临时引用已按精确旧头删除，默认分支 `master` 一直为 `45071498b019885a01f0bec32f8bd423f6b5d62c`，开放 PR 均为零。正向的 !1 已关闭。合并证据由本地夹具及已有公开 PR 的只读核对覆盖。
