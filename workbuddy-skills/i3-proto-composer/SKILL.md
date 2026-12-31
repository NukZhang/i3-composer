---
name: i3-proto-composer
display_name: Ginloop 原型校验与推送
display_name_en: Ginloop Prototype Validator & Pusher
description: 当用户需要把本地 HTML 交互原型（或 PNG/JPEG/PDF 原型原件）校验并导入/交付到 Ginloop（原锦程 / i3-composer）已有项目的指定交付单元（PBC）时自动触发。自动执行本地离线体检（校验文件完整性、体积上限、HTML 结构与本地相对静态资源引用提醒）、查重核验，并通过平台级 MCP 令牌与两级默认路由（项目 → 交付单元）上传并默认生成交付原型版本，确保原型页立即渲染展示且被 PBC 详细 AD 的原型语义提取即时识别。严禁自动新建项目或单元，全程纯业务语言交互并输出含完整可点击 http(s):// 原型页与 PBC 详细 AD 链接的回执卡片。
description_zh: 离线校验本地 HTML/图片/PDF 原型并上传交付到 Ginloop 指定项目的指定 PBC 交付单元，确保原型页即时交互预览与详细 AD 原型语义提取自动识别，返回完整可点击链接回执。
description_en: Validate and push local HTML/PNG/JPEG/PDF prototypes into existing Ginloop (i3-composer) PBC delivery units with offline structural checks, relative-asset warnings, two-level routing, and full clickable links to PrototypeView and PBC Detailed AD.
when-to-use: 当用户说“把这个 HTML 原型推到 Ginloop”“上传原型到某项目的 XX 单元”“检查并导入原型页面”“看看某单元已有哪些原型”或任何涉及校验、上传、交付本地原型文件到 Ginloop（原锦程）交付单元的请求时自动使用。
version: "1.0.1"
user-invocable: true
disable-model-invocation: false
allowed-tools: [Read, Grep, Glob, Write, Edit, Bash]
---

# Ginloop 交付单元原型校验与推送（零 ID 极简版）

本技能帮助产品、交互与业务同学**只用自然语言与页面可见的项目名、交付单元名**，将本地 HTML 交互原型（及 PNG/JPEG/PDF 原型原件）完成离线校验后上传并交付到 Ginloop 对应 PBC 交付单元，确保原型页可直接交互预览，同时立即被 PBC 详细架构设计（AD）的原型界面语义提取与变更检测识别。

> 随包离线预检脚本：`scripts/check_proto.py`

---

## 面向用户的零负担交互规范（铁律）

1. **绝不要求用户提供或记忆任何内部技术信息**：用户只需给出本地原型文件路径（或目录）以及项目名/交付单元名（已推送过时可省略沿用）。
2. **对外回复 100% 使用纯业务语言（严禁泄露技术细节）**：
   - 严禁在回复、提醒和回执中出现：项目内部 ID、单元内部 ID、工具名（`list_projects` / `list_units` / `list_prototypes` / `submit_prototype`）、连接器名（`ginloop` / `jincheng`）、内部字段或错误码（`deliver`、`contentBase64`、`idempotencyKey`、`protoPageUrl`、`detailAdPageUrl`、`UNIT_SELECTION_REQUIRED` 等）及原始 JSON 载荷。
   - 统一使用业务称谓：「项目」「交付单元」「交互原型」「交付原型版本」「原型查看页」「PBC 详细架构设计（AD）」。
3. **严禁自动新建项目或交付单元**：目标项目与交付单元必须先在 Ginloop 工作台建好；严禁修改用户本地源原型文件。
4. **必须输出完整可点击 `http(s)://...` 链接**：
   - 回执中的所有页面链接（原型查看页、PBC 详细 AD 页）若为以 `/` 开头的相对路径，**必须读取 `~/.workbuddy/mcp.json` 中 `ginloop`（兼容旧名 `jincheng`）的 `url` 的 origin（例如 `http://127.0.0.1:8080`）拼成完整 `http(s)://...` URL**，绝不输出相对路径 `/?view=...`。

---

## 自动 5 步执行闭环（内部自动完成，对用户透明）

### 第 1 步：静默完成两级路由（项目 → 交付单元）

1. **定位目标项目**：
   - 调用 `list_projects({})` 确认目标活跃项目；若鉴权失败（401），用纯人话提示用户在 Ginloop「配置 → MCP 接入」生成令牌并更新 `~/.workbuddy/mcp.json` 后点击「信任」。
   - 用户未指定项目且无有效上次项目、项目不存在、已归档或名称歧义 → **立即停止**，用纯业务语言列出 Ginloop 已有项目名称请用户选择，绝不新建项目。
2. **定位目标交付单元**：
   - 调用 `list_units({ projectName: "<目标项目名>" })` 获取该项目下已有活跃交付单元。
   - 若项目下无任何交付单元 → 停止并提示先在 Ginloop 项目页创建或拆解交付单元。
   - 若首次未指定单元（哪怕仅有 1 个单元）、上次记忆单元已移除、或名称歧义/未找到 → **立即停止**，用纯业务语言列出该项目已有交付单元名称请用户确认，绝不猜测或新建单元。
   - 若用户未指定单元且存在有效上次单元 → 自动沿用，并在最终回执中醒目标注。
3. **查重核验已有原型**：
   - 静默调用 `list_prototypes({ projectName, unitName })` 了解该单元已有原型文件与最新交付版本，避免误覆盖或重复导入（只读，不改变任何偏好）。

### 第 2 步：运行本地离线预检脚本

对每个待上传文件先执行离线体检：

```bash
python3 ~/.workbuddy/skills/i3-proto-composer/scripts/check_proto.py --file "<本地原型路径>"
```

检查要点：
- 文件存在、非空、安全文件名（禁止路径穿越）、扩展名受支持（`.html` / `.htm` / `.png` / `.jpg` / `.jpeg` / `.pdf`）；
- 单文件体积不超过 **5 MiB** 上限（超限时明确告知用户需压缩图片或拆分页面）；
- HTML 文件为合法 UTF-8、无 NUL 字节、具备基本 HTML 结构并自动提取页面标题；
- 若检测到本地相对静态资源引用（如 `<link href="assets/proto.css">`、`<script src="assets/proto.js">`）且 `existsLocally: true`：**不阻断上传**，并推荐立即调用离线脚本的只读内联模式将同目录相对 CSS/JS 打包到独立临时文件后再提交（**严禁覆盖或修改本地源原型文件**），以确保 Ginloop 原型页沙箱 iframe 完整呈现样式与交互且零 CSP 报错：
  ```bash
  python3 ~/.workbuddy/skills/i3-proto-composer/scripts/check_proto.py --file "<本地原型路径>" --inline-out "/tmp/i3-proto-bundled-$(basename '<本地原型路径>')"
  ```
  提交时仍使用原文件名作为 `fileName`（如 `p6-1.html`），并读取临时单文件正文传入 `html`，推送完成后顺手清理临时文件。

### 第 3 步：准备内容并调用 `submit_prototype`

1. **HTML 原型（`.html` / `.htm`）**：
   - 读取 UTF-8 正文传入 `html`（大文件可用 `contentBase64`），`fileName` 仅传纯文件名（不含目录路径），`title` 填提取的页面标题（或去后缀文件名），**保持 `deliver: true`（默认）**，确保同步生成交付原型版本（`1.0.x`）并被原型页渲染与详细 AD 原型语义提取即时识别。
   - 若用户明确说「仅暂存评审、先不交付版本」，再显式传 `deliver: false`。
2. **图片 / PDF 原型（`.png` / `.jpg` / `.jpeg` / `.pdf`）**：
   - 将文件字节转为 Base64 传入 `contentBase64`，`fileName` 仅传纯文件名。
3. **幂等与变更说明**：
   - 自动附带简洁中文 `summary`（如 `从本地导入「计量管理」交互原型`）；
   - 如重复上传同一文件且内容未变化，服务端会自动幂等命中不造脏重复，回执如实说明「已是最新，未重复写入」。

### 第 4 步：拼接完整可点击 URL

读取 `~/.workbuddy/mcp.json` 中 `mcpServers.ginloop.url`（兼容旧名 `mcpServers.jincheng.url`），提取其协议+主机+端口（origin，如 `http://127.0.0.1:8080`）：
- 若回执中的 `protoPageUrl` 以 `/` 开头，拼为 `<origin><protoPageUrl>`；
- 若回执中的 `detailAdPageUrl` 以 `/` 开头，拼为 `<origin><detailAdPageUrl>`。

### 第 5 步：输出纯业务语言回执卡片（必填项齐全）

**首行必须醒目展示目标项目与交付单元名称**，并包含以下全部字段：

- **目标项目**：`<项目名称>`（若自动沿用，加注：`已自动沿用上次项目`）
- **交付单元**：`<交付单元名称>`（若自动沿用，加注：`已自动沿用上次交付单元`）
- **原型文件**：`<fileName>`（标题：`<title>`）
- **交付状态与版本**：`交付原型草稿 <1.0.x>`（或 `评审原件已导入`；若幂等命中则标注 `已是最新，未重复写入`）
- **预检提示**：概述页面结构（如检测到本地相对静态资源引用，温和附注 1 句说明，不阻断）
- **原型查看直达链接**：`<完整 http(s)://... 的原型查看页链接>`（打开即可交互预览原型与框选批注）
- **下一步（前往生成/查看 PBC 详细 AD）**：`<完整 http(s)://... 的 PBC 详细 AD 页面链接>`（详细 AD 已自动识别本原型并提取界面字段与操作作为参考）
