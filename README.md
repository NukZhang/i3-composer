# Ginloop（原 i3 / 锦程 · 智能应用工厂）

**让 AI 交付物上得去、回得来、有人签字。**

一份 BRD → 拆成若干交付单元（PBC / Agent）→ 每个单元走完「方案 · 原型 · 构建 · 验证」并打 tag → 项目级发布编排按批次上环境、按批次回滚。整个过程写在一条只追加、可回放的事实账本里。

> 产品名是 **Ginloop**（原 i3 / 锦程），对外说法「智能应用工厂」；仓库与代码标识保持向后兼容，沿用 `tombegin/i3-composer`（Go 模块 `github.com/zhangkun/i3-composer`、二进制 `cmd/i3-composer`）。命名沿革见 [ADR-0001](docs/adr/0001-product-name-jincheng.md)，术语见[术语表](docs/glossary.md)。

`Go` · `Dapr` · `Redis` · `Vue 3.5` · `Vite 6` · [五套自动化验收](docs/selftest-v32/自测报告.md#可复核的基线复跑) · [MIT](./LICENSE)

---

## 目录

- [为什么需要它](#为什么需要它)
- [核心能力](#核心能力)
- [架构](#架构)
- [一条交付是怎么走完的](#一条交付是怎么走完的)
- [快速开始](#快速开始)
- [验收与截图](#验收与截图)
- [项目结构](#项目结构)
- [配置](#配置)
- [文档](#文档)
- [路线图](#路线图)
- [贡献](#贡献)
- [许可](#许可)

---

## 为什么需要它

企业里「能做出一个 AI 应用」已经不是难题，难的是它上线的那一刻：

- **说不清改了什么** —— 服务、Agent、提示词各自升级，线上到底是哪个组合？
- **回不到上一个好版本** —— 只能整段重发，或者干脆回一半。
- **找不到签字的人** —— 谁批的、依据是什么，没有记录。

Ginloop 把这三件事当作产品本身：**交付单元**是基本单位，**tag** 是整体凭据，**批次**是发布与回滚的单位，**事实账本**是唯一权威。

---

## 核心能力

| 能力 | 说明 |
|---|---|
| **两级结构** | 工作空间（只归组）→ 项目（一份 BRD + N 个单元）；项目可新建，也可「加入已有」 |
| **两种交付单元** | PBC（可运行服务）与 Agent（可执行编排 + 评测集）；没有第三种 |
| **四阶段交付** | 方案 → 原型 → 构建 → 验证；机器跑完五步后停在「打 tag」 |
| **打 tag 进池** | 验收清单、测试、门禁任一不过都打不动，并点名还差几条；tag 只认 HEAD |
| **发布编排** | 编排链看就绪/阻塞，勾选最小单位是一次 tag；批次锁 tag 与 digest，生成后不可改 |
| **整批回滚** | 回滚以批次为单位，收掉该批次起的全部进程；不允许只回一半 |
| **真实执行链** | 真 `go test`、真 `go build`、真起进程并等 `/healthz` 200；Agent 产物无进程则 URL 为空 |
| **事实账本** | 哈希链 + etag CAS；投影是纯函数；前端不做乐观更新 |
| **门禁三态** | 通过 / 未通过 / **判不了**——能力未接入时如实标注，不画绿勾 |
| **Backlog 工作台** | 版本下拉、story/task 分层、文档默认收起、人负责任务单独成段 |

---

## 架构

```mermaid
flowchart TB
  subgraph FE["前端 · Vue 3.5 / Vite 6"]
    UI["页面只读投影<br/>不做乐观更新"]
  end

  subgraph BFF["BFF · Go"]
    API["/api · 会话权限 · SSE"]
    ORCH["发布编排<br/>打 tag / 批次 / 回滚"]
  end

  subgraph DOMAIN["领域层"]
    GATE["门禁<br/>通过 / 未通过 / 判不了"]
    LEDGER["事实账本<br/>只追加 · 哈希链 · 可回放"]
  end

  subgraph EXEC["执行层 · Dapr Workflow"]
    WF["编排：派活 / 重试 / 超时"]
    CHAIN["生成制品 → go test → go build<br/>→ 内容寻址 → 部署"]
  end

  subgraph INFRA["基础设施"]
    DAPR["Dapr sidecar"]
    REDIS["Redis<br/>statestore + pubsub"]
  end

  UI --> API
  API --> DOMAIN
  ORCH --> CHAIN
  DOMAIN --> WF
  WF --> CHAIN
  WF --> DAPR
  DAPR --> REDIS
```

三条不变量：

1. **账本是唯一权威**：状态只能从事实重放；账本被改动会立刻暴露。
2. **判不了就说判不了**：没有证据的门禁输出 `Unknown`，不阻塞发布，也不计为通过。
3. **单元只做到可以交付**：部署属于发布批次，不属于单元。

---

## 一条交付是怎么走完的

```mermaid
sequenceDiagram
  autonumber
  participant BA as BA
  participant DA as DA
  participant WF as Dapr Workflow
  participant SA as SA
  participant B as 发布批次

  BA->>WF: 建工作项
  DA->>WF: 发起交付
  WF->>WF: 生成制品 / 收敛 / 提交
  WF->>WF: go test（真跑）
  WF->>WF: go build（digest = 二进制 sha256）
  WF-->>SA: 停在「打 tag」，等待人工
  SA->>SA: 验证页看验收清单，打 tag 进池
  SA->>B: 勾选单元，发布批次（锁 tag + digest）
  B->>B: PBC 起进程等 /healthz；Agent 标记已激活
  B-->>SA: 批次上线，可整批回滚
```

任何一步都不是「页面表演」：事实账本里能查到测试条数、digest、部署地址与回滚记录。

---

## 快速开始

前置：Docker（跑 Dapr 组件）、Go 1.27+、Node 22+、宿主机 Redis（默认 6379）。

```bash
# 1) 起 Dapr：placement + scheduler + daprd（sidecar 的 app-port 固定 8080）
docker compose up -d

# 2) 构建并启动
npm --prefix web ci && npm --prefix web run build
go build -o /tmp/i3-composer-bin ./cmd/i3-composer

ADDR=:8080 \
LEDGER_PREFIX=demo/ \
WORKFLOW_NAME=i3-delivery \
SEED_DEMO=1 \
WORK_DIR=/tmp/i3-work \
ARTIFACT_DIR=/tmp/i3-artifacts \
/tmp/i3-composer-bin
```

打开 <http://127.0.0.1:8080>。

> **启动注意事项**
> - 用编译好的二进制启动，不要用 `go run`：`go run` 不向前台子进程转发 SIGTERM，部署起的进程会残留。
> - 默认托管当前目录下的 `web/dist`。从其他目录启动时，把 `WEB_DIR` 指向已构建的前端目录；缺少 `index.html` 会直接报出绝对路径并退出。
> - 本地 Compose 的 daprd 固定投递到 8080。验收时设置 `REQUIRE_PUBSUB=1`，投递端口与 `ADDR` 不匹配或无法核对时拒绝启动；未开启时仍在日志和 `/api/health` 报告接线异常。

### 对话工作台本地试点

默认演示可以打开 `/conversation`，私有会话按设计关闭。从交付工作台选中项目后打开对话工作台，点击「新建 Goal」会提示通过已接入的试点访问。`POST /api/projects/{id}/goals` 和 `POST /api/sessions` 按设计返回 `403 {"error":"权限不足"}`。演示数据和工作台角色切换只提供演示与角色归因。要在已接入的本地试点操作，从受信任的同源网关打开工作台，使用网关认证并获准的身份进入已登记的试点项目。

原生模式下不绑定项目的会话同样能直接对话：Super Agent 可以在对话里用 `create_workspace` / `create_project` / `create_unit` 从零开项目（都受 `ActPbc` 约束、复用交付工作台的 HTTP 入口），建成后当前会话自动补绑到新项目，不必先到交付台建项目。详见[空对话建项目](docs/AGENT-SESSIONS.md#空对话建项目il31o0)。

试点启用前核对以下配置。缺少受信身份、签名会话或项目授权时，相关写入返回 `403`。启用时若私有目录、草稿版本、模型或授权文件配置无效，应用可能在启动阶段报错，先查启动日志。

| 配置 | 试点要求 |
| --- | --- |
| `SESSION_KEY`、`I3_SESSION_INGRESS_SHA256` | 应用使用稳定的 Cookie 签名密钥，并配置高熵网关凭据的 SHA-256 摘要。凭据原值由受信网关保管。网关剥离客户端身份头，对受保护的 `/api/` 路由在认证、授权后重新设置会话身份。应用核对签名、角色和写入同源。 |
| `I3_SESSION_TRANSCRIPT_DIR` | 应用用户持有的私有持久目录，使用绝对路径和 `0700` 权限。与 `WEB_DIR`、`ARTIFACT_DIR` 互不包含。 |
| `I3_SESSION_PROJECT_AUTH_FILE` | 部署方为一个已登记项目配置稳定主体。`authors` 中的 BA/PA 可创建 Goal、访问和续写本人会话。DA/SA 须以同一会话所有者身份列入 `auditors`，会话事件只提供元数据。 |
| `I3_SESSION_DRAFT_REVISION`、`I3_AGENT_API_KEY_FILE`、`I3_AGENT_BASE_URL`、`I3_AGENT_MODEL` | 固定草稿执行版本，显式配置试点模型地址、模型名和私有密钥文件。本机合成验收使用隔离模型夹具。 |
| `I3_AGENT_MODELS` | 可选，逗号分隔的模型白名单，供对话输入框按轮切换。默认模型（`I3_AGENT_MODEL`）始终在名单内；未配置时页面只显示默认模型且不可切换。名单外的模型回 `422 MODEL_NOT_ALLOWED`，不落任何会话事实。 |

运行现有隔离烟测，核对真实 BFF 的授权拒绝、Goal、回复、浏览器和账本。完成可信网页接线后，可在同一项目用合成数据验证「新建 Goal → 发消息等回复 → 确认需求并建单 → 在对话台继续」。[本机隔离验证](docs/AGENT-SESSIONS.md#本机隔离验证) · [会话接线与项目授权](docs/AGENT-SESSIONS.md#部署边界)

#### 对话输入：附件、模型与语音

- **附件**：项目会话的输入框可拖拽、点「附件」或粘贴文件，只收 `.md` / `.markdown` / `.txt` / `.json` 纯文本。单份 512 KiB、单条消息合计 2 MiB、最多 8 份，超限逐条给出「第几份、为什么」。正文落私有转录目录，账本只记 `name/kind/digest/bytes`，事件行与气泡只显示文件名与大小。自由会话（无项目绑定的原生草稿）不开放附件入口。图片、HTML 与二进制请走原型导入或制品上传通道。
- **模型**：输入框上方的模型 chip 来自 `GET /api/models`，选择按会话记在浏览器 `sessionStorage`，切换会话各自恢复。模型是每轮参数，不参与会话草稿版本；换模型不会让旧会话 `409`。消息气泡显示「模型：当轮实际值」。
- **语音**：麦克风按钮使用浏览器 `SpeechRecognition`（`lang=zh-CN`），`final` 结果追加到草稿末尾，`interim` 只做灰字预览；再次点击或 `onend` 停止，`onerror` 翻成中文原因。不支持该构造器的浏览器不渲染按钮。音频不上传、不落账本，草稿仍须手动点「发送」。

#### 演示模式（未配置 `I3_SESSION_PROJECT_AUTH_FILE`）

在已配好 `SESSION_KEY`、`I3_SESSION_INGRESS_SHA256`、`I3_SESSION_TRANSCRIPT_DIR`、`I3_SESSION_DRAFT_REVISION`，但没有下发试点授权文件的部署上，应用自动进入演示模式，让四个工作台角色都能从已登记项目打开对话。行为与保留的校验：

- 建 Goal 与发消息：BA/PA/DA/SA 都可，项目须已登记且未归档（不存在 `404`，归档 `409`）。不再要求授权文件里的名单。
- 读会话、续写、拍板：仍只给会话所有者本人；签名 Cookie、网关凭据摘要、主体与角色一致、写入同源照旧校验。拍板结论仍须写明人工理由，续写前仍核对会话绑定的草稿版本（换版后 `409`）。公开 SSE 仍不推送会话私有元数据。
- `/api/projects` 会下发 `goalProjects`（可读 Goal 的已登记项目），页面据此显示「项目 Goal」卡片，常规刷新后不会消失。

切回试点：配置 `I3_SESSION_PROJECT_AUTH_FILE` 即可，名单校验会重新生效；`I3_SESSION_CLI_PILOT_FILE` 仍要求同时配置授权文件。[演示模式细节](docs/AGENT-SESSIONS.md#演示模式未配置授权文件)

前端单独开发：

```bash
cd web && npm install && npm run dev   # 默认代理到 8080
```

### PBC 代码模板 Skill 套件（i3-pbc V5）

仓库内置位于 `.agents/skills/i3-pbc*` 的 8 个并列 Skill 目录（含 V5 新增的 `i3-pbc-incremental`），用于将冻结契约落地为可运行的 Vue 3 + Java 21 / Spring Boot 3（MyBatis-Plus 3.5.7）+ MySQL 8 + Dapr 业务工程。详细安装分发、生成工程结构、从零建项、多 Story 增量开发、ArchUnit 守卫与跨层验收请阅读 [《i3-pbc V5 代码模板 Skill 套件研发使用手册》](docs/I3_PBC_V5_GUIDE.md)。

---

## 验收与截图

按[执行说明](docs/EXECUTION.md#三怎么自己验一遍)从干净工作树构建，再用新的演示账本依次运行五套验收。
各套结果、被测提交和工作树状态见[自测报告](docs/selftest-v32/自测报告.md#可复核的基线复跑)，不代表后续提交的通过率。

以下截图是历史界面示例，不是基线复跑的截图。

### 发布编排：就绪 / 阻塞一眼可见

![发布编排](docs/selftest-v32/shots/02-发布编排.png)

### 验证页：打 tag 进池

![打 tag 后](docs/selftest-v32/shots/05-打tag后.png)

### Backlog：工作项在前，文档收起

![Backlog](docs/selftest-v32/shots/06-Backlog.png)

---

## 项目结构

```
cmd/i3-composer/          入口：装配账本、workflow、BFF
internal/
├── bff/                  /api、会话权限、SSE、发布编排（projects / release / v23 / v26）
├── store/                事实日志 + 纯函数投影（project / projects / releases / agents）
├── domain/               门禁、版本、种类、评测（纯判断，无 IO）
├── wf/                   Dapr workflow：五步交付、打 tag 前置、发布闸
├── pipeline/             执行侧：生成、测试、构建、部署
├── codegen/ builder/ artifacts/ deployer/   真执行链的四个环节
│   └── codegen：机制真（真落文件、真能编译测试），内容是按标题选术语 + 填骨架，
│       不是按 spec 生成——边界见 docs/EXECUTION.md 第三节
├── agentexec/            Agent 试跑与对话验收（规则实现，可替换）
└── seed/                 演示起点（actor=seed，可识别）
web/
├── src/                  Vue 3.5：views / components / store.js / api.js
└── e2e/                  Playwright 五套验收 + 方案页布局（acceptance_plan）
.agents/skills/           i3-pbc V5 代码模板 Skill 套件（8 个并列目录）与 Spec Kit 技能
specs/                    spec-kit 规格（spec / plan / tasks）
docs/                     术语表、ADR、白皮书、执行说明、前端接线、i3-pbc V5 研发手册、自测报告
```

---

## 配置

| 变量 | 默认 | 说明 |
|---|---|---|
| `ADDR` | `:8080` | 监听地址；必须与 sidecar 的 `app-port` 一致 |
| `WEB_DIR` | `web/dist` | Vite 产物目录；必须包含可读取的 `index.html` |
| `DAPR_HTTP_ENDPOINT` | `http://127.0.0.1:3500` | sidecar HTTP API |
| `DAPR_GRPC_ENDPOINT` | `127.0.0.1:50001` | workflow work-item 流 |
| `STATE_STORE` | `statestore` | Dapr 状态组件名 |
| `PUBSUB` | `pubsub` | Dapr 发布订阅组件名 |
| `REQUIRE_PUBSUB` | `0` | 设为 `1` 时要求启动前核实 sidecar 投递端口与 `ADDR` 一致 |
| `WORKFLOW_COMPONENT` | `dapr` | workflow 组件路径段 |
| `WORKFLOW_NAME` | `i3-delivery` | workflow 名；不同名 = 不同 actor 类型 |
| `LEDGER_PREFIX` | 空 | 账本前缀：同一套 Dapr 上跑隔离账本 |
| `WORK_DIR` | 系统临时目录 | 执行侧工作区 |
| `ARTIFACT_DIR` | `./.i3-artifacts` | 产物仓库（内容寻址） |
| `SEED_DEMO` | `1` | 是否写入演示起点数据 |
| `SESSION_KEY` | 随机 | 会话签名密钥 |
| `I3_PUBLIC_URL` | 空 | 部署的对外地址（如 `https://i3.example.com`）。MCP 接入页按它拼服务端点；未配置时页面显示「未配置对外地址」而不编地址 |
| `I3_MCP_PATH` | `/mcp` | MCP 端点路径（必须以 `/` 开头，不能是根路径）；配错时启动失败 |
| `I3_VERSION` | `0.3.0` | `initialize` 回执里的 `serverInfo.version` |
| `I3_SECRET_KEY` | 空 | 32 字节密钥（base64 / hex / 原文）：MCP 令牌与连接器凭据的加密存储前置；未配置时拒绝保存 |

---

## 文档

| 文档 | 内容 |
|---|---|
| [i3-pbc V5 代码模板 Skill 套件研发使用手册](docs/I3_PBC_V5_GUIDE.md) | 覆盖 `.agents/skills/i3-pbc*` 8 个 Skill 目录结构、生成工程完整结构、从零建项、多 Story 增量开发、ArchUnit 守卫与跨层验收 |
| [PBC V4 新建项目操作手册](docs/pbc-v4/README.md) | V4 历史版本入口：技能安装、生成工程、Spec Kit 增量开发、联调与验收（新项目推荐阅读上方 V5 研发手册） |
| [术语表](docs/glossary.md) | Ginloop（原锦程）、智能应用工厂、交付单元、Agent、蓝图（Blueprint）、Backlog、Verify 等词的口径与代码对应物 |
| [ADR-0001 产品命名](docs/adr/0001-product-name-jincheng.md) | 历史命名决策记录、对标 ServiceNow 的边界、代码标识为什么保持不变 |
| [白皮书](docs/whitepaper.md) | 为什么做、怎么建模、架构、边界与路线图 |
| [执行链说明](docs/EXECUTION.md) | 哪些是真的、哪些没接、怎么核对 |
| [前端接线](docs/SPEC-frontend-wiring.md) / [FRONTEND](docs/FRONTEND.md) | 前后端契约与排障 |
| [SuperAgent 会话试点](docs/AGENT-SESSIONS.md) | 受信网关、单项目授权与本机隔离验证 |
| [MCP 接入](docs/MCP.md) | WorkBuddy 在客户机上出站连到 Ginloop：协议、14 个工具、令牌鉴权与幂等 |
| [WorkBuddy 快速开始指南](docs/WORKBUDDY_QUICKSTART.md) | 3 分钟完成 WorkBuddy × Ginloop 接入配置与 5 个官方 Skill 实战例子 |
| [v3.2 自测报告](docs/selftest-v32/自测报告.md) | 按提交记录的验收结果、历史截图、问题清单 |
| [规格](specs/001-v32-core-chain/spec.md) | v3.2 的需求、方案与任务 |

---

## 路线图

- 接入视觉比对：让「原型还原」从判不了变成真判
- 真实模型推理与评测；历史评测不能为新版本背书
- 容器化多环境发布、项目批次灰度放量
- 多租户与审计导出、交付模板市场

---

## 贡献

- 开发约定见 [AGENTS.md](AGENTS.md)。在 Codex 对话中用 `$speckit-specify` 开始规格，再依次调用 `$speckit-plan`、`$speckit-tasks` 和 `$speckit-implement`。Claude Code 使用对应的 `/speckit-…` 命令。
- 提交前跑通：`go vet` / `go test` / `npm run build` / 五套 e2e（外加 `acceptance_plan.cjs`）；
- 改门禁、部署或账本语义时，同一轮更新自测报告与截图；
- 提交信息用中文，说明「改了什么、为什么」。

---

## 许可

[MIT](./LICENSE) © 2026 张昆 (NukZhang)

可以自由使用、修改、分发，包括闭源商用，只需保留版权声明与许可声明。
