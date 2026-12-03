# 规格服务

使用 Go 1.22 或更新版本。在模块根目录运行：

```sh
go test ./...
go build -o service ./cmd/service
I3_SPEC_DATA_DIR=./data ADDR=127.0.0.1:8080 ./service
```

`cmd/service` 组装应用。领域模型和存储接口在 `internal/domain`，HTTP 与文件适配器分别在 `internal/httpapi` 和 `internal/filestore`。

各部署环境应使用独立的可写数据目录。重启时使用同一个目录即可读取原有记录。每个数据目录由单个服务进程写入。
