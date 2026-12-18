# 结构化 AT：渲染、追溯与覆盖缺口（P7）

对应 Gitee `#IL48ZS` T4 与「AT 与追溯」验收小节。本阶段只做**确定性**的 AT 推导、
追溯与覆盖判据：工作台界面（P8）、独立评测（P10）、架构师 Skill（P9）都不在这里，
本层也不调用任何模型。

## 1. 一句话口径

已确认且已授权的结构化设计 → 确定性渲染成 AT 正文 → AT 正文是唯一的清单来源。
设计里没有的东西写「缺口」，执行状态只由 pipeline 的测试结果写入。

## 2. 渲染口径（`domain.RenderATFromDesign`）

```go
md, issues := domain.RenderATFromDesign(contract) // 纯函数，不读时钟、不读环境
```

输出结构固定为五段，顺序不变：

| 段 | 来源 | 没有内容时 |
|---|---|---|
| 用例图 | `Actors × UseCases` 的 Mermaid `flowchart LR` | 「用例图无法生成（不补造）」 |
| 活动图 | `ActivityFlows` 的步骤，按用例分组 | 「活动图无法生成（不补造）」 |
| 验收场景 | `AcceptanceScenarios` 的 Given/When/Then 段落 | 「没有可渲染的验收场景」 |
| 追溯表 | `TraceLinks` + 对象自带引用 | 缺的列写「缺口」 |
| 高风险类别 / 缺口 | 见第 4、5 节 | 逐类写「不适用」并给理由 |

验收场景的格式与既有解析器（`ChecksFromAT` / `DeliveryChecksFromAT`）同一口径：

```
### AT-001 提交后待验收
- Given：已完工
- When：承包商提交
- Then：生成验收单
```

三条硬约束：

1. **编号来自 `ADAcceptanceScenario.ID`**，不按顺序重编。删掉一条场景不会让后面
   全部改号，追溯链接不会因此断开。
2. **缺 `Given/When/Then` 任一字段的场景不渲染成 `AT-` 条目**：渲染出来会让整份
   AT 解析失败，更糟的是用占位文案冒充断言。它们只进缺口清单。
3. **同一份契约永远渲染出同一串字节**：不排序之外的隐式顺序、不读时钟、不写
   时间戳，digest 可复算、重放不漂移。

前端可以直接渲染 Mermaid：仓库已有 `web/src/components/MermaidCodeBlock.vue`。

## 3. 生成路径：设计优先、模板兜底

`codegen.Docs` 的 AT 一项统一由 `codegen.Spec.ATText()` 给出：

```
有已确认且已授权的契约，且契约里真有 acceptanceScenarios
  → RenderATFromDesign 的产出（版本 Note 写「由结构化设计渲染（AD x.y.z）」）
否则
  → 原来的模板路径（scaffold / DemoBilling / material 三种，逐字节不变）
```

- 契约从哪来：`wf.generationInput` 只把**被授权那一版**的已确认契约放进
  `GenerationInput.ADContract`；未授权时 `AuthorizationBlock` 非空，整次生成被拒。
  AT 这一层不重新判授权，只读 P5 / P6 的结论。
- `pipeline.Acceptances` 读 **HEAD 提交树里钉住的那一版 AT 正文**
  （`v.Commits[0].Tree[domain.AT]`），用 `domain.DeliveryChecksFromAT` 解析。
  为什么不读最新版：`Check.Commit` 的语义是「这条 AC 出自哪个提交的 AT」（#70），
  审计之后又落一版 AT 草稿时，读最新版会让清单比提交里那一版多出或少掉条目，
  两件事就对不上了。只有还没有提交（HEAD 未落）时才退回最新版——那时没有
  「哪一版属于这个提交」可判。解析不出条目时回退到生成侧的 `Spec.Acceptance()`。
  同一份 AT 正文同时喂文档与清单，「文档写 AT-001、账本里记 AC-1」这种对不上的
  情况不会出现。用例：`TestAcceptancesFollowCommittedATNotLatest`（账本里 1.0.1
  两条、1.0.2 三条、提交钉 1.0.1 → 清单必须是两条）。
- 旧路径有 golden 用例钉住：`internal/codegen/testdata/legacy_at_*.md` 是改动前
  抓下来的五份模板输出，任何字节变化都会让用例变红。

## 4. 覆盖缺口与高风险追踪（`domain.ValidateATCoverage`）

这一层出现在两处：阶段 E 的闸门（`ValidateADDesignStage("E", …)`）与统一校验入口
（`ValidateADDesignForGate*`）——后者接上了确认 / 授权 / 代码生成三道闸，见 4.4。
规则拆成两个入口：

- `ValidateATRequirements(c, risks)`：追溯与关键需求（阻断级），阶段 E 用它；
- `ValidateATRisks(c)`：四类高风险与 waiver 写法（警告级）。

拆开的理由：高风险类别的缺口一旦进阻断清单，阶段生成循环会让模型反复重写场景去
「凑」关键词，直到修正轮数用尽——那不是设计收敛，是拿判据当提示词。警告同样出现
在同一份诊断里，人能逐类看到，但它不推动模型重写。

### 4.1 五个稳定 code

| code | 级别 | 判据 | 路径示例 |
|---|---|---|---|
| `AT_SCENARIO_NO_REFERENCE` | block | 场景没有回指需求（对象引用或追溯边） | `acceptanceScenarios[0].requirementIds` |
| `AT_SCENARIO_NO_REFERENCE` | block | 场景没有回指用例 | `acceptanceScenarios[0].useCaseId` |
| `AT_CRITICAL_REQUIREMENT_UNCOVERED` | block | 带业务规则引用的需求没有验收场景覆盖 | `requirements[3]` |
| `AT_HIGH_RISK_UNCOVERED` | warn | 四类高风险适用、没覆盖、也没 waiver | `acceptanceScenarios[2].then` 或迁移路径 |
| `AT_WAIVER_KIND_UNKNOWN` | warn | waiver 的 `kind` 不在四类之内 | `atWaivers[0].kind` |
| `AT_WAIVER_REASON_EMPTY` | warn | waiver 没写理由或确认人 | `atWaivers[0]` |

「关键需求」的定义：`requirements` 里被任意 `businessRules[].requirementIds`
引用的需求。它比普通需求更严——只有用例覆盖不算，必须有一条验收场景。缺口清单
逐条点名，并带上关联的规则 ID，而不是一句笼统报错。

全部 code 都进 `TestEveryIssueCodeHasNegativeCase` 的自守卫：新增规则不写负向用例，
这条测试直接红。

### 4.2 四类高风险检查

| kind | 何时适用 | 怎样算覆盖 |
|---|---|---|
| `permission` 权限 / 租户隔离 | 业务文本（需求、规则、场景、用例、角色、活动步骤）出现「权限 / 越权 / 租户 / 鉴权 / 授权」 | 某个场景写到同类词，且 `Then` 有可核对断言 |
| `illegal_state` 非法状态迁移 | 存在以终态收尾的状态迁移（`rejected / canceled / closed / archived` 或「驳回 / 取消 / 关闭 / 撤销 / 终止 / 作废」） | 每条终态迁移都能在场景里按 ID 或终态名找到覆盖 |
| `idempotency` 幂等 / 重复提交 | 场景 `When` 或业务规则出现「幂等 / 重复提交 / 重复请求 / 重复调用」 | 该场景的 `Then` 含断言词（一次、唯一、不重复、拒绝、返回…） |
| `async_retry` 异步、重试与补偿 | 业务文本出现「异步 / 重试 / 补偿 / 死信 / 重放」，或时序里有 `kind=async` 的消息 | 场景覆盖且 `Then` 有断言；至少一条 |

判定只看关键词与状态名的**字符串比较**。判不了就不报：类别不适用时只写「不适用」
与理由，不产生任何诊断。不做同义扩展、不做语义猜测——把「像不像」写进校验器会让
同一份设计因模型换版而时红时绿。

### 4.3 waiver：显式说明理由

四类不是每个单元都成立。判据判不了的时候既不默认放行、也不硬报假问题，只能由人写：

```json
{
  "atWaivers": [
    {
      "kind": "permission",
      "reason": "本单元不做多租户，权限由平台网关统一处理",
      "by": "PO",
      "at": "12-18 10:00"
    }
  ]
}
```

- `kind` 只认 `permission / illegal_state / idempotency / async_retry`；
- `reason` 与 `by` 都**必须非空才算豁免**。只写 `{"kind":"permission"}` 不会让
  这一类风险消失：缺口照旧报告，另外给一条 `AT_WAIVER_REASON_EMPTY` 说明这条豁免
  为什么无效（`ATRiskStatuses` 里 `Waived` 保持 false）；
- 只有完整的 waiver 才会让渲染出的 AT 显示「豁免」并带上理由；不完整的显示「缺口」；
- 同一类写了多条时，任意一条完整即可生效；
- 字段是 `omitempty`，旧账本的 JSON 往返字节不变（有 golden 盯着）。

为什么这么严：waiver 的效果是把一类风险从缺口清单里拿掉。空白豁免也能生效，写一个
空对象就等于静默关掉一类检查，审计上只剩一条「没写理由」的提示，真正的缺口却不见了。

### 4.4 闸的接入范围

`ValidateADDesignForGate` / `ValidateADDesignForGateAgainst` 现在也跑 AT 判据
（`ValidateATCoverage`）。按既有 `Blocks` 口径：

| 闸 | block 级 AT 判据 | 高风险 / waiver 诊断 |
|---|---|---|
| `draft` | 不拦（只记录） | 只记录 |
| `confirm` | 拦（HTTP 400，不落事实） | 只提示 |
| `authorize` | 拦（HTTP 400，不落事实） | 只提示 |
| `codegen` | 拦（生成被拒，逐条点名） | 只提示 |

block 级只有两条：`AT_SCENARIO_NO_REFERENCE`、`AT_CRITICAL_REQUIREMENT_UNCOVERED`。
`AT_HIGH_RISK_UNCOVERED` 与两条 waiver 写法警告在所有闸上都保持 `warn`——阶段 E 的
修正循环不能因为「模型没写幂等场景」被反复推着重写（见第 4 节开头的理由）。

为什么必须接在闸上：只挂阶段 E 覆盖不到「人手工确认」「从别处导入一份契约」
「回退历史版本」这三条入口——那正是 PR !234 复核实测到的缺陷（confirm 201、
authorize 201，而 domain 里明明判出了 block）。

旧单元不受影响：v1 契约没有 `AcceptanceScenarios`、也没有 `BusinessRules`，
`ValidateATCoverage` 返回空，三道闸的阻断数不变（`TestATCoverageDoesNotAffectLegacyV1Contract`）。

## 5. 执行证据边界：谁能写 `ST`

AT 正文里**没有任何执行结论**。`Check.ST` 的三个取值 `todo / pass / fail` 里，
`todo` 是设计产物，`pass` / `fail` 只能来自执行侧：

| 写入点 | 事实 | 说明 |
|---|---|---|
| `domain.ChecksFromAT` / `DeliveryChecksFromAT` | 无（解析结果） | 设计正文解析出来的一律 `todo` |
| `wf.Activities.defineChecks` | `check.defined` | 把清单绑定到 HEAD，全部 `todo` |
| `wf.verifySnapshot`（legacy 回填） | `check.defined` | 同上 |
| `bff` 人工验收 | `check.decided` | 人在验证页逐条判过 / 不通过 |

自守卫用例 `TestRenderATFromDesignNeverClaimsExecution`：渲染结果里出现
`通过 / 不通过 / 失败 / pass / fail` 任一字样即失败。理由写在这里——设计草案冒充
执行证据是 issue 明确禁止的；「设计这么写」不等于「测过是这样」。

为了守住这条，四类高风险的显示名里有「异步、重试与补偿」，刻意不写成
「异步失败 / 重试 / 补偿」：类别名是给人看的，但渲染正文里出现「失败」二字就会触发
自守卫，两条约束只能留一个。

## 6. 验证

| 验证 | 命令 / 用例 |
|---|---|
| 渲染能被既有解析器逐条读出 | `TestRenderATFromDesignRoundTripsThroughParser` |
| 渲染确定性 | `TestRenderATFromDesignIsDeterministic` |
| 编号不重编 | `TestRenderATFromDesignKeepsDesignIDs` |
| 缺块如实说明、追溯表标缺口 | `TestRenderATFromDesignReportsMissingBlocks` / `...TraceTableMarksGaps` |
| 渲染不带执行结论（自守卫） | `TestRenderATFromDesignNeverClaimsExecution` |
| 五条 code 的负向矩阵 | `TestATCoverageCodesHaveNegativeCases` |
| 关键需求逐条点名 | `TestATCriticalRequirementNeedsScenario` |
| 四类风险判据与 waiver | `TestATRiskIllegalState` / `...IdempotencyNeedsAssertion` / `TestATWaiverOnlyWhenWritten` / `TestATRiskNotApplicableIsSilent` |
| 旧路径逐字节不变 | `internal/codegen` 的 `TestLegacyATBytesAreUnchangedWithoutStructuredDesign` |
| 落账后清单与场景数一致且全 todo | `internal/pipeline` 的 `TestAcceptancesFollowStructuredATLedger` |
| 清单跟提交树、不跟最新版 | `internal/pipeline` 的 `TestAcceptancesFollowCommittedATNotLatest` |
| 版本 Note 写清来源 | `internal/wf` 的 `TestGenArtifactsRecordsStructuredATNote` |
| block 级判据拦三道闸 | `TestATBlockingReachesEveryGate` / `TestATScenarioNoReferenceReachesConfirmGate` |
| 旧 v1 契约三道闸结论不变 | `TestATCoverageDoesNotAffectLegacyV1Contract` |
| 高风险与 waiver 不拦闸 | `TestATRiskDiagnosticsStayWarningsOnGates` |
| 空白 waiver 不改变风险结论 | `TestEmptyWaiverDoesNotSilenceRisk` |
| HTTP 上真的 400 且不落事实 | `internal/bff` 的 `TestADConfirmRejectsUncoveredCriticalRequirement` / `TestADAuthorizeRejectsUncoveredCriticalRequirement` |

本机没有模型凭据：以上全部用夹具，不声称验证生成质量（那是 P10 的事）。

## 7. 与其他阶段的关系

- **只读 P5 / P6**：授权判定与闸筛选的代码一个字没改。这一层回答「怎么渲染、
  有没有缺口」，不回答「能不能当构建输入」。
- **P8 界面**：Mermaid 代码块与追溯表已经是前端能直接渲染的形态；逐类高风险的
  结论由 `ATRiskStatuses(c)` 的结构化输出提供，页面不必解析 Markdown。
- **P10 评测**：本层的判据是确定性的门槛，不是评分。语义覆盖质量仍由人审查。
