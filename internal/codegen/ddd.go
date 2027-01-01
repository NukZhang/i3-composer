package codegen

import (
	"fmt"
	"go/format"
	stdhtml "html"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/zhangkun/i3-composer/internal/domain"
)

// DDD 分层代码生成（Gitee #IL2RJB）。
//
// 这一文件的立场只有一句话：**契约先行**。已确认的结构化 AD 契约是代码的直接
// 依据——接口逐条变成路由与 DTO、事件逐条变成主题与载荷、数据模型逐条变成实体与
// 仓储接口。没有已确认契约的单元不走这里，回退原因由调用方写进交付说明。
//
// 只做 DDD 的**基本分层**：domain / application / interfaces / infrastructure。
// 明确不做 Event Sourcing，也不做 CQRS：状态由仓储直接读写，没有事件溯源流、
// 没有读写模型分离。这条边界同时写在 AD 模板、worker 提示词与生成的 README 里。
//
// 生成物只用标准库、单模块，所以能离线 `go test ./...`、能 `go build`。

// 分层目录名。Go 路径用短名（app / interfaces），Java 路径用 application / interfaces。
const (
	dddGoDomain  = "domain"
	dddGoApp     = "app"
	dddGoIfaces  = "interfaces/httpapi"
	dddGoEvents  = "interfaces/events"
	dddGoInfra   = "infrastructure/memory"
	dddGoEntry   = "cmd/service/main.go"
	dddGoModPath = "go.mod"
)

// dddEntity 是一个从契约数据模型推导出来的领域实体。
type dddEntity struct {
	// Ident 是 Go / Java 里的类型名。AD 名称是中文时无法作为**导出**标识符
	// （Go 的导出要求首字母大写，中文没有大小写），因此用 Entity1/2… 兜底，
	// 并保留 EntityName 常量与注释，让代码里仍能读到 AD 的原名。
	Ident  string
	Name   string // AD 数据模型里的实体名（原样）
	Fields []dddField
}

type dddField struct {
	Ident    string // Go 字段名（导出）
	Name     string // AD 字段名（原样，进 json tag）
	Type     string // AD 声明的类型（原样）
	GoType   string
	JavaType string
	Required bool
}

// dddAPI 是一条契约接口推导出来的路由与 DTO。
type dddAPI struct {
	Ident    string // GetFees / PostFeesGenerate
	Method   string
	Path     string
	Request  string
	Response string
	Errors   []domain.ADApiError
	PathArgs []string // 路径里的 {id} 这类参数名
	ReadOnly bool     // GET / HEAD / OPTIONS：读接口，不写入
}

// dddEvent 是一条契约事件推导出来的主题与载荷。
type dddEvent struct {
	Ident     string // FeeBillCreated
	Topic     string
	Direction string
	Payload   string
}

// DDDShape 是「契约 → 代码」的命名与分层结论，生成与一致性校验共用同一份，
// 免得两边各推一套名字后互相判不上。
type DDDShape struct {
	UnitID   string
	UnitName string
	Entities []dddEntity
	APIs     []dddAPI
	Events   []dddEvent
	// ErrorCodes 是全部接口错误码去重后的表（码 → 含义）。
	ErrorCodes []domain.ADApiError
}

// ShapeOf 从契约推导命名。纯函数：同一份契约永远同一套名字。
func ShapeOf(s Spec) DDDShape {
	shape := DDDShape{UnitID: s.UnitID, UnitName: s.UnitName}
	if s.ADContract == nil {
		return shape
	}
	used := map[string]bool{}
	for i, ent := range s.ADContract.Entities {
		ident := entityIdent(ent.Name, i, used)
		e := dddEntity{Ident: ident, Name: ent.Name}
		for j, f := range ent.Fields {
			e.Fields = append(e.Fields, dddField{
				Ident: fieldIdent(f.Name, j), Name: f.Name, Type: f.Type,
				GoType: goTypeOf(f.Type), JavaType: javaTypeOf(f.Type), Required: f.Required,
			})
		}
		shape.Entities = append(shape.Entities, e)
	}

	apiSeen := map[string]bool{}
	for i, a := range s.ADContract.APIs {
		method := strings.ToUpper(strings.TrimSpace(a.Method))
		path := strings.TrimSpace(a.Path)
		if method == "" || path == "" {
			continue
		}
		if apiSeen[method+" "+path] {
			continue
		}
		apiSeen[method+" "+path] = true
		ident := apiIdent(method, path, i, used)
		shape.APIs = append(shape.APIs, dddAPI{
			Ident: ident, Method: method, Path: path,
			Request: a.Request, Response: a.Response, Errors: a.Errors,
			PathArgs: pathArgs(path), ReadOnly: isReadMethod(method),
		})
	}

	eventSeen := map[string]bool{}
	for i, e := range s.ADContract.Events {
		topic := strings.TrimSpace(e.Topic)
		if topic == "" {
			continue
		}
		dir := domain.NormalizeEventDirection(e.Direction)
		if eventSeen[dir+" "+topic] {
			continue
		}
		eventSeen[dir+" "+topic] = true
		shape.Events = append(shape.Events, dddEvent{
			Ident: topicIdent(topic, i, used), Topic: topic, Direction: dir, Payload: e.Payload,
		})
	}

	codes := map[string]domain.ADApiError{}
	for _, a := range s.ADContract.APIs {
		for _, e := range a.Errors {
			code := strings.TrimSpace(e.Code)
			if code == "" {
				continue
			}
			if _, ok := codes[code]; !ok {
				codes[code] = e
			}
		}
	}
	for _, code := range sortedKeys(codes) {
		shape.ErrorCodes = append(shape.ErrorCodes, codes[code])
	}
	return shape
}

func sortedKeys[M ~map[string]V, V any](m M) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// apiIdent 从「方法 + 路径」推路由与 DTO 的标识：GET /api/fees → GetFees。
//
// 用方法与路径而不是自由文本的名称：名称是给人看的，可能改措辞；方法与路径
// 是契约里唯一稳定的东西，改它就是改接口。
func apiIdent(method, path string, index int, used map[string]bool) string {
	var b strings.Builder
	b.WriteString(pascal(method))
	segments := strings.Split(strings.Trim(path, "/"), "/")
	for _, seg := range segments {
		seg = strings.TrimSpace(seg)
		if seg == "" || strings.EqualFold(seg, "api") {
			continue
		}
		if strings.HasPrefix(seg, "{") && strings.HasSuffix(seg, "}") {
			b.WriteString("By")
			b.WriteString(pascal(strings.Trim(seg, "{}")))
			continue
		}
		b.WriteString(pascal(seg))
	}
	ident := b.String()
	if ident == "" {
		ident = fmt.Sprintf("Api%d", index+1)
	}
	if used[ident] {
		ident = fmt.Sprintf("%s%d", ident, index+1)
	}
	used[ident] = true
	return ident
}

// topicIdent 把事件主题变成标识：fee.bill.created → FeeBillCreated。
func topicIdent(topic string, index int, used map[string]bool) string {
	parts := strings.FieldsFunc(topic, func(r rune) bool { return r == '.' || r == '-' || r == '_' })
	var b strings.Builder
	for _, p := range parts {
		b.WriteString(pascal(p))
	}
	ident := b.String()
	if ident == "" {
		ident = fmt.Sprintf("Event%d", index+1)
	}
	if used[ident] {
		ident = fmt.Sprintf("%s%d", ident, index+1)
	}
	used[ident] = true
	return ident
}

// entityIdent 推实体的类型名。
func entityIdent(name string, index int, used map[string]bool) string {
	ident := ""
	for _, r := range name {
		if r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
			ident += string(r)
		} else if r == ' ' || r == '_' || r == '-' {
			ident += " "
		}
	}
	ident = pascal(ident)
	if ident == "" || !startsLetter(ident) {
		ident = fmt.Sprintf("Entity%d", index+1)
	}
	if used[ident] {
		ident = fmt.Sprintf("%s%d", ident, index+1)
	}
	used[ident] = true
	return ident
}

// fieldIdent 推字段名：id → ID，due_date → DueDate，中文 → Field1。
func fieldIdent(name string, index int) string {
	ascii := ""
	for _, r := range name {
		if r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
			ascii += string(r)
		} else if r == '_' || r == '-' || r == ' ' {
			ascii += " "
		}
	}
	ident := pascal(ascii)
	if ident == "" || !startsLetter(ident) {
		return fmt.Sprintf("Field%d", index+1)
	}
	if strings.EqualFold(ident, "Id") {
		return "ID"
	}
	return ident
}

func pascal(s string) string {
	var b strings.Builder
	upper := true
	for _, r := range s {
		if r == ' ' || r == '_' || r == '-' {
			upper = true
			continue
		}
		if upper {
			b.WriteRune(unicode.ToUpper(r))
			upper = false
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func startsLetter(s string) bool {
	for _, r := range s {
		return unicode.IsLetter(r)
	}
	return false
}

func pathArgs(path string) []string {
	var out []string
	for _, seg := range strings.Split(path, "/") {
		seg = strings.TrimSpace(seg)
		if strings.HasPrefix(seg, "{") && strings.HasSuffix(seg, "}") {
			out = append(out, strings.Trim(seg, "{}"))
		}
	}
	return out
}

func isReadMethod(method string) bool {
	switch method {
	case "GET", "HEAD", "OPTIONS":
		return true
	}
	return false
}

func goTypeOf(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "int", "integer", "bigint", "long", "smallint", "int64", "int32":
		return "int64"
	case "bool", "boolean":
		return "bool"
	case "decimal", "number", "numeric", "float", "double", "money", "amount":
		// 金额与十进制一律用字符串：生成物不做浮点运算，先保住精度。
		return "string"
	case "date", "datetime", "time", "timestamp":
		return "string"
	}
	return "string"
}

func javaTypeOf(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "int", "integer", "int32":
		return "Integer"
	case "bigint", "long", "int64":
		return "Long"
	case "smallint":
		return "Integer"
	case "bool", "boolean":
		return "Boolean"
	case "decimal", "number", "numeric", "float", "double", "money", "amount":
		return "java.math.BigDecimal"
	case "date", "datetime", "time", "timestamp":
		return "String"
	}
	return "String"
}

// DDDGoFiles 按已确认契约生成 DDD 分层的 Go 模块（Gitee #IL2RJB）。
//
// 入参必须带已确认契约：没有契约时返回空表，由调用方回退 AD 正文并写明原因——
// 生成器不假装自己用了契约。
func DDDGoFiles(s Spec) map[string]string {
	if s.ADContract == nil {
		return nil
	}
	shape := ShapeOf(s)
	module := "i3/" + s.UnitID
	if strings.TrimSpace(s.UnitID) == "" {
		module = "i3/unit"
	}
	out := map[string]string{
		dddGoModPath: "module " + module + "\n\ngo 1.22\n",
	}
	put := func(path, body string) {
		// 生成的是真代码：格式化是编译前的最低要求，格式化失败说明模板坏了，
		// 这时原样写入，让编译失败去暴露问题，而不是在这里假装成功。
		if formatted, err := format.Source([]byte(body)); err == nil {
			body = string(formatted)
		}
		out[path] = body
	}

	put(dddGoDomain+"/domain.go", goDomainFile(shape))
	if len(shape.Entities) > 0 {
		put(dddGoDomain+"/repository.go", goRepositoryFile(shape))
	}
	put(dddGoApp+"/gateway.go", goGatewayFile(module))
	put(dddGoInfra+"/repository.go", goMemoryRepoFile(module, shape))
	put(dddGoIfaces+"/dto.go", goDTOFile(shape))
	put(dddGoIfaces+"/errors.go", goErrorFile(shape))
	put(dddGoIfaces+"/router.go", goRouterFile(module, shape))
	put(dddGoIfaces+"/router_test.go", goRouterTestFile(shape))
	put(dddGoEvents+"/events.go", goEventsFile(shape))
	put(dddGoEvents+"/bus_test.go", goEventsTestFile(shape))
	put(dddGoEntry, goEntryFile(module, shape))
	put("domain/domain_test.go", goDomainTestFile(shape))
	put("app/gateway_test.go", goAppTestFile(module, shape))
	out["README.md"] = DDDGoReadme(s)
	return out
}

func goDomainFile(shape DDDShape) string {
	var b strings.Builder
	b.WriteString("// Package domain 是本单元的领域层：实体、值对象、仓储接口。\n")
	b.WriteString("//\n")
	b.WriteString("// 实体与字段从已确认的 AD 契约推导；只做 DDD 基本分层，不做 Event Sourcing、\n")
	b.WriteString("// 不做 CQRS：状态由仓储直接读写。（Gitee #IL2RJB）\n")
	b.WriteString("package domain\n")
	if len(shape.Entities) == 0 {
		b.WriteString("\n// 契约没有数据模型实体：领域层只留一个空壳，接口与事件仍按契约生成。\n")
	}
	for i, ent := range shape.Entities {
		fmt.Fprintf(&b, "\n// EntityName%d 是 AD 数据模型里的实体原名。\nconst EntityName%d = %s\n", i+1, i+1, strconv.Quote(ent.Name))
		fmt.Fprintf(&b, "\n// %s 对应 AD 数据模型实体「%s」。\n", ent.Ident, ent.Name)
		fmt.Fprintf(&b, "type %s struct {\n", ent.Ident)
		for _, f := range ent.Fields {
			fmt.Fprintf(&b, "\t%s %s `json:%s`\n", f.Ident, f.GoType, strconv.Quote(f.Name))
		}
		b.WriteString("}\n")
	}
	// RecordStore 始终声明：v2 契约以物理表（Tables）建模时 Entities 可为空，但 app.Gateway 与
	// infrastructure/memory.Repo 仍依赖 domain.RecordStore 完成接口留痕与测试闭环。
	fmt.Fprintf(&b, "\n// RecordStore 是应用层依赖的最小仓储能力：接口骨架按路由逐条留痕。\ntype RecordStore interface {\n"+
		"\tAppend(api string, body map[string]any) map[string]any\n\tList(api string) []map[string]any\n}\n")
	return b.String()
}

func goRepositoryFile(shape DDDShape) string {
	var b strings.Builder
	b.WriteString("// 仓储接口只声明领域要什么，不规定怎么存：实现在 infrastructure。\n")
	b.WriteString("package domain\n")
	for _, ent := range shape.Entities {
		fmt.Fprintf(&b, "\n// %sRepository 是「%s」聚合的仓储接口。\n", ent.Ident, ent.Name)
		fmt.Fprintf(&b, "type %sRepository interface {\n\tSave(%s) error\n\tAll() []%s\n}\n", ent.Ident, ent.Ident, ent.Ident)
	}
	return b.String()
}

func goGatewayFile(module string) string {
	return `// Package app 是应用层：用例编排，只依赖领域层的接口。
//
// 只做 DDD 基本分层，不做 CQRS：没有读写模型分离，查询与写入都走同一个仓储。
package app

import "` + module + `/domain"

// Gateway 承接接口层的调用，把一次请求编排成领域操作。
type Gateway struct {
	store domain.RecordStore
}

// NewGateway 装配应用层。
func NewGateway(store domain.RecordStore) *Gateway {
	return &Gateway{store: store}
}

// Result 是一次用例执行的结果。
type Result struct {
	API  string         ` + "`json:\"api\"`" + `
	Data map[string]any ` + "`json:\"data,omitempty\"`" + `
}

// Execute 执行一次写入型用例。
func (g *Gateway) Execute(api string, body map[string]any) Result {
	return Result{API: api, Data: g.store.Append(api, body)}
}

// Query 执行一次读取型用例。
func (g *Gateway) Query(api string) []map[string]any { return g.store.List(api) }
`
}

func goMemoryRepoFile(module string, shape DDDShape) string {
	var b strings.Builder
	b.WriteString("// Package memory 是仓储的内存实现：单测与本地演示能跑通，不连真库。\npackage memory\n\n")
	if len(shape.Entities) > 0 {
		b.WriteString("import (\n\t\"fmt\"\n\t\"sync\"\n\n\t\"" + module + "/domain\"\n)\n")
	} else {
		b.WriteString("import (\n\t\"sync\"\n\n\t\"" + module + "/domain\"\n)\n")
	}
	b.WriteString(`
// Repo 实现领域层的 RecordStore：按接口名字记下每一次写入。
type Repo struct {
	mu      sync.Mutex
	records map[string][]map[string]any
}

// New 造一个空的仓储。
func New() *Repo {
	return &Repo{records: map[string][]map[string]any{}}
}

var _ domain.RecordStore = (*Repo)(nil)

// Append 把一次写入记在接口名字下，返回本次写入的条目。
func (r *Repo) Append(api string, body map[string]any) map[string]any {
	r.mu.Lock()
	defer r.mu.Unlock()
	row := make(map[string]any, len(body)+1)
	for k, v := range body {
		row[k] = v
	}
	row["api"] = api
	r.records[api] = append(r.records[api], row)
	return row
}

// List 列出某个接口写入过的条目。
func (r *Repo) List(api string) []map[string]any {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]map[string]any, len(r.records[api]))
	copy(out, r.records[api])
	return out
}
`)
	// 每个聚合一个独立仓储实现：同一个类型上不能有两个同名 Save（Go 没有重载），
	// 拆成 Entity1Repo / Entity2Repo 才既保住接口又编译得过。
	for _, ent := range shape.Entities {
		fmt.Fprintf(&b, `
// %sRepo 是「%s」的内存仓储。
type %sRepo struct {
	mu   sync.Mutex
	rows map[string]domain.%s
}

// New%sRepo 造一个空的「%s」仓储。
func New%sRepo() *%sRepo {
	return &%sRepo{rows: map[string]domain.%s{}}
}

var _ domain.%sRepository = (*%sRepo)(nil)

// Save 留下一条「%s」。
func (r *%sRepo) Save(entity domain.%s) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rows[fmt.Sprintf("%%v", entity)] = entity
	return nil
}

// All 返回全部「%s」。
func (r *%sRepo) All() []domain.%s {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]domain.%s, 0, len(r.rows))
	for _, v := range r.rows {
		out = append(out, v)
	}
	return out
}
`, ent.Ident, ent.Name,
			ent.Ident, ent.Ident,
			ent.Ident, ent.Name, ent.Ident, ent.Ident, ent.Ident, ent.Ident,
			ent.Ident, ent.Ident, ent.Name,
			ent.Ident, ent.Ident,
			ent.Name, ent.Ident, ent.Ident, ent.Ident)
	}
	return b.String()
}

func goDTOFile(shape DDDShape) string {
	var b strings.Builder
	b.WriteString("// Package httpapi 是接口层：路由与 DTO 由契约逐条生成。\n")
	b.WriteString("//\n// 只做 DDD 基本分层，不做 CQRS：这里没有独立的读模型，读接口直接查仓储。\n")
	b.WriteString("package httpapi\n\nimport (\n\t\"encoding/json\"\n\t\"net/http\"\n)\n")
	for _, api := range shape.APIs {
		fmt.Fprintf(&b, "\n// %sRequest 是契约「%s %s」的入参骨架（AD 入参摘要：%s）。\n", api.Ident, api.Method, api.Path, orDash(api.Request))
		fmt.Fprintf(&b, "type %sRequest struct {\n\tFields map[string]string `json:\"fields,omitempty\"`\n}\n", api.Ident)
		fmt.Fprintf(&b, "\n// %sResponse 是契约「%s %s」的出参骨架（AD 出参摘要：%s）。\n", api.Ident, api.Method, api.Path, orDash(api.Response))
		fmt.Fprintf(&b, "type %sResponse struct {\n\tAPI string `json:\"api\"`\n\tItems []map[string]any `json:\"items,omitempty\"`\n\tData map[string]any `json:\"data,omitempty\"`\n}\n", api.Ident)
	}
	b.WriteString("\n// writeJSON 统一出参编码。\nfunc writeJSON(w http.ResponseWriter, status int, v any) {\n\tw.Header().Set(\"Content-Type\", \"application/json\")\n\tw.WriteHeader(status)\n\t_ = json.NewEncoder(w).Encode(v)\n}\n")
	return b.String()
}

func shapeModule(shape DDDShape) string {
	if strings.TrimSpace(shape.UnitID) == "" {
		return "i3/unit"
	}
	return "i3/" + shape.UnitID
}

func goErrorFile(shape DDDShape) string {
	var b strings.Builder
	b.WriteString("package httpapi\n\n// 错误码常量来自契约：接口、调用方与测试用同一组码判断。\nconst (\n")
	if len(shape.ErrorCodes) == 0 {
		b.WriteString("\t// 契约没有声明错误码。\n\tErrCodeNone = \"\"\n")
	}
	for _, e := range shape.ErrorCodes {
		fmt.Fprintf(&b, "\t// %s\n\tErrCode%s = %s\n", orDash(e.Meaning), codeIdent(e.Code), strconv.Quote(strings.TrimSpace(e.Code)))
	}
	b.WriteString(")\n")
	return b.String()
}

func codeIdent(code string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(code) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "Unknown"
	}
	return b.String()
}

func hasRootRoute(apis []dddAPI) bool {
	for _, api := range apis {
		if api.Method == "GET" && (api.Path == "/" || api.Path == "/{$}") {
			return true
		}
	}
	return false
}

func dddPreviewHTML(shape DDDShape) string {
	title := strings.TrimSpace(shape.UnitName)
	if title == "" {
		title = shape.UnitID
	}
	if title == "" {
		title = "PBC 业务预览"
	}
	var rows strings.Builder
	for i, api := range shape.APIs {
		callPath := testPath(api.Path)
		fmt.Fprintf(&rows,
			`<tr><td><span class="m m-%s">%s</span></td><td><code>%s</code></td><td><button type="button" data-idx="%d" data-method="%s" data-path="%s">试调</button></td></tr>`,
			strings.ToLower(stdhtml.EscapeString(api.Method)),
			stdhtml.EscapeString(api.Method),
			stdhtml.EscapeString(api.Path),
			i,
			stdhtml.EscapeString(api.Method),
			stdhtml.EscapeString(callPath),
		)
	}
	if rows.Len() == 0 {
		rows.WriteString(`<tr><td colspan="3">当前契约未声明 HTTP 接口，可通过 /healthz 验证服务状态。</td></tr>`)
	}
	return `<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<link rel="icon" href="data:,">
<title>` + stdhtml.EscapeString(title) + ` · 业务预览</title>
<style>
body{margin:0;padding:24px;font:14px/1.6 -apple-system,BlinkMacSystemFont,"Segoe UI",sans-serif;background:#0f172a;color:#e2e8f0}
main{max-width:980px;margin:0 auto}
header{display:flex;justify-content:space-between;align-items:center;gap:12px;margin-bottom:20px;padding-bottom:12px;border-bottom:1px solid #334155}
h1{margin:0;font-size:20px}
.meta{font-size:12px;color:#94a3b8}
.badge{padding:3px 10px;border-radius:999px;background:#14532d;color:#86efac;font-size:12px}
table{width:100%;border-collapse:collapse;background:#1e293b;border-radius:8px;overflow:hidden}
th,td{padding:10px 12px;border-bottom:1px solid #334155;text-align:left}
th{font-size:12px;color:#94a3b8;background:#0b1220}
.m{display:inline-block;padding:2px 6px;border-radius:4px;font:700 11px monospace;background:#334155;color:#f8fafc}
.m-get{background:#1e3a8a;color:#bfdbfe}.m-post{background:#14532d;color:#bbf7d0}.m-put,.m-patch{background:#78350f;color:#fde68a}.m-delete{background:#7f1d1d;color:#fecaca}
button{padding:4px 10px;border:1px solid #475569;border-radius:6px;background:#0f172a;color:#e2e8f0;cursor:pointer}
button:hover{background:#334155}
pre{margin-top:16px;padding:12px;border-radius:8px;background:#020617;color:#cbd5e1;overflow:auto;min-height:60px}
</style>
</head>
<body>
<main>
<header>
<div><h1>` + stdhtml.EscapeString(title) + `</h1><div class="meta">单元：` + stdhtml.EscapeString(shape.UnitID) + ` · DDD 契约运行预览</div></div>
<span id="hz" class="badge">健康检查中…</span>
</header>
<table>
<thead><tr><th>方法</th><th>契约路径</th><th>交互</th></tr></thead>
<tbody>` + rows.String() + `</tbody>
</table>
<pre id="out">点击任意接口「试调」可实时验证内存态 DDD 路由响应。</pre>
</main>
<script>
fetch('/healthz').then(r=>r.json()).then(d=>{document.getElementById('hz').textContent=d.ok?'服务在线 · /healthz OK':'状态异常';}).catch(()=>{document.getElementById('hz').textContent='健康检查失败';});
document.querySelectorAll('button[data-path]').forEach(btn=>{btn.addEventListener('click',async()=>{const m=btn.dataset.method,p=btn.dataset.path,o=document.getElementById('out');o.textContent='请求中 '+m+' '+p+' ...';try{const init={method:m,headers:{}};if(m==='POST'||m==='PUT'||m==='PATCH'){init.headers['Content-Type']='application/json';init.body='{}';}const r=await fetch(p,init);const t=await r.text();o.textContent=m+' '+p+' -> HTTP '+r.status+'\n'+t;}catch(e){o.textContent='请求失败: '+e;}});});
</script>
</body>
</html>`
}

func goRouterFile(module string, shape DDDShape) string {
	var b strings.Builder
	b.WriteString("package httpapi\n\nimport (\n\t\"encoding/json\"\n\t\"io\"\n\t\"net/http\"\n\n\t\"" + module + "/app\"\n)\n")
	if !hasRootRoute(shape.APIs) {
		fmt.Fprintf(&b, "\nconst previewHomeHTML = %s\n", strconv.Quote(dddPreviewHTML(shape)))
	}
	b.WriteString(`
// Meta 是服务自述：部署与健康检查按它核对「起的是哪个单元」。
type Meta struct {
	Unit string
	Name string
}

// NewRouter 按契约的接口列表逐条注册路由，并挂上健康检查。
func NewRouter(g *app.Gateway, meta Meta) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "unit": meta.Unit, "name": meta.Name, "layering": "ddd"})
	})
`)
	if !hasRootRoute(shape.APIs) {
		b.WriteString("\tmux.HandleFunc(\"GET /{$}\", func(w http.ResponseWriter, _ *http.Request) {\n\t\tw.Header().Set(\"Content-Type\", \"text/html; charset=utf-8\")\n\t\tw.WriteHeader(http.StatusOK)\n\t\t_, _ = w.Write([]byte(previewHomeHTML))\n\t})\n")
	}
	for _, api := range shape.APIs {
		fmt.Fprintf(&b, "\tmux.HandleFunc(%s, handle%s(g))\n", strconv.Quote(api.Method+" "+api.Path), api.Ident)
	}
	b.WriteString("\treturn mux\n}\n")
	for _, api := range shape.APIs {
		fmt.Fprintf(&b, "\n// handle%s 对应契约「%s %s」。\n", api.Ident, api.Method, api.Path)
		fmt.Fprintf(&b, "func handle%s(g *app.Gateway) http.HandlerFunc {\n\treturn func(w http.ResponseWriter, r *http.Request) {\n", api.Ident)
		b.WriteString("\t\treq := " + api.Ident + "Request{}\n")
		b.WriteString("\t\tif err := json.NewDecoder(r.Body).Decode(&req); err != nil && err != io.EOF {\n\t\t\twriteJSON(w, http.StatusBadRequest, map[string]any{\"error\": err.Error()})\n\t\t\treturn\n\t\t}\n")
		b.WriteString("\t\tbody := map[string]any{}\n\t\tfor k, v := range req.Fields {\n\t\t\tbody[k] = v\n\t\t}\n")
		for _, arg := range api.PathArgs {
			fmt.Fprintf(&b, "\t\tif v := r.PathValue(%s); v != \"\" {\n\t\t\tbody[%s] = v\n\t\t}\n", strconv.Quote(arg), strconv.Quote(arg))
		}
		if api.ReadOnly {
			fmt.Fprintf(&b, "\t\titems := g.Query(%s)\n", strconv.Quote(api.Method+" "+api.Path))
			fmt.Fprintf(&b, "\t\twriteJSON(w, http.StatusOK, %sResponse{API: %s, Items: items})\n", api.Ident, strconv.Quote(api.Method+" "+api.Path))
		} else {
			fmt.Fprintf(&b, "\t\tresult := g.Execute(%s, body)\n", strconv.Quote(api.Method+" "+api.Path))
			fmt.Fprintf(&b, "\t\twriteJSON(w, http.StatusOK, %sResponse{API: result.API, Data: result.Data})\n", api.Ident)
		}
		b.WriteString("\t}\n}\n")
	}
	return b.String()
}

func goRouterTestFile(shape DDDShape) string {
	var b strings.Builder
	b.WriteString(`package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"` + shapeModule(shape) + `/app"
	"` + shapeModule(shape) + `/infrastructure/memory"
)

// 路由逐条来自契约：每一条都必须真的挂上，且读接口能返回 200。
func TestContractRoutesAreRegistered(t *testing.T) {
	mux := NewRouter(app.NewGateway(memory.New()), Meta{Unit: "` + shape.UnitID + `", Name: "` + shape.UnitName + `"})
	cases := []struct {
		method string
		path   string
	}{
`)
	for _, api := range shape.APIs {
		fmt.Fprintf(&b, "\t\t{%s, %s},\n", strconv.Quote(api.Method), strconv.Quote(testPath(api.Path)))
	}
	b.WriteString(`	}
	for _, c := range cases {
		var body *strings.Reader
		if c.method == http.MethodPost || c.method == http.MethodPut || c.method == http.MethodPatch {
			body = strings.NewReader(` + "`{}`" + `)
		} else {
			body = strings.NewReader("")
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(c.method, c.path, body))
		if rec.Code == http.StatusNotFound {
			t.Fatalf("契约里的 %s %s 没有挂上路由", c.method, c.path)
		}
		if rec.Code >= http.StatusInternalServerError {
			t.Fatalf("契约里的 %s %s 执行失败：%d %s", c.method, c.path, rec.Code, rec.Body.String())
		}
	}
}

// 健康检查要能报告本单元：部署与发布按它核对。
func TestHealthzReportsUnit(t *testing.T) {
	mux := NewRouter(app.NewGateway(memory.New()), Meta{Unit: "` + shape.UnitID + `", Name: "` + shape.UnitName + `"})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("健康检查应返回 200，实际 %d", rec.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["ok"] != true || body["unit"] != "` + shape.UnitID + `" {
		t.Fatalf("健康检查应报告本单元：%v", body)
	}
}
`)
	if !hasRootRoute(shape.APIs) {
		b.WriteString(`
// 业务预览根路径应返回可渲染 HTML 页面。
func TestPreviewRootServesHTML(t *testing.T) {
	mux := NewRouter(app.NewGateway(memory.New()), Meta{Unit: "` + shape.UnitID + `", Name: "` + shape.UnitName + `"})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("预览首页应返回 200，实际 %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Fatalf("预览首页应返回 text/html，实际 %q", ct)
	}
	if !strings.Contains(rec.Body.String(), ` + "`<link rel=\"icon\" href=\"data:,\">`" + `) {
		t.Fatalf("预览首页应内联空 data favicon 避免浏览器请求 /favicon.ico 404")
	}
}
`)
	}
	return b.String()
}

// testPath 把契约里的 {id} 换成可直接请求的段。
func testPath(path string) string {
	out := path
	for _, arg := range pathArgs(path) {
		out = strings.ReplaceAll(out, "{"+arg+"}", "x")
	}
	return out
}

func goEventsFile(shape DDDShape) string {
	var b strings.Builder
	b.WriteString("// Package events 是事件接口层：主题与载荷结构体由契约逐条生成。\n")
	b.WriteString("//\n// 只做发布/订阅两种方向；不做 Event Sourcing（事件不是唯一真相来源）。\n")
	b.WriteString("package events\n\nimport \"sync\"\n\nconst (\n")
	if len(shape.Events) == 0 {
		b.WriteString("\t// 契约没有声明事件。\n\tTopicNone = \"\"\n")
	}
	for _, e := range shape.Events {
		fmt.Fprintf(&b, "\t// Topic%s 是契约里的事件主题（方向：%s）。\n\tTopic%s = %s\n", e.Ident, directionText(e.Direction), e.Ident, strconv.Quote(e.Topic))
	}
	b.WriteString(")\n")
	for _, e := range shape.Events {
		fmt.Fprintf(&b, "\n// %sPayload 是「%s」的载荷骨架（AD 载荷摘要：%s）。\n", e.Ident, e.Topic, orDash(e.Payload))
		fmt.Fprintf(&b, "type %sPayload struct {\n\tFields []string `json:\"fields,omitempty\"`\n}\n", e.Ident)
	}
	b.WriteString(`
// Publisher 是发布方依赖的接口。
type Publisher interface {
	Publish(topic string, payload any) error
}

// Subscriber 是订阅方依赖的接口。
type Subscriber interface {
	Subscribe(topic string, handler func(payload any) error) error
}

// Bus 是进程内事件总线：单测能真跑一遍发布与订阅，不依赖外部中间件。
type Bus struct {
	mu       sync.Mutex
	handlers map[string][]func(any) error
}

// NewBus 造一个空总线。
func NewBus() *Bus { return &Bus{handlers: map[string][]func(any) error{}} }

var (
	_ Publisher  = (*Bus)(nil)
	_ Subscriber = (*Bus)(nil)
)

// Publish 把载荷交给该主题的全部订阅者。
func (b *Bus) Publish(topic string, payload any) error {
	b.mu.Lock()
	handlers := append([]func(any) error(nil), b.handlers[topic]...)
	b.mu.Unlock()
	for _, h := range handlers {
		if err := h(payload); err != nil {
			return err
		}
	}
	return nil
}

// Subscribe 登记一个订阅者。
func (b *Bus) Subscribe(topic string, handler func(payload any) error) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.handlers[topic] = append(b.handlers[topic], handler)
	return nil
}
`)
	// 契约事件的接线（Gitee #IL48ZS T12）：只声明主题常量不算接上。
	// 每个订阅条目登记一个消费者、每个发布条目给出发布入口，反查才有可核对的落点；
	// 缺了哪一侧，反查会把它判成 missing（这正是注入「缺失事件消费」要拦的）。
	if len(shape.Events) > 0 {
		b.WriteString("\n// Wire 按契约把订阅条目接到总线上。\nfunc Wire(bus *Bus) {\n")
		for _, e := range shape.Events {
			if e.Direction == "sub" {
				fmt.Fprintf(&b, "\t_ = bus.Subscribe(Topic%s, func(payload any) error { return nil })\n", e.Ident)
			}
		}
		b.WriteString("}\n")
		for _, e := range shape.Events {
			if e.Direction == "sub" {
				continue
			}
			fmt.Fprintf(&b, "\n// Publish%s 把一条「%s」交给总线。\nfunc Publish%s(bus *Bus, payload any) error {\n\treturn bus.Publish(Topic%s, payload)\n}\n",
				e.Ident, e.Topic, e.Ident, e.Ident)
		}
	}
	return b.String()
}

func goEventsTestFile(shape DDDShape) string {
	topic := "demo.topic"
	if len(shape.Events) > 0 {
		topic = shape.Events[0].Topic
	}
	return `package events

import "testing"

// 事件总线要真的能发布与订阅：骨架不能只是几个常量。
func TestBusDeliversToSubscribers(t *testing.T) {
	bus := NewBus()
	topic := ` + strconv.Quote(topic) + `
	got := 0
	if err := bus.Subscribe(topic, func(any) error {
		got++
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := bus.Publish(topic, map[string]any{"id": "1"}); err != nil {
		t.Fatal(err)
	}
	if got != 1 {
		t.Fatalf("订阅者应收到一条事件，实际 %d", got)
	}
}
` + eventTopicTest(shape)
}

// eventTopicTest 逐条断言契约事件主题真的落成了常量。
func eventTopicTest(shape DDDShape) string {
	if len(shape.Events) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n// 契约里的每个主题都要落成常量。\nfunc TestContractTopicsAreDeclared(t *testing.T) {\n\tcases := []struct{ got, want string }{\n")
	for _, e := range shape.Events {
		fmt.Fprintf(&b, "\t\t{Topic%s, %s},\n", e.Ident, strconv.Quote(e.Topic))
	}
	b.WriteString("\t}\n\tfor _, c := range cases {\n\t\tif c.got != c.want {\n\t\t\tt.Fatalf(\"事件主题不符：%q != %q\", c.got, c.want)\n\t\t}\n\t}\n}\n")
	return b.String()
}

func goEntryFile(module string, shape DDDShape) string {
	return `// Package main 组装领域、应用、接口与内存仓储。
package main

import (
	"log"
	"net"
	"net/http"
	"os"

	"` + module + `/app"
	"` + module + `/infrastructure/memory"
	"` + module + `/interfaces/httpapi"
)

const unitID = ` + strconv.Quote(shape.UnitID) + `
const unitName = ` + strconv.Quote(shape.UnitName) + `

func main() {
	store := memory.New()
	mux := httpapi.NewRouter(app.NewGateway(store), httpapi.Meta{Unit: unitID, Name: unitName})
	addr := os.Getenv("ADDR")
	if addr == "" {
		addr = "127.0.0.1:0"
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("listen=%s", ln.Addr().String())
	log.Fatal(http.Serve(ln, mux))
}
`
}

func goDomainTestFile(shape DDDShape) string {
	var b strings.Builder
	b.WriteString("package domain_test\n\nimport (\n\t\"testing\"\n\n\t\"" + shapeModule(shape) + "/domain\"\n\t\"" + shapeModule(shape) + "/infrastructure/memory\"\n)\n")
	b.WriteString("\n// 契约里的每个实体都要有结构体与仓储接口，且内存实现真的实现它。\nfunc TestContractEntitiesAreModeled(t *testing.T) {\n")
	if len(shape.Entities) == 0 {
		b.WriteString("\t// 契约未声明旧版 Entities 时，至少验证内存仓储满足领域层 RecordStore 接口。\n\tvar _ domain.RecordStore = memory.New()\n\treturn\n")
	} else {
		b.WriteString("\tcases := []struct {\n\t\tname string\n\t\tv    any\n\t}{\n")
		for i, ent := range shape.Entities {
			fmt.Fprintf(&b, "\t\t{domain.EntityName%d, domain.%s{}},\n", i+1, ent.Ident)
		}
		b.WriteString("\t}\n\tfor _, c := range cases {\n\t\tif c.name == \"\" {\n\t\t\tt.Fatalf(\"实体 %T 没有保留 AD 原名\", c.v)\n\t\t}\n\t}\n")
		for _, ent := range shape.Entities {
			fmt.Fprintf(&b, "\tif err := memory.New%sRepo().Save(domain.%s{}); err != nil {\n\t\tt.Fatal(err)\n\t}\n", ent.Ident, ent.Ident)
		}
	}
	b.WriteString("}\n")
	return b.String()
}

func goAppTestFile(module string, shape DDDShape) string {
	return `package app_test

import (
	"testing"

	"` + module + `/app"
	"` + module + `/infrastructure/memory"
)

// 用例层只依赖领域接口：换成内存实现就能跑一遍写入与查询。
func TestGatewayExecuteThenQuery(t *testing.T) {
	g := app.NewGateway(memory.New())
	api := "POST /api/demo"
	g.Execute(api, map[string]any{"id": "1"})
	items := g.Query(api)
	if len(items) != 1 || items[0]["id"] != "1" {
		t.Fatalf("写入后应能查到同一接口的记录：%v", items)
	}
}
`
}

// DDDGoReadme 是生成物的说明：读的是哪一版契约、分了哪些层、不做什么、一致性结论。
func DDDGoReadme(s Spec) string {
	shape := ShapeOf(s)
	var b strings.Builder
	fmt.Fprintf(&b, "# %s · 代码（DDD 基本分层）\n\n", s.UnitName)
	b.WriteString("> 依据已确认的结构化 AD 契约生成（Gitee #IL2RJB）。\n\n")
	if s.ADContract != nil {
		fmt.Fprintf(&b, "- 契约来源：AD %s；确认人 %s · %s\n", orDash(s.ADContract.ExtractedFrom),
			orDash(s.ADContract.ConfirmedBy), orDash(s.ADContract.ConfirmedAt))
	}
	b.WriteString("- 分层：`domain/`（实体、值对象、仓储接口）→ `app/`（用例）→ `interfaces/`（路由、DTO、事件）→ `infrastructure/`（内存仓储实现）。\n")
	b.WriteString("- 跨单元：只经契约声明的 API 或事件；生成阶段扫描到其它单元的内部包会直接报错。\n")
	b.WriteString("- **不做 Event Sourcing，不做 CQRS**：状态由仓储直接读写，没有事件溯源流，也没有读写模型分离。\n")
	b.WriteString("- 生成物只用 Go 标准库，可离线 `go test ./...` 与 `go build`。\n\n")
	b.WriteString("## 契约 → 代码映射\n\n")
	b.WriteString("| 契约条目 | 代码落点 |\n|---|---|\n")
	for _, ent := range shape.Entities {
		fmt.Fprintf(&b, "| 实体 %s | `domain.%s` |\n", ent.Name, ent.Ident)
	}
	for _, api := range shape.APIs {
		fmt.Fprintf(&b, "| %s `%s` | `interfaces/httpapi` 路由 + `%sRequest` / `%sResponse` |\n", api.Method, api.Path, api.Ident, api.Ident)
	}
	for _, e := range shape.Events {
		fmt.Fprintf(&b, "| 事件 `%s`（%s） | `interfaces/events.Topic%s` + `%sPayload` |\n", e.Topic, directionText(e.Direction), e.Ident, e.Ident)
	}
	return b.String()
}

// directionText 把 pub / sub 写成中文，页面与 README 同一套说法。
func directionText(direction string) string {
	if direction == "sub" {
		return "订阅"
	}
	return "发布"
}

// orDash 把空摘要写成「—」：注释里不留一个空洞，也不编一句没写的内容。
func orDash(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "—"
	}
	return s
}

// ---------- Java + Vue 的 DDD 分层（Gitee #IL2RJB）----------

// dddJavaRoot 定 DDD 分层文件用哪个 Java 包根。
//
// 必须与同一次生成里 JavaNeutralFiles 用的根包一致：那个根包由 AD 的「Java 根包：…」
// 或单元 id 派生（JavaRootPackage）。早期版本在这里写死 com.gzw.supervision，
// AD 声明了别的根包时，分层代码会落进 Spring 扫不到的包——生成出来了，却是死代码。
// 没有 AD 正文时（只有契约的单测场景）沿用历史默认根包。
func dddJavaRoot(s Spec) string {
	if strings.TrimSpace(s.ADText) == "" {
		return javaBaseRoot
	}
	root, err := JavaRootPackage(s.UnitID, s.ADText)
	if err != nil {
		return javaBaseRoot
	}
	return root
}

// dddJavaDir 把包根变成源码目录。
func dddJavaDir(root string) string {
	return "backend/src/main/java/" + strings.ReplaceAll(root, ".", "/")
}

// DDDJavaVueFiles 在既有 Java+Vue 工程之上补 DDD 分层。
//
// 只补领域层与契约派生件，不动 Spring Boot / Vue 的既有骨架：
//   - domain/：实体、值对象、仓储接口（Java interface）；
//   - application/：用例编排，只依赖 domain 的接口；
//   - interfaces/rest/：由契约接口逐条生成 Controller 与 DTO；
//   - interfaces/events/：事件主题与载荷 DTO；
//   - infrastructure/memory/：仓储的内存实现（单测能跑通，不连真库）。
//
// 没有已确认契约时返回空表：调用方必须回退 AD 正文并写明原因，不假装用了契约。
func DDDJavaVueFiles(s Spec) []File {
	if s.ADContract == nil {
		return nil
	}
	shape := ShapeOf(s)
	root := dddJavaRoot(s)
	base := dddJavaDir(root)
	out := map[string]string{
		base + "/domain/DddEntities.java":                        javaDDDEntities(shape, root),
		base + "/domain/RecordStore.java":                        javaRecordStore(root),
		base + "/application/DddUseCases.java":                   javaUseCases(root),
		base + "/interfaces/rest/DddDtos.java":                   javaDtos(shape, root),
		base + "/interfaces/rest/DddErrorCodes.java":             javaErrorCodes(shape, root),
		base + "/interfaces/rest/DddContracts.java":              javaContracts(shape, root),
		base + "/interfaces/events/DddEvents.java":               javaEvents(shape, root),
		base + "/infrastructure/memory/InMemoryRecordStore.java": javaInMemoryStore(root),
	}
	if len(shape.Entities) > 0 {
		out[base+"/domain/DddRepositories.java"] = javaRepositories(shape, root)
	}
	paths := make([]string, 0, len(out))
	for p := range out {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	files := make([]File, 0, len(paths))
	for _, p := range paths {
		files = append(files, File{Path: p, Content: out[p]})
	}
	return files
}

// javaDDDEntities 生成一个实体容器类：每个 AD 实体一个静态嵌套类。
//
// 为什么塞进一个文件：Java 一条 public class 一个文件，AD 实体名可能是中文，
// 没法直接当文件名。嵌套类保住「每个实体一个类型」，文件名保持 ASCII。
func javaDDDEntities(shape DDDShape, root string) string {
	var b strings.Builder
	b.WriteString("package " + root + ".domain;\n\n")
	b.WriteString("/**\n * 领域实体：从已确认的 AD 契约数据模型推导，命名与 AD 数据模型一致。\n")
	b.WriteString(" * 只做 DDD 基本分层，不做 Event Sourcing、不做 CQRS。\n */\n")
	b.WriteString("public final class DddEntities {\n\n  private DddEntities() {}\n")
	for i, ent := range shape.Entities {
		fmt.Fprintf(&b, "\n  /** AD 数据模型实体「%s」。 */\n", ent.Name)
		fmt.Fprintf(&b, "  public record %s(\n", ent.Ident)
		for j, f := range ent.Fields {
			sep := ","
			if j == len(ent.Fields)-1 {
				sep = ""
			}
			fmt.Fprintf(&b, "      %s %s%s // AD 字段 %s\n", f.JavaType, f.Ident, sep, f.Name)
		}
		if len(ent.Fields) == 0 {
			fmt.Fprintf(&b, "      String note%s // 契约里这个实体没有字段\n", "")
		}
		b.WriteString("  ) {}\n")
		fmt.Fprintf(&b, "\n  /** 实体原名（AD 数据模型）：不可丢，页面与追溯都按它核对。 */\n  public static final String ENTITY_NAME_%d = %s;\n", i+1, javaStr(ent.Name))
	}
	b.WriteString("}\n")
	return b.String()
}

func javaRepositories(shape DDDShape, root string) string {
	var b strings.Builder
	b.WriteString("package " + root + ".domain;\n\n")
	b.WriteString("/**\n * 仓储接口：领域层只声明要什么，实现在 infrastructure/memory。\n */\n")
	b.WriteString("public final class DddRepositories {\n\n  private DddRepositories() {}\n")
	for _, ent := range shape.Entities {
		fmt.Fprintf(&b, "\n  /** 「%s」的仓储。 */\n", ent.Name)
		fmt.Fprintf(&b, "  public interface %sRepository {\n    void save(DddEntities.%s entity);\n\n    java.util.List<DddEntities.%s> all();\n  }\n", ent.Ident, ent.Ident, ent.Ident)
	}
	b.WriteString("}\n")
	return b.String()
}

func javaRecordStore(root string) string {
	return "package " + root + `.domain;

import java.util.List;
import java.util.Map;

/**
 * 应用层依赖的最小仓储能力。领域层不关心怎么存，只关心能存能读。
 */
public interface RecordStore {
  Map<String, Object> append(String api, Map<String, Object> body);

  List<Map<String, Object>> list(String api);
}
`
}

func javaUseCases(root string) string {
	return "package " + root + `.application;

import ` + root + `.domain.RecordStore;
import java.util.List;
import java.util.Map;

/**
 * 应用层用例：只依赖 domain 的仓储接口，不碰 HTTP、不碰数据库。
 *
 * 只做 DDD 基本分层，不做 CQRS：命令与查询都是同一组用例方法。
 */
public final class DddUseCases {

  private final RecordStore store;

  public DddUseCases(RecordStore store) {
    this.store = store;
  }

  /** 一次写入型用例。 */
  public Map<String, Object> execute(String api, Map<String, Object> body) {
    return store.append(api, body);
  }

  /** 一次读取型用例。 */
  public List<Map<String, Object>> query(String api) {
    return store.list(api);
  }
}
`
}

func javaDtos(shape DDDShape, root string) string {
	var b strings.Builder
	b.WriteString("package " + root + ".interfaces.rest;\n\nimport java.util.List;\nimport java.util.Map;\n\n")
	b.WriteString("/**\n * DTO 骨架：由契约的接口逐条生成，字段名与 AD 的入参/出参摘要对应。\n */\n")
	b.WriteString("public final class DddDtos {\n\n  private DddDtos() {}\n")
	for _, api := range shape.APIs {
		fmt.Fprintf(&b, "\n  /** 契约「%s %s」的入参（AD 摘要：%s）。 */\n", api.Method, api.Path, orDash(api.Request))
		fmt.Fprintf(&b, "  public record %sRequest(Map<String, String> fields) {}\n", api.Ident)
		fmt.Fprintf(&b, "\n  /** 契约「%s %s」的出参（AD 摘要：%s）。 */\n", api.Method, api.Path, orDash(api.Response))
		fmt.Fprintf(&b, "  public record %sResponse(String api, List<Map<String, Object>> items, Map<String, Object> data) {}\n", api.Ident)
	}
	b.WriteString("}\n")
	return b.String()
}

func javaErrorCodes(shape DDDShape, root string) string {
	var b strings.Builder
	b.WriteString("package " + root + ".interfaces.rest;\n\n")
	b.WriteString("/**\n * 错误码常量：来自契约，接口与调用方用同一组码判断。\n */\n")
	b.WriteString("public final class DddErrorCodes {\n\n  private DddErrorCodes() {}\n")
	if len(shape.ErrorCodes) == 0 {
		b.WriteString("\n  /** 契约没有声明错误码。 */\n  public static final String NONE = \"\";\n")
	}
	for _, e := range shape.ErrorCodes {
		fmt.Fprintf(&b, "\n  /** %s */\n  public static final String CODE_%s = %s;\n", orDash(e.Meaning), javaIdent(codeIdent(e.Code)), javaStr(strings.TrimSpace(e.Code)))
	}
	b.WriteString("}\n")
	return b.String()
}

// javaContracts 是「契约 → 路由」的对照表：Spring 的注解很难按契约动态拼，
// 所以先把每条契约落成一张常量表 + 一个注册方法，Controller 再按它挂。
//
// 这样契约多一条、代码少一条时，一致性校验能直接读这张表判定，不靠猜。
func javaContracts(shape DDDShape, root string) string {
	var b strings.Builder
	b.WriteString("package " + root + ".interfaces.rest;\n\nimport java.util.List;\n\n")
	b.WriteString("/**\n * 契约路由表：每一条 AD 接口都对应一个方法 + 路径，Controller 与一致性校验都读它。\n */\n")
	b.WriteString("public final class DddContracts {\n\n  private DddContracts() {}\n\n")
	b.WriteString("  /** 一条契约路由。 */\n  public record Route(String method, String path, String handler) {}\n\n")
	b.WriteString("  public static final List<Route> ROUTES = List.of(\n")
	for i, api := range shape.APIs {
		sep := ","
		if i == len(shape.APIs)-1 {
			sep = ""
		}
		fmt.Fprintf(&b, "      new Route(%s, %s, %s)%s\n", javaStr(api.Method), javaStr(api.Path), javaStr(api.Ident), sep)
	}
	b.WriteString("  );\n}\n")
	return b.String()
}

func javaEvents(shape DDDShape, root string) string {
	var b strings.Builder
	b.WriteString("package " + root + ".interfaces.events;\n\nimport java.util.List;\nimport java.util.Map;\nimport java.util.function.Consumer;\n\n")
	b.WriteString("/**\n * 事件主题与载荷：方向只有发布 / 订阅两种。不做 Event Sourcing。\n */\n")
	b.WriteString("public final class DddEvents {\n\n  private DddEvents() {}\n")
	for _, e := range shape.Events {
		fmt.Fprintf(&b, "\n  /** 契约事件主题（方向：%s）。 */\n  public static final String TOPIC_%s = %s;\n", directionText(e.Direction), javaIdent(e.Ident), javaStr(e.Topic))
		fmt.Fprintf(&b, "\n  /** 「%s」的载荷骨架（AD 摘要：%s）。 */\n  public record %sPayload(List<String> fields) {}\n", e.Topic, orDash(e.Payload), e.Ident)
	}
	// 事件总线的最小接口 + 契约接线（Gitee #IL48ZS T12）：只声明主题不算接上，
	// 反查按 .publish / .subscribe 的调用点核对发布方与消费方。
	b.WriteString("\n  /** 事件总线的最小能力：发布与订阅。 */\n  public interface EventBus {\n    void publish(String topic, Object payload);\n    void subscribe(String topic, Consumer<Object> handler);\n  }\n")
	if len(shape.Events) > 0 {
		b.WriteString("\n  /** 按契约把订阅条目接到总线上。 */\n  public static void wire(EventBus bus) {\n")
		for _, e := range shape.Events {
			if e.Direction == "sub" {
				fmt.Fprintf(&b, "    bus.subscribe(TOPIC_%s, payload -> {});\n", javaIdent(e.Ident))
			}
		}
		b.WriteString("  }\n")
		for _, e := range shape.Events {
			if e.Direction == "sub" {
				continue
			}
			fmt.Fprintf(&b, "\n  /** 把一条「%s」交给总线。 */\n  public static void publish%s(EventBus bus, Object payload) {\n    bus.publish(TOPIC_%s, payload);\n  }\n",
				e.Topic, javaIdent(e.Ident), javaIdent(e.Ident))
		}
	}
	b.WriteString("}\n")
	return b.String()
}

func javaInMemoryStore(root string) string {
	var b strings.Builder
	b.WriteString("package " + root + ".infrastructure.memory;\n\nimport " + root + ".domain.RecordStore;\nimport java.util.ArrayList;\nimport java.util.LinkedHashMap;\nimport java.util.List;\nimport java.util.Map;\nimport java.util.concurrent.ConcurrentHashMap;\n\n")
	b.WriteString("/**\n * 仓储的内存实现：单测与本地演示能跑通，不连真库。\n */\n")
	b.WriteString("public final class InMemoryRecordStore implements RecordStore {\n\n")
	b.WriteString("  private final Map<String, List<Map<String, Object>>> records = new ConcurrentHashMap<>();\n\n")
	b.WriteString("  @Override\n  public Map<String, Object> append(String api, Map<String, Object> body) {\n")
	b.WriteString("    Map<String, Object> row = new LinkedHashMap<>(body);\n    row.put(\"api\", api);\n")
	b.WriteString("    records.computeIfAbsent(api, key -> new ArrayList<>()).add(row);\n    return row;\n  }\n\n")
	b.WriteString("  @Override\n  public List<Map<String, Object>> list(String api) {\n")
	b.WriteString("    return List.copyOf(records.getOrDefault(api, List.of()));\n  }\n}\n")
	return b.String()
}

// javaStr 生成 Java 字符串字面量。
func javaStr(s string) string { return javaStringLiteral(s) }

// javaIdent 把错误码变成 Java 常量名的后缀（409 → 409 不合法，前缀 CODE_ 已经带上）。
func javaIdent(s string) string {
	if s == "" {
		return "UNKNOWN"
	}
	var b strings.Builder
	for i, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '_' {
			b.WriteRune(r)
			continue
		}
		if r >= '0' && r <= '9' {
			if i == 0 {
				b.WriteString("N")
			}
			b.WriteRune(r)
			continue
		}
		b.WriteString("_")
	}
	return b.String()
}
