> **归档瘦身说明**：本目录中的历史二进制截图、原始日志与 JSON 抓包已从 Git 仓库瘦身清理，仅保留文字验收结论（原文件路径已改为纯代码文本标注；`docs/selftest-v32/` 中由 README 与 Skill 引用的核心素材完整保留）。

# 005 T001 本地验收

新增五条事实类型各与工单值匹配。原有常量值保持兼容，所有事实值唯一。另运行 `go test ./internal/store -count=1 -v`，覆盖账本读写、重放与并发回归。

## 工程检查

`gofmt -l .` 无输出，`go vet ./...`、`go test ./... -count=1`、`npm --prefix web ci` 和 `npm --prefix web run build` 均通过。

## Playwright 回归

从独立 Compose 项目启动 Dapr、Redis 和应用，使用预装工具链的独立测试沙箱。确认 Pub/Sub 可用后，在全新演示账本上按下列顺序运行。

| 用例 | 通过 |
| --- | ---: |
| `acceptance_v32.cjs` | 78/78 |
| `acceptance_exec.cjs` | 41/41 |
| `acceptance_flow.cjs` | 41/41 |
| `acceptance_full.cjs` | 22/22 |
| `acceptance_v26.cjs` | 80/80 |

v32 实际用例标识 `008089`，工作项所属单元 `v32x008089`，SIT 批次 `REL-20261207-01`。

（历史截图已清理：`./v32-release.png` — v32 发布编排回归截图）

回归结束后清理隔离应用、容器网络和测试卷，复核本机 8080 的健康检查及 Pub/Sub。

更新另一轮启动探针等待时间时，共用的临时外层脚本在五套用例退出后报错。已逐一复核五个用例退出码均为 0、各套断言摘要全绿，并确认该轮的容器、网络和数据卷均已移除。
