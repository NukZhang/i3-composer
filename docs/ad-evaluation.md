# AD 设计独立评测：记分卡、核对项与构建前置（P10）

对应 Gitee `#IL48ZS` T11。本阶段做**独立评测**：程序校验结构与引用、独立评审人核对业务
语义与 ADR、架构师不可自评放行；评测通过且不失效之后才能构建。

**不做**：构建后反查（T12）。**不改**：P4–P9 的校验规则、授权语义与工作台其它分区——
评测只读它们的结论，不另写一套判据。

T13 的三轮评测在本文件之外另有口径：案例登记、封存断言与跨轮比较见
[ad-eval-rounds.md](ad-eval-rounds.md)。T11 的记分卡、核对项与构建前置一个字没改，
T13 只在评测写入入口**增加**可选 `caseId` 的案例校验（没有 `caseId` 的请求照旧放行）。

代码位置：

| 件 | 位置 |
|---|---|
| 维度权重、核对项注册表、计分、阻断、失效、评审人独立性、构建前置（纯函数） | `internal/domain/ad_evaluation.go` |
| 评测事实 `ad.evaluation.recorded` 与重放投影 | `internal/store/ad_evaluations.go`，随 `store.Project` 一起算（非导出字段 `adEvals`，不进 `View` 的 JSON） |
| `GET/POST /api/artifacts/ad-evaluation` | `internal/bff/ad_evaluation.go` |
| 生成入口的评测判据 | `internal/wf/activities.go`（`ADGenerationBlock`）与 `internal/pipeline/pipeline.go`（`generationRefusal`） |
| 页面「评测」纯函数（原 `ADDesignPanel.vue` 已下线清理，现役 AD 工作台由 `PBCADPanel.vue` 等取代） | `web/src/adDesign.js` |

## 1. 记分卡：八个维度，权重固定

| 维度 key | 名称 | 权重 |
|---|---|---|
| `coverage` | 需求覆盖 | 20 |
| `strategic` | 战略设计 | 15 |
| `tactical` | 战术设计 | 15 |
| `pbc_independence` | PBC 独立性 | 10 |
| `interface_event` | 接口与事件 | 15 |
| `physical` | 物理模型 | 10 |
| `process` | 流程一致性 | 10 |
| `test_trace` | 测试追溯 | 5 |

合计 **100**（`TestADEvaluationWeightsFixed` 断言值与合计；维度 key 是页面与账本的稳定键，
不许改名——改了历史记录就对不上当前清单）。

## 2. 核对项全表（代码注册表 = 本表，测试逐项比对）

每条核对项有稳定 ID、所属维度、一句话判据、判定方式（`program` 程序判 / `review` 独立
评审人判）与证据来源。**`program` 项一律复用既有判据**：读哪条诊断写在「证据来源」列，
评测原样转述它的 code / path / text，不另写一套规则。

| ID | 维度 | 判据 | 判定方式 | 证据来源 |
|---|---|---|---|---|
| COV-01 | 需求覆盖 | 需求侧的业务事实对象（需求/参与者/场景/规则/待确认）都有格式合法的稳定 ID | program | 授权闸（ValidateADDesignModel）的 ID_MISSING / ID_MALFORMED / ID_DUPLICATE，路径限 requirements / actors / scenarios / businessRules / openQuestions |
| COV-02 | 需求覆盖 | 每条需求至少被一个用例或验收场景覆盖 | program | ValidateADDesignStage(E) 的 AT_REQUIREMENT_UNCOVERED |
| COV-03 | 需求覆盖 | 被业务规则引用的关键需求有验收场景覆盖 | program | ValidateADDesignStage(E)（ValidateATRequirements）的 AT_CRITICAL_REQUIREMENT_UNCOVERED |
| COV-04 | 需求覆盖 | 没有标记为阻止授权的未决问题 | program | 授权闸的 OPEN_QUESTION_BLOCKS_AUTHORIZATION |
| COV-05 | 需求覆盖 | 需求覆盖是否真的对上了 BRD 的业务目标与范围 | review | 评审人读 BRD 与 design.requirements / scenarios / acceptanceScenarios |
| STR-01 | 战略设计 | 领域、子域、限界上下文与上下文映射的引用全部闭合 | program | 授权闸的 REF_TARGET_MISSING / RELATION_ENDPOINT_MISSING，路径限 domains / subdomains / boundedContexts / contextMappings |
| STR-02 | 战略设计 | 每个子域有归属领域、每个 PBC 有归属限界上下文 | program | ValidateADDesignStage(B) 的 SUBDOMAIN_DOMAIN_MISSING / PBC_CONTEXT_MISSING |
| STR-03 | 战略设计 | 子域分类与上下文划分在业务上站得住（核心域没被拆错、没把技术组件当领域） | review | 评审人读 design.subdomains / boundedContexts / contextMappings 与 BRD |
| TAC-01 | 战术设计 | 每个聚合有归属 PBC 与聚合根 | program | ValidateADDesignStage(C) 的 AGGREGATE_PBC_MISSING，以及结构层的 AGGREGATE_ROOT_MISSING |
| TAC-02 | 战术设计 | 命令、不变量与状态迁移都回指业务规则 | program | ValidateADDesignStage(C) 的 INVARIANT_RULE_MISSING / STATE_TRANSITION_RULE_MISSING |
| TAC-03 | 战术设计 | 实体写了名字就有字段，生成得出领域结构 | program | 生成闸（CodegenBlockingADIssues 口径）的 ENTITY_FIELDS_MISSING |
| TAC-04 | 战术设计 | 聚合边界就是一致性边界（哪些不变量必须同事务成立、哪些走最终一致） | review | 评审人读 design.aggregates 与 decisions（aggregate_consistency） |
| ADR-01 | 战术设计 | 决策记录本身没有结构问题（ID、类别、状态、取代关系与已接受决策的取舍记录都成立） | program | ValidateADDecisions 的 ID_MISSING / ID_MALFORMED / ID_DUPLICATE / DECISION_AFFECTS_UNKNOWN / DECISION_SUPERSEDED_UNKNOWN / DECISION_INCOMPLETE / DECISION_STATUS_UNKNOWN / DECISION_KIND_UNKNOWN |
| ADR-03 | 战术设计 | 关键决策的取舍理由与后果站得住（回指需求或约束，后果说得清） | review | 评审人读 design.decisions（options / choice / rationale / consequences）与 BRD 的需求与约束 |
| PBC-01 | PBC 独立性 | 跨单元依赖只指向已登记单元 | program | 生成闸的 DEPENDENCY_UNREGISTERED；读不到单元登记时记 unknown（DEPENDENCY_REGISTRY_UNKNOWN 只提示） |
| PBC-02 | PBC 独立性 | 组件、数据存储与中间件都有归属 PBC 或组件 | program | 授权闸的 PBC_RESOURCE_NO_OWNER |
| PBC-03 | PBC 独立性 | PBC 按业务能力划分，没有跨 PBC 直写库或共享表 | review | 评审人读 design.pbcs / tables / datastores 与 decisions（pbc_boundary / data_ownership） |
| ADR-02 | PBC 独立性 | 四类关键决策（PBC 边界 / 聚合一致性 / 同步异步 / 数据所有权）覆盖无缺口，且没有跨 PBC 数据所有权冲突 | program | ADDecisionCoverageOf 的 DECISION_PBC_BOUNDARY_MISSING / DECISION_AGGREGATE_CONSISTENCY_MISSING / DECISION_SYNC_ASYNC_MISSING / DECISION_DATA_OWNERSHIP_MISSING / DECISION_DATA_OWNERSHIP_CONFLICT |
| API-01 | 接口与事件 | 每条接口都标了南北向或东西向 | program | ValidateADDesignStage(D) 的 API_DIRECTION_MISSING |
| API-02 | 接口与事件 | 同一接口键方向不冲突，每条订阅都有发布方 | program | 授权闸的 API_DIRECTION_CONFLICT / EVENT_NO_PRODUCER |
| API-03 | 接口与事件 | 接口与事件写得出来（DTO、错误码含义唯一、事件有方向） | program | 生成闸的 API_DTO_MISSING / API_ERROR_CODE_DUPLICATE / API_ERROR_MEANING_CONFLICT / EVENT_DIRECTION_MISSING |
| API-04 | 接口与事件 | 接口与事件的语义覆盖了跨 PBC 协作与外部集成 | review | 评审人读 design.apis / apiSpecs / events / eventSpecs 与 decisions（sync_async） |
| PHY-01 | 物理模型 | 每张表关联聚合，且表的 PBC 与聚合的 PBC 一致 | program | 授权闸的 TABLE_AGGREGATE_MISSING 与 ValidateADDesignStage(D) 的 TABLE_PBC_MISMATCH |
| PHY-02 | 物理模型 | 表的列、索引与约束引用都能解析 | program | 授权闸的 REF_TARGET_MISSING / INDEX_COLUMN_UNKNOWN，路径限 tables |
| PHY-03 | 物理模型 | 物理模型与数据所有权、迁移与容量约束相符 | review | 评审人读 design.tables / columns / indexes / migrations 与 decisions（data_ownership） |
| PRO-01 | 流程一致性 | 系统时序与域内时序的消息端点与引用都解析得到 | program | 授权闸的 RELATION_ENDPOINT_MISSING / SEQUENCE_REF_UNKNOWN，路径限 systemSequences / pbcSequences |
| PRO-02 | 流程一致性 | 追溯边的两端都指向已登记对象 | program | 授权闸的 REF_TARGET_MISSING / RELATION_ENDPOINT_MISSING，路径限 traceLinks |
| PRO-03 | 流程一致性 | 时序与活动流跟业务流程一致（步序、参与者、同步异步） | review | 评审人读 design.systemSequences / pbcSequences / activityFlows / useCases |
| TST-01 | 测试追溯 | 每条验收场景都回指需求与用例 | program | 授权闸（ValidateATCoverage）的 AT_SCENARIO_NO_REFERENCE |
| TST-02 | 测试追溯 | 四类高风险适用时都有场景覆盖或写法完整的 waiver | program | ValidateATRisks 的 AT_HIGH_RISK_UNCOVERED / AT_WAIVER_KIND_UNKNOWN / AT_WAIVER_REASON_EMPTY |
| TST-03 | 测试追溯 | 追溯表每一行的用例、场景与资源列都没有缺口 | program | ATTraceRows：任一行的 gaps 非空即不通过 |
| TST-04 | 测试追溯 | 验收场景真的验到了业务结果（断言可核对，不是复述步骤） | review | 评审人读 design.acceptanceScenarios 与 BRD 的验收口径 |

共 32 条：program 23 条、review 9 条（每个维度至少一条 program 与一条 review，
`TestADEvaluationCheckRegistryStable` 断言）。改任何一条都要同步改这张表：
`TestADEvaluationDocMatchesRegistry` 解析本表逐项比对（ID / 维度 / 判定方式 / 证据来源），
两处不一致直接红。

### ADR 核对项为什么挂这两个维度

ADR（设计决策记录）在 T10 只产出 warn 级诊断，Issue 原文的八维权重又写死了，所以不新增
维度，把三条 ADR 核对项挂到它们语义所属的已有维度：

| 核对项 | 维度 | 为什么归这里 |
|---|---|---|
| ADR-01 | 战术设计（`tactical`） | 它判的是决策记录本身写没写全（ID、类别、状态、取代关系、已接受决策的候选方案与取舍理由）。这些字段里最重的一条是「为什么选这个聚合边界与一致性口径」，属战术设计。 |
| ADR-03 | 战术设计（`tactical`） | 评审人核对取舍理由与后果，读的同样是 `decisions` 里的战术取舍；放在这里与 TAC-04（聚合边界就是一致性边界）成对：一条程序、一条评审。 |
| ADR-02 | PBC 独立性（`pbc_independence`） | 四类关键决策里，`pbc_boundary`（边界归谁）与 `data_ownership`（数据归谁）就是独立性的内容；`aggregate_consistency` 与 `sync_async` 是跨 PBC 协作的另外两面。挂一处而不是拆四处，避免同一处缺口在页面上变成四个红点。 |

**为什么 ADR-02 把覆盖缺口升级成阻断**：P9（`docs/ad-design-decisions.md`）留过口子——
「把覆盖缺口升级为阻断留给 P10/P11 的口径」。T11 的口径是「关键决策未知阻止授权」：
一份说不出 PBC 边界与数据归属的设计，即使别处都合格也不该拿去构建。升级写在核对项的
`ForceBlocking` 上，**不动诊断本身的 severity**——确认闸、授权闸仍按 warn 不拦，改诊断会
让 T10 的「warn 不拦」一起失效。

ADR-01 与 ADR-02 共用一个来源（`adEvalSourceDecisions` = `ValidateADDecisions` +
`ADDecisionCoverageOf().Issues`），靠各自的 `Codes` 分流：结构类 code 只进 ADR-01，
覆盖与冲突类 code 只进 ADR-02。

## 3. 三态与不适用

| 判定 | 含义 | 计分 | 谁能给 |
|---|---|---|---|
| `pass` | 通过（判据无命中，或有明确证据） | 进分子 | 程序 / 评审人 |
| `fail` | 不通过，必须带证据（诊断 code/path/text 或缺失对象 ID）与问题对象 | 0 分 | 程序 / 评审人 |
| `unknown` | 未核实（判不了）：**计 0 分**，出现在未核实清单里 | 0 分 | 程序 / 评审人 |
| `na` | 不适用，**只有 review 项**能判，且必须由评审人写理由 | 不计入有效项 | 仅评审人 |

硬规则：

- `program` 项判 `na` 是不成立的（请求层直接拒：`EVAL_NA_FORBIDDEN` 已并入 `EVAL_VERDICT_INVALID`
  的口径——程序项提交 `na` 与提交任意非法判定同样被拒）。程序项也不接受评审人提交的判断，
  提交了只回一条提示（`EVAL_PROGRAM_VERDICT_SUBMITTED`），结论仍由服务端跑。
- `unknown` **不得计分**：它不进分子，但仍占分母（有效项 = 非 `na`）。这就是「未核实不得分」。
- 「块没写」与「块写了但没有需要判的对象」要分清：读不到证据（没有需求所以追溯表判不了、
  读不到单元登记所以跨单元依赖判不了）记 `unknown`；判据逐条跑过且无命中才记 `pass`。
  这两者的分界写在每条核对项的 `Unjudged` 钩子里（`internal/domain/ad_evaluation.go`）。
- 不通过必须带证据：原因与证据/问题对象缺一个都不落记录（`EVAL_EVIDENCE_MISSING`）。

### 问题对象怎么取（`objects`）

`objects` 是「这条判定该由谁负责」的那一列，给的是**稳定 ID**（`TBL-001`、`PBC-001`），
拿不到 ID 时给**可复核的定位**（`atWaivers[0]`、`traceLinks[2]`），不留空：

1. 诊断自带 `Refs` 且其中某一项**在契约里真实存在**（`ADIDSet` 命中、形状合法）→ 直接用；
2. 否则沿诊断路径逐段往下，取**最长且真实存在**的对象前缀（`adDesignObjects` 里有
   这一段），再用它查 ID：`tables[0].aggregateId` → `tables[0]` → `TBL-001`，
   `tables[0].columns[1].name` → `tables[0].columns[1]` → `COL-002`，
   `decisions[0].affects[0]` → `decisions[0]` → `ADR-001`。
   **判「存在」不看形状**：`affects[0]`、`requirementIds[0]` 这类字符串数组下标与对象段
   形状一模一样，只看形状会把对象链带进不存在的对象里，最后既查不到 ID、给出的定位
   也不是负责的那个对象。对象路径与 ID 的对应关系复用 `adDesignObjects`（确认保护与
   差异预览用的同一份），不另写下标解析；
3. 查不到 ID 的对象（豁免没有稳定 ID、追溯边本身没有 ID）→ 给对象路径定位本身；
   整条路径上一个对象都不存在（`atWaivers[1].reason`）→ 给最靠外的那一段定位
   （`atWaivers[1]`），同样不留空。

两条边界值得写清：类别名（`permission`）、接口键（`POST /api/accept`）**不是**问题对象，
即使诊断把它们塞进了 `Refs` 也不采信；指向不存在目标的 `Refs`（`UC-999`）同理，回落到
路径解析——否则「问题对象」列会出现一个点不开、也对不上任何东西的值。

## 4. 计分、排除与通过判定

```text
维度得分 = 维度权重 × (该维 pass 项数 / 该维有效项数)     有效项 = 非 na 的项
总分     = Σ 维度得分                                     展示保留两位小数
整维全 na → 该维记 0 分并标 excluded                      总分因此达不到 90
```

- 分数**不做四舍五入到刚好 90 的把戏**：判定用未取整的 `TotalRaw`。展示值是
  `math.Round(x*100)/100`；`89.995` 展示成 `90.00` 但判定不通过（`TestADEvaluationScoreBoundary`）。
- **评分精度 6 位小数**（Gitee #IL48ZS P10-b）：`Weight` / `Score` / `TotalRaw` 在
  `BuildADEvaluation` 里量化到 6 位小数（`math.Round(x*1e6)/1e6`），再参与落账与展示。
  这不是显示口径，是**账本可逆性**要求：评测事实的哈希按 payload 计算，而状态组件会把
  浮点数按 6 位小数重编码（见第 10 节）。量化发生在计分之后、`Total` 取两位小数之前，
  判定仍用未取整的 `TotalRaw`；1e-6 以下的差别不改变任何结论（通过线是 90）。
- 整维全部 `na` 时该维记 0 分并标 `excluded`——这是有意的：判不了的维度不能靠别人补分。
- 通过条件是四条同时成立：

  1. `TotalRaw ≥ 90`；
  2. 零阻断；
  3. 零未核实（所有 `unknown` 都必须有人给结论）；
  4. 评审人签名齐全且独立。

  缺任一条都不通过，`reasons` 逐条写清是哪一条（`EVAL_SCORE_BELOW` /
  `EVAL_BLOCKING_ITEMS` / `EVAL_UNKNOWN_ITEMS` / `EVAL_REVIEWER_*`）。
- 阻断不能用总分抵消：100 分带阻断照样不通过。阻断来源有三处：
  program 项命中的阻断级诊断（沿用 `GateBlockingIssues(ADGateCodegen)` 与
  `CodegenBlockingADIssues` 的口径）、review 项里评审人标为阻断的问题，以及核对项自己
  声明升级的阻断（`ForceBlocking`，当前只有 ADR-02：四类关键决策缺口——诊断本身仍是
  warn，确认闸与授权闸照旧不拦，见第 2 节末尾）。
  **没有对应计分项的阻断照样拦**（例如某个 block 级诊断没有被任何核对项认领）——
  否则「把阻断挪到没人认领的代码上」就是一条绕过路径。

## 5. 评审人独立性与证据留痕

一条评测记录必带：案例 ID、AD 版本与结构摘要（`ADStructureDigest`）、AT 版本与摘要、
BRD 版本与摘要、有效授权的 GrantID 与摘要、specVersion、模型名、设计运行 ID、
技能版本与摘要（后四项读不到时为空——判不了，不编默认值）。

评审人记录：席位（会话角色）、签名状态、时间、逐项判断（判定 / 理由 / 证据引用 /
问题对象 / 修正结果）。姓名目前留空：会话里还没有主体名（#15 未落地），能确认的最小
事实是「这是一个已签名的人类席位」。

拒绝的四种情况（各有稳定 code）：

| code | 含义 |
|---|---|
| `EVAL_REVIEWER_MISSING` | 没有评审人 |
| `EVAL_REVIEWER_NOT_SIGNED` | 不是已签名会话 |
| `EVAL_REVIEWER_SEAT_INVALID` | 席位不是 BA / PA / DA / SA |
| `EVAL_REVIEWER_NOT_INDEPENDENT` | 评审人等于设计运行的归口 Agent，或等于 `x-architect` |

**架构师不可自评放行**：设计运行记录读不到时也按 `x-architect` 兜底——AD 本来就归
x-architect，只看运行记录会让这条判定在旧账本上等于没有。

## 6. 失效（stale）规则

评测绑定四份摘要，任何一份与当前不一致即失效；记录本身一个字不改（读时判定）：

| code | 绑定的是 | 什么时候变 |
|---|---|---|
| `EVAL_STALE_AD` | `ADStructureDigest`（与授权同一函数） | 结构内容改了（含编辑落新版本） |
| `EVAL_STALE_AT` | AT 正文摘要（`RenderATFromDesign` 的 sha256） | 验收场景 / 追溯 / waiver 改了 |
| `EVAL_STALE_BRD` | BRD 正文摘要 | 需求来源换了稿 |
| `EVAL_STALE_AUTHORIZATION` | 授权内容摘要 + GrantID | 撤销后重新授权、或授权内容变了 |

读不到当前值（例如 BRD 那一本账读不到）同样算失效，`detail` 写「判不了」——缺比对证据
不判绿。评测时本来就没有授权（先评后授）时不判授权失效：那不是「变了」，是「当时不需要」。

失效记录**不得作为构建依据**，而且**不回头采用更早的记录**：旧记录在失效那一刻就不再是
对当前内容的背书，翻出它等于让「改完之后还能用旧评测」成真。

## 7. 构建前置与迁移

`domain.ADEvaluationBuildGate` 是唯一判据，BFF / Workflow / pipeline 都调它：

| 结论 | code | 说明 |
|---|---|---|
| 没有记录 | `AD_EVALUATION_REQUIRED` | v2 设计还没评过 |
| 最后一条失效 | `AD_EVALUATION_STALE` | 并逐份点名 `EVAL_STALE_*` |
| 最后一条不通过 | `AD_EVALUATION_BLOCKED` | 分数 / 阻断 / 未核实 / 评审人 |

`ADGenerationGate` 把授权与评测合在一处、按固定顺序判（先授权，再评测）：没有授权就没有
可评测的对象；拼错一处就会出现「BFF 拦、Workflow 放」。三个调用点：

- `internal/bff/ad_evaluation.go`（写记录时先跑程序项与独立性）；
- `internal/wf/activities.go` 的 `GenArtifacts` / 收敛：在授权闸之后、产出第一个制品之前拦；
- `internal/pipeline/pipeline.go` 的 `generationRefusal`：执行侧用上游给的同组证据再判一次。

**迁移取舍**：v2 设计（`schemaVersion ≥ 2`）**必须**评测；旧五块契约（0/1）**不新增要求**。
理由：旧单元的构建路径本来就不经过 v2 判据，一刀切会让所有存量单元一夜无法构建，而它们
没有可评的对象（v2 各块为空，评测只会得到一串「判不了」）。用户提议的这条分界成立，本阶段
按它落地：`ADEvaluationRequired(c)` 只看 `EffectiveADSchemaVersion(c) >= 2`，没有结构时也不适用
（由授权闸说「没有可授权的对象」）。

**口径变更对现有测试的影响**：`TestGenArtifactsRecordsStructuredATNote` 这类「授权后直接生成」
的用例按新口径更新——补一条通过且摘要一致的评测事实，而不是放宽判据。「无评测被拦」由
`internal/wf/ad_evaluation_test.go` 单独守。

## 8. HTTP 面

### GET `/api/artifacts/ad-evaluation?pbc=<unit>`

读当前单元的评测视图。服务端算，页面不自己推分。

| 字段 | 说明 |
|---|---|
| `available` / `reason` | 有没有可评测的对象；没有时页面显示「判不了」而不是 0 分 |
| `checks` / `dimensions` | 固定核对项清单（ID / 维度 / 判据 / 判定方式 / 证据来源）与维度权重 |
| `record` / `history` | 最新一条评测与全部历史（账本顺序，旧的仍可读） |
| `items`（在 `record` 里） | 逐项判定 / 证据 / 扣分 / 问题对象 / 修正结果 |
| `total` / `totalRaw` / `dimensions[].score` | 展示分与判定分；每维 `passed` / `effective` / `excluded` |
| `blocking` / `unverified` | 阻断清单与未核实清单 |
| `gate` | 「现在能不能构建」：`applicable` / `passed` / `block` / `stale` / `detail` |
| `summary` | 一句话结论（横幅直接显示） |
| `judgments` / `unjudged` | 下一次提交要填的 review 项现状与未给结论的项 |
| `etag` | 写接口的前置条件（版本号@结构摘要#评测写次数） |
| `canReview` / `reviewBlocked` | 当前会话能不能落记录；不能时写清原因 |

单元不存在 / 未登记 → **404**；没有结构或旧五块契约 → **404** 并说清是哪一种（判不了，
不返 0 分视图）。未签名会话 → **403**。

### POST `/api/artifacts/ad-evaluation?pbc=<unit>`

评审人落一条记录。请求体只带**判断**：

```json
{
  "caseId": "case-001",
  "note": "第二轮复核",
  "expected": "1.0.2@ab12cd34ef56#0",
  "judgments": [
    { "checkId": "STR-03", "verdict": "pass", "reason": "子域与上下文划分与 BRD 一致",
      "evidence": ["design.subdomains", "brd.md §3"] },
    { "checkId": "PHY-03", "verdict": "na", "reason": "本单元不建独立物理表" }
  ]
}
```

不接受请求体自报分数、自报摘要、自报独立性、自报评审人：这些都从服务端读（会话角色 +
签名状态、账本里的结构 / AT / BRD / 授权、既有判据跑出来的程序项）。请求不成立（不认识的
核对项、非法判定、不适用缺理由、不通过缺证据）→ **400** 并点名 code 与路径，不落事实。
CAS 冲突 → **409**。成功 → **201**，回 `id` / `total` / `passed` / `blocking` / `unverified` / `reasons`，
外加 T13 的 `case`（一句话：属于哪个案例、是不是盲测、是不是回归）、`round` /
`regressionOf` / `caseVersion` / `caseKind` / `caseTuned`。

T13 起，`caseId` **可选**但语义变了：

- 不写 `caseId`：照旧落记录（T11 兼容），但记录上显式写「不算盲测、不参与跨轮比较」；
- 写了 `caseId`：案例必须先登记，否则 400 `EVAL_CASE_NOT_REGISTERED`；盲测但已用过 400
  `EVAL_CASE_BLIND_TUNED`；盲测绑定的 BRD 不是案例封存的那一份（或绑定为空、判不了）则 400
  `EVAL_CASE_BRD_MISMATCH`；模型 / Skill / spec 与登记不一致又没写 `regressionOf` 则 400
  `EVAL_CASE_REGRESSION_REQUIRED`；`regressionOf` 指不到同案例的旧记录则 400
  `EVAL_CASE_REGRESSION_UNKNOWN`。这几条只挂在评测写入上，不碰确认 / 授权 / 构建。

记录只追加：重评就是再 POST 一次，旧记录仍可读、可比较（`history`）。

## 9. 本阶段没验证的

- **没有真实模型凭据**：所有案例都用夹具（`cleanDesign`、`atConfirmedContract` 与 BFF 的
  `adV2Design`），生成质量判不了。评测证明的是「编排、判据、独立性、失效与构建前置的形状
  正确」，不是「模型写得好不好」。
- **T12 构建后反查**不在这里：评测不读构建产物、不核对测试执行证据。
- **T13 三轮评测**：本文件只写 T11 的记分卡；案例登记、封存断言、轮次表与回归要求见
  [ad-eval-rounds.md](ad-eval-rounds.md)。
- **评审人是真人**这一点只能靠签名会话与席位证明，姓名留空（会话主体名 #15 未落地）。

## 10. 数值精度与账本可逆性（P10-b）

评测记录是账本上第一条带「除不尽小数」的事实：单项权重 = 维度权重 / 有效项数，
例如战术设计 10 分、有效项 3 条，权重就是 `3.3333333333333335`。

**事故**：落一条这样的评测，接口回 201、总分与结论都算对了，随后任何一次读账都报
`事实被篡改：acceptance seq=4 hash 不符`——`/api/artifacts/ad-evaluation`、`/api/units`、
页面首屏全部读不出来。不是评测算错了，是账本被一次**合法的写入**读坏了。

**机制**：`hashFact` 按 payload 的规范化 JSON 算哈希，读回时再算一遍，两次必须逐字节相同。
状态组件并不按字节保存 JSON，它会把数值重新序列化，浮点数按十进制保留 6 位小数：

| 写入值 | 读回值 |
|---|---|
| `3.3333333333333335` | `3.333333` |
| `97.66666666666667` | `97.666667` |
| `0.30000000000000004` | `0.3` |
| `1e-7` | `0` |
| `12345678901234567`（整数） | `12345678901234568`（整数，按 float64 改写；规范化后两边相同） |
| `-0.0` | `0`（符号丢失） |

（实测环境：本机 dapr 1.19.2 + `state.redis`，同一套 sidecar、同一组组件配置。）
写入时哈希按全精度算，读回时值变了，哈希自然对不上；`loadChain` 按设计把「哈希不符」
判成篡改，于是整本单元账不可读。P10 之前没有哪条事实带这种数（分数都是整数、时间戳是
字符串），所以一直没暴露。这不是评测独有的问题：**任何带除不尽小数的事实都会中**。

**修法（两层，都不放宽校验）**：

1. **评测侧量化**（`domain.BuildADEvaluation`）：`Weight` / `Score` / `TotalRaw` 构造时
   量化到 6 位小数。结果稳定、可读、可核对，判定口径不变（见第 4 节）。
2. **账本侧写入口自检**（`store.verifyLedgerNumbers`）：`writeFact` 落链前检查 payload 里
   每个数值「按 6 位小数重编码后能否读回同一个 float64」，不能就报
   `store: 数值在账本上不可逆`，点名事实类型、字段路径、写入值与读回值。
   这样别人再写小数时是**当场 400**，而不是先落链再把账读坏。

取舍：

- 没有改 `hashFact` / `loadChain` 的任何一行，哈希校验一个字都没放宽——把「hash 不符」
  降级成警告等于拆掉账本防篡改，明确不做。
- 自检**只在写路径**（`writeFact`）跑，`Load` 不自检：旧账本里的历史事实（seed、BRD、
  制品、授权、评测）照常可读，不会被新规则二次伤害
  （`TestLoadDoesNotRejectHistoricUnsafeNumbers` 钉住这一条，并确认篡改仍然报错）。
- 只量化评测这一侧的产出（方向 B），其余载荷靠自检兜底（方向 A）：量化别人算出来的值
  等于替它改口径，而自检能让它立刻知道自己写了个存不住的值。
- 判据用「读回后是否同一个 float64」，不看字面量写法：整数（含超过 2^53 的大整数）在
  状态组件里原样保留，哈希又按 float64 规范化计算，两端落在同一个值上，所以放行。

**其它可能触发的位置，逐条核对**：

| 位置 | 结论 |
|---|---|
| `ADEvaluation.Dimensions[*].Weight/Score`、`Total/TotalRaw` | 已量化（本节第 1 条） |
| `ADMeta.Confidence`（0–1） | 由人/抽取写入，是普通短小数（如 `0.6`），6 位内可逆；即便写出更长的值，写入口会当场拒绝并点名 |
| `ContextAssembly.Budget.Used`（`used/4000`） | 分母是常数 4000，分子是整数，任何分子都得到 6 位内可逆的值（穷举 0–20000 全通过） |
| `EvalCase.Score`（`/api/agents/{id}/cases`） | 调用方给的分值，页面传的是 `0.96` 这类两位小数；异常精度由写入口拒绝 |
| `domain.KB.Thr/Recall/MRR/Faith/Cite` | 种子与配置里是两位小数（`0.7`、`0.93`…），6 位内可逆 |
| `store.Anno` / `AnnoLine` 坐标 | 落链前已用整数端点按 `1e6` 取整（`setPrototypeBox`、`decodePrototypeLine`），本来就是 6 位小数 |
| `ADStructureDigest` 等摘要 | 输入是设计结构与正文（字符串、整数），`RenderADContract` 输出整数字段与字符串；摘要本身是 `sha256:` 字符串，不经过数值重编码 |

**本机判不了的**：仍没有真实模型凭据——这一条与评测质量无关，本节说的是「账本写入的
可逆性」。真实环境的三步验证（确认结构 → 落评测 → 连读三次账）见 PR 描述。
