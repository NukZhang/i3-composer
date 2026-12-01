# Feature Specification: 手动上传 PRD（US-005）

**Feature Branch**: `feat/143-upload-prd`

**Issue**: #143

**Created**: 2026-12-01

**Status**: Implemented

**Input**: 原型的 Story US-005 —「在 PBC 下手动上传 PRD，以便提供 Story 拆解所需的功能、规则和范围」。

## User Scenarios & Testing *(mandatory)*

### User Story 1 - 上传 .md 生成 PRD 版本 (Priority: P1)

业务分析师（BA）在 PBC 的方案页 PRD 页签点「上传 .md」，选一个本地 markdown 文件；账本多出一条 `artifact.drafted`，版本号自增，来源写「手动上传」，带上传人、时间、文件名。

**Why this priority**: PRD 版本是 Story 拆解和后续交付的输入，手工上传是最直接的口子。

**Independent Test**: BA 会话 `POST /api/artifacts/upload?pbc=<id>&artifact=prd`（multipart 字段 `file`）→ 201，返回 `v`/`source=手动上传`/`file`/`by`/`at`；`artifact.drafted` 恰好 +1。

**Acceptance Scenarios**:

1. **Given** 已选 PBC，**When** 上传 `.md`，**Then** 生成带项目/PBC 归属、上传人、时间、来源「手动上传」的 PRD 版本。
2. **Given** 上传成功，**When** 打开版本列表，**Then** 新版本带 `file`、`source`、`by`、`at`，未请求 `?v=` 时不返回正文。
3. **Given** 上传成功后继续在编辑器改稿「保存草稿」，**Then** 在已上传版本之后生成又一版。

### User Story 2 - 版本列表可读可编 (Priority: P1)

在版本线里点任意旧版本，正文切换到该版本的只读阅读态（带版本号、来源、文件名）；点「回到最新」恢复编辑器。

**Why this priority**: 原型的验收要求「点击任意版本展示该版本内容，并支持编辑/阅读状态」。

**Independent Test**: 上传一版 → 保存草稿一版 → 点上传那版的版本行 → 编辑器消失、显示「阅读 <v>」+ 元信息 + 正文；点「回到最新」→ 编辑器回来。

**Acceptance Scenarios**:

1. **Given** 多个版本，**When** 点旧版本，**Then** 只读展示该版正文与 `by`/`at`/`source`/`file`。
2. **Given** 处于阅读态，**When** 点「回到最新」，**Then** 回到最新版本的编辑态。
3. **Given** 处于阅读态，**Then** 保存草稿按钮不可用，不会误覆盖。

### User Story 3 - 拒绝要有名字 (Priority: P2)

不是 `.md`、空文件、只有空白、改了扩展名的图片/HTML、超出 1 MiB、含控制字符，都要拒绝并说清原因；没有权限的角色被拒且**不写账本**。

**Independent Test**: 表驱动逐条上传非法文件，断言 4xx/403 与错误文案，且该 PBC 的 `artifact.drafted` 数量不变。

**Acceptance Scenarios**:

1. **Given** 上传 `.docx`，**Then** 400「PRD 只接受 .md 文件，收到的是 "x.docx"」。
2. **Given** DA 上传 PRD，**Then** 403；**Given** BA 上传 AD，**Then** 403，均无新事实。
3. **Given** 未带 `?pbc=` 或单元未登记，**Then** 400 / 404 并点名。

## Requirements *(mandatory)*

- **FR-001**: `POST /api/artifacts/upload?pbc=<id>&artifact=prd|ad|at|backlog[&proj=]`，multipart 字段 `file`，上限 1 MiB。
- **FR-002**: 只接受 `.md`/`.markdown`；去 BOM、CRLF→LF；拒绝控制字符与二进制/HTML 冒充 markdown。
- **FR-003**: 落一条 `artifact.drafted`（不新增事实类型），`source="手动上传"`，`file` 为原文件名；`by` 取会话角色，`at` 由账本时间戳。
- **FR-004**: 版本号在现有投影上自增。
- **FR-005**: `GET /api/artifacts/versions?pbc=&artifact=[&v=]` 返回版本列表；`?v=` 返回该版 `md`，不存在则 404 并点名版本。
- **FR-006**: 权限沿用现有映射：PRD→BA、AD→PA、AT/Backlog→BA；拒绝时返回 403 且不写事实。
- **FR-007**: 前端 PRD 页签提供「上传 .md」入口（backlog 不提供）、版本行可点、阅读态可回到最新。

### Scope / Non-goals

- 本仓库不集成 docmost：验收里的「docmost 编辑器」以现有 markdown 编辑器 + 版本阅读态承接，正文与版本仍在账本里。
- 上传 AD / AT 的后端口径已就绪（同一个接口），对应 issue #144、#145 只在各自页面接入。
