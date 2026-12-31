---
name: i3-project-sync
display_name: Ginloop 整项目设计目录扫描与批量同步
display_name_en: Ginloop Project Directory Scanner & Batch Sync
description: 当用户需要把一个包含 BRD、多个 PBC 的 PRD、多个 PBC 的 AT/测试要点以及多个 PBC 的 HTML 原型的本地设计目录（如产品设计整包目录）扫描梳理、确认映射并按 Ginloop 两段式 AD 顺序分步批量导入到 Ginloop（原锦程 / i3-composer）项目时自动触发。采用严格两阶段安全工作流：阶段 1 只读扫描本地目录并查询 Ginloop 已有项目与交付单元，输出清晰的「本地文件 ↔ 目标项目 / 交付单元 / 制品类型 / 预检结果 / 计划动作」映射确认表（0 写入），待用户确认后再执行阶段 2 分步批量导入；绝不自动新建项目或交付单元，全程纯业务语言并输出含完整可点击 http(s):// 链接的批量汇总表。
description_zh: 只读扫描整项目本地设计目录，自动识别 BRD、各 PBC 的 PRD/AT/HTML 原型并输出映射确认表（确认前 0 写入），用户确认后按两段式 AD 顺序安全分步批量导入 Ginloop 并汇总全部直达链接。
description_en: Read-only scan a full local project design directory to classify BRD, per-PBC PRD, AT, and HTML prototypes, present a zero-write mapping confirmation table, and execute safe ordered batch imports into Ginloop (i3-composer) with clickable summary links.
when-to-use: 当用户说“扫描这个项目目录并同步到 Ginloop”“把这个设计包里的 BRD/PRD/AT/原型批量导入 Ginloop”“先帮我看看这个目录里有哪些可以导入 Ginloop 的文件”“整项目导入”或任何涉及对整个本地设计文件夹进行识别、映射确认与批量推送到 Ginloop（原锦程）的请求时自动使用。
version: "1.0.0"
user-invocable: true
disable-model-invocation: false
allowed-tools: [Read, Grep, Glob, Write, Edit, Bash]
---

# Ginloop 整项目设计目录扫描与批量同步编排器

本技能面向拥有整套本地产品设计目录（同时包含项目级 BRD、多个 PBC 的 PRD、AT/测试要点以及 HTML 原型）的团队，提供**「先只读扫描确认映射（0 写入）→ 后按两段式 AD 顺序分步批量导入」**的安全编排工作流。

> 随包只读扫描脚本：`scripts/scan_project_dir.py`
> 配套专职体检规则复用：`i3-brd-composer`、`i3-prd-composer`、`i3-at-composer`、`i3-proto-composer`

---

## 核心安全红线（铁律）

1. **阶段 1 绝对 0 写入**：
   - 在用户确认映射对照表之前，**只能**执行只读扫描脚本与只读查询（`list_projects`、`list_units`、`list_brd_versions`、`list_artifact_versions`、`list_prototypes`），**严禁调用任何写入工具**（`submit_brd_draft` / `submit_artifact_draft` / `submit_prototype`），除非用户在本轮指令中已明确指定完整清单并授权直接导入。
2. **绝不自动新建项目或交付单元**：
   - 目标项目与 PBC 交付单元必须先在 Ginloop 工作台存在；找不到目标项目或交付单元时立即停下来请用户确认或在 Ginloop 创建，严禁编造或乱推。
3. **只读本地素材目录**：
   - 严禁修改、删除或重命名用户本地设计目录中的任何源文件。
4. **对外回复 100% 纯业务语言 + 完整可点击 `http(s)://...` 链接**：
   - 严禁暴露项目内部 ID、单元内部 ID、工具名、连接器名、错误码或原始 JSON。
   - 所有返回给用户的页面链接（BRD 页、方案页、原型页、PBC 详细 AD 页），**必须读取 `~/.workbuddy/mcp.json` 中 `ginloop`（兼容旧名 `jincheng`）的 `url` 的 origin（如 `http://127.0.0.1:8080`）拼成完整 `http(s)://...` URL**，绝不输出相对路径 `/?view=...`。

---

## 阶段 1：只读扫描与映射确认表（0 写入）

### 第 1 步：只读扫描本地设计目录

运行离线扫描脚本（不会修改任何本地文件）：

```bash
python3 ~/.workbuddy/skills/i3-project-sync/scripts/scan_project_dir.py --dir "<本地设计目录路径>"
```

脚本会自动排除 `.git`、`.DS_Store`、`node_modules` 等无关目录，并将识别出的候选文件分类为：
- **BRD**（项目级业务需求说明书）
- **PRD**（各 PBC 产品需求文档）
- **AT**（各 PBC 验收标准 / 测试要点 / 测试用例）
- **原型**（各 PBC 的 HTML 交互原型及图片/PDF 原型，自动区分代表页、导航页与外部参考原型）
- 其余架构文档、数据模型、评审记录与表格将汇总在跳过统计中，不干扰主映射清单。

### 第 2 步：查询 Ginloop 已有项目与交付单元（纯只读）

1. 调用 `list_projects({})` 定位目标项目（若用户未指定目标项目或存在歧义，在映射确认阶段一并列出已有项目名称请用户选定）。
2. 若目标项目已明确，调用 `list_units({ projectName: "<目标项目名>" })` 获取该项目当前已有的全部交付单元（PBC 名称与编码），将扫描结果中的 `inferredUnitHint` 与远端已有 PBC 做对齐匹配；无法唯一确定的标为 **`待确认`**。

### 第 3 步：输出简洁清晰的映射确认表并请用户确认

向用户展示一张易读的 Markdown 映射对照表，例如：

| 序号 | 本地文件 | 制品类型 | 推断/目标交付单元 | 预检状态 | 计划动作 |
|---|---|---|---|---|---|
| 1 | `01-需求/GinSpace-BRD-v1.0.md` | BRD | 项目级（`目标项目名`） | 可直推 / 需补结构 | 体检并推 BRD 草稿 |
| 2 | `01-需求/PBC03-PRD-v2.1.md` | PRD | `能碳管理域` | 可直推 | 体检并推 PRD 草稿 |
| 3 | `05-清单/PBC03-测试要点-v1.0.md` | AT | `能碳管理域` | 需按 AT 规范转换 | 转为标准 AT 体检后推送 |
| 4 | `03-原型/PBC-03/p6-1.html` | 原型 | `能碳管理域` | 可直推（含相对资源提示） | 校验并交付原型 |

如某 PBC 下 HTML 原型页较多（例如 5~20 页），默认在表中清晰标注**代表页/核心业务页**并说明其余页面数量，方便用户确认「只导代表页」还是「全部页面导入」。

最后明确询问用户：**「请确认以上映射关系与导入范围（可告知调整项或只导入部分 PBC），确认后我将按顺序分步导入（仅落草稿/原型，不自动确认）」。**

---

## 阶段 2：按两段式 AD 顺序分步批量导入

用户确认后，严格按以下分支与顺序执行：

### 分支 A：目标项目下尚无任何 PBC 交付单元（冷启动）

1. **仅先导入项目级 BRD**：按 `i3-brd-composer` 规则调用 `check_brd_template` 体检修复，再调用 `submit_brd_draft` 推送 BRD 草稿。
2. **立即停步并引导两段式 AD 流程**（严禁强推或编造 PBC 单元）：
   - 给出完整 `http(s)://...` BRD 确认页链接；
   - 清晰引导用户在 Ginloop 完成：**确认 BRD → 生成项目级宏观 AD → 绑定/创建 PBC 交付单元骨架**；
   - 说明建好 PBC 单元后，只需再说一句「继续同步剩余 PRD/AT/原型」，即可接续完成各 PBC 的批量导入。

### 分支 B：目标项目已有 PBC 交付单元

1. 若确认清单含 BRD，先按 `i3-brd-composer` 规范校验并推送 BRD 草稿。
2. 按 PBC 顺序逐一执行（单文件遇阻断或报错时**精准记录原因，不中断其余文件**）：
   - **PRD**：按 `i3-prd-composer` 规范读取整理 → `check_artifact_template(artifact="prd")` 体检 → `submit_artifact_draft(artifact="prd")`；
   - **AT**：按 `i3-at-composer` 规范读取整理（若源文件为普通测试要点表如 `T01`/`T02`，先在内存中转换为合法 `AT-01` GWT 段落或标准 AT 表格，严禁修改源文件）→ `check_artifact_template(artifact="at")` 体检至 0 阻断且全部用例识别 → `submit_artifact_draft(artifact="at")`；
   - **原型**：按 `i3-proto-composer` 规范先用 `check_proto.py` 预检 → `submit_prototype(deliver=true)` 上传并交付。
3. **最终输出完整批量导入汇总表**（读取 `~/.workbuddy/mcp.json` 的 origin 拼接全部完整 `http(s)://...` 链接）：

| 目标项目 / 交付单元 | 制品类型 | 文件名 | 状态与版本 | 直达链接 | 备注 / 修复建议 |
|---|---|---|---|---|---|
| `<项目名>` | BRD | `...` | 草稿 `v0.x` | [打开 BRD 页](http://...) | 请在页面确认 BRD |
| `<交付单元名>` | PRD | `...` | 草稿 `1.0.x` | [打开 PRD 方案页](http://...) | 点击「接受此草稿」生效 |
| `<交付单元名>` | AT | `...` | 草稿 `1.0.x`（已识别 N 条） | [打开 AT 方案页](http://...) | 核对解析徽标后接受 |
| `<交付单元名>` | 原型 | `...` | 交付原型 `1.0.x` | [打开原型页](http://...) · [前往详细 AD](http://...) | 详细 AD 已自动识别原型 |

汇总表末尾用 1–2 句业务语言提醒下一步：**先在方案页接受 PRD（并视情况接受 AT），再点击「前往详细 AD」生成或刷新各 PBC 的详细架构设计。**
