# 契约：项目现状读取

`GET /api/projects/{id}/repo/baseline` — 读最近一条 `project.repo.baseline` 结论 + 现算 `behind`。
`POST /api/projects/{id}/repo/baseline` — 现读仓库并落一条新结论。

## 请求

`POST` 无请求体（或 `{}`）。权限：`ActPbc`（PA）。

## 响应 200

```jsonc
{
  "id": "p-abc",
  "repo": { "provider": "gitlab", "repo": "group/proj", "branch": "main" },
  "baseline": {
    "commit": "9f1c…", "state": "read", "at": "2026-12-07 10:00", "by": "PA",
    "tree": { "dirs": ["cmd/"], "files": 128, "truncated": false, "sample": ["go.mod"] },
    "stack": { "language": "Go", "frameworks": ["net/http"], "modules": ["internal/bff"] },
    "test": { "command": "go test ./...", "result": "pass", "pass": 41, "total": 41,
              "scope": "repository" },
    "head": "9f1c…"
  },
  "behind": false,
  "checkedAt": "2026-12-07 10:05",
  "checkedError": null
}
```

- 没有结论时 `baseline=null`，`behind=null`。
- 现查 head 失败时 `behind=null`、`checkedError="仓库不可访问：<原文>"`；不影响旧结论的展示。

## 错误

| 状态 | 场景 | 响应 |
|---|---|---|
| 400 | 项目未绑定仓库 | `{"error":"项目还没有绑定仓库"}` |
| 401/403 | 未登录 / 角色无 `pbc` | 沿用现有错误映射，账本无新事实 |
| 404 | 项目不存在 | 现有 `errNotFound` 文案 |
| 409 | 凭据已吊销 | `{"error":"凭据 cred-1 已吊销"}` |
| 502 | 仓库不可访问 | `{"error":"读取仓库失败：HTTP 401 …"}`（带平台原文） |

`POST` 成功才落 `project.repo.baseline`；失败不落事实（避免「读失败」被当成结论）。

## 自动触发

新建项目带 `repo` 时：项目落账后同步调用一次 baseline 读取；失败不阻断建项目，只把错误写进响应 `repoBaselineError` 字段，页面提示「绑定成功，现状读取失败：…」，并提供「重新读取」。
