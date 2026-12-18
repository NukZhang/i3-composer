# ADR-0002 设计决策记录放进 AD 契约，不另建文档目录

- 状态：已接受（2026-12-18）
- 决策人：架构设计阶段负责人（P9 实施与自测）
- 关联：Gitee #IL48ZS T10 · [决策记录口径](../ad-design-decisions.md) · [设计模型 v2](../ad-design-model-v2.md) · [架构师技能](../../.agents/skills/pbc-ddd-architect/SKILL.md)

> 沿用 [`0001`](0001-product-name-jincheng.md) 立下的轻量模板（背景 / 决策 / 理由 / 边界 / 后果 / 后续）。

---

## 1. 背景

平台已经能让架构师 Agent 从 BRD 生成结构化 AD（A–F 分阶段），但**设计为什么这么定**没有落点：
PBC 为什么这样划、聚合一致性边界为什么在这里、同步还是异步、数据归谁，这些决定只存在于模型
生成的字段里，没有「考虑过什么、为什么没选另一个、谁确认过」的记录。Issue #IL48ZS 的 T10 要求：

- 为四类关键决策记录需求 ID、约束、可选方案、取舍、后果、影响对象与确认状态；
- 设计变化保留历史，并触发相关 AT 复核；
- 无对应对象的引用要给稳定诊断，不得静默放过。

可选的承载方式有三类：

1. **在 AD 契约里加一个块**（`decisions`），与设计同版本落账；
2. 在 `docs/adr/` 下另建一份或多份决策文档，契约里只放指针；
3. 在账本里单开一类事实（像授权那样），设计里不出现。

## 2. 决策

**选 1：`ADContract.decisions`，schemaVersion 仍为 2，块 omitempty。**

- 每条决策带 `id`（`ADR-NNN`）、`kind`（四类之一）、`title`、`status`、`requirementIds`、
  `constraints`、`options`（含 pros/cons）、`choice`、`rationale`、`consequences`、
  `affects`（受影响对象的稳定 ID）、`supersededBy`，以及复用 `ADMeta` 的确认字段。
- `affects` 指向不存在的对象 → `DECISION_AFFECTS_UNKNOWN`（block，拦确认 / 授权 / 生成）。
- 四类覆盖判据只判「有没有记录」，判不了时写 `Unjudged` 原因，不编。
- 设计变化 → AT 复核由纯函数给出（`ATScenariosAffectedByChanges`），结果随工作台视图返回。
- 工作台在设计视图里加一个页内 tab，不新开菜单。

## 3. 理由

- **同版本才回答得了「授权的那一版依据什么」**。授权、回退、构建都按契约版本走；决策单独
  落一处，版本号对不上时无法回答「1.0.3 的设计当时依据哪几条决策」。放进契约，版本、确认、
  回退、diff、编辑保护全部复用既有机制，一行新逻辑都不用。
- **旧账本兼容是确定性的**。块级 `omitempty` + schemaVersion 不变，旧契约反序列化再序列化
  逐字节不变（golden 与 `TestDecisionsDoNotChangeOldLedgerBytes` 盯着）；升 schema 版本会强制
  所有读取方升级，代价与收益不成比例。
- **引用可校验**。`affects` 写的是稳定 ID，契约里查得到就成立、查不到就报码；换成文档模式，
  「决策提到的聚合早被改名」这种漂移只能靠人读。
- **AT 复核有确定的输入**。按 `affects` 与 `traceLinks` 求交是纯函数，不需要模型判断；文档
  模式给不出可计算的输入，只能再让一个人去读。
- **diff / 保护免费得到**。契约里已有「按稳定 ID 对齐、去元数据比较」的对象遍历（反射按
  `ADMeta` 找对象），决策对象自动进差异预览与已确认保护。

## 4. 边界

- 决策的**结构诊断**拦闸，**覆盖缺口**不拦：`affects` / `supersededBy` 悬空与决策 ID 重复
  是 block，经 `ValidateADDesignForGateAgainst` 拦确认 / 授权 / 生成；覆盖缺口与内容缺口是
  warn，只出现在闸的返回与页面里。为什么覆盖缺口不升级成阻断，见
  [docs/ad-design-decisions.md「这些诊断拦哪道闸」](../ad-design-decisions.md)。P9 没有改动
  P4–P8 已有的闸判据与授权语义，只是把决策这一类诊断接进了同一套筛选口径。
- 决策**不进 A–F 的允许块**：阶段块集合与提示词不变（改了要换 `ADStagePromptVersion*`）。
  决策由架构师 Skill 独立执行时产出、由人在工作台补写，或经契约编辑接口（`decisions` 已加入
  可合并块）落账。
- 设计变化 → AT 复核**只提示、不自动重跑**：自动重跑阶段 E 需要 Workflow 编排与授权语义，
  属于后续阶段。
- 四类判据只判「有没有」，不判「对不对」：决策质量要人读，模型自评不算证据（T11 的范围）。

## 5. 后果

- 正面：决策与设计同生共死；旧账本零影响；页面、diff、确认、回退、编辑保护全部复用；
  AT 复核成为可计算的清单而不是口头约定。
- 负面：契约体积变大（每条决策可能带多组利弊）；`decisions` 与 A–F 阶段块不同源，可能
  出现「阶段生成的设计没有任何决策」——这由覆盖判据显式报缺口，而不是假装有。
- 风险：`affects` 的粒度依赖架构师写对（指向聚合还是表）。判据同时认聚合与其表，降低了
  「指向哪一层」的歧义；更细的语义检查留给 P11 的构建后反查。

## 6. 后续（不在本 ADR 实施）

1. **决策的自动推导**：从 `ADDecisionCoverageOf` 报出的缺口出发，让架构师 Skill 在阶段 D 之后
   自动补齐四类决策的草稿，再由人确认。需要在提示词与阶段块集合上做一次有版本号的变更。
2. **AT 复核的自动触发**：把「需复核场景」接进阶段 E 的重跑与授权前的检查清单。
3. **决策历史视图**：跨版本展示同一 `kind` 的决策演化（现在只有 `supersededBy` 的单链）。
4. **评测口径**：T11 评分表里给「ADR 完整性」一个独立维度，用本 ADR 的判据作为确定性下限。

## 7. 本次改动的验证

- `internal/domain/ad_design_decisions_test.go`：四类判据逐类负向用例、结构码、冲突判据、
  AT 触发规则（含「决策没变」「没有决策」两态）。
- `internal/domain/architect_skill_test.go`：技能版本三元组、阶段表逐字段、摘要自守卫、可移植性。
- `internal/store/ad_design_model_test.go`：旧契约字节不变、带决策的契约重放原样。
- `internal/bff/ad_design_view_test.go`：设计视图带出 `decisions` 分区（覆盖、记录、变化影响）。
- `internal/bff/ad_decision_gate_test.go`：真实 HTTP 下 block 级决策问题在确认 / 授权 / 生成
  三道闸上被拦，覆盖缺口不拦（PR !236 复核缺陷的回归）。
- `web/test/adDesign.test.mjs`：决策展示三态。
- 完整的验证命令与输出见 PR 描述。
