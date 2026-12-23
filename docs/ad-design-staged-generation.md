# 分阶段架构设计生成（T3 后半）

Gitee #IL48ZS 第 4 阶段（本单 P4）的落地说明：一次设计运行、六个阶段（A–F）、
阶段闸与有界定点修正、Workflow 编排与取消/恢复/换版保护。**不做工作台界面（P8）、
不做授权账本（P6）、不做评测（P10）。**

## 1. 与「单次 AI 草稿」的区别

仓库里现在有两条生成 AD 的路径，别把它们混成一条，也别删旧的那条：

| | 单次 AI 草稿 | 分阶段设计（本阶段） |
|---|---|---|
| 入口 | `POST …/artifacts/ad/ai-draft`（`internal/bff/ai_draft.go`） | `POST /api/projects/{id}/design/runs` |
| 形态 | 一次模型调用出一版 **Markdown** 草稿 | A–F 逐阶段生成，产出 **结构化 ADContract 快照** |
| 校验 | 生成后做正文可用性检查 | 每阶段跑确定性校验闸，不过就停，不进入下一阶段 |
| 落账 | `artifact.drafted`（单元账本） | `ad.design.*`（projects 账本） |
| 失败 | 不落账，只回报原因 | 保留「已完成阶段产物 + 失败阶段诊断」，状态 `blocked` |
| 取消/恢复 | 无 | 可取消；可从 blocked 的那个阶段重试 |

旧路径是历史功能，保持原样；两边的派单都走 `domain.WorkerForArtifact`（AD → `x-architect`）。

## 2. 一次设计运行固定什么

`ad.design.run.started` 的载荷（`domain.ADDesignRun`）固定：

| 字段 | 含义 |
|---|---|
| `runId` | 稳定编号：`adrun-` + `sha256(项目\|BRD版本\|范围)` 前 12 位。同一输入复用同一次运行 |
| `projectId` / `scope` | 范围取 `system` / `revise` / `pbc:<id>` |
| `brdVersion` / `brdDigest` | 输入快照：版本号 + 正文 sha256（`domain.ADBRDDigest`） |
| `specVersion` | 设计规范版本，当前 `ad-spec-2026-12-1` |
| `schemaVersion` | 目标 Schema 版本（= `ADContractSchemaVersion`，当前 2） |
| `agentId` / `model` | 归口员工（`x-architect`）与本次模型名；模型未知时留空表示判不了 |

BRD 只摘要正文，不掺版本号：同一份稿子换标签不算输入变化；正文改一个字就要作废。

## 3. 六个阶段

阶段登记处只有一处：`internal/domain/ad_design_run.go` 的 `adDesignStageSpecs`。

| 阶段 | 调模型 | 提示模板版本 | 必产块（空即 block） | 必须保留的更早阶段块 | 修正轮上限 |
|---|---|---|---|---|---|
| A BRD 归一 | 否 | `a-2026-12-1` | `requirements` | — | 0 |
| B 战略模型 | 是 | `b-2026-12-23-3` | `subdomains` `boundedContexts` `pbcs` | `requirements` | 2 |
| C 战术模型 | 是 | `c-2026-12-22-1` | `aggregates` | `requirements` `pbcs` | 2 |
| D 技术投影 | 是 | `d-2026-12-23-6` | `tables` `apis` | `requirements` `pbcs` `aggregates` | 2 |
| E AT 推导 | 是 | `e-2026-12-23-1` | `useCases` `acceptanceScenarios` | `requirements` `pbcs` `aggregates` `tables` | 2 |
| F 整体收敛 | 是 | `f-2026-12-20-5` | `decisions`（四类关键决策覆盖无缺口） | `requirements` `pbcs` `aggregates` `tables` `useCases` | 2 |

每个阶段另有输入/输出 Schema 标识（`ad-stage-<阶段>-input/v1`、`-output/v1`），随阶段事实落账。
`domain.ADDesignMaxFixRounds = 2`。

A 阶段不调模型：它直接复用 `ParseBRDFacts` + `ValidateBRDSources`（T2），由确定性解析产出
业务事实五块。T2 的 `BRD_DOCUMENT_EMPTY` 等警告也随 A 阶段事实落账。

B–F 阶段提示词附带「输出字段契约」：逐块列出允许块的精确 JSON 字段名（以结构体 json tag 为准）、
类型、必填/可选、合法枚举、引用与嵌套结构，并由单测核对「提示字段集合 == 允许块结构体字段集合」。
定点修正请求另附 `fieldContracts`，按 issue code / 路径挑出与本轮诊断相关的字段契约，且只限本阶段允许块。

### 3.1 模型输出 JSON 解析与有界格式重问

真实模型在大型阶段（如 D 技术投影）可能返回被截断/串坏的 JSON（实测出现结果只剩后半段、
`output_tokens` 异常偏高、`stop_reason=end_turn` 但内容从字段中间开始），也可能在 JSON 前后
加说明文字或围栏。处理口径写入 `internal/bff/design_model.go`：

- **解析**：先剥离完整 Markdown 围栏，再从第一个 `{` 用 `json.Decoder` 解码**第一个完整 JSON 值**，
  允许尾部带说明文字（不再用「首个 `{` 到末个 `}`」切片，避免把尾部说明里的大括号吞进来）。
  解析失败给出具体诊断：JSON 语法错误字节位置或「不完整/可能被截断」，以及截断到 ≤200 字的
  尾部片段；不把整段输出写进错误或账本。
- **有界重问**：单次阶段调用在「输出不是合法 JSON」或 CLI 返回 `ErrOutputTruncated`
  （`stop_reason=max_tokens`）时自动重问，最多 **3 次尝试**（首次 + 2 次重问）；每次重问在原任务后
  明确追加「上一次回答不是合法 JSON（原因：…），只输出一个合法 JSON 对象，不要解释/围栏/多个对象，
  JSON 保持紧凑不复述已有快照块，只写必要对象并满足本阶段字段契约」。修正轮（`Attempt>0`）同样适用。
- **精简提示**：B–F 阶段系统提示新增「输出保持精简」硬性约束（紧凑 JSON、不复述已有快照块、每块只写
  必要对象），D 阶段任务另加强调；为同步这次提示词变化，`ADStagePromptVersionB–F` 升至
  `*-2026-12-20-2`，技能版本升至 `1.0.2`（摘要 `sha256:66a209c5ea370c59`）。
  CLI 后端不读取 `designStageMaxTokens`；HTTP 后端仍按 8192 token 预算并在 `finish_reason=length`
  时返回 `ErrOutputTruncated`。
- **可审计**：`ADStageOutput.Attempts` 返回本次调用的尝试次数，阶段事实新增
  `modelAttempts`（首次、格式重问与定点修正调用之和；`omitempty` 兼容旧账本），`tokens` 为
  全部尝试累计；失败时 `ADStageModelFailure` 带走尝试次数与累计 tokens，`DESIGN_MODEL_FAILED`
  诊断文本包含尝试次数与累计消耗，阶段失败事实同样落 `modelAttempts`/`tokens`。
  到上限仍失败才落 `blocked`，不无限重试，也不把截断内容当成功。

### 3.2 阶段 D/E/F 的输出契约与收口闸（GinSpace 返工轮）

真实模型在 GinSpace 园区版设计上暴露的评测缺陷（评测首轮 72.50 分、122 处阻断）
定位为提示契约与阶段收口缺口，做了以下有限修复（不改确定性判据本身、不改评测权重）：

- **D 技术投影**：输出字段契约把 `request`/`response` 标为必填；阶段任务要求每条接口
  写清入参/出参摘要与错误码、`providerComponentId` 必须归属 `providerPbcId`、消费者列全、
  每个 PBC 至少一条对外接口或事件、表写约束与索引且迁移覆盖全部表、时序消息 `ref`
  必须严格引用已登记接口键或事件主题（多角色流程逐步写出参与者与顺序）。阶段 D 校验
  新增两项阻断：接口入参/出参都为空报 `API_DTO_MISSING`；结构层的
  `SEQUENCE_REF_UNKNOWN` 在 D 阶段提升为 block，由有界修正轮改对。
- **E AT 推导**：任务要求每条需求同时补资源追溯边（requirement/useCase/acceptanceScenario
  → aggregate/table/api），并对四类高风险给出可核对断言：权限/租户隔离、每条终态状态迁移
  （写明迁移 ID 或终态名称）、幂等/重复提交、异步/重试/补偿（场景文本与 Then 断言词）。
- **F 整体收敛**：`decisions` 进入 F 的允许块并列为必产块。F 阶段按四类关键决策
  （`pbc_boundary` / `aggregate_consistency` / `sync_async` / `data_ownership`）补齐覆盖；
  每条决策要求 `status=accepted`、`options`≥2、`choice`、`rationale`、`consequences`、
  `affects`（只写真实 ID）。`ValidateADDecisions` 与 `ADDecisionCoverageOf` 的覆盖缺口在
  F 阶段提升为 block，交给有界修正轮；`decisions` 合并按 ID 合并并保护已确认决策，
  不因一次修正丢掉既有决策。输出字段契约新增 `ADDecision` / `ADDecisionOption`。
  `openQuestions` / `traceLinks` / `activityFlows` 在合并时按 ID（追溯边按四元组）并集保留既有对象，
  并过滤端点已不存在的悬空旧边，防止「补齐」只输出增量子集时覆盖 E/A 阶段已有产物。
- **ID 集合与决策 affects**：`adAllIDs` 补齐 `apiSpecs` / `eventSpecs` 的稳定 ID；`ValidateADDecisions`
  的 `affects` 允许已登记的接口键（`METHOD 路径`），与四类覆盖判定口径一致。
- **版本**：D/F 提示模板升至 `*-2026-12-20-5`（E 为 `-4`，B/C 未改），技能版本升至 `1.0.5`
  （摘要 `sha256:4fb4e956683ae41f`），同步 `references/stages.json`、`examples/contract-min.json`
  与 `internal/seed/agents.json`。

## 4. 阶段闸判什么

`domain.ValidateADDesignStage(stage, contract)` 返回带稳定 code 的诊断，按 `block`/`warn`/`confirm`
分级；有 block 就不进入下一阶段。

| Code | 严重度 | 判据 |
|---|---|---|
| `STAGE_UNKNOWN` | block | 阶段不在 A–F |
| `STAGE_REQUIRED_BLOCK_EMPTY` | block | 本阶段必产块为空（模型没按 Schema 答） |
| `STAGE_CARRIED_BLOCK_MISSING` | block | 更早阶段的块被后一阶段抹掉了（只能增量追加） |
| `SUBDOMAIN_DOMAIN_MISSING` / `PBC_CONTEXT_MISSING` | block | 子域没归属领域 / PBC 没归属上下文 |
| `CONCEPT_ORPHAN` | warn | 概念既无领域也无上下文归属 |
| `CONCEPT_COLOR_MISSING` / `CONCEPT_COLOR_UNKNOWN` | block（B）/ warn（结构层仅非法值） | B 阶段要求每个领域概念明确标注四色原型语义（`moment_interval`/`role`/`party_place_thing`/`description`），缺色或写颜色词阻断并触发修正轮；结构层保持对存量空 `color` 兼容 |
| `DOMAIN_TECHNICAL_COMPONENT` | warn | 子域/PBC 名称看起来是技术组件 |
| `AGGREGATE_PBC_MISSING` / `INVARIANT_RULE_MISSING` / `STATE_TRANSITION_RULE_MISSING` | block | 战术模型没有归属或规则来源 |
| `API_DIRECTION_MISSING` / `API_DIRECTION_MISMATCH` / `API_NORTH_SOUTH_COVERAGE_LOW` / `TABLE_PBC_MISMATCH` | block | 接口没有方向 / 南北向与东西向消费方语义错配（主数据同步等外部后端系统须归东西向，端/角色须归南北向） / 多聚合 PBC 南北向接口数低于聚合覆盖下限 / 表的 PBC 与聚合不一致 |
| `AT_REQUIREMENT_UNCOVERED` | block | 有需求没有被用例或验收场景覆盖 |
| `API_DTO_MISSING` | block（D） | 接口入参与出参都为空，无法生成 DTO（E/F 与生成闸同口径） |
| `API_SPEC_MISSING` | block（D） | 接口没有同接口键的 apiSpecs 归属记录 |
| `TABLE_PBC_MISSING` | block（D） | 拥有聚合或数据存储的 PBC 没有任何物理表 |
| `TABLE_FK_MISSING` | block（D） | 同 PBC 关联物理表存在 `<目标表>_id` 列但未写外键约束，或外键约束缺少 `columns`/`refTable`/`cardinality`（1:1/N:1/1:N） |
| `SEQUENCE_REF_UNKNOWN` | block（D）/ warn（结构层） | D 阶段时序消息 `ref` 对不上任何接口键或事件主题，修正轮必须改对 |
| `DECISION_*` 覆盖/结构缺口 | block（F）/ warn（确认与授权闸） | F 阶段把 `ValidateADDecisions` 与 `ADDecisionCoverageOf` 的缺口提升为 block，由有界修正轮补齐四类决策 |

T1 的结构层诊断（`ValidateADDesignModel`）也一起返回，两套 code 不重名。

## 5. 有界定点修正

`domain.BuildADStageCorrectionRequest` 只拼：

- 这一轮要解决的诊断（已排序）；
- 允许修改/重写的对象稳定 ID（来自诊断的 `refs`，没有就按路径解析，见 `ADObjectIDAtPath`）；
- 这些对象的**当前值**（不是整份设计）；
- 本阶段允许写的块（`ADDesignStageAllowedBlocks`）；
- 本轮诊断涉及的相关字段契约（`fieldContracts`，与阶段提示同源，按 issue code/路径挑选且只限本阶段允许块）；
- 不得覆盖的已确认对象 ID（`ADConfirmedIDs`，按 `DecisionStatus=confirmed` 判，完整授权账本留给 P6）。

回写时 `domain.MergeADDesignStage` 只认允许的块；已确认对象既不能被模型覆盖，也不能被模型删掉
（base 里有、patch 里没有的已确认对象会补回去）。

修正轮数与目标对象都落 `ad.design.stage.corrected` 事实：事后要能回答「这一轮是不是整份重写」。

## 6. 编排、账本与失败语义

- `wf.Design`（注册名 `<base>-design-v1`）只做确定性编排：按 A→F 依次调度 Activity，
  结果不是 `done` 就停。不读时钟、不读账本、不调模型。
- 六个 Activity：`i3-design-stage-a` … `i3-design-stage-f`。账本读写、模型调用、BRD 换版核对、
  修正轮计数全在这里。
- 幂等：`OpID = 实例ID/stage/<阶段>`。同一阶段重放时账本已有 `finished` 就直接回报，
  不重复调模型、不重复落账。
- 失败：落 `ad.design.stage.failed`（带诊断与该阶段结束时的累积快照）+ `ad.design.run.finished`
  （`state=blocked`）。**已完成阶段的产物保留在快照里**，不声称通过。
- 恢复：从 blocked 的那个阶段重试（新实例、新 OpID）。运行停在 B 时直接跑 D 会被拒绝（点名停下的阶段）。
  HTTP 面的分流见第 8 节：只有 `blocked` + `resumeFrom` 等于停下的阶段才起新实例，
  实例号为 `<runID>_retry_<N>`（N = 账本里该运行已失败次数，重放稳定），
  与首次实例号不同——否则 Activity 的 OpID 会被 `AppendOp` 去重吞掉。
- 取消：BFF 先落 `ad.design.run.canceled` 再终止 Dapr 实例；Activity 看到 canceled 不再落账。
  顺序不能反——先终止可能刚好让一条阶段事实落进去，形成「取消之后还有阶段产物」。
- 换版作废：每次落账前重读 BRD，只要「当前最新版本 ≠ 运行固定版本」或「锁定版本的正文摘要变了」
  就落 `ad.design.run.finished{voided:true, state:failed}`，返回 `voided`，不进入下一阶段、不覆盖新稿。

### 事实类型（全部新增，只追加）

| 事实 | 载荷 | 说明 |
|---|---|---|
| `ad.design.run.started` | `domain.ADDesignRun` | 固定输入快照 |
| `ad.design.stage.finished` | `domain.ADDesignStageFact` | 含该阶段结束时的累积 `design` 快照 |
| `ad.design.stage.failed` | `domain.ADDesignStageFact` | 诊断 + 草案快照 |
| `ad.design.stage.corrected` | `domain.ADDesignStageFact` | 第几轮、目标对象、允许改的块 |
| `ad.design.run.finished` | `domain.ADDesignRunResult` | done / blocked / failed；作废时 `voided=true` |
| `ad.design.run.canceled` | `domain.ADDesignCancel` | 人取消 |

账本：`projects`（与项目 BRD 版本线同一本账，`store.ADDesignLedger`）。老账本没有这些事实时
`store.ProjectADDesignRuns` 返回空视图，`ProjectProjects` 不读它，重放字节不变。

## 7. 模型端口

```go
type ADDesignModel interface {
    Complete(ctx context.Context, in ADStageInput) (ADStageOutput, error)
}
```

- 生产实现：`bff.DesignModel()` —— 过员工启停与并发槽位（停用 `x-architect` 直接失败并点名），
  提示词来自 `domain.ADDesignPrompt`，输出按 JSON 读。
- 测试实现：`internal/wf/design_test.go` 的 `fixtureModel`。
- 未配置模型时阶段 B–F 落 `blocked`，诊断 `DESIGN_MODEL_UNAVAILABLE`。

**夹具模型只证明编排、校验闸、失败恢复与定点修正的形状正确，不证明模型生成质量。**
本机没有真实模型凭据，生成质量属于评测阶段（T11）的事。

## 8. HTTP 面（本阶段最小集，界面留 P8）

| 方法 | 路径 | 说明 |
|---|---|---|
| POST | `/api/projects/{id}/design/runs` | 受理：权限、架构师启用、模型网关、BRD、范围逐条校验；受理即固定输入快照。运行已存在时按状态分流（见下表） |
| GET | `/api/projects/{id}/design/runs` | 列出该项目的运行（含阶段记录与当前快照） |
| GET | `/api/projects/{id}/design/runs/{runID}` | 读单次运行 |
| POST | `/api/projects/{id}/design/runs/{runID}/cancel` | 取消：先落事实再终止实例 |
| GET | `/api/projects/{id}/design/runs/{runID}/diff?from=&to=` | 差异预览（P5）：缺省为「上一个完成阶段 → 最新完成阶段」，阶段缺失如实 400/404 |

### 启动接口的分流

| 运行现状 | 请求 | 结果 |
|---|---|---|
| 不存在 | 不带 `resumeFrom` | 202，起新实例（实例号 = runID），落开始事实 |
| 不存在 | 带 `resumeFrom` | 400：`resumeFrom` 只能用于续跑停在 blocked 的运行 |
| `running` | 任意 | 200 `started=false`：正在执行，不重复发起 |
| `blocked` | 不带 `resumeFrom` | 400，点名「运行停在 X 阶段，要续跑请传 resumeFrom=X」 |
| `blocked` | `resumeFrom` ≠ 停下阶段 | 400，点名正确阶段 |
| `blocked` | `resumeFrom` = 停下阶段 | 202 `resumed=true`，起新实例 `<runID>_retry_<N>`，不重写开始事实 |
| `done` / `failed` / `canceled` | 任意 | 200 `started=false`：已结束，要改请换 BRD 或范围重发 |

## 9. 本阶段没做的

- 工作台呈现与编辑（P8）：接口方向切换、图的自动布局、抽屉等都不在本阶段。
- 授权账本（P6）：已确认保护只用 `DecisionStatus=confirmed`，没有完整授权/撤销/回退记录。
- 评测（P10）：没有独立评审人、评分与反例注入。
- ADR（T10）：P9 已补决策记录进 `ADContract.decisions`（口径见 [设计决策记录](ad-design-decisions.md)）；返工轮起 F 阶段产出 `decisions` 并把四类覆盖缺口作为阶段闸阻断项，合并按 ID 合并、保留既有与已确认决策。
- 真实模型跑分：见第 7 节。
