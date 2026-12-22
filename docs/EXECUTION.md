# 执行侧：哪些是真的，哪些还依赖外部

> 这份文档回答一个问题：**跑起来的东西，有多少是自己算出来的，有多少还是外面借来的。**
>
> 判据只有一条：**看证据。** 页面上写「5/5 通过」不算数，账本里那条
> `test.run` 事实里写着 `pass:5, total:5`，而 `go test` 或 `node:test` 在执行主机上真实跑过，
> 才算真。

---

## 一、逐条对照

| 环节 | 状态 | 证据在哪 |
|---|---|---|
| workflow 编排（派活、重试、超时） | ✅ 真 | Dapr durabletask + gRPC work-item 流；历史落在 Redis `dapr.internal.default.i3-composer.workflow\|\|<实例>` |
| 事实日志（哈希链 + etag CAS） | ✅ 真 | Redis `log:<pbc>:<seq>:<hash>`；`store.Load` 会重算哈希链，篡改即报错 |
| 权限闸 | ✅ 真 | HMAC 签名 cookie（`i3_sess`）。演示期间四个角色操作权限一致，身份归因与访问边界由服务端校验。 |
| 制品生成 · 机制 | ✅ 已接 | 文档、代码和测试文件随版本进制品树。PBC 用选定工具链编译，Agent 生成编排定义并执行结构检查 |
| 制品生成 · 内容 | 规格试点 / 契约分层 / 通用骨架 | 有已确认结构化 AD 契约的单元按契约逐条生成 DDD 基本分层（domain / application / interfaces / infrastructure），接口变路由与 DTO、事件变主题与载荷、数据模型变实体与仓储接口，生成物在单元内 `go test ./...` 跑绿（#IL2RJB）；#90 的结构化规格生成分层 Go 或 TypeScript 服务与验收场景；其余通用工作项沿用 Go 草案，并在交付说明里写明「本版代码由 AD 正文生成，未使用已确认契约」 |
| 测试 · 机制 | ✅ 真 | `go test -count=1 -v ./...` 或 `node --test` 的实际结果。执行失败中止交付，工作项显示失败原因 |
| 测试 · 是否对着需求 | 规格试点 / 骨架检查 | 试点要求当前提交的每条规格场景都有真实通过记录。通用草案的测试结果按质量报告中的证据范围解读 |
| 构建 | ✅ 真 | Go 生成原生二进制，TypeScript 通过 `tsc` 生成 JS 部署包。摘要来自最终字节的 SHA-256 |
| 部署（发布批次） | ✅ 真 | 打 tag 进池后，由项目级批次发布启动构建产物，等 `GET /healthz` 返回 200 才记 `deploy.succeeded`。整批回滚只停止该批次启动且仍在运行的进程。 |

发布编排把动态端口标为「进程内部」。从宿主机打开工作台后，可点「核对 PBC 运行」查看该批次的单元、提交号、tag 和 digest。进程被替换、退出或回滚后，该批次入口不可用。缺少实例标识的历史批次仍可查看发布和回滚记录。

本机工作台可直接打开通用 PBC 的业务页面。在验证页从待验提交启动 test 实例，再进入对应业务页面。SIT 发布后，在项目编排的对应批次进入冻结版本。浏览器进入工作台时会自动建立签名会话。缺少通过机器测试的制品、实例未运行或服务没有 HTML 首页时，入口给出对应原因。

业务页面通过现有 HTTP 端口访问独立的 `<实例标识>.pbc.localhost` 浏览器域，应用从根路径访问同源资源和业务接口。Chromium 可直接解析该本机域，Docker 无需公开动态业务端口。工作台按项目、单元、环境、提交和摘要发放短时运行会话，切换版本、进程退出或回滚后旧入口失效。应用运行域与工作台会话、其他应用运行实例隔离，代理仅透传业务内容所需的 HTTP 头。当前入口限用 HTTP 的本机工作台，应用需监听部署器提供的 `ADDR` 并按原约定报告该地址。应用使用标准 HTTP 请求，不透传应用 Cookie、认证头或外部跳转。

DA 发起交付后，工作流完成生成、收敛、提交、测试和构建，写入 `item.verified` 后结束。工作项的「前往验证」打开对应单元，BA 判定验收，SA 从验证页打 tag 后发起项目级发布批次。旧的工作项 `/answer` 路由已退役，历史等待和审批事实仍可从工作项账本读取。

### 预发/生产门禁与「判不了」口径

预发和生产批次要求带代码的单元具备已合并的 GitHub PR、GitLab MR 或获授权的 Gitee PR。SA 发批或晋级时，工作台先核对项目是否已绑定仓库：**项目未绑定仓库属于前置条件明确未满足**（`OK=false, Unknown=false`），直接报「未绑定仓库，预发/生产不可用」并拒绝发批，不归入「判不了」。项目已绑定仓库后，工作台实时核对评审编号、仓库、目标分支和交付标识，并按 PR/MR 的源提交 SHA 逐个核对 tag 锁定的源码文件；评审读回不可用、凭据/分支不可读或缺少合并/源码证据时，属于**强制安全门禁「判不了」**（`OK=false, Unknown=true`），按安全优先阻塞（fail-closed），整批保留原发布状态、不落批次。通过后，批次事实记录各单元的 tag、digest、评审编号、源 SHA 和核对时间。

「判不了（`Unknown`）」的完整统一口径见 [术语表 · 判不了](glossary.md#三需求与执行)：① 未接入能力 / 辅助校验门禁（如原型还原视觉比对、未启用约定的符合规格、未登记蓝图依赖）`OK=true, Unknown=true`，不阻塞发布；② 强制准入 / 预发与生产安全门禁（如本节 Git 评审门禁与 `EvidenceGates`）`OK=false, Unknown=true`，阻塞发布；两类均绝不算通过、页面不得画绿勾。

SIT 和 UAT 默认保留现有发布条件。部署端可以设置 `I3_RELEASE_TEST_REQUIRE_GIT_REVIEW=1`，为两者启用相同的 Git 评审门禁。纯定义 Agent 沿用既有交付闸。历史批次沿用原记录并可按原规则回滚。旧评审可用于新批次，前提是 Git 仍能提供当前交付标识和对应的源提交证据。缺少固化证据的交付需要重新提交、打 tag 和评审。

### 规格驱动交付试点

1. BA 打开新建通用 PBC 的新功能 Story，在「规格交付」保存业务实体、字段规则和验收场景。访客申请示例可用来体验。工作项仍需填写验收口径、数据范围和责任人。
2. DA 发起交付。出现「待业务澄清」时，BA 在工作项逐条点击「填写答案」。答案随规格版本落账。补齐后进入「待方案确认」。BA 和 DA 可展开业务规格、开发计划、数据模型、接口契约和实施任务。DA 可确认当前修订，或填写原因退回给 BA。较早的待审轮次可由 DA 先点「补齐设计文档」。
3. 待审和退回期间只生成设计文档。DA 确认后，工作流按批准版本生成所选技术栈的 HTTP 服务和验收用例，再执行测试与构建。「构建 → 源码与流水线 → 查看批准设计」打开该提交关联的历史修订。验证页可从场景编号追到任务、代码、用例和提交。BA 可打开「运行验收实例」登记与按编号查询，按清单判定后由 SA 打 tag。
4. 未打 tag 的交付可由 DA 重开。已打 tag 的规格提交可由新功能工作项接续，BA 会看到上次提交的结构化规格作为起点。确认方案时固定 HEAD、代码版本和选定的人工代码草稿。增量仅合并字段规则与场景文件。文件有重叠修改时交付停在受阻，DA 可在代码页合并后重新确认人工实现。登记数据存于产物仓库下按账本、单元和环境隔离的目录。

专项脚本 `web/e2e/acceptance_spec_delivery.cjs` 用演示项目新建试点单元。可在五套回归之后运行，配置 `BASE`、`RUN_TAG`、`SHOTS` 和浏览器路径 `CHROMIUM_PATH`。它会核对人工澄清、退回与审批、两个规格轮次、业务实例和打 tag 证据。

专项脚本 `web/e2e/acceptance_spec_design_review.cjs` 从页面创建物资主数据项目、PBC 和 Story。它覆盖五份设计文档、退回与再审、源码到批准修订的回查，以及运行实例中的材料登记和编号查询。请将 `BASE` 指向独立的测试实例。

### Backlog 自动跑通（#162）

BA 或 PA 在已确认草稿的「自动跑通执行范围」选择开发或测试。先核对制品版本、确认序号、明确排除的 Story 和应执行用例，再发起。预约落账后，工作流使用这次锁定的确认版本。换版后的新请求需要重新锁定并确认。已有运行记录仍可查看。

首版使用仓库内的 Go 服务生成器，支持一个业务实体的登记与按编号查询。AD 的 `backlog-run-contract` Markdown 围栏以 JSON 保存 `spec` 与 `stories`，分别定义字段规则和 Story 对应的服务操作。仅有登记一种操作时，AT 可以通过 `Data:` 提供 JSON 字段对象，通过 `Expected:` 提供明确的 HTTP 201 或 400，执行器据此生成场景。AD 也可以按锁定 AC 编号直接提供精确场景。查询场景需要 `lookupExisting` 明确前置数据。口径不全时，DA 在运行详情里对照锁定原文补交本轮契约。

运行证据包含真实通过的自动 AC、Go 源码 Git bundle 的内容摘要、二进制摘要、Docker 镜像 ID 和实际启动的容器 ID。服务健康和预览探测通过后才开放交互预览。表单操作送到原容器 ID 对应的服务。人工验证单独记录结论及证据，待办或失败都可在同一执行详情查阅。

Backlog 自动 Go 测试由可信的 Linux Docker Engine 运行。启用前将批准的 Go 工具链镜像加载到该 Engine，并设置 `BACKLOG_TEST_GO_IMAGE` 为镜像 ID 或带摘要的引用。镜像需提供 `/bin/sh`、`tar` 和 `/usr/local/go/bin/go`，且不能声明卷。测试专用入口配置在 `BACKLOG_TEST_DOCKER_SOCKET`，未设置时沿用 `BACKLOG_RUN_DOCKER_SOCKET`。容器化工作台将可信 socket 挂载后，把变量设为容器内路径。测试容器不接收 socket、宿主机目录或工作台的环境变量。[Compose 发布与回滚](../deploy/compose-sandbox/README.md)

测试容器断网、以非 root 运行，并使用只读根文件系统和有限的临时目录。Go 测试使用镜像和源码自带的依赖。镜像、依赖或隔离配置缺失时，执行详情显示测试阶段失败，Backlog 工作流在提交和预览之前停止。

预览需要可信的 Linux Docker Engine Unix socket，通过 `BACKLOG_RUN_DOCKER_SOCKET` 配置绝对路径。容器化工作台还需通过 `BACKLOG_RUN_DOCKER_NETWORK` 指定工作台已加入的专用内部 IPv4 bridge。预览容器按执行 ID 隔离，存储位于该容器的临时目录。独立验收使用与日常实例隔离的 Compose 项目、账本和预览网络。镜像或预览运行条件不足时，执行详情显示对应阶段的失败原因。正式发布沿用项目发布流程。

专项脚本 `web/e2e/acceptance_backlog_auto_run.cjs` 通过 `BASE`、`RUN_TAG`、`SHOTS` 和 `CHROMIUM_PATH` 对接该独立实例。完成后按预览网络、容器标签和实际容器 ID 清理本轮应用与预览资源。

### 常规交付自动测试隔离

常规 Go 测试与 Backlog 自动 Go 测试共用上述镜像和 socket。TypeScript 测试通过 `DELIVERY_TEST_NODE_IMAGE` 使用同一可信 Engine 上预装的镜像，可选仓库 `Dockerfile` 的 `app` 产物。镜像须提供 `/usr/local/bin/node`、`/app/toolchains/node24` 和 `timeout`。Node、TypeScript、类型声明版本和锁文件摘要须匹配批准方案。测试编译和执行在容器内合计最多 100 秒。建议用镜像 ID 或带摘要的引用定位两个镜像。TypeScript 在沙箱中完成测试编译与测试运行，工作流把实际测试容器 ID 写入测试事实。缺少可信 Engine 或预装镜像时，常规交付停止在测试阶段。

### Gitee 任务分支提交（IL1QXP）

部署端在 `I3_GITEE_WRITE_TARGET` 指定单个授权目标。例如 `{"project":"p-example","repo":"team/example","repoId":42,"branch":"i3/unit/1.0.1","credentialId":"gc-example"}`。项目必须绑定同一个公开仓库和凭据，仓库要保留独立的默认分支。普通的公开仓库绑定继续提供静态读取。

已签工作台会话调用现有的 `POST /api/projects/{id}/repo/commit`，明确传入授权的 `branch`、提交说明、文件和 `Idempotency-Key` 请求头。首次提交用项目记录的当前基线作父提交，要求目标引用尚不存在。更新已有任务分支时，将该任务分支绑定并读取为项目基线，使用新幂等键从记录的精确 SHA 发起新操作。此入口是显式人工操作，AutoPR 关闭时交付流水线继续零仓库写入。Git 命令在私有临时裸仓库中运行，应用镜像提供 Git HTTPS 客户端。

绑定凭据须同时能通过固定 Gitee OpenAPI 的账号、公开仓库及提交读取和同一仓库的 Git HTTPS 写授权。Git 隔离宿主机凭据助手和 Git 配置，并在写入前进行 dry-run。出现 403 时核对凭据授权和分支保护。出现 409 时核对远端分支和记录的基线。Git 发送前用 Dapr ETag 领取一次写入权。领取后若结果不确定，使用原键和原参数只回读候选 SHA，分支被删除或退回原基线时仍会提示结果不确定。需要重新提交时，先等待旧请求结束，核对 Gitee 任务分支和相关提交，确认旧写入已经停止且未生效，再读取基线并使用新键发起新操作。不同意图各有对应的提交 SHA。只有仓库身份、分支头、提交及父 SHA 完成回读才登记 `project.repo.committed`。

应用返回 502 时不携带候选 SHA。确认旧写入已经停止且确需人工核对时，由部署管理员在相应环境的 Dapr 状态存储中只读查询执行标记。状态键由原样账本前缀、`gitee/repo/commit/` 和幂等操作摘要拼接。摘要为对 Go `json.Marshal` 编码的四元素数组 `[项目 ID, 仓库数字 ID, 任务分支, 去除两端空白的原幂等键]` 计算的 SHA-256 十六进制值。用标记中的 `candidate` 和 `baseSha` 核对固定 Gitee 仓库的目标分支、候选提交和唯一父提交。证据仍无法闭合时，保留原键和结果不确定状态。

Git 的原子校验覆盖单个目标引用。部署期间管理员应保留仓库数字 ID、路径和独立的默认分支，并禁止将任务分支设为默认分支。仓库重命名、同名重建和调整默认分支应安排在任务提交停用后。开通前核对 Gitee 仓库数字 ID、API 与 Git HEAD 返回的默认分支，并通过 Gitee 分支保护限制默认分支的写入主体。应用在推送前和回读时重新核对仓库及默认分支。Gitee 的引用更新和管理配置属于独立操作。

### Gitee 手动交付评审（IL1QXR）

在同一份 `I3_GITEE_WRITE_TARGET` 中增加 `"reviewBase":"main"` 可为该项目、公开仓库数字 ID、绑定凭据及任务分支授权手动 PR。省略 `reviewBase` 时只保留任务分支提交能力。绑定分支可以留空，或填写获授权的目标分支或任务分支。PR 目标始终取部署配置。交付源分支须为该单元与提交对应的 `i3/<unit>/<commit>`，并保持仓库默认分支独立。

工作台会话可通过项目页「交付评审」操作，沿用 `POST /api/units/{id}/review` 并提交当前 tag。先确认任务分支已有 `project.repo.committed` SHA 回执，回执来自目标分支或接续同一任务分支上已经回读的提交。评审比较 tag 固定的源码与这个 SHA，并回读 PR 详情。创建传入 `close_related_issue=false` 和 `prune_source_branch=false`。开放 PR 的 `mergeable` 缺失时显示「可合并性判不了」。回读及严格发布使用当前活动项目绑定下的最新有效提交回执。已合并 PR 与回执匹配时可从固定 SHA 读取源码，源分支可正常清理。

同一项目、单元和 tag 同时只有一个请求能取得创建权。丢失应答后重试会重新查询 PR，查不到时返回 502。平台明确拒绝创建 POST 时，收到 401/403 的请求可用 CAS 转换自己的标记。恢复权限后，相同交付先查回，仍无 PR 时才可领取新一次发送。Gitee 授权拒绝不新增评审事实。409 表示分支、PR 或绑定与交付证据冲突。Gitee 创建端点只接受分支名，无法以 SHA 为写入条件。

状态键为账本前缀、`gitee/repo/review/` 和 Go `json.Marshal` 编码的数组 `[项目 ID, 单元 ID, tag]` 的 SHA-256 十六进制值。若明确拒绝后重试仍得到 502，部署管理员可只读核对 Dapr 标记的 `owner`、`intent` 和 `denied`，并按仓库、源分支、目标分支和交付标识核对 PR。只有当前标记以 `denied: true` 记录相同意图时才允许恢复发送。标记仍为进行中、缺少所有者或 CAS 转换未生效时保持只读回查。

每个已登记的 tag 固定对应同一个 PR。任务分支产生新 SHA 回执后，旧 PR 的评审事实供历史查阅，旧 tag 的评审不再为当前来源作证。通过新的 i3 交付提交和 tag 继续，并让部署端显式授权相应的新任务分支。

验收路径和已验证的授权边界见 [本地验收报告](selftest-005/il1qxr/verification.md)。 [Gitee 官方 API 契约](https://gitee.com/api/v5/doc_json)

### 本机合成 Git 工作区试点

`Pipeline.RunGitWorktreePilot` 接收本机合成 Git bundle、作业 ID 和预期的完整 SHA-1 提交 ID。在专用本机引擎上配置 `BACKLOG_TEST_DOCKER_SOCKET`，并以 `I3_GIT_WORKTREE_PILOT_IMAGE` 指定预装 Linux 镜像的完整 ID。镜像提供 `/bin/sh`、支持 `-c` 字节计数的 `head`、Git 和 `/usr/local/go/bin/go`，且不声明卷。试点使用断网容器和私有临时目录。

流水线回读真实检出 `HEAD` 后，把 `BaseSHA` 和 `WorktreeID` 交给可信控制端。控制端只在本次领取事实确实落账时返回成功，流水线随后放行固定 Go 测试。拒绝或取消会回收该容器。真实容器专项由 `I3_GIT_WORKTREE_PILOT_TEST=1 go test ./internal/pipeline -run '^TestGitWorktreePilotRealDocker$'` 启用，运行测试的机器也需要 Git 来生成临时合成 bundle。

### TypeScript 执行环境（#91、#98）

发布或构建主机安装 Node.js `v24.22.3`。执行应用使用 PATH 上的 `node`，也可用 `I3_NODE24` 指定可执行文件路径。
在构建主机从仓库根目录预装工具链，再把 `I3_NODE_TOOLCHAIN` 指向此目录的绝对路径：

```sh
npm --prefix toolchains/node24 ci --ignore-scripts --no-audit --no-fund
export I3_NODE_TOOLCHAIN="$(pwd)/toolchains/node24"
```

DA 在新 PBC 的规格审查中选择「TypeScript · Node.js 24 LTS」，更新并确认技术方案。确认版本锁定执行器、Node、TypeScript 与类型声明版本、依赖锁文件摘要、执行命令和产物格式。已有单元接续工作沿用已有技术栈。运行期间使用 Node 内置模块，发布主机只需固定版本的运行时。Node 版本不符、工具链缺失、编译失败或用例未通过都会在工作项显示原因。

构建将编译后的 JavaScript 和 ESM 清单打成可复现 ZIP，质量报告显示实际测试条数、工具链与 ZIP 摘要。发布批次锁定相同的提交、tag、摘要与执行方案。TypeScript 服务支持单实体登记、编号查询和文件持久化。Go 的结构约定检查按既有范围适用，TypeScript 显示「判不了」。

专项脚本 `web/e2e/acceptance_typescript.cjs` 使用与规格专项相同的环境变量，验证技术方案、质量证据、人工验收、打 tag、发布及回滚。

#### 本地 Docker 打包

本地镜像使用仓库根目录的 `Dockerfile`。从仓库根目录可复用工作区的 Compose 配置构建新标签。

```sh
I3_APP_IMAGE=i3-composer:node24-local docker compose \
  -f ../docker-local/compose.yml -f docker-compose.local-build.yml build app
```

合并配置时把工作区的 Compose 文件放在第一位。使用独立 Git worktree 时，设置 `I3_COMPOSER_BUILD_CONTEXT` 为该检出的绝对路径，并使用工作区 Compose 文件的绝对路径。镜像构建会以运行用户 `65532:65532` 验证锁文件可读和 TypeScript 编译器可执行。

Compose 的 `e2e` 服务从同一份检出读取用例。对已启动的独立验收项目，可用同一组 Compose 文件执行 `run --rm --build e2e acceptance_typescript.cjs`，其余套件按仓库规定顺序执行。截图默认保存到工作区 Compose 目录下的 `test-results/<项目名>/e2e`，也可用 `I3_E2E_RESULTS_DIR` 指定绝对路径。

### Agent 业务调用与灰度（#30）

业务调用方通过 `POST /api/agents/{id}/invoke` 调用已发布的 Agent。调用方生成随机服务凭据并保管原值，请求带 `Authorization: Bearer <服务凭据>`。服务端通过 `I3_AGENT_INVOKE_TOKEN_SHA256` 配置凭据的 SHA-256 十六进制摘要。未配置时入口返回 503。工作台的签名会话用于发布操作，试跑和对话验收继续使用各自的入口。

请求体包含调用方提供的稳定会话标识和编排输入。会话标识以外层 `sessionId` 为准。

```json
{"sessionId":"conversation-42","input":{"customerText":"请核对这次服务。"}}
```

SA 发布后进入 10% 档，DA 依次放到 50% 和 100%。同一账本命名空间、Agent 和会话使用固定桶号，放量会扩大新版覆盖范围。执行使用账本中该次发布时的编排、工具和知识库配置，以及对应的版本和构建摘要。历史记录需要有匹配的构建及定义证据才可执行。回滚后由可执行的上一发布版本承接全部请求，首发回滚则撤下注册。

| 响应 | 调用方处理 |
|---|---|
| 200，`route=canary` 或 `route=previous` | 使用该发布版本的执行结果。 |
| 409，`AGENT_NOT_IN_ROLLOUT` | 首发未命中，由调用方继续原流程或转人工。 |
| 409，`AGENT_NOT_PUBLISHED` 或 `AGENT_RELEASE_UNAVAILABLE` | 当前没有可执行的目标版本，由调用方兜底。 |
| 403 或 503 | 核对服务凭据与入口配置。 |
| 422，`AGENT_EXECUTION_FAILED` | 已选择版本，执行未成功。 |

每个分流决定先写入 `@agent-invocations` 账本，再执行已选择的版本。调用方带同一服务凭据访问 `GET /api/facts?pbc=@agent-invocations&limit=100`，用响应的 `decisionSeq` 核对，记录档位、桶号、选路、版本、摘要与发布策略序号。分流事实省略会话原文、输入和回复。与放量或回滚重叠的请求沿用已读取的发布快照，后续请求读取更新后的策略。

当前 `invoke` 使用仓库里的 Agent 执行器。外部业务流量由调用方接入。专项可用 `web/e2e/acceptance_agent_invoke.cjs` 在独立演示账本运行，服务配置临时凭据的摘要，验收脚本通过 `I3_AGENT_INVOKE_TOKEN` 读取原值。

### 交付单元作废与复登

PA 从 `GET /api/units` 读取单元的 `registrySeq`，再调用 `DELETE /api/units/{id}?createdSeq=<registrySeq>` 作废这次登记。列表会移除该单元，详情返回 404。请求指向已更换的登记时返回 409，刷新后可核对当前登记。

同一 ID 可通过 `POST /api/units` 重新登记，并继续使用原事实链。已有业务事实时，应沿用原项目、构成和业务实现。作废期间暂停新建工作项、发起交付和验收判定，原工作项编号仍被保留。

### PBC 人工方案与验收

在方案页保存的人工 PRD、AD、AT 随工作流提交。生成保持人工正文，收敛只更新过期引用。
DA 可在空白单元的「构建 → 源码与流水线」导入源码目录或新增文件。Go 目录的根层须包含 `go.mod`。导入保留相对路径，读取 UTF-8 文本，跳过 `.git` 和 `.DS_Store`，代码草稿请求上限为 2 MiB。文件的新增、删除和目录替换先进入编辑区，点击「保存为草稿」后才落账。工作流使用已保存的人工代码，无需先运行一次生成脚手架。代码版本变化时，页面保留未保存内容供复制，并要求载入当前版本后重新编辑。
在 AT 中逐条写 `- AT-01 标题。Given 前提，When 操作，Then 预期。`，也可用 `AC-01` 编号并分行填写。
提交会固化一份待判定清单。BA 在验证页按当前提交逐条判定。清单为空、缺项、编号重复、属于旧提交，或任一条待判定或不通过时，SA 无法打 tag。
新提交重新验收，已打 tag 的历史判定仍可回放。

有活动草稿时，质量报告的交付闸显示制品和版本号，SA 无法为旧 HEAD 新打 tag。重新发起交付会将人工草稿内容提交并实测，通过当前提交的人工验收后才能打 tag。质量报告按提交标明测试和构建证据的归属。已经固化的 tag、历史回放与按 tag 运行的发布批次仍使用原提交和摘要。

BA 登记验收失败时，账本同时写入判定、缺陷和修复项。修复项带着原验收口径。当前提交的测试事实能指向原工作项时，修复项继承其数据范围和责任人。证据不足时，修复项会提示 BA 在发起前补全。

新登记的 PBC 缺陷在工作项显示失败提交、复现步骤及已知实现位置。DA 在代码页保存草稿，返回工作项确认该版本后发起修复。HEAD 或草稿变化时需重新确认。修复只提交代码，其他制品草稿留给后续工作项。机器交付结束后，验证页标出对应验收项「待重验」。新提交的清单须逐条人工判定。文档提交保留同一份代码和验收正文时，仍可从验证页运行规格实例。

### 通用工作项的生成草案

通用 PBC 由工作项标题和账本里的验收输入生成文档草案。「当……则……」会整理为 Given、When、Then，供 BA 确认。生成的 AT 不进入人工验收清单。缴费示例由演示种子显式生成，已提交的人工代码在后续生成和收敛中保留。

通用脚手架服务只提供健康检查。它声明脚手架范围，只有脚手架健康用例通过时也会记录 `test.run.scope=scaffold`。质量报告、工作项和验证页会显示业务未验证。实现业务时同步更新服务范围、制品说明和业务测试。

### 导入只读评审原型

PA 在交付单元的「原型」页选择「导入原型」，可在线预览 20 MiB 以内的 PNG、JPEG、未加密 PDF 和 UTF-8 HTML。PDF 展示首页。静态 HTML 继续在禁用脚本、表单和外部资源请求的隔离框中预览，支持内联样式、内嵌资源和滚动。

如果 HTML 依靠脚本生成画面，页面会在断网的独立 Chromium 容器中生成只读 PNG 快照。工作台上的图片可以滚动和画框，支持自带内联脚本和资源且可离线运行的页面。需要远程脚本、登录或业务 API 才能显示的页面会提示无法生成快照。快照截取顶部最多 8192 像素，并按原件摘要保存在制品卷中，刷新与重启后批注仍对齐。

HTML 的「交互预览」在浏览器的沙箱 iframe 中直接渲染导入原件，支持菜单切换、原生滚动、选择文字和页面内表单。该模式使用文件自带的内联脚本和内嵌资源，表单事件在原型内运行。在交互页点「画框批注」即可对当前内容标注。批注按导入序号、菜单路由和滚动区域定位，切换菜单仅显示该页面的框，刷新后重进页面可回放。返回「只读预览」可在固定快照上画框，也能查看历史线批注。

在现有应用 Compose 文件之后叠加 [离线渲染配置](../prototype-renderer/compose.yml)，将 `I3_PROTOTYPE_RENDERER_CONTEXT` 指向仓库内 `prototype-renderer` 的绝对路径，构建 `prototype-renderer` 并随应用启动。应用通过 `PROTOTYPE_RENDER_SOCKET` 连接只读挂载中的 Unix socket。渲染容器以非 root 用户运行，无网络，仅挂载 socket 卷。未部署渲染服务时，需生成的新快照会提示服务未就绪。

评审者可切换历史导入查看原件和批注。PA 画框后填写意见，系统用 `annotation.added` 记录本次导入序号与归一化坐标。交互页的矩形还会记录路由及滚动区域定位。账本中的 `prototype.imported` 保存原件摘要和来源，字节保存在制品仓库。只读评审记录独立于版本审批和构建。「原型还原」缺少视觉比对证据时显示「判不了」。

### 材料入库业务制品

新建微服务 PBC 时选择「材料入库」业务实现。业务表单、查询 API 和五条机器用例随提交一起构建。BA 在原型、构建预览或验证页启动当前提交的测试实例，可以按人工 AT 确认、拒绝和追溯入库单。SA 打 tag 发布 SIT 后，可以从批次打开对应提交的业务页面。

服务以千分位整数校验余量，将入库、归属快照与扣减后的余量写成一条确认事实。测试和 SIT 在制品卷中分开持久化。入口覆盖脱敏样例，材料字典、来源和计划系统的实时集成留待后续。 [验收证据](selftest-v32/材料入库验收.md)
| Agent 试跑 / 对话验收 | ✅ 真（本地判定） | `internal/agentexec` 按编排图逐节点执行：读会话、检索知识库、跑合规规则、判分支、转人工；**输入变了结论就变** |
| pub/sub | ✅ 真（收发闭环） | 声明式订阅 `components/subscription.yaml` → sidecar 建 consumer group → 事件回到 `/api/events/{topic}` → 落 `event.received` 事实；workflow 的**每一步**都发 `item.changed` |
| 种子数据 | ⚠️ 演示数据（已标注） | actor 写作 `seed`，页面上标「演示数据」；真跑出来的事实 actor 是 `x-fe`/`x-qa`/`x-ops`/`SA` |
| 仓库自己的 CI | ✅ 已接 | `.github/workflows/ci.yml`：每个 PR 跑 gofmt / go vet / go build / go test -count=1 + 前端 npm ci / build |
| 交付构建走 CI 服务 | ❌ 未接 | 产品里的构建是**真的编译**（`internal/pipeline` → `go build`），但跑在本机而不是 CI；接上要换掉 `pipeline.Build` 的实现，上层契约不变 |
| 平台员工模型调用 | ✅ 可配置 | Agent 工厂五个岗位与 BRD 续写接方舟 Agent Plan。任务返回实际模型、调用编号、耗时与草稿，状态取当前进程的在途请求 |
| 真实业务数据 | ❌ 未接 | 工具读的是仓内的语料 `internal/agentexec/data/corpus.json`，不是真实会话/账单系统 |

---

## 二、几个容易被当成「真」但不是的东西

**1. digest 曾经是拼出来的**

以前 `mockBuilder` 返回 `sha256:TreeSHA-...`——它只是树摘要换个前缀，
既不是编译产物的摘要，也不能用来核对「线上跑的就是这份字节」。
现在 digest 是 `go build` 出来的二进制的 sha256，可以随时复算：

```bash
sha256sum .i3-artifacts/blobs/sha256/<hex>   # 与事实里的 digest 一致
```

**2. 测试条数曾经是编出来的**

以前 `Test` activity 返回 `6 + len(tree)`——树里有几件制品就算几条测试。
现在条数来自 `go test` 的输出，失败时 `test.run` 事实里带失败用例名，
并阻断整条链路。

**3. 部署地址曾经是拼出来的**

以前 `Deploy` 拼一个 `https://test.i3.internal/fee-<hex>` 就当成功。
现在地址来自真实监听的端口，`/healthz` 返回 200 才算数；
`/api/<资源名>` 返回的是这个进程内存里的真实数据（资源名按工作项标题选，见第三节）。

**4. Agent 试跑曾经是回放**

以前把定义里存好的样例原样端出来，事实里明写 `source:"sample"`。
那证明不了任何东西：输入变了输出也不会变。
现在按编排图真跑一遍，结论随输入变；样例只作为「没接执行器时的兜底」，
且在界面上标出来。

**5. 「生成了代码」曾经被当成「按需求生成了代码」**

通用生成器按标题选术语并输出代码骨架。规格试点把确认后的字段规则和验收场景作为实现输入，并记录真实的用例与构建证据。语言与框架选择、通用分层方案和增量改造分别由 #91、#92、#94 跟踪。

**6. pub/sub 曾经只发不收，而且 workflow 的推进绕过了它**

事件发进 Redis stream 就没人消费了——看起来像消息总线在工作，其实是单向的。
更糟的是 workflow 推进走的是 `log.Notify`（事实一落就直接推 SSE），
中间那层总线成了装饰品：谁都能看见 `tag.created` 进了 Redis stream，
但没有任何东西消费它，也没有任何一步真的经过它。

现在两端都接上了：

- 收：`components/subscription.yaml` 让 sidecar 建 consumer group，
  事件回到 BFF 落成 `event.received` 事实，页面上能看到「收到的事件」；
- 发：**workflow 的每一步**（生成制品、收敛、提交、测试、构建，以及 verified 收口）
  都发一条 `item.changed`，不是只有后面几步发；测试与构建还会额外发一条细粒度事件。
  一次交付在总线上能数出 8 条 `item.changed`（5 步 + verified + 测试/构建各一条）。

怎么核对「总线不是装饰品」：跑完一条交付后数收到的 `item.changed`，
条数必须盖得住步骤数。`acceptance_exec.cjs` 里那条
「workflow 每一步都经总线发过事件」就是干这个的。

**7. 种子曾经冒充历史**

种子写的版本号、评测分、发布记录看起来像真干过。现在它们的 actor 是 `seed`，
界面上标「演示数据」；真跑出来的事实 actor 是具体角色，一眼能分开。

**8. 部署成功过，进程却赖着不走**

部署是起真进程，那就得有人收。早先的版本只在「换版本 / 回滚」时停旧进程：
每跑一轮验收就在机器上多留一个进程，服务退出时更是一个都不收
（实测一轮下来攒了 11 个）。现在：

- 同 (pbc, env) 换版本先停旧的；
- 服务退出时 `StopAll()` 把起过的进程全部收掉；
- 起进程失败/健康检查超时的路径也 Kill + Wait，不留僵尸；
- `Alive` 的判据是「reaper 收完了没有」——`ProcessState` 只有 `Wait` 之
  后才填，而僵尸进程对信号 0 也照样应答，两者都判不出真死。

判据很简单：验收跑完，`ps aux | grep app.bin` 只该看到当前在用的那几个部署；
停掉服务，一个都不该剩。

**9. 「没比对过」曾经被显示成「比过了、没差异」**

四闸里的「原型还原」需要视觉比对结果。比对没接时，旧代码传一个默认的
`unhandled = 0`，于是这条闸算出来是绿的，页面上写着「无未处理差异」——
一个从来没跑过的检查，显示成通过。

现在 `CheckCommit` 的第三个参数是 `*int`：传 `nil` 表示「没比对过」，
这条闸会标成 `unknown`、画灰问号、文案写「视觉比对未接入：这条判不了」。
这类未接入能力的辅助校验闸（`OK=true, Unknown=true`）判不了不挡发布（它不表示没过），但页面上不能拿它当证据；而预发/生产 Git 评审与作业交付证据等强制安全门禁（`OK=false, Unknown=true`）判不了则安全优先阻塞，两类统一口径见 [术语表 · 判不了](glossary.md#三需求与执行) 与本文 [预发/生产门禁与「判不了」口径](#预发生产门禁与判不了口径)。

---

## 三、生成器的边界（#97）

生成制品的证据取决于所选交付流程。

| 维度 | 现在 | 缺口在哪 |
|---|---|---|
| 语言 | 只有 Go（编译进二进制、digest = 二进制字节 sha256） | #91：按单元/规格选语言与框架前，前端、脚本、多语言服务都被生成成 Go 服务 |
| 模板 | 通用草案使用单文件和进程内存储。规格试点生成领域、HTTP 和文件存储层 | #92 跟踪通用架构方案，#94 跟踪已有代码的增量修改 |
| 规格 | 新建通用 Go PBC 可为新功能显式启用流程，等待业务澄清与技术方案审批 | 首版覆盖单实体登记与查询、文本或枚举字段和文件存储 |
| 验收连接 | 清单绑定提交。试点逐条记录场景到实际测试的关联 | BA 在验证页确认实际业务结果，SA 按提交打 tag |
| 生成质量 | 第五闸「符合规格」：AT 的 `### AC-n` 与代码 `// TestXxx：AC-n` 对账（#95） | 对账的是**落点有没有**，不是实现对不对；约定没用上时判不了，不假装通过 |

#95 的「符合规格」闸校验 AT 声明的场景在代码中有用例落点。试点还核对这些用例实际执行的结果，最终业务判定仍由 BA 完成。

---

## 四、怎么自己验一遍

复测前在构建应用、编译前端和运行脚本的同一工作树执行：

```bash
(
  set -e
  git rev-parse HEAD
  worktree_status=$(git status --porcelain --untracked-files=all)
  if [ -n "$worktree_status" ]; then
    printf '%s\n' '工作树含未提交改动，结果不代表任何提交。' "$worktree_status" >&2
    exit 1
  fi
  printf '%s\n' 'git status --porcelain --untracked-files=all: 空'
)
```

检查通过再构建与运行。归档时保留完整 SHA、工作树状态、账本和运行日志。若特意在开发工作树试验，也必须记录改动并标注结果不代表任何提交。

按仓库约定新建独立 Compose 项目，使用新 Redis 与制品卷，确认 sidecar、应用端口和 `BASE` 都属于本轮环境；不要让验收脚本写入现有开发或生产账本。
有工作区 `../docker-local/compose.yml` 时沿用它和当前启用的附加配置，用唯一的 `docker compose -p` 项目名及空闲宿主机端口隔离。换 `RUN_TAG` 不会清空账本。
[隔离容器复跑命令](selftest-v32/隔离容器复跑.md)给出实际使用的 Compose 覆盖和 Chromium 准备步骤。它从同一个归档构建应用并运行脚本，不使用工作区 Compose 默认指向的主 checkout。

```bash
# 1. 构建前端（容器方式可在构建镜像时完成）
(cd web && npm ci && npm run build)

# 2. 若从宿主机运行应用，先导出本轮设置，再启动
: "${ADDR:?请设置本轮应用的监听地址}"
: "${DAPR_HTTP_ENDPOINT:?请设置本轮 sidecar 的 HTTP 地址}"
: "${DAPR_GRPC_ENDPOINT:?请设置本轮 sidecar 的 gRPC 地址}"
: "${LEDGER_PREFIX:?请设置本轮账本前缀}"
: "${ARTIFACT_DIR:?请设置本轮独立制品目录}"
go build -o /tmp/i3-composer-bin ./cmd/i3-composer
WEB_DIR="$PWD/web/dist" REQUIRE_PUBSUB=1 SEED_DEMO=1 /tmp/i3-composer-bin

# 3. 新终端：显式导出本轮 BASE 后，按顺序各跑一次
(
  set -e
  : "${BASE:?请先设置本轮独立验收实例的 BASE}"
  SHOTS=$(mktemp -d "${TMPDIR:-/tmp}/i3-acceptance.XXXXXX")
  printf '本轮截图与汇总目录：%s\n' "$SHOTS"
  cd web/e2e
  export BASE RUN_TAG="${RUN_TAG:-$(date +%s)}" SHOTS
  node acceptance_v32.cjs   # v3.2：四阶段 / 打 tag / 批次发布 / 整批回滚
  node acceptance_exec.cjs  # 执行侧：真测试 / 真构建 / 批次部署 / 真收发
  node acceptance_flow.cjs  # 写路径：建单元 → 发起 → 越权 → 打 tag → 作废
  node acceptance_full.cjs  # 从零：建单元 → 建任务 → 真跑五步 → 打 tag → 批次
  node acceptance_v26.cjs   # v2.6 界面：编排工作台 / 质量报告 / 验收台
  node acceptance_plan.cjs  # 方案页三页签的布局宽度（只读，不写账本）
)
```

### 套件表（唯一口径）

| 脚本 | 覆盖 | 断言 | 依赖顺序 | 进 CI |
|---|---|---|---|---|
| `acceptance_v32.cjs` | 四阶段、打 tag 进池、项目级批次发布与整批回滚、验收清单绑提交 | 57 | **必须第一棒**：第 2 段断言项目下只有 4 个种子单元 | 否 |
| `acceptance_exec.cjs` | 执行侧证据：真测试条数、内容摘要 digest、真进程与 `/healthz`、pub/sub 真收发、验收清单 | 28 | v32 之后；自带 `RUN_TAG` 建单元 | 否 |
| `acceptance_flow.cjs` | 写路径：建单元 → 建任务 → 发起 → 越权被拒 → 验收 → 打 tag → 作废与重建 | 37 | v32 之后；自带 `RUN_TAG` | 否 |
| `acceptance_v26.cjs` | v2.6 界面与 Agent 编排：digest 闸、试跑与装配、质量报告（含 #95 第五闸）、验收台、对话拦截 | 69 | v32 之后 | 否 |
| `acceptance_full.cjs` | 从空账本跑完整链路：建单元 → 建任务 → 五步真跑 → 打 tag → 批次 | 20 | **放最后**：会新建单元并真起进程 | 否 |
| `acceptance_plan.cjs` | 方案页（PRD / AD / AT）预览与编辑区的布局宽度（2 个视口） | 12 | 无：只读，不写账本 | 否 |
| `shots_v26.cjs` | 不出断言，只截图 | — | 任意 | 否 |

前五套是「五套验收」（合计 211 项）；第六套 `acceptance_plan.cjs` 只测布局，不依赖 Dapr、不写账本，
以前没人跑也没有文档——现在与其它套件同口径（`SUMMARY n/n passed`），并在这张表里列明。
断言数字以本表为准：改断言时，这里、`README.md` 的验收段、脚本开头注释三处一起改。

**为什么要先编译再跑、而不是 `go run`：** `go run` 把 SIGTERM 送给 `go`
命令本身，编译出来的子进程未必收到。你以为重启了，8080 上还是上一次那个
进程在应答——改的代码没生效，验收却全绿。这个坑是真踩过的。
起之前先 `lsof -nP -iTCP:8080 -sTCP:LISTEN` 看是谁在应答；
跑编译好的二进制，信号直达进程，退出时 `StopAll()` 也才收得掉部署进程。

`acceptance_exec.cjs` 是最能说明问题的一套：它跑完一条交付后，
逐条核对账本里的证据——代码制品能不能编译、测试条数对不对、
digest 是不是内容摘要、部署地址是不是真的活着；还要**在页面上**核对一遍，
那些证据得是人看得见的，不是只躺在 Redis 里。

`acceptance_v32.cjs` 先检查项目 `p1` 的四个演示种子单元和发布历史，发现额外或缺失的单元、已有发布批次时会在浏览器启动前退出。
五套脚本均先核对 `BASE` 的 `/api/health`，只有 `pubsub.checked` 和 `pubsub.ok` 同时为真才运行。容器中应保留 `web/e2e/` 的脚本布局和种子文件 `internal/seed/agents.json`。
它和 `acceptance_full.cjs` 都会创建新单元，后者在本轮账本中新建自己的交付单元来验从零交付，
所以 `acceptance_full.cjs` 要**排在 v32 之后**：它会在账上留下一个新单元，
先跑它会让 v32 里「项目下只有 4 个种子单元」那条断言看到多余单元。
下一轮须切换到新的账本，而不只是换 `RUN_TAG`。

Go 侧还有一条进程内的：

```bash
go test ./internal/wf/ -run TestDeliveryChainReallyBuildsTestsAndDeploys -v
```

它不依赖 Dapr，直接把六个 activity 串起来跑：真编译、真测试、真起进程、
真等健康检查。

---

## 五、还没接的那几件事，各自要怎么接

| 事项 | 缺口 | 接口在哪 | 接上要做什么 |
|---|---|---|---|
| 交付构建走 CI 服务 | 构建是本地 `go build`，不是 CI | `internal/pipeline.Build` | 换成调 CI 的实现；上层契约（返回 digest）不变 |
| 交付产物的模型推理 | 交付 Agent 的试跑与验收使用本地规则 | `internal/agentexec.decide` | 为具体编排接入外部模型；保留节点契约 |
| 真业务数据 | 工具读仓内语料 | `internal/agentexec.runTool` | 换成调真实接口；工具名与入参映射不变 |
| 真还原对比 | 视觉比对未接：这条闸判不了 | `domain.CheckCommit(..., unhandled *int)` | 传 nil 表示「没比对过」，闸显示「判不了」而不是「无差异」；接上比对后传入差异数 |
| 规格试点扩围 | 首版支持 Go 单实体登记和查询 | `internal/specgen` / `internal/wf/spec_delivery.go` | 按 #91、#92、#94 扩展语言、架构与增量策略 |
| 生成质量闸 | 只对账 AC 落点是否存在，判不了「实现得对不对」 | `domain.specGate` | #95 已加「符合规格」闸：AT 声明了 AC 而用例没落点就红；不引入新事实，约定没启用时标「判不了」 |

这四处都是**换实现，不改结构**：编排、账本、闸门、页面都已经是真的了。

仓库自己的验证已经接到 CI（`.github/workflows/ci.yml`，每个 PR 都跑）。
五套 Playwright 验收不在 CI 里：它们要 Dapr sidecar 与真实进程部署，
在 CI 上只能跑成假绿，所以在本地跑。第六套 `acceptance_plan.cjs` 只读布局，同样不进 CI。

**顺序是硬约束，但不是自动强制的**：`acceptance_v32.cjs` 的前置是干净账本（4 个种子单元），
在跑过别的套件之后跑它，会看到多余单元并红 3 条——那是前提没满足，不是产品缺陷。
想复现「顺序反了会怎样」，在一本跑过 `full` 的账上直接跑 v32 即可。

## 五、启用平台员工模型

服务端设置 `I3_AGENT_API_KEY_FILE` 指向只读密钥文件。默认模型是 `deepseek-v4.1-flash`，接口是方舟 Agent Plan 的 `https://ark.cn-beijing.volces.com/api/plan/v3`。可用 `I3_AGENT_MODEL`、`I3_AGENT_BASE_URL` 覆盖。对话工作台按轮切换模型时，再用 `I3_AGENT_MODELS`（逗号分隔）声明白名单；默认模型始终在名单内，未配置时页面只显示默认模型。Docker 部署时将仓库外的密钥文件以只读方式挂到应用容器，确保运行用户可读。密钥只用于服务端请求头。

未配置 `I3_AGENT_API_KEY_FILE` 时，可改用本机已安装并认证的 Claude Code CLI 作为纯文本模型后端（详见 [AD 模型 CLI 后端](ad-model-cli.md)）：

- 优先级：`I3_AGENT_API_KEY_FILE` > `I3_AGENT_CLI` > 自动探测 `claude`。
- `I3_AGENT_CLI`：默认 `claude`，可填命令名或绝对路径；设为 `off` / `none` / `0`（大小写不敏感）时明确禁用，保持未配置模型。显式设置但找不到可执行文件时启动报错；未显式设置且自动探测不到 `claude` 时保持 `WorkerModel=nil`（仍返回「未配置 AI 模型网关」）。
- `I3_AGENT_CLI_BIN`：覆盖可执行文件路径。
- `I3_AGENT_MODEL`：仅显式设置时作为 `--model` 传入；未设置时沿用本机 claude 默认模型（不套用 HTTP 的 `deepseek-v4.1-flash`）。未指定模型时 `Name()` 返回稳定名 `claude-code`。
- `I3_AGENT_CLI_TIMEOUT`：单次调用超时秒数，缺省 10 分钟，不套用 HTTP 客户端的 150 秒超时。
- 限制：CLI 后端只支持纯文本补全，`CompleteWithTools` / `RunToolLoop` 等工具调用循环会返回明确错误（`当前模型后端（CLI）不支持工具调用循环`），不静默降级；子进程继承当前进程环境，凭据由本机 claude 自身配置提供，应用不保存任何 token。

在 Agent 工厂派发任务时，BA 可使用业务分析，PA 可使用原型，DA 可使用全栈、测试和运维。测试与运维可附上所选单元的历史账本证据。员工返回供人工审核的草稿。BRD 续写把模型文本追加到当前编辑框，仍由 BA 保存。测试执行、构建、部署与发布继续走原有交付流程。

---

## 六、隔离与并行

同一套 Dapr 上可以同时跑几套账本：

```bash
LEDGER_PREFIX=demo2/ WORKFLOW_NAME=i3-delivery-2 ADDR=:8082 go run ./cmd/i3-composer
```

- `LEDGER_PREFIX`：账本前缀。事实写到 `log:<pbc>:` 前缀不同的键上，互不干扰。
- `WORKFLOW_NAME`：workflow 名。名字不同 = Dapr 里不同的 actor 类型，互不抢工作项。

工作项自己带着账本前缀走（`wf.Input.Ledger`）：它落到哪个进程执行是 Dapr 决定的，
账本归谁由工作项说了算，不由执行它的进程猜。

**一个端口上的硬约束：收事件的那个实例必须在 8080。**

sidecar 是把订阅到的事件用 HTTP 投给应用的，投递地址是
`--app-channel-address` + `--app-port`（`docker-compose.yml` 里是
`host.docker.internal:8080`）。所以：

- 监听 8080 的实例 → 收得到 `tag.created` / `item.changed`，落 `event.received` 事实；
- 监听别的端口的实例 → 能发（发是主动调 sidecar 的 HTTP API），
  但**收不到**，它自己那条 `events` 账本会是空的。

workflow 不受这个限制：work-item 流是应用**主动**连 sidecar 的 gRPC 拉取的，
端口是多少都无所谓。

想多套账本真并行，就给每套各起一个 sidecar（各自的 app-port），
或者让每套用各自独立的 pubsub 组件名。

### 事件账本隔离与尾部有界读取

同一 Redis 上的 pubsub 主题（`tag.created` / `item.changed` / `agent.changed`）由所有实例共享。为防止其他实例的事件灌入本实例并拖慢 `/api/state` 冷读（见 Gitee `#IL3GBJ`）：

- **发端标注**：workflow 活动通过 `Activities.publish` 发出的事件一律附带 `data.ledger`（该工作项实际落账的 `LEDGER_PREFIX`）。
- **收端隔离**：`/api/events/{topic}` 核对 `data.ledger` 与本实例 `LEDGER_PREFIX`，以及 `CloudEvent.source` 与本实例 sidecar `app-id`（来自 `DAPR_APP_ID` 或 `/v1.0/metadata`）。属于他实例的事件直接返回 `200 {"received":true,"ignored":true}` 让 Dapr 正常 ACK，不落本实例账本也不推 SSE。识别到 `app-id` 时，收件账本写入 `events:<app-id>`，即使两实例同用空 `LEDGER_PREFIX` 也不会共用游标或互相 CAS 竞争。
- **读端有界**：`/api/state`（`eventsFor`）通过 `Store.WalkRecent` 从 `head` 倒序读取，凑满页面展示上限（20 条）或达到扫描上限（128 条）即停；`GET /api/events` 通过 `Store.LoadRecent` 默认读取最近 100 条（支持 `?limit=N`，上限 500），不再整本拉回历史事件。

### 孤儿事实键处理与存量清理

账本写入先落内容寻址事实键 `log:<pbc>:<seq>:<hash>`，再以 ETag CAS 推进 `log:<pbc>:head`。

- **CAS 冲突安全回滚**：当单链原子 CAS（`guard == nil` 或同链凭据）明确收到 `dapr.ErrConflict` 时，先回读目标账本当前权威链核对对应 `seq` 的已提交哈希；确认候选键未被权威链引用（且不会误删同秒同内容同哈希的赢家事实）后，尽最大努力调用 `DeleteState` 回收孤儿键。跨账本 `CompareAndSetState`（旧版 Redis 组件可能半提交，一侧凭据可能已引用另一侧哈希）及网络超时/状态不明（`ErrDown` / `Unreachable`）时保守不自动删键。
- **崩溃窗口与历史存量**：进程在写事实键后、推进 `head` 前异常崩溃，或升级前已积累的历史竞争键，仍可能残留在 Redis 中；读路径只沿 `head → Prev` 行走，不影响账本正确性。
- **存量核对与清理**：可在停写或低峰期用 `redis-cli --scan --pattern '*log:<pbc>:*'` 导出目标账本的物理键列表，交由 `store.Store.FindOrphanKeys(ctx, pbc, keys)` 对照权威哈希链精准筛出孤儿键（自动跳过 `head` 键、活跃事实键及其他账本/子命名账本键），确认清单后再按键删除。

### Backlog 生成升级

仓库部署按每个 Dapr app-id 对应一个 i3 Composer worker 运行。需要并行运行不同版本时，每套使用独立 sidecar 和 app-id。Workflow 名区分实例定义。连接同一任务流的 worker 共同消费工作项，需要相同的工作流和活动注册。

升级到 Backlog 生成 v2 时，先停止连接该任务流的旧 i3 Composer 进程，再沿用原 app-id、`WORKFLOW_NAME`、账本与制品卷启动新版。新版同时注册 `-backlog-v1` 的工作流和活动，已预约或执行中的旧实例可继续恢复。新版预约才会使用 `-backlog-v2` 的活动和进度事实。

## GitLab SIT 发布 PBC

首期在独立工作台中装配一个 PBC 目标。SA 在项目发布编排中选择 SIT，批次锁定已打 tag 的提交、CODE 与构建摘要。i3 导出源码到私有 GitLab 项目并触发流水线，GitLab Runner 测试并构建制品，目标机用独立 Docker 容器和数据目录运行。i3 核对流水线、镜像及业务地址的健康响应后显示直达链接。

- `I3_GITLAB_SIT_UNIT` 为首期 PBC ID。缺省时沿用本地发布。
- `I3_GITLAB_SIT_ORIGIN` 和 `I3_GITLAB_SIT_PROJECT` 为受信 GitLab 地址及其私有项目数字 ID。
- `I3_GITLAB_SIT_URL` 为产品可访问的固定 IP、端口和协议。工作台也需能访问该地址的 `/healthz`。
- `I3_GITLAB_SIT_TOKEN_FILE` 为专用项目 API 凭据文件。一个目标由一个启用了 GitLab SIT 的工作台实例执行，启用该实例前核对入口、权限和网络连通性。

受信 CI 模板、Runner、SSH 接收器和安装方式见 [GitLab SIT 部署说明](../deploy/gitlab-sit/README.md)。页面和远端验证见 [验收速查](../specs/003-gitlab-pbc-sit/quickstart.md)。
