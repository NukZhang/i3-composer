# 规格服务

使用 Go 1.22 或更新版本。在模块根目录运行：

```sh
go test ./...
go build -o service ./cmd/service
I3_SPEC_DATA_DIR=./data ADDR=127.0.0.1:8080 ./service
```

`cmd/service` 组装应用。领域模型和存储接口在 `internal/domain`，HTTP、文件存储和 Dapr State Store 适配器分别在 `internal/httpapi`、`internal/filestore` 和 `internal/daprstore`。

当配置 `DAPR_HTTP_ENDPOINT` 或 `DAPR_HTTP_PORT` 时，服务自动通过 `${DAPR_HTTP_ENDPOINT:-http://127.0.0.1:${DAPR_HTTP_PORT}}/v1.0/state/${DAPR_STATE_STORE:-statestore}` 持久化数据，可在 MySQL / PostgreSQL / Redis / SQLite 间零代码切换；未配置 Dapr 环境变量时回退至 `I3_SPEC_DATA_DIR` 本地文件目录。各部署环境应使用独立的可写数据目录或状态组件。
