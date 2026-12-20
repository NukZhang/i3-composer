# SuperAgent 会话试点

Session 记录一个固定版本 SuperAgent 的连续草稿轮次。每轮提交一条 `session.appended` 事实，保存轮次 ID、类型、完成状态、转录 digest 和字节数。正文按轮写入私有内容寻址目录。重启时按事实重放顺序并校验正文，执行器只接收已提交历史。

## 部署边界

默认快速开始关闭私有会话。`/conversation` 可以打开，直接创建 Goal 或调用 `POST /api/sessions` 均返回 `403`。仅在外层身份网关已完成联调、确认受保护路由执行身份验证之后配置以下各项。独立私有会话继续使用草稿。下文的单项目试点另校验项目和协调 Dispatch。

| 配置 | 要求 |
| --- | --- |
| `I3_SESSION_INGRESS_SHA256` | 网关与应用共用的高熵凭据的 SHA-256 十六进制摘要。凭据本身由网关持有，至少 32 字节。 |
| `I3_SESSION_TRANSCRIPT_DIR` | 持久卷上的绝对路径，根目录归应用用户管理，权限为 0700，与 `WEB_DIR`、`ARTIFACT_DIR` 分开。卷和 Redis 账本一起备份，应用重启沿用原卷及 `LEDGER_PREFIX`。 |
| `SESSION_KEY` | 应用签名 Cookie 的稳定密钥。 |
| `I3_SESSION_DRAFT_REVISION` | 绑定当前草稿执行部署的固定版本标识。更换模型部署时更新此值。会话固定草稿协议、提示词、模型接口地址、模型名和版本标识的摘要。 |
| 模型配置 | 复用 `I3_AGENT_API_KEY_FILE`、`I3_AGENT_BASE_URL`、`I3_AGENT_MODEL`；`I3_AGENT_MODELS` 可选，声明对话输入框可切换的模型白名单。未配置 API Key 时可改用本机 Claude Code CLI（`I3_AGENT_CLI` 等，见 [AD 模型 CLI 后端](ad-model-cli.md)）；CLI 后端只支持纯文本补全，工具调用循环路径（`CompleteWithTools` / `RunToolLoop`）会明确拒绝，不静默降级。试点要确认该模型部署可处理已提交的会话正文。 |

网关先剥离客户端传入的 `X-I3-Session-Key`、`X-I3-Session-Principal`、`X-I3-Session-Role`，再按已认证且授权的主体仅在受保护的 `/api/` 路由重新注入。接入层使用受保护的服务间通道，凭据仅传给 BFF。主体使用网关生成的稳定、非个人资料标识（最多 128 字节，字母、数字、冒号、下划线和连字符）。角色来自网关的权限映射，须与应用签名 Cookie 完全一致。网关转发原始 Host 以便同源检查。业务 Agent 的 Bearer 凭据独立处理。

具有有效签名会话和可信网关主体的调用者可创建 SuperAgent 会话。只有会话所有者能读取和续写自己的会话。网关角色须匹配签名角色，写入另校验同源。授权失败返回 403。专用读接口禁止缓存。通用事实接口和公开 SSE 过滤私有会话账本。

## 本机隔离验证

1. 默认演示启动后，先确认 `/api/health` 的 `pubsub.ok=true`。等演示项目出现在交付工作台后选中它，点击「打开对话工作台」，再点「新建 Goal」。浏览器应显示授权提示，网络面板应记录 `POST /api/projects/{id}/goals` 返回 `403`。已有签名工作台角色也需要受信网关和项目授权。
2. 准备记录六个本机镜像 ID 的文件、同架构 Go 镜像和仓库 `Dockerfile` 的 `e2e` 镜像。macOS 系统 Bash 3 运行时，设置 `PILOT_SMOKE_CJK_FONT` 为本机已有中文字体的绝对路径。若 Docker 无法直接挂载系统字体，将字体复制到 Docker 可只读挂载的临时目录。从仓库根目录执行烟测命令。[受控试点的本机隔离烟测](../deploy/feishu-pilot/README.md#本机隔离验收)

   脚本生成临时身份、机密与独立账本，使用专用 Compose 网络，无宿主机端口映射。模型、飞书 SDK 输入及回执都使用本机夹具。脚本输出证据目录。核对 `health-first.json` 的 `pubsub.ok=true`、授权检查日志、`browser.log` 的 `PASS` 以及重启前后相同的事实摘要。`remaining-resources.txt` 应为空。

3. 操作已接入的本机网页试点时，通过获准的受信入口进入已登记且未归档的项目。以 `authors` 中的 BA/PA 打开「对话工作台」，点击「新建 Goal」（`201`），发送合成消息（`202`）并等待 SuperAgent 草稿。在「交付需求」点「确认需求意图」，选择所属单元并填写标题、验收口径、数据范围、验收人及合规背责人。确认后应创建一条需求（`201`）。从需求详情点「在对话台继续」，应回到同一会话。这个手动检查需要已接入的网页入口。上一步烟测验证合成网关与原生会话、拍板和浏览器同步。

## 接口

所有 POST 使用 `application/json`。

| 请求 | 行为 |
| --- | --- |
| `POST /api/sessions` | 请求体 `{}`，返回 201 和会话摘要，可续写的 Agent 由服务端固定为 SuperAgent。 |
| `GET /api/sessions/{id}` | 返回 Agent、草稿版本摘要、创建时间、最后活动时间和轮数。 |
| `POST /api/sessions/{id}/turns` | 请求体含 `turnId` 和 `input`，成功返回 200 和已提交轮次。客户端给一次操作分配稳定的 `turnId`，请求结果未知时用原 ID、原输入重试。可选的 `model` 是这一轮的模型覆盖（见「模型白名单」）。 |
| `GET /api/sessions/{id}/turns` | 按事实序号返回轮次及经摘要核验的正文。 |
| `GET /api/sessions/{id}/attachments/{name}?digest={digest}` | 按账本里的附件引用回读正文（见「附件」）。只给能读该会话的身份；引用不符或不属本会话返回 404，正文缺失返回 503 与 `unknown: true`。 |

同一轮次 ID 和不同输入返回 409。并发提交冲突后先读取会话再重试。草稿版本变更后仍可读取已提交转录，继续对话需新建会话。应用重启前已经提交的轮次可恢复，执行中断且尚无已提交引用时由调用方显式重试。缺失或损坏的正文返回 503 和 `unknown: true`。每会话最多 128 轮，单条输入 16 KiB，单条回复 32 KiB，累计正文 128 KiB。超限返回 413，历史不会静默截断。

### 附件

项目会话的消息与 Goal 消息入口（`POST /api/dispatches/{id}/messages`、`POST /api/sessions/{id}/messages`）接受可选的 `attachments` 数组，每项为 `name`、`mime`、`text`。只收文本类：`text/markdown` 配 `.md`/`.markdown`、`text/plain` 配 `.txt`、`application/json` 配 `.json`；图片、HTML 与二进制一律 400。逐条校验文件名、UTF-8、控制字符与内容嗅探，单份上限 512 KiB、单条消息合计 2 MiB、最多 8 份；超限回 413，原因写明「第几份附件、为什么」。

每份正文单独写入私有转录目录，消息事实只新增可选的 `attachments: [{name, kind, digest, bytes}]`。旧事实没有该字段照常投影为空列表。执行器把附件按固定格式拼在本轮用户消息之后（`<附件 name="…" digest="…">` 正文 `</附件>`），附件正文与历史一起计入 128 KiB 上下文：超预算时先对末份注明「已截断，原文 N 字节」，连骨架都放不下则整轮记为 `SESSION_CONTEXT_LIMIT`。事件行与页面气泡只下发文件名、大小与回读用的 digest（正文不随事件下发），正文走上面的专用读取接口。自由会话的 `/turns` 入口不承载附件。

### 模型白名单

`GET /api/models` 返回 `{"default": "...", "models": [...], "source": "env|default"}`，需要签名会话；未签名只回默认模型与空名单之外的默认项，不暴露内部地址。名单由 `I3_AGENT_MODELS`（逗号分隔）声明，默认模型始终在名单内；未配置时只有默认模型。

消息与轮次的 `model` 是**每轮参数**：非空且不在白名单返回 `422 MODEL_NOT_ALLOWED`，且在任何事实落账之前拒绝，会话账本事实数不变。模型不参与会话 `DraftVersion`，换模型不会让旧会话返回 `409`。转录的 `model` 与轮次事实的 `model` 写当轮**实际**使用的模型，事实另记 `requestedModel` 区分覆盖与默认。

### 空对话建项目（#IL31O0）

原生模式下挂装的执行器同时服务已绑定的项目会话与没有绑定的自由会话：空对话也能直接调用 `create_workspace` / `create_project` / `create_unit`，在对话里从零开项目，不必先去交付工作台。三项工具都走既有 HTTP 入口（`POST /api/workspaces`、`/api/projects`、`/api/units`），权限统一按 `ActPbc` 判定；调用者没有该动作时直接拒绝，不发写请求，账本不留事实。

`create_project` 的 `Idempotency-Key` 由「会话 + 归一化请求」稳定派生，同一会话内同名同参数的重试复用同一个项目，不建第二个；`create_workspace` 与 `create_unit` 的入口没有幂等键，工具层按同名工作空间 / 同项目同名同构单元先判重，命中就沿用并说明「已存在」。仓库绑定只接受已登记的 `credentialId`，token 明文一律拒绝——模型参数会进入会话转录。

项目建成后当前会话补绑到它：账本落一条 `session.rebound`（形状与 `session.bound` 相同，仍是一次绑定），会话摘要返回 `rebound: true`。`session.bound` 仍是「创建即绑定」的第二条事实，旧账本照旧重放。补绑会话的绑定前的单轮转录留在 `/turns`、绑定后的事件流在 `/events`，页面把两段历史一起呈现。会话已绑定到别的项目时不改绑，工具如实返回原因。


外置制品与账本分别写入。制品完整后才发布引用，和同一读入快照对应的 CAS 获胜轮次提供结果。进程中断或 CAS 失利可能留下孤立制品。启用试点时保留私有卷以便按事实校验，不在进行中的试点自动清理孤立制品。

## 单项目 Goal 会话试点

在原有可信网关配置之外设置 `I3_SESSION_PROJECT_AUTH_FILE` 指向部署方管理的文件。网关对项目建 Goal、Dispatch 消息、Session 摘要和事件路由执行相同的剥离与注入。示例主体为网关颁发的稳定标识。

```json
{
  "projectId": "project-id",
  "authors": ["subject:author"],
  "auditors": ["subject:author"]
}
```

项目须先真实登记。BA/PA 在 `authors` 内可创建及访问自己拥有的项目会话。同一所有者以 DA/SA 身份访问时，须在 `auditors` 内，会话事件仅显示元数据。任何角色都只能读本人拥有的会话。受信网关、签名 Cookie、角色一致和写入同源检查继续生效。授权文件仅在启动时读取。归档暂停新会话与排队消费，已有历史按试点权限读取。试点使用一个应用实例和支持排他锁的私有卷，重启复用同卷和账本前缀。缺省不启动项目会话与调度器。

网关也对 `/api/dispatches/{id}/decisions` 及其 `/resolve` 子路由执行身份验证与注入。BA/PA 作者可发起 Decision。BA、PA、DA、SA 按上述项目授权读取本人会话的决策和证据引用，并可在项目活动时提交 L2 结论。DA/SA 的消息和转录访问仍按会话审计范围处理。

| 请求 | 契约 |
| --- | --- |
| `POST /api/projects/{id}/goals` | 传稳定 `requestId`。创建返回 `201` 和 Session 摘要，绑定字段含 `projectId/goalId/dispatchId/purpose`。同一作者以同一 ID 重试返回已有绑定和 `200`。 |
| `POST /api/dispatches/{id}/messages` | 传 `messageId`、`text` 和可选 `mode`。缺省 `queue`，输入持久化后返回 `202` 和 `state: queued` 回执。重复 ID 与原输入一致时复用回执，输入变更返回 `409`。可选 `attachments`（见「附件」）与 `model`（见「模型白名单」）。`steer` 在草稿执行器返回 `501 SESSION_STEER_UNAVAILABLE`，在途轮次和队列均不变。 |
| `GET /api/sessions/{id}/events` | 返回 Session 和 Dispatch 标识、活动轮次、发送能力及事件。`after` 接受本会话上一次 `nextCursor`，`limit` 缺省 50、上限 100。按提交顺序续读，末页保留游标。跨会话或无效游标返回 `400`。 |

Goal 与协调 Dispatch 的绑定从同一私有账本重放。私有索引只供后台发现会话，绑定提交后才可寻址。队列按事实顺序，每次只领取一条消息。领取时冻结已提交历史，后来入队的消息等本轮终结后才开始下一轮。应用中断后，未完成的领取记为 `Unknown`，未领取的输入可继续执行。独立卷上的多个实例不属于试点部署。单会话最多受理 128 条消息，输入与已提交历史仍受 ISS-01 的字节上限约束。

事件 `text` 只给会话作者展示输入与草稿回复，审核角色只能读状态。`progress` 表示账本已领取对应轮次。`error` 记录可核对的运行失败或 `Unknown`。`tool`、`artifact`、`decision` 只认内部已核验的结构化证据摘要，当前草稿试点没有相应生产者。Worker 正文与原始转录留在私有边界内，试点没有实际 Worker 作业可汇总。项目会话的 `/turns` 读请求返回 `403`，已授权作者的写请求返回 `409 SESSION_USE_MESSAGES`。原有无绑定的 ISS-01 试点会话仍走原入口。正文缺损或摘要不符返回 `503` 与 `unknown: true`，不推进事件游标。

### 从 Goal 建需求

会话作者在「交付需求」里选择所属单元，填写标题、验收口径、数据范围、验收人和合规背责人，再确认建单。聊天和新建 Goal 可以先用于澄清。建单只将用户提交的业务字段写入需求池，执行仍从既有工作项入口发起并重新准入。

| 请求 | 契约 |
| --- | --- |
| `GET /api/projects/{id}/goals` | 只返回已获准读取的本人 Goal。可用 `session` 查询一个会话。活跃作业来自 Dispatch 投影，待拍板数来自等待中的 L2 Decision。交付进度和需求链接来自当前已登记单元的工作项。 |
| `POST /api/projects/{id}/goals/{sessionID}/backlog` | 传 `unitId`、已绑定的 `dispatchId`、`title`、`accept`、`data`、`acceptBy`、`complyBy`。创建后返回 `201` 和需求编号。每个 Goal 只建一条需求，同参重试复用编号，改参返回 `409`。硬项不通过返回 `422` 和补充指引。 |
| `GET /api/items/{id}?pbc={unit}` | 授权主体可从详情中的 `conversationHref` 返回协调会话。公开需求池和事实摘要沿用现有字段。 |

可信网关对上述入口和 `GET /api/projects` 继续执行身份头剥离和注入。项目列表只为可读取 Goal 的会话返回 `goalProject`，供页面启动私有查询。会话关联随 `item.created` 原子落账，通过已有会话绑定定位 Goal 和协调 Dispatch。转录仍由原私有接口读取。

### 本机合成 CLI 与同轮插话

缺省使用草稿。获准的本机合成试点可在正式 `i3-composer` 进程设置 `I3_SESSION_CLI_PILOT_FILE`，项目须与 `I3_SESSION_PROJECT_AUTH_FILE` 一致，单元由部署方固定。工作区只放合成资料，原生会话状态放在单独的应用用户私有目录。两者均与网站、通用工作区、制品和会话转录隔离。运行时仅支持非 root 的 macOS arm64、固定摘要的 Codex App Server `0.173.0` 和 IPv4 回环推理。启用配置无效时应用启动失败。 [运行时版本与校验](../internal/agentexec/testdata/cli_pilot/README.md)

```json
{
  "enabled": true,
  "syntheticData": true,
  "projectId": "synthetic-project",
  "unitId": "synthetic-unit",
  "binaryPath": "/absolute/path/to/pinned-codex",
  "workspace": "/absolute/path/to/synthetic-workspace",
  "stateRoot": "/absolute/path/to/private-cli-state",
  "responsesURL": "http://127.0.0.1:19090/v1/responses",
  "model": "synthetic-model",
  "modelRevision": "fixed-model-revision"
}
```

`syntheticData` 记录部署方对范围的确认。该设置仅可用于获准的合成项目和单元。CLI 装配只用于新建的项目会话，原有无项目绑定的会话仍走草稿。已有会话保留创建时的执行器版本，切换执行器后需要新建会话才能使用新版本。重启沿用原 CLI 状态目录、转录卷、项目配置和账本前缀。

执行器先把原生线程、原生轮次和应用领取轮次时分配的代次写入账本。当前进程实际运行该绑定时，事件接口才显示插话能力。同一 `clientUserMessageId` 的两次 RPC 都可能进入推理。原轮 ACK 后进程退出时，已受理的消息也可能无法查证。

`mode=steer` 须传事件接口提供的 `expectedTurnId`。BFF 以 CAS 保存操作标识、目标绑定与私有输入引用后才投递。重复 HTTP 请求仅回读同一操作的状态。适配器核对原生进程代次、原轮用户项和同轮实际模型消费，BFF 核对原绑定、同一消息、输入及证据摘要后提交成功事实并返回 `200`。过期或尚未绑定的轮次返回 `409`。仅有 ACK、证据不匹配或投递结果无法确认时返回 `503` 和 `unknown: true`。断线、重启及同 ID 重试均保持单次投递。原生回执及模型标识留在私有状态卷，事件只发布已获授权的摘要字段。

## 演示模式（未配置授权文件）

网关接入已联调、但部署方没有下发 `I3_SESSION_PROJECT_AUTH_FILE` 时，应用进入演示模式（#IL26T1），让四个工作台角色都能在已登记项目上演示对话。触发条件只有一条：`I3_SESSION_INGRESS_SHA256` 已配置且 `I3_SESSION_PROJECT_AUTH_FILE` 为空。原生工作台模式（未配网关摘要、只配模型）本就按签名 Cookie 放开四角色，不叠加演示模式。

演示模式放开的是「项目名单」和「角色名单」：

- `POST /api/projects/{id}/goals` 与消息入口：任意已登记且未归档的项目，BA/PA/DA/SA 均可。项目不存在返回 `404`，已归档返回 `409 SESSION_PROJECT_ARCHIVED`，与试点同一判据。
- 会话读取、续写、拍板：仍要求调用主体是会话所有者本人（`OwnerDigest`），且会话绑定的项目存在、未归档。DA/SA 也能拍板（`ActDecide` 在四角色的签名会话里都有）。L2 结论仍须填写人工理由，只有原生工作台模式允许省略（页面就在本人确认的上下文里）。
- 待办聚合：无绑定的历史会话按会话自身归属列出，他人主体看不到别人的决策。
- `GET /api/projects` 额外下发 `goalProjects`（可读 Goal 的已登记项目列表），页面据此显示「项目 Goal」卡片；显式带上项目时同时回填旧的单值 `goalProject`，兼容只认该字段的旧页面。常规刷新与角色切换不清掉仍可读的当前项目，卡片不闪断。
- 续写前仍核会话绑定的草稿/执行器版本：换模型或换提示词后旧会话返回 `409 SESSION_DRAFT_CHANGED`，事件里也不再下发发送能力。只有原生工作台模式按设计放开（版本随部署滚动，历史会话可续聊）。
- 调度器照常启动，按每个会话自己的 `Binding.ProjectID` 校验项目状态后再领取排队消息；归档项目的会话在领取前就跳过，不占并发槽，也不反复空转。

以下校验一项不减：签名 Cookie、网关凭据摘要、网关主体与角色和签名角色一致、写入同源（`Origin`/`Sec-Fetch-Site`）、私有转录目录隔离、公开 SSE 不推送会话私有元数据。演示模式也不替调用方选主体：只有创建会话的那个人能读它，别人仍然 `403`。

切回试点只需配置 `I3_SESSION_PROJECT_AUTH_FILE`：启动时先加载授权文件，再按名单校验，演示模式不生效。授权文件校验失败时应用启动报错，不会静默落回演示模式。`I3_SESSION_CLI_PILOT_FILE` 的 CLI 执行器仍要求同时配置授权文件（项目须一致），演示模式不放开这项。

