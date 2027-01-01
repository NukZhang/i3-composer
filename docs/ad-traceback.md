# AD 构建后反查：证据矩阵、判据与交付闸（T12）

对应 Gitee `#IL48ZS` T12。本阶段做**构建后反查**：拿已授权的 AD 契约去核对**这一版
已构建代码**，把「契约说的每一样东西在代码里落在哪、运行断言有没有真的验过」排成一张
按稳定 ID 组织的证据矩阵，并在打 tag 前用它拦住「说的和做的不一致」。

**不做**：三轮评测（T13）。**不改**：P4–P11 的校验规则、授权语义与评测口径——反查只读
它们的结论（结构、授权、评测绑定、测试与验收清单），不另写一套判据。

代码位置：

| 件 | 位置 |
|---|---|
| 十个维度、代码抽取、矩阵行、失效与交付闸（纯函数） | `internal/domain/ad_traceback.go` |
| 反查事实 `ad.traceback.recorded` 与重放投影 | `internal/store/ad_tracebacks.go`，随 `store.Project` 一起算（非导出字段 `adTraces`，不进 `View` 的 JSON） |
| `GET/POST /api/artifacts/ad-traceback` | `internal/bff/ad_traceback.go` |
| 打 tag 入口的反查闸 | `internal/bff/release.go`（`tagUnit`，在 `CheckBlock` 之后、验收清单之前） |
| 生成器的事件接线（发布入口 / 订阅登记） | `internal/codegen/ddd.go`（`goEventsFile`、`javaEvents`） |
| 页面「反查」纯函数（原 `ADDesignPanel.vue` 已下线清理，现役 AD 工作台由 `PBCADPanel.vue` 等取代） | `web/src/adDesign.js` |

## 1. 输入、输出与四条边界

输入只有三样，都由调用方从账本读好再传进来：

1. 已确认的 AD 契约（v2 结构，`schemaVersion ≥ 2`）；
2. 这一版代码的文件树（HEAD 提交树里指向的代码制品版本）；
3. 这一版提交上的测试结果与验收清单。

输出是一份 `domain.ADTraceback`：矩阵行（`Rows`）、十个维度结论（`Dimensions`）、按行
统计的分布（`Counts`）、是否通过（`Passed`）与不通过原因（`Reasons`）。

四条边界：

- **纯函数**：`BuildADTraceback` 不读时钟、不读账本、不读文件系统。记录 ID（`TB-<unit>-<n>`）
  与时间由调用方给。同一份输入永远得到同一张矩阵。
- **绑定不复用即重写**：AD / AT / BRD / 授权四份摘要直接用 `domain.NewADEvaluationBinding`，
  失效判定直接调 `domain.ADEvaluationStaleness`。反查记录额外固定**代码制品版本号**
  （`Version.V`）、**提交号**（`Commit.No`）与**测试结果所在提交**（`TestCommit`）。
  失效原因码同评测的 `EVAL_STALE_AD / AT / BRD / AUTHORIZATION`，代码侧单列
  `TRACEBACK_STALE_CODE`。
- **判不了就写 unknown**：拿不到某类证据时写 `unknown` 并说清缺哪类证据，不按名字猜、
  不默认通过。只有真的比对过且对得上的对象才记 `ok`。
- **比对基准是已授权契约，不是测试期望**：代码与验收清单不一致时报偏离并写清两边各自
  该改什么，**不把断言改低去迁就代码**。

## 2. 三态以上：行与维度的取值

| 取值 | 含义 | 页面色调 | 算通过 |
|---|---|---|---|
| `ok` | 比对过且对得上（有代码落点或执行证据） | 绿 | 是 |
| `missing` | 契约有、代码没有 | 红 | 否 |
| `extra` | 代码有、契约没有（越界） | 黄 | 否 |
| `deviated` | 两边都有但对不上（方法、含义不同） | 红 | 否 |
| `unverified` | 清单上写了、没有任何执行证据（或执行失败） | 黄 | 否 |
| `unknown` | 判不了：缺某类证据 | 灰 | **否** |

硬规则：

- **`unknown` 不等于通过**：`Passed` 要求 `missing + extra + deviated + unverified + unknown == 0`，
  并且代码树、这一版测试结果、契约三样都在（`len(Code) > 0 && Test != nil && Contract != nil`）。
  缺证据不放绿（宪法 II）。`TestADTracebackUnknownNeverPasses` 钉住这条。
- **`unknown` 也不冒充问题**：它不进 `Missing/Extra/Deviated`，单列在 `Counts.Unknown`
  与 `Reasons` 的「判不了 · 维度名：原因」里。页面把它显示成「判不了」，不是「不通过」。
- 一个维度判不了不影响其它维度给结论；十个维度各自独立。
- 行级结论优先级：`extra` > `deviated` > `missing` > `unverified` > `unknown` > `ok`。
  `unknown` 只有在整行没有任何可判的问题、但这一行的断言判不了时才出现。

### 每个对象行的路由（`Route`）

| 情况 | `Route` | 为什么 |
|---|---|---|
| `extra`（代码有、契约没有） | `design` | 多出来的接口/主题/表说明契约边界没写全（数据所有权、协作关系），先补契约并重新授权 |
| `missing` / `deviated` | `development` | 照着已授权契约改实现 |
| `unverified`（断言没验） | `development` | 补执行证据，不放宽断言 |
| `unknown` | 空 | 证据不够，不指路 |
| 一行同时命中多类 | `design` 优先 | 契约没定下来之前，改代码没有可对的基准 |

`TestADTracebackRowRoutes` 逐类断言。

## 3. 十个维度的判据

维度 key 是页面与账本的稳定键，不许改名（`domain.ADTracebackDimensions()`）。每维都有
「真实抽取」：从代码里认写法，不是数个数。

### 3.1 路由（`route`）

- 契约侧：`APIs[].Method + Path`，键为 `METHOD 路径`。
- 代码侧（Go）：`mux.HandleFunc("POST /api/accept", …)`；只认带方法前缀的字面量。
- 代码侧（Java）：`new Route("GET", "/path", …)` 路由表；Spring 控制器的类级
  `@RequestMapping` 前缀 + 方法级 `@GetMapping/@PostMapping/…`（只在没有 `Route` 表的
  文件里按前缀拼，避免同一接口被拼两遍）。
- 判定：契约有、代码没有 → `missing`；路径在但方法不同 → `deviated`（同一路径换个动词
  就是另一个契约）；代码注册了契约没有的 → `extra`。
- **平台固定路由不算多余**：`GET /healthz`、`GET /api/v1/meta`、`GET /favicon.ico`、
  `GET/POST /api/options`、`GET/POST /api/inbounds` 由生成器/运行时固定写入，契约本来不登记
  （`adTraceRuntimeRoutes`，要新增必须同样由平台固定提供）。

### 3.2 字段 / DTO（`field`）

- 契约侧：旧五块 `entities[].fields` 与 v2 聚合内 `aggregates[].entities[].fields`；
  接口入参摘要 `apis[].request`（自由文本，只拆逗号/顿号/分号分隔的标识符形状）。
- 代码侧：Go 结构体的 `json:"…"` tag；DTO 名按「方法小写 + 路径段」推（`POST /api/accept`
  → `PostAcceptRequest`）。
- 判定：契约字段在 json tag 里没有 → `missing`；代码多出契约没声明的字段 → `extra`。
- **两类实体判法不同**（这是本维最容易被误判成「实现漏了」的地方）：
  - 旧五块 `entities` 是生成器的直接输入，代码里没有带字段的结构就是 `missing`；
  - v2 聚合内实体生成器不落结构（只落 `entities` 块）。它们在代码里**真的出现**时照常比字段；
    没有出现只在 `Note` 里写「N 个 v2 聚合内实体不在生成物里，未参与字段比对」——
    不报缺失，也不把整维判成 ok 之外的状态（`Note` 不改变 `Status`）。
- 另一处判不了：生成器的 Go DTO 是 `Fields map[string]string` 骨架、入参/出参没逐字段建模时，
  写进 `Reason` 记 `unknown`，不把骨架当成「缺了所有字段」。

### 3.3 错误码（`error_code`）

- 契约侧：`apis[].errors[]` 的 `Code` 与 `Meaning`。
- 代码侧：`ErrCode*`（Go）/ `CODE_*`（Java）常量，含义取**紧挨着的上一行注释**
  （隔空行或别的语句就不收——远处注释不是含义）。
- 判定：契约有、代码没有 → `missing`；**码存在但含义对不上** → `deviated`（去空白与
  标点后不等即视为不同，提示两边改成同一句）；代码有契约没有 → `extra`。

### 3.4 权限（`permission`）

**这一维永远只给落点、不给 ok**——AD 里能表达权限的只有参与者 / 用例与接口消费方，
代码里对应的是鉴权注解、中间件与角色常量，两者没有稳定对应字段，**不按名字猜**。
`Status` 恒为 `unknown`，`Reason` 按情况写：

| 情况 | 判不了的写法 |
|---|---|
| 读不到代码树 | 「读不到这一版代码的文件树，权限判不了」 |
| AD 没有参与者也没有消费方 | 「这一版 AD 没有声明参与者或接口消费方，没有可比的权限对象」 |
| 代码里没有可识别的鉴权落点 | 「代码里没有可识别的鉴权注解 / 中间件 / 角色常量，权限判不了（缺代码侧证据）」 |
| 有鉴权落点、AD 没有接口级权限声明 | 「代码里有 N 处鉴权落点，但 AD 只有参与者与消费方、没有接口级权限声明：逐条归属判不了」 |

要让它变成可判，需要契约侧长出「接口 → 允许角色」的稳定字段（本阶段不动 AD 模型）。

### 3.5 发布与消费（`event`）

- 契约侧：`events[]` 与 `eventSpecs[]` **按主题归并**（与 `web/src/adDesign.js` 的
  `mergeEventsByTopic` 同一口径）：同一主题的 pub 记生产者、sub 记消费者。契约把同一主题
  拆成发布条目与订阅条目是合法形状，按条目比会造出假「多余」。
- 代码侧：`.Publish(<主题或常量>, …)` 与 `.Subscribe(<主题或常量>, …)` 的调用点；参数是
  常量名时解析常量值，解析不到就跳过（认不出来的接线不算证据）。生成器现在会写出
  `Wire(bus)`（订阅登记）与 `PublishXxx`（发布入口），Java 侧对应 `wire(EventBus)`。
- 判定：契约要的某一侧没有接线 → `missing`，并**点名缺的是 producer 还是 consumer**；
  代码在发/订契约没有的主题 → `extra`。
- **发布条目上的 `Consumers` 不算本单元的订阅**：那是「别的单元来订阅」。把它算成本单元
  必须有 `Subscribe`，会让每一条跨单元事件都判缺失。
- 代码里既没有 Publish 也没有 Subscribe 调用（这一版没有事件接线层）→ `unknown` 并写清
  「代码里没有可识别的 Publish / Subscribe 接线」，**不判成每条主题都缺接线**。
  例外：这些调用**只出现在测试文件里**时不算「没有接线层」——测试里接过不算生产接上，
  按缺 producer / consumer 判 `missing`（见第 10 节）。

### 3.6 数据库迁移（`migration`）

- 契约侧：`tables[]` 的表名（小写、去 schema）与列。
- 代码侧：`db/migration` 下 SQL 的 `CREATE TABLE` / `ALTER TABLE` 与列（第一层括号内、
  跳过 `primary / unique / constraint / index / foreign / check` 开头的行）。
- 判定：契约有表、代码没有建表 → `missing`；契约列在代码建表里没有 → `missing`
  （`表.列`）；**代码建了契约没有的表 → `extra` = 越界写库**，提示「越界写库」。
- 这一版代码完全没有 SQL（生成器的 Go 路径用内存仓储）→ `unknown` 并写「这一版代码里
  没有数据库迁移（没有 db/migration 下的 SQL），表判不了」，不把整类单元一律拦死。

### 3.7 事务（`transaction`）

- 契约侧：只有**同时带不变量与命令/状态迁移**的聚合才算声明了事务边界
  （`aggregates[].invariants` 非空，且 `commands` 或 `stateMachine` 非空）。AD 没这样
  声明就不补需求。
- 代码侧：`transactionTemplate.execute`、`.Begin` / `.BeginTx(`、`BEGIN TRANSACTION`、
  `@Transactional`。
- 判定：有需求、代码里一个事务落点都没有 → `missing`（点名聚合 ID）；有落点 → `ok`。
- AD 没声明 → `unknown`（「这一版 AD 没有声明事务边界」）；代码没有持久化层
  （既无 SQL 也无事务 API）→ `unknown`（「这一版代码没有持久化层」），不把骨架的
  内存仓储判成「实现漏了事务」。

### 3.8 依赖（`dependency`）

- 契约侧：`dependencies[].unit`。
- 代码侧：Go `import "i3/<unit>/…"`（排除本单元自己的包），以及 `go.mod`。
- 判定：代码里有跨单元引用、但契约声明的某个依赖没被引用 → `missing`；代码 import 了
  契约没声明的单元 → `extra`。依赖指向的单元**是否存在**由生成闸判
  （`DEPENDENCY_UNREGISTERED`），这里不重复。
- **代码里一处跨单元引用都没有时判 `unknown`**，写清「契约声明了跨单元依赖，但代码里没有
  可识别的跨单元引用（import）或调用点」。生成器的 Go 骨架是单模块、按架构规则跨单元只经
  API / 事件，本来就不 import 别的单元；把这种骨架的每条依赖都判缺失，等于拿生成器的能力
  边界去定罪实现。若代码里有接线（哪怕只接了一条），其余没接上的仍是实打实的 `missing`。

### 3.9 状态变化（`state`）

- 契约侧：`stateTransitions[]` 的 `from / to` 与聚合内 `stateMachine[]` 的 `from / to`。
- 代码侧：命名含 `STATUS` / `STATE` 的常量（值转小写）。
- 判定：契约状态在代码里没有常量 → `missing`；代码有契约 stateMachine 没有的状态 → `extra`。
  迁移函数名**不参与比对**（生成器不生成迁移函数，按名字猜等于编造）。
- **代码里一个状态常量都没有时判 `unknown`**（「这一版代码没有状态常量（命名含 STATUS / STATE
  的常量）」）：生成器的 Go 骨架只落实体、不落状态机，把它判成「每个状态都漏了」同样是把
  生成器边界当成实现缺陷。

### 3.10 运行断言（`assertion`）

- 契约侧：`acceptanceScenarios[].id`。
- 证据侧：**这一版提交**上的测试结果（`TestsByCommit[HEAD]`，别的提交的结果不能顶）与
  验收清单（`checks[]`，`ST == pass`）。
- 判定三层，缺一层就判不了：
  1. 读不到这一版提交上的测试结果 → 全部 `unknown`；
  2. 测试结果不属于这一版提交 → 全部 `unknown`，写清「测试结果出自提交 X，不是这一版提交 Y」；
  3. 有测试结果时逐条按 ID 找：在失败列表 → `unverified`；在通过列表或验收清单通过 →
     `ok`；两边都没有 → `unverified`（清单上写了这一条，但没有任何执行证据说明它验过）。
- **总通过率不顶单条场景**：逐条按 ID 找，找不到就报未验证。
- 契约没有验收场景 → `unknown`。

## 4. 矩阵行怎么组织

- **每条需求一行**（即使它没挂任何契约对象也要出现——「需求没落到任何代码」本身是结论）。
  行上带：业务规则、聚合、接口键、事件主题、表名、验收场景、代码落点与问题。
- **契约里存在、但没有任何需求追溯到的对象**（事件 / 表 / 接口）各自单独成行，
  `RequirementID` 为空；它们不是「多余」，有问题就跟着对应维度的问题走。
- **代码里多出来的对象**单独成行（`Status=extra`、`Route=design`），保证越界对象在矩阵
  里被点名，而不是消失在一句总结里。
- **其余问题对象一律兜底成行**：状态、依赖、错误码、实体、场景等跨切面对象没有被任何需求行
  收进去时，也各占一行。行是计数单位、`Passed` 只看行，一个问题对象不进行，它的缺失就只留在
  维度清单里、矩阵却显示「通过」——那正是「把没比对的说成通过」。
- 读不到代码树 / 读不到契约时，矩阵只留一行 `unknown` 并写清原因，**不写出一堆假 ok 行**。

## 5. 失效（stale）与交付闸

### 5.1 失效

`domain.ADTracebackStaleness(rec, cur)`：四份摘要走 `ADEvaluationStaleness`（同一套代码、
同一套「读不到当前值也算失效」口径），代码制品版本与提交号单独比：

| 情况 | 写法 |
|---|---|
| 代码制品版本变了 | `TRACEBACK_STALE_CODE：代码制品版本已变更` |
| 提交号变了 | `TRACEBACK_STALE_CODE：提交号已变更` |
| 读不到当前代码版本 / 提交号 | `TRACEBACK_STALE_CODE：判不了：当前读不到……` |

失效记录不得作为交付依据，也不回头采用更早的记录。

### 5.2 闸的位置与三个码

`domain.ADTracebackGate(rec, c, cur)` 是唯一判据，调用点在 `tagUnit`
（`internal/bff/release.go`），位置在「结构闸 → `SpecTagBlock` → digest → 测试在 HEAD
全过 → 运行修复检查」之后、「验收清单（`CheckBlock`）与单元闸」之前：

```go
// 3.5 构建后反查（Gitee #IL48ZS T12）
if domain.ParseKind(u.Kind) == domain.KindPBC {
    if block := s.adTracebackTagBlock(r, v); block != nil {
        return fmt.Errorf("%w：%s：%s，不能打 tag", errBadRequest, block.Code, block.Text)
    }
}
```

为什么放这里：反查比对的是**这一版已构建的代码**与**这一版提交上的测试结果**；放在测试
检查之前会让「没构建完的代码」也去反查，结论没有意义。为什么只对 PBC：`tagUnit` 里的
结构闸本来也只对 PBC 单元判，PBC 与 Agent 单元的交付证据不同源，反查与它们同一口径。

| 结论 | code | 说明 |
|---|---|---|
| 没有记录 | `AD_TRACEBACK_REQUIRED` | v2 设计还没反查过 |
| 记录失效 | `AD_TRACEBACK_STALE` | 逐份点名 `EVAL_STALE_*` / `TRACEBACK_STALE_CODE` |
| 矩阵不通过 | `AD_TRACEBACK_BLOCKED` | 写出第一条原因（哪一行、什么 code、什么对象） |

**迁移取舍**：`ADTracebackRequired(c)` 只看 `EffectiveADSchemaVersion(c) >= 2`；旧五块
契约（0/1）不新增要求，存量单元不会一夜之间无法打 tag。没有结构时由授权闸说「没有可授权
的对象」，反查不重复。

GET 视图里的 `gate` 比的是**落账的最后一条记录**与「现在」——拿刚现算出来的矩阵跟它自己
的摘要比，永远相等，失效就永远判不出来。没有记录时按「要求反查」给结论。

## 6. HTTP 面

### GET `/api/artifacts/ad-traceback?pbc=<unit>`

| 字段 | 说明 |
|---|---|
| `rows` / `dimensions` / `counts` / `passed` / `reasons` | 服务端按契约 + 这一版代码 + 测试现算的矩阵 |
| `codeVersion` / `commitNo` / `testCommit` | 这次比对的是哪一版代码、哪一版测试 |
| `binding` | AD / AT / BRD / 授权四份摘要 |
| `dimensionSpecs` | 维度固定顺序与显示名（页面不自己内置文案） |
| `summary` | 一句话结论 |
| `gate` | `applicable` / `passed` / `code` / `detail` / `block` |
| `etag` | 写接口的前置条件（版本号@结构摘要#评测写次数#反查写次数） |
| `canRecord` / `recordBlocked` | 当前会话能不能落记录；不能时写清原因 |

单元不存在 / 未登记 → **404**；没有结构或旧五块契约 → **404** 并说清是哪种。未达
`ActAcceptProto` → **403**。

### POST `/api/artifacts/ad-traceback?pbc=<unit>`

请求体只带留痕字段：

```json
{ "caseId": "case-001", "note": "首轮反查", "expected": "1.0.2@ab12cd34ef56#0#0" }
```

- `caseId` 必填，空 → **400**。
- **不接受请求体自报 `passed` / `counts` / `rows`**：写了也不读，结论一律由
  `domain.BuildADTraceback` 重算（`TestADTracebackPostRecomputesAndRecords` 用自报
  `passed=true, counts.ok=99` 的请求体验证落账结论仍是服务端算的 `false`）。
- 权限与评测同一口径：读 `ActAcceptProto`，写要求已签名会话（未签名 → **403**）。
- CAS 冲突 → **409**，`code = AD_TRACEBACK_CONFLICT`，带 `expected` 与 `retryable`。
- 成功 → **201**，回 `id`（`TB-<unit>-<n>`）/ `unit` / `caseId` / `passed` / `counts` /
  `reasons` / `etag`。

记录只追加：重查就是再 POST 一次，旧记录仍可读（`ADTracebacks().Records`）。

## 7. 账本与重放

事实类型 `ad.traceback.recorded`，与授权、AD 版本线、评测同一本账（同一条哈希链）。

- 投影 `store.ProjectADTracebacks` 与 `ProjectADEvaluations` 同构：`View` 上挂**非导出**
  字段 `adTraces`，**不进 `View` 的 JSON**；旧账本没有这条事实时，重放与序列化字节不变
  （`TestProjectADTracebacksLegacyLedgerUnchanged` 断言 `adTraces / adTrace / tracebacks`
  三个键都不出现）。
- 载荷里的单元与本账不一致 → 重放报错，不把记录归到错的单元名下送出去
  （`TestProjectADTracebacksRejectsUnitMismatch`）。
- 读坏了如实报错，不当成「没有反查」——那会把写坏的账本读成「这一版还没查」。

## 8. 页面：「反查」分区

原 `ADDesignPanel.vue`（已作为 0 源码引用旧组件下线清理，现役界面已由 `PBCADPanel.vue` 等取代；纯函数保留于 `web/src/adDesign.js`）曾提供「反查」页签，三块：

1. **横幅**：结论（通过 / 不通过 / 判不了 / 不适用）、代码版本与提交、测试所在提交、
   绑定摘要、闸的结论；
2. **维度清单**：十个维度按固定顺序，显示状态、比对对象数、缺失/多余/偏离/未验证清单、
   判不了的原因与「这一维有一部分判不了」的说明；
3. **证据矩阵**：按需求分组（未挂需求的对象单独一组），每行显示业务规则、聚合、接口、
   事件、表、代码落点、运行断言与问题；行尾给路由（`回设计并重新授权` / `回开发`）。
   缺失 / 多余 / 偏离 / 未验证 / 判不了 用不同色调区分（`t-ok` / `t-err` / `t-warn` /
   `t-gray`）。
4. **落记录**：案例 ID 与备注；不能落时显示原因；页面写死一句「不得为了通过而改低断言」。

页面只做展示：结论、计数与文案全部来自服务端字段，页面**不出现任何 issue code 字面量**
（`web/test/adStructureCodes.test.mjs` 扫全部 `web/src`）。未知与合作方判定由
`web/src/adDesign.js` 的纯函数（`tracebackSummary` / `tracebackDimensions` /
`tracebackRows`）完成，测试在 `web/test/adDesign.test.mjs`。

## 9. 注入拦截的证据

两个硬要求的注入各跑一遍，都是「注入 → 反查拦 → 打 tag 400 → 改回 → 复验通过」，
断言写在 `internal/bff/ad_traceback_test.go`，走的是真实 HTTP 入口与真实账本。
9.3 是隔离实例上的真实链路，9.4 是反向对照（改弱判定必须让用例变红）。

### 9.1 缺事件消费（删掉订阅接线）

`TestADTracebackInjectedMissingConsumerIsBlocked`：基线是生成器产出的代码（`Wire(bus)`
里有一行 `_ = bus.Subscribe(TopicAcceptSubmitted…)`）。

1. 删掉 events 里那一行订阅登记，造一条新 HEAD（新代码版本 + 新提交 + 测试与验收清单）；
2. `GET /api/artifacts/ad-traceback`：`event` 维 `missing` 含 `accept.submitted`；
3. `POST`：`passed=false`；
4. `POST /api/units/<unit>/tag`：**400**，正文含 `AD_TRACEBACK_BLOCKED` 与
   `accept.submitted`（实测日志：
   `AD_TRACEBACK_BLOCKED：反查不通过：…accept.submitted（TRACEBACK_MISSING 契约事件主题 accept.submitted 在代码里缺 consumer 接线…），不能打 tag`）；
5. 把订阅行加回去、再落新 HEAD：`event` 维 `ok`，`POST` `passed=true`，打 tag **201**。

### 9.2 越界写库（SQL 建了契约没有的表）

`TestADTracebackInjectedExtraTableIsBlocked`：基线是只有 `acceptance` 表的迁移。

1. 加一条 `V002__audit_extra.sql`，建契约里没有的 `audit_extra` 表；
2. `GET`：`migration` 维 `extra` 含 `audit_extra`；
3. `POST`：`passed=false`；
4. 打 tag：**400**，正文含 `audit_extra` 与「越界写库」（实测日志：
   `AD_TRACEBACK_BLOCKED：反查不通过：…audit_extra（TRACEBACK_EXTRA 代码建了表 audit_extra，但已授权契约里没有这张表（越界写库）），不能打 tag`）；
5. 删掉那条 SQL、再落新 HEAD：`migration` 维 `ok`，`POST` `passed=true`，打 tag **201**。

### 9.3 隔离实例上的真实链路（2026-12-19，本机 daprd + Redis）

独立实例：`--app-id=t1248`、`keyPrefix=t1248`、`ADDR=:18170`、`LEDGER_PREFIX` 为空、
`SEED_DEMO=0`。全部经 curl 走真实 HTTP 与真实账本：

| 步骤 | 实际结果 |
|---|---|
| 建项目 / 单元 / AD 正文 | `201`，AD `1.0.1` |
| 确认 v2 结构（`PUT ad-structure action=confirm`） | `201`，AD `1.0.2`，`resolution.authority=structure` |
| 授权 | `201`，`grantId=ADG-tb12-1` |
| 落评测（review 项全 pass） | 第一次 `passed=false`（`DEPENDENCY_UNREGISTERED @ dependencies[0]`）→ 登记 `fee` 单元后 `EV-tb12-3 passed=true total=100` |
| 跑工作项（生成 → 提交 → 测试 → 评审 → 构建） | `run=verified`，提交 `1.0.2`，测试 `6/6`，代码制品 `1.0.12` |
| `GET /api/artifacts/ad-traceback` | `codeVersion=1.0.12`、`commitNo=1.0.2`、`testCommit=1.0.2`；`route/field/event` 三维 `ok`；`error_code/permission/migration/transaction/dependency/state` 六维 `unknown` 并各自写清原因；`assertion` 维 `unverified`（两条 AT 尚未人工验收） |
| 人工验收两条 AT 后重读 | `passed=true`，`counts={ok:4}`，`summary=反查通过：4 行全 ok，代码版本 1.0.12（1.0.2）` |
| `POST /api/units/tb12/tag`（无记录） | `400`：`AD_TRACEBACK_REQUIRED：这一版 v2 设计还没有构建后反查记录，不能打 tag` |
| `POST /api/artifacts/ad-traceback` | `201`，`TB-tb12-1`，`passed=true`，`etag=1.0.6@7c2a4adfb71e#3#1` |
| 再打 tag | `201`，`tag=v1.0.0`，`pooled=true` |
| 改一版 AD（新增契约接口 `GET /api/accept/audit`，代码里没有） | `GET` 返回 `route` 维 `missing=[GET /api/accept/audit]`；`gate.code=AD_TRACEBACK_STALE`，`detail=反查记录已失效：EVAL_STALE_AD：AD 结构已变更`——闸比的是**落账的那条记录**，不是刚现算的矩阵 |

这一轮同时暴露并修掉了三处「判不了被写成缺失」的问题（字段维的 v2 聚合内实体、依赖维与
状态维在骨架里没有接线层），三处都改成 `unknown` 并写清缺哪类证据；矩阵行也补了兜底，
保证跨切面的问题对象不会只留在维度清单里。

### 9.4 反向对照（把新判定删掉/改弱，用例必须红）

每一条都先备份、改一处、跑测试、恢复、再跑测试：

| 改弱的位置 | 变红的用例（实际输出） | 恢复后 |
|---|---|---|
| 事件维：去掉「契约要的某一侧没接线 → missing」 | `TestADTracebackEvents/缺订阅接线_→_缺失`：「应判事件缺失：… Status:ok Missing:[]」；`TestADTracebackInjectedMissingConsumerIsBlocked`：「删掉订阅接线后事件维度应判 missing：… status:ok」 | 绿 |
| 迁移维：去掉「代码建了契约没有的表 → extra」 | `TestADTracebackMigration/代码建了契约没有的表_→_多余，回设计`：「应判多余表：… Status:ok Extra:[]」；`TestADTracebackInjectedExtraTableIsBlocked`：「越界建表应判 extra：… status:ok」 | 绿 |
| `Passed` 不再计入 `Unknown` | `TestADTracebackUnknownNeverPasses/测试结果不属于这一版提交`：「判不了不得通过：… Passed:true」 | 绿 |
| 摘掉打 tag 入口的反查闸 | `TestADTracebackTagGateLifecycle`：「没有反查记录时应拦打 tag 并点名：201 … tag:v1.0.0」；两个注入用例同样 201 放行 | 绿 |
| 页面：把 `unknown` 的色调改成通过色 | `状态文案与色调：unknown 不等于 ok`（`# fail 1`） | `# pass 46 / # fail 0` |

## 10. 注释与测试文件

抽取层拿到的是一版代码的文件树（字符串），不是编译器产物。所以「真的接上了」这件事
必须先自己判：**注释掉的注册不是注册，测试里的接线不是生产接线**。

### 10.1 先剥注释，再跑正则

`adTraceStripComments` 在跑任何一条正则之前，把注释字符逐个换成空格、换行原样保留，
然后才交给既有的 `mux.HandleFunc`、`bus.Subscribe/Publish`、`create table`、`@Mapping`
等正则——**口径一个字都没改**，只是不再把注释里的字面量当成代码。

| 语言 | 剥什么 | 保留什么 |
|---|---|---|
| Go | `//` 到行尾、`/* … */` | `"…"` 与 `` `…` `` 里的内容（URL 的 `http://`、正则里的 `//`） |
| Java | `//` 到行尾、`/* … */` | `"…"`、`'c'`、文本块 `"""…"""` |
| SQL | `--` 到行尾、`/* … */` | `'…'` 与 `"…"` 里的内容 |

三条实现约束：

- **字符位置不变**：注释字符替换成空格，行号与行内偏移和原文一一对应，落点位置仍能
  指回原文件；未闭合的块注释剥到文件末尾（注释没写完更不是接线）。
- **字符串里的 `//` 不是注释**：`const docsURL = "http://example.com/a//b"` 这类行
  原样保留，否则它后面的注册会被一并剥掉，路由反而误判成缺失。有用例钉住这一条。
- **只认本语言的写法**：Go / Java 的 `--` 不是注释，SQL 的 `//` 也不是——按扩展名选。

注释被剥掉之后，「只剩注释」的写法自然落到缺失：`// mux.HandleFunc("POST /api/accept")`
不再被路由正则命中，判 `missing`；`-- CREATE TABLE audit_extra (...)` 不再被建表正则命中，
**不会**被判成越界写库（此前一句注释就能让反查挡住打 tag，是反方向的误判）。

错误码的「含义」仍从原文注释取（`materialsFromComments`）：常量本身在剥过注释的行上认，
含义读原文的上一行——两份文本逐行对齐，不会把注掉的常量当常量，也不会丢含义。

### 10.2 测试文件不算接线证据

判据只看路径（`adTraceIsTestFile`）：

| 判成测试资产 | 例子 |
|---|---|
| Go | `*_test.go` |
| Java | `*Test.java` / `*Tests.java` / `*IT.java` |
| JS / TS | `*.test.js` / `*.test.ts` / `*.test.jsx` / `*.test.tsx` / `*.spec.js` / `*.spec.ts` |
| 路径段 | `test/`、`tests/`、`testdata/`、`__tests__/`（含 `src/test/java/…`） |

测试资产里**不算接线**的：路由注册、发布 / 订阅、建表 / 改表、事务边界、鉴权落点。
**仍照常读**的：结构体与字段（`json` tag，字段比对要用）、常量（主题 / 错误码 / 状态值，
它们被生产代码引用，值本身与文件是不是测试无关）。

为什么必须区分：生成的 Go 工程里 `interfaces/events/bus_test.go` 本来就有
`bus.Subscribe(topic, …)`，`router_test.go` 会真的发请求、`app/gateway_test.go` 会建
内存仓储。把测试里接过、测过当成生产接上了，等于让「只在测试里注册」通过交付闸——
而发布出去的是生产代码。

**「只在测试里接过」不等于「判不了」**：事件维区分两件事——

- 生产代码里一次 Publish / Subscribe 都没有、测试里也没有 → 这一版没有事件接线层，记
  `unknown` 并写清缺哪类证据；
- 生产代码里没有、**测试里出现过** → 测试里接过不算生产接上，落到逐主题比对，按要求
  的一侧判 `missing`（点名 producer / consumer）。

第二种情况如果退化成「判不了」，删掉生产接线只留测试接线就又能通过交付闸了。

### 10.3 用例与反向对照

- 领域层 `TestADTracebackIgnoresComments`：Go 行注释路由、Go 块注释路由、Java 只剩注释
  的 `@PostMapping`、注释掉唯一订阅、SQL 行注释里的建表（并加一句「同一段改成真建表必须
  判多余」的对照）、字符串 URL 里的 `//` 不算注释。
- 领域层 `TestADTracebackIgnoresTestFiles`：生产接线删掉只剩 `events_test.go`、生产路由
  删掉只剩 `router_test.go`、`test/fixtures/schema.sql` 不算迁移层。
- HTTP 层 `TestADTracebackIgnoresCommentedAndTestOnlyWiring`：注释掉订阅 → 事件缺 consumer
  → 落记录 `passed=false` → 打 tag 400 点名 `accept.submitted`；同一版的 SQL 注释建表
  不被判成越界写库；只留测试接线仍被拦；恢复后 `passed=true`、tag 201。
- 反向对照：把 `adTraceStripComments` 换成原文（不剥注释），上述注释用例全部变红；把
  `adTraceIsTestFile` 过滤去掉，三条测试文件用例全部变红。恢复后全绿。

## 11. 本阶段没验证的

- **没有真实模型凭据**：反查的对象是夹具里生成的代码。真实模型的代码风格（不同的路由
  写法、框架、分层）会让部分抽取认不出来——那些情况一律落 `unknown`（判不了），不会
  落成假 `ok`；但「覆盖了多少种写法」这件事本阶段没有实测。
- **权限维度不可判**：AD 没有接口级权限声明，这一维永远 `unknown`（见 3.4），要它可判
  得先改 AD 模型，本阶段不做。
- **Java 侧字段维度**：Java 生成物是 record，字段与 AD 摘要没有稳定对应，字段维度对
  Java 记判不了（路由、错误码、事件、迁移、事务照常判）。
- **T13 三轮评测**不在这里。
