# BRD 业务事实抽取（T2）

Gitee #IL48ZS 第 2 阶段（T2）的实现说明：从 BRD Markdown 抽出需求、参与者、场景、
业务规则与待确认问题，带来源定位。**不生成 AD 的其余各块，不调模型，不碰界面。**

入口：`internal/domain/brd_facts.go`

```go
func ParseBRDFacts(md string, opts BRDParseOptions) (BRDFacts, []DesignIssue)
func ValidateBRDSources(md string, facts BRDFacts) []DesignIssue
func BRDFactsADContract(f BRDFacts) ADContract
func ValidateBRDFactsDesign(f BRDFacts) []DesignIssue
```

Markdown 结构解析在同包的 `brd_markdown.go`（标题、列表、段落、表格、代码围栏）。

## 1. 边界

| 边界 | 做法 |
|---|---|
| 纯函数 | 不读环境变量、不取当前时间、不联网、不用随机数。两次解析结果序列化后逐字节相同（`TestParseBRDFactsDeterministicJSON`） |
| 确定性 ID | `REQ-001` 起，按出现顺序编号；重复运行 ID 不变（`TestParseBRDFactsStableAcrossRuns`） |
| 不编造 | 识别不出来就留空并提 `OpenQuestion`；没有「一份 BRD 总该有需求」的兜底 |
| 来源可定位 | 每条事实带 `Source{File, Section, Anchor="L起-L止", Quote, LineStart, LineEnd}`；`ValidateBRDSources` 判章节是否存在、行号区间是否落在原文内、引文是否在起始行 |
| 敏感信息 | 识别完整形式的号码并在事实与引文里脱敏；只记类别与条数，不记原值 |
| 与 T1 接线 | 产出直接填 `ADContract` 的业务事实五块，其余块留空；跑 `ValidateADDesignModel` 确认无阻断 |

## 2. 章节分类

标题关键词决定这一节的列表项/段落算什么事实。判定从具体到宽泛：

| 类型 | 标题关键词（包含即命中） | 产出 |
|---|---|---|
| 待确认 | 待确认、待定、待补充、待补、待澄清、未决、开放问题、TBD | `openQuestions`（原文照抄） |
| 场景 | 场景、用例、业务流程、流程、旅程、操作步骤、业务过程、业务步骤、步骤 | `scenarios`（有序，保留来源行；用户业务旅程/流程/步骤是过程，不是角色） |
| 需求 | 需求、功能、业务能力、验收标准、用户故事、故事、要求、范围、目标 | `requirements` |
| 外部系统 | 外部系统、第三方系统、外部服务、对接系统、外部平台 | `externalSystems`（单列，Kind=system；不与业务角色混放） |
| 角色 | 角色、参与方、参与者、干系人、用户、人员、使用方、岗位 | `actors`（角色不确定的条目给 `BRD_ROLE_AMBIGUOUS` 与 OpenQuestion，不生造权限主体） |
| 规则 | 规则、约束、限制、合规、政策、制度、校验 | `businessRules` |
| 忽略 | 背景、概述、简介、术语、名词、修订、变更记录、目录、非范围、不包含、排除、范围外、附录、参考、文档信息 | 不产出事实 |

认不出类型的章节继承父章节的类型；父章节也认不出，且这一节有内容时，报
`BRD_SECTION_UNKNOWN`（warn），**不猜它的类别**。

段落与列表项的区别：需求类章节里的**段落**只有在出现要求语气词（需要 / 须 / 应 /
必须 / 支持 / 允许 / 不得 / 禁止 / 要求 / 可用）时才成为需求——否则「本节描述……」
这类说明文字会被当成需求。列表项不做这层判断，列表本身就是逐条列举。

## 3. 角色识别的覆盖范围（重要：这是有限集合）

角色只从「角色/参与方」类章节登记，**不会**从正文里推断出一个角色并登记。正文只用来
做两件事：给场景回填 `actorIds`，以及报告「动作句里的执行者没登记」。

### 3.1 ACTOR_UNRESOLVED 的判据

句子按中文标点切分后，匹配「角色后缀 + 动作词」紧邻的写法：

```
主语 = [0-10 个字的可选前缀] + 角色后缀（非贪婪）
动作 = 下表中的动作词
```

角色后缀（`brdRoleDetectable`）：主管、经理、管理员、负责人、组长、主任、监理、代表、
专员、站长、护士、医生、司机、用户、业主、客户、承包商、供应商、采购员、仓管员、
操作员、审核员、甲方、乙方、秘书、财务、仓管、采购、客服、员、师。

匹配到的主语若与已登记角色名逐字相同、或互为包含（「换热站运行主管」包含「运行主管」），
视为已登记；否则按角色报 `ACTOR_UNRESOLVED`（warn），诊断里带行号。

**覆盖的句式**

| 句式 | 例子 | 结果 |
|---|---|---|
| 角色 + 动作 | 承包商提交完工申请 | 命中「承包商」 |
| 角色 + 动作（句中有逗号分隔） | 承包商提交完工申请，运行主管验收 | 两句都命中 |
| 由 + 角色 + 动作 | 完工后由运行主管验收 | 命中「运行主管」（「由」之前的成分被截掉） |
| 带前置修饰的角色 | 换热站运行主管查看曲线 | 命中「换热站运行主管」，包含匹配到已登记的「运行主管」 |
| 职位 | 平台管理员维护账号、监理签署确认 | 命中 |

**没覆盖的句式**（实测会漏，不会误报成别的）

| 句式 | 例子 | 结果 |
|---|---|---|
| 主语与动作之间插副词/状语 | 承包商**重新**提交申请 | 不命中（不报，也不登记） |
| 代词主语 | 其提交申请、双方确认 | 不命中 |
| 无角色后缀的职位 | 张三提交申请（人名）、运维提交申请 | 不命中（人名不在词表里） |
| 「由」+ 动词短语 | 由系统自动审核 | 不命中（「系统」被排除，避免把系统行为报成缺角色） |
| 角色 + 非动作词 | 运行主管查看曲线（「查看」在表内，命中）；施工方负责施工（「负责」不在表内） | 视动作词而定 |
| 被动句 | 完工申请被运行主管驳回 | 不命中（「被」后面才是角色，正则只认主语位置） |
| 英文角色名 | Contractor submits request | 不命中（只认中文后缀） |
| 表格里的角色列 | 场景表格中一列写角色 | 表格行按「表头：值」进正文，角色识别仍依赖上面的句式 |

动作词（`brdActionWords`）：提交、审批、审核、验收、录入、查看、派发、驳回、发起、
确认、修改、删除、支付、开票、对账、巡检、报修、受理、派单、回访、结算、登记、归档、
查询、导出、导入、分配、复核、签署、评价、关闭、撤回、退回、上报、维护、配置、授权、
登录、签收。

**刻意不收**的词：生成、同步、计算、通知（系统行为，不是人的动作）；申请（在业务
文档里绝大多数是名词，收了会把「采购申请需审批」读成角色「采购」在申请）。

### 3.2 不会把业务实体当角色

`brdLooksLikeEntity` 用两层判据：后缀类（单、表、记录、信息、数据、设备、订单、账单、
申请、项目、合同、任务、工单、费用、账户、账号、报表、清单、日志、凭证、票据、金额、
编号、文件、附件、消息、通知、库存、品类、档案、明细、单据、流程、状态、指标、规则、
条款、预算、发票）与包含类（申请、订单、工单、账单、设备、合同、单据、发票、结算单、
申请表）。角色章节里以实体后缀结尾的条目**不会被登记成角色**，动作句里以实体判据命中的
主语**不会被报成缺角色**。

## 4. 脱敏规则

只认**完整形式**的模式，顺序固定（先长后短、先特异后宽泛）：

| 类别 | 模式 | 示例 → 脱敏后 |
|---|---|---|
| 邮箱 | `local@domain.tld` | `zhangsan@example.com` → `z***@example.com` |
| 身份证 | 15 位或 17 位 + 校验位（0-9/X）纯数字串 | `110101199001011234` → `1101**********1234` |
| 银行卡 | 16-19 位纯数字 | `6222021234567890123` → `****0123` |
| 手机号 | `1[3-9]` 开头 11 位 | `13812345678` → `138****5678` |
| 座机 | `0XX-XXXXXXX` | `010-12345678` → `010****78` |

脱敏作用于：事实正文、标题、`Source.Quote`。`Source.Quote` 也脱敏，是为了不通过来源
引文把号码漏出去；`ValidateBRDSources` 用同一套脱敏规则比对原文，所以引文仍然对得上。

计数（`Stats.Redaction`）只存类别与条数，**不存脱敏前的值**。

### 这是尽力而为，不是合规保证

- 带分隔符的号码（`138-1234-5678`、`6222 0212 3456 7890`）识别不到。
- 姓名、住址、病历描述、经营金额不在本次识别范围内（无法与正常业务数字区分）。
- 中文全角数字、图片里的号码、附件（PDF/Word）里的号码不在范围内——本阶段只读 Markdown。
- 材料本身的业务正文照常进入 `Text`；如果某条需求的正文整段都不必要，需要人工删除，
  解析器不会替你判断「这条信息是否必要」。

## 5. 可预期的失败与缺失

| 输入 | 产出 | 诊断 |
|---|---|---|
| 只有标题、没有正文 | 空事实 + 待确认问题 | `BRD_NO_REQUIREMENTS`、`BRD_NO_SCENARIOS`、`BRD_DOCUMENT_EMPTY` |
| 空字符串 | 同上 | 同上 |
| 章节标题存在、内容为空 | 该章节不产出事实 | `BRD_EMPTY_SECTION`（warn，点名是哪一节）；标题写「待补/待确认」时改为产出一条待确认问题 |
| 同一件事两处措辞不同 | 两条需求都保留 | `BRD_REQUIREMENT_CONFLICT`（warn）+ 一条指向两者的 `OpenQuestion` |
| 同一句话两处逐字重复 | 两条都保留 | `BRD_REQUIREMENT_DUPLICATE`（warn） |
| 提到「需验收」但没写谁验收 | 不猜角色 | `BRD_ACCEPTANCE_ACTOR_MISSING`（confirm）+ 一条待确认问题 |
| 动作句执行者未登记 | 不补角色 | `ACTOR_UNRESOLVED`（warn） |
| 来源指不到原文 | 事实保留，但是阻断 | `BRD_SOURCE_NOT_FOUND`（block） |
| 识别到敏感信息 | 事实已脱敏 | `BRD_SENSITIVE_REDACTED`（warn，类别×条数） |
| 章节有内容但认不出类型 | 不产出该节事实 | `BRD_SECTION_UNKNOWN`（warn） |

## 6. 清洗与结构

- 去 BOM、CRLF 与孤立 CR 统一成 LF（行号按归一化后的行算）。
- 去掉行内 HTML 标签（保留标签里的文字）、HTML 注释、图片；链接只留文字。
- 去掉加粗/斜体/行内代码符号与常见 HTML 实体。
- 表格：表头与分隔行不算事实；数据行按「表头：值；表头：值」进正文。
- 嵌套列表项并进上一条顶层事实（用「；」连接，行号区间延伸），不单独成一条需求。
- 代码围栏里的内容一律不产出事实。
- 超长行正常处理（标题截断到 40 字符并加「…」，正文不截断）。

## 7. 与 P1 模型的关系

- 只用了 T1 的既有类型：`ADRequirement` / `ADActor` / `ADScenario` / `ADBusinessRule` /
  `ADOpenQuestion` / `ADSourceLoc` / `ADMeta` / `DesignIssue` / `ADStableID`。
- 唯一新增：`ADSourceLoc` 追加 `lineStart` / `lineEnd`（omitempty，schema 同步）。
  原来的 `section` + `anchor` 只能定位到章节，落不到「哪一行」；「来源必须可定位」要求
  行级定位。旧账本没有这两个字段，往返字节不变。
- `BRDFactsADContract` 填五块后 `StampADSchemaVersion` 会标 `schemaVersion=2`（确实写了
  v2 各块）；`ValidateADDesignModel` 对本阶段的产出零阻断（`TestBRDFactsADContractPassesDesignValidation`）。

## 8. 诚实的覆盖率估计

拿仓库里现有的两份真实 BRD 跑过：

| 材料 | 结果 |
|---|---|
| `internal/seed/seed.go` 的悦府物业 BRD（24 行，含「业务目标/范围/待补章节/约束」） | 需求 4、角色 0、场景 0、规则 2、待确认 1；报 `BRD_NO_SCENARIOS` 与「没有场景识别」 |
| `docs/selftest-v32/il37ah/input/brd.md`（3 行，只有标题与一段说明） | 需求 0、角色 0、场景 0；报 `BRD_NO_REQUIREMENTS` 等 |

判断：

- **写成「一节一列表」的 BRD，需求与规则抽取基本可用**（每行一条，来源准到行）。
- **角色只在有「参与方」章节时能抽到**；靠正文推角色不会发生，所以角色缺失是常态，
  这正是 `ACTOR_UNRESOLVED` 存在的理由。
- **场景需要独立的场景章节**；只有「业务目标」列表时不会自动变成场景。
- 一份典型的 2-5 页中文 BRD（有清晰的「参与方/场景/规则/需求」小节、每节用列表写），
  预计能抽出：需求 70-90%、规则 60-80%、角色 70-90%（取决于是否单独列角色）、
  场景 50-70%（取决于是否写「谁做什么」而不是「系统应……」）。
- 一份自由散文式的 BRD（段落叙述、没有分节、没有列表），预计需求抽取不到 30%，
  大部分内容会被 `BRD_SECTION_UNKNOWN` / `BRD_NO_REQUIREMENTS` 指出而不是硬抽。
- 这些比例是**根据规则覆盖范围做的估计，不是在同一批材料上测出来的准确率**；
  要拿真实材料校准，应当用一份脱敏 BRD 跑一遍，逐条比对漏抽与误抽。

## 9. 回归断言

| 断言 | 位置 |
|---|---|
| 同一输入两次解析逐字节相同（含诊断） | `TestParseBRDFactsStableAcrossRuns`、`TestParseBRDFactsDeterministicJSON` |
| 正例：需求/角色/场景/规则/待确认齐全，角色不被实体污染 | `TestParseBRDFactsExtractsBusinessFacts` |
| 只有标题 / 空文档 / 空章节 | `TestParseBRDFactsTitleOnly`、`TestParseBRDFactsEmptyDocument`、`TestParseBRDFactsEmptySection` |
| 冲突两处都保留 + 待确认 | `TestParseBRDFactsConflictKeepsBoth` |
| 需验收但没写谁验收 | `TestParseBRDFactsAcceptanceWithoutActor` |
| HTML / 表格 / 嵌套列表 / 超长行 | `TestParseBRDFactsCleanMarkup` |
| CRLF 与 BOM | `TestParseBRDFactsCRLFAndBOM` |
| 来源五种失效方式全部阻断 | `TestValidateBRDSourcesCatchesDanglingSource` |
| 执行者未登记报 `ACTOR_UNRESOLVED` | `TestParseBRDFactsActorUnresolved` |
| 业务实体主语不报缺角色 | `TestParseBRDFactsEntityIsNotActor` |
| 脱敏 + 提示 + 报告不含原值 | `TestParseBRDFactsRedactsSensitive`、`TestParseBRDFactsRedactionKeepsSourceQuoteConsistent` |
| 接进 P1 契约零阻断、只填五块 | `TestBRDFactsADContractPassesDesignValidation` |

**反证**：把 `ValidateBRDSources` 的判定整段短路口（直接 `return nil`），
`TestValidateBRDSourcesCatchesDanglingSource` 的 5 个子用例全部变红，还原后全绿。
