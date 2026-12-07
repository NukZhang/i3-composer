# 契约：issue 同步（需求池来源）

`POST /api/projects/{id}/issues/sync` — 手动触发一轮读取，把绑定仓库的开放 issue 读成指定单元的工作项。

## 请求

```jsonc
{ "unit": "fee" }
```

权限：`ActBacklog`（DA / PA）。`unit` 必须是本项目下已登记的 PBC 单元；不存在或已作废 → 400。

## 响应 200

```jsonc
{
  "unit": "fee",
  "read": 23,          // 本轮实际读到多少条
  "limit": 100,        // 单轮上限
  "more": false,       // 平台还有下一页时为 true；此时 read=limit
  "created": 18,       // 新建工作项数
  "updated": 3,        // 来源状态/修订有变化、只落了 item.source 的数量
  "unchanged": 2,      // 内容未变，未产生事实
  "skipped": 2,        // 被过滤掉的（PR、已排除标签等）
  "items": [           // 本轮新建或更新的工作项
    { "id": "US-05", "number": "12", "title": "缴费重复入账", "type": "defect",
      "typeFrom": "label", "state": "open", "url": "https://gitlab…/issues/12", "reason": "正文缺失" }
  ],
  "checkedAt": "2026-12-07 10:10"
}
```

`more=true` 时，页面必须显示「本轮读到第 100 条，还有剩余」——不得显示「已全部读取」（FR-010）。

`items[].reason` 表示本轮实读到的正文状态。空或纯空白为「正文缺失」，非空为 `""`。需求池和详情从事实投影的 `source.reason` 读取同一标记，原文通过来源链接回查。旧事实缺字段时表示正文状态未知。

## 幂等

- 预留编号的操作键为 `issues/sync-source/<unit>/<provider>/<repo>/<number>`，仓库标识和 Issue 编号按路径段转义。同步与手工建单、验收修复共用当前前缀的编号账本。同一来源重试复用预留编号，Issue 同步支持多位编号。
- 单元事实的操作键在来源键后附加 revision、请求尝试和 `/create` 或 `/source/<state>`。按单元账本序号追加 `FactItemCreated` 或 `FactItemSource`，竞争后重读工作项再决定响应计数。
- 重复读取相同的来源快照返回 `unchanged`，不追加事实。旧事实按原字段回放，旧操作键保留原值。
- 即使 revision 相同，首次确认旧快照的正文状态或正文有无发生变化都会追加一次 `item.source`。随后重复读取相同状态返回 `unchanged`。

## 错误

| 状态 | 场景 |
|---|---|
| 400 | 未指定单元 / 单元不属于本项目 / 项目未绑定仓库 |
| 409 | 凭据已吊销 |
| 409 | 账本并发写入重试耗尽，可以重新同步 |
| 502 | 平台不可访问：`{"error":"读取 issue 失败：HTTP 403 …"}`，不产生半截工作项 |

「不产生半截工作项」的实现：先读完一页、全部解析成功后再逐条落账；解析失败直接 502，不先落一半。

## 与本轮已有工作项的合并

- 存在 `(provider, repo, number)` 相同的工作项时视为同一条，只更新来源。
- i3 内手工创建的工作项不受影响（`Source=nil`），两类共存（FR-007）。
