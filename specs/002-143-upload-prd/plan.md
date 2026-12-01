# Implementation Plan: 手动上传 PRD（US-005，#143）

**Branch**: `feat/143-upload-prd` | **Spec**: [spec.md](./spec.md) | **Tasks**: [tasks.md](./tasks.md)

## 设计取舍

1. **不新增事实类型**：上传和「保存草稿」是同一种结果——一个 PRD 版本。复用 `artifact.drafted`，只加一个可选字段 `file`（文件名）。投影、Story 拆解、交付链路都不用改。
2. **来源靠 `source` 区分**：手写是「手动录入」，上传写「手动上传」，版本线直接显示。
3. **权限复用既有映射**：`actFor(artifact)` 决定 PRD→BA、AD→PA、AT/Backlog→BA，并复用 `requireExplicitReviewUnit` 强制恰好一个 `?pbc=`。拒绝路径不落事实，与宪法「权限来自服务端会话」一致。
4. **校验在落账前**：扩展名 → 空 / 全空白 → UTF-8 与控制字符 → `http.DetectContentType`（拦改扩展名的图片/HTML）。每条都给具体原因，不给笼统 400。
5. **前端阅读态是纯视图状态**：点旧版本只发一次 `GET ...&v=`，不改任何事实；「回到最新」回投影里的最新版，编辑器内容不动。阅读态禁用保存草稿，避免误覆盖。

## 落点

| 层 | 文件 | 改动 |
|---|---|---|
| 事实 | `internal/domain/artifact.go` | `Version.File`（`json:"file,omitempty"`） |
| 后端 | `internal/bff/artifact_upload.go`（新） | `uploadArtifact` / `artifactVersions`，1 MiB 上限、BOM/CRLF/控制字符/内容类型校验 |
| 路由 | `internal/bff/server.go` | 注册 `POST /api/artifacts/upload`、`GET /api/artifacts/versions` |
| 测试 | `internal/bff/artifact_upload_test.go`（新） | 归属、拒绝表、BOM/控制字符、与保存草稿同一事实、版本读取 |
| 前端 | `web/src/api.js` | `uploadArtifact`、`artifactVersions` |
| 前端 | `web/src/views/PlanView.vue` | 上传按钮 + 隐藏 file input、版本行可点、阅读态、回到最新 |
| 样式 | `web/src/styles/app.css` | `.vline` 版本行 hover / 选中 |
| 验收 | `web/e2e/acceptance_artifact_upload.cjs`（新） | 15 项浏览器验收 |

## 约束

- 上传接口只写 `artifact.drafted`，不碰代码、测试、构建相关事实。
- 错误码沿用 `wrap`：400 / 403 / 404 / 413 / 503。
- 前端不自行判断权限，403 由服务端给出。
