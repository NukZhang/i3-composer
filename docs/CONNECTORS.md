# 连接器与外部文档拉取契约（Gitee #IL2RJ7）

本文是连接器的唯一口径：事实类型、凭据怎么只存引用、拉取契约的形状、
幂等键与失败分类。**它不声明任何真实外部系统已经接通**——真实接入状态单独一节写。

配套代码：`internal/connector/connector.go`（契约与分类）、`internal/store/connectors.go`（事实与投影）、
`internal/bff/connectors.go`（接口）、`web/src/views/ConfigView.vue` 与 `web/src/views/BRDView.vue`（页面）。

## 一、事实类型与投影位置

连接器事实落在 `integrations` 账本上（与 Git 访问凭据同一本），只追加、可重放。

| 事实 | 写入内容 | 投影效果 |
|---|---|---|
| `connector.registered` | id、名称、类型、Base URL、凭据 id + 掩码、声明能力、路径覆盖、登记人与时间 | 新增一行 |
| `connector.updated` | 同上（后一条覆盖登记字段） | 覆盖登记字段；**不复活**已停用的行 |
| `connector.disabled` | id、操作人、时间 | 该行 `disabled=true`，仍可读 |
| `connector.tested` | id、是否成功、时间、失败原因原文、探测路径 | 更新健康状态：最近一次结果、最近成功时间、最近失败时间与原因 |

投影是纯函数 `store.ProjectConnectors(facts)`（`internal/store/connectors.go`）。同一批事实重放两次结果相同，
登记顺序按首次登记固定。健康状态分别保留「最近成功」与「最近失败」时间：只记最后一条时，
一次成功会把之前的失败抹掉，事后说不清「是不是一直不稳」。

`connector.tested` 失败不是接口错误：检查本身成功完成，回执是 HTTP 200 + `ok:false` + `error` 原文。

## 二、凭据只存引用

- 明文 token 只出现在登记/编辑请求体里；服务端用 `internal/gitcred` 的 AES-GCM 加密后写进 Dapr 状态存储
  （provider = `connector`，状态键与 Git 凭据同一套 `gitcred-<id>`，**不另写一套加密**）。
- 账本事实里只有凭据 id 与掩码（`Mask` 只留头尾各 4 位），**没有 token 字段**。BFF 写入路径不会把 token 写进 payload。
- 接口回执与列表同样只给 id 与掩码；编辑时 token 留空表示沿用原凭据（页面看不到旧 token，也就没法重填）。
- 解密只发生在一次真实外部调用前（连通性检查或拉取），token 只活在请求里，不进回执、不进日志。
- 没配置 `I3_SECRET_KEY` 时拒绝保存：返回 503 且不落账，不用「先存明文、以后再加密」过渡。

## 三、拉取契约的形状

```
GET {baseURL}{pullPath}
Accept: application/json
Authorization: Bearer <解密后的凭据>      # 只走请求头，不拼进 URL

200 → {
  "id":        "brd-123",                 # 必填，且必须等于请求的文档标识
  "version":   "7",                       # 必填，幂等键的一半
  "updatedAt": "2026-12-15T10:00:00Z",    # 可缺省；缺省时落成空串并在回执里写明
  "markdown":  "# 需求\n…"                # 必填，UTF-8，非空，≤ 1 MiB
}
```

- 默认 `pullPath = /api/v1/documents/{id}`，`{id}` 替换成 URL 转义的文档标识。
- 覆盖顺序：连接器登记里的 `pullPath` → 环境变量 `I3_CONNECTOR_PULL_PATH` → 代码常量 `connector.DefaultPullPath`。
- 连通性检查默认探测 `testPath = /`（可用连接器字段或 `I3_CONNECTOR_TEST_PATH` 覆盖）；
  探测的是「这个地址今天能不能连上」，不是「文档在不在」。

失败分类（稳定 `kind` + 真实原因原文；页面上不包装成「未知错误」）：

| kind | 场景 | 典型原文 |
|---|---|---|
| `unauthorized` | HTTP 401 | 凭据无效或已过期（HTTP 401） |
| `forbidden` | HTTP 403 | 凭据无权读取该文档（HTTP 403） |
| `notfound` | HTTP 404 | 文档 X 不存在（HTTP 404） |
| `timeout` | 客户端超时 / context 超时 | 连接超时：<地址>（…） |
| `network` | 连不上、DNS、连接重置 | 连不上 <地址>：… |
| `invalid_json` | 返回不是契约描述的 JSON | 返回的不是契约描述的 JSON 对象：… |
| `not_utf8` | 返回字节非法 UTF-8 / 正文含 NUL | 返回内容不是 UTF-8 文本 |
| `empty` | 正文只有空白 | 文档正文为空 |
| `too_large` | 超过 1 MiB | 文档超过 1048576 字节上限 |
| `bad_contract` | 缺 id/version、id 与请求不一致、Base URL 非 http(s) | 外部文档缺 id 或 version：… |
| `status` | 其它非 2xx | 拉取失败（HTTP 5xx）：… |

任何失败都**不落 BRD 事实**：一次没成功的拉取不是一版 BRD，不落占位内容。

## 四、落成 BRD 草稿与幂等

`POST /api/projects/{id}/brd/pull`，请求体 `{"connectorId":"…","documentId":"…"}`（显式动作，人点的）。

- 成功：新增一条 `brd.saved`，`st=draft`、`source=WorkBuddy`（WorkBuddy 类型）或 `连接器拉取`（通用 HTTP），
  `external = {connectorId, id, version, updatedAt, readAt}`。版本号沿用项目版本线递增（`v0.1`、`v0.2`…）。
- **幂等键 = 外部文档 id + 外部版本号（+ 连接器 id）**。同一对重复拉取不新增版本，回执
  `{unchanged:true, v:"v0.1", message:"已是最新，未新增"}`。外部版本变新 → 新增一版。
- 冲突：本地已有**同源且外部版本更高**的草稿时回 409，回执带 `localVersion` 与 `localExternal`，不覆盖。
  页面点名当前本地版本，由人决定。本单不做后台轮询，不静默覆盖。
- 版本号比较只认纯数字或点分数字（`3`、`1.2.0`、`v7`）；其它形状只判相等，不猜先后。

## 五、页面口径

- 配置页（`ConfigView.vue`）：真实列表替换了原来写死的「金蝶 / 企业微信 / 制品仓库」演示清单；
  「登记连接器」按钮改为真实写入，只对 SA 开放（读列表给 PA / SA）。整块带一句服务端下发的
  「未接入真实服务」说明与契约形状。
- BRD 页（`BRDView.vue`）：`从连接器拉取` 入口只对 PA / SA 出现；展开后选连接器、填外部文档标识，
  回显三种结局（新增 / 已是最新 / 冲突不覆盖）或失败分类 + 原文。版本线上每版都标来源徽标，
  外部版本显示「外部 id @ 版本 · 更新于 …」。

## 六、接入状态（如实记录）

| 能力 | 状态 | 说明 |
|---|---|---|
| 拉取 BRD（通用 HTTP 契约） | 已实现 | 用 `httptest` 假服务覆盖成功/幂等/401/403/404/超时/非法 JSON/非 UTF-8/空内容；**未与任何真实外部系统联调** |
| WorkBuddy profile | 未接入真实服务 | 本机 `http://127.0.0.1:50030/mcp` 探测返回 401，需要 WorkBuddy 自己的鉴权，仓库里没有它的凭据；也没有公开的拉取接口文档。当前假设它符合上面的契约，路径与鉴权**未经验证** |
| 拉取需求（issues.read） | 未接入 | 只允许登记，没有调用入口与契约 |
| 回写状态（status.write） | 未接入 | 会改外部系统状态，需先定契约与授权边界 |

WorkBuddy 的 `~/WorkBuddy/<task-id>/` 任务目录是本地文件，不是 HTTP 接口；把它读成「已接通 WorkBuddy」
会得到一个看起来能跑、但换台机器就不成立的能力。所以本单只落地可验证的那一部分。