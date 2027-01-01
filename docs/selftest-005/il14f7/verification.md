> **归档瘦身说明**：本目录中的历史二进制截图、原始日志与 JSON 抓包已从 Git 仓库瘦身清理，仅保留文字验收结论（原文件路径已改为纯代码文本标注；`docs/selftest-v32/` 中由 README 与 Skill 引用的核心素材完整保留）。

# IL14F7 工作项共享编号验证

Issue 同步、手工建单和验收修复按 `LEDGER_PREFIX` 共用一本编号账。编号通过单账本的 `AppendOp` 与游标条件分配，单元账本随后追加工作项。编号起点包括已登记、已作废和当前目标单元的旧编号。历史事实照常重放，已编号的工作项不用改号。

## 并发与恢复

```sh
go test -race ./internal/bff -run '^(TestIL14F7IssueSyncIDs|TestIssueSync.*|TestItemNumber.*)$' -count=25
```

25 轮通过。用例覆盖双 BFF 同一来源并发、跨单元并发、手工建单与验收修复竞争、仓库换绑后两仓库的同号 Issue、来源读失败，以及预留编号后单元写入失败再重试。手工与修复保持 `US-99` 上限，同步可继续使用 `US-100`。现存作废单元的编号仍参与分配。

用两个 Dapr 1.19.0 sidecar 连接同一个隔离 Redis，分别接两份真实 BFF Handler 和 Store。五轮均用独立账本前缀，每轮并发发起 18 个请求，核对到 16 条唯一 `item.created`。每轮四个 Issue 同步请求中，两次创建，两次返回既有编号。 最后一轮回执与事实（`multi-bff.json`）

## 读写兼容与升级

升级同一账本的所有实例时，先停用旧实例的三个建单入口并等在途写入完成，再启动接管写入的新版实例。旧版读请求可以继续重放原来的单元事实。旧版写请求绕开预留账，混合版本同时建单时可能取到同一个号。保留 Redis 和账本前缀，恢复旧版写入前须先核实待恢复的编号预留。

同步通过单元和仓库来源定位原来的预留。手工建单和验收修复可在重试时发送相同 `Idempotency-Key` 和请求体，跨实例取回同一个编号与回执。未发送键的请求沿用每次独立建单的行为。请求在预留后永久中断时，预留编号保留，编号序列可以留空。

## 本地回归

2026-12-08 基于 Gitee main `4eccae2` 复验。`go vet ./...`、`go test ./... -count=1`、`npm --prefix web ci`、`npm --prefix web run build` 通过。仓库专项、仓库读取权限和五套常规 Playwright 用例分别使用新的 Compose、Redis 和账本。BFF 使用独立端口，浏览器每套启动新会话，`/api/health` 确认 Pub/Sub 接线。

| 用例 | 通过 |
| --- | ---: |
| `acceptance_repo_issue.cjs` | 43/43 |
| `acceptance_repo_baseline_permission.cjs` | 4/4 |
| `acceptance_v32.cjs` | 78/78 |
| `acceptance_exec.cjs` | 41/41 |
| `acceptance_flow.cjs` | 41/41 |
| `acceptance_full.cjs` | 22/22 |
| `acceptance_v26.cjs` | 80/80 |

仓库专项验证了页面上的同步回执与账本中的 Issue 创建、关闭和重试记录。 仓库需求池截图（`repo-sync.png`） · 同轮回执与事实（`repo-sync.json`）
