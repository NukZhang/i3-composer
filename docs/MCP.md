# Ginloop 侧 MCP 服务器（Gitee #IL367H / #IL5Q0M / #IL5UHK / #IL5X7M / #IL5XCU）

本文是 MCP 接入的唯一口径：协议与传输选择、十四个工具的语义（6 个项目/BRD 工具 + 6 个交付单元 PRD/AT 工具 + 2 个交付单元原型工具）、
平台级全项目令牌与两级默认路由（Project → Unit，A 方案）、鉴权与幂等、WorkBuddy 侧的配置与 5 个 Skill 套件安装分工、安全边界，以及**没做**与演进预留的部分。

配套代码：

- `internal/mcp/mcp.go` + `internal/mcp/unit_artifacts.go` + `internal/mcp/prototypes.go` —— 协议层（JSON-RPC 2.0、握手、十四张工具名片、项目与交付单元两级路由决策表、错误码）。只依赖一个 `Service` 接口，能单独测。
- `internal/bff/mcp.go` + `internal/bff/mcp_unit_artifacts.go` + `internal/bff/mcp_prototypes.go` —— 鉴权、平台级/存量单项目令牌生命周期、Dapr 偏好键（`lastProject` 与 `lastUnitsByProject`）与十四个工具实现（复用既有项目、单元、BRD/PRD/AT 读写、模板体检及原型内容寻址存储/交付路径）。
- `internal/bff/templates_skills.go` + `workbuddy-skills/` —— 标准模板统一下载（`/api/templates/{brd,prd,at}`）、WorkBuddy 5 Skill 套件内嵌 zip 打包下载（`/api/integrations/mcp/skills.zip`）与 AT 实时解析体检（`/api/artifacts/at/check`）。
- `internal/domain/prd_at_template.go` —— PRD / AT 标准模板与确定性体检器（AT 严格复用 `DeliveryChecksFromAT` 并拆解常见解析陷阱）。
- `internal/store/mcp_tokens.go` —— 令牌事实与投影（账本只落元数据与掩码，不含明文与摘要；存量无 `scope` 事实零迁移归一化）。
- `web/src/components/McpAccess.vue` + `web/src/mcpAccess.js` —— 配置页的「MCP 接入」平台级区块与展示层纯函数。
- `internal/bff/mcp_test.go`、`internal/bff/mcp_unit_artifacts_test.go`、`internal/bff/mcp_prototypes_test.go`、`internal/bff/templates_skills_test.go`、`internal/mcp/mcp_test.go`、`internal/mcp/unit_artifacts_test.go`、`internal/mcp/prototypes_test.go`、`internal/domain/prd_at_template_test.go`、`internal/store/mcp_tokens_test.go`、`web/test/mcpAccess.test.mjs`、`web/e2e/acceptance_mcp.cjs` —— 单测与验收脚本。

## 一、方向：客户机上的 WorkBuddy 连到服务器

平台部署在服务器，WorkBuddy 跑在客户机。服务器读不到客户机文件系统，也不能要求客户为每台机器
开入向端口，所以方向是**反过来的**：

```
客户机 WorkBuddy ──(出站 HTTP，Bearer 令牌)──▶ 服务器 Ginloop POST /mcp
```

WorkBuddy 桌面端支持自定义连接器：用户级配置位于 `~/.workbuddy/mcp.json`（无前导点，对应 WorkBuddy「连接器 → 自定义连接器 → 添加 MCP」实际读取路径；项目级或插件级才使用 `.mcp.json`），其 `mcpServers` 里可以加
`type: "http"` 的服务器，字段是 `url` 与普通键值对象 `headers: { "Authorization": "Bearer <令牌>" }`
（已从 WorkBuddy 5.12.3 / 5.13.2 运行时核实：`hasStaticAuthorization` 通过 `headers.Authorization` 识别静态 Bearer 头，
`StreamableHTTPClientTransport` 的 `normalizeHeaders` 仅接受键值对象或 `[k, v]` 二元组；
数组格式 `[{name, value}]` 仅为其内部 ACP 协议类型，直接写入 `mcp.json` 会导致静态鉴权失效或头解析异常；
首次添加该自定义 MCP 连接器后，需在 WorkBuddy「连接器 → 自定义连接器 → MCP 服务管理」界面点击「信任」确认才会启用工具）。
因此**不需要分发任何客户端程序**。

## 二、协议与传输

- 端点：`POST /mcp`，路径可用 `I3_MCP_PATH` 覆盖（必须以 `/` 开头，不能是根路径，不能带查询串）。
  配置错误时进程启动失败，不会悄悄回落默认值让人猜。
- 传输：JSON-RPC 2.0 over HTTP POST，请求与响应都是 `Content-Type: application/json`。
- 无状态：不签发、不校验 `Mcp-Session-Id`；客户端若发来，忽略即可。
- 不做 SSE 流式响应；一次请求一个 JSON 响应。
- 不支持 JSON-RPC 批量请求（一次只处理一个对象，便于定位失败的那一条）。
- 单次请求体上限 8 MiB + 600 KiB（BRD/PRD/AT 正文上限 1 MiB，原型原件上限 5 MiB，Base64 与 JSON 转义均留足余量）。

**为什么无状态、为什么不 SSE：**

1. 六个工具都是「读一次 / 校验一次 / 写一次」的短请求，没有需要服务端主动推送的进度或长任务；
   开 SSE 只是多一条长连接与断线重连的状态机，没有对应收益。
2. 无状态意味着任一请求可以落到任一 BFF 副本，不需要为握手在 Redis 里再存一份会话状态。
   握手之后的「会话」只剩令牌本身（平台级全项目令牌在 Dapr 偏好键记录 `lastProject`，存量单项目令牌绑定单项目），鉴权在 HTTP 层完成。
3. 不 SSE 也不影响迁就：需要流式的客户端（例如想收 progress notification 的）可以照常 POST，
   只是收不到流式事件——协议上这是合法的（响应就是一条 JSON）。

### 方法

| 方法 | 行为 |
|---|---|
| `initialize` | 返回 `protocolVersion`、`capabilities: { tools: {} }`、`serverInfo: { name: "ginloop", version }`、一段 `instructions` |
| `notifications/initialized` | 通知：HTTP `204`，无响应体 |
| `ping` | 回空 `result`，握手期客户端常调 |
| `tools/list` | 十四个工具的 `name` / `description` / `inputSchema`（不提供 `create_project` / `create_unit`） |
| `tools/call` | 按 `name` 分发，返回 `{ content: [{type:"text", text}], isError? }` |

其他通知（任意以 `notifications/` 开头的无 id 请求）一律 `204`，不回错误对象——
回一个错误会被客户端当成「请求得到了响应」而报协议错误。

**版本协商**：支持 `2025-06-18`（当前正式版）与 `2025-03-26`（streamable HTTP 形状与本实现相同）。
客户端给的版本在支持列表里就回它给的版本；不在列表里（或没给）就回支持的最高版本 `2025-06-18`。
理由：MCP 的版本协商是「客户端提议、服务端定夺」，服务端回一个自己真能按它解释响应的版本，
比硬回客户端的版本更诚实——回一个不支持的版本号只会让客户端按错误的规则解析响应。

### 错误码

| 场景 | JSON-RPC `code` | HTTP |
|---|---|---|
| 请求体不是合法 JSON | `-32700` | 400 |
| `jsonrpc` 不是 `"2.0"`、批量请求、请求体为空 | `-32600` | 400 |
| 未知方法 | `-32601` | 200 |
| 参数错（缺必填、类型不对、未知工具名） | `-32602` | 200 |
| 内部错误 | `-32603` | 200 / 503（未装配） |
| 缺失 / 错误 / 已吊销 / 已轮换的令牌 | `-32001` | 401 |
| 令牌有效但跨项目 | `-32002` | 403 |
| `Content-Type` 不是 JSON | `-32600` | 415 |

工具自身的失败（版本不存在、正文超限）**不是** JSON-RPC 错误：它们是
`result: { content: [{type:"text", text:"…原因原文…"}], isError: true }`。
这样客户端才能把这句话原样展示给用户——「版本 v9.9 不存在」和「请求不合协议」是两件事。

## 三、十四个工具与两级默认路由（Project → Unit）

### `list_projects`

入参：`{ "query": "可选：按项目名 / id / 工作空间名关键字筛选" }`

返回 JSON 文本块（**仅列出已有活跃项目，不含已归档项目；不提供自动新建项目能力**）：

```json
{
  "tokenScope": "all",
  "lastProject": "p7e69",
  "lastProjectName": "GinSpace（锦域）园区版",
  "lastProjectValid": true,
  "total": 2,
  "matched": 2,
  "projects": [
    {
      "id": "p7e69",
      "name": "GinSpace（锦域）园区版",
      "workspaceId": "w01",
      "workspaceName": "智慧园区",
      "latestBrdVersion": "v0.2",
      "brdStatus": "draft",
      "brdPageUrl": "https://i3.example.com/?view=brd&project=p7e69",
      "isLastProject": true
    }
  ],
  "note": "仅列出 Ginloop 已有活跃项目；MCP 不支持自动新建项目，如需新建请先在 Ginloop 工作台创建。"
}
```

- 排序规则：`isLastProject=true` 排首位，其余按最近新建靠前排列（完全确定性）。
- 存量单项目令牌调用 `list_projects` 仅返回其绑定的 1 个项目，不泄漏平台其他项目。

### 默认项目路由（A 方案）与防误推边界

`list_brd_versions` / `get_brd_version` / `submit_brd_draft` 的 `project` 与 `projectName` 均为可选：

1. **首次无参调用（全项目令牌尚无 `lastProject`）**：返回 `isError: true` 的结构化引导 JSON（`code: "PROJECT_SELECTION_REQUIRED"` 或 `"NO_PROJECTS_AVAILABLE"`）并附带已有活跃项目列表，引导用户先选一次目标项目；**零落账**。
2. **显式指定项目（ID / 项目全名 / 合理简称）**：按「精确 ID → 归一化精确名 → 结构化防误推简称」匹配。全字母 hex ID 形态（如 `pface`）严禁走名称模糊匹配；命中多个项目返回 `AMBIGUOUS_PROJECT` 候选列表；命中已归档项目返回 `PROJECT_ARCHIVED`；0 命中返回 `PROJECT_NOT_FOUND`（明示不支持自动新建项目）。`project` 与 `projectName` 指向不同项目返回 JSON-RPC `-32602`。
3. **后续无参调用（A 方案）**：直接自动沿用本令牌上次推送成功的 `lastProject`（`routedFrom: "last_project"`、`usedLastProject: true`）。若 `lastProject` 已被归档或失效，返回 `LAST_PROJECT_UNAVAILABLE` 并附活跃项目列表引导重选，**绝不盲推到其他项目**。
4. **只读不篡改偏好**：仅 `submit_brd_draft` 成功（含幂等命中）更新 `lastProject`；`list_projects` / `list_brd_versions` / `get_brd_version` 严禁修改 `lastProject`。
5. **存量单项目令牌**：留空使用绑定项目；跨项目或名称不匹配维持 HTTP `403` / `-32002`。

### `list_brd_versions`

入参：`{ "project": "可选：项目名称或项目 id", "projectName": "可选：页面可见项目名称" }`

返回一个 JSON 文本块（**只有摘要，不含正文**）：

```json
{
  "project": "p1",
  "projectId": "p1",
  "projectName": "悦府智慧物业",
  "routedFrom": "last_project",
  "usedLastProject": true,
  "versions": [
    { "version": "v0.1", "status": "superseded", "source": "手动编辑", "by": "PA", "at": "12-16 10:00", "words": 812 },
    { "version": "v0.2", "status": "draft", "source": "WorkBuddy", "by": "WorkBuddy · mt3fa2…", "at": "12-16 10:31", "words": 903,
      "confirmedBy": "", "confirmedAt": "" }
  ],
  "current": "v0.2",
  "latestVersion": "v0.2",
  "brdPageUrl": "https://i3.example.com/?view=brd&project=p1"
}
```

`status` 取值来自 `domain`：`draft` / `accepted` / `superseded`。确认人与确认时间只在确认过的版本上有值。

### `get_brd_version`

入参：`{ "project": "可选", "projectName": "可选", "version": "v0.2" }`

返回该版正文 Markdown（纯文本块，不做任何包装）。

- 版本不存在：`isError: true`，文本点名项目与版本号。
- 正文超过 1 MiB（`brdTextLimit`）：**明确报错，不截断**——截断的 Markdown 交给 AI 会被当成完整需求。
- `version` 是必填。要「读当前这一版」，先 `list_brd_versions` 看 `current`，再 `get`。

### `submit_brd_draft`

入参：

```json
{
  "project": "可选：项目名称或项目 id",
  "projectName": "可选：页面可见项目名称",
  "text": "# 需求说明书\n\n…",
  "note": "可选：保存说明",
  "externalId": "可选：外部文档 id",
  "externalVersion": "可选：外部文档版本号",
  "source": "可选：来源标签"
}
```

落到 BRD 的**一版草稿**，回执必显目标项目名称（`projectName`）、路由来源（`routedFrom` / `usedLastProject`）、版本号、模板体检摘要与 `brdPageUrl`：

```json
{
  "project": "p1",
  "projectId": "p1",
  "projectName": "悦府智慧物业",
  "routedFrom": "last_project",
  "usedLastProject": true,
  "version": "v0.3",
  "unchanged": false,
  "source": "WorkBuddy",
  "external": { "source": "mcp", "id": "wb-doc-1", "version": "7", "readAt": "12-16 10:40" },
  "brdPageUrl": "https://i3.example.com/?view=brd&project=p1",
  "message": "已自动沿用上次推送的项目「悦府智慧物业」：新增 BRD 草稿 v0.3（未确认；确认请在 Ginloop 页面完成）。如需推送到其他项目，下次请指定项目名称。"
}
```

语义：

- 写入复用既有 `saveBRD` 的落账路径与校验：`validateBRDText`（UTF-8、非空、≤ 1 MiB）、
  `brdNoteLimit`（说明长度）、`nextBRDVersion`（版本号递增）、超 512 KiB 转 base64、
  CAS 重试、上一版草稿变 `superseded`、落链后的 SSE 通知。**没有第二份校验逻辑。**
- `source` 缺省记为 `WorkBuddy`（这一版正文确实由客户机上的 WorkBuddy 写进来）；
  落账 `actor` 是 `WorkBuddy · <令牌 id>`，账本可追「哪台客户机写的」，但 actor 里没有令牌明文。
- `externalId` / `externalVersion` 给了就落进 `BRDExternal`
  （复用 #IL2RJ7 的形状：`{connectorId: "mcp", id, version, readAt}`），回执原样带回。
- **只落草稿，不自动确认**：这里不写 `brd.confirmed`。确认是人的动作，走 Ginloop 页面或
  `POST /api/projects/{id}/brd/versions/{v}/confirm`。
- 幂等见下一节。

### `get_brd_template`

入参：`{ "projectName": "可选：项目名称" }`

只读返回 Ginloop 标准 BRD 模板 JSON 文本块（**不落任何账本事实**）：

```json
{
  "version": "brd-template-v1",
  "filename": "i3-brd-template.md",
  "markdown": "# 示例业务平台 · 业务需求说明书（BRD 标准模板）\n...",
  "sections": [
    { "key": "actors", "heading": "## 2. 业务角色", "title": "业务角色", "required": true, "level": "required", "purpose": "...", "example": "..." }
  ]
}
```

### `check_brd_template`

入参：

```json
{
  "text": "# 项目名 · 业务需求说明书（BRD）\n...",
  "file": "可选：来源文件名"
}
```

按 Ginloop `brd-template-v1` 标准模板执行纯只读确定性解析检查（复用 `domain.AnalyzeBRDTemplate`，**不落任何账本事实**），
返回完整体检 JSON 文本块（与 `POST /api/brd/check` 同口径）：

```json
{
  "templateVersion": "brd-template-v1",
  "ready": true,
  "complete": true,
  "summary": "模板解析完整：...",
  "counts": { "requirements": 5, "actors": 4, "externalSystems": 4, "pbcBoundaries": 2, "scenarios": 3, "businessRules": 4, "openQuestions": 1 },
  "sections": [ ... ],
  "pbcLocked": true,
  "issues": []
}
```

校验边界：

- 缺 `text` 参数返回 JSON-RPC `-32602`；
- 空正文、非合法 UTF-8、含 NUL（`\x00`）字节或超过 1 MiB 上限返回工具错误（`isError: true`），与保存/上传硬限制一致；
- 推荐 WorkBuddy 在调用 `submit_brd_draft` 前先通过本工具自检至 `ready=true && complete=true && issues=[]`。

### 交付单元与 PRD / AT 工具（6 个统一泛型工具，预留未来扩展 AD）

所有单元级工具采用统一 `artifact` 枚举（当前支持 `"prd"` / `"at"`，未来扩 AD 零新增工具），并严格执行**两级路由（`Project → Unit`）**：

1. **项目层先锁定**：先按既有 15 场景 `resolveProject` 确定目标活跃项目（绝不跨全平台盲搜同名单元；存量单项目令牌跨项目维持 403）。
2. **单元层 4 档防误推匹配**：在目标项目活跃单元集合内按「精确 `unit.ID`（命中 `^pbc-[0-9a-f]{8,}$` 严禁模糊退化）→ 精确 `unit.Code` → 归一化精确 `unit.Name` → 结构化简称」定位；多命中返回 `AMBIGUOUS_UNIT`，命中已作废单元返回 `UNIT_REMOVED`，0 命中返回 `UNIT_NOT_FOUND`（明示不支持自动新建交付单元）。
3. **缺省单元路由与记忆（`LastUnitsByProject`）**：
   - 项目下无任何交付单元 → `NO_UNITS_AVAILABLE`；
   - 该项目首次未指定 `unit`（无论 1 个还是多个单元）→ `UNIT_SELECTION_REQUIRED`（仅有 1 个单元时标注 `soleUnit: true`），确认一次并推送成功后按项目记住；
   - 后续未指定 `unit` → 自动沿用 `LastUnitsByProject[projectId]`（`unitRoutedFrom: "last_unit"`、`usedLastUnit: true`）；
   - 若记忆单元已被作废移除 → 返回 `LAST_UNIT_UNAVAILABLE` 并附当前活跃单元列表引导重选，**绝不盲推到其他单元**；
   - **只读工具严禁篡改偏好**：仅 `submit_artifact_draft` 成功（含幂等命中）更新 `LastUnitsByProject[projectId]`（全项目令牌同步更新 `lastProject`）。

| 工具名 | 必填入参 | 行为说明 |
|---|---|---|
| `list_units` | 无（可选 `project`/`projectName`/`query`/`kind`） | 列出目标项目下全部活跃交付单元（`isLastUnit` 置顶，`pbc` 优先于 `agent`），含最新 PRD/AT 版本与方案页直达链接；只读不改偏好 |
| `list_artifact_versions` | `artifact`（`prd`\|`at`） | 列出目标项目+单元的制品版本线摘要、`acceptedVersion`、`latestExternalId/Version` 与 `artifactPageUrl`；不含正文，只读不改偏好 |
| `get_artifact_version` | `artifact`, `version` | 读取某一版 PRD/AT 正文 Markdown（纯文本，超 1 MiB 明确报错不截断）；只读不改偏好 |
| `submit_artifact_draft` | `artifact`, `text`（可选 `note`/`file`/`externalId`/`externalVersion`/`source`） | 写 `FactArtifactDrafted`（`st="draft"`，不自动接受/提交）；支持 `externalId + externalVersion` 幂等与 `>512 KiB` `MDBase64`；回执必显项目名、单元名、制品类型、版本号、是否沿用、体检摘要与 `artifactPageUrl` |
| `get_artifact_template` | `artifact`（可选 `unitName`） | 只读返回标准 PRD（`prd-template-v1`）或 AT（`at-template-v1`）Markdown 模板与章节规范（不落账） |
| `check_artifact_template` | `artifact`, `text`（可选 `file`） | 只读确定性体检（不落账）；AT 复用 `domain.DeliveryChecksFromAT` 并拆解定位重复编号（`AT_DUPLICATE_ID`）、缺失 GWT（`AT_INCOMPLETE_GWT`）、孤立 `AT-` 行阻断表格（`AT_HEADER_TABLE_CONFLICT`）与表格缺列（`AT_TABLE_INVALID`） |

### 交付单元原型发现与导入工具（2 个工具，总工具数 14）

原型工具完全复用平台级全项目令牌与两级默认路由（`Project → Unit`），不自动建项目/单元；底层复用原生内容寻址仓库（`s.Pipe.Store`）、格式与安全校验、交付草稿版本线（`store.PrototypeDeliveryDraft`）及 SSE 广播。

#### `list_prototypes`

入参：`{ "project"?: string, "projectName"?: string, "unit"?: string, "unitName"?: string }`

只读返回目标交付单元下所有已导入原件与交付版本摘要（不含原件字节，**不改变 `lastProject` / `lastUnitsByProject`**），便于上传前查重与核验：

```json
{
  "project": "p1",
  "projectId": "p1",
  "projectName": "GinSpace（锦域）园区版",
  "unit": "pbc-03",
  "unitId": "pbc-03",
  "unitName": "能碳管理域",
  "total": 1,
  "latestDeliveryVersion": "1.0.1",
  "latestSeq": 5,
  "prototypes": [
    {
      "seq": 5,
      "fileName": "p6-1.html",
      "title": "计量管理",
      "mediaType": "text/html",
      "size": 18240,
      "digest": "sha256:...",
      "delivered": true,
      "version": "1.0.1",
      "status": "draft",
      "source": "WorkBuddy",
      "by": "WorkBuddy · mt3fa2…",
      "at": "12-25 14:20"
    }
  ],
  "versions": [
    { "version": "1.0.1", "status": "draft", "source": "WorkBuddy", "fileName": "p6-1.html", "importSeq": 5 }
  ],
  "protoPageUrl": "https://i3.example.com/?view=proto&project=p1&unit=pbc-03",
  "detailAdPageUrl": "https://i3.example.com/?view=plan&project=p1&unit=pbc-03&artifact=ad"
}
```

#### `submit_prototype`

入参：

| 字段 | 必填 | 说明 |
|---|---|---|
| `project` / `projectName` | 否 | 目标项目名或 ID；留空按默认项目路由解析 |
| `unit` / `unitName` | 否 | 目标交付单元名/编码/ID；留空按 `LastUnitsByProject` 解析 |
| `fileName` | **是** | 文件名（如 `p6-1.html`、`wireframe.png`）；严格校验禁止空名、`/`、`\`、`..`、`.` 开头及控制字符；仅允许 `.html` / `.htm` / `.png` / `.jpg` / `.jpeg` / `.pdf`（与原生原型上传完全一致） |
| `title` / `label` | 否 | 展示标题，缺省取文件名去后缀 |
| `html` / `content` | 二选一 | UTF-8 文本内容（最常用于单文件 HTML 原型） |
| `contentBase64` | 二选一 | Base64 编码字节（适用于 PNG/JPEG/PDF 或大 HTML）；单文件原始大小上限 **5 MiB** |
| `mimeType` | 否 | 媒体类型（缺省按扩展名自动推断，显式传入且与扩展名冲突时拒绝） |
| `deliver` | 否 | 布尔值，**默认 `true`**：对 PBC 单元的 HTML 原型同步落交付草稿（`1.0.x`）+ 原件（`FactArtifactDrafted` + `PrototypeDeliveryDraft`），确保 `PrototypeView` 立即交互预览，且立即被 PBC 详细 AD 原型语义提取与 `upstreamDrift.protoStale` 检测识别；传 `false`（或 PNG/JPEG/PDF / 非 PBC 单元）则落 `FactPrototypeImported` 暂存导入（同样可预览与被详细 AD 识别） |
| `summary` | 否 | 变更说明（≤ 200 字） |
| `externalId` / `externalVersion` / `idempotencyKey` | 否 | 幂等去重键；重复提交同一幂等键，或完全相同 `fileName + 内容摘要 + 交付态` 时直接返回既有记录（`idempotent: true`、`unchanged: true`），不造脏重复 |
| `source` | 否 | 来源标签，缺省记为 `WorkBuddy` |

成功回执示例（成功后自动更新 `LastUnitsByProject[project]` 且 `lastArtifact="proto"`，配置页「最近推送」展示 `原型 · <单元名>`）：

```json
{
  "project": "p1",
  "projectId": "p1",
  "projectName": "GinSpace（锦域）园区版",
  "projectAutoResolved": false,
  "unit": "pbc-03",
  "unitId": "pbc-03",
  "unitName": "能碳管理域",
  "unitAutoResolved": false,
  "seq": 5,
  "fileName": "p6-1.html",
  "title": "计量管理",
  "mediaType": "text/html",
  "size": 18240,
  "digest": "sha256:...",
  "version": "1.0.1",
  "status": "draft",
  "delivered": true,
  "idempotent": false,
  "unchanged": false,
  "source": "WorkBuddy",
  "protoPageUrl": "https://i3.example.com/?view=proto&project=p1&unit=pbc-03",
  "detailAdPageUrl": "https://i3.example.com/?view=plan&project=p1&unit=pbc-03&artifact=ad",
  "nextStep": "可在原型页直接查看交互效果或继续上传本交付单元的其他原型页面；也可直达 PBC 详细 AD 页面生成或刷新详细架构设计（系统将自动提取本原型界面语义作为参考）。",
  "message": "已推送原型到项目「GinSpace（锦域）园区版」· 交付单元「能碳管理域」：文件「p6-1.html」已生成交付原型草稿 1.0.1（原型页可立即交互预览，PBC 详细 AD 已自动识别该原型语义）。"
}
```

## 四、幂等

- **BRD 幂等键** = `mcp（通道）+ externalId + externalVersion`；**PRD / AT 幂等键** = `mcp（通道）+ artifact + externalId + externalVersion`（落在单元账本 `domain.Version.External` 字段）。
- 同一对重复提交**不产生第二版**：回执 `unchanged: true`，`version` 是已经落过的那一版，
  `message` 写「已是最新：外部文档 X 版本 Y 已落为 vZ，本次未新增」。
- `externalVersion` 变新：新增一版（版本号按项目版本线继续递增）。
- **没给 `externalId` / `externalVersion`：照常新增**，调用方自己负责不重复调。
  只给其中一个：`-32602`（缺了另一半就没法判幂等，与其猜，不如拒绝）。
- 为什么键里带通道：同一个外部 id 经不同通道（连接器拉取 vs MCP 直连）指向的是不同的写入路径，
  把别处落过的版本当成「已是最新」会让出处失真——与 #IL2RJ7 里「连接器也参与匹配」同一口径。

## 五、鉴权

### 令牌

- 默认签发**平台级全项目令牌**（`scope="all"`，1 人 1 把覆盖所有已有活跃项目），同时向下兼容存量单项目令牌（`scope="project"`）：`i3mcp_` + 32 字节随机数的 base64url。前缀只给人看，不是安全性的一部分。
- **服务端只存 SHA-256 摘要**，写进 Dapr 状态存储（三格，均带 `LEDGER_PREFIX` 隔离）：
  - `i3-mcp-token-d-<hex>` 反查格（`{id, scope, proj}`）；
  - `i3-mcp-token-i-<id>` 指针格（`{digest, scope, proj}`，轮换走 ETag CAS 更新）；
  - `i3-mcp-token-pref-<id>` 路由偏好格（`{lastProject, lastProjectName, lastPushedAt, lastArtifact, lastUnitsByProject, lastUnitNamesByProject}`，仅在 `submit_brd_draft` / `submit_artifact_draft` 成功后走 ETag CAS 更新，不写进 `integrations` 账本，轮换保留，吊销清理；全项目与存量单项目令牌均支持按项目记忆最近单元）。
- 账本（`integrations`）只落：`id`、`scope`、`proj`（单项目时）、`label`（可选备注，≤40 字）、掩码 `mask`（头尾各 4 位）、创建人、时间、吊销状态，并预留 `allowedProjects` / `ownerId` / `capabilities` 字段支撑未来多项目白名单与企业用户权限演进。存量账本与 Redis 索引缺 `scope` 时自动按 `proj != ""` 归一化，零迁移兼容。
- 明文只出现在**生成（或轮换）那一次**的响应里，之后接口与页面只有掩码。

### 请求与判定

`Authorization: Bearer <token>`。判定顺序（全程只读，**失败不落任何事实**）：

1. 头缺失 / 格式不对 / 令牌为空 → **401**。
2. 摘要反查格不存在 → **401**（写错、已轮换、已吊销，或者索引被清理过）。
3. 指针格里的摘要与本次令牌不一致 → **401**（轮换过的旧令牌立即失效，不依赖删除是否成功）。
4. 账本登记不存在 / 已吊销 / 索引与登记的范围或项目不一致 → **401**（吊销以账本事实为准）。
5. 存量单项目令牌访问其他项目、或未来白名单外项目 → **403**（`-32002`）；全项目令牌走默认项目路由决策表。

401 与 403 的响应体仍是 JSON-RPC 错误对象，客户端一眼能看出「是令牌的问题」。

### 生命周期（配置页动作）

| 动作 | 接口 | 权限 |
|---|---|---|
| 读列表 | `GET /api/integrations/mcp`（可选 `?proj=<项目>` 保留兼容过滤） | 签名会话 + PA / SA |
| 生成 | `POST /api/integrations/mcp/tokens` `{scope?, label?, project?}`（默认 `scope="all"`；仅传 `project` 兼容签发单项目） | 签名会话 + `config` + SA |
| 轮换 | `POST /api/integrations/mcp/tokens` `{tokenId, label?}` | 同上 |
| 吊销 | `DELETE /api/integrations/mcp/tokens/{id}`（可选 `?proj=<项目>` 保留兼容核对） | 同上 |

- 轮换：同一个 `id` 换新值——新摘要写进反查格、指针格走 ETag CAS 更新、旧反查格尽力删除，
  落一条新的 `mcp.token.issued`（投影只显示当前掩码并保留原作用域与备注）。旧令牌**立即**失效，且**保留 `lastProject` 偏好**。
- 吊销：先落 `mcp.token.revoked` 事实（权威），再删索引格与偏好格（清理）。重复吊销幂等，返回当前状态。
- 已吊销的令牌不能轮换（400），只能新生成一把。

## 六、WorkBuddy 侧配置步骤

1. 在 Ginloop「配置 · MCP 接入 · WorkBuddy」输入可选备注（如 `张三 · MacBook`）→ 点击「生成令牌」→ 复制明文（仅显示一次）。
2. 选择对应环境并点击「复制配置」，将 JSON 粘贴到客户机 `~/.workbuddy/mcp.json`（WorkBuddy 桌面端用户级配置路径；项目级或插件级才使用 `.mcp.json`）的 `mcpServers` 中（存量已配置 `"jincheng"` 连接器的客户端无需修改，继续完全兼容）：

```json
{
  "mcpServers": {
    "ginloop": {
      "type": "http",
      "url": "http://127.0.0.1:8080/mcp",
      "headers": {
        "Authorization": "Bearer i3mcp_xxxxxxxxxxxxxxxxxxxxxxxx"
      }
    }
  }
}
```

3. 配置页提供三套环境预设，并按当前浏览器访问地址智能默认选中：
   - **本地**：`http://127.0.0.1:8080<mcpPath>`（默认 `/mcp`）
   - **测试环境**：`http://58.87.67.254:8080<mcpPath>`
   - **生产环境**：若服务端显式配置了非本地/非测试的 `I3_PUBLIC_URL`，自动填充为 `<I3_PUBLIC_URL><mcpPath>`；未配置时显示「待定」且不输出无效占位配置片段。
4. 重启 WorkBuddy（或重连 MCP）；首次接入该自定义 MCP 连接器时，进入 WorkBuddy「连接器 → 自定义连接器 → MCP 服务管理」界面点击「信任」确认启用，它会在握手时调 `initialize` → `notifications/initialized` → `tools/list` 并载入 **14 个工具**。
5. 点击配置页右上角 **「下载 Skill 套件」**（`GET /api/integrations/mcp/skills.zip`），解压后运行 `bash install.sh` 一键安装全部 **5 个 WorkBuddy Skill** 到 `~/.workbuddy/skills/`：
   - `i3-brd-composer`：项目级标准 BRD 整理、业务域规模门禁校验与草稿推送；
   - `i3-prd-composer`：交付单元（PBC）级 PRD 整理、5 节规范体检与草稿推送；
   - `i3-at-composer`：交付单元（PBC）级 AT 验收标准整理、规避三大解析陷阱并推送；
   - `i3-proto-composer`：交付单元原型（HTML/图片/PDF）离线预检、上传交付与原型页/详细 AD 直达回执；
   - `i3-project-sync`：整项目设计目录只读扫描、本地文件 ↔ 项目/PBC 映射确认表与按两段式 AD 顺序分步批量导入编排器。
6. 之后客户机上的 AI 即可通过同一把令牌向 Ginloop 任意已有项目推送 BRD，以及向项目下已有交付单元推送 PRD / AT 草稿与原型文件：首次未指定项目或单元会先列出已有候选供选择，推送成功后自动记住并沿用，每次回执都会醒目展示目标项目名称、交付单元名称、版本号与完整可点击直达链接。

网络要求：客户机能出站访问服务器的 MCP 端点。若中间有反向代理，注意 `/mcp` 必须允许 POST 与
`Authorization` 头，且不要缓冲长响应（本实现响应很短，一般无需调整）。

## 七、安全边界

- 令牌只存摘要；账本与接口回执里都搜不到明文与摘要（单测断言）。
- 权限边界清晰：默认全项目令牌仅允许操作已有活跃项目（禁止自动新建项目，禁止写入已归档项目）；存量单项目令牌严格锁定原项目，跨项目 403 且 `list_projects` 不泄漏他项。
- 可吊销、可轮换：吊销与轮换立即生效（鉴权同时核对指针格与账本吊销状态）。
- 401/403 与所有参数/引导错误都不落事实：一次没通过的调用不是一次调用；只读工具严禁篡改 `lastProject`。
- 令牌管理是平台配置（SA），与会拿凭据去连外部地址的连接器登记同一口径。
- 工具只落草稿，不自动确认；确认仍需人在 Ginloop 页面完成（`brd.confirmed` 只由确认路径写）。
- 未做速率限制与审计计数的独立账本：MCP 写入会以 `WorkBuddy · <令牌 id>` 为 actor 落进 `units` 账本，
  可按 actor 过滤出「哪些版本来自 MCP」。

## 八、没做的部分与演进预留

- **暂未开放 AD 的 MCP 写入**：本期已完成项目级 BRD + 单元级 PRD / AT + 单元级原型（共 14 个工具）；未来支持 AD 仅需在既有单元制品工具上扩展 `artifact` 枚举并接入 `ExtractADStructure`，零新增工具。
- **不做自动新建项目或交付单元（无 `create_project` / `create_unit`）**：坚持先在 Ginloop 工作台建好项目与交付单元再推送。
- **不做 SSE 流式响应**：一次 POST 一个 JSON 响应。需要 progress notification 的客户端收不到流式事件。
- **不做 OAuth 授权码流程**：只有长期 Bearer 令牌（人在配置页签发）。没有动态客户端注册、
  没有 `WWW-Authenticate` 引导的授权发现。
- **不做多租户隔离与个人 SSO 绑定**：已在令牌模型预留 `ownerId` / `allowedProjects` 字段，待企业账号体系落地后对接。
- **不做 JSON-RPC 批量请求**；不做 `resources/*`、`prompts/*`、`sampling`。
- **不做客户端程序分发**：本单的前提就是客户机不需要装任何额外程序。