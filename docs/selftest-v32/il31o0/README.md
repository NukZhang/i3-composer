# 空对话建项目 · 浏览器与真实接口证据（#IL31O0）

2026-12-15 在隔离实例上跑：真实 `cmd/i3-composer` 二进制（`ADDR=:18092`）、独立 Dapr sidecar
（`il31o0-daprd`，容器内 3500/50001 映射到宿主 3520/50041，接既有 placement 与 scheduler）、
独立账本前缀 `il31o0/`、`SEED_DEMO=0`。模型是**本机合成夹具**（`/chat/completions` 第一轮返回
`create_project` 工具调用，收到工具结果后返回最终答复），只用于证明工具链与落账，不代表模型质量。

## 录到的证据

| 文件 | 内容 |
| --- | --- |
| `01-empty-conversation.png` | 无项目绑定的空对话：输入框可用，提示「说一句『帮我建个项目』」。 |
| `02-bound-after-create.png` | 发一句话之后：Goal 卡片出现 `p6287`，URL 带 `project=p6287`，左栏出现新项目。 |
| `03-tool-evidence.png` | 对话里的工具证据卡：`create_project`「已在对话里新建项目（p6287），当前会话已绑定到该项目」，带「查看项目 →」。 |
| `04-reloaded-bound.png` | 刷新后仍是绑定态，不回到空对话。 |
| `events.json` | `GET /api/sessions/{id}/events` 原始响应：`type=tool` + `toolName=create_project` + `status=ok` + `navTarget.view=projects`。 |
| `result.json` | 浏览器脚本的通过项清单。 |

## 复现

```sh
# 1) 合成模型夹具（第一轮返回 create_project 工具调用）
PORT=18091 node model-fixture.mjs

# 2) 独立 sidecar
docker run -d --name il31o0-daprd --network i3net -p 3520:3500 -p 50041:50001 \
  -v "$PWD/components":/components:ro --add-host host.docker.internal:host-gateway \
  i3-dapr:dev ./daprd --app-id=il31o0 --app-port=18092 \
  --app-channel-address=host.docker.internal --dapr-http-port=3500 --dapr-grpc-port=50001 \
  --placement-host-address=i3-placement:50005 --scheduler-host-address=i3-scheduler:50006 \
  --resources-path=/components

# 3) 应用
ADDR=:18092 DAPR_HTTP_ENDPOINT=http://127.0.0.1:3520 DAPR_GRPC_ENDPOINT=127.0.0.1:50041 \
  LEDGER_PREFIX=il31o0/ WORKFLOW_NAME=il31o0 SEED_DEMO=0 SESSION_KEY=il31o0-session-key \
  I3_AGENT_API_KEY_FILE=./model-key I3_AGENT_BASE_URL=http://127.0.0.1:18091 \
  I3_AGENT_MODEL=fixture-model I3_SESSION_DRAFT_REVISION=il31o0-e2e \
  /tmp/il31o0-e2e/i3-composer-bin

# 4) 浏览器验收（Playwright）
node browser.cjs
```

`browser.cjs` 与 `model-fixture.mjs` 是本轮一次性脚本，没有进仓库：它们依赖本机 Playwright 与
Chromium 路径，进仓库会把机器相关路径带进测试。仓库内的机器级证据是
`internal/bff/superagent_tools_test.go` 的 `TestSuperAgentEmptyConversationCreatesProjectThroughToolLoop`。

## 同时跑的机器级检查

```
go vet ./...                       通过
go test ./...                      通过（含新增 5 个单测用例 + 1 个工具循环用例）
npm --prefix web test              77/77 通过
npm --prefix web run build         通过
```