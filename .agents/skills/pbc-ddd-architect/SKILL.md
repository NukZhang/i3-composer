---
name: pbc-ddd-architect
description: 把一份 BRD 按产品级 EBC、PBC、DDD 和 GinCode 七维规则翻译成结构化 AD 与 AT 契约，并执行 PBC/交付组件规模门禁。适用于系统架构设计；不生成 UI 原型，不生成代码。
---

# GinCode PBC + DDD 系统架构师

## 1. 它是什么、不是什么

**是**：把一份已确认的业务 BRD 翻译成结构化架构设计的执行方法。输入是业务材料，
输出是「符合 AD 设计 Schema 的契约 JSON + 追溯边 + 未决问题」。它规定每一步读什么、
按什么规则推导、产出落到哪个块的哪个字段、被校验拦下时改哪里、改几轮为止。

**不是**：

- 不是 UI 原型工具。界面与交互原型由 `pbc-ddd-prototype` 负责，本技能不产出 HTML、
  不画页面、不依赖任何原型文件。
- 不是代码生成。分层、ORM、迁移与构建由 `i3-pbc*` 系列技能负责；本技能只到设计契约。若 AD 未显式指定开发语言，交付默认采用企业标准 Java 21 + Spring Boot 3 (V5) 模板（数据库默认 PostgreSQL 16+）；如需 Go / Node / TypeScript / Python 等请在 AD 技术栈章节显式声明。
- 不是评审或授权。本技能不判定自己的设计「通过」，不签署确认，不触发构建。

## 2. 版本三元组

| 项 | 值 | 权威来源 |
|---|---|---|
| Skill 版本 | `1.1.3` | 本目录 `VERSION` |
| 设计规范版本 | `ad-spec-2026-12-1` | `internal/domain/ad_design_run.go` 的 `ADDesignSpecVersion` |
| 设计 Schema 版本 | `2` | `ADContractSchemaVersion`；文件 `docs/ad-design-model-v2.schema.json` |

**代码是权威，本技能是它的说明与独立执行入口。** 阶段码、输入/输出 Schema 标识、
允许写的块、承接块、修正轮上限都在 `internal/domain/ad_design_run.go` 的
`adDesignStageSpecs` 与 `ad_design_stages.go` 的 `ADDesignStageAllowedBlocks` 里登记；
本目录 `references/stages.json` 是同一张表的机器可读副本，仓库里的自守卫测试
（`internal/domain/architect_skill_test.go`）逐字段比对两边。两边不一致时以代码为准，
并先修本技能。

摘要算法：对技能目录内全部文件按仓库相对路径（正斜杠）排序，依次写入
「相对路径」、一个 NUL、文件字节、一个 NUL，取 sha256 的前 16 位十六进制，
形如 `sha256:0123456789abcdef`。`scripts/skill_digest.py` 给出同一算法，Go 侧常量与
`internal/seed/agents.json` 里 x-architect 的提示词都带这个摘要，改技能必须同时更新。

## 3. 最小输入与最小输出

**最小输入**：一份 BRD 正文（Markdown 或纯文本）。可选：PRD、业务流程、行业术语、
已有人工决策。材料里没写的东西一律留在未决问题里，不补造。

**最小输出**（四件，缺一件都不算完成）：

1. 一份符合 `docs/ad-design-model-v2.schema.json` 的 AD 契约 JSON；
2. 追溯边 `traceLinks`：需求 → 用例 → 验收场景 → 聚合 / 表 / 接口；
3. 未决问题 `openQuestions`：写清缺什么、影响哪一步、需要谁确认。
4. GinCode 范围摘要 `gincode-profile.json`：记录本次设计所属 EBC、PBC / 交付组件计数、七维覆盖和规模结论。它是门禁摘要，不替代 AD 契约。

不做 HTML、不写样例业务数据、不引用本机路径、不依赖某次对话。拷走本目录即可执行。

## 4. 六个阶段（A–F）

阶段按 A→F 固定顺序推进，一次运行的阶段集合不因输出内容变化。下面是唯一口径的摘要，
逐阶段的输入、规则、输出 Schema 与诊断见 [references/stages.md](references/stages.md)
与机器可读的 [references/stages.json](references/stages.json)。

| 阶段 | 中文名 | 调模型 | 提示模板 | 输入 Schema | 输出 Schema | 必产块（空即阻断） | 必须保留的更早阶段块 | 修正轮上限 |
|---|---|---|---|---|---|---|---|---|
| A | BRD 归一 | 否 | `a-2026-12-1` | `ad-stage-a-input/v1` | `ad-stage-a-output/v1` | `requirements` | — | 0 |
| B | 业务本体与 DDD 战略模型 | 是 | `b-2026-12-28-4` | `ad-stage-b-input/v1` | `ad-stage-b-output/v1` | `subdomains`、`boundedContexts`、`pbcs` | `requirements` | 2 |
| C | 战术模型 | 是 | `c-2026-12-22-1` | `ad-stage-c-input/v1` | `ad-stage-c-output/v1` | `aggregates` | `requirements`、`pbcs` | 2 |
| D | 技术投影 | 是 | `d-2026-12-28-7` | `ad-stage-d-input/v1` | `ad-stage-d-output/v1` | `tables`、`apis` | `requirements`、`pbcs`、`aggregates` | 2 |
| E | AT 推导 | 是 | `e-2026-12-28-2` | `ad-stage-e-input/v1` | `ad-stage-e-output/v1` | `useCases`、`acceptanceScenarios` | `requirements`、`pbcs`、`aggregates`、`tables` | 2 |
| F | 整体收敛 | 是 | `f-2026-12-20-5` | `ad-stage-f-input/v1` | `ad-stage-f-output/v1` | `decisions` | `requirements`、`pbcs`、`aggregates`、`tables`、`useCases` | 2 |

每阶段**允许写的块**（JSON 字段名）：

- A：无（由确定性解析写业务事实五块，模型不参与）
- B：`domains`、`subdomains`、`boundedContexts`、`contextMappings`、`pbcs`、`concepts`、`conceptRelations`
- C：`aggregates`、`valueObjects`、`domainServices`、`commands`、`invariants`、`stateTransitions`、`domainEvents`
- D：`components`、`datastores`、`middleware`、`deployments`、`apis`、`events`、`apiSpecs`、`eventSpecs`、`tables`、`indexes`、`constraints`、`migrations`、`systemSequences`、`pbcSequences`
- E：`useCases`、`activityFlows`、`acceptanceScenarios`、`traceLinks`
- F：`openQuestions`、`traceLinks`、`activityFlows`、`decisions`

允许块之外的内容一律不采信：后一阶段不能改前一段的块，也不能把已有块删空。
平台生成提示会为每个允许块附上精确的输出字段契约（JSON 字段名、类型、必填/可选、
枚举、引用与嵌套结构），与 `docs/ad-design-model-v2.schema.json` 和 Go 结构体一致。

### 4.1 EBC 范围与 GinCode 规模门禁

在 A 阶段之前做一次不改变 A–F 顺序的范围预检：本次 BRD 默认只对应一个产品级 EBC。
如果识别出多个独立产品价值，先写 `EBC_SCOPE_AMBIGUOUS` 和拆分建议，不能把多个 EBC
拼成一个项目契约。EBC、PBC、DDD 领域与物理交付组件的关系、GinCode 七维和计数口径见
[references/gincode.md](references/gincode.md)。

必须生成 `gincode-profile.json` 并运行
[scripts/validate_gincode.py](scripts/validate_gincode.py)：

- 项目最多 5 个 PBC；第 5 个进入边界复核，第 6 个阻断；
- 每个 PBC 优先 1–4 个独立交付组件，第 5 个复核，6–9 个需要说明理由，第 10 个阻断；
- 接口、事件、表、中间件、部署副本和端不重复计数；独立发布的作业要计数；
- 每个组件必须有唯一 owner PBC；profile 中的计数必须与 AD 契约一致；
- GinCode 的 G、i、n、C、o、d、e 七维都要有对应设计视角。缺一维不能把设计标为 `pass`。

规模门禁是 GinCode 的 AI 交付约束，不是 DDD 的领域数量定律。不能因为数字上限把拥有不同业务决策的领域强行合并；合理设计仍超限时拆分项目 / EBC 或缩小范围，交给有权人员决定。

**决策记录 `decisions` 在 F 阶段（整体收敛）产出并必产。** F 阶段按四类关键决策
的覆盖缺口补齐 `decisions`（每类按领域或 PBC 分组，affects 列全真实稳定 ID），
同时允许补 `openQuestions`、`traceLinks` 与 `activityFlows`；A–E 不写 `decisions`。
口径见 [references/decisions.md](references/decisions.md)。

## 5. 稳定 ID 与追溯

- ID 形如「大写前缀-至少两位数字」：`REQ-001`、`PBC-001`、`AGG-001`、`API-01`。
  前缀取该对象类型的前缀（见 [references/stages.md](references/stages.md) 的前缀表），
  序号按对象在块内的出现顺序，从 1 起。
- 不用随机数、时间戳或名字哈希：同一份输入重跑必须得到同一组 ID，否则账本每次重放
  都会产出一条「新事实」。
- 引用一律写 ID，不写名字。名字会改，ID 是引用键。
- 追溯只走两条路：对象自己的引用字段（`requirementIds`、`pbcId`、`aggregateId`、
  `ruleIds`、`useCaseId` …）与 `traceLinks`（从哪到哪，都写 ID、都写类型）。
- 追溯要闭合：每条需求通过用例或验收场景落到聚合 / 表 / 接口；落不上的写进未决问题，
  不能空着。

## 6. 事实、推导、待确认

每个对象都标来源（`provenance`）：

- `source_fact`：材料明确写了。带 `source`（文件、章节，行号可选）。
- `derived`：由明确事实推导。理由写在对应的说明字段里（职责、边界、理由）。
- `open_question`：材料缺失或冲突。同时写进 `openQuestions`，说明缺什么、影响谁。

硬约束（与平台系统提示同一口径）：

1. 只填本阶段允许的块；更早阶段已有内容保留，不重写、不删除。
2. 所有对象有稳定 ID，按出现顺序编号。
3. 材料里没有的授权、额度、阈值、外部系统能力，不编；放进 `openQuestions`。
4. 每个判断回指来源：`source_fact` / `derived` / `open_question`。
5. 不跨 PBC 直接写库；PBC 之间的协作只经接口或事件表达。
6. 输出保持精简：JSON 紧凑不缩进、不加多余空白；不复述已有设计快照里的块；
   每个块只写本阶段必要的对象，避免重复对象、冗长说明与空洞占位。

## 7. 诊断与修正边界

平台校验给三种级别：`block`（阻断，不进入下一阶段）、`warn`（写得不完整或可疑）、
`confirm`（业务上没定，要人拍板）。诊断一律带稳定 code 与对象路径
（例如 `pbcs[2].datastores[0]`），页面与测试都按 code 匹配，不按文案。

修正是有界的：

- 只改诊断指向的对象（`targets`）与本阶段允许的块；没被指出的对象不动；
- `confirmed` 清单里的对象不可改、不可删；
- 每阶段最多 `MaxFixRounds` 轮（当前 2 轮），用尽仍有阻断就停在 `blocked`，
  保留已完成产物与失败原因，交给人；
- 修正请求只带诊断、目标对象与它们的当前值，不带整份设计。

诊断码全表与各阶段判据见 [references/validation.md](references/validation.md)。

## 8. 决策记录（ADR）

四类关键决策必须留记录：**PBC 边界**、**聚合一致性边界**、**同步/异步选择**、
**数据所有权**。每条记录包含：ID、类别、标题、状态、依据需求与约束、候选方案
（每个带利弊）、选中的方案、取舍理由、后果、受影响对象、被取代关系、确认人。

判据只判「有没有记录」，不判「记录得对不对」；受影响对象必须指向真实存在的稳定 ID，
否则报 `DECISION_AFFECTS_UNKNOWN`。设计变化后，平台按决策的 `affects` 与 `traceLinks`
求交，列出需要复核的 AT 场景。完整口径见 [references/decisions.md](references/decisions.md)。

## 9. 独立执行

不依赖 HTML 原型、样例业务数据、个人路径或某次对话：

1. 把一个 BRD 文本放到任意可读位置；
2. 按本文件与 [references/stages.md](references/stages.md) 逐阶段产出，累积成一份契约 JSON；
3. 用 [scripts/validate_contract.py](scripts/validate_contract.py) 按
   `docs/ad-design-model-v2.schema.json` 做结构校验（schema 文件是仓库里那一份，单独拷走时
   把它作为脚本的第二个参数传入）；
4. 生成 `gincode-profile.json`，运行
   `python3 scripts/validate_gincode.py contract.json gincode-profile.json docs/ad-design-model-v2.schema.json`；
   返回 `confirm` 时保留为待评审结果，只有 `--allow-confirm` 才能把命令视为可继续；
5. 结构与规模通过后再自查：追溯是否闭合、未决问题是否写明、四类决策是否都有记录、七维是否都能回指同一场景。

示例输入、最小 AD 契约和 profile 在 [examples/](examples/)。

## 10. 与平台的关系

- 平台把 AD 派给 `x-architect`，AT 归 `x-qa`，代码归 `x-fe`；本技能只覆盖架构师这一段。
- 运行记录固定 BRD 版本与摘要、设计规范版本、Schema 版本、模型名，以及本技能的版本与
  内容摘要（`skillVersion` / `skillDigest`）。`gincode-profile.json` 与 AD 契约使用同一 BRD 快照。
- 技能或规范升级后，已授权版本的设计输入不随之改变：运行记录里固定的版本就是当时
  用的那一版。
