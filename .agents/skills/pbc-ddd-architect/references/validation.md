# 诊断、修正与追溯闭合

## 诊断分级

| 级别 | 含义 | 对推进的影响 |
|---|---|---|
| `block` | 结构不自洽：缺 ID、引用悬空、方向冲突、必产块为空、承接块被抹掉 | 不进入下一阶段 |
| `warn` | 写得不完整或可疑：职责为空、四色不认识、索引列不存在、时序引用对不上 | 记录，不拦 |
| `confirm` | 业务上没定：需要人拍板 | 确认时只提示；标记为阻止授权的会在授权与生成闸拦下 |

诊断字段：`code`（稳定码，同一判据永远同一个码）、`path`（对象路径，例如
`pbcs[2].datastores[0]`）、`severity`、`text`、`hint`、`refs`（相关对象 ID）。

## 结构层 code（`ValidateADDesignModel`）

| code | 级别 | 判据 |
|---|---|---|
| `SCHEMA_VERSION_UNSUPPORTED` | block | `schemaVersion` 超过当前支持的 2 |
| `ID_MISSING` | block | 对象没有稳定 ID |
| `ID_DUPLICATE` | block | 同一 ID 出现在两个对象上 |
| `ID_MALFORMED` | block | ID 不是「大写前缀 2-6 位 + 至少两位数字」 |
| `REF_TARGET_MISSING` | block | 引用字段指向不存在的对象 |
| `PBC_RESOURCE_NO_OWNER` | block | 组件 / 数据存储 / 中间件 / 接口归属记录没有 owner |
| `API_DIRECTION_CONFLICT` | block | 同一 method+path 的方向归属相反或在同一层内不唯一 |
| `EVENT_NO_PRODUCER` | block | 订阅的主题没有任何发布方 |
| `AGGREGATE_ROOT_MISSING` | block | 聚合没有根 |
| `AGGREGATE_ROOT_UNKNOWN` | warn | 根不在聚合内实体里，也不与聚合同名 |
| `TABLE_AGGREGATE_MISSING` | block | 表没有关联聚合 |
| `RELATION_ENDPOINT_MISSING` | block | 上下文映射 / 概念关系 / 时序消息 / 追溯边 / 接口归属记录缺端点 |
| `PBC_NO_RESPONSIBILITY` | warn | PBC 没写职责 |
| `CONCEPT_COLOR_UNKNOWN` | warn | 四色语义不在枚举内 |
| `INDEX_COLUMN_UNKNOWN` | warn | 索引引用了表里没有的列 |
| `SEQUENCE_REF_UNKNOWN` | warn | 时序消息的 `ref` 对不上任何接口键或事件主题 |
| `OPEN_QUESTION_BLOCKS_AUTHORIZATION` | confirm | 待确认问题被标记为阻止授权 |

## 阶段层 code（`ValidateADDesignStage`）

| code | 级别 | 判据 |
|---|---|---|
| `STAGE_UNKNOWN` | block | 阶段码不在 A–F 内 |
| `STAGE_REQUIRED_BLOCK_EMPTY` | block | 本阶段必产块为空 |
| `STAGE_CARRIED_BLOCK_MISSING` | block | 更早阶段的必产块被抹掉 |
| `SUBDOMAIN_DOMAIN_MISSING` | block | 子域没有归属领域 |
| `PBC_CONTEXT_MISSING` | block | PBC 没有归属上下文 |
| `CONCEPT_ORPHAN` | warn | 概念既不属于领域也不属于上下文 |
| `API_DIRECTION_MISSING` | block | 接口没标方向 |
| `API_DIRECTION_MISMATCH` | block | 南北向/东西向与消费方语义错配（主数据同步等外部后端系统须归东西向，端/角色须归南北向） |
| `API_NORTH_SOUTH_COVERAGE_LOW` | block | 多聚合 PBC 的南北向接口数低于聚合覆盖下限（避免把多个聚合压成 1 条笼统接口） |
| `TABLE_PBC_MISMATCH` | block | 表的 PBC 与它关联聚合的 PBC 不一致 |
| `REQUIREMENT_UNCOVERED` | block | 需求没有用例或验收场景覆盖 |
| `AT_SCENARIO_REQUIREMENT_MISSING` | block | 验收场景没有回指需求 |
| `AT_RISK_*`（权限 / 非法状态 / 幂等 / 异步） | warn | 适用但缺对应场景；waiver 无效也在此报 |

## 决策记录 code（`ValidateADDecisions` / `ADDecisionCoverageOf`）

| code | 级别 | 判据 |
|---|---|---|
| `DECISION_AFFECTS_UNKNOWN` | block | 决策的 `affects` 指向不存在的对象 |
| `DECISION_SUPERSEDED_UNKNOWN` | block | `supersededBy` 指向不存在或自身的决策 |
| `DECISION_STATUS_UNKNOWN` | warn | 状态不在 `proposed/accepted/rejected/superseded` 内 |
| `DECISION_KIND_UNKNOWN` | warn | 类别不在四类内 |
| `DECISION_INCOMPLETE` | warn | 缺标题；或已接受却没有候选方案 / 取舍理由 |
| `DECISION_PBC_BOUNDARY_MISSING` | warn | 某个 PBC 没有边界决策 |
| `DECISION_AGGREGATE_CONSISTENCY_MISSING` | warn | 某个聚合没有一致性边界决策 |
| `DECISION_SYNC_ASYNC_MISSING` | warn | 某条东西向接口没有同步 / 异步选择决策 |
| `DECISION_DATA_OWNERSHIP_MISSING` | warn | 拥有数据的某个 PBC 没有数据所有权决策 |
| `DECISION_DATA_OWNERSHIP_CONFLICT` | warn | 同名表或同名库被两个 PBC 拥有 |

决策诊断只进阅读与缺口清单，不进确认 / 授权 / 生成闸的阻断集合。

## 修正边界

1. 一轮修正只做四件事：看诊断、看被点名的对象、看本阶段允许的块、改这些对象。
2. 不允许顺手重写没被点名的对象，也不允许改动 `confirmed` 清单里的对象。
3. 每阶段最多 2 轮；用尽仍有阻断，运行停在 `blocked`，保留草案、目标清单与失败原因。
4. 修正请求不带整份设计：只有 `allowedBlocks`、`issues`、`targets`、目标对象当前值与
   `confirmed` 清单。
5. 修正后仍要跑同一套确定性校验；模型说「已修好」不构成通过。

## 追溯闭合自查

- 每条 `requirements` 至少一条 `useCases` 或 `acceptanceScenarios` 覆盖，或显式写进
  `openQuestions` 说明不适用及理由。
- 每个 `acceptanceScenarios` 有 `requirementIds`（或追溯边 requirement → acceptanceScenario）。
- 聚合 → 表 → 接口 / 事件的方向与归属能连成链：`tables[].aggregateId` 指向同 PBC 的聚合，
  `apis[].providerPbcId`、`eventSpecs[].producerPbcId` 指向真实 PBC。
- `traceLinks` 两端都写 ID 与类型，且两端对象都存在。


## GinCode 范围与规模诊断

这些诊断由 `scripts/validate_gincode.py` 确定性产生，和 AD 结构诊断分开。它们回答“这份设计是否适合在一个 EBC / 项目范围内交付”，不替代 DDD 评审。一次 Skill 运行只接受一个产品级 EBC；企业拥有多个 EBC 时，应拆成多个设计运行。

| code | severity | 判据 |
|---|---|---|
| `GINCODE_PROFILE_VERSION` | block | profile 不是 `gincode-profile/v1` |
| `GINCODE_SCOPE_INVALID` | block | `scope` 不是 `project` |
| `GINCODE_SCOPE_UNSUPPORTED` | block | 试图在一次 AD/AT 运行中使用企业级多 EBC 范围；当前运行只生成一个产品级 EBC |
| `EBC_IDENTITY_MISSING` | block | profile 没有 EBC ID、名称或产品价值 |
| `EBC_PROJECT_MULTIPLE` | block | 一次 project 运行声明了多个 EBC |
| `GINCODE_LIMIT_MUTATED` | block | 模型修改了固定的 PBC / 组件上限 |
| `PBC_LIMIT_EXCEEDED` | block | 一个项目超过 5 个 PBC |
| `PBC_LIMIT_REVIEW` | confirm | 一个项目正好有 5 个 PBC，需要边界复核理由 |
| `COMPONENT_OWNER_MISSING` | block | 独立交付组件没有唯一 owner PBC |
| `COMPONENT_OWNER_UNKNOWN` | block | 组件 owner 不在 PBC 清单中 |
| `PBC_COMPONENT_EMPTY` | block | PBC 没有可独立构建、发布和验收的组件 |
| `COMPONENT_COUNT_REVIEW` | confirm | 一个 PBC 有 5 个独立交付组件 |
| `COMPONENT_COUNT_CONFIRM` | confirm | 一个 PBC 有 6–9 个独立交付组件，必须解释独立交付必要性 |
| `COMPONENT_LIMIT_EXCEEDED` | block | 一个 PBC 有 10 个或更多独立交付组件 |
| `GINCODE_COUNT_MISMATCH` | block | profile 计数、PBC 检查计数与 AD 契约稳定 ID 清单不一致 |
| `GINCODE_DIMENSION_MISSING` | block | G、i、n、C、o、d、e 有一维没有对应设计视角 |
| `GINCODE_DIMENSION_UNBACKED` | block | profile 声明某维度为 `true`，但 AD 契约缺少该维度的真实设计对象（交叉核验不通过） |
| `GINCODE_PBC_CHECK_MISSING` | block | 某个 PBC 没有边界与交付组件检查记录 |
| `GINCODE_PBC_CHECK_INCOMPLETE` | block | PBC 检查缺理由，或 `level` 不在允许枚举内 / 与组件数量层级不一致 |
| `GINCODE_INPUT_INVALID` | block | profile / contract 不是合法 JSON 或文件不可读 |
| `AD_CONTRACT_INVALID` | block | AD 契约未通过 `validate_contract.py` 的 Schema 校验 |

`confirm` 不是通过；默认命令返回退出码 2，只有评审人明确允许继续时才使用 `--allow-confirm`。

验证器只按 `components[].ownerPbcId` 统计独立交付组件。它不把接口、事件、表、中间件、部署副本和端重复计数；独立发布的作业要作为组件登记。没有稳定 ID 或 owner 的对象先判阻断，不能靠名称猜归属。
