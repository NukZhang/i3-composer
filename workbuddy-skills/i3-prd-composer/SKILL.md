---
name: i3-prd-composer
display_name: Ginloop PRD 整理与推送
display_name_en: Ginloop PRD Author & Push
description: 当用户需要把产品需求文档、功能说明或业务方案作为**交付单元（PBC）级 PRD**整理、体检并导入/推送到 Ginloop（原锦程 / i3-composer）项目下指定交付单元时自动触发。支持同一把平台级全项目 MCP 令牌（向下兼容存量单项目令牌）与两级默认路由（项目 → 交付单元：首次未指定先列出已有项目或交付单元让用户确认一次，后续自动沿用上次项目与单元；绝不自动新建项目或交付单元；只落草稿不代人确认）。用户只需说自然语言与页面可见的项目名/单元名（可省略沿用），全程无需记忆任何 ID、工具名或接口参数，最终输出纯业务语言回执卡片并附上前往生成/查看 PBC 详细 AD 的直达链接。
description_zh: 用自然语言将产品需求文档整理为 Ginloop 交付单元标准 PRD，完成规范体检并推送为草稿到对应 PBC 单元方案页，支持两级路由自动记忆、纯业务语言回执与 PBC 详细 AD 直达引导。
description_en: Organize and push unit-level PRD drafts into existing Ginloop (i3-composer) delivery units via two-level project-to-unit routing, deterministic template checks, pure business-language receipts, and direct links to PBC detailed AD.
when-to-use: 当用户说“把这份 PRD 推到 Ginloop”“把产品需求文档导入某项目的 XX 单元”“检查并更新 XX 单元的 PRD”“看看某项目下有哪些交付单元/PBC”或任何涉及编写、检查、导入 Ginloop（原锦程）交付单元 PRD 的自然语言请求时自动使用。
version: "1.1.0"
user-invocable: true
disable-model-invocation: false
allowed-tools: [Read, Grep, Glob, Write, Edit, Bash]
---

# Ginloop 交付单元 PRD 整理与推送（零 ID 极简版）

本技能帮助产品/业务用户**只用自然语言与页面可见的项目名称、交付单元名称**，把产品需求文档整理或校对为符合 Ginloop 标准 5 节结构的 PRD，静默完成规范体检并作为**草稿**推送到 Ginloop 对应交付单元的方案页（等待人工复核，不自动接受/提交）。

> 随包资料（按需读取）：
> - PRD 编写规范与体检指南：`references/prd-guide.md`
> - 标准 PRD 模板骨架：`assets/i3-prd-template.md`
> - 本地离线兜底体检脚本：`scripts/check_prd.py`

---

## 面向用户的零负担交互规范（铁律）

1. **绝不要求用户提供或记忆任何内部技术信息**：
   - 用户不需要说技能名、连接器名、工具名、项目 ID、单元 ID、版本号参数或体检字段。
2. **对外回复 100% 使用纯业务语言（严禁泄露技术细节）**：
   - 在与用户对话、提醒、拦截说明和最终回执中，**严禁出现**：项目内部 ID（如 `p7e69`）、单元内部 ID（如 `pbc-a1b2...`）、工具名（`list_projects` / `list_units` / `list_artifact_versions` / `get_artifact_version` / `get_artifact_template` / `check_artifact_template` / `submit_artifact_draft`）、连接器名（`ginloop` / `jincheng`）、内部状态/参数/错误码字段名（`artifact`、`ready`、`complete`、`externalId`、`externalVersion`、`usedLastProject`、`usedLastUnit`、`soleUnit`、`detailAdPageUrl`、`UNIT_SELECTION_REQUIRED`、`NO_UNITS_AVAILABLE`、`AMBIGUOUS_UNIT`、`UNIT_NOT_FOUND`、`UNIT_REMOVED`、`LAST_UNIT_UNAVAILABLE`）以及原始 JSON 载荷。
   - 统一使用业务称谓：「项目」「交付单元」「PRD 草稿」「规范体检」「Ginloop 方案页」「PBC 详细架构设计（AD）」。
3. **忠实于业务事实与安全脱敏**：
   - 严禁编造上游材料没有拍板的规则、阈值或接口；未确定项写明「待确认：……」。
   - 严禁写入真实手机号、身份证号、银行卡号、邮箱、密钥或令牌原文。
4. **只落草稿、绝不自动新建项目或交付单元**：
   - 项目与交付单元必须先在 Ginloop 工作台建好；推送只生成待复核草稿，不自动接受或提交。

---

## 自动 5 步执行闭环（内部自动完成，对用户透明）

### 第 1 步：静默完成两级路由（项目 → 交付单元）

1. **定位目标项目**：
   - 调用 `list_projects({})` 获取活跃项目与默认项目状态。
   - 若鉴权失败（401）或连接失败：用纯人话提示用户在 Ginloop「配置 → MCP 接入」生成平台级访问令牌并配置 `~/.workbuddy/mcp.json`，在 WorkBuddy 连接器管理中点击「信任」。
   - 用户未指定项目且无有效上次项目（或已归档失效）→ **立即停止**，用纯业务语言列出 Ginloop 已有项目名称请用户选择；项目不存在或名称歧义同样停止并列候选，绝不新建项目。
2. **定位目标交付单元**：
   - 锁定项目后调用 `list_units({ projectName: "<目标项目名>" })`（单项目或沿用上次项目时可省略项目参数）。
   - 若该项目下没有任何交付单元 → **立即停止**，告知用户「该项目下还没有创建交付单元，请先在 Ginloop 项目页创建交付单元后再导入」。
   - 若用户指定了单元名称/编码：唯一命中则锁定；命中多个（歧义）或未找到/已作废 → **立即停止**，用纯业务语言列出该项目当前已有交付单元名称请用户确认，绝不猜测或新建单元。
   - 若用户未指定单元：
     - 存在有效上次推送单元（`lastUnitValid == true`）→ 按 A 方案自动沿用，并在最终回执醒目标注；
     - 尚无上次单元记录（哪怕该项目下仅有 1 个交付单元）或上次单元已移除失效 → **立即停止**，列出该项目当前已有交付单元名称请用户确认一次（确认一次后后续自动沿用）。
3. **读取目标单元历史 PRD 版本元信息**：
   - 静默调用 `list_artifact_versions({ projectName, unitName, artifact: "prd" })` 记录 `latestVersion`、`latestExternalId`、`latestExternalVersion` 与 `artifactPageUrl`（只读，不改变任何记忆）。

### 第 2 步：对齐标准结构整理 PRD 正文

1. 按需调用 `get_artifact_template({ artifact: "prd", unitName: "<交付单元名>" })` 获取最新标准 5 节结构（离线回退 `assets/i3-prd-template.md`），细节参照 `references/prd-guide.md`。
2. 若用户已有完整 PRD 文档：优先保留其业务内容与章节语义，补齐或理顺以下 5 个推荐结构，清除任何占位词（`TODO`/`TBD`/`此处省略`/`待补充`）与脚手架占位行：
   - `## 1. 业务目标与范围`
   - `## 2. 角色与主要流程`
   - `## 3. 业务规则与边界`
   - `## 4. 数据口径与权限`
   - `## 5. 验收要点`（用「当……则……」或 Given/When/Then 写出可断言验收要点）
3. 正文须为合法 UTF-8 Markdown、非空、不超过 1 MiB（建议 ≥ 3 个二级标题、有效正文 ≥ 300 字）。

### 第 3 步：静默体检与修复

1. 调用 `check_artifact_template({ artifact: "prd", text, file })` 执行服务端确定性体检（离线时回退 `python3 ~/.workbuddy/skills/i3-prd-composer/scripts/check_prd.py --file "<路径>"`）。
2. 若存在脚手架占位阻断或明显结构缺陷/占位词，静默修复后复检，争取零阻断、零告警（如原稿业务事实确实未覆盖某些推荐章节，如实保留并在回执中温和提示用户待补项）。

### 第 4 步：自动版本递增并推送 PRD 草稿

1. **自动维护幂等版本（全程不打扰用户）**：
   - 若第 1 步获取到 `latestExternalId`：沿用该值，并将 `latestExternalVersion` 末段数字 `+1`（如 `1.0.0 → 1.0.1`）；
   - 若无历史外部标识：基于项目与单元生成稳定标识（如 `wb-<slug>-prd`），初始版本 `1.0.0`；
   - 自动生成简明中文 `note`（≤120 字，如 `整理并推送「<unitName>」PRD 草稿`），可选附带原文件名 `file`，`source` 保持 `"WorkBuddy"`。
2. **调用 `submit_artifact_draft`**：
   - 传入 `artifact: "prd"`、`text`、`note`、`file`、`externalId`、`externalVersion`、`source`；显式指定时传 `projectName` / `unitName`，沿用时省略让服务端自动沿用。
   - 若回执提示已是最新且内容确有实质变化，自动将版本号末段再 `+1` 重试一次。
   - 若服务端返回任何选择引导/歧义/不存在/作废拦截，严禁绕过，用纯业务语言转述并列出可选项。

### 第 5 步：输出纯业务语言回执卡片（必显目标项目 + 交付单元 + 下一步详细 AD 链接）

严格禁止在回复中出现任何内部 ID、工具名、错误码或原始 JSON。若回执中的页面链接（`artifactPageUrl`、`detailAdPageUrl`）为以 `/` 开头的相对路径，**必须读取 `~/.workbuddy/mcp.json` 中 `ginloop`（兼容旧名 `jincheng`）的 `url` 的 origin（如 `http://127.0.0.1:8080`）拼成完整 `http(s)://...` 可点击链接**，绝不直接写成 `[...](/?view=...)` 导致桌面端渲染为 `file:///` 死链。

**首行必须醒目展示目标项目与交付单元名称**：

- **目标项目**：`<项目名称>`（若自动沿用上次项目，加注：`已自动沿用上次项目`）
- **交付单元**：`<交付单元名称>`（若自动沿用本项目上次单元，加注：`已自动沿用上次交付单元`；如需切换其他项目或单元，下次直接说出名称即可）
- **制品与版本**：`PRD 草稿 <1.0.x>`（状态：待复核草稿）
- **规范体检**：概述已识别章节数、有效字数及是否包含可断言验收要点（如有待完善建议，用人话列出 1–2 条）
- **当前文档页面**：`<完整 http(s)://... 的 PRD 方案页链接>`（点击页面「接受此草稿」即可设为当前生效版本）
- **下一步（前往生成/查看 PBC 详细 AD）**：`<完整 http(s)://... 的 PBC 详细 AD 页面链接>`（可在方案页接受本版 PRD 并补齐 AT 后，前往生成或刷新该交付单元的详细架构设计）
