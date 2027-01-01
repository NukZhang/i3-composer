package domain

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// AD 构建后反查（Gitee #IL48ZS T12）。
//
// 这一层回答「构建出来的这一版代码，是不是那一份被授权的设计」。输入只有三样：
// 已确认的 AD 契约、这一版代码的文件树、这一版提交上的测试结果与验收清单；
// 输出是一张按稳定 ID 排的证据矩阵：每一行给出契约对象在代码里落在哪、运行断言
// 有没有真的验过，以及问题该回到设计还是回到开发。
//
// 四条边界：
//   - 纯函数：不读时钟、不读账本、不读文件系统。时间、记录 ID 与「哪一版代码」由
//     调用方给，同一份输入永远得到同一张矩阵。
//   - 绑定摘要不另造一套：AD / AT / BRD / 授权四份摘要直接复用
//     NewADEvaluationBinding 的结果，失效判定直接调 ADEvaluationStaleness。
//     反查记录额外固定代码制品版本号、提交号与测试结果所在提交。
//   - 判不了就写 unknown 并说清缺哪类证据，不按名字猜、不默认通过。只有真的
//     比对过且对得上的对象才记 ok。
//   - 比对对象是**已授权契约**，不是测试期望。代码与验收清单不一致时报偏离，
//     并指出两边分别该怎么改，绝不把断言放宽去迁就代码。
//
// 判据与「判不了」的写法逐条写在 docs/ad-traceback.md。

// 矩阵行与维度结论的取值。页面按它们染色，测试按它们断言。
const (
	ADTracebackOK         = "ok"
	ADTracebackMissing    = "missing"
	ADTracebackExtra      = "extra"
	ADTracebackDeviated   = "deviated"
	ADTracebackUnverified = "unverified"
	ADTracebackUnknown    = "unknown"
)

// 问题该回到哪里处理（每行只能二选一，写不出就留空）。
//
// 规则：
//   - 代码里有、契约里没有（extra）→ design：契约缺对象，先回设计并重新授权；
//   - 契约有、代码缺或对不上（missing / deviated）→ development：照着已授权契约改实现；
//   - 运行断言没验（unverified）→ development：补验证，不放宽断言；
//   - 判不了（unknown）→ 空：证据不够，不指路。
//
// 一行同时命中多类时 design 优先：契约没定下来之前，改代码没有可对的基准。
// 为什么 extra 也回设计：多出来的接口、主题、表意味着契约边界没写全（数据所有权、
// 协作关系），补契约并重新授权之后才谈得上把实现收回；只在开发端删代码会让
// 「谁允许它写这张表」永远没有答案。
const (
	ADTracebackRouteDesign      = "design"
	ADTracebackRouteDevelopment = "development"
)

// 反查的稳定 code。同一判据永远同一个码。
const (
	// CodeADTracebackRequired 表示这一版代码还没有反查记录。
	CodeADTracebackRequired = "AD_TRACEBACK_REQUIRED"
	// CodeADTracebackStale 表示记录的绑定摘要或代码版本与当前不符。
	CodeADTracebackStale = "AD_TRACEBACK_STALE"
	// CodeADTracebackBlocked 表示矩阵里有缺失、多余、偏离或未验证的关键断言。
	CodeADTracebackBlocked = "AD_TRACEBACK_BLOCKED"

	// 行级诊断码。页面与测试按它们区分「缺 / 多 / 偏 / 没验」。
	CodeTraceRowMissing    = "TRACEBACK_MISSING"
	CodeTraceRowExtra      = "TRACEBACK_EXTRA"
	CodeTraceRowDeviated   = "TRACEBACK_DEVIATED"
	CodeTraceRowUnverified = "TRACEBACK_UNVERIFIED"

	// CodeTracebackStaleCode 是「代码制品版本 / 提交号与当前不符」的失效原因码。
	// 四份摘要的失效原因复用评测的 EVAL_STALE_*；代码版本不在评测绑定里，
	// 单独一个码，页面据此点名「代码变了」而不是「设计变了」。
	CodeTracebackStaleCode = "TRACEBACK_STALE_CODE"
)

// 代码位置的种类。页面按它分组；测试按它断言「这一维抽到了什么」。
const (
	ADTraceLocRoute       = "route"
	ADTraceLocDTO         = "dto"
	ADTraceLocErrorCode   = "error_code"
	ADTraceLocMigration   = "migration"
	ADTraceLocPublisher   = "publisher"
	ADTraceLocSubscriber  = "subscriber"
	ADTraceLocTransaction = "transaction"
	ADTraceLocRepository  = "repository"
	ADTraceLocDependency  = "dependency"
	ADTraceLocState       = "state"
)

// 维度 key（页面分组与记录字段的稳定键，不许改名）。
const (
	ADTraceDimRoute       = "route"
	ADTraceDimField       = "field"
	ADTraceDimErrorCode   = "error_code"
	ADTraceDimPermission  = "permission"
	ADTraceDimEvent       = "event"
	ADTraceDimMigration   = "migration"
	ADTraceDimTransaction = "transaction"
	ADTraceDimDependency  = "dependency"
	ADTraceDimState       = "state"
	ADTraceDimAssertion   = "assertion"
)

// ADTracebackDimensionSpec 是维度的固定顺序与显示名（页面按它分组）。
type ADTracebackDimensionSpec struct {
	Key   string `json:"key"`
	Label string `json:"label"`
}

// ADTracebackDimensions 返回十个维度的固定顺序（返回副本）。
func ADTracebackDimensions() []ADTracebackDimensionSpec {
	out := make([]ADTracebackDimensionSpec, len(adTracebackDimensions))
	copy(out, adTracebackDimensions)
	return out
}

var adTracebackDimensions = []ADTracebackDimensionSpec{
	{Key: ADTraceDimRoute, Label: "路由"},
	{Key: ADTraceDimField, Label: "字段 / DTO"},
	{Key: ADTraceDimErrorCode, Label: "错误码"},
	{Key: ADTraceDimPermission, Label: "权限"},
	{Key: ADTraceDimEvent, Label: "发布与消费"},
	{Key: ADTraceDimMigration, Label: "数据库迁移"},
	{Key: ADTraceDimTransaction, Label: "事务"},
	{Key: ADTraceDimDependency, Label: "依赖"},
	{Key: ADTraceDimState, Label: "状态变化"},
	{Key: ADTraceDimAssertion, Label: "运行断言"},
}

// ADCodeLocation 是一处代码位置：文件 + 符号 + 种类。
//
// 符号是可核对的锚点（路由键、类型名、常量名、主题、表名），不是行号：
// 生成的代码会重排，行号留不住，符号留得住。
type ADCodeLocation struct {
	File   string `json:"file"`
	Symbol string `json:"symbol,omitempty"`
	Kind   string `json:"kind"`
}

// ADTracebackRow 是一行证据矩阵。
type ADTracebackRow struct {
	// RequirementID 为空表示这一行是「没挂到任何需求上的对象」。
	RequirementID string `json:"requirementId"`
	// BusinessRuleIDs / AggregateID / APIKeys / EventTopics / TableIDs 是这一行
	// 覆盖的契约对象（按稳定 ID；接口用「METHOD 空格 路径」）。
	BusinessRuleIDs []string `json:"businessRuleIds,omitempty"`
	AggregateID     string   `json:"aggregateId,omitempty"`
	APIKeys         []string `json:"apiKeys,omitempty"`
	EventTopics     []string `json:"eventTopics,omitempty"`
	TableIDs        []string `json:"tableIds,omitempty"`
	// CodeLocations 是这一行对象在代码里的落点。
	CodeLocations []ADCodeLocation `json:"codeLocations,omitempty"`
	// RuntimeAssertions 是这一行对应的验收场景与验收项（AT 场景 ID / AC 项 ID）。
	RuntimeAssertions []string `json:"runtimeAssertions,omitempty"`
	// UnverifiedAssertions 是没验过或验失败的断言（RuntimeAssertions 的子集）。
	UnverifiedAssertions []string `json:"unverifiedAssertions,omitempty"`
	// Status 取 ok / missing / extra / deviated / unverified / unknown。
	Status string `json:"status"`
	// Issues 是这一行的逐条诊断（稳定 code + 对象定位）。
	Issues []DesignIssue `json:"issues,omitempty"`
	// Route 取 design / development / 空。
	Route string `json:"route,omitempty"`
}

// ADTracebackDimension 是一个比对维度的结论。
//
// 维度判不了时 Status=unknown 且 Reason 写清缺哪类证据；不为了凑一个结论
// 写一条「没有命中」的假 ok。
type ADTracebackDimension struct {
	Key    string `json:"key"`
	Label  string `json:"label"`
	Status string `json:"status"`
	// Reason 是「判不了」的原因（Status=unknown 时非空）。
	Reason string `json:"reason,omitempty"`
	// Note 是「这一维有一部分判不了」的说明（Status 仍按能判的那部分给）：
	// 例如 v2 聚合内实体没有落到代码结构里，但那一块不在生成器职责内。
	Note string `json:"note,omitempty"`
	// Compared 是这一维真正比对过的对象数。
	Compared int `json:"compared"`
	// Missing / Extra / Deviated / Unverified 是问题对象的稳定 ID（或接口键、主题、表名）。
	Missing    []string `json:"missing,omitempty"`
	Extra      []string `json:"extra,omitempty"`
	Deviated   []string `json:"deviated,omitempty"`
	Unverified []string `json:"unverified,omitempty"`
	// Locations 是这一维在代码里的落点（ok 时也要给出，证据才能复核）。
	Locations []ADCodeLocation `json:"locations,omitempty"`
}

// ADTracebackCounts 是按行统计的分布（每行一个结论，按稳定 ID 计数）。
type ADTracebackCounts struct {
	OK         int `json:"ok"`
	Missing    int `json:"missing"`
	Extra      int `json:"extra"`
	Deviated   int `json:"deviated"`
	Unverified int `json:"unverified"`
	Unknown    int `json:"unknown"`
}

// ADTracebackTest 是测试证据的领域输入（不引 store 包，避免反向依赖）。
type ADTracebackTest struct {
	Commit   string   `json:"commit"`
	Pass     int      `json:"pass"`
	Total    int      `json:"total"`
	Failures []string `json:"failures,omitempty"`
	Passed   []string `json:"passed,omitempty"`
}

// ADTracebackInput 是反查的全部输入。
//
// 为什么用结构体而不是一串位置参数：调用方（BFF、Workflow、测试）都要凑齐这些
// 字段，具名赋值比一串同类型的 map 更难写错；「纯函数」的约束不变——
// 这里没有任何读写外部状态的动作。
type ADTracebackInput struct {
	// Unit 是单元 ID；Contract 是这一版代码依据的已确认契约（nil 表示读不到）。
	Unit     string
	Contract *ADContract
	// Code 是这一版代码的文件树；CodeVersion / CommitNo 是它属于哪一版代码。
	Code        map[string]string
	CodeVersion string
	CommitNo    string
	// Commits 是账本上的提交线（判测试归属时读）。
	Commits []Commit
	// Test 是**这一版提交**上的测试结果；nil 表示读不到。别的提交的结果不能拿来顶。
	Test *ADTracebackTest
	// Checks 是这一版提交上的验收清单。
	Checks  []Check
	Binding ADEvaluationBinding
	// ID / At 由调用方给（纯函数不读时钟、不生成号）。
	ID string
	At string
}

// ADTraceback 是一份完整的反查结论。
type ADTraceback struct {
	Unit        string `json:"unit"`
	ID          string `json:"id,omitempty"`
	CodeVersion string `json:"codeVersion,omitempty"`
	CommitNo    string `json:"commitNo,omitempty"`
	TestCommit  string `json:"testCommit,omitempty"`
	// CaseID / Note 是落账留痕：这一轮反查对应哪个案例、人写了什么备注。
	// 它们不参与任何判定（与评测记录的 caseId / note 同一口径）。
	CaseID string `json:"caseId,omitempty"`
	Note   string `json:"note,omitempty"`
	// Binding 是 AD / AT / BRD / 授权四份摘要（与评测同一口径）。
	Binding ADEvaluationBinding `json:"binding"`
	// Rows 是按需求排的证据矩阵；没挂上需求的对象单独成行（RequirementID 为空）。
	Rows []ADTracebackRow `json:"rows"`
	// Dimensions 是十个维度的结论（顺序固定）。
	Dimensions []ADTracebackDimension `json:"dimensions"`
	Counts     ADTracebackCounts      `json:"counts"`
	// Passed 只回答「这张矩阵里有没有非 ok 的行」：unknown 行不计入通过。
	Passed bool `json:"passed"`
	// Reasons 写清不通过是哪几行、哪几维判不了。
	Reasons []string `json:"reasons,omitempty"`
	At      string   `json:"at,omitempty"`
}

// ADTracebackCurrent 是「现在」的比对基准：四份摘要 + 这一版代码的版本与提交。
//
// 为什么不只用 ADEvaluationBinding：反查记录必须同时绑定「反查的是哪一版代码」，
// 代码版本不在评测绑定里；把两者放同一个结构，失效判定才只有一处。
type ADTracebackCurrent struct {
	Binding     ADEvaluationBinding `json:"binding"`
	CodeVersion string              `json:"codeVersion,omitempty"`
	CommitNo    string              `json:"commitNo,omitempty"`
}

// ---------- 代码抽取 ----------

// 抽取用的正则。每一条都对应一种「真的接上了」的写法；把字符串在别处出现当成
// 挂上，会让删掉注册行的代码仍然判得上（与 codegen.CheckContractCoverage 同一立场）。
var (
	adTraceGoRouteRe    = regexp.MustCompile(`HandleFunc\(\s*"((?:GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS) [^"]+)"`)
	adTraceJavaRouteRe  = regexp.MustCompile(`new Route\(\s*"([A-Za-z]+)"\s*,\s*"([^"]+)"`)
	adTraceJavaBaseRe   = regexp.MustCompile(`@RequestMapping\(\s*(?:value\s*=\s*)?"([^"]*)"`)
	adTraceJavaMountRe  = regexp.MustCompile(`@(Get|Post|Put|Patch|Delete)Mapping\(\s*(?:value\s*=\s*)?"([^"]*)"`)
	adTraceGoStructRe   = regexp.MustCompile(`(?m)^type (\w+) struct \{`)
	adTraceJavaRecordRe = regexp.MustCompile(`record (\w+)\(`)
	adTraceConstRe      = regexp.MustCompile(`(?m)^\s*(?:(?:const|public\s+static\s+final\s+String|static\s+final\s+String|final\s+String|String)\s+)?([A-Z][A-Za-z0-9_]*)\s*=\s*"([^"]*)"`)
	adTraceJSONTagRe    = regexp.MustCompile("`json:\"([^\",]+)")
	adTraceCreateTable  = regexp.MustCompile(`(?is)create\s+table(?:\s+if\s+not\s+exists)?\s+([A-Za-z0-9_."]+)\s*\(`)
	adTraceAlterTable   = regexp.MustCompile(`(?i)alter\s+table\s+([A-Za-z0-9_."]+)`)
	adTraceTxRe         = regexp.MustCompile(`transactionTemplate\.execute|\.Begin(?:Tx)?\(|BEGIN\s+TRANSACTION|@Transactional`)
	adTraceSubscribeRe  = regexp.MustCompile(`\.Subscribe\(\s*([A-Za-z0-9_.\-"']+)\s*,`)
	adTracePublishRe    = regexp.MustCompile(`\.Publish\(\s*([A-Za-z0-9_.\-"']+)\s*,`)
	adTraceStateConstRe = regexp.MustCompile(`(?m)^\s*(?:(?:const\s+)?([A-Z][A-Z0-9_]*)\s*(?:string\s*)?=\s*"([^"]*)"|(?:public\s+static\s+final\s+String\s+)?([A-Z][A-Z0-9_]*)\s*=\s*"([^"]*)")`)
	adTraceGoImportRe   = regexp.MustCompile(`(?m)^\s*(?:\w+\s+)?"i3/([A-Za-z0-9_.\-]+)/[^"]*"`)
	adTraceSQLColumn    = regexp.MustCompile(`(?i)^\s*"?([A-Za-z0-9_]+)"?\s+[A-Za-z]`)
	adTraceJavaFieldRe  = regexp.MustCompile(`(?m)^\s*(?:private|public|protected)?\s*[A-Za-z0-9_<>,\[\]\s.]+?\s+([a-zA-Z_][A-Za-z0-9_]*)\s*;`)
)

// 建表语句里不是列名的开头关键字。
var adTraceSQLKeywords = map[string]bool{
	"primary": true, "unique": true, "constraint": true, "key": true,
	"index": true, "foreign": true, "check": true, "create": true,
}

// ---------- 注释与测试文件：什么叫「真的接上了」 ----------

// adTraceStripComments 把源码里的注释换成空格，供后续正则照常匹配。
//
// 为什么必须在抽取前剥：注释掉的注册不是注册。`// mux.HandleFunc(...)`、被
// `/* */` 包住的路由、`// @PostMapping(...)`、SQL 里 `-- CREATE TABLE ...`
// 都是「没接上」，原文匹配会把它们当成接上了，交付闸就被一句注释骗过去。
//
// 三条约束：
//   - 字符位置不变：注释字符逐个换成空格、换行原样保留，于是行号与行内偏移和原文
//     一一对应（materialsFromComments 还要按行回读原注释来取错误码含义）；
//   - 字符串字面量不剥：Go / Java 的 `"…"`、Go 的 “ `…` “、Java 的 `'c'` 与文本块
//     `"""…"""`、SQL 的 `'…'` 与 `"…"` 里的 `//`（例如 URL）不是注释；
//   - 只认本语言的写法：Go / Java 用 `//` 与 `/* */`，SQL 用 `--` 与 `/* */`。
func adTraceStripComments(body, lang string) string {
	if body == "" {
		return body
	}
	out := []byte(body)
	blank := func(i int) { out[i] = ' ' }
	lineComment := "//"
	if lang == "sql" {
		lineComment = "--"
	}
	for i := 0; i < len(body); {
		rest := body[i:]
		switch {
		case strings.HasPrefix(rest, lineComment):
			for i < len(body) && body[i] != '\n' {
				blank(i)
				i++
			}
		case strings.HasPrefix(rest, "/*"):
			// 块注释一直剥到 `*/`（未闭合时剥到文件末尾）：注释没写完更不是接线。
			blank(i)
			blank(i + 1)
			i += 2
			for i < len(body) {
				if strings.HasPrefix(body[i:], "*/") {
					blank(i)
					blank(i + 1)
					i += 2
					break
				}
				if body[i] != '\n' {
					blank(i)
				}
				i++
			}
		case lang == "java" && strings.HasPrefix(rest, `"""`):
			// Java 文本块：整段当字符串，里面的 `//` 与 `/*` 都不是注释。
			i += 3
			for i < len(body) {
				if strings.HasPrefix(body[i:], `"""`) {
					i += 3
					break
				}
				i++
			}
		case body[i] == '"' || body[i] == '\'' || (lang == "go" && body[i] == '`'):
			quote := body[i]
			i++
			for i < len(body) {
				if body[i] == '\\' && quote != '`' {
					i += 2
					continue
				}
				if body[i] == quote {
					i++
					break
				}
				i++
			}
		default:
			i++
		}
	}
	return string(out)
}

// adTraceIsTestFile 判一个文件是不是测试资产：测试里的接线不算生产接线。
//
// 判据只看路径，不猜内容：
//   - Go：`*_test.go`；
//   - Java：`*Test.java` / `*Tests.java` / `*IT.java`（Maven / Gradle 的默认测试命名）；
//   - 任一路径段是 `test` / `tests` / `testdata` / `__tests__`（含 `src/test/java`）。
//
// 为什么必须排除：生成的 Go 工程里 `interfaces/events/bus_test.go` 本来就有
// `bus.Subscribe(topic, …)`，`router_test.go` 会真的发请求。把测试里接过、测过
// 当成生产接上了，等于让「只在测试里注册」通过交付闸——而发布出去的是生产代码。
func adTraceIsTestFile(path string) bool {
	segments := strings.Split(strings.ToLower(strings.ReplaceAll(path, "\\", "/")), "/")
	base := segments[len(segments)-1]
	switch {
	case strings.HasSuffix(base, "_test.go"),
		strings.HasSuffix(base, "test.java"),
		strings.HasSuffix(base, "tests.java"),
		strings.HasSuffix(base, "it.java"),
		// JS / TS 测试：生成器目前不产，但页面侧演示稿里的 res.test.js 是测试资产，
		// 判据按扩展名一次写全，免得下次补前端生成物时漏掉。
		strings.HasSuffix(base, ".test.js"),
		strings.HasSuffix(base, ".test.ts"),
		strings.HasSuffix(base, ".test.jsx"),
		strings.HasSuffix(base, ".test.tsx"),
		strings.HasSuffix(base, ".spec.js"),
		strings.HasSuffix(base, ".spec.ts"):
		return true
	}
	for _, seg := range segments[:len(segments)-1] {
		switch seg {
		case "test", "tests", "testdata", "__tests__":
			return true
		}
	}
	return false
}

// adTraceLangOf 按扩展名定注释写法；认不出的扩展名按 Go 处理（`//` 最常见，
// 且这些文件本来也不会进路由 / 接线抽取）。
func adTraceLangOf(path string) string {
	switch {
	case strings.HasSuffix(path, ".sql"):
		return "sql"
	case strings.HasSuffix(path, ".java"):
		return "java"
	default:
		return "go"
	}
}

// adTraceCode 是抽取结果（一次算好，各维度共用）。
type adTraceCode struct {
	consts    map[string]string           // 常量名 → 字符串值
	routes    map[string][]ADCodeLocation // 接口键 → 挂载位置
	dtos      map[string][]ADCodeLocation // DTO 前缀 → 位置
	structs   map[string][]ADCodeLocation // 结构体名 → 位置
	fields    map[string]map[string]bool  // 结构体名 → json 字段名集合
	errorCode map[string]string           // 错误码值 → 常量名
	errLocs   map[string][]ADCodeLocation // 错误码值 → 位置
	errMean   map[string]string           // 错误码值 → 常量上方的注释（含义）
	tables    map[string][]ADCodeLocation // 小写表名 → 建表/改表位置
	columns   map[string]map[string]bool  // 小写表名 → 列名集合
	pub       map[string][]ADCodeLocation // 主题 → 发布接线
	sub       map[string][]ADCodeLocation // 主题 → 订阅接线
	tx        []ADCodeLocation
	states    map[string][]ADCodeLocation // 小写状态值 → 常量位置
	deps      map[string][]ADCodeLocation // 被引用的单元 → 位置
	auth      []ADCodeLocation
	hasSQL    bool
	// eventWiring 记「生产代码里出现过 Publish / Subscribe 调用」。
	// 判「这一版有没有事件接线层」要用它，不能用最终命中的主题数——把最后一条接线
	// 注释掉之后，调用仍在（被剥成空格）只是没接上，这与「这一版没有事件层」是两回事，
	// 不能混成同一个「判不了」。
	eventWiring bool
	// testEventWiring 记「只有测试文件里出现过 Publish / Subscribe 调用」。
	// 测试里接过不算生产接上；它与「这一版根本没有事件层」也不是一回事：
	// 前者要按缺 consumer / producer 判，后者才记判不了。见 docs/ad-traceback.md「注释与测试文件」。
	testEventWiring bool
}

func adTraceExtract(code map[string]string) adTraceCode {
	out := adTraceCode{
		consts: map[string]string{}, routes: map[string][]ADCodeLocation{},
		dtos: map[string][]ADCodeLocation{}, structs: map[string][]ADCodeLocation{},
		fields: map[string]map[string]bool{}, errorCode: map[string]string{},
		errLocs: map[string][]ADCodeLocation{}, errMean: map[string]string{},
		tables: map[string][]ADCodeLocation{}, columns: map[string]map[string]bool{},
		pub: map[string][]ADCodeLocation{}, sub: map[string][]ADCodeLocation{},
		states: map[string][]ADCodeLocation{}, deps: map[string][]ADCodeLocation{},
	}
	for _, path := range sortedKeysOf(code) {
		// 先剥注释再跑正则：注释掉的注册不是注册（见 adTraceStripComments）。
		// 字符位置不变，所以落点行号与原文一致；materialsFromComments 仍读原文取注释含义。
		raw := code[path]
		body := adTraceStripComments(raw, adTraceLangOf(path))
		// 测试资产里的接线不算生产接线；常量与结构体（字段比对要用）照常读。
		wiring := !adTraceIsTestFile(path)
		loc := func(symbol, kind string) ADCodeLocation {
			return ADCodeLocation{File: path, Symbol: symbol, Kind: kind}
		}
		// 常量在 .go / .java 里都是「名字 = "值"」或「String NAME = "值"」，统一先收一份：
		// 主题、错误码与状态都被引用成常量名，解析不到常量就只能算认不出来（不猜）。
		for _, m := range adTraceConstRe.FindAllStringSubmatch(body, -1) {
			if _, ok := out.consts[m[1]]; !ok {
				out.consts[m[1]] = strings.TrimSpace(m[2])
			}
		}
		switch {
		case strings.HasSuffix(path, ".go"):
			out.collectGo(path, body, wiring, loc)
		case strings.HasSuffix(path, ".java"):
			out.collectJava(path, body, wiring, loc)
		case strings.HasSuffix(path, ".sql"):
			out.collectSQL(body, wiring, loc)
		}
		if strings.HasSuffix(path, "go.mod") {
			out.deps["go.mod"] = append(out.deps["go.mod"], loc("go.mod", ADTraceLocDependency))
		}
	}
	out.materialsFromComments(code)
	return out
}

// materialsFromComments 给错误码常量补「含义」：生成器把契约里的含义写成常量上方的注释。
//
// 只认紧挨着的上一行注释；隔了空行或别的语句就不收——把远处的注释当含义，
// 会让「码存在但含义对不上」判成对上了。
//
// 常量本身在**剥过注释**的行上认（注释掉的常量不是常量），含义仍从原文的注释行取：
// 剥注释时字符位置不变，两份文本逐行对齐，不会把上一行注释错配到下一行。
func (out *adTraceCode) materialsFromComments(code map[string]string) {
	for _, path := range sortedKeysOf(code) {
		raw := code[path]
		lines := strings.Split(raw, "\n")
		stripped := strings.Split(adTraceStripComments(raw, adTraceLangOf(path)), "\n")
		for i := range lines {
			if i >= len(stripped) {
				break
			}
			m := adTraceConstRe.FindStringSubmatch(stripped[i])
			if m == nil {
				continue
			}
			name, value := m[1], strings.TrimSpace(m[2])
			if value == "" {
				continue
			}
			meaning := ""
			for j := i - 1; j >= 0 && j >= i-2; j-- {
				if text, ok := adTraceCommentText(lines[j]); ok {
					meaning = text
					break
				}
				if strings.TrimSpace(lines[j]) != "" {
					break
				}
			}
			switch {
			case strings.HasPrefix(name, "ErrCode"), strings.HasPrefix(name, "CODE_"):
				key := strings.TrimSuffix(strings.TrimPrefix(name, "CODE_"), "")
				_ = key
				if _, ok := out.errorCode[value]; !ok {
					out.errorCode[value] = name
					out.errLocs[value] = append(out.errLocs[value], ADCodeLocation{File: path, Symbol: name, Kind: ADTraceLocErrorCode})
					if meaning != "" {
						out.errMean[value] = meaning
					}
				}
			case strings.Contains(strings.ToUpper(name), "STATUS"), strings.Contains(strings.ToUpper(name), "STATE"):
				lower := strings.ToLower(value)
				out.states[lower] = append(out.states[lower], ADCodeLocation{File: path, Symbol: name, Kind: ADTraceLocState})
			}
		}
	}
}

// adTraceCommentText 取一行注释的正文（// 或 /* */ 或 //go: 之外）。
func adTraceCommentText(line string) (string, bool) {
	s := strings.TrimSpace(line)
	switch {
	case strings.HasPrefix(s, "//"):
		text := strings.TrimSpace(strings.TrimPrefix(s, "//"))
		// 注释里的契约口径句（「契约错误码…」）也算含义；空注释不算。
		return text, text != ""
	case strings.HasPrefix(s, "/*"):
		text := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(s, "/*"), "*/"))
		return text, text != ""
	case strings.HasPrefix(s, "*"):
		text := strings.TrimSpace(strings.TrimPrefix(s, "*"))
		return strings.TrimSuffix(text, "*/"), text != ""
	}
	return "", false
}

// collectGo 收 Go 文件的接线。wiring=false 表示这是测试资产：结构体与字段照读
// （DTO 比对要用），但路由、发布/订阅、事务、鉴权落点不算数——测试里的注册不是生产接线。
//
// 测试文件里认到事件调用会记一笔（testEventWiring）：它让「只在测试里接过」与
// 「这一版根本没有事件层」区分得开，前者要按缺失判，后者才记判不了。
// 路由不需要这一笔：契约声明的接口在代码里找不到就是缺失，与有没有测试无关。
// 见 docs/ad-traceback.md「注释与测试文件」。
func (out *adTraceCode) collectGo(path, body string, wiring bool, loc func(symbol, kind string) ADCodeLocation) {
	if wiring {
		for _, m := range adTraceGoRouteRe.FindAllStringSubmatch(body, -1) {
			key := adTraceAPIKey(m[1])
			out.routes[key] = append(out.routes[key], loc(key, ADTraceLocRoute))
		}
	}
	for _, m := range adTraceGoStructRe.FindAllStringSubmatchIndex(body, -1) {
		name := body[m[2]:m[3]]
		out.structs[name] = append(out.structs[name], loc(name, ADTraceLocDTO))
		out.addDTO(name, loc)
		block := adTraceGoStructBody(body[m[1]:])
		fields := map[string]bool{}
		for _, tag := range adTraceJSONTagRe.FindAllStringSubmatch(block, -1) {
			fields[tag[1]] = true
		}
		out.fields[name] = fields
	}
	for _, m := range adTraceGoImportRe.FindAllStringSubmatch(body, -1) {
		out.deps[m[1]] = append(out.deps[m[1]], loc(m[1], ADTraceLocDependency))
	}
	if !wiring {
		// 测试资产：生产接线不算上，但要记下「测试里出现过事件调用」——
		// 它让「只有测试里接过」与「这一版没有事件层」区分得开。
		if adTracePublishRe.MatchString(body) || adTraceSubscribeRe.MatchString(body) {
			out.testEventWiring = true
		}
		return
	}
	out.collectWiring(body, loc)
	if adTraceTxRe.MatchString(body) {
		out.tx = append(out.tx, loc("transaction", ADTraceLocTransaction))
	}
	if adTraceAuthRe.MatchString(body) {
		for _, m := range adTraceAuthRe.FindAllStringSubmatch(body, -1) {
			out.auth = append(out.auth, loc(strings.TrimSpace(m[0]), "auth"))
		}
	}
}

func (out *adTraceCode) collectJava(path, body string, wiring bool, loc func(symbol, kind string) ADCodeLocation) {
	if wiring {
		for _, m := range adTraceJavaRouteRe.FindAllStringSubmatch(body, -1) {
			key := adTraceAPIKey(m[1] + " " + m[2])
			out.routes[key] = append(out.routes[key], loc(key, ADTraceLocRoute))
		}
		// Spring 控制器：类级 @RequestMapping 是前缀，方法级注解是相对路径。
		// 只在没有 Route 表的文件里按前缀拼：Route 表那套已经带全路径，重复拼会造出假接口。
		if !strings.Contains(body, "new Route(") {
			base := ""
			if m := adTraceJavaBaseRe.FindStringSubmatch(body); m != nil {
				base = strings.TrimRight(strings.TrimSpace(m[1]), "/")
			}
			for _, m := range adTraceJavaMountRe.FindAllStringSubmatch(body, -1) {
				key := adTraceAPIKey(strings.ToUpper(m[1]) + " " + base + strings.TrimSpace(m[2]))
				out.routes[key] = append(out.routes[key], loc(key, ADTraceLocRoute))
			}
		}
	}
	for _, m := range adTraceJavaRecordRe.FindAllStringSubmatch(body, -1) {
		name := m[1]
		out.structs[name] = append(out.structs[name], loc(name, ADTraceLocDTO))
		out.addDTO(name, loc)
		// record 的字段是构造参数；这里不比字段（Java 侧字段与 AD 摘要没有稳定对应），
		// 字段维度对 Java 记判不了，见 docs/ad-traceback.md。
	}
	if !wiring {
		if adTracePublishRe.MatchString(body) || adTraceSubscribeRe.MatchString(body) {
			out.testEventWiring = true
		}
		return
	}
	out.collectWiring(body, loc)
	if adTraceTxRe.MatchString(body) {
		out.tx = append(out.tx, loc("transaction", ADTraceLocTransaction))
	}
	if adTraceAuthRe.MatchString(body) {
		out.auth = append(out.auth, loc("auth", "auth"))
	}
}

func (out *adTraceCode) addDTO(ident string, loc func(symbol, kind string) ADCodeLocation) {
	if base, ok := strings.CutSuffix(ident, "Request"); ok {
		out.dtos[base] = append(out.dtos[base], loc(ident, ADTraceLocDTO))
	}
	if base, ok := strings.CutSuffix(ident, "Response"); ok {
		out.dtos[base] = append(out.dtos[base], loc(ident, ADTraceLocDTO))
	}
}

// collectWiring 收发布与订阅接线。参数既可能是字面量也可能是常量名：
// 常量名能解析就解析，解析不到就跳过——认不出来的接线不算证据。
//
// 认出来的主题进 pub / sub；只要出现过 Publish / Subscribe 调用就记 eventWiring，
// 主题认不出也算「这一版有接线层」（否则会把它误判成「这类代码没有事件层」）。
func (out *adTraceCode) collectWiring(body string, loc func(symbol, kind string) ADCodeLocation) {
	for _, m := range adTracePublishRe.FindAllStringSubmatch(body, -1) {
		out.eventWiring = true
		if topic := out.topicOf(m[1]); topic != "" {
			out.pub[topic] = append(out.pub[topic], loc(topic, ADTraceLocPublisher))
		}
	}
	for _, m := range adTraceSubscribeRe.FindAllStringSubmatch(body, -1) {
		out.eventWiring = true
		if topic := out.topicOf(m[1]); topic != "" {
			out.sub[topic] = append(out.sub[topic], loc(topic, ADTraceLocSubscriber))
		}
	}
}

// topicOf 把「字面量或常量名」翻成主题；翻不出来返回空串。
func (out *adTraceCode) topicOf(token string) string {
	token = strings.TrimSpace(token)
	if token == "" {
		return ""
	}
	if strings.HasPrefix(token, `"`) || strings.HasPrefix(token, `'`) {
		return strings.Trim(token, `"'`)
	}
	if v, ok := out.consts[token]; ok {
		return v
	}
	return ""
}

// collectSQL 收建表 / 改表语句。wiring=false 表示测试资产：它既不算接线，
// 也不算「这一版有迁移」——测试里的 DDL 不发布。
func (out *adTraceCode) collectSQL(body string, wiring bool, loc func(symbol, kind string) ADCodeLocation) {
	if !wiring {
		return
	}
	out.hasSQL = true
	for _, m := range adTraceCreateTable.FindAllStringSubmatchIndex(body, -1) {
		name := adTracePlainTableName(body[m[2]:m[3]])
		out.tables[name] = append(out.tables[name], loc(name, ADTraceLocMigration))
		if out.columns[name] == nil {
			out.columns[name] = map[string]bool{}
		}
		for _, col := range adTraceSQLColumns(body[m[0]:]) {
			out.columns[name][col] = true
		}
	}
	for _, m := range adTraceAlterTable.FindAllStringSubmatch(body, -1) {
		name := adTracePlainTableName(m[1])
		if _, ok := out.tables[name]; !ok {
			out.tables[name] = append(out.tables[name], loc(name, ADTraceLocMigration))
		}
	}
}

// adTraceGoStructBody 取「type X struct {」之后的正文（到行首 } 为止）。
//
// 为什么不用正则配平：结构体里可能有嵌套类型的字面量；这里只按行首 } 收敛，
// 找不到就返回剩余全文，宁可多收几行也不漏字段。
func adTraceGoStructBody(rest string) string {
	end := strings.Index(rest, "\n}\n")
	if end < 0 {
		return rest
	}
	return rest[:end]
}

// adTraceSQLColumns 从「CREATE TABLE … (」之后的正文里取列名。
//
// 只取第一层括号内的第一段词，跳过 primary / unique / constraint 这类表级子句。
// 括号不配平时返回空：那时宁可不判列，也不编一列出来。
func adTraceSQLColumns(rest string) []string {
	depth := 0
	end := -1
	innerStart := -1
	for i, r := range rest {
		switch r {
		case '(':
			depth++
			if depth == 1 && innerStart < 0 {
				innerStart = i + 1
			}
		case ')':
			depth--
			if depth == 0 && innerStart >= 0 {
				end = i
			}
		}
		if end >= 0 {
			break
		}
	}
	if end < 0 || innerStart < 0 || end < innerStart {
		return nil
	}
	var out []string
	for _, part := range adTraceSplitTopLevel(rest[innerStart:end]) {
		m := adTraceSQLColumn.FindStringSubmatch(part)
		if m == nil {
			continue
		}
		name := strings.ToLower(m[1])
		if adTraceSQLKeywords[name] {
			continue
		}
		out = append(out, name)
	}
	return out
}

// adTraceSplitTopLevel 按第一层逗号切分（括号内的逗号不切）。
func adTraceSplitTopLevel(s string) []string {
	var out []string
	depth := 0
	start := 0
	for i, r := range s {
		switch r {
		case '(':
			depth++
		case ')':
			depth--
		case ',':
			if depth == 0 {
				out = append(out, s[start:i])
				start = i + 1
			}
		}
	}
	return append(out, s[start:])
}

// adTracePlainTableName 去掉 schema 限定与引号。
func adTracePlainTableName(raw string) string {
	s := strings.TrimSpace(strings.Trim(raw, `"`))
	if i := strings.LastIndexByte(s, '.'); i >= 0 {
		s = s[i+1:]
	}
	return strings.ToLower(strings.Trim(s, `"`))
}

// adTraceAPIKey 归一化「方法 路径」：方法大写，中间一个空格。
func adTraceAPIKey(raw string) string {
	fields := strings.Fields(strings.TrimSpace(raw))
	if len(fields) < 2 {
		return ""
	}
	return strings.ToUpper(fields[0]) + " " + strings.TrimSpace(strings.Join(fields[1:], " "))
}

// adTraceDTOKey 是接口键 → DTO 前缀（与 codegen 的 apiIdent 同一套推导：方法 + 路径段，
// 跳过 api，{id} → ById）。
//
// 为什么在领域层再推一遍：codegen 的 apiIdent 不导出，而反查要独立验证「代码里的
// DTO 就是契约里那条接口的」。两边按同一规则推同一个名字，推错时反查会报缺失，
// 不会互相掩护。
func adTraceDTOKey(method, path string) string {
	var b strings.Builder
	b.WriteString(adTracePascal(strings.ToLower(strings.TrimSpace(method))))
	for _, seg := range strings.Split(strings.Trim(strings.TrimSpace(path), "/"), "/") {
		seg = strings.TrimSpace(seg)
		if seg == "" || strings.EqualFold(seg, "api") {
			continue
		}
		if strings.HasPrefix(seg, "{") && strings.HasSuffix(seg, "}") {
			b.WriteString("By")
			b.WriteString(adTracePascal(strings.Trim(seg, "{}")))
			continue
		}
		b.WriteString(adTracePascal(seg))
	}
	return b.String()
}

// adTraceEntityIdent 推实体类型名（与 codegen.entityIdent 同一规则：只留 ASCII 字母数字）。
//
// 中文名推不出标识符时按契约顺序兜底 Entity<序号>，与生成器的兜底一致。
func adTraceEntityIdent(name string, index int) string {
	ascii := ""
	for _, r := range name {
		if r < 128 && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
			ascii += string(r)
		} else if r == ' ' || r == '_' || r == '-' {
			ascii += " "
		}
	}
	ident := adTracePascal(ascii)
	if ident == "" {
		return fmt.Sprintf("Entity%d", index+1)
	}
	return ident
}

func adTracePascal(s string) string {
	var b strings.Builder
	upper := true
	for _, r := range s {
		if r == ' ' || r == '_' || r == '-' || r == '/' || r == '.' || r == '{' || r == '}' {
			upper = true
			continue
		}
		if upper {
			if r >= 'a' && r <= 'z' {
				r = r - 'a' + 'A'
			}
			upper = false
		}
		b.WriteRune(r)
	}
	return b.String()
}

// sortedKeysOf 排序文件路径：抽取结果与列出顺序无关，同一份代码树永远同一份结论。
func sortedKeysOf(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// sortedKeysOf2 排序列出任意值类型的 map（约束只能用 comparable：Go 1.21 的 constraints
// 包不在生成物里，这里手写两个小函数就够）。
func sortedKeysOf2[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sortStrings(in []string) []string {
	out := uniqueStrings(in)
	sort.Strings(out)
	return out
}

// adTraceJudge 跑十个维度；契约读不到时十个都记 unknown（不写假的 ok）。
func adTraceJudge(in ADTracebackInput, code adTraceCode) *adTraceResult {
	res := &adTraceResult{objIssues: map[string][]DesignIssue{}, scenario: map[string]string{}}
	if in.Contract == nil {
		for _, d := range adTracebackDimensions {
			res.dims = append(res.dims, ADTracebackDimension{Key: d.Key, Label: d.Label, Status: ADTracebackUnknown,
				Reason: "读不到已确认的 AD 契约，没有可比对的对象"})
		}
		return res
	}
	res.dims = append(res.dims,
		adTraceRouteDim(in, code, res),
		adTraceFieldDim(in, code, res),
		adTraceErrorDim(in, code, res),
		adTracePermissionDim(in, code, res),
		adTraceEventDim(in, code, res),
		adTraceMigrationDim(in, code, res),
		adTraceTransactionDim(in, code, res),
		adTraceDependencyDim(in, code, res),
		adTraceStateDim(in, code, res),
		adTraceAssertionDim(in, res),
	)
	return res
}

// finalize 把一维的命中收敛成一个结论。
//
// 状态优先级：偏离 > 缺失 > 多余 > 未验证 > 判不了 > ok。判不了只有一种来源：
// 维度自己写了 Reason（缺哪类证据），不靠「没有命中」推出来。
func (d *ADTracebackDimension) finalize() ADTracebackDimension {
	switch {
	case len(d.Deviated) > 0:
		d.Status = ADTracebackDeviated
	case len(d.Missing) > 0:
		d.Status = ADTracebackMissing
	case len(d.Extra) > 0:
		d.Status = ADTracebackExtra
	case len(d.Unverified) > 0:
		d.Status = ADTracebackUnverified
	case d.Status == ADTracebackUnknown || d.Reason != "":
		d.Status = ADTracebackUnknown
	default:
		d.Status = ADTracebackOK
	}
	return *d
}

// ---------- 十个维度 ----------

// adTraceAuthRe 是代码里能表达「谁可以调」的落点：鉴权注解、中间件、角色常量。
var adTraceAuthRe = regexp.MustCompile(`@PreAuthorize|@Secured|@RolesAllowed|hasRole\(|requireRole|RequireRole|AuthMiddleware|authMiddleware|RoleAdmin|Role[A-Z][A-Za-z]+`)

// adTraceRouteDim：契约接口键 vs 代码里真的挂上的路由。
//
// 三类命中：
//   - 缺失：契约有、代码没有任何注册；
//   - 多余：代码注册了、契约没有（平台固定路由除外，见 adTraceRuntimeRoutes）；
//   - 偏离：路径在、方法不同（同一路径换个动词就是另一个契约）。
func adTraceRouteDim(in ADTracebackInput, code adTraceCode, res *adTraceResult) ADTracebackDimension {
	d := ADTracebackDimension{Key: ADTraceDimRoute, Label: "路由"}
	if len(in.Code) == 0 {
		d.Reason = "读不到这一版代码的文件树，路由判不了"
		return d.finalize()
	}
	contract := map[string]bool{}
	for _, a := range in.Contract.APIs {
		if key := adAPIKey(a.Method, a.Path); key != "" {
			contract[key] = true
		}
	}
	for _, key := range sortedKeysOf2(contract) {
		if _, ok := code.routes[key]; ok {
			d.Compared++
			d.Locations = append(d.Locations, code.routes[key]...)
			continue
		}
		if alt := adTraceOtherMethodKey(code.routes, key); alt != "" {
			d.Deviated = append(d.Deviated, key)
			res.issue("api:"+key, CodeTraceRowDeviated, "routes",
				fmt.Sprintf("契约接口 %s 在代码里挂成了 %s：方法与契约不一致", key, alt))
			continue
		}
		d.Missing = append(d.Missing, key)
		res.issue("api:"+key, CodeTraceRowMissing, "routes",
			fmt.Sprintf("契约接口 %s 在代码里没有注册（找不到对应的 HandleFunc / Route 表 / Mapping 注解）", key))
	}
	for _, key := range sortedKeysOf2(code.routes) {
		if contract[key] || adTraceRuntimeRoutes[key] {
			continue
		}
		d.Extra = append(d.Extra, key)
		res.issue("api:"+key, CodeTraceRowExtra, "routes",
			fmt.Sprintf("代码注册了 %s，但已授权契约里没有这条接口", key))
	}
	d.Missing, d.Extra, d.Deviated = sortStrings(d.Missing), sortStrings(d.Extra), sortStrings(d.Deviated)
	if d.Compared == 0 && len(d.Missing)+len(d.Extra)+len(d.Deviated) == 0 {
		d.Reason = "契约没有声明任何接口，代码里也没有注册任何路由，判不了"
	}
	return d.finalize()
}

// adTraceOtherMethodKey 在代码路由里找「路径相同、方法不同」的键。
func adTraceOtherMethodKey(routes map[string][]ADCodeLocation, key string) string {
	_, path, ok := strings.Cut(key, " ")
	if !ok {
		return ""
	}
	for _, cand := range sortedKeysOf2(routes) {
		if cand == key {
			continue
		}
		if _, p, ok := strings.Cut(cand, " "); ok && p == path {
			return cand
		}
	}
	return ""
}

// adTraceRuntimeRoutes 是平台脚手架固定注册、不属于业务契约的路由。
//
// 不是「白名单放过」：这些路由由生成器/运行时固定写入（健康检查、元信息、favicon、
// 物料预览固定入口），契约里本来就不登记它们。要新增一条，必须它同样由平台固定提供。
var adTraceRuntimeRoutes = map[string]bool{
	"GET /healthz":       true,
	"GET /{$}":           true,
	"GET /api/v1/meta":   true,
	"GET /favicon.ico":   true,
	"GET /api/options":   true,
	"GET /api/inbounds":  true,
	"POST /api/inbounds": true,
}

// ADTracebackContractEntity 是一个契约实体（v2 聚合内实体与旧五块实体共用）。
type ADTracebackContractEntity struct {
	Name   string
	Fields []ADField
	// Required 表示生成器按契约一定会落它的结构（旧五块 entities）。
	// v2 聚合内实体不落结构：它们只在代码里真的出现时参与字段比对，见 adTraceFieldDim。
	Required bool
}

// adTraceContractEntities 取契约里的数据模型实体（旧五块 entities + v2 聚合内实体）。
//
// 两处的判法不同，不是同一个「必须存在」：
//   - 旧五块 entities 是生成器的直接输入，代码里没有带字段的结构就是缺失；
//   - v2 聚合内实体生成器不落（它只落 entities 块），代码里没有只能记判不了。
//     把它们一律当缺失，会让每一份写了聚合内实体的设计都反查不通过——
//     那是拿生成器的能力边界去定罪实现。
func adTraceContractEntities(c *ADContract) []ADTracebackContractEntity {
	if c == nil {
		return nil
	}
	var out []ADTracebackContractEntity
	for _, e := range c.Entities {
		out = append(out, ADTracebackContractEntity{Name: strings.TrimSpace(e.Name), Fields: e.Fields, Required: true})
	}
	for _, a := range c.Aggregates {
		for _, e := range a.Entities {
			if strings.TrimSpace(e.Name) == "" {
				continue
			}
			out = append(out, ADTracebackContractEntity{Name: strings.TrimSpace(e.Name), Fields: e.Fields})
		}
	}
	return out
}

// adTraceFieldDim：契约实体字段 vs 代码结构体的 json 字段。
//
// 接口入参/出参只比 DTO 的字段当 DTO 真的逐字段建模时；生成器的 Go DTO 是
// 「Fields map[string]string」骨架，比不了字段——那时记判不了并说清原因，
// 不把骨架当成「缺了所有字段」。
func adTraceFieldDim(in ADTracebackInput, code adTraceCode, res *adTraceResult) ADTracebackDimension {
	d := ADTracebackDimension{Key: ADTraceDimField, Label: "字段 / DTO"}
	if len(in.Code) == 0 {
		d.Reason = "读不到这一版代码的文件树，字段判不了"
		return d.finalize()
	}
	entities := adTraceContractEntities(in.Contract)
	// v2 聚合内实体：生成器只把旧五块 entities 落成结构，聚合内实体不在生成物里。
	// 它们有对应结构就照常比字段；没有就记进 Note（判不了），不报缺失——
	// 把「生成器不产」当成「实现漏了」会让每一份 v2 设计都反查不通过。
	// 只数「真的没落结构」的那几个：落了结构的已经参与比对，再报「未参与」是假话。
	aggregateEntities, skippedAgg := 0, 0
	for _, a := range in.Contract.Aggregates {
		aggregateEntities += len(a.Entities)
	}
	entityIndex := 0
	skeleton := 0
	for _, ent := range entities {
		if ent.Name == "" {
			continue
		}
		ident := adTraceEntityIdent(ent.Name, entityIndex)
		entityIndex++
		fields, found := code.fields[ident]
		if !found || len(fields) == 0 && len(ent.Fields) > 0 {
			if !ent.Required {
				// 聚合内实体不在生成物的职责内：代码里没有就记判不了，不报缺失。
				skippedAgg++
				continue
			}
			d.Missing = append(d.Missing, ent.Name)
			res.issue("entity:"+ent.Name, CodeTraceRowMissing, "entities",
				fmt.Sprintf("契约实体「%s」在代码里没有带字段的结构（按 Entity%d 兜底名也找不到）", ent.Name, entityIndex))
			continue
		}
		d.Compared++
		declared := map[string]bool{}
		for _, f := range ent.Fields {
			fn := strings.TrimSpace(f.Name)
			if fn == "" {
				continue
			}
			declared[fn] = true
			if !fields[fn] {
				d.Missing = append(d.Missing, ent.Name+"."+fn)
				res.issue("entity:"+ent.Name, CodeTraceRowMissing, "entities."+fn,
					fmt.Sprintf("契约实体「%s」的字段 %s 在代码结构 %s 的 json tag 里没有", ent.Name, fn, ident))
			}
		}
		for _, tag := range sortedKeysOfBool(fields) {
			if !declared[tag] {
				d.Extra = append(d.Extra, ent.Name+"."+tag)
				res.issue("entity:"+ent.Name, CodeTraceRowExtra, "entities."+tag,
					fmt.Sprintf("代码结构 %s 有契约实体「%s」没有声明的字段 %s", ident, ent.Name, tag))
			}
		}
	}
	for _, a := range in.Contract.APIs {
		key := adAPIKey(a.Method, a.Path)
		if key == "" {
			continue
		}
		dto := adTraceDTOKey(a.Method, a.Path)
		fields, ok := code.fields[dto+"Request"]
		if !ok {
			continue // DTO 缺失已在路由维度点名，这里不重复计缺失
		}
		if len(fields) == 1 && fields["fields"] {
			skeleton++
			continue
		}
		d.Compared++
		want := map[string]bool{}
		for _, fn := range adTraceFieldNames(a.Request) {
			want[fn] = true
			if !fields[fn] {
				d.Missing = append(d.Missing, dto+"."+fn)
				res.issue("api:"+key, CodeTraceRowMissing, "apis."+fn,
					fmt.Sprintf("契约接口 %s 的入参字段 %s 在 DTO %sRequest 的 json tag 里没有", key, fn, dto))
			}
		}
		for _, tag := range sortedKeysOfBool(fields) {
			if want[tag] {
				continue
			}
			d.Extra = append(d.Extra, dto+"."+tag)
			res.issue("api:"+key, CodeTraceRowExtra, "apis."+tag,
				fmt.Sprintf("DTO %sRequest 有契约接口 %s 未声明的入参字段 %s", dto, key, tag))
		}
	}
	if aggregateEntities > 0 && skippedAgg > 0 {
		if d.Compared == 0 && len(d.Missing) == 0 {
			d.Reason = fmt.Sprintf("%d 个 v2 聚合内实体没有落到代码结构里（生成器只落 entities 块），字段判不了", skippedAgg)
		} else {
			d.Note = fmt.Sprintf("%d 个 v2 聚合内实体不在生成物里，未参与字段比对", skippedAgg)
		}
	}
	if d.Reason == "" {
		switch {
		case len(entities) == 0 && len(in.Contract.APIs) == 0 && aggregateEntities == 0:
			d.Reason = "契约没有声明实体与接口，字段判不了"
		case skeleton > 0 && d.Compared == 0:
			d.Reason = fmt.Sprintf("%d 条接口的 DTO 是 Fields map 骨架，入参/出参字段未逐字段建模，字段判不了", skeleton)
		}
	}
	d.Missing, d.Extra = sortStrings(d.Missing), sortStrings(d.Extra)
	return d.finalize()
}

// adTraceFieldNames 把 AD 里的入参摘要（「id, amount」这类自由文本）拆成字段名。
//
// 只认逗号/顿号/分号分隔的标识符形状；拆不出来的（整句描述）不猜，直接跳过。
func adTraceFieldNames(raw string) []string {
	var out []string
	for _, part := range strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '，' || r == '、' || r == ';' || r == '；'
	}) {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if i := strings.IndexAny(part, "（("); i > 0 {
			part = strings.TrimSpace(part[:i])
		}
		if adTraceIdentShape(part) {
			out = append(out, part)
		}
	}
	return out
}

func adTraceIdentShape(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r == '_':
		case r >= '0' && r <= '9' && i > 0:
		default:
			return false
		}
	}
	return true
}

// adTraceErrorDim：契约错误码 vs 代码常量。
//
// 码存在但含义对不上算偏离：同一个码在两处表示两件事，比「没有这个码」更难查。
func adTraceErrorDim(in ADTracebackInput, code adTraceCode, res *adTraceResult) ADTracebackDimension {
	d := ADTracebackDimension{Key: ADTraceDimErrorCode, Label: "错误码"}
	if len(in.Code) == 0 {
		d.Reason = "读不到这一版代码的文件树，错误码判不了"
		return d.finalize()
	}
	contract := map[string]string{}
	for _, a := range in.Contract.APIs {
		for _, e := range a.Errors {
			c := strings.TrimSpace(e.Code)
			if c == "" {
				continue
			}
			if _, ok := contract[c]; !ok {
				contract[c] = strings.TrimSpace(e.Meaning)
			}
		}
	}
	if len(contract) == 0 && len(code.errorCode) == 0 {
		d.Reason = "契约没有声明错误码，代码里也没有错误码常量，判不了"
		return d.finalize()
	}
	for _, c := range sortedKeysOf2(contract) {
		locs, ok := code.errLocs[c]
		if !ok {
			d.Missing = append(d.Missing, c)
			res.issue("error:"+c, CodeTraceRowMissing, "errors",
				fmt.Sprintf("契约错误码 %s 在代码里没有常量（ErrCode* / CODE_*）", c))
			continue
		}
		d.Compared++
		d.Locations = append(d.Locations, locs...)
		want, got := contract[c], code.errMean[c]
		if want != "" && got != "" && !adTraceSameMeaning(want, got) {
			d.Deviated = append(d.Deviated, c)
			res.issue("error:"+c, CodeTraceRowDeviated, "errors",
				fmt.Sprintf("错误码 %s 的契约含义是「%s」，代码常量上方的含义是「%s」：两边要改成同一句", c, want, got))
		}
	}
	for _, c := range sortedKeysOf2(code.errLocs) {
		if _, ok := contract[c]; ok {
			continue
		}
		d.Extra = append(d.Extra, c)
		res.issue("error:"+c, CodeTraceRowExtra, "errors",
			fmt.Sprintf("代码声明了错误码 %s，契约里没有", c))
	}
	d.Missing, d.Extra, d.Deviated = sortStrings(d.Missing), sortStrings(d.Extra), sortStrings(d.Deviated)
	return d.finalize()
}

// adTraceSameMeaning 比较两段含义：去空白、去标点后相等即视为同一句。
func adTraceSameMeaning(a, b string) bool {
	norm := func(s string) string {
		var out strings.Builder
		for _, r := range s {
			switch r {
			case ' ', '\t', '，', ',', '。', '.', '；', ';', '：', ':':
				continue
			}
			out.WriteRune(r)
		}
		return out.String()
	}
	return norm(a) == norm(b)
}

// adTracePermissionDim：权限。
//
// AD 里能表达权限的只有参与者 / 用例与接口消费方；代码里对应的是鉴权注解、中间件与
// 角色常量。两者没有稳定的对应字段，所以**不按名字猜**：这一维永远只给落点，
// 并写清判不了的原因（docs/ad-traceback.md「权限为什么判不了」）。
func adTracePermissionDim(in ADTracebackInput, code adTraceCode, res *adTraceResult) ADTracebackDimension {
	d := ADTracebackDimension{Key: ADTraceDimPermission, Label: "权限"}
	var actors, consumers int
	if in.Contract != nil {
		actors = len(in.Contract.Actors)
		for _, a := range in.Contract.APIs {
			consumers += len(a.Consumers)
		}
	}
	switch {
	case len(in.Code) == 0:
		d.Reason = "读不到这一版代码的文件树，权限判不了"
	case actors == 0 && consumers == 0:
		d.Reason = "这一版 AD 没有声明参与者或接口消费方，没有可比的权限对象"
	case len(code.auth) == 0:
		d.Reason = "代码里没有可识别的鉴权注解 / 中间件 / 角色常量，权限判不了（缺代码侧证据）"
	default:
		d.Locations = code.auth
		d.Reason = fmt.Sprintf("代码里有 %d 处鉴权落点，但 AD 只有参与者与消费方、没有接口级权限声明：逐条归属判不了", len(code.auth))
	}
	return d.finalize()
}

// adTraceEventDim：契约的 pub/sub 与代码里的接线，按主题归并。
//
// 与 web/src/adDesign.js 的 mergeEventsByTopic 同一口径：同一主题的 pub 记生产者、
// sub 记消费者；契约把同一主题拆成发布条目与订阅条目是合法形状，按条目比会造出
// 假「多余」。
func adTraceEventDim(in ADTracebackInput, code adTraceCode, res *adTraceResult) ADTracebackDimension {
	d := ADTracebackDimension{Key: ADTraceDimEvent, Label: "发布与消费"}
	if len(in.Code) == 0 {
		d.Reason = "读不到这一版代码的文件树，事件判不了"
		return d.finalize()
	}
	type topicNeed struct{ pub, sub bool }
	need := map[string]*topicNeed{}
	for _, e := range in.Contract.Events {
		topic := strings.TrimSpace(e.Topic)
		if topic == "" {
			continue
		}
		n := need[topic]
		if n == nil {
			n = &topicNeed{}
			need[topic] = n
		}
		if NormalizeEventDirection(e.Direction) == "sub" {
			n.sub = true
		} else {
			n.pub = true
		}
	}
	// 注意：发布条目上的 Consumers 是「别的单元来订阅」，不是本单元的订阅接线。
	// 把它算成本单元必须有 Subscribe，会让每一条跨单元事件都判缺失（订阅方在另一个单元里）。
	// eventSpecs 是同一份契约的另一层归属记录：只按主题补齐方向，不新增主题。
	for _, s := range in.Contract.EventSpecs {
		topic := strings.TrimSpace(s.Topic)
		if topic == "" {
			continue
		}
		n := need[topic]
		if n == nil {
			n = &topicNeed{}
			need[topic] = n
		}
		if NormalizeEventDirection(s.Direction) == "sub" {
			n.sub = true
		} else {
			n.pub = true
		}
	}
	if len(need) == 0 && !code.eventWiring {
		d.Reason = "契约没有声明事件，代码里也没有发布/订阅接线，判不了"
		return d.finalize()
	}
	// 生产代码里一次 Publish / Subscribe 都没有：
	//   - 测试里也没有 → 这一版没有事件接线层，判不了并说清缺哪类证据；
	//   - 测试里有（code.testEventWiring）→ 测试里接过不算生产接上，落到下面的逐主题
	//     比对按缺 producer / consumer 判。不能因为测试里出现过一次 Subscribe 就当成
	//     「这一版没有事件层」，那样删掉生产接线只留测试接线照样能通过。
	//
	// 判据是「有没有出现过调用」而不是「有没有认出主题」：主题常量的值认不出来时，
	// 接线层仍然存在，只是那一条没法核对——它与「没有事件层」不是一回事。
	if !code.eventWiring && !code.testEventWiring {
		d.Reason = "代码里没有可识别的 Publish / Subscribe 接线（这一版代码没有事件接线层），发布与消费判不了"
		return d.finalize()
	}
	for _, topic := range sortedKeysOf2(need) {
		n := need[topic]
		var missing []string
		if n.pub {
			if _, ok := code.pub[topic]; ok {
				d.Locations = append(d.Locations, code.pub[topic]...)
			} else {
				missing = append(missing, "producer")
			}
		}
		if n.sub {
			if _, ok := code.sub[topic]; ok {
				d.Locations = append(d.Locations, code.sub[topic]...)
			} else {
				missing = append(missing, "consumer")
			}
		}
		if len(missing) > 0 {
			d.Missing = append(d.Missing, topic)
			res.issue("event:"+topic, CodeTraceRowMissing, "events",
				fmt.Sprintf("契约事件主题 %s 在代码里缺 %s 接线（找不到对应主题常量的 Publish / Subscribe）", topic, strings.Join(missing, " 与 ")))
			continue
		}
		d.Compared++
	}
	for _, topic := range sortedKeysOf2(code.pub) {
		if _, ok := need[topic]; ok {
			continue
		}
		d.Extra = append(d.Extra, topic)
		res.issue("event:"+topic, CodeTraceRowExtra, "events",
			fmt.Sprintf("代码在发布主题 %s，契约里没有这个主题", topic))
	}
	for _, topic := range sortedKeysOf2(code.sub) {
		if _, ok := need[topic]; ok {
			continue
		}
		if _, dup := code.pub[topic]; dup {
			continue
		}
		d.Extra = append(d.Extra, topic)
		res.issue("event:"+topic, CodeTraceRowExtra, "events",
			fmt.Sprintf("代码在订阅主题 %s，契约里没有这个主题", topic))
	}
	d.Missing, d.Extra = sortStrings(d.Missing), sortStrings(d.Extra)
	return d.finalize()
}

// adTraceMigrationDim：契约表 / 迁移 vs 代码里的 SQL 建表。
//
// 代码 SQL 建了契约里没有的表 = 多余（「越界写库」的主要形状）；
// 契约有表、代码没有建表语句 = 缺失；列对不上记缺失（写到不存在的列上也一样是越界）。
func adTraceMigrationDim(in ADTracebackInput, code adTraceCode, res *adTraceResult) ADTracebackDimension {
	d := ADTracebackDimension{Key: ADTraceDimMigration, Label: "数据库迁移"}
	contract := map[string]ADTable{}
	for _, t := range in.Contract.Tables {
		name := adTracePlainTableName(t.Name)
		if name == "" {
			continue
		}
		contract[name] = t
	}
	if len(in.Code) == 0 {
		d.Reason = "读不到这一版代码的文件树，迁移判不了"
		return d.finalize()
	}
	if len(contract) == 0 && len(code.tables) == 0 {
		d.Reason = "契约没有声明表，代码里也没有建表语句，判不了"
		return d.finalize()
	}
	// 这一版代码里没有任何 SQL：生成器的 Go 路径用内存仓储、不落迁移。
	// 这时把「契约有表、代码没 SQL」判成缺失会把整类单元一律拦死；
	// 按判不了处理，并写清缺的是哪类证据（docs/ad-traceback.md「迁移判不了」）。
	if !code.hasSQL {
		d.Reason = "这一版代码里没有数据库迁移（没有 db/migration 下的 SQL），表判不了"
		return d.finalize()
	}
	for _, name := range sortedKeysOf2(contract) {
		locs, ok := code.tables[name]
		if !ok {
			d.Missing = append(d.Missing, name)
			res.issue("table:"+name, CodeTraceRowMissing, "tables",
				fmt.Sprintf("契约表 %s 在代码里没有建表/改表语句（db/migration 下的 SQL）", name))
			continue
		}
		d.Compared++
		d.Locations = append(d.Locations, locs...)
		cols := code.columns[name]
		for _, col := range contract[name].Columns {
			cn := strings.ToLower(strings.TrimSpace(col.Name))
			if cn == "" {
				continue
			}
			if !cols[cn] {
				d.Missing = append(d.Missing, name+"."+cn)
				res.issue("table:"+name, CodeTraceRowMissing, "tables."+cn,
					fmt.Sprintf("契约表 %s 的列 %s 在代码建表语句里没有", name, cn))
			}
		}
	}
	for _, name := range sortedKeysOf2(code.tables) {
		if _, ok := contract[name]; ok {
			continue
		}
		d.Extra = append(d.Extra, name)
		res.issue("table:"+name, CodeTraceRowExtra, "tables",
			fmt.Sprintf("代码建了表 %s，但已授权契约里没有这张表（越界写库）", name))
	}
	d.Missing, d.Extra = sortStrings(d.Missing), sortStrings(d.Extra)
	return d.finalize()
}

// adTraceTransactionDim：契约声明了事务边界的聚合 vs 代码里的事务落点。
//
// 判据：只有「命令 / 不变量 / 状态迁移」的聚合才被当成声明了事务边界；命令与状态迁移
// 都指向同一聚合的多个对象时，这个聚合要在一处同事务里成立。AD 没有这类声明时不补。
func adTraceTransactionDim(in ADTracebackInput, code adTraceCode, res *adTraceResult) ADTracebackDimension {
	d := ADTracebackDimension{Key: ADTraceDimTransaction, Label: "事务"}
	var need []string
	for _, a := range in.Contract.Aggregates {
		if len(a.Invariants) == 0 || (len(a.Commands) == 0 && len(a.StateMachine) == 0) {
			continue
		}
		need = append(need, a.ID)
	}
	if len(need) == 0 {
		d.Reason = "这一版 AD 没有声明事务边界（没有同时带不变量与命令/状态迁移的聚合），事务判不了"
		return d.finalize()
	}
	if len(in.Code) == 0 {
		d.Reason = "读不到这一版代码的文件树，事务判不了"
		return d.finalize()
	}
	// 这一版代码没有持久化层（既没有 SQL 也没有事务 API）：生成器的 Go 骨架用内存仓储，
	// 事务无从谈起。判不了并写清缺哪类证据，不把「骨架没有事务」当成「实现漏了事务」。
	if len(code.tx) == 0 && !code.hasSQL {
		d.Reason = "这一版代码没有持久化层（没有 db/migration 的 SQL，也没有事务 API），事务判不了"
		d.Compared = len(need)
		return d.finalize()
	}
	d.Compared = len(need)
	if len(code.tx) == 0 {
		for _, id := range need {
			d.Missing = append(d.Missing, id)
			res.issue("aggregate:"+id, CodeTraceRowMissing, "aggregates",
				fmt.Sprintf("聚合 %s 声明了不变量与命令/状态迁移（要同事务成立），代码里没有任何事务边界（@Transactional / transactionTemplate / Begin）", id))
		}
		d.Missing = sortStrings(d.Missing)
		return d.finalize()
	}
	d.Locations = code.tx
	return d.finalize()
}

// adTraceDependencyDim：契约依赖（api / event）vs 代码里的跨单元 import。
//
// 只判「声明的依赖在代码里有没有被引用」与「代码引用了契约没声明的单元」两类；
// 依赖指向的单元是否存在由生成闸判（DEPENDENCY_UNREGISTERED），这里不重复。
func adTraceDependencyDim(in ADTracebackInput, code adTraceCode, res *adTraceResult) ADTracebackDimension {
	d := ADTracebackDimension{Key: ADTraceDimDependency, Label: "依赖"}
	declared := map[string]bool{}
	for _, dep := range in.Contract.Dependencies {
		u := strings.TrimSpace(dep.Unit)
		if u != "" {
			declared[u] = true
		}
	}
	imported := map[string]bool{}
	self := strings.TrimSpace(in.Unit)
	for u := range code.deps {
		// 自己模块里的包（i3/<本单元>/…）不算跨单元引用：生成器每个文件都 import 它，
		// 把它算进来会让「这一版有没有跨单元接线」永远为真。
		if u == self || u == "go.mod" || !adTraceIdentShape(strings.ReplaceAll(u, ".", "_")) && !adTraceModuleUnit(u) {
			continue
		}
		imported[u] = true
	}
	if len(declared) == 0 && len(imported) == 0 {
		d.Reason = "契约没有声明依赖，代码里也没有跨单元 import，判不了"
		return d.finalize()
	}
	// 契约声明了依赖、代码里却一处跨单元引用都没有：这一版代码没有跨单元接线层
	// （生成器的 Go 骨架是单模块，按架构规则跨单元只经 API / 事件，本来就不 import 别的单元）。
	// 把它判成「每条依赖都缺失」，等于拿生成器的能力边界去定罪实现——
	// 与事件、迁移、事务三维同一口径：判不了并说清缺哪类证据。
	if len(declared) > 0 && len(imported) == 0 {
		d.Reason = "契约声明了跨单元依赖，但代码里没有可识别的跨单元引用（import）或调用点：依赖是否接上判不了"
		return d.finalize()
	}
	for _, u := range sortedKeysOf2(declared) {
		if _, ok := code.deps[u]; ok {
			d.Compared++
			d.Locations = append(d.Locations, code.deps[u]...)
			continue
		}
		d.Missing = append(d.Missing, u)
		res.issue("dependency:"+u, CodeTraceRowMissing, "dependencies",
			fmt.Sprintf("契约声明依赖单元 %s，但代码里没有 import 它（也没有对应的调用点）", u))
	}
	for _, u := range sortedKeysOf2(imported) {
		if declared[u] {
			continue
		}
		d.Extra = append(d.Extra, u)
		res.issue("dependency:"+u, CodeTraceRowExtra, "dependencies",
			fmt.Sprintf("代码 import 了单元 %s，契约里没有声明这条依赖", u))
	}
	d.Missing, d.Extra = sortStrings(d.Missing), sortStrings(d.Extra)
	return d.finalize()
}

// adTraceModuleUnit 判一个 map 键是不是形如「单元名」的模块标识（不是文件、不是外部包）。
func adTraceModuleUnit(u string) bool {
	if u == "" || strings.ContainsAny(u, "/@") || strings.HasSuffix(u, ".mod") {
		return false
	}
	return true
}

// adTraceStateDim：契约 stateMachine vs 代码里的状态常量。
//
// 只比「契约声明的状态值在代码里有没有对应常量」；迁移函数名不参与比对（生成器不
// 生成迁移函数，按名字猜迁移等于编造）。
func adTraceStateDim(in ADTracebackInput, code adTraceCode, res *adTraceResult) ADTracebackDimension {
	d := ADTracebackDimension{Key: ADTraceDimState, Label: "状态变化"}
	states := map[string]bool{}
	for _, tr := range in.Contract.StateTransitions {
		for _, s := range []string{tr.From, tr.To} {
			s = strings.ToLower(strings.TrimSpace(s))
			if s != "" {
				states[s] = true
			}
		}
	}
	for _, a := range in.Contract.Aggregates {
		for _, tr := range a.StateMachine {
			for _, s := range []string{tr.From, tr.To} {
				s = strings.ToLower(strings.TrimSpace(s))
				if s != "" {
					states[s] = true
				}
			}
		}
	}
	if len(states) == 0 {
		d.Reason = "这一版 AD 没有声明状态机，状态变化判不了"
		return d.finalize()
	}
	if len(in.Code) == 0 {
		d.Reason = "读不到这一版代码的文件树，状态变化判不了"
		return d.finalize()
	}
	// 契约声明了状态机、代码里却一个状态常量都没有：这一版代码没有状态表示层
	// （生成器的 Go 骨架只落实体，不落状态机）。判不了并说清缺哪类证据，
	// 不把「生成器不产」判成「实现漏了每一个状态」。
	if len(code.states) == 0 {
		d.Reason = "这一版代码没有状态常量（命名含 STATUS / STATE 的常量），状态变化判不了"
		return d.finalize()
	}
	for _, s := range sortedKeysOf2(states) {
		if locs, ok := code.states[s]; ok {
			d.Compared++
			d.Locations = append(d.Locations, locs...)
			continue
		}
		d.Missing = append(d.Missing, s)
		res.issue("state:"+s, CodeTraceRowMissing, "stateMachine",
			fmt.Sprintf("契约状态 %s 在代码里没有常量（状态常量命名为 *STATUS* / *STATE*）", s))
	}
	for _, s := range sortedKeysOf2(code.states) {
		if states[s] {
			continue
		}
		d.Extra = append(d.Extra, s)
		res.issue("state:"+s, CodeTraceRowExtra, "stateMachine",
			fmt.Sprintf("代码声明了状态 %s，契约 stateMachine 里没有", s))
	}
	d.Missing, d.Extra = sortStrings(d.Missing), sortStrings(d.Extra)
	return d.finalize()
}

// adTraceAssertionDim：每个验收场景的断言有没有真的被执行证据覆盖。
//
// 判据三层，缺一层就判不了，不按名字猜：
//  1. 读不到这一版提交上的测试结果 → 全部 unknown；
//  2. 测试结果不属于这一版提交 → 全部 unknown（别的提交的结果不能顶）；
//  3. 有测试结果时：验收项 ID 出现在失败列表 → unverified；出现在通过列表 →
//     ok；两边都没有 → unverified（清单上写了这一条，但没有任何执行证据说明它验过）。
//
// 「测试通过」不等于「这条场景验过」：所以逐条按 ID 找，找不到就报未验证，
// 不拿总通过率顶。
func adTraceAssertionDim(in ADTracebackInput, res *adTraceResult) ADTracebackDimension {
	d := ADTracebackDimension{Key: ADTraceDimAssertion, Label: "运行断言"}
	if in.Contract == nil || len(in.Contract.AcceptanceScenarios) == 0 {
		d.Reason = "契约没有验收场景，运行断言判不了"
		return d.finalize()
	}
	if in.Test == nil {
		d.Reason = "读不到这一版提交上的测试结果，运行断言判不了"
		for _, s := range in.Contract.AcceptanceScenarios {
			res.scenario[strings.TrimSpace(s.ID)] = ADTracebackUnknown
		}
		return d.finalize()
	}
	if strings.TrimSpace(in.Test.Commit) != strings.TrimSpace(in.CommitNo) {
		d.Reason = fmt.Sprintf("测试结果出自提交 %s，不是这一版提交 %s：别的提交的结果不能顶",
			nonEmpty(in.Test.Commit, "（空）"), nonEmpty(in.CommitNo, "（空）"))
		for _, s := range in.Contract.AcceptanceScenarios {
			res.scenario[strings.TrimSpace(s.ID)] = ADTracebackUnknown
		}
		return d.finalize()
	}
	passed := map[string]bool{}
	for _, p := range in.Test.Passed {
		passed[strings.TrimSpace(p)] = true
	}
	failed := map[string]bool{}
	for _, f := range in.Test.Failures {
		failed[strings.TrimSpace(f)] = true
	}
	checkByID := map[string]string{} // 验收项 ID → 状态
	for _, c := range in.Checks {
		checkByID[strings.TrimSpace(c.ID)] = c.ST
	}
	for _, s := range in.Contract.AcceptanceScenarios {
		id := strings.TrimSpace(s.ID)
		if id == "" {
			continue
		}
		d.Compared++
		switch {
		case failed[id]:
			d.Unverified = append(d.Unverified, id)
			res.scenario[id] = ADTracebackUnverified
			res.issue("scenario:"+id, CodeTraceRowUnverified, "acceptanceScenarios",
				fmt.Sprintf("验收场景 %s 的执行证据是失败（测试失败列表里有它）：先修实现，不能放宽这条断言", id))
		case passed[id]:
			d.Locations = append(d.Locations, ADCodeLocation{File: "test:" + in.Test.Commit, Symbol: id, Kind: ADTraceDimAssertion})
			res.scenario[id] = ADTracebackOK
		default:
			// 验收清单里全验过也算证据：清单是人在验证页按下 pass 的结论，
			// 它与测试通过列表是两类证据，任一成立都算验过。
			if st, ok := checkByID[id]; ok && st == CheckPass {
				d.Locations = append(d.Locations, ADCodeLocation{File: "checks:" + in.CommitNo, Symbol: id, Kind: ADTraceDimAssertion})
				res.scenario[id] = ADTracebackOK
				continue
			}
			d.Unverified = append(d.Unverified, id)
			res.scenario[id] = ADTracebackUnverified
			res.issue("scenario:"+id, CodeTraceRowUnverified, "acceptanceScenarios",
				fmt.Sprintf("验收场景 %s 既不在测试通过列表里，也没有通过的人工验收：补一条执行证据，不要改低断言", id))
		}
	}
	d.Missing, d.Unverified = sortStrings(d.Missing), sortStrings(d.Unverified)
	return d.finalize()
}

// ---------- 矩阵行、计数与交付闸 ----------

// adTraceResult 是判定的中间结果：维度结论 + 对象级问题 + 逐场景结论。
type adTraceResult struct {
	dims      []ADTracebackDimension
	objIssues map[string][]DesignIssue
	scenario  map[string]string // AT 场景 ID → ok / unverified / unknown
}

func (r *adTraceResult) issue(key, code, path, text string) {
	r.objIssues[key] = append(r.objIssues[key], DesignIssue{
		Code: code, Path: path, Severity: ADSeverityBlock, Text: text, Refs: idRef(key),
	})
}

// ADTracebackID 给一条反查算稳定 ID：TB-<unit>-<n>（n = 已有记录数 + 1）。
//
// 与评测的 EV-<unit>-<n> 同一规则：重查只追加，号不回收、不读时钟。
func ADTracebackID(unit string, existing int) string {
	return fmt.Sprintf("TB-%s-%d", strings.TrimSpace(unit), existing+1)
}

// ADTracebackSummary 给一句话结论（页面横幅与报告共用同一句）。
func ADTracebackSummary(t *ADTraceback) string {
	if t == nil {
		return "判不了：还没有反查结果"
	}
	if len(t.Rows) == 0 {
		return "判不了：" + nonEmpty(firstReason(t.Reasons), "矩阵里没有可核对的条目")
	}
	if t.Passed {
		return fmt.Sprintf("反查通过：%d 行全 ok，代码版本 %s（%s）", t.Counts.OK, nonEmpty(t.CodeVersion, "判不了"), nonEmpty(t.CommitNo, "判不了"))
	}
	return fmt.Sprintf("反查不通过：缺 %d、多 %d、偏 %d、未验证 %d、判不了 %d",
		t.Counts.Missing, t.Counts.Extra, t.Counts.Deviated, t.Counts.Unverified, t.Counts.Unknown)
}

func firstReason(in []string) string {
	if len(in) == 0 {
		return ""
	}
	return in[0]
}

// ADTracebackRequired 判一版设计要不要做构建后反查。
//
// 与 ADEvaluationRequired 同口径：schemaVersion ≥ 2 的 v2 设计必须反查；旧五块
// 契约不新增要求。反查的对象是「已授权契约 vs 已构建代码」，没有 v2 契约就没有
// 可逐条比对的稳定 ID。
func ADTracebackRequired(c *ADContract) bool { return ADEvaluationRequired(c) }

// BuildADTraceback 按契约、代码树、测试与验收清单算一份反查结论（纯函数）。
//
// 十个维度各自独立判定：一个维度判不了，不影响其它维度给出结论。行（Rows）按需求
// 排；没挂到任何需求上的契约对象与代码里多出来的对象单独成行，保证「缺失、多余、
// 偏离、未验证、判不了」都能在矩阵里被点名，而不是消失在一句总结里。
func BuildADTraceback(in ADTracebackInput) ADTraceback {
	t := ADTraceback{
		Unit: in.Unit, ID: strings.TrimSpace(in.ID), At: strings.TrimSpace(in.At),
		CodeVersion: strings.TrimSpace(in.CodeVersion), CommitNo: strings.TrimSpace(in.CommitNo),
		Binding: in.Binding, Rows: []ADTracebackRow{}, Dimensions: []ADTracebackDimension{},
	}
	if in.Test != nil {
		t.TestCommit = strings.TrimSpace(in.Test.Commit)
	}
	code := adTraceExtract(in.Code)
	res := adTraceJudge(in, code)
	t.Dimensions = res.dims
	if len(in.Code) == 0 {
		// 读不到代码：不是「什么都没缺」，是「什么都没比」。整张矩阵记一行判不了，
		// 不写出一堆假 ok 行（那会把 unknown 显示成通过）。
		t.Rows = []ADTracebackRow{{
			Status: ADTracebackUnknown,
			Issues: []DesignIssue{{Code: CodeADTracebackBlocked, Path: "code", Severity: ADSeverityBlock,
				Text: "读不到这一版代码的文件树：没有可比对的实现"}},
		}}
	} else {
		t.Rows = adTraceRows(in, res)
	}
	for _, row := range t.Rows {
		switch row.Status {
		case ADTracebackOK:
			t.Counts.OK++
		case ADTracebackMissing:
			t.Counts.Missing++
		case ADTracebackExtra:
			t.Counts.Extra++
		case ADTracebackDeviated:
			t.Counts.Deviated++
		case ADTracebackUnverified:
			t.Counts.Unverified++
		default:
			t.Counts.Unknown++
		}
	}
	// 判不了不是「对不上」：它单列在计数与原因里，不冒充 ok，也不被当成问题。
	// 但两种「必要证据完全没有」必须算不通过：读不到代码、读不到这一版的测试结果。
	// 没有这两样，矩阵连「比对过」都谈不上（宪法 II：缺证据不放绿）。
	t.Passed = t.Counts.Missing+t.Counts.Extra+t.Counts.Deviated+t.Counts.Unverified+t.Counts.Unknown == 0 &&
		len(in.Code) > 0 && in.Test != nil && in.Contract != nil
	if !t.Passed {
		t.Reasons = adTraceReasons(in, t)
	}
	return t
}

// adTraceRows 把对象级问题与场景结论排成矩阵。
//
// 行的组织：
//   - 每条需求一行（即使它没有任何契约对象，也要出现——「需求没落到任何代码」本身
//     就是结论）；
//   - 没被任何需求/用例/聚合/接口挂上的契约对象（事件、表、错误码、状态、依赖）
//     与代码里多出来的对象，各单独成行（RequirementID 为空）。
func adTraceRows(in ADTracebackInput, res *adTraceResult) []ADTracebackRow {
	if in.Contract == nil {
		return []ADTracebackRow{{
			Status: ADTracebackUnknown,
			Issues: []DesignIssue{{Code: CodeADTracebackRequired, Path: "contract", Severity: ADSeverityBlock,
				Text: "读不到已确认的 AD 契约：这一版代码没有可比对的设计依据"}},
		}}
	}
	c := in.Contract
	rows := []ADTracebackRow{}
	covered := map[string]bool{}

	// 需求 → 规则 / 用例 / 场景 / 聚合 / 接口 / 表。
	for _, req := range c.Requirements {
		rid := strings.TrimSpace(req.ID)
		if rid == "" {
			continue
		}
		row := ADTracebackRow{RequirementID: rid, Status: ADTracebackOK}
		ucs := adATUseCasesOf(*c, rid)
		scs := adATScenariosOf(*c, rid, ucs)
		var aggIDs, apiKeys, tableIDs []string
		for _, l := range c.TraceLinks {
			if strings.TrimSpace(l.FromID) != rid && !adTraceContains(ucs, strings.TrimSpace(l.FromID)) &&
				!adTraceContains(scs, strings.TrimSpace(l.FromID)) {
				continue
			}
			switch strings.TrimSpace(l.ToType) {
			case "aggregate":
				aggIDs = append(aggIDs, strings.TrimSpace(l.ToID))
			case "api":
				apiKeys = append(apiKeys, strings.TrimSpace(l.ToID))
			case "table":
				tableIDs = append(tableIDs, strings.TrimSpace(l.ToID))
			case "event":
				row.EventTopics = append(row.EventTopics, strings.TrimSpace(l.ToID))
			}
		}
		for _, r := range c.BusinessRules {
			for _, x := range r.RequirementIDs {
				if strings.TrimSpace(x) == rid {
					row.BusinessRuleIDs = append(row.BusinessRuleIDs, strings.TrimSpace(r.ID))
				}
			}
		}
		if len(aggIDs) > 0 {
			row.AggregateID = aggIDs[0]
		}
		for _, id := range apiKeys {
			key := adTraceAPILookup(c, id)
			if key == "" {
				key = id
			}
			row.APIKeys = append(row.APIKeys, key)
			covered["api:"+key] = true
		}
		for _, id := range tableIDs {
			name := adTraceTableName(c, id)
			row.TableIDs = append(row.TableIDs, nonEmpty(name, id))
			covered["table:"+nonEmpty(name, id)] = true
		}
		row.BusinessRuleIDs = sortStrings(row.BusinessRuleIDs)
		row.APIKeys = sortStrings(row.APIKeys)
		row.TableIDs = sortStrings(row.TableIDs)
		row.EventTopics = sortStrings(row.EventTopics)
		for _, id := range scs {
			row.RuntimeAssertions = append(row.RuntimeAssertions, id)
			switch res.scenario[id] {
			case ADTracebackUnverified:
				row.UnverifiedAssertions = append(row.UnverifiedAssertions, id)
			case ADTracebackUnknown:
				row.UnverifiedAssertions = append(row.UnverifiedAssertions, id)
			}
			covered["scenario:"+id] = true
		}
		for _, sub := range aggIDs {
			covered["aggregate:"+sub] = true
		}
		// 这一行的问题：上述对象的问题按稳定键汇总。
		for _, key := range append(append(append(append([]string{}, prefixed("api", row.APIKeys)...),
			prefixed("table", row.TableIDs)...), prefixed("event", row.EventTopics)...), prefixed("aggregate", aggIDs)...) {
			row.Issues = append(row.Issues, res.objIssues[key]...)
		}
		for _, id := range scs {
			row.Issues = append(row.Issues, res.objIssues["scenario:"+id]...)
		}
		row.CodeLocations = adTraceRowLocations(row.APIKeys, row.TableIDs, row.EventTopics)
		row.Status, row.Route = adTraceRowVerdict(row, res, scs)
		rows = append(rows, row)
	}

	// 契约里存在、但没有任何需求追溯到的事件 / 表 / 接口 / 场景 / 错误码 / 状态：
	// 单独成行。它们是「契约声明了但没人认领」，不是「多余」，不在这里判 extra；
	// 有问题就跟着对应维度的问题走，没问题就是 ok 行。
	for _, e := range c.Events {
		topic := strings.TrimSpace(e.Topic)
		if topic == "" || covered["event:"+topic] {
			continue
		}
		row := ADTracebackRow{EventTopics: []string{topic}, Issues: res.objIssues["event:"+topic]}
		row.CodeLocations = adTraceRowLocations(nil, nil, []string{topic})
		row.Status, row.Route = adTraceRowVerdictWithUnknown(row, res)
		rows = append(rows, row)
	}
	for _, t := range c.Tables {
		name := adTracePlainTableName(t.Name)
		if name == "" || covered["table:"+name] {
			continue
		}
		row := ADTracebackRow{TableIDs: []string{name}, Issues: res.objIssues["table:"+name]}
		row.CodeLocations = adTraceRowLocations(nil, []string{name}, nil)
		row.Status, row.Route = adTraceRowVerdictWithUnknown(row, res)
		rows = append(rows, row)
	}
	for _, a := range c.APIs {
		key := adAPIKey(a.Method, a.Path)
		if key == "" || covered["api:"+key] {
			continue
		}
		row := ADTracebackRow{APIKeys: []string{key}, Issues: res.objIssues["api:"+key]}
		row.CodeLocations = adTraceRowLocations([]string{key}, nil, nil)
		row.Status, row.Route = adTraceRowVerdictWithUnknown(row, res)
		rows = append(rows, row)
	}

	// 剩下的问题对象：没被任何需求行收进去的（跨切面的状态 / 依赖 / 错误码 /
	// 实体 / 场景，以及代码里多出来的接口 / 主题 / 表）各单独成行。
	//
	// 为什么必须兜住：行是矩阵的计数单位，Passed 只看行。一个问题对象不进任何行，
	// 它的缺失就只留在维度清单里，矩阵会显示「通过」——那正是「把没比对的说成通过」。
	for _, key := range sortedKeysOf2(res.objIssues) {
		issues := res.objIssues[key]
		if len(issues) == 0 || adTraceIssueCovered(key, covered) {
			continue
		}
		row := ADTracebackRow{Issues: issues}
		switch {
		case strings.HasPrefix(key, "api:"):
			row.APIKeys = []string{strings.TrimPrefix(key, "api:")}
			row.CodeLocations = adTraceRowLocations(row.APIKeys, nil, nil)
		case strings.HasPrefix(key, "event:"):
			row.EventTopics = []string{strings.TrimPrefix(key, "event:")}
			row.CodeLocations = adTraceRowLocations(nil, nil, row.EventTopics)
		case strings.HasPrefix(key, "table:"):
			row.TableIDs = []string{strings.TrimPrefix(key, "table:")}
			row.CodeLocations = adTraceRowLocations(nil, row.TableIDs, nil)
		case strings.HasPrefix(key, "aggregate:"):
			row.AggregateID = strings.TrimPrefix(key, "aggregate:")
		case strings.HasPrefix(key, "scenario:"):
			id := strings.TrimPrefix(key, "scenario:")
			row.RuntimeAssertions = []string{id}
			row.UnverifiedAssertions = []string{id}
		}
		status, route := adTraceRowVerdictWithUnknown(row, res)
		// 一行全是 extra 时按「多余」处理并回设计：与需求行同一优先级与路由。
		if status == ADTracebackOK {
			status = ADTracebackExtra
		}
		if route == "" && status == ADTracebackExtra {
			route = ADTracebackRouteDesign
		}
		row.Status, row.Route = status, route
		rows = append(rows, row)
	}
	return rows
}

// adTraceRowVerdict 定一行的结论与路由。
func adTraceRowVerdict(row ADTracebackRow, res *adTraceResult, scenarios []string) (string, string) {
	status, route := adTraceRowVerdictWithUnknown(row, res)
	// 运行断言的状态先定：判不了（读不到测试结果 / 测试不属于这一版）不能落成 ok——
	// 那正是「把 unknown 当 ok」。没验（清单上有、没有任何执行证据）回开发补验证。
	unverified, unknown := 0, 0
	for _, id := range scenarios {
		switch res.scenario[id] {
		case ADTracebackUnverified:
			unverified++
		case ADTracebackUnknown:
			unknown++
		}
	}
	if status == ADTracebackOK {
		switch {
		case unverified > 0:
			return ADTracebackUnverified, ADTracebackRouteDevelopment
		case unknown > 0:
			return ADTracebackUnknown, ""
		}
	}
	return status, route
}

// adTraceRowVerdictWithUnknown 按问题码定结论：extRa→extra，缺/偏/未验按码。
func adTraceRowVerdictWithUnknown(row ADTracebackRow, res *adTraceResult) (string, string) {
	status, route := ADTracebackOK, ""
	for _, i := range row.Issues {
		switch i.Code {
		case CodeTraceRowExtra:
			return ADTracebackExtra, ADTracebackRouteDesign
		case CodeTraceRowDeviated:
			if status != ADTracebackExtra {
				status, route = ADTracebackDeviated, ADTracebackRouteDevelopment
			}
		case CodeTraceRowMissing:
			if status == ADTracebackOK || status == ADTracebackUnknown {
				status, route = ADTracebackMissing, ADTracebackRouteDevelopment
			}
		case CodeTraceRowUnverified:
			if status == ADTracebackOK {
				status, route = ADTracebackUnverified, ADTracebackRouteDevelopment
			}
		}
	}
	return status, route
}

// adTraceRowLocations 按接口键 / 表名 / 主题找回代码落点。
func adTraceRowLocations(apiKeys, tables, topics []string) []ADCodeLocation {
	// 行上的落点由调用方在判维度时已经收进维度；这里给的是「对象自己的落点」：
	// 路由键本身与表名本身即可核对，文件位置由维度表统一给出（每维 Locations）。
	var out []ADCodeLocation
	for _, k := range apiKeys {
		out = append(out, ADCodeLocation{Symbol: k, Kind: ADTraceLocRoute})
	}
	for _, t := range tables {
		out = append(out, ADCodeLocation{Symbol: t, Kind: ADTraceLocMigration})
	}
	for _, t := range topics {
		out = append(out, ADCodeLocation{Symbol: t, Kind: ADTraceLocPublisher})
	}
	return out
}

// adTraceIssueCovered 判一个对象的 extra 问题是否已经并进需求行（按 covering 集合）。
func adTraceIssueCovered(key string, covered map[string]bool) bool { return covered[key] }

func prefixed(prefix string, ids []string) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, prefix+":"+id)
	}
	return out
}

func adTraceContains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// adTraceAPILookup 由稳定的接口 ID（API-001）找回「METHOD 路径」键。
func adTraceAPILookup(c *ADContract, id string) string {
	for _, a := range c.APIs {
		if strings.TrimSpace(a.ID) == strings.TrimSpace(id) {
			return adAPIKey(a.Method, a.Path)
		}
	}
	return ""
}

// adTraceTableName 由稳定表 ID（TBL-001）找回表名（小写、去 schema）。
func adTraceTableName(c *ADContract, id string) string {
	for _, t := range c.Tables {
		if strings.TrimSpace(t.ID) == strings.TrimSpace(id) {
			return adTracePlainTableName(t.Name)
		}
	}
	return ""
}

// adTraceReasons 写清不通过的原因（先点行，再点维度）。
func adTraceReasons(in ADTracebackInput, t ADTraceback) []string {
	var out []string
	if in.Contract == nil {
		return []string{CodeADTracebackRequired + "：读不到已确认的 AD 契约"}
	}
	if len(in.Code) == 0 {
		out = append(out, CodeADTracebackBlocked+"：读不到这一版代码的文件树")
	}
	if in.Test == nil {
		out = append(out, CodeADTracebackBlocked+"：读不到这一版提交上的测试结果")
	}
	for _, row := range t.Rows {
		if row.Status == ADTracebackOK {
			continue
		}
		first := ""
		if len(row.Issues) > 0 {
			first = row.Issues[0].Code + " " + row.Issues[0].Text
		}
		id := nonEmpty(row.RequirementID, adTraceRowLabel(row))
		out = append(out, fmt.Sprintf("%s：%s（%s）", CodeADTracebackBlocked, id, nonEmpty(first, row.Status)))
	}
	for _, d := range t.Dimensions {
		if d.Status == ADTracebackUnknown && d.Reason != "" {
			out = append(out, fmt.Sprintf("判不了 · %s：%s", d.Label, d.Reason))
		}
	}
	return out
}

func adTraceRowLabel(row ADTracebackRow) string {
	switch {
	case len(row.APIKeys) > 0:
		return row.APIKeys[0]
	case len(row.EventTopics) > 0:
		return row.EventTopics[0]
	case len(row.TableIDs) > 0:
		return row.TableIDs[0]
	case row.AggregateID != "":
		return row.AggregateID
	}
	return "未命名对象"
}

func sortedKeysOfBool(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ---------- 交付闸 ----------

// ADTracebackStaleness 逐份比对反查记录的绑定与当前值（纯函数）。
//
// 四份摘要复用 ADEvaluationStaleness（同一套 code 与「读不到当前值也算失效」的口径），
// 代码版本与提交号单独比：它们不在评测绑定里，变了说明反查的不是这一版代码。
func ADTracebackStaleness(rec ADTraceback, cur ADTracebackCurrent) []ADEvaluationStale {
	out := ADEvaluationStaleness(ADEvaluation{Binding: rec.Binding}, cur.Binding)
	if strings.TrimSpace(rec.CodeVersion) != "" {
		curVer := strings.TrimSpace(cur.CodeVersion)
		if curVer == "" {
			out = append(out, ADEvaluationStale{Code: CodeTracebackStaleCode, Recorded: rec.CodeVersion,
				Detail: "判不了：当前读不到代码制品版本"})
		} else if curVer != strings.TrimSpace(rec.CodeVersion) {
			out = append(out, ADEvaluationStale{Code: CodeTracebackStaleCode, Recorded: rec.CodeVersion, Current: curVer,
				Detail: "代码制品版本已变更"})
		}
	}
	if strings.TrimSpace(rec.CommitNo) != "" {
		curNo := strings.TrimSpace(cur.CommitNo)
		if curNo == "" {
			out = append(out, ADEvaluationStale{Code: CodeTracebackStaleCode, Recorded: rec.CommitNo,
				Detail: "判不了：当前读不到提交号"})
		} else if curNo != strings.TrimSpace(rec.CommitNo) {
			out = append(out, ADEvaluationStale{Code: CodeTracebackStaleCode, Recorded: rec.CommitNo, Current: curNo,
				Detail: "提交号已变更"})
		}
	}
	return out
}

// ADTracebackGate 是交付闸：打 tag 前判这一版代码有没有通过反查。
//
// 返回 nil 表示放行。三个阻断码：
//   - AD_TRACEBACK_REQUIRED：这一版代码没有反查记录；
//   - AD_TRACEBACK_STALE：记录的摘要 / 代码版本与当前不符（逐份点名）；
//   - AD_TRACEBACK_BLOCKED：矩阵里有缺失、多余、偏离或未验证的关键断言。
//
// 不适用时返回 nil：schemaVersion<2 的旧契约与 ADEvaluationRequired 同口径，
// 不给旧单元新增要求。
func ADTracebackGate(rec *ADTraceback, c *ADContract, cur ADTracebackCurrent) *DesignIssue {
	if !ADTracebackRequired(c) {
		return nil
	}
	block := func(code, path, text, hint string, refs []string) *DesignIssue {
		return &DesignIssue{Code: code, Path: path, Severity: ADSeverityBlock, Text: text, Hint: hint,
			Refs: refs, Blocks: adGateAllBlocking()}
	}
	if rec == nil {
		return block(CodeADTracebackRequired, "traceback",
			"这一版 v2 设计还没有构建后反查记录，不能打 tag",
			"先在「反查」分区落一条记录：矩阵由服务端按已授权契约与这一版代码现算",
			nil)
	}
	if stale := ADTracebackStaleness(*rec, cur); len(stale) > 0 {
		parts := make([]string, 0, len(stale))
		for _, s := range stale {
			parts = append(parts, s.Code+"："+s.Detail)
		}
		return block(CodeADTracebackStale, "traceback."+rec.ID,
			"反查记录已失效："+strings.Join(parts, "；"),
			"反查绑定的是当时的 AD / AT / BRD / 授权摘要与代码版本；任何一份变了都要重新反查",
			idRef(rec.ID))
	}
	if !rec.Passed {
		first := ""
		if len(rec.Reasons) > 0 {
			first = rec.Reasons[0]
		}
		return block(CodeADTracebackBlocked, "traceback."+rec.ID,
			"反查不通过："+nonEmpty(first, "矩阵里有非 ok 的行"),
			"缺失与偏离回开发按已授权契约改实现；多余回设计补契约并重新授权；未验证补执行证据。不得改低断言",
			idRef(rec.ID))
	}
	return nil
}
