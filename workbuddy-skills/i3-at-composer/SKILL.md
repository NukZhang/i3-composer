---
name: i3-at-composer
display_name: Ginloop AT 验收标准整理与推送
display_name_en: Ginloop AT Author & Push
description: 当用户需要把验收标准、测试用例表、Given/When/Then 场景或验收清单作为**交付单元（PBC）级 AT**整理、体检并导入/推送到 Ginloop（原锦程 / i3-composer）项目下指定交付单元时自动触发。自动规避 Ginloop 验收台解析器的三大全量拒收陷阱（重复编号、缺失 Given/When/Then、孤立 AT- 行阻断 Markdown 表格回落），通过确定性体检至零阻断并识别出全部可验证验收用例后推送为草稿。支持同一把平台级全项目 MCP 令牌与两级默认路由（项目 → 交付单元），全程纯业务语言交互并附上前往生成/查看 PBC 详细 AD 的直达链接。
description_zh: 用自然语言将验收标准或测试用例整理为可被 Ginloop 验收台 100% 识别的单元级 AT，自动规避解析陷阱、完成零阻断体检并推送草稿到对应交付单元方案页，同时提供 PBC 详细 AD 直达入口。
description_en: Organize and push unit-level AT (Acceptance Test) drafts into existing Ginloop (i3-composer) delivery units, preventing ChecksFromAT parser traps, verifying zero blocking issues, reporting pure business-language receipts, and linking directly to PBC detailed AD.
when-to-use: 当用户说“把验收用例推到 Ginloop”“把这份 AT 导入某项目的 XX 单元”“把测试用例表整理成 Ginloop AT”“检查这份 AT 能不能被 Ginloop 验收台识别”或任何涉及编写、检查、导入 Ginloop（原锦程）交付单元 AT 的自然语言请求时自动使用。
version: "1.1.0"
user-invocable: true
disable-model-invocation: false
allowed-tools: [Read, Grep, Glob, Write, Edit, Bash]
---

# Ginloop 交付单元 AT 验收标准整理与推送（零 ID 极简版）

本技能让业务/测试/产品用户**只用自然语言与页面可见的项目名称、交付单元名称**，把验收标准或测试用例整理为可被 Ginloop 验收台与流水线 100% 解析的 AT，自动消除全部格式陷阱并作为**草稿**推送到 Ginloop 对应交付单元的方案页。

> 随包资料（按需读取）：
> - AT 解析器三大陷阱与修复速查：`references/at-parser-pitfalls.md`
> - 标准 AT 模板骨架：`assets/i3-at-template.md`
> - 本地离线兜底体检脚本：`scripts/check_at.py`

---

## 面向用户的零负担交互规范（铁律）

1. **绝不要求用户提供或记忆任何内部技术信息**：用户只需说出源材料、项目名称（可省略）和交付单元名称（可省略）。
2. **对外回复 100% 使用纯业务语言（严禁泄露技术细节）**：
   - 在对话、提醒、拦截说明和最终回执中，**严禁出现**：项目 ID、单元 ID、工具名（`list_projects` / `list_units` / `list_artifact_versions` / `get_artifact_version` / `get_artifact_template` / `check_artifact_template` / `submit_artifact_draft`）、连接器名（`ginloop` / `jincheng`）、内部错误码或字段名（`AT_DUPLICATE_ID`、`AT_INCOMPLETE_GWT`、`AT_HEADER_TABLE_CONFLICT`、`AT_TABLE_INVALID`、`UNIT_SELECTION_REQUIRED`、`ready`、`complete`、`externalId`、`usedLastUnit`、`detailAdPageUrl` 等）及原始 JSON。
   - 统一使用业务称谓：「项目」「交付单元」「AT 验收标准草稿」「可验证验收用例」「格式体检」「Ginloop 方案页」「PBC 详细架构设计（AD）」。
3. **绝不伪造执行结论**：AT 正文只写设计口径（前提/操作/预期），严禁写「已通过」「测试全部 PASS」等运行态结论。
4. **只落草稿、绝不自动新建项目或交付单元**：推送只保存待复核草稿，不自动接受或提交。

---

## 自动 5 步执行闭环（内部自动完成，对用户透明）

### 第 1 步：静默完成两级路由（项目 → 交付单元）

1. 调用 `list_projects({})` 确定目标活跃项目（无有效上次项目、不存在或歧义时立即停止并列已有项目名称请用户选择，绝不自动建项目）。
2. 调用 `list_units({ projectName: "<目标项目名>" })` 确定目标活跃交付单元：
   - 0 个单元 → 提示先在 Ginloop 项目页创建交付单元；
   - 首次未指定单元（哪怕仅有 1 个单元）或上次记忆单元已移除 → 列出该项目已有交付单元名称请用户确认一次；
   - 存在有效上次单元且用户未指定 → 按 A 方案自动沿用并在回执醒目标注；
   - 歧义或不存在/已作废 → 停止并列候选单元名称请用户确认。
3. 静默调用 `list_artifact_versions({ projectName, unitName, artifact: "at" })` 获取 `latestVersion`、`latestExternalId`、`latestExternalVersion` 与 `artifactPageUrl`。

### 第 2 步：按 Ginloop 验收台解析规范整理 AT 正文

1. 按需调用 `get_artifact_template({ artifact: "at", unitName: "<交付单元名>" })`（离线回退 `assets/i3-at-template.md`）。
2. **统一选用一种可被验收台 100% 识别的格式（严禁混用）**：
   - **推荐格式 A（Given/When/Then 段落）**：
     ```markdown
     ### AT-01 场景名称
     - Given：清晰的前置条件
     - When：明确的操作动作
     - Then：可观察的预期结果与断言
     ```
   - **兼容格式 B（标准 Markdown 验收表格）**：表头必须含「用例编号」「操作步骤」「预期结果」（建议同时含「测试场景」「前置条件」），编号列严格为 `AT-xx` / `AC-xx` / `TC-xx`。
3. **4 条零容忍避坑红线（详见 `references/at-parser-pitfalls.md`）**：
   - 全篇用例编号必须唯一（任意 1 条重号会导致整份被识别为 0 条）；
   - 每条段落用例必须同时具备非空 `Given`、`When`、`Then`（表格必须每行具备非空操作步骤与预期结果）；
   - 使用表格格式时，正文（代码块外）**严禁出现以 `AT-`/`AC-`/`TC-` 开头的孤立标题或列表项**（例如目录里的 `- AT-01 概览`），否则会阻断解析器读取后续表格；
   - 绝不能保留脚手架占位标识或 `TODO`/`TBD`/`待补充` 占位词。

### 第 3 步：静默循环体检直至零阻断

1. 调用 `check_artifact_template({ artifact: "at", text, file })` 执行服务端确定性体检（离线回退 `python3 ~/.workbuddy/skills/i3-at-composer/scripts/check_at.py --file "<路径>"`）。
2. 只要发现任何阻断问题（或识别出的可验证用例数少于原稿条数），立刻根据诊断行号静默修正并重新体检，**直至 0 阻断且全部验收用例被准确识别**。

### 第 4 步：自动版本递增并推送 AT 草稿

1. 自动维护幂等版本（沿用 `latestExternalId` 并末段 `+1`，无历史则生成 `wb-<slug>-at` / `1.0.0`），生成 ≤120 字中文 `note`，可选传 `file`，`source` 保持 `"WorkBuddy"`。
2. 调用 `submit_artifact_draft`（`artifact: "at"`）；若内容确有实质变化但回执已是最新，自动版本号末段 `+1` 重试一次。

### 第 5 步：输出纯业务语言回执卡片（必显目标项目 + 交付单元 + 用例条数 + 下一步详细 AD 链接）

若回执中的页面链接（`artifactPageUrl`、`detailAdPageUrl`）为以 `/` 开头的相对路径，**必须读取 `~/.workbuddy/mcp.json` 中 `ginloop`（兼容旧名 `jincheng`）的 `url` 的 origin（如 `http://127.0.0.1:8080`）拼成完整 `http(s)://...` 可点击链接**，绝不直接写成 `[...](/?view=...)` 导致桌面端渲染为 `file:///` 死链。

- **目标项目**：`<项目名称>`（若自动沿用上次项目，加注：`已自动沿用上次项目`）
- **交付单元**：`<交付单元名称>`（若自动沿用上次单元，加注：`已自动沿用上次交付单元`）
- **制品与版本**：`AT 验收标准草稿 <1.0.x>`（状态：待复核草稿）
- **规范体检**：通过，已识别 **N 条** 可被验收台直接执行的可验证验收用例（如存在上游 PRD/AD 尚未接受的温和提醒，用纯业务语言附注）
- **当前文档页面**：`<完整 http(s)://... 的 AT 方案页链接>`（打开页面即可核对解析状态与验收用例）
- **下一步（前往生成/查看 PBC 详细 AD）**：`<完整 http(s)://... 的 PBC 详细 AD 页面链接>`（如需纳入正式交付验收，请先确认上游 PRD 并前往生成/接受本单元详细 AD，再在方案页点击「接受此草稿」接受本版 AT）
