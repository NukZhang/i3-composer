# Phase 1 数据模型：仓库现状、需求来源、交付评审

事实是唯一权威；下面每个实体都给「落哪本账、由哪条事实产出、投影怎么读」。

## 1. 实体与账本归属

| 实体 | 账本 | 产出事实 | 谁写 |
|---|---|---|---|
| 项目仓库绑定 | `projects` | `project.repo.bound` / `project.repo.unbound`（已有） | BFF |
| 项目现状结论 | `projects` | `project.repo.baseline` | BFF（读仓库后） |
| 工作项来源 | 单元（PBC）账本 | `item.source`（新增）+ `item.created`（已有，payload 带 `source`） | BFF（issue 同步）/ 现有建单 |
| 交付提交 | 单元账本 | `project.repo.committed`（已有，payload 增 `branch`、`delivery`） | wf activity |
| 交付评审 | 单元账本 | `project.review.opened` / `project.review.failed` / `project.review.read` | BFF（tag 后 / 手动 / 读回） |

所有写入走 `Store.Append` / `AppendOp`，保留哈希链与 ETag CAS。跨账本读用 `AppendFor`，不改 `LEDGER_PREFIX` 语义。

## 2. `project.repo.baseline`（项目现状结论）

```jsonc
{
  "id": "p-xxx",                 // 项目
  "provider": "github|gitlab",
  "repo": "owner/name 或 group/project",
  "branch": "main",              // 仓库实际默认分支，不假设
  "commit": "abc123…",           // 结论依据的提交
  "state": "read|empty",         // empty = 空仓库，没有提交
  "at": "2026-12-07 10:00",
  "by": "PA",
  "tree": {                      // state=read 时才有
    "dirs":  ["cmd/", "internal/", "web/"],
    "files": 128,                // 树里文件条目总数
    "truncated": false,          // 树被平台截断时为 true，页面提示「只读到 N 条」
    "sample": ["go.mod", "cmd/i3-composer/main.go", "…前 20 条路径…"]
  },
  "stack": {
    "language": "Go",            // 识别到 go.mod → Go；package.json → Node；都没有 → unknown
    "frameworks": ["net/http", "Vue 3"], // 来自 go.mod require 与 package.json dependencies 的少量关键项
    "modules": ["internal/bff", "internal/store"] // 顶层目录下的二级包名（上限 20）
  },
  "test": {
    "command": "go test ./...",  // 识别到的测试命令；识别不到记 ""
    "result": "pass|fail|unknown",
    "pass": 41, "total": 41,     // 仅 result≠unknown 时给
    "scope": "repository",       // 与单元 test.run 区分：这是仓库体检，不是交付测试
    "reason": "本轮未接该栈的执行器" // unknown 时的原因
  },
  "head": "abc123…",             // 读取时仓库默认分支的真实 head，用于判断是否落后
  "behind": false                // 由读取接口现算（见 §5），不落事实
}
```

**规则**：
- `state=empty` 时 `tree/stack/test` 全空，`reason` 写「空仓库，首次交付时才写入」。
- `truncated=true` 时不得写「已全部读取」。
- `test.result` 只有 `go.mod` 存在且沙箱真跑成功才给 `pass/fail`；其他一律 `unknown` 并写 reason。
- 同一项目保留最近一条为当前结论，历史 baseline 全部保留（账本只追加）。

## 3. 工作项来源

工作项仍是 `store.Item`，新增字段：

```go
type ItemSource struct {
	Kind     string `json:"kind"`     // issue | i3
	Provider string `json:"provider,omitempty"` // github | gitlab
	Repo     string `json:"repo,omitempty"`
	Number   string `json:"number,omitempty"`   // GitHub number / GitLab iid
	Title    string `json:"title,omitempty"`    // 读取时的原始标题
	URL      string `json:"url,omitempty"`      // 直达链接
	Revision string `json:"revision,omitempty"` // updated_at
	State    string `json:"state,omitempty"`    // open | closed
	Type     string `json:"type,omitempty"`     // feature | defect
	TypeFrom string `json:"typeFrom,omitempty"` // label | issueType | default
	ReadAt   string `json:"readAt,omitempty"`
	Reason   *string `json:"reason,omitempty"` // nil 为未知，空字符串为已读到非空正文
}
```

- `Item.Source *ItemSource`，投影读 `item.created` 的 `source` 字段；老账本没有该字段时 `Source=nil`，页面显示「i3 内创建」。
- 后续状态变化（issue 关闭/重开、标题修订）另落 `item.source`：

```jsonc
{ "id": "US-05", "source": { "kind":"issue", "number":"12", "state":"closed", "revision":"2026-12-06T…", "readAt":"…" } }
```

投影只覆盖「来源那部分的字段」，不动 `Item` 的交付状态（`Run/St/Version/Tag`）——关掉 issue 不能抹掉交付历史（FR-009）。

**状态联动**：issue 关闭 → `Source.State="closed"`，工作项本身 `St` 不变；已进池/已交付的历史事实一条不动。重开 → `state=open`。

## 4. 交付评审事实

```jsonc
// project.review.opened
{
  "unit": "fee", "item": "US-03", "commit": "1.0.3", "tag": "v3.4.0",
  "provider": "gitlab", "repo": "group/proj",
  "number": "17",                       // PR / MR 编号
  "url": "https://gitlab.example.com/group/proj/-/merge_requests/17",
  "head": "i3/fee/1.0.3", "base": "main",
  "at": "…", "by": "PA"
}
// project.review.failed
{ "unit": "fee", "item": "US-03", "commit": "1.0.3",
  "error": "分支保护：main 不允许直接推送", "at": "…", "by": "PA" }
// project.review.read
{ "unit": "fee", "number": "17", "state": "merged", "merged": true,
  "commit": "abc…", "at": "…" }
```

`ProjectReviews` 投影规则：
- 对每个 (unit, number) 取最后一条 `opened`，再叠加最近一条 `read` 的 `state/merged`。
- 只有 `failed` 没有 `opened` 时，结论是「评审未开成」，不是「未评审」。
- 同一交付重复发起时以最后一条 `opened` 为准（允许重开评审，历史保留）。

## 5. 派生只读字段（不落事实）

| 字段 | 算法 | 为什么现算 |
|---|---|---|
| `baseline.behind` | 现查仓库默认分支 head，与 `baseline.head` 比较 | 「是否落后」随时间变化，落事实会立刻过期 |
| `review.checkedAt` / 实时状态 | 现查平台 | 同上 |
| `item.source.state` 的实时性 | 不现查 | 关闭/重开只在同步时体现，与「读到哪一刻」口径一致 |

现算的字段随响应带 `checkedAt`；失败时字段为 `null` + `checkedError`，不给假值。

## 6. 校验与边界

- issue 标题超过 80 字时截断到 80 并在来源里保留完整标题（`Item.Title` 上限沿用现有 80）。
- 同一 issue 读成两个工作项：以 `(provider, repo, number)` 唯一确定；若已存在则只更新来源，不新建。
- 一个工作项多个 issue：目前不支持（`Item.Source` 单值）；合并场景按「拆成多条」处理，写入文档说明。
- 空或纯空白正文 issue 照建，`type` 按标签或默认值，`reason` 标「正文缺失」。真实同步读到非空正文时写入空字符串清除提示。旧事实省略 `reason` 时保留此前判定，尚无判定时保持未知，直到真实同步补齐。
