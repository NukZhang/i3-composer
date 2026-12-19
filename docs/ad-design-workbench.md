# AD 设计工作台：视图口径、分区与边界

本文说明工作台「方案 · AD」页里 AD 设计视图（Gitee #IL48ZS 阶段 P8）的口径。它回答的是
页面怎么把一份 `ADContract` 摆出来、按钮什么时候能点、编辑往哪写；**判定规则不在这里**，
它们在 `internal/domain`（校验、闸、授权、AT 覆盖判据），这一层只读结论。

## 一、取哪份契约

页面一次读一个只读聚合视图：

```
GET /api/artifacts/ad-design?pbc=<unit>
```

返回的 `source` 说明用的是哪一份，口径与 `ResolveADStructure` 完全一致（不另起一套）：

| source | 条件 | confirmed | 页面怎么说 |
|---|---|---|---|
| `structure` | `resolution.structure != nil`（已确认且过授权闸） | true | 已确认结构 |
| `draft` | 否则有 `resolution.draft`（落账了但未确认） | false | 未确认草稿 |
| `preview` | 否则有 `resolution.preview`（按 Markdown 现抽） | false | 正文预填（未确认） |

三份都没有时回 **404**，正文说「这一版 AD 没有可展示的结构」。这里刻意不返一份全空的
视图：空视图与「这一版设计确实是空的」在页面上长得一样，而它们是完全不同的两件事。

`authority` / `authorityText` / `reason` 原样来自 `ResolveADStructure`，页面不重算
「以结构还是 Markdown 为准」。

### 判不了怎么写

- `coverage.blocks[i].present=false` 表示这一块**根本没写**（旧契约的常态）。页面显示
  「判不了」，不显示「0 条」——0 条是「写出来为空结论」，没写是「判不了」。
  `coverage.missing` 是同一结论的名单。
- 聚合里的命令 / 不变量 / 状态迁移 / 领域事件 / 值对象 / 领域服务既可作为聚合成员、也可
  顶层声明：覆盖报告把子对象数加进对应块（`adDesignCoverageWithNested`），避免把「写在
  聚合里的命令」误报成没写。其余块的判定一个字不动。
- `at.traceAvailable=false`（没有登记需求）时追溯表判不了，页面给一句原因而不是空表。
- `validation` 是授权闸的全部诊断；`validation.gates` 给出 draft / confirm / authorize /
  codegen 各自的阻断数。规则全部来自 `ValidateADDesignForGateAgainst`。

## 二、十二个分区各自回答什么

1.  **系统层**：端 → PBC 服务 → 数据与中间件的一张结构图。PBC 可点，点开进 PBC 下钻并定位。
2.  **PBC 下钻**：选中 PBC 内独立服务组件（各自是节点，不合成一个框）、聚合（根 / 实体 /
   值对象 / 命令 / 不变量 / 状态机 / 领域事件）、物理 ER、接口、事件、域内时序。
3.  **概念模型**：概念 + 关系，四色只对写了 `color` 的概念上色，空值显示「未定色」。
4.  **接口**：按 `direction` 分南北向 / 东西向，空方向与认不出的方向单独一页「未标方向」。
   每条显示方法、路径、提供方、消费方、Schema、错误码。
5.  **事件**：发布 / 订阅两张表，带主题、载荷、生产者、消费者；未标方向单独提示。
6.  **时序**：系统时序（跨域）与域内时序（PBC 内）两级分开；参与者名字由服务端视图里的
   组件 / PBC / 参与者 ID 对照得到，页面不重排消息。
7.  **AT**：验收场景（Given / When / Then）+ 四类高风险结论（`ATRiskStatuses`）+ 追溯表
   （`ATTraceRows`，缺的列标「缺口」）。
8.  **决策记录**：登记的设计决策、四类覆盖（缺哪类）、新旧两份已确认快照之间改动了哪些
   决策、牵动哪几条 AT 场景（规则在 `ValidateADDecisions` / `ADDecisionCoverageOf`）。
9.  **评测**：独立评测的横幅（总分 / 能不能构建 / 失效原因）、八维记分条、逐项结论与证据、
   评审人填判断的表单、只读核对清单与评测历史。分数与结论一律读服务端
   （`GET /api/artifacts/ad-evaluation`），页面不自己算；规则见
   [独立评测](ad-evaluation.md)。
10. **反查**：构建后反查的横幅（结论 / 代码版本与提交 / 交付闸）、十维比对结论、按需求
   排的证据矩阵（缺 / 多 / 偏 / 未验 / 判不了分色）、落记录表单。结论与计数一律读服务端
   （`GET /api/artifacts/ad-traceback`），页面不重算；判据见 [构建后反查](ad-traceback.md)。
11. **校验**：阻断在前、提示在后，每条带对象路径与它拦哪几道闸；显示三道闸各自阻断数与
   草稿闸（只记录不拦）的计数；末尾列出判不了的块。
12. **分阶段设计 / 授权**：授权状态与历史、授权 / 撤销 / 回退 / 转严格口径 / 对象级确认按钮，
   以及分阶段设计运行（启动、阶段进度、blocked 重试、取消）与阶段差异预览。

## 三、图的生成规则

图源由纯函数 `web/src/adDesign.js` 生成，渲染走仓库既有的 mermaid 通道
（`renderMermaidSVG` / `MermaidCodeBlock.vue`），不引第三方图库。图源只读 `view` 里服务端
给的结论，不在前端补造对象；`view` 里没有的东西，图上就不出现。

### 系统图（`systemDiagram(view)` → `flowchart LR`）

**端画在「系统边界」subgraph 之外**：端与外部系统不归本系统部署，画进 PBC 里会让人以为
它们由本 PBC 自己拥有。PBC 内的每个服务各是一个节点；数据与中间件放在该 PBC 的子图里；
没有归属 PBC 的资源单独成「无主资源」子图。

图上有四类边：

| 边 | 画法 | 标签 |
|---|---|---|
| 南北向接口 | 端 → 提供方 PBC，实线 `-->` | 方法 + 路径 |
| 东西向协作 | 调用方 PBC → 提供方 PBC，虚线 `-.->` | 方法 + 路径 |
| 事件流向 | 发布方 PBC → 消费方 PBC，虚线 `-.->` | topic |
| 资源归属 | PBC → 数据 / 中间件，点线 `-.->` | — |

- 端节点 id 由「第几个不同消费方」决定（`end_0` / `end_1` …），不拿名字拼。原先用名字
  替换出 id，中文角色名（「承包商」「质检员」「监理方」）会整段塌成 `end____`，三个端并成
  一个节点、两条边被吃掉。下标法同一份输入永远得到同一组 id，可复现，也不做名字哈希。
- 东西向按 `apis.eastWest` 画，消费方是调用方 PBC；两端都得在图里（提供方与调用方都登记成
  PBC）才画。没有接口、没有事件时保持原样，**不凭空画空框或空子图**。
- 事件**按主题归并**后再画（`mergeEventsByTopic`），不是按条目逐条读。契约允许同一主题拆成
  两条记录：发布条目只写 `producerPbcId`、订阅条目只写 `consumers`
  （`internal/domain/ad_structure.go:89-90`「订阅条目的生产者由同主题的发布条目或显式字段
  给出」；`.agents/skills/pbc-ddd-architect/references/stages.md` D 阶段「每个订阅主题必须有
  发布方」）。按条目读时这种形状一条边都画不出来，而校验并不阻断：`EVENT_NO_PRODUCER` 只在
  `eventSpecs` 条目上判、且只在该主题没有任何同主题 pub 记录时才算
  （`internal/domain/ad_design_validate.go:497-534`），`events` 列表里 pub / sub 分写是合法形状。
  页面于是会把「有协作」显示成「没有协作」。
  - 生产方：该主题各条目上的 `producerPbcId`，发布条目优先，发布条目没写时采信订阅条目上的
    显式字段；两处都没有就是判不了，不挑一个 PBC 顶上。
  - 消费方：该主题各条目 `consumers` 的并集（发布条目与订阅条目一并算），按 PBC 去重；
    一条主题对每个消费方画一条边，同一（生产方, 主题, 消费方）只画一次。
  - 未标方向的条目（`events.unlabeled`）不参与归并：方向都判不了，就不能当成流向证据。
  - 生产方或消费方没登记成 PBC：不补节点、不画边，事件分区里仍逐条列出原文。
- 图下文字写清计数（`N 个 PBC · N 个端 · N 条东西向 · N 条事件`）；一条边都画不出时仍然是
  一张只有节点与资源的图，不冒充「没有协作」。

### 点节点下钻

系统图里的 PBC 节点可点，点了切到「PBC 下钻」并选中该 PBC（与卡片按钮同一个入口
`focusPBC`）。实现方式：`renderMermaidSVG` 之后在容器上按节点 id 挂委托监听——mermaid
渲染后的 `g.node` id 形如 `<renderId>-flowchart-<节点 id>-<序号>`，纯函数同时给出
`nodes`（节点 id → 业务 id 的可逆映射，`diagramNodeKey` 负责反查），只有图源里真有的
节点才命中，点不到不存在的对象。

**不写 mermaid 的 `click` 指令**：渲染器统一开 `securityLevel='strict'`，`click` 回调会被
安全策略掐掉，写了也点不动。这一点在真实页面里核对过（见「判不了与已经验过的」）。
服务节点与端节点当前不可下钻：它们没有对应的可编辑对象页，点了没有去处；光标也保持默认，
不做「看起来能点」的假象。

### 概念图（`conceptDiagram(view)` → `flowchart LR`）

四色（`role` / `party_place_thing` / `description` / `moment_interval`）各有一套**互不相同的
填色与描边**：

| 色 | 填色 | 描边 |
|---|---|---|
| 角色 `role` | `#3d3260` | `#9c86e0` |
| 人 / 地 / 物 `party_place_thing` | `#17453f` | `#45ab9d` |
| 描述 `description` | `#4a3517` | `#c69148` |
| 时刻 / 流程 `moment_interval` | `#1d3550` | `#5f93d3` |

- 颜色写死是没办法：mermaid 的 `classDef` 只认字面颜色，`fill:var(--x)` 会直接解析失败，
  拿不到页面的 CSS token。选的四组都是深底浅字，深色与浅色两套主题下都读得清；色相分开
  （紫 / 青 / 琥珀 / 蓝），缩略时也分得清。要改色只改 `CONCEPT_STYLE` 一处。
- `classDef` 只对确实出现的颜色定义；一条概念都没写颜色时不出现 `classDef`。空值节点的
  标签带「（未定色）」。

### 其余图

- `erDiagram(view, pbcId)` → mermaid `erDiagram`，只出这个 PBC 的表（列 + 主键标记）。
- `sequenceSource(seq, kind)` → `sequenceDiagram`，async 用 `-->>`，每条消息带 `ref` 与分支。
- 没有可画的内容时返回 `{ok:false, unknown:'unknown'}`，页面不画空图，正文说「判不了：…」。

### 判不了与已经验过的

- 东西向 / 事件的两端只要有一端没登记成 PBC，就没有边可画。这不是「没有协作」，是判不了：
  事件分区会逐条列出「生产者 / 消费者」原文，图不替它补节点。
- 已在本机隔离实例上用真实页面核对（`web/e2e/acceptance_ad_diagram.cjs`，判据是渲染后的
  DOM 而不是图源字符串）：三个中文端各成一个节点（`end_0` / `end_1` / `end_2`）、两条东西向
  与两条事件各画出一条边、四个概念节点填色互不相同、点击 PBC 节点切到 PBC 下钻并选中对应
  PBC。跑法：`BASE=<隔离实例> RUN_TAG=<本轮> SHOTS=<截图目录> node web/e2e/acceptance_ad_diagram.cjs`。

## 四、编辑与 CAS

编辑走与抽取、确认同一个入口、同一套 CAS、同一张表：

```
PUT /api/artifacts/ad-structure   { action: "update", structure: { <块名>: [ … ] }, expected, note }
```

- `structure` 是**块级补丁**：只给被改的那些块与那些对象，块内按稳定 `id` 对齐
  （合并语义见下一节）。整块给 `[]` 表示显式清空这一块。不认识的块名整体拒绝
  （`AD_PATCH_BLOCK_UNKNOWN`），块形状对不上（例如对象块给字符串数组）整体拒绝
  （`AD_PATCH_SHAPE_INVALID`），都不做部分合并。
- 合并只认契约里已有的块；`confirmed` / `schemaVersion` 等元数据由服务端按动作决定，
  补丁里写了也不采信。
- `expected` 认版本号或 ETag（`If-Match` 头优先），过期即 **409** 并说清「你看到的是哪一版」。
  这个判定对 `extract` / `confirm` / `update` 只做一处：`update` 在 `saveADStructure`
  的前置条件之前分流，由 `adWriteContext` 自己判那一次 CAS。
- 落账前过草稿闸（`ADGateDraft`）：只记录、不拦，诊断原样回报。
- 已确认对象被改动或删除：按 `CONFIRMED_OBJECT_CHANGED` **拒绝**（这是保护，不是提示）。
- 内容变化时沿用 `adAutoRevokeOnEdit` 自动撤销当前授权（`reason=content-changed`），
  新版结构与撤销事实同一次写入落链。
- 落出来的永远是**未确认**草稿，返回新版本号与新 ETag。

### 编辑合并语义

块内按稳定 `id` 对齐之后，**按字段合并**，不是整条替换。这一条是硬约定：抽屉只回传人
真的改过的字段，服务端必须把没回传的字段当成「保持原值」。整条替换会让「只改了个名字」
把 `responsibility` / `contextId` / `decisionStatus` 一起抹掉，而接口照样回 201——人以为
只改了一处，实际把归属和确认状态都清了。

| patch 里怎么写 | 结果 |
| --- | --- |
| 对象带了 `id`，base 里有同 ID | 字段级合并：出现的字段覆盖，**没出现的字段保留原值** |
| 对象带了 `id`，base 里没有 | 追加为新对象（盖章字段剥掉后原样追加） |
| 对象没带 `id` | 追加（无法按 ID 对齐的对象不会再被后续 patch 命中） |
| 字段值为 `null` | **清空该字段**（等价于把字段写成零值并从 JSON 里去掉） |
| 对象数组（复合字段），每条带非空 `id` | **逐条按 ID 合并**：命中的递归字段级合并、没命中的剥盖章后追加、没提到的保留 |
| 对象数组里混有没有 `id` 的子对象 | **仍逐条判定**：有 ID 的命中就合并，没 ID 的剥盖章后**追加**；不因为有一条没 ID 就整条替换 |
| 子数组给 `[]` | 显式清空这一组 |
| patch 值不是对象数组（字符串数组、单个对象、标量） | 整体替换，仍剥掉盖章键 |
| 整块给 `[]` | 显式清空这一块 |
| 块给 `null` / 不给 | 这一块不改 |

不支持「按缺省删除」：patch 里没写的对象不删、没写的字段不清。删除必须显式做——整块
`[]` 或字段 `null`。把漏写当成删除，一次半截回传就能抹掉设计。

**嵌套对象**（聚合的 `entities` / `commands`、表的 `columns`）**不走整体替换**：
按**每一条子对象**分别判定——patch 里带 ID 且命中 → 递归字段级合并（没写的字段保留
原值，盖章自然保留）；带 ID 但没命中 → 剥掉盖章键后追加；**没有 ID → 剥掉盖章键后
追加**；patch 没提到的子对象保留原值；子数组给 `[]` 仍是显式清空。base 一侧没有 ID 的
老子对象原样留在原位，不影响其它条的对齐。

「没有 ID 的按追加处理，不触发整条替换」这一条是硬约定：抽屉允许「改一条、加一条还没
填 ID 的」，如果整条数组里混进一条无 ID 的子对象就退回整体替换，被改的那条已确认子对象
会被清掉盖章、当成「已撤销确认」放行。整体替换只保留给「patch 值根本不是对象数组」
（例如实体下的 `fields`、字符串数组），并仍然剥掉盖章键。

整体替换在这里是错误语义，不是简写：子对象没带 `decisionStatus` 只说明「patch 没提」，
不说明「确认被撤销了」。整条替换会把没回传的字段清空，已确认的嵌套对象于是从「被改动」
变成「被撤销确认」，保护判定放行，接口回 201。

**不接受 patch 改写的字段**：`decisionStatus`、`confirmedBy`、`confirmedAt`、
`version`。它们记录「谁在什么时候确认了哪个版本」，是盖章不是设计内容。其中 `version`
在 JSON 里是平铺的，`apiSpecs` / `eventSpecs` 顶层也有同名业务字段，眼下同样会被拦——
契约把元数据收进 `meta` 对象之前，宁可少改一个字段也不留一条改确认记录的缝。patch 里
出现这些键就忽略，并回一条 `AD_PATCH_STAMP_IGNORED`（warn，附 `path`），响应体的
`patchIssues` 会带上它——页面把「这一项没采纳」说出来，而不是让人以为确认状态也随之
改了。之所以是忽略而不是 400：页面把对象原样回传时本来就带着服务端下发的
`decisionStatus`，为此拒绝整次编辑会让正常的改字段永远存不进去。忽略会递归到子对象
（聚合下的命令、表下的列各自内嵌 `ADMeta`）：只拦顶层等于留一条从子对象改确认状态的路。

**撤销确认的唯一入口**是 `POST /api/artifacts/ad-design/revoke-confirm`，它强制记录
who/when/reason。patch 里写 `decisionStatus: "open"` 不构成撤销：字段被忽略，已确认对象
仍然受保护；想改已确认对象，先走撤销确认，再编辑。

`provenance` / `confidence` / `source` 不在禁止之列：它们是设计陈述的来源与把握程度，
人本来就可以改。

对象级确认与撤销确认各一个入口（规则在 `ConfirmADDesignObjects` /
`RevokeADDesignConfirmation`，HTTP 层只补入口）：

```
POST /api/artifacts/ad-design/confirm-objects   { ids, expected, note }
POST /api/artifacts/ad-design/revoke-confirm    { objectIds?, reason, expected, note }
```

确认人 / 时间 / 撤销原因由会话与时钟给出，请求体自报的 `by` / `at` 不被采信。

## 五、迁移口径 → 严格口径

旧单元账本里没有任何授权事实，按「已确认即视为已授权」的迁移口径（`source=legacy`）放行。
这个口径可以显式收紧：

```
POST /api/artifacts/ad-structure/authorize/transition   { expected }
```

实现方式是写一条撤销事实，指向合成 ID `ADLegacyGrantID(unit)`、`reason=manual`、`auto=false`。
此后该单元账本上存在授权/撤销事实，`ADAuthorizationFor` 走严格分支——没有真实授权就是
未授权，页面显示「未授权，需重新授权」，`POST …/authorize` 可以照常授权。

只对 `authorization.legacy=true` 的单元可用；已经是严格口径的单元回 400 并说明原因。

页面上的按钮可用性全部由视图里的 `actions` 给出（`canAuthorize` / `canRevokeAuthorization` /
`canRollback` / `canTransitionToStrict` / `canConfirmObjects` / `canRevokeConfirm`），
`actions.reason` 写清每个不能点的按钮为什么不能点。比如迁移口径下「撤销授权」不可点：
没有任何授权事实可撤，接口会 400。

## 六、前端不重判规则

- 页面不按 issue code 写文案：`web/test/adStructureCodes.test.mjs` 扫 `web/src` 里的
  code 字面量，一处都不许出现。分组只按服务端给的 `severity` 与 `blocks`。
- 图、表、分组都只按对象自己的字段与引用关系做：`pbcId` / `ownerPbcId` / `direction` /
  `providerPbcId` / `producerPbcId`、表的 `aggregateId` 引用。归不了组的进「无主 / 未归属」，
  静默丢掉比多列一条更糟。
- 分阶段设计只做「接口与页面状态」：本机没有真实模型凭据时不能说明生成质量。

## 本阶段没做的

- 独立评测（评分、评审独立性、失效判定、构建前置）不在工作台里实现，规则与口径见
  [独立评测](ad-evaluation.md)；本页只加一个「评测」分区读它的视图，按钮可用性仍由服务端
  `canReview` 与 `unjudged` 给出。
