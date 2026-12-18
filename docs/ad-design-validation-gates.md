# 领域校验统一入口、差异预览与确认字段保护（P5）

对应 Gitee `#IL48ZS` T5。本阶段只做校验语义、差异预览与人工确认字段保护：
版本授权账本（P6）、工作台界面（P8）、评测（P10）都不在这里。

## 1. 一份规则，四道闸

`domain.ValidateADDesignForGate(gate, unit, c, registered, registryKnown)` 是唯一入口
（`internal/domain/ad_design_gates.go`）。规则只有一份，闸只决定**筛选范围**：

| 闸 | 取值 | 筛什么 |
|---|---|---|
| 草稿 | `draft` | 诊断全记录，一条都不拦 |
| 确认 | `confirm` | `severity=block` 拦；`confirm` 级只提示 |
| 授权 | `authorize` | `block` + `OPEN_QUESTION_BLOCKS_AUTHORIZATION` 都拦 |
| 代码生成 | `codegen` | 同授权，另加旧五块的生成落点判据 |

规则组成：

- 旧五块契约判定 `ValidateADContract` 的阻断项（挂 code `AD_CONTRACT_BLOCKED`，
  位置写成 `legacy/<分类>`——那条判定没有对象下标，不编一个假下标）；
- v2 结构判定 `ValidateADDesignModel`（17 个结构 code，带对象路径）；
- 生成落点判据（仅 `codegen`）：实体缺字段、接口缺 DTO、错误码重复 / 含义冲突、
  事件缺方向、依赖指向未登记单元；读不到单元登记时只给
  `DEPENDENCY_REGISTRY_UNKNOWN` 提示，不拦（缺证据不判绿，也不当违规）；
- 已确认对象保护（`confirm` / `authorize` / `codegen`，见第 3 节）。

每条诊断带 `Blocks []string`（它会拦哪几道闸）。调用方用
`domain.GateBlockingIssues(gate, issues)` 取本闸的阻断项，不再自己按 severity 猜。

**severity 没有被改写。** `OPEN_QUESTION_BLOCKS_AUTHORIZATION` 仍是 `confirm` 级：
确认这一步知道有问题但不拦（人的处理是「确认设计、把答案留到授权前」），授权与生成
才真的不放行。把它改成 `block` 会让确认也被卡死。

三个既有调用点改成走这个入口：

| 调用点 | 闸 | 说明 |
|---|---|---|
| `internal/bff/ad_structure.go` 确认分支 | `confirm`（带上一份已确认快照） | 旧五块 + v2 结构 + 已确认对象保护 |
| `domain.ValidateADContractForCodegen` | `codegen` | 签名不变，内部委托；`internal/pipeline` 不改调用 |
| `domain.ConfirmedADContract` / `domain.ResolveADStructure` | `authorize` | 回答「这份结构能不能当构建输入」 |

`ConfirmedADContract` 用 `authorize` 而不是 `confirm`：它的返回值就是 pipeline 的生成
输入，一条「有答案前不能授权构建」的问题在这里必须真的拦住。它不等于授权动作本身
（授权要留 who/when，属于 P6 的账本）。

`ADResolution` 新增 `designIssues`（omitempty）：与既有 `issues`（旧五块口径，
golden 字节不变）并列给出带 code/path 的结构诊断。

## 2. 人工确认字段保护

- 确认新快照时，若上一份**已确认**快照里某对象 `decisionStatus=confirmed` 被改动或
  删除，产出阻断 `CONFIRMED_OBJECT_CHANGED`（带对象路径、对象 ID、旧值 → 新值摘要，
  最多三处字段），并要求「先显式撤销确认」。
- 撤销是一个明确动作：`domain.RevokeADDesignConfirmation(c, ADConfirmRevocation{...})`
  要求 who / when / reason 齐全（缺任一项报 `CONFIRM_REVOKE_INCOMPLETE` 且什么都不改），
  点名的对象回到 `open` 并清掉 `Version/ConfirmedBy/ConfirmedAt`。撤销后不再受保护。
- 内容没变的已确认对象，确认新快照时原样保留其 `Version/By/At`
  （`domain.PreserveADConfirmedObjectStamps`），不重新盖章。
- 对象级确认 `domain.ConfirmADDesignObjects` 要点名 ID 并留下 who/when；
  没点名的对象不会被顺手标成已确认。

`ADMeta` 因此追加 `confirmedBy` / `confirmedAt`（omitempty，old 账本字节不变）。

## 3. 差异预览

- `domain.DiffADDesign(before, after) ADDesignDiff`：按块 + 稳定键对齐，给出
  新增 / 删除 / 修改；修改只报字段名与截断到 120 字符的前后值；块名与键排序稳定，
  不读时钟、不读环境。子对象（聚合下的命令、表下的列）挂在父条目的 `children` 上，
  父对象自身字段没变时不标成 `modified`（标 `unchanged` + 子差异）。
- 对象遍历与对齐键只有一处实现（`internal/domain/ad_design_objects.go`，按「内嵌 ADMeta
  或带 ID 字段」反射收集）：确认保护与差异预览对「同一个对象」的理解必须一致；
  索引键带「块名 + 父路径」，同 ID 出现在不同块或不同聚合下也不互相吞掉。
- `store.ADDesignStageSnapshots(facts, runID)` 按 runID 给出每个 **finished** 阶段的
  快照 + Seq（failed 的半成品不进；同一阶段多次完成取最后一次；顺序按 A–F）。
  快照刻意不进 runs 列表响应。
- `GET /api/projects/{id}/design/runs/{runID}/diff?from=<阶段>&to=<阶段>`：
  两个参数缺省表示「上一个完成阶段 → 最新完成阶段」；阶段名不在 A–F 回 400，
  点名的阶段没有快照回 404（并列出已完成的阶段），不拿相邻阶段顶上；
  阶段事实缺 `design`（外部写入方或漏写）同样回 404 并点名阶段，不崩、不拿空契约
  顶上（空契约 diff 出来是「全删」）。签名会话可读；路径里的项目必须与运行所属项目
  一致，否则 404（与 runs 列表同一过滤口径，不泄露 runID 在别的项目里存在）。
- 项目过滤：`store.ProjectADDesignRuns(facts, proj)` 的 `keep` 与 `proj` 比（P4 曾写成
  「和自己比」，过滤从未生效，P5 修）；空 `proj` 表示不过滤，只用于诊断。

## 4. 负向用例矩阵与自守卫

- `internal/domain/ad_design_codes_test.go` 的 `TestIssueCodeMatrix` 逐条断言
  17 个结构 code + 13 个阶段/闸 code 的 **code 与 path**（不断言文案）。
- `TestEveryIssueCodeHasNegativeCase` 扫 `internal/domain` 里全部大写下划线取值的
  `Code*` 常量，逐个在 `*_test.go` 里找引用；漏一条就红。
- `web/test/adStructureCodes.test.mjs`：从 Go 常量表扫出全部 code，在 `web/src` 里找
  带引号的字面量，出现即失败——规则只许活在后端。
- `internal/wf/design_fixround_test.go`：修正轮数严格等于 `1 + ADDesignMaxFixRounds`
  （调用序列的 Attempt 为 0、1、2，没有第 3 轮），且超限后留在 blocked 的 Issues 是
  **最后一轮**的诊断（首轮已修掉的问题不许留在失败单上）。

## 5. 本阶段没做的

- 授权 / 撤销授权 / 回退的事实与版本（P6）：撤销目前是纯函数 + 诊断，没有落账事实。
- 工作台界面（P8）：diff 接口与纯函数已就绪，页面在 P8 接。
- 评测（P10）与真实模型质量：所有验证用夹具。
