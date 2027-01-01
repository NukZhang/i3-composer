# Tasks: 手动上传 PRD（US-005，#143）

**Input**: [spec.md](./spec.md) / [plan.md](./plan.md)
**Status**: 全部完成

## Phase 1: 事实与后端

- [x] T001 `internal/domain/artifact.go`：`Version` 增加 `File`（只增不改，旧事实照读）
- [x] T002 `internal/bff/artifact_upload.go`：`uploadArtifact` — 恰好一个 `?pbc=`、注册校验、1 MiB 上限、`.md`/`.markdown` 限定、BOM 剥离、CRLF→LF、控制字符拒绝、`DetectContentType` 校验
- [x] T003 `internal/bff/artifact_upload.go`：落 `artifact.drafted`，`source=手动上传`、`file`、`by=会话角色`
- [x] T004 `internal/bff/artifact_upload.go`：`artifactVersions` — 列表（无正文）与 `?v=` 单版正文，未知版本 404 点名
- [x] T005 `internal/bff/server.go`：注册两条路由
- [x] T006 `internal/bff/artifact_upload_test.go`：归属与版本号、保存草稿续版本、拒绝表（非 md / 空 / 空白 / 图片 / HTML / proto / 缺 pbc / 未登记单元 / DA 传 PRD / BA 传 AD）、BOM 与控制字符、同一事实类型、版本读取

## Phase 2: 前端

- [x] T007 `web/src/api.js`：`uploadArtifact`（FormData）、`artifactVersions`
- [x] T008 `web/src/views/PlanView.vue`：隐藏 file input + 「上传 .md」按钮（backlog 不提供），成功后 toast 并刷新
- [x] T009 `web/src/views/PlanView.vue`：版本行整行可点；旧版本进入阅读态（`阅读 <v>` 标签 + by/at/来源/文件名）；「回到最新」恢复编辑
- [x] T010 `web/src/views/PlanView.vue`：阅读态禁用「保存草稿」；切换制品 / 项目时复位到最新
- [x] T011 `web/src/styles/app.css`：`.vline` hover / 选中

## Phase 3: 验收

- [x] T012 `web/e2e/acceptance_artifact_upload.cjs`：15 项浏览器验收（账本 +1、来源、归属与文件名、草稿态、列表口径、保存草稿续版本、点版本阅读、无编辑器、元信息、回到最新、DA 被拒不改账本、直连 403、`.docx` 拒绝并提示、页面无脚本错误）
- [x] T013 回归 `acceptance_plan.cjs` 12/12（PRD/AD/AT 页签布局未受影响）
- [x] T014 历史自测留档（原 `docs/selftest-143/` 自测报告 + 日志 + 截图，已随仓库历史产物清理归档）
