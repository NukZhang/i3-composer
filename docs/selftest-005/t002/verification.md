> **归档瘦身说明**：本目录中的历史二进制截图、原始日志与 JSON 抓包已从 Git 仓库瘦身清理，仅保留文字验收结论（原文件路径已改为纯代码文本标注；`docs/selftest-v32/` 中由 README 与 Skill 引用的核心素材完整保留）。

# 005 T002 本地验收

用本地 HTTP 测试服务器检查 GitHub 和 GitLab 鉴权、请求体、原文字节、`X-Next-Page`、HTTP 404 原文及原有 JSON 行为。恰好 1 MiB 可读取，超限和读取中断返回错误。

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

v32 实际用例标识 `162988`，工作项所属单元 `v32x162988`，SIT 批次 `REL-20261207-01`。

（历史截图已清理：`./v32-release.png` — v32 发布编排回归截图）

回归结束后清理隔离应用、容器网络和测试卷，复核本机 8080 的健康检查及 Pub/Sub。
