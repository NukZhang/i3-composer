# 契约：交付评审（PR/MR）

`GET /api/units/{id}/review` — 读回评审记录及平台状态。关闭 AutoPR 时也可核对当前 tag 的手动评审准备状态。
`POST /api/units/{id}/review` — 手动发起一次评审（打 tag 后由 `AutoPR` 自动调用，这里是显式入口）。

只适用于单 PBC 单元；Agent 单元的定义制品没有可评审的代码差异 → 400「Agent 单元没有代码评审」。

## POST 请求

```jsonc
{ "tag": "v3.4.0" }
```

- `tag` 必须是 HEAD 上已存在的 tag；未打 tag → 400「先打 tag 再提评审」。
- 权限使用已签工作台会话的 `ActTag`。评审是向仓库写入，与打 tag 同一档权限。
- 手动入口使用当前绑定仓库中的 `i3/<unit>/<commitNo>` 交付分支和绑定目标分支。i3 按分支提交 SHA 核对 tag 锁定的源码。发起新评审时，分支缺失、与目标同头或源码不符时提示如何准备。回读既有 Gitee PR 时，目标分支追上源提交仍可回读实际状态。

## POST 响应 201

```jsonc
{
  "unit": "fee", "tag": "v3.4.0", "commit": "1.0.3",
  "review": { "number": "17", "url": "https://…/merge_requests/17",
              "head": "i3/fee/1.0.3", "base": "main", "state": "open", "merged": false,
              "provider": "gitlab", "repo": "group/proj" }
}
```

工作台权限拒绝、Gitee 绑定授权拒绝或 Gitee 平台明确返回 401/403 时，手动入口返回 403，评审不新增业务事实。GitHub 和 GitLab 的创建失败沿用只读回查，查不到匹配评审时返回 502。Gitee 已授权且实际尝试发起评审后，平台失败或结果仍无法确认时也返回 502：

```jsonc
// 502
{ "error": "发起评审失败：HTTP 409 {\"message\":\"Another open merge request already exists for this source branch\"}" }
```

502 的发起失败记录为 `project.review.failed`，tag 保留。Gitee 请求若只回读他人领取的创建、或核对出源提交及 PR 不符，则按相应状态返回且不登记发起失败。

## GET 响应 200

```jsonc
{
  "unit": "fee",
  "review": null,               // 还没有评审
  "checkedAt": "2026-12-07 10:20",
  "checkedError": null
}
// 或
{
  "unit": "fee",
  "review": { "number": "17", "state": "merged", "merged": true,
              "commit": "abc…", "readAt": "2026-12-07 09:00",
              "checkedAt": "2026-12-07 10:20" },
  "checkedError": null
}
```

- 现场读平台失败时：`review` 保留账本里的最后结论（带 `readAt`），`checkedAt` 为尝试时间，`checkedError` 带平台原文。
- `state` ∈ `open | merged | closed`。**`closed` 且 `merged=false` 显示「评审未通过」**，不得显示「已交付」。
- Gitee 由部署端配置 `reviewBase` 授权当前项目、公开仓库 ID 和任务分支的手动评审。`review.headSha` 是已回读的源提交，`review.mergeable` 缺省表示可合并性未知。最新有效提交回执、PR 详情源提交或目标分支与登记的评审不符时，返回 `checkedError` 和 `state: "unknown"`，保留账本上已有事实。平台状态本身缺少证据也显示 `unknown`。
- 状态变化时落 `project.review.read`（OpID `review/read/<number>/<state>`），不变化时只回 `checkedAt`。
- 当前 HEAD 已打 tag 时，响应顶层的 `tag`、`commit` 识别本次交付，`review.tag` 识别已有评审所属的交付。
- 关闭 AutoPR（含旧绑定缺省）且当前 tag 尚无评审记录时，`preparation` 带回预期源分支 `head`、已解析的目标分支 `base`、源码版本 `codeVersion` 及绑定的 `subdir`。状态为 `blocked`（附原因）、`unknown`（判不了，附原因）、`ready`（源码和分支核对通过），或 `existing`（平台已存在匹配本次交付的评审，可通过原手动入口登记）。
- 准备状态检查沿用 GET 的 `ActPbc` 权限，仅读平台并返回现场结论。手动 POST 仍会查找已有评审，必要时重新核对分支和源码后创建评审。

## 发布准入

预发和生产创建批次前，实时读取 PR/MR。带代码的单元必须有当前项目和 tag 的评审记录，Git 必须确认已经合并，且 PR/MR 源提交内的交付文件必须与固化的源码逐一相符。当前交付标识覆盖账本前缀、单元、tag、提交号、提交树和构建摘要。仓库读回失败、历史缓存或缺少证据一律无法通过。准入失败返回 400，缺证据时响应包含 `gate.unknown: true`，并且没有发布、部署或评审写入。

通过的评审随 `release.batch.created` 的单元项写入可选的 `gitReview`。SIT/UAT 默认沿用原有准入，设置服务端 `I3_RELEASE_TEST_REQUIRE_GIT_REVIEW=1` 可启用评审门禁。

Gitee 发布证据还须与当前活动项目、仓库数字 ID、绑定目标分支和最新有效提交回执的完整 `headSha` 相符。PR 已关闭但仍未合并时拒绝。PR 已合并且 SHA 证据仍匹配时，可从固定提交读取源码，源分支可正常清理。详情缺少可确认的身份、源提交或合并结论时返回 Unknown。

## 自动路径

`tagUnit` 成功落 `tag.created` 后：
1. 读项目 `Repo`；没有绑定或 `AutoPR=false` → 直接返回，不写仓库。
2. `AutoPR=true` → 调 `POST` 同款逻辑（OpID `review/open/<tag>`），结果写进 tag 响应 `review` 字段。
3. 失败不撤销 tag：`writeJSON` 仍 201，带 `reviewError`，页面同时显示两者（SC 明确「已打 tag / 评审未开成」）。

## 分支与差异

- `AutoPR` 开启时，`autoCommitRepo` 已把提交推到 `i3/<unit>/<commitNo>`；评审 head 就是这个分支。
- `AutoPR` 关闭或旧绑定没有该字段时，验证和打 tag 均不自动写仓库。手动动作只创建评审，保留历史仓库提交、tag 与评审。
- 缺少落账记录时，先在绑定仓库按源、目标分支和交付标识查回。Gitee 只把详情与当前源 SHA、仓库数字 ID、分支和标识完全匹配的 PR 作为复用候选。两个请求同时登记同一个 PR 时返回实际落账结果，首次登记发布 opened 通知。
- Gitee 创建结果不明确时只查回。仅创建 POST 明确返回 401/403 时，该请求可用 CAS 将自己的领取标记转为已拒绝。恢复权限后，相同交付先查回，找不到匹配 PR 时再由一个请求取得新的发送权。
- Gitee 已登记 tag 固定使用同一 PR 身份。当前任务回执推进后，旧 PR 的评审事实只作历史。要评审新源 SHA，使用新 i3 交付提交与 tag，并显式授权对应的新任务分支。
