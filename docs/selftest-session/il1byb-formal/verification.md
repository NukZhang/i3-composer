# IL1BYB 正式二进制本机验收

2026-12-08 · [Gitee IL1BYB](https://gitee.com/tombegin/i3-composer/issues/IL1BYB)

从 Gitee 主干 `ff4e777942c956c7b0be287d55027bebff7d759a`（树 `1dd420474991d007edbda48e42583707210380b0`）装配。原 ISS-02 私有试点从 `58b5ea1` 取净差异，保留主干已合入的 CLI 适配器。实际使用 `go build ./cmd/i3-composer` 构建的正式入口和 `I3_SESSION_CLI_PILOT_FILE`，合成数据只走本机环境。达成的授权范围为一个项目、一个固定单元和两个项目授权的独立合成身份。

## 消息和会话

| 验收项 | 实际读回 |
| --- | --- |
| 原轮消费与终态 | 原生 ACK 时没有模型响应 ID，原 HTTP 请求尚未结束。同一应用轮 A 的原生线程、轮次和进程代次后来对应一个原轮用户项及本机 llama.cpp 的真实响应。请求携带一份插话和零份排队 B，返回 `CEDAR`，输入 354 token、输出 3 token。i3 提交序号 8 的消费事实后返回 `200 steered`，原轮最终回复为 `CEDAR`。 |
| 持久队列与重启 | A 终态为序号 9，排队 B 在序号 10 开始新轮。同一线程分配新的原生轮次和应用执行代次。C 活跃时已持久排队的 D 在 i3 重启后完成，重启前的游标继续返回 U 的未知事件和 D 的终态。 |
| 重复与未知 | 并发重试只读旧投递。重启后已消费插话复用 `200`，队列重试复用 `202`。仅有 ACK 的 U 持续返回 `503 SESSION_STEER_UNKNOWN`，同 ID 改排队返回 `409`。U 在实际推理请求里出现零次，重复请求无新事实。 |
| 权限与私有数据 | 10 次越权写入，加上跨所有者读和未授权创建，均返回 `403`，会话与索引没有写入，未产生私有制品或对应投递。Dapr 回归还核对了零执行器调用、零公开通知。已授权事件不携带原生运行时标识。 |
| 缺省与旧入口 | 移除正式 CLI 配置后，项目插话返回 `501 SESSION_STEER_UNAVAILABLE` 且无新事实。旧 `/api/sessions/{id}/turns` 在同一正式二进制上连通回环草稿推理，首次写入和同 ID 重试均返回 `200`，只有一次实际模型调用、两条事实且未创建 CLI 状态，跨所有者读为 `403`。 |

[真实 HTTP 证据](http-evidence.json) 含合成标识、事实摘要与游标。消费摘要由私有 CLI 回执重算，实际调用与账本事实匹配。运行时为 Codex App Server 0.173.0、llama.cpp b13070 和 Qwen2.5-0.5B-Instruct Q4_K_M。Dapr 1.19.0 和 Redis 7 使用专用 Compose 项目。应用重启复用私有卷与状态组件，测试覆盖 SIGTERM 退出。生产网关、业务正文和生产推理均未启用。

## 工程与浏览器

`go vet ./...`、`go test -p 1 -count=1 ./...`、Dapr 专项 `go test -race`、正式 HTTP 端到端 `go test -race`、`npm --prefix web ci` 和 `npm --prefix web run build` 通过。Vite 保留现有大产物提示。

浏览器使用独立账本、构建沙箱和 Chromium，启动前核对 `pubsub.ok=true`、种子四个单元、零发布批次。按仓库顺序五套共通过 264 项。 `US-07` 事实读回真实 `test.run`（1/1）及 `build.succeeded` 的内容摘要。 [浏览器套件输出](browser-suite-results.txt) · [工作项事实](browser-exec-facts.json) · [发布批次](v32-release.png) · [单会话打 tag](flow-tag.png)

本轮三个专用 Compose 项目与 Playwright 容器已清理。读回 Docker 容器、网络、卷和验收监听均为零，验收业务账本仅存在于本机专用环境。鉴权与核心入口等待维护者人工评审。
