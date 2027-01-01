# 架构师 Skill 与设计决策记录（T9 + T10）

Gitee #IL48ZS 第 9 阶段（本单 P9）的落地说明。两件事：

- **T9**：版本化的 `pbc-ddd-architect` Skill，接通 `x-architect` 的实际运行，记录版本与摘要；
- **T10**：设计决策记录（ADR）进 `ADContract`，四类判据、影响追溯与页面分区。

**不做**：评测（P10）、构建后反查（P11）、三轮评测（P12）。**不改**：A–F 的提示词文本
（改了要换 `ADStagePromptVersion*`）、P4–P8 的闸 / 授权 / 合并语义。

## 1. 权威在哪

| 内容 | 权威 | 本文件 / 技能的角色 |
|---|---|---|
| 阶段码、输入输出 Schema、必产块、承接块、修正轮上限 | `internal/domain/ad_design_run.go` 的 `adDesignStageSpecs` | 说明与机器可读副本 |
| 每阶段允许写的块 | `ad_design_stages.go` 的 `ADDesignStageAllowedBlocks` | 同上 |
| 提示文本与硬约束 | `ad_design_prompt.go` 的 `adDesignSystemBase` + 每阶段指令 | 转述同一口径 |
| 校验规则与稳定 code | `ad_design_validate.go` / `ad_design_stages.go` / `ad_design_decisions.go` | code 表 |
| 设计 Schema | `docs/ad-design-model-v2.schema.json` + `ad_design_schema_test.go` | 独立执行时用来校验输出 |

技能里写的每一项都与代码逐字段比对（`internal/domain/architect_skill_test.go`）：代码是权威，
技能是它的说明与独立执行入口。两边不一致时以代码为准，并先修技能。

## 2. T9：`pbc-ddd-architect`

位置：`.agents/skills/pbc-ddd-architect/`。

```
SKILL.md                 主文档：是什么/不是什么、六阶段、稳定 ID、诊断与修正边界、独立执行
VERSION                  skillVersion / specVersion / schemaVersion / schemaFile / digestAlgorithm
references/stages.json   阶段表与 ID 前缀的机器可读副本（自守卫逐字段比对）
references/stages.md     逐阶段输入、规则、输出块、诊断
references/validation.md 诊断分级、code 全表、修正边界、追溯闭合自查
references/decisions.md  ADR 字段、四类判据、AT 复核规则
references/gincode.md    GinCode EBC/PBC 规模门禁与七维架构口径
scripts/skill_digest.py  内容摘要的参考实现（无依赖）
scripts/validate_contract.py  按 schema 校验一份契约（只用标准库）
scripts/validate_gincode.py   校验 GinCode 范围摘要与规模门禁（0=pass/1=block/2=confirm）
examples/brd-min.md      最小输入示例
examples/contract-min.json  最小可用输出示例（结构通过 schema 与领域校验）
examples/gincode-profile.json 最小 GinCode 范围摘要示例
```

### 版本三元组与摘要

| 项 | 值 | 来源 |
|---|---|---|
| Skill 版本 | `1.1.1` | `VERSION` / `domain.ArchitectSkillVersion` |
| 规范版本 | `ad-spec-2026-12-1` | `ADDesignSpecVersion` |
| Schema 版本 | `2` | `ADContractSchemaVersion` |

摘要算法：技能目录下全部文件按相对路径（正斜杠）排序，依次写入「相对路径」+ NUL +
文件字节 + NUL，取 sha256 前 16 位十六进制，前缀 `sha256:`。Go 侧
`domain.ComputeSkillDigest` 与 Python 侧 `scripts/skill_digest.py` 是同一算法的两个实现，
结果必须相等（`TestArchitectSkillDigestMatchesContent`）。

改技能的流程：改内容 → `python3 -I .agents/skills/pbc-ddd-architect/scripts/skill_digest.py .agents/skills/pbc-ddd-architect`
→ 同步 `ArchitectSkillDigest`（`internal/domain/architect_skill.go`）、`VERSION` 与
`internal/seed/agents.json` 里 x-architect 的提示词摘要。漏一处，自守卫测试红。

### 接通 x-architect 的实际运行

- `internal/seed/agents.json` 的 `x-architect`：提示词末尾写明技能路径、版本、摘要、规范版本
  与 Schema 版本；编排的模型节点（`n4`）配置里带 `skill` / `skillVersion` / `skillDigest`，
  输出形状追加 `decisions`。
- 运行事实：`ad.design.run.started` 载荷新增两个 omitempty 字段 `skillVersion` / `skillDigest`；
  阶段事实 `ad.design.stage.finished` 同样带这两个字段（阶段事实自证「这一阶段按哪版工作法跑」）。
  旧账本没有它们，反序列化再序列化字节不变（`TestDecisionsDoNotChangeOldLedgerBytes` 与既有
  v1 golden 盯着）。
- BFF 受理接口的回执也带 `skillVersion` / `skillDigest`，人不必等第一个 Activity。

**F 阶段产出决策记录（返工轮调整）**：`decisions` 现在属于 F（整体收敛）的允许块且为必产块，
提示词与输出字段契约包含 `ADDecision`/`ADDecisionOption`；F 阶段把四类覆盖缺口提升为 block，
由有界修正轮补齐，合并按 ID 合并、不丢已有决策。A–E 仍不写决策；当时「技能不参与 A–F」
的取舍记录保留在本节历史说明中。

## 3. T10：决策记录进契约

### 数据模型

`ADContract.Decisions []ADDecision`（`json:"decisions,omitempty"`），schema 同步更新
（`docs/ad-design-model-v2.schema.json` 的 `decisions` 与 `decisionOption` 定义）。
`adDesignSchemaVersion` 不变（仍是 2）：旧契约没有这一块，重放字节不变。

一条决策的字段见 [references/decisions.md](../.agents/skills/pbc-ddd-architect/references/decisions.md)。
要点：

- `id`：`ADR-001`，序号按块内顺序（`ADPrefixDecision = "ADR"`，已纳入 `AssignADStableIDs`）；
- `kind`：四类之一；`status`：`proposed` / `accepted` / `rejected` / `superseded` / `open` / `confirmed`，空 = 未定；
- `affects` 必须指向契约里真实存在的对象，否则 `DECISION_AFFECTS_UNKNOWN`（block）；
- `confirmedBy` / `confirmedAt` / `decisionStatus` 复用 `ADMeta`。

### 四类关键决策与判据

| 类别 | 适用范围 | 判据 |
|---|---|---|
| `pbc_boundary` | 每个 PBC | 有一条该类决策且 `affects` 含该 PBC |
| `aggregate_consistency` | 每个聚合 | 有一条该类决策且 `affects` 含该聚合或其表 |
| `sync_async` | 每条东西向接口 | 有一条该类决策且 `affects` 含该接口 ID 或接口键 |
| `data_ownership` | 每个拥有表或数据存储的 PBC | 有一条该类决策且 `affects` 含该 PBC、它的表或库 |

另有一条冲突判据：同名表 / 同名库被两个 PBC 拥有 → `DECISION_DATA_OWNERSHIP_CONFLICT`。

**判不了的不编**：一类在结构上没有可判对象时，`ADDecisionKindStatus.Unjudged` 写原因，
不报缺口、不说「已覆盖」。覆盖缺口全是 `warn`；`affects` / `supersededBy` 悬空与决策 ID
重复是 `block`。哪些拦哪道闸见下一节。

### 稳定 code

| code | 级别 | 判据 |
|---|---|---|
| `ID_DUPLICATE`（决策） | block | 两条决策同一个 ID（`decisions` 不在 `ValidateADDesignModel` 的查重范围，由决策校验自己判） |
| `DECISION_AFFECTS_UNKNOWN` | block | `affects` 指向不存在的对象 |
| `DECISION_SUPERSEDED_UNKNOWN` | block | `supersededBy` 指向不存在或自身的决策 |
| `DECISION_STATUS_UNKNOWN` | warn | 状态不在枚举内 |
| `DECISION_KIND_UNKNOWN` | warn | 类别不在四类内 |
| `DECISION_INCOMPLETE` | warn | 缺标题；已接受却没有候选方案或取舍理由 |
| `DECISION_PBC_BOUNDARY_MISSING` | warn | PBC 没有边界决策 |
| `DECISION_AGGREGATE_CONSISTENCY_MISSING` | warn | 聚合没有一致性边界决策 |
| `DECISION_SYNC_ASYNC_MISSING` | warn | 东西向接口没有同步/异步选择决策 |
| `DECISION_DATA_OWNERSHIP_MISSING` | warn | 拥有数据的 PBC 没有数据所有权决策 |
| `DECISION_DATA_OWNERSHIP_CONFLICT` | warn | 同名表或库被两个 PBC 拥有 |

自守卫 `TestEveryIssueCodeHasNegativeCase` 要求每个码都有负向用例；`ad_design_decisions_test.go`
覆盖全部十个 `DECISION_*` 码，重复 ID 复用已有的 `ID_DUPLICATE`（该码早有负向用例，
矩阵无需扩容）。

### 这些诊断拦哪道闸

决策诊断经 `ValidateADDesignForGateAgainst` 同时进入确认、授权、生成三道闸
（`internal/domain/ad_design_gates.go`），但**分级口径与 AT 判据一致**：由
`adIssueGateBlocks` 按 code 决定拦不拦，不按 severity 猜。

| 诊断 | 级别 | 确认 | 授权 | 生成 | 理由 |
|---|---|---|---|---|---|
| `DECISION_AFFECTS_UNKNOWN` | block | 拦 | 拦 | 拦 | 引用悬空：决策指向一个不存在的对象，这份记录已经不可复核 |
| `DECISION_SUPERSEDED_UNKNOWN` | block | 拦 | 拦 | 拦 | 取代链断在半路，读的人无法判断哪条决策还有效 |
| `ID_DUPLICATE`（决策） | block | 拦 | 拦 | 拦 | ID 是全局引用键，重号会让 `affects` / `supersededBy` 的指向变成掷硬币 |
| `DECISION_PBC_BOUNDARY_MISSING` 等四类覆盖缺口 | warn | 提示 | 提示 | 提示 | 「还没补」，不是「补错了」 |
| `DECISION_INCOMPLETE` | warn | 提示 | 提示 | 提示 | 同上：缺候选方案 / 理由是可以后补的内容缺口 |
| `DECISION_STATUS_UNKNOWN` / `DECISION_KIND_UNKNOWN` | warn | 提示 | 提示 | 提示 | 写错枚举只会让这条不参与覆盖判定，不影响契约自洽 |
| `DECISION_DATA_OWNERSHIP_CONFLICT` | warn | 提示 | 提示 | 提示 | 同名表 / 库可能是有意为之（分库分表、只读副本），确定性判据只能提示 |

**为什么覆盖缺口不升级成阻断（授权闸也不升）**：这是有意的取舍，不是漏做。

- 覆盖缺口回答「有没有写决策」，不回答「决策对不对」。把它当阻断，等于要求每份契约
  先补齐十条 ADR 才能确认——存量单元会全部确认不了，而它们本来就没有决策记录。
- 阶段生成（A–F）会反复重跑：模型一旦没写决策就被阻断，修正轮次会被耗在「凑一条决策」
  （返工轮起 F 阶段专门把决策覆盖作为必产与阻断项，见上文与 `docs/ad-design-staged-generation.md`）
  上，和 P7 里 AT 高风险场景的处理是同一个道理（判据不能当提示词用）。
- 真要卡「关键决策必须先有记录」，那是发布编排（P10/P11）的口径：那里可以按单元类型
  与风险等级决定是否把覆盖缺口升级为阻断。本阶段只保证诊断看得见、结构问题拦得住。

**看得见 ≠ 拦得住**：warn 级诊断照样出现在 `ValidateADDesignForGate*` 的返回里
（`GateBlockingIssues` 才筛阻断），所以确认页、授权报错与生成闸都能列出缺口，
只是不放行判据。`ValidateADDesignForGate` 的返回因此有两层用途：放行判断与缺口清单。

用例：`internal/bff/ad_decision_gate_test.go` 用真实 HTTP 验三条 block 级问题
（affects 悬空 / 取代关系悬空 / 决策 ID 重复）在确认 400、授权 400、生成闸有阻断；
另有反向用例证明只有覆盖缺口时三道闸都放行。`internal/domain/ad_design_decisions_test.go`
的 `TestDecisionCodesReachGates` / `TestDecisionWarningsDoNotBlockGates` 在领域层守同一件事。

### 设计变化触发 AT 复核

纯函数 `domain.ATScenariosAffectedByChanges(before, after ADContract) ATDecisionImpact`：

1. 按稳定 ID 对齐决策，比较去元数据后的内容：新增、删除、内容变化（含状态变化）都算；
2. 种子 = 变化决策的 `affects`（只收在新旧快照里存在的 ID）；
3. 在 `traceLinks` 上做无向闭包（新旧两份边都算）；
4. 验收场景命中：场景 ID 在闭包里，或场景 `requirementIds` 与闭包相交。

**接在哪一步**：工作台读设计视图时算（`GET /api/artifacts/ad-design` 的 `decisions.impact`），
比对对象是「当前这一版之前最近一版 AD 的结构」（`adPreviousADStructure`）。没有上一版时
不退回任何快照，直接 `available=false` 并写原因——拿当前版和上一份已确认快照比会永远得出
「没有变化」，那等于把判据说成废话。确认、授权与生成接口不因这条影响结论变化：
本能力只读、只提示，是否重跑阶段 E 或补 AT 由人决定。

（注意与上一节的区别：决策**结构**问题会拦闸，决策**变化影响**只提示。前者判的是契约
自洽，后者判的是「要不要回去改 AT」。）

它没有接到「自动重跑阶段 E」上：那需要 Workflow 层的编排与新的授权语义，属于 P10/P11 的范围。
这里只保证「判得了的说清楚」，接不上时如实标 `available=false`，不留空函数。

### 页面

原 `web/src/components/ADDesignPanel.vue`（已作为 0 源码引用旧组件清理，现役界面已由 `PBCADPanel.vue` 等新 AD 工作台组件取代；后端接口与 `web/src/adDesign.js` 纯函数保留）曾提供页内 tab「决策记录」（第 8 个，不加菜单）：

- 四类覆盖：已记录 / 有缺口 / 判不了三态，缺口列对象、判不了写原因；
- 设计变化 → AT 复核：变化的决策、受影响对象、需复核的场景；
- 决策本身：状态、类别、选中方案、理由、影响对象、被取代关系、候选利弊；
- 结构诊断：code + 路径 + 说明。

展示层纯函数在 `web/src/adDesign.js`（`decisionRows` / `decisionCoverage` / `decisionImpact`），
单测在 `web/test/adDesign.test.mjs`（23 条，覆盖三态）。

### 文档

本文件 + `docs/adr/0002-adr-in-ad-contract.md`（为什么把 ADR 放进契约而不是另建目录）。

## 4. 验证

见 PR 描述：`go vet ./...`、`go test ./... -count=1`、`npm --prefix web test`、
`npm --prefix web run build`、`git merge-tree`、`git status --porcelain`，以及三条反证
（去掉技能版本比对 / 放宽悬空 ID 判定 / 让 AT 触发规则永远返回空）的红绿过程与技能独立执行实测。

**本机没有真实模型凭据**：涉及「让模型按技能产出」的部分只验了接口与契约形状（示例契约过
schema 与领域校验、运行事实带版本与摘要），没有验生成质量。
