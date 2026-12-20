# 设计决策记录（ADR）

## 为什么放进契约

决策的对象是「这份设计里的哪些 PBC / 聚合 / 接口 / 表」。只有和契约同版本落账，
才能回答「授权给构建的那一版设计依据的是哪几条决策」。另建文档目录会出现
「设计已换版、决策还是旧的」。因此 `decisions` 是 `ADContract` 的一个块，
schema 版本不变（仍是 2），旧契约没有它时逐字节不变。

## 一条决策的字段

| 字段 | 必填 | 说明 |
|---|---|---|
| `id` | 是 | `ADR-001` 形式，序号按块内顺序 |
| `kind` | 建议 | 四类之一，决定它计入哪一类覆盖 |
| `title` | 是 | 一句能独立读懂的话 |
| `status` | 建议 | `proposed` / `accepted` / `rejected` / `superseded`；空 = 未定 |
| `requirementIds` | 建议 | 依据的需求 ID |
| `constraints` | 建议 | 依据的约束（合规、性能、外部系统能力等），文字 |
| `options` | accepted 必填 | 候选方案，每个带 `pros` / `cons` |
| `choice` | accepted 必填 | 选中哪个方案 |
| `rationale` | accepted 必填 | 取舍理由，要能回指需求或约束 |
| `consequences` | 建议 | 后果：对构建、运维、数据、测试的影响 |
| `affects` | 建议 | 受影响的稳定 ID（PBC / 聚合 / 接口 / 事件 / 表），必须真实存在 |
| `supersededBy` | 建议 | 取代它的决策 ID |
| `decisionStatus` / `confirmedBy` / `confirmedAt` | 可选 | 复用对象级确认口径 |

`rejected` 的决策仍保留（它说明「考虑过、没选」），但不计入覆盖。

## 四类关键决策与判据

| 类别 `kind` | 适用范围 | 判据（只判有没有记录） |
|---|---|---|
| `pbc_boundary` | 每个 PBC | 存在一条该类的决策，`affects` 含该 PBC |
| `aggregate_consistency` | 每个聚合 | 存在一条该类的决策，`affects` 含该聚合或其表 |
| `sync_async` | 每条东西向接口 | 存在一条该类的决策，`affects` 含该接口 ID 或接口键（`METHOD 路径`） |
| `data_ownership` | 每个拥有表或数据存储的 PBC | 存在一条该类的决策，`affects` 含该 PBC、它的某张表或某个库 |

另有一条冲突判据：同名表或同名库出现在两个 PBC 下 → `DECISION_DATA_OWNERSHIP_CONFLICT`
（跨 PBC 写库嫌疑）。

**判不了的不编。** 一类决策在结构上没有可判对象时（没有 PBC、没有聚合、没有接口、
没有表与库），覆盖结论标 `unjudged` 并写原因；此时不报缺口，也不说「已覆盖」。

## 设计变化 → AT 复核

函数：`domain.ATScenariosAffectedByChanges(before, after ADContract) ATDecisionImpact`。

1. 按稳定 ID 对齐两边的决策，比较去掉元数据后的内容：新增、删除、内容变化都算变化
   （状态从 `proposed` 改成 `accepted` 也算，因为它改变了设计依据）。
2. 取变化决策的 `affects` 作为种子；指向不存在对象的 ID 不进种子。
3. 在 `traceLinks` 上做无向闭包（新旧两份边都算），与种子相连的对象都算受影响。
4. 验收场景命中：场景 ID 在闭包里，或场景的 `requirementIds` 与闭包相交。

接在哪一步：工作台读设计视图时（`BuildADDesignWorkbenchView` 已有上一份已确认快照），
结果随视图 `at.decisionImpact` 返回。确认、授权与生成接口的语义不变——本能力只读、
只提示；人看到清单后决定是否重跑阶段 E 或补 AT。

新旧都没有决策时返回 `available=false` 与原因；决策没变化时返回空清单与
「决策记录没有变化」。空清单与「判不了」在页面上是两句不同的话。

## 什么时候写决策

- 架构师 Skill 独立执行时，在阶段 D 之后、阶段 E 之前写四类决策（此时 PBC、聚合、
  接口、表都已存在，`affects` 能指向真实 ID）。
- 分阶段运行在 F 阶段（整体收敛）产出 `decisions` 并作为必产块：按四类覆盖缺口补齐
  决策，修正轮只补缺口、按 ID 合并，不丢已有决策；人在工作台「决策记录」页仍可补写，
  或经契约编辑接口落账。
- 设计改变导致已有决策不成立时：新增一条决策并把旧决策标 `superseded` +
  `supersededBy`，不删旧决策——历史要能追溯。
