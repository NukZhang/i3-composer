# ISS-02 单项目试点验收记录

2026-12-08 · Orca #33 · 基线 `f55ac6f` · [Gitee IL1BYB](https://gitee.com/tombegin/i3-composer/issues/IL1BYB)

本轮完成权威绑定、持久排队、事件读取、项目授权与旧入口兼容。真实同轮插话保留 `Unknown`，草稿返回 `501 SESSION_STEER_UNAVAILABLE`。接口、配置和部署边界见 [SuperAgent 会话](../AGENT-SESSIONS.md)。

## 隔离执行

使用 Compose 项目 `i3-il1byb-q9fxhupz` 的 `daprio/daprd:1.19.0` 和 `redis:7-alpine`。Dapr 的 outbound 健康检查实际返回 `204`，`/v1.0/metadata` 报告 `statestore` 为 `state.redis/v1`。每个用例使用独立账本前缀和私有临时目录。用例运行真实 BFF handler、队列执行器、内容寻址校验与 Dapr/Redis ETag 账本。网关头和签名 Cookie 用测试身份，草稿模型是回环 HTTP 测试服务。

```sh
I3_TEST_SESSION_DAPR_URL=http://127.0.0.1:<isolated-port> \
  go test -race -count=1 -v ./internal/bff \
  -run '^(TestAgentSessionPilot|TestSessionEventEvidence)'
```

| 核对项 | 实际结果 |
| --- | --- |
| 绑定与重试 | `201` 创建项目内 Goal/协调 Dispatch/Session。重复建 Goal 回 `200`，复用同一绑定。应用拒绝同一私有卷启动第二个队列执行器。 |
| 排队与 CAS | A 的草稿请求在途时，B 并发重复提交均返回相同的 `202` 回执，同 ID 更换输入返回 `409`。释放 A 之前只有一次执行调用，B 的输入仅出现在下一轮请求。A 的原执行结果正常入账，B 只执行一次。 |
| 恢复 | 重装配 BFF 与队列后，A 得到 `SESSION_TURN_INTERRUPTED` 和 `unknown: true`，已受理的 B 单独执行。模型总调用两次。 |
| 事件 | 两轮共六条事件，三页按顺序读出，末页保留游标，跨会话游标返回 `400`。关掉原始转录入口后仍能读允许发布的消息字段。审核者只看到状态元数据。去除私有正文后，读取返回 `503` 与 `unknown: true`，未前推游标。 |
| 越权和兼容 | 缺 Cookie、缺可信凭据、角色不匹配、跨站写入、其他作者、无项目授权、Worker 目标和审核角色写入均返回 `403`。目标链与私有索引未推进，制品、草稿调用和公开通知均为零。通用事实接口继续拒绝私有账本，ISS-01 原会话仍可成功续轮。 |
| 事件形状 | 对 `tool`、`artifact`、`decision` 的字段白名单做契约测试。草稿无三类生产者，运行证据中只有 `text/progress/error`。 |

排队测试从真实状态账本读回以下事实序。证据仅保留类型和顺序。

```text
1 session.created
2 session.bound
3 message.posted            A
4 session.turn.started      A
5 message.posted            B
6 session.appended          A
7 session.turn.started      B
8 session.appended          B
```

`go vet ./...`、`go test -count=1 ./...`、`npm --prefix web ci`、`npm --prefix web run build` 均通过。Vite 报出部分产物超过 500 kB 的体积提示。此次切片未修改 UI，完整 Playwright 五套验收留在后续联调和 PR 门禁。

## 后续门禁与清理

ISS-04 已在独立环境证实 App Server `0.173.0` 的原轮消费，也证实同 `clientUserMessageId` 重投可以重复消费，进程异常退出可以丢失已受理消息。已将持久投递、原轮绑定和 `Unknown` 对账约束写入会话文档。i3 消息入口的同轮消费、实际网关和部署路径仍需联调。授权改动保留维护者人工评审。`server.go` 在现有会话路由块只加一行注册入口，具体 handler 放独立文件，已将路由位置交协调者与 ISS-07 对齐。ISS-03 前端文件未改动。

专用 Compose 容器、网络及测试数据均已清理，复用的基础镜像保留。临时私有转录目录由测试清理。报告未保留转录、令牌或网关凭据。

[正式二进制与浏览器复验](il1byb-formal/verification.md)
