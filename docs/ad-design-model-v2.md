# 结构化设计模型 v2（ADContract）

Gitee #IL48ZS 第 1 阶段（T1）的落地说明：数据模型、稳定 ID、结构层校验与旧账本兼容。
本阶段不做生成、不做界面、不接 Agent；后续阶段在这份模型上追加，不另起一套存储。

## 1. 兼容原则

| 规则 | 说明 |
|---|---|
| 追加不替换 | `components` / `apis` / `events` / `entities` / `dependencies` / `confirmed*` / `extractedFrom` 的名称、JSON tag、语义一律不动；v2 各块平铺追加 |
| 全部 omitempty | 旧账本没有 v2 字段时，反序列化再序列化逐字节不变（`TestADContractV1JSONRoundTripIsByteIdentical`） |
| 不补造 | 旧契约读出的设计视图里，缺的块保持为空并在 `coverage.missing` 里列出；不按名字反推 PBC / 聚合（`TestADDesignViewDoesNotInventBlocks`） |
| 不自动升级 | 读取 v1（或没有 `schemaVersion`）不写回、不改写历史事实；只有落账内容里真的带 v2 各块时才写 `schemaVersion=2`（`ADSchemaVersionForWrite`） |
| 既有判定不变 | `ValidateADContract` / `BlockingADIssues` / `ConfirmedADContract` / `ResolveADStructure` 的行为对旧数据不变（golden：`internal/domain/testdata/ad_resolution_v1.json`） |
| 抽取不变 | `ExtractADStructure` 的识别规则未改；v2 只追加读取能力 |

## 2. schemaVersion 演进

- 当前写入版本：`ADContractSchemaVersion = 2`。
- `schemaVersion` 缺失（零值 0）与 `1` 一律按 v1 语义处理（`EffectiveADSchemaVersion`）。
- 高于 2 的版本判阻断 `SCHEMA_VERSION_UNSUPPORTED`：读取器不能按 v2 猜字段。
- 写：`ADSchemaVersionForWrite` / `StampADSchemaVersion` 只在「v2 各块非空」或「已 ≥2」时写 2。
  改名、改接口这类只动 v1 五块的保存不会顺手升级——升级是一次有意识的事实变更。
- 读：不升级、不回写。旧账本重放后结构与当年一致（`internal/store/ad_design_model_test.go`）。

## 3. 设计模型各块

完整字段与枚举见 [ad-design-model-v2.schema.json](ad-design-model-v2.schema.json)；Go 类型在
`internal/domain/ad_design_model.go`，与 schema 的字段集合由单测比对（多一个少一个都红）。

| 块 | 说明 |
|---|---|
| `requirements` / `actors` / `scenarios` / `businessRules` / `openQuestions` | 业务事实，带来源定位与认知状态 |
| `domains` / `subdomains` / `boundedContexts` / `contextMappings` | DDD 战略划分 |
| `pbcs` | 职责、边界、上下文归属、部署单元、依赖摘要 |
| `concepts` / `conceptRelations` | 四色语义（可空=待确认）、领域归属 |
| `aggregates`（含实体/值对象/命令/不变量/状态机/领域服务/领域事件） | 战术模型；顶层另有复用块 `valueObjects` / `commands` 等 |
| `components` / `datastores` / `middleware` / `deployments` | 资源，必须有主 |
| `apis` / `events` | v1 字段不变，追加 `id` / `direction` / 归属 / `consumers` / `version` / `schema` |
| `apiSpecs` / `eventSpecs` | 系统级归属记录：同一接口键可有多条，方向冲突在这一层判 |
| `tables`（含 `columns` / `indexes` / `constraints`）/ `indexes` / `constraints` / `migrations` | 物理模型，表必须落在聚合下 |
| `systemSequences` / `pbcSequences` | 时序，消息可 `ref` 到接口键或事件主题 |
| `useCases` / `activityFlows` / `acceptanceScenarios` | 用例与验收 |
| `traceLinks` | 追溯边：from/to 类型 + 稳定 ID |
| `decisions` | 设计决策记录（ADR）：四类关键决策、候选方案与取舍、受影响对象、取代关系（T10） |

通用元数据（`ADMeta`，平铺在各对象上）：`provenance`（`source_fact` / `derived` / `open_question`）、
`confidence`（0-1，0 表示没给）、`decisionStatus`（`proposed` / `confirmed` / `rejected` / `open`）、
`source`（文件 / 章节 / 锚点 / 引文 / `lineStart`+`lineEnd` 行号区间）、`version`。
行号区间是 T2 追加的可选字段（`omitempty`）：仅靠章节标题落不到「哪一行」，而「来源必须可定位」
要求在段落级别成立；旧账本没有这两个字段，往返字节不变。

## 4. 稳定 ID

- 规则：`大写前缀-至少两位序号`，例如 `REQ-001`、`ACT-01`、`PBC-01`、`AGG-001`、`API-01`、`EVT-01`、`TBL-01`、`AT-01`（验收场景）。
- 生成入口唯一：`ADStableID(prefix, seq)`；批量补号用 `AssignADStableIDs`，只补空 ID、跳过已占用。
- 序号来自对象在契约里的**位置**，不用随机数、时间戳或名字哈希：同一份输入重跑得到同一组 ID。
- 位置而不是名字：改名不该改变 ID 指向的对象；按名字排序会在改名时把后续 ID 全挪一遍。
- 前缀表见 `internal/domain/ad_design_ids.go`（活动流 `AF`、组件 `CMP`、实体 `ENT`、消息 `MSG`、
归属记录 `ASPC`/`ESPC`、决策 `ADR` 等）。同一个前缀在同类型内按顺序编号；不同类之间 ID 全局唯一。

## 5. 校验分层

`ValidateADContract` 保留原有判定（能否当契约）；`ValidateADDesignModel` 只做确定性结构判定，
产出 `DesignIssue{Code, Path, Severity, Text, Hint, Refs}`，按 code / path / text 稳定排序。
需要模型判断的规则（角色覆盖可疑、职责重叠、概念未落聚合等）不在本阶段。

| Code | 严重度 | 判据 |
|---|---|---|
| `SCHEMA_VERSION_UNSUPPORTED` | block | `schemaVersion` 高于当前支持 |
| `ID_MISSING` | block | 对象缺少稳定 ID |
| `ID_MALFORMED` | block | ID 不符合「前缀-序号」格式 |
| `ID_DUPLICATE` | block | 同一 ID 出现在多个对象（跨类型也算） |
| `REF_TARGET_MISSING` | block | 引用（actorId / pbcId / aggregateId / apiId / traceLink 端点等）指向不存在的对象 |
| `PBC_RESOURCE_NO_OWNER` | block | 组件 / 数据存储 / 中间件 / 接口归属记录既无 `ownerPbcId` 也无 `ownerComponentId` |
| `API_DIRECTION_CONFLICT` | block | 同一 method+path 出现方向相反的归属 |
| `EVENT_NO_PRODUCER` | block | 只有订阅记录、没有任何 pub 记录的事件主题 |
| `AGGREGATE_ROOT_MISSING` | block | 聚合没有根 |
| `TABLE_AGGREGATE_MISSING` | block | 表没有关联聚合 |
| `RELATION_ENDPOINT_MISSING` | block | 上下文映射 / 概念关系 / 时序消息 / 追溯边缺端点 |
| `AGGREGATE_ROOT_UNKNOWN` | warn | 聚合根写了但不在聚合内实体里 |
| `CONCEPT_COLOR_UNKNOWN` | warn | 四色取值不认识 |
| `INDEX_COLUMN_UNKNOWN` | warn | 索引引用表里没有的列 |
| `SEQUENCE_REF_UNKNOWN` | warn | 时序消息的 ref 对不上任何接口或事件 |
| `PBC_NO_RESPONSIBILITY` | warn | PBC 没有写职责 |
| `OPEN_QUESTION_BLOCKS_AUTHORIZATION` | confirm | 待确认问题被标记为阻止授权 |

落账侧：`confirm` 时先跑既有 `ValidateADContract`，再对 v2 契约跑 `ValidateADDesignModel`；
任一阻断都不落账，错误信息里带 code 与对象路径。v1 契约没有 v2 各块，确认行为不变。

## 6. 兼容读取（适配器）

`BuildADDesignView(c)` 返回 `ADDesignView`：

- `components` / `apis` / `events` / `entities` / `dependencies` 原样带过来；
- v2 各块按契约实际内容给出，旧契约时全为空；
- `coverage` 逐块给出 `count` / `present`，以及 `missing`（这些块没写 = 判不了）；
- `legacy=true` 表示这是 v1 语义的契约。

## 7. 回归断言

| 断言 | 位置 |
|---|---|
| 旧 JSON 往返字节不变（含 Normalize、RenderADContract） | `internal/domain/ad_design_model_test.go` |
| 旧 `Version.Structured` 重放结论与改动前一致（golden） | 同上，fixture 在 `internal/domain/testdata/` |
| 旧契约重放后仍是旧那份、不多出 v2 块 | `internal/store/ad_design_model_test.go` |
| 每个新增 code 一条正例 + 干净结构零诊断 | `internal/domain/ad_design_model_test.go` |
| 重复 / 缺失 / 悬空 ID | 同上 |
| schemaVersion 0/1/2 读写与更高版本阻断 | 同上 |
| schema 文件与 Go 字段集合一致 | 同上 |
