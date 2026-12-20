# 阶段说明（A–F）

逐阶段写清：输入、规则、输出块与字段、诊断、修正边界。所有标识与代码
（`internal/domain/ad_design_run.go`、`ad_design_stages.go`）一致；机器可读副本是
[stages.json](stages.json)。

> 通用前提：一次运行固定 BRD 版本与摘要、设计规范版本 `ad-spec-2026-12-1`、
> 目标 Schema 版本 `2`、执行员工 `x-architect`、模型名。运行中 BRD 换版即作废，
> 旧结果不覆盖新稿。
>
> 每阶段提示词会附带允许块的精确输出字段契约（字段名、类型、必填/可选、枚举、引用与嵌套结构），
> 与代码中的结构体 json tag 由单测逐字段核对；定点修正请求也会按诊断 code 附带相关字段契约。

## A · BRD 归一（不调模型）

- **输入**：`ad-stage-a-input/v1`，BRD 正文与版本。
- **规则**：由确定性解析提取业务事实，不用模型——模型在这里只会引入编造。
  识别章节、需求、角色、场景、业务规则；章节认不出类别时给警告，不猜。
- **输出**：`ad-stage-a-output/v1`，写入 `requirements`、`actors`、`scenarios`、
  `businessRules`、`openQuestions`。
- **必产块**：`requirements`（为空即阻断：没有需求就没有可下游的东西）。
- **诊断**：`BRD_DOCUMENT_EMPTY`、`BRD_NO_SCENARIOS`、`BRD_REQUIREMENT_DUPLICATE`、
  `BRD_SECTION_UNKNOWN` 等，见 [validation.md](validation.md)。
- **修正轮上限**：0（解析结果是确定性的，没有「让模型再改一次」这回事）。

## B · 业务本体与 DDD 战略模型

- **输入**：`ad-stage-b-input/v1`，A 阶段的结构化业务事实。
- **规则**：
  1. 先识别顶层领域（`domains`），再划分子域（`subdomains`，`kind` 取
     `core` / `supporting` / `generic`）。
  2. 每个子域给出限界上下文（`boundedContexts`，`subdomainId` 必填），写上下文映射
     （`contextMappings`，端点写上下文 ID）。
  3. 由业务能力推导 PBC 候选（`pbcs`）：职责、边界、所属上下文（`contextId` 必填）。
     PBC 是部署边界，不要求与子域一一对应。
  4. 给领域概念（`concepts`，四色语义可空表示待确认）与概念关系（`conceptRelations`）。
  5. 不把数据库、缓存、消息队列、网关这类技术组件当领域或子域。
- **输出**：`ad-stage-b-output/v1`；允许块 `domains`、`subdomains`、`boundedContexts`、
  `contextMappings`、`pbcs`、`concepts`、`conceptRelations`。
- **必产块**：`subdomains`、`boundedContexts`、`pbcs`。
- **承接块**：`requirements`（被删空即阻断）。
- **诊断**：`SUBDOMAIN_DOMAIN_MISSING`、`PBC_CONTEXT_MISSING`、`CONCEPT_ORPHAN`、
  `STAGE_REQUIRED_BLOCK_EMPTY`、`STAGE_CARRIED_BLOCK_MISSING`。
- **边界**：只划边界，不定技术实现；PBC 候选不自动创建或发布单元。

## C · 战术模型

- **输入**：`ad-stage-c-input/v1`，B 阶段的战略模型。
- **规则**：
  1. 为每个 PBC 划分聚合（`aggregates`）：聚合根、实体、值对象；`pbcId` 必填，
     聚合根必须写实体名或与聚合同名。
  2. 命令（`commands`）、不变量（`invariants`）、状态迁移（`stateMachine`）都要回指
     业务规则 ID（`ruleIds` / `ruleId`）。
  3. 领域服务（`domainServices`）与领域事件（`domainEvents`）写在所属聚合下。
  4. 跨聚合协作以 ID 引用表达，不画成数据库外键。
- **输出**：`ad-stage-c-output/v1`；允许块 `aggregates`、`valueObjects`、`domainServices`、
  `commands`、`invariants`、`stateTransitions`、`domainEvents`。
- **必产块**：`aggregates`；承接块 `requirements`、`pbcs`。
- **诊断**：`AGGREGATE_ROOT_MISSING`、`AGGREGATE_ROOT_UNKNOWN`、`REF_TARGET_MISSING`。

## D · 技术投影

- **输入**：`ad-stage-d-input/v1`，C 阶段的战术模型 + 非功能约束。
- **规则**：
  1. 每个 PBC 给出独立服务组件（`components`，`ownerPbcId` 必填）与数据存储 / 中间件
     （`datastores` / `middleware`，必须有主）。
  2. 接口（`apis`）必须有方向：`north_south` 是端 / 外部系统对 PBC 的契约，
     `east_west` 是 PBC 之间的协作契约。`apiSpecs` 记录归属与消费方，`method` 大写、
     `path` 以 `/` 开头。
  3. 事件（`events` / `eventSpecs`）：每个订阅主题必须有发布方，写生产者、消费者、
     方向与载荷摘要。
  4. 物理表（`tables`）关联聚合（`aggregateId`）与所属 PBC（`pbcId`），两者必须一致。
  5. 系统级时序（`systemSequences`）从 BRD 角色的业务动作出发；PBC 内时序
     （`pbcSequences`）只讲本 PBC 内部协作。
- **输出**：`ad-stage-d-output/v1`；允许块 `components`、`datastores`、`middleware`、
  `deployments`、`apis`、`events`、`apiSpecs`、`eventSpecs`、`tables`、`indexes`、
  `constraints`、`migrations`、`systemSequences`、`pbcSequences`。
- **必产块**：`tables`、`apis`；承接块 `requirements`、`pbcs`、`aggregates`。
- **诊断**：`PBC_RESOURCE_NO_OWNER`、`API_DIRECTION_CONFLICT`、`EVENT_NO_PRODUCER`、
  `TABLE_AGGREGATE_MISSING`、`TABLE_PBC_MISMATCH`、`API_DIRECTION_MISSING`、
  `RELATION_ENDPOINT_MISSING`、`SEQUENCE_REF_UNKNOWN`、`INDEX_COLUMN_UNKNOWN`。

## E · AT 推导

- **输入**：`ad-stage-e-input/v1`，A–D 的设计。
- **规则**：
  1. 从 BRD 场景推导用例（`useCases`，关联 `actorIds` 与 `requirementIds`）。
  2. 关键用例给活动流（`activityFlows`）：主成功路径、拒绝 / 非法状态、幂等 / 重复提交、
     异步失败与重试。
  3. 每条需求至少被一个验收场景（`acceptanceScenarios`，Given/When/Then）或用例覆盖，
     用 `traceLinks` 写明追溯。
  4. 断言写业务可观察的结果，不写实现细节；不声称任何测试已执行。
- **输出**：`ad-stage-e-output/v1`；允许块 `useCases`、`activityFlows`、
  `acceptanceScenarios`、`traceLinks`。
- **必产块**：`useCases`、`acceptanceScenarios`；承接块 `requirements`、`pbcs`、
  `aggregates`、`tables`。
- **诊断**：`REQUIREMENT_UNCOVERED`、`AT_SCENARIO_REQUIREMENT_MISSING`、
  `AT_RISK_*`（权限、非法状态、幂等、异步四类高风险缺口与 waiver）。

## F · 整体收敛

- **输入**：`ad-stage-f-input/v1`，A–E 与校验报告。
- **规则**：
  1. 通读已完成的设计，只针对具体问题给修订建议与待确认问题（`openQuestions`）。
  2. 不重画已完成的边界与契约；确需变更时写进 `openQuestions` 并说明影响范围。
  3. 补齐缺失的追溯边（`traceLinks`）与活动流（`activityFlows`）。
  4. 不新增 PBC、聚合、表或接口。
- **输出**：`ad-stage-f-output/v1`；允许块 `openQuestions`、`traceLinks`、`activityFlows`。
- **必产块**：无（F 只收敛既有内容）；承接块 `requirements`、`pbcs`、`aggregates`、
  `tables`、`useCases`。
- **诊断**：`STAGE_CARRIED_BLOCK_MISSING`、`OPEN_QUESTION_BLOCKS_AUTHORIZATION`。

## ID 前缀表

| 对象 | 前缀 | 对象 | 前缀 |
|---|---|---|---|
| 需求 requirement | `REQ` | 取值对象 valueObject | `VO` |
| 参与者 actor | `ACT` | 领域服务 domainService | `DSV` |
| 场景 scenario | `SCN` | 命令 command | `CMD` |
| 业务规则 businessRule | `RUL` | 不变量 invariant | `INV` |
| 待确认 openQuestion | `OQ` | 状态迁移 stateTransition | `ST` |
| 领域 domain | `DOM` | 领域事件 domainEvent | `DEV` |
| 子域 subdomain | `SUB` | 数据存储 datastore | `DST` |
| 限界上下文 boundedContext | `CTX` | 中间件 middleware | `MW` |
| 上下文映射 contextMapping | `MAP` | 部署单元 deployment | `DEP` |
| PBC pbc | `PBC` | 接口 api | `API` |
| 概念 concept | `CON` | 事件 event | `EVT` |
| 概念关系 conceptRelation | `CREL` | 表 table | `TBL` |
| 聚合 aggregate | `AGG` | 列 column | `COL` |
| 索引 index | `IDX` | 约束 constraint | `CONS` |
| 迁移 migration | `MIG` | 系统时序 systemSequence | `SSEQ` |
| PBC 时序 pbcSequence | `PSEQ` | 用例 useCase | `UC` |
| 活动流 activityFlow | `AF` | 验收场景 acceptanceScenario | `AT` |
| 组件 component | `CMP` | 实体 entity | `ENT` |
| 接口归属 apiSpec | `ASPC` | 事件归属 eventSpec | `ESPC` |
| 时序消息 sequenceMessage | `MSG` | 决策 decision | `ADR` |
