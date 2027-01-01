> **归档瘦身说明**：本目录中的历史二进制截图、原始日志与 JSON 抓包已从 Git 仓库瘦身清理，仅保留文字验收结论（原文件路径已改为纯代码文本标注；`docs/selftest-v32/` 中由 README 与 Skill 引用的核心素材完整保留）。

# IL14F9 正文缺失标记验证

Gitee `main` 核对到 `bc515a47a80215821c69fe4b9f5894688434d1d4`。本地修复以 IL14F7 `9902d9c034104b40a54f28666d5fa2d37463caab` 为父提交，其父为 !29 的 `35f38c4d89946b6a6482d7a69de9fccefaa773ac`。两个依赖进入 main 后，将本次修复提交移植到最新 main，重新验收后开独立 PR。 [IL14F9](https://gitee.com/tombegin/i3-composer/issues/IL14F9) · [!29](https://gitee.com/tombegin/i3-composer/pulls/29)

## 专项验收

两份修复版 BFF 和一份 `9902d9c` 旧版 BFF 各连对应端口的 Dapr 1.19.0 sidecar，共用本轮独立 Redis 和账本前缀 `i3-il14f9-u65kij-confirm`。三份 `/api/health` 均确认 `pubsub.ok=true`。旧版通过同步接口写入真实的历史格式事实。假 GitLab 等两份修复版同时请求同一页再返回，收到的调用全为 GET。

| 场景 | 实测 |
| --- | --- |
| 两份修复版并发导入 | 一份回执创建 3 条，另一份回执 3 条 `unchanged`，两份匹配相同编号和来源 |
| #11 空字符串、#12 ASCII 和全角空白、#13 非空两行 | #11 和 #12 的回执、持久事实、需求池及详情都显示「正文缺失」，#13 可打开原始链接读取两行原文 |
| 同 revision 补齐 #11 正文、清空 #13 正文 | 原工作项分别清除和显示提示，只追加 2 条 `item.source`，保留三个创建事实 |
| #14、#15 由旧版同步 | 旧事实省略 `reason`，新版读取页面时显示来源链接，正文状态未知 |
| 两份修复版并发重读 #14、#15 | 同 revision 只追加两条来源事实，分别确认「正文缺失」和显式空字符串。两份回执使用相同工作项编号和原链接 |
| 再并发读取 5 条来源 | 两份回执均为 `unchanged=5`，账本 head 序号与哈希保持一致 |

Playwright 专项 **143/143**。同步回执保留未截断标题，工作项沿用 80 字上限。持久来源保留提供方、仓库、Issue 编号、原始标题、链接和 revision。需求池与详情投影使用相同的来源摘要。 需求池截图（`initial-pool.png`） · 旧工作项重读后的详情（`upgraded-item-14.png`） · 同轮回执、账本与页面数据（`issue-body-evidence.json`）

## 工程闸与常规回归

`gofmt -l .`、`git diff --check`、`go vet ./...`、`go test ./... -count=1`、Go 构建、`npm --prefix web ci` 与 `npm --prefix web run build` 通过。来源、编号和重放的选定 Go 用例在 `-race -count=3` 下通过。Vite 报告部分 chunk 超过 500 kB。

五套 Playwright 用例按仓库顺序运行，演示账本与专项验收隔离。

| 套件 | 通过 |
| --- | ---: |
| `acceptance_v32.cjs` | 77/78 |
| `acceptance_exec.cjs` | 41/41 |
| `acceptance_flow.cjs` | 41/41 |
| `acceptance_full.cjs` | 22/22 |
| `acceptance_v26.cjs` | 80/80 |

v32 的唯一失败是发布页同源核对链接计数为 0，与 IL14F7 基线记录一致。另起干净演示账本，用 IL14FE `942b94b` 的 v32 脚本单独复验，同一应用通过 78/78，链接返回 HTTP 200。 [IL14F7 基线](../il14f7/verification.md) · [IL14FE](https://gitee.com/tombegin/i3-composer/issues/IL14FE)

## 复验入口

启动三份本机 BFF，分别连接同一个隔离 Redis 上的 Dapr sidecar。三份实例共用独立账本前缀、会话密钥及仓库凭据密钥。`BASE` 和 `PEER_BASE` 使用修复版，`LEGACY_BASE` 使用 `9902d9c`。`DAPR_HTTP_ENDPOINT` 指向 `BASE` 对应的 sidecar，用于比对持久事实的哈希链。沿用仓库验收的 Playwright 安装方式，按本机情况填写 `CHROMIUM_PATH`。

```sh
BASE=http://127.0.0.1:19930 PEER_BASE=http://127.0.0.1:19933 LEGACY_BASE=http://127.0.0.1:19936 \
DAPR_HTTP_ENDPOINT=http://127.0.0.1:19931 LEDGER_PREFIX=i3-il14f9-u65kij-confirm \
SHOTS=/tmp/i3-il14f9-shots node web/e2e/acceptance_issue_body.cjs
```
