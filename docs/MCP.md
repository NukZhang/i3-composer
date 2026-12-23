# 锦程侧 MCP 服务器（Gitee #IL367H）

本文是 MCP 接入的唯一口径：协议与传输选择、五个工具的语义、鉴权与幂等、
WorkBuddy 侧的配置步骤、安全边界，以及**没做**的部分。

配套代码：

- `internal/mcp/mcp.go` —— 协议层（JSON-RPC 2.0、握手、工具名片、错误码）。只依赖一个 `Service` 接口，能单独测。
- `internal/bff/mcp.go` —— 鉴权、令牌生命周期、五个工具的实现（复用既有 BRD 读写与模板校验路径）。
- `internal/store/mcp_tokens.go` —— 令牌事实与投影（账本只落元数据，不含明文与摘要）。
- `web/src/components/McpAccess.vue` + `web/src/mcpAccess.js` —— 配置页的「MCP 接入」区块与展示层纯函数。
- `internal/bff/mcp_test.go`、`internal/mcp/mcp_test.go`、`web/test/mcpAccess.test.mjs` —— 单测。

## 一、方向：客户机上的 WorkBuddy 连到服务器

平台部署在服务器，WorkBuddy 跑在客户机。服务器读不到客户机文件系统，也不能要求客户为每台机器
开入向端口，所以方向是**反过来的**：

```
客户机 WorkBuddy ──(出站 HTTP，Bearer 令牌)──▶ 服务器 锦程 POST /mcp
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
- 单次请求体上限 6 MiB + 600 KiB（BRD 正文上限 1 MiB，JSON 可以把一个字节转义成六个字节）。

**为什么无状态、为什么不 SSE：**

1. 五个工具都是「读一次 / 校验一次 / 写一次」的短请求，没有需要服务端主动推送的进度或长任务；
   开 SSE 只是多一条长连接与断线重连的状态机，没有对应收益。
2. 无状态意味着任一请求可以落到任一 BFF 副本，不需要为握手在 Redis 里再存一份会话状态。
   握手之后的「会话」只剩令牌本身，令牌绑定项目，鉴权在 HTTP 层完成。
3. 不 SSE 也不影响迁就：需要流式的客户端（例如想收 progress notification 的）可以照常 POST，
   只是收不到流式事件——协议上这是合法的（响应就是一条 JSON）。

### 方法

| 方法 | 行为 |
|---|---|
| `initialize` | 返回 `protocolVersion`、`capabilities: { tools: {} }`、`serverInfo: { name: "jincheng", version }`、一段 `instructions` |
| `notifications/initialized` | 通知：HTTP `204`，无响应体 |
| `ping` | 回空 `result`，握手期客户端常调 |
| `tools/list` | 五个工具的 `name` / `description` / `inputSchema` |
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

## 三、五个工具

### `list_brd_versions`

入参：`{ "project": "p1" }`

返回一个 JSON 文本块（**只有摘要，不含正文**）：

```json
{
  "project": "p1",
  "versions": [
    { "version": "v0.1", "status": "superseded", "source": "手动编辑", "by": "PA", "at": "12-16 10:00", "words": 812 },
    { "version": "v0.2", "status": "draft", "source": "WorkBuddy", "by": "WorkBuddy · mt3fa2…", "at": "12-16 10:31", "words": 903,
      "confirmedBy": "", "confirmedAt": "" }
  ],
  "current": "v0.2"
}
```

`status` 取值来自 `domain`：`draft` / `accepted` / `superseded`。确认人与确认时间只在确认过的版本上有值。

### `get_brd_version`

入参：`{ "project": "p1", "version": "v0.2" }`

返回该版正文 Markdown（纯文本块，不做任何包装）。

- 版本不存在：`isError: true`，文本点名项目与版本号。
- 正文超过 1 MiB（`brdTextLimit`）：**明确报错，不截断**——截断的 Markdown 交给 AI 会被当成完整需求。
- `version` 是必填。要「读当前这一版」，先 `list_brd_versions` 看 `current`，再 `get`。

### `submit_brd_draft`

入参：

```json
{
  "project": "p1",
  "text": "# 需求说明书\n\n…",
  "note": "可选：保存说明",
  "externalId": "可选：外部文档 id",
  "externalVersion": "可选：外部文档版本号",
  "source": "可选：来源标签"
}
```

落到 BRD 的**一版草稿**，回执：

```json
{
  "project": "p1",
  "version": "v0.3",
  "unchanged": false,
  "source": "WorkBuddy",
  "external": { "source": "mcp", "id": "wb-doc-1", "version": "7", "readAt": "12-16 10:40" },
  "message": "已新增草稿 v0.3（未确认；确认请在锦程页面完成）"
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
- **只落草稿，不自动确认**：这里不写 `brd.confirmed`。确认是人的动作，走锦程页面或
  `POST /api/projects/{id}/brd/versions/{v}/confirm`。
- 幂等见下一节。

### `get_brd_template`

入参：`{ "projectName": "可选：项目名称" }`

只读返回锦程标准 BRD 模板 JSON 文本块（**不落任何账本事实**）：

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

按锦程 `brd-template-v1` 标准模板执行纯只读确定性解析检查（复用 `domain.AnalyzeBRDTemplate`，**不落任何账本事实**），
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

## 四、幂等

- 键 = `mcp（通道）+ externalId + externalVersion`。
- 同一对重复提交**不产生第二版**：回执 `unchanged: true`，`version` 是已经落过的那一版，
  `message` 写「已是最新：外部文档 X 版本 Y 已落为 vZ，本次未新增」。
- `externalVersion` 变新：新增一版（版本号按项目版本线继续递增）。
- **没给 `externalId` / `externalVersion`：照常新增**，调用方自己负责不重复调。
  只给其中一个：`-32602`（缺了另一半就没法判幂等，与其猜，不如拒绝）。
- 为什么键里带通道：同一个外部 id 经不同通道（连接器拉取 vs MCP 直连）指向的是不同的写入路径，
  把别处落过的版本当成「已是最新」会让出处失真——与 #IL2RJ7 里「连接器也参与匹配」同一口径。

## 五、鉴权

### 令牌

- 每个「MCP 连接」一把长期令牌：`i3mcp_` + 32 字节随机数的 base64url。前缀只给人看，不是安全性的一部分。
- **服务端只存 SHA-256 摘要**，写进 Dapr 状态存储（两格：`i3-mcp-token-d-<hex>` 反查格、
  `i3-mcp-token-i-<id>` 指针格），**不进账本**。
- 账本（`integrations`）只落：`id`、绑定项目 `proj`、掩码 `mask`（头尾各 4 位）、创建人、时间、吊销状态。
  连摘要也不进账本：账本可导出、可审计，把「用来验凭据的那份值」放进去等于给离线爆破留对照物。
- 明文只出现在**生成（或轮换）那一次**的响应里，之后接口与页面只有掩码。

### 请求与判定

`Authorization: Bearer <token>`。判定顺序（全程只读，**失败不落任何事实**）：

1. 头缺失 / 格式不对 / 令牌为空 → **401**。
2. 摘要反查格不存在 → **401**（写错、已轮换、已吊销，或者索引被清理过）。
3. 指针格里的摘要与本次令牌不一致 → **401**（轮换过的旧令牌立即失效，不依赖删除是否成功）。
4. 账本登记不存在 / 已吊销 / 索引与登记的项目不一致 → **401**（吊销以账本事实为准）。
5. 工具参数里的 `project` 与令牌绑定的项目不一致 → **403**（跨项目不是「参数写错了」）；
   `project` 留空时按令牌的项目。

401 与 403 的响应体仍是 JSON-RPC 错误对象，客户端一眼能看出「是令牌的问题」。

### 生命周期（配置页动作）

| 动作 | 接口 | 权限 |
|---|---|---|
| 读列表 | `GET /api/integrations/mcp?proj=<项目>` | 签名会话 + PA / SA |
| 生成 | `POST /api/integrations/mcp/tokens` `{project}` | 签名会话 + `config` + SA |
| 轮换 | `POST /api/integrations/mcp/tokens` `{project, tokenId}` | 同上 |
| 吊销 | `DELETE /api/integrations/mcp/tokens/{id}?proj=<项目>` | 同上 |

- 轮换：同一个 `id` 换新值——新摘要写进反查格与指针格、旧反查格尽力删除，
  落一条新的 `mcp.token.issued`（投影只显示当前掩码）。旧令牌**立即**失效。
- 吊销：先落 `mcp.token.revoked` 事实（权威），再删索引格（清理）。重复吊销幂等，返回当前状态。
- 已吊销的令牌不能轮换（400），只能新生成一把。

## 六、WorkBuddy 侧配置步骤

1. 在锦程「配置 · MCP 接入」里选好项目 → 「生成 MCP 访问令牌」→ 复制明文（只显示这一次）。
2. 在客户机上编辑 `~/.workbuddy/mcp.json`（WorkBuddy 桌面端「连接器 → 自定义连接器 → 添加 MCP」实际读取路径，无前导点；项目级或插件级才使用 `.mcp.json`），在 `mcpServers` 里加：

```json
{
  "mcpServers": {
    "jincheng": {
      "type": "http",
      "url": "https://i3.example.com/mcp",
      "headers": {
        "Authorization": "Bearer i3mcp_xxxxxxxxxxxxxxxxxxxxxxxx"
      }
    }
  }
}
```

3. `url` 用配置页给出的服务端点（按 `I3_PUBLIC_URL` 拼）。三种状态互斥：
   - 配了真实对外地址：只显示地址值。
   - 配的是 `example.com` / `example.org` / `localhost` / `127.0.0.1` / `::1` 这类示例或本机地址：
     值照实显示（那是部署方配的，页面不自己换），旁边另标「示例 / 本机地址」并说明不能直接给客户机用。
   - **未配置 `I3_PUBLIC_URL`：显示「未配置对外地址」并点名这个环境变量**，不编一个地址出来。
4. 重启 WorkBuddy（或重连 MCP）；首次接入该自定义 MCP 连接器时，进入 WorkBuddy「连接器 → 自定义连接器 → MCP 服务管理」界面点击「信任」确认启用，它会在握手时调 `initialize` → `notifications/initialized` → `tools/list` 并载入 5 个工具。
5. 之后客户机上的 AI 即可读写该项目 BRD：获取模板、模板体检、列版本、取正文、提交草稿。

网络要求：客户机能出站访问服务器的 MCP 端点。若中间有反向代理，注意 `/mcp` 必须允许 POST 与
`Authorization` 头，且不要缓冲长响应（本实现响应很短，一般无需调整）。

## 七、安全边界

- 令牌只存摘要；账本与接口回执里都搜不到明文与摘要（单测断言）。
- 令牌绑定项目：一个令牌只对签发它的项目生效，跨项目 403。
- 可吊销、可轮换：吊销与轮换立即生效（鉴权同时核对指针格与账本吊销状态）。
- 401/403 与所有参数错误都不落事实：一次没通过的调用不是一次调用。
- 令牌管理是平台配置（SA），与会拿凭据去连外部地址的连接器登记同一口径。
- 工具只落草稿，不自动确认；确认仍需人在锦程页面完成（`brd.confirmed` 只由确认路径写）。
- 未做速率限制与审计计数的独立账本：MCP 写入会以 `WorkBuddy · <令牌 id>` 为 actor 落进 `units` 账本，
  可按 actor 过滤出「哪些版本来自 MCP」。

## 八、没做的部分

- **不做 SSE 流式响应**：一次 POST 一个 JSON 响应。需要 progress notification 的客户端收不到流式事件。
- **不做 OAuth 授权码流程**：只有长期 Bearer 令牌（人在配置页签发）。没有动态客户端注册、
  没有 `WWW-Authenticate` 引导的授权发现。
- **不做多租户隔离**：令牌绑项目，不绑租户；同一部署内的项目共用一套账本与一套令牌索引。
  多租户需要独立的账本前缀与凭据域，不在本单范围。
- **不做 JSON-RPC 批量请求**；不做 `resources/*`、`prompts/*`、`sampling`。
- **不做客户端程序分发**：本单的前提就是客户机不需要装任何额外程序。
- **未与真实 WorkBuddy 联调**：协议与鉴权按 WorkBuddy 应用包内的 schema 与 MCP 规范实现，
  单测与验收用的是模拟 MCP 客户端（HTTP 直连）。真机联调需要客户的 WorkBuddy 版本与网络环境，
  仓库里没有该凭据，也不假装已经接通。