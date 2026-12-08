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
      "typeFrom": "label", "state": "open", "url": "https://gitlab…/issues/12" }
  ],
  "checkedAt": "2026-12-07 10:10"
}
```

`more=true` 时，页面必须显示「本轮读到第 100 条，还有剩余」——不得显示「已全部读取」（FR-010）。

## 幂等

- 操作键前缀为 `issues/sync-source/<unit>/<provider>/<repo>/<number>/<revision>`，各字段按路径段转义。`repo` 使用绑定记录里的仓库标识，`number` 使用 GitHub `number` 或 GitLab `iid` 的十进制字符串。
- 新建在前缀后加 `/create`，追加 `FactItemCreated`。来源变化加 `/source/<state>`，追加 `FactItemSource`，同一 revision 的关闭和重开分别落账。
- 重复读取相同的来源快照返回 `unchanged`，不追加事实。旧事实按原字段回放，旧操作键保留原值。

## 错误

| 状态 | 场景 |
|---|---|
| 400 | 未指定单元 / 单元不属于本项目 / 项目未绑定仓库 |
| 409 | 凭据已吊销 |
| 502 | 平台不可访问：`{"error":"读取 issue 失败：HTTP 403 …"}`，不产生半截工作项 |

「不产生半截工作项」的实现：先读完一页、全部解析成功后再逐条落账；解析失败直接 502，不先落一半。

## 与本轮已有工作项的合并

- 存在 `(provider, repo, number)` 相同的工作项时视为同一条，只更新来源。
- i3 内手工创建的工作项不受影响（`Source=nil`），两类共存（FR-007）。
