# 规格服务

使用 Go 1.22 或更新版本。在模块根目录运行：

```sh
go test ./...
go build -o service ./cmd/service
I3_SPEC_DATA_DIR=./data ADDR=127.0.0.1:8080 ./service
```

`cmd/service` 组装应用。领域模型和存储接口在 `internal/domain`，HTTP、文件存储和 Dapr State Store 适配器分别在 `internal/httpapi`、`internal/filestore` 和 `internal/daprstore`。

当配置 `DAPR_HTTP_ENDPOINT` 或 `DAPR_HTTP_PORT` 时，服务自动通过 `${DAPR_HTTP_ENDPOINT:-http://127.0.0.1:${DAPR_HTTP_PORT}}/v1.0/state/${DAPR_STATE_STORE:-statestore}` 持久化数据，并在 Dapr 为空且无 bootstrap 哨兵时一次性自动迁移本地目录中的历史 JSON 文件（留存 `.migrated.<timestamp>` 备份）；未配置 Dapr 环境变量时按 `I3_SPEC_DATA_DIR` -> `I3_DATA_DIR` 优先级回退本地文件目录。持久化结构带有 `schemaVersion` 与 Fail-Closed 反序列化保护，进程监听 `SIGINT`/`SIGTERM` 在 5s 内优雅停机。
