# IL1BYE 本机 CLI 合成数据验收

试点使用 `Codex App Server 0.173.0`、macOS arm64、非 root 进程和合成数据。适配器未装配到 BFF。`SessionDraft` 继续提供现有草稿路径。单项目和单元授权、应用轮次分配、消息队列、账本和工作台由上层持有。

## 接入契约

| 调用 | 用法 |
| --- | --- |
| `NewCLIPilot(CLIPilotConfig)` | 默认关闭。启用需给出授权的 `UnitID`、固定原生 `BinaryPath`、编排方选定的合成工作目录 `Workspace`、拥有者权限为 `0700` 的 `StateRoot`、本机 `ResponsesURL`、`Model` 和 `ModelRevision`。`ResponsesURL` 使用 `http://127.0.0.1:<port>/v1/responses`。 |
| `Open(ctx, unitID, sessionID)` / `Resume(ctx, unitID, CLIIdentity)` | Session ID 由上层分配。同一私有目录同时仅有一个执行者。上层保存 `Identity()` 返回的线程、版本和执行者代次。重启传入上次身份，回读同一线程并分配新代次。`Close()` 回收进程和侦听端口，保留会话私有状态供恢复。 |
| `StartTurn(ctx, messageID, text)` / `WaitTurn(ctx, turnID)` | 先预占应用轮次。提交使用稳定消息 ID，同 ID、同正文复用原轮次结果，投递不明返回 `ErrCLIUnknown`。活动轮次等待同轮终态，恢复后可按原 ID 读回终态。运行中的回复是私有数据，已提交正文由 i3 会话层保存。 |
| `Steer(ctx, expectedTurnID, messageID, text)` | 先持久保留原轮、消息 ID 和正文摘要，再发一次 `turn/steer`。`accepted` 只确认原轮 RPC 受理。相同请求回读已有状态。活动轮同时只允许一条尚未证实消费的插话，失配返回 `ErrCLIConflict`。 |
| `WaitSteer(ctx, messageID)` / `LookupSteer(ctx, messageID)` | `consumed` 同时带原轮用户项和本机推理响应 ID。已保存证据可跨重启回查。查到运行时用户项时可记录入轮，推理证据缺失仍返回 `unknown` 与 `ErrCLIUnknown`。上层在 CAS 核对轮次和代次后提交事实。 |
| `Interrupt(ctx, turnID)` | 针对当前原轮。调用成功后继续等待 `WaitTurn` 返回 `interrupted`。 |

固定版本使用 App Server 的实验字段 `additionalContext` 传递一次性关联标记。中继要求同一个本机推理请求同时出现该标记及完整用户输入，并收到可信推理端的完成事件和实际用量，再与 App Server 的原轮用户项关联。回执和诊断由受保护后端读取，公共事件发布前使用上层的白名单。投递不明时复用原消息 ID 查证，禁止向 CLI 重投或改为排队。

启用只读项目沙箱、审批 `never` 和外层 macOS 文件及地址白名单。子进程只访问本会话的认证回环中继，中继只向配置的推理端口 POST。中继拒绝转发工具调用，关闭会话时回收整组进程。试点仅使用受信本机推理服务的输出。业务转录和部署出站范围另行审批。

## 复验

准备三个绝对路径。测试程序自行创建合成项目、私有会话状态、回环 Responses 服务及离线模型进程，测试完成时关闭服务并删除测试目录。

| 输入 | 已验证版本与校验 |
| --- | --- |
| `I3_CLI_TEST_BIN` | Codex `0.173.0` 的 macOS arm64 原生二进制，SHA-256 `c1b28ffe0db1902e6b4e0c8c7df8c028cd0f4509e248ed13e0008bd3923df6f2`。应用构造及每次启动均检查摘要。 |
| `I3_CLI_TEST_LLAMA` | llama.cpp `b13070` 的 `llama-server` 绝对路径。发布包 SHA-256 `3e0f70da95798e3f4821adc02218b5c50383b5721748063163034314b8c4a2e6`。[macOS arm64 发布包](https://github.com/ggml-org/llama.cpp/releases/tag/b13070) |
| `I3_CLI_TEST_GGUF` | Qwen2.5-0.5B-Instruct Q4_K_M，SHA-256 `74a4da8c9fdbcd15bd1f6d01d621410d31c6fc00986f5eb687824e7b93d7a9db`。[固定权重来源](https://huggingface.co/Qwen/Qwen2.5-0.5B-Instruct-GGUF/tree/9217f5db79a29953eb74d5343926648285ec7e67) |

```sh
I3_CLI_TEST_BIN=/absolute/path/to/codex \
I3_CLI_TEST_LLAMA=/absolute/path/to/llama-server \
I3_CLI_TEST_GGUF=/absolute/path/to/qwen.gguf \
go test -race -count=1 -v ./internal/agentexec -run '^TestCLIPilotRealCodex$'
```

在首次 Responses 请求悬挂时提交插话。真实 Codex 返回同轮 ACK，随后发送的请求含一份随机标记和完整插话，真实离线模型在同一轮选出指定标签。夹具只控制首个请求的等待时机并转换 Responses SSE 帧，模型响应源自本机推理。其余断言覆盖错误轮次、重复启动和投递、重启读回原消息项、取消、ACK 后的强制退出，以及真实 OS 沙箱的权限探针。

## 本轮执行证据

2026-12-08，基线 `426238bfe773a1dadf1cf04d271de016a70c9cee`，macOS `26.5.1` arm64。`go test -race -count=2 -v ./internal/agentexec -run '^TestCLIPilotRealCodex$'` 连续通过两轮。第二轮证据摘录如下。

```text
thread          01a25545-0018-7e92-b4c4-9a7d8cad4521
turn A          01a25545-0472-7ec3-9e69-cc28f35c3518
marker          EERA7P4XG3IZD6C6A2EDIY5UNV
user item       01a25545-1061-7820-bd56-b9f6c7d77c1a
model response  chatcmpl-SCmAagYQGYAOwiHg5HLGVAvsnHviNOTm
A       completed, marker copies=1, reply=CEDAR
B       read back A's item; marker visible in model input, reply=CEDAR
cancel  01a25545-262e-79d0-b0bf-5269a572a34d interrupted
crash   01a25545-2806-75d0-b153-fd91a50c5cc5 interrupted after resume; steer unknown
Codex PID=66818 exit=0; resumed Codex PID=67513 exit=0; llama PID=66732 exit=0
```

沙箱探针确认了项目目录可读、项目改写及目录外读取被拒、私有目录可写、任意 Shell 进程被拒、出站限于唯一获准的回环端口。重复插话和重试后的未知投递均未再次发送给 Codex。正常退出的回环服务、子进程与私有测试状态由夹具回收。

## 工作台回归与清理

`go vet ./...`、`go test ./... -count=1`、`npm --prefix web ci` 和 `npm --prefix web run build` 均通过。工作台回归使用适配器提交 `a8e8ea77622eee526a561925fdb0652aa9f7c505` 的 Go 源码，CLI 仍按默认配置关闭。应用、Dapr、Redis、测试 Docker 引擎和制品均使用此次专用 Compose 项目。基线将种子登记写到带前缀的 `units`，工作台读取共享 `units`，所以在独立 Redis 内使用默认账本前缀。浏览器启动前核对 `pubsub.ok=true`、项目 `p1` 的四个种子单元和零个发布批次。

| 顺序 | Playwright 套件 | 通过 |
| --- | --- | --- |
| 1 | `acceptance_v32.cjs` | 78/78 |
| 2 | `acceptance_exec.cjs` | 41/41 |
| 3 | `acceptance_flow.cjs` | 43/43 |
| 4 | `acceptance_full.cjs` | 22/22 |
| 5 | `acceptance_v26.cjs` | 80/80 |

`vfs` 引擎执行轮为 262/264。`flowe490p/US-09` 的 `item.blocked` 事实记录「无法确认自动测试沙箱已回收」，后续构建和门禁证据缺失。复验使用新账本和新的专用测试引擎，仅在临时 Compose 中将存储改用 `overlay2`，保留测试容器的权限、资源和网络约束。复验五套合计 264/264。此处是工作台回归，CLI 消费链由上面的真实进程夹具独立验证。

测试专用 Compose 容器、网络、数据卷和镜像均已清理，按项目名称回查为零。未启动任何业务推理或发布任务。
