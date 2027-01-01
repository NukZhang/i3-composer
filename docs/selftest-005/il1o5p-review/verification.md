> **归档瘦身说明**：本目录中的历史二进制截图、原始日志与 JSON 抓包已从 Git 仓库瘦身清理，仅保留文字验收结论（原文件路径已改为纯代码文本标注；`docs/selftest-v32/` 中由 README 与 Skill 引用的核心素材完整保留）。

# IL1O5P Gitee 只读接入技术复审自测

本页保留上一轮证据。当前修订见 [凭据修订与浏览器验收](rotation-and-binding.md)。本轮历史基线为 Gitee main `ed5c03f0fe039e191f8124b3fd3ad640716f1af1`，包含 !74。归档前受测 Git 树为 `62d388fd4851549b7c4a25c125217d5559103147`。

## 凭据轮换和仓库证据

- 在合成 Dapr 状态存储中暂停轮换、先写入吊销，恢复轮换后确认原凭据仍为已吊销。旧账本里迟到的轮换也无法改变吊销状态。
- 模拟密文写入后账本失败。两次凭据掩码相同，连接检查仍能识别修订不一致，发往平台的请求保持为零。用相同凭据 ID 重试轮换后连接检查恢复。此前未记录修订的 Gitee 凭据仍可读取。GitHub 和 GitLab 的连接检查保留各自现有的认证头。
- 用合成 HTTP 验证 Gitee 分支列表为空时还需标签和提交列表的空态证据。有其他引用、列表缺失或响应不足时判不了。有固定提交的完整空树可以确认零文件，缺树、缺完整性标记或截断的空树均判不了。现状刷新缺证据时保留已记录的依据提交。

## 严格发布门禁

各场景从独立合成账本调用 `POST /api/projects/{id}/orch/release`。四个场景均返回 HTTP 400，响应为 `git-review`、`unknown: true` 和 `ok: false`。生产场景还用 Playwright 从发布编排页触发同一入口，检查「Git 评审判不了」提示和空批次历史。

| 环境 | 门禁模式 | 发布事实 | 外部平台请求 |
| --- | --- | ---: | ---: |
| 生产 | 强制 Git 评审 | 0 | 0 |
| 预发 | 强制 Git 评审 | 0 | 0 |
| SIT | 开启严格测试发布 | 0 | 0 |
| UAT | 开启严格测试发布 | 0 | 0 |

四个场景均保留夹具的 `tag.created`。截图与事实来自同次专项，项目、提交和 digest 均为合成值。生产发布被拦截（`gitee-production-blocked.png`） · 接口回执和事实摘录（`release-gate-facts.json`）

## 工程验证与浏览器回归

`go vet ./...`、`go test ./... -count=1`、凭据及 Gitee 相关 Go 测试的竞态检查、`npm --prefix web ci` 和 `npm --prefix web run build` 均通过。

五套 Playwright 回归在同一轮干净演示账本按下列顺序执行。GitLab 仓库专项另起干净账本，通过本地 HTTP 夹具核对现状读取、Issue 同步和评审流转。

| 套件 | 结果 | 退出码 |
| --- | ---: | ---: |
| `acceptance_v32.cjs` | 78/78 | 0 |
| `acceptance_exec.cjs` | 41/41 | 0 |
| `acceptance_flow.cjs` | 43/43 | 0 |
| `acceptance_full.cjs` | 22/22 | 0 |
| `acceptance_v26.cjs` | 80/80 | 0 |
| `acceptance_repo_issue.cjs` | 69/69 | 0 |
| `TestGiteeReleaseGateAtOriginalEndpoint`（含生产页面） | 4/4 | 0 |

验收结束后回查本轮隔离环境的容器、网络、卷和本地监听，均已回收。

## Gitee 接入边界

首批能力为 Gitee.com 公开仓库的匿名静态读取，以及用密文存储的凭据做固定官方 HTTPS 端点的连接检查。现状读取锁定提交，仓库代码保持静态。私有仓库、Issue 同步、交付提交和 PR 能力留待后续。此次复审的请求均使用合成夹具，无真实令牌参与。
