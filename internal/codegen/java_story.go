package codegen

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"maps"
	"regexp"
	"slices"
	"strings"
	"text/template"
	"unicode"
)

// JavaListSources carries the selected Story and the exact inputs captured by delivery.
type JavaListSources struct {
	Story     string            `json:"story"`
	Title     string            `json:"title"`
	Accept    []string          `json:"accept"`
	Data      []string          `json:"data"`
	PRD       string            `json:"prd"`
	AD        string            `json:"ad"`
	AT        string            `json:"at"`
	Backlog   string            `json:"backlog,omitempty"`
	Prototype string            `json:"prototype"`
	Versions  map[string]string `json:"versions"`
}

// JavaListPlan contains data only. SQL, permissions, endpoints and executable tests
// are assembled by the generator so the planner cannot supply executable code.
type JavaListPlan struct {
	Story        string              `json:"story"`
	Title        string              `json:"title"`
	Route        string              `json:"route"`
	Table        string              `json:"table"`
	Key          string              `json:"key"`
	Columns      []JavaListColumn    `json:"columns"`
	Roles        map[string]string   `json:"roles"`
	RoleEvidence map[string]string   `json:"roleEvidence,omitempty"`
	Rows         []map[string]string `json:"rows"`
	Cases        []JavaListCase      `json:"cases"`
}

type JavaListColumn struct {
	Name  string `json:"name"`
	Label string `json:"label"`
	Type  string `json:"type"`
}

type JavaListCase struct {
	AC         int      `json:"ac"`
	Role       string   `json:"role"`
	Scope      string   `json:"scope"`
	Status     int      `json:"status"`
	IDs        []string `json:"ids"`
	Evidence   string   `json:"evidence,omitempty"`
	EmptyTable bool     `json:"emptyTable,omitempty"`
}

func (c *JavaListCase) UnmarshalJSON(raw []byte) error {
	type fields JavaListCase
	wire := struct {
		*fields
		IDs []json.RawMessage `json:"ids"`
	}{fields: (*fields)(c)}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&wire); err != nil {
		return err
	}
	c.IDs = nil
	if wire.IDs == nil {
		return nil
	}
	c.IDs = make([]string, len(wire.IDs))
	for i, id := range wire.IDs {
		switch {
		case len(id) > 0 && id[0] == '"':
			if err := json.Unmarshal(id, &c.IDs[i]); err != nil {
				return err
			}
		case listIntegerID.Match(id):
			// 保留 JSON 的整数字面值，避免浮点转换或补出原文没有的前导零。
			c.IDs[i] = string(id)
		default:
			return fmt.Errorf("ids[%d] 必须为文本或十进制整数", i)
		}
	}
	return nil
}

const JavaListFence = "```i3-java-list"

var (
	javaRootLine    = regexp.MustCompile(`(?im)(?:Java\s*(?:根包|包名|base package)|根包|basePackage|base package|root package)\s*[:：=]\s*[\x60"']?([^\s\x60"'，。；;]+)`)
	javaSlug        = regexp.MustCompile(`[^a-z0-9]+`)
	listName        = regexp.MustCompile(`^[a-z][a-z0-9_]{0,47}$`)
	listRoute       = regexp.MustCompile(`^/api/(?:[a-z0-9][a-z0-9-]*/)*[a-z0-9][a-z0-9-]*$`)
	listRole        = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_-]{0,63}$`)
	listIntegerID   = regexp.MustCompile(`^-?(?:0|[1-9][0-9]*)$`)
	prototypeTag    = regexp.MustCompile(`(?s)<[^>]*>`)
	prototypeCode   = regexp.MustCompile(`(?is)<(script|style)\b[^>]*>.*?</(?:script|style)\s*>`)
	prototypeScript = regexp.MustCompile(`(?is)<script\b[^>]*>(.*?)</script\s*>`)
	prototypeLabel  = regexp.MustCompile(`(?is)<(?:h[1-6]|th|caption)\b[^>]*>([^<]{1,180})</(?:h[1-6]|th|caption)\s*>`)
)

func JavaRootPackage(unit, ad string) (string, error) {
	if declared := javaRootLine.FindAllStringSubmatch(ad, -1); len(declared) > 0 {
		root := declared[0][1]
		for _, match := range declared {
			if match[1] != root || !validJavaRoot(match[1]) {
				return "", fmt.Errorf("AD 中的 Java 根包 %q 不合法或存在多个根包", match[1])
			}
		}
		return root, nil
	}
	if strings.TrimSpace(unit) == "" {
		return "", fmt.Errorf("缺少生成 Java 根包所需的稳定 PBC 标识")
	}
	slug := strings.Trim(javaSlug.ReplaceAllString(strings.ToLower(unit), "_"), "_")
	if len(slug) > 32 {
		slug = slug[:32]
	}
	digest := sha256.Sum256([]byte(unit))
	return fmt.Sprintf("com.i3.pbc.u%s_%x", slug, digest[:8]), nil
}

func validJavaRoot(root string) bool {
	keywords := strings.Fields("abstract assert boolean break byte case catch char class const continue default do double else enum exports extends final finally float for goto if implements import instanceof int interface long module native new null open opens package permits private protected provides public record requires return sealed short static strictfp super switch synchronized this throw throws to transient transitive true false try uses var void volatile when while with yield")
	for part := range strings.SplitSeq(root, ".") {
		if part == "" || part == "_" || slices.Contains(keywords, part) {
			return false
		}
		for i, r := range part {
			if !unicode.IsLetter(r) && r != '_' && r != '$' && (i == 0 || !unicode.IsDigit(r)) {
				return false
			}
		}
	}
	return true
}

func ValidateJavaListSources(src JavaListSources) error {
	for _, field := range []struct{ label, value string }{
		{"所选 Story", src.Story}, {"Story 标题", src.Title}, {"PRD", src.PRD},
		{"AD", src.AD}, {"AT 验收用例", src.AT}, {"HTML 原型", src.Prototype},
	} {
		if strings.TrimSpace(field.value) == "" {
			return fmt.Errorf("Java/Vue Story 生成缺少冻结的%s", field.label)
		}
	}
	if len(src.Accept) == 0 || slices.ContainsFunc(src.Accept, func(a string) bool { return strings.TrimSpace(a) == "" }) {
		return fmt.Errorf("Java/Vue Story 生成缺少所选 Story 的验收条件")
	}
	return nil
}

func ParseJavaListPlan(raw string) (JavaListPlan, error) {
	var plan JavaListPlan
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&plan); err != nil {
		return plan, fmt.Errorf("Java/Vue 清单规格无效：%w", err)
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return plan, fmt.Errorf("Java/Vue 清单规格必须只有一个 JSON 对象")
	}
	return plan, nil
}

func JavaListPlanFromAT(at, story string) (JavaListPlan, bool, error) {
	var result JavaListPlan
	found := false
	sections := strings.Split(at, JavaListFence+"\n")
	for _, section := range sections[1:] {
		raw, _, closed := strings.Cut(section, "\n```")
		if !closed {
			return result, false, fmt.Errorf("AT 清单规格代码块未闭合")
		}
		plan, err := ParseJavaListPlan(raw)
		if err != nil {
			return result, false, err
		}
		if plan.Story == story {
			if found {
				return result, false, fmt.Errorf("AT 中所选 Story 的清单规格重复")
			}
			result, found = plan, true
		}
	}
	return result, found, nil
}

// ValidateJavaListPlanEvidence checks that model-derived rules and assertions
// point back to the frozen material. A contract written directly in AT carries
// those rules and assertions as authored input.
func ValidateJavaListPlanEvidence(src JavaListSources, plan JavaListPlan) error {
	catalog, err := JavaListEvidenceForStory(src)
	if err != nil {
		return err
	}
	_, err = catalog.resolve(plan, false)
	return err
}

var javaListSQLTypes = map[string]string{"text": "VARCHAR(255)", "integer": "BIGINT", "decimal": "DECIMAL(30, 8)", "date": "DATE"}

func validateJavaListPlan(src JavaListSources, p JavaListPlan, auth javaListAuth) error {
	if p.Story != src.Story || !listRoute.MatchString(p.Route) || strings.HasPrefix(p.Route, "/api/i3-session") || p.Route == "/api/v1/meta" || !listName.MatchString(p.Table) || p.Table == "story_principal" || p.Table == "sys_schema_migration" {
		return fmt.Errorf("清单规格缺少所选 Story 的业务路由或合法表名")
	}
	if p.Route == auth.Login || p.Route == auth.Me {
		return fmt.Errorf("业务清单路径与冻结 AD 的会话接口重叠")
	}
	// AD 可覆盖整个产品。数据范围明确标出表时，不能借用同一个 AD 的其他业务表。
	var scoped bool
	for _, entry := range src.Data {
		table, _, qualified := strings.Cut(entry, ".")
		if table == p.Table {
			scoped = false
			break
		}
		if qualified && listName.MatchString(table) {
			scoped = true
		}
	}
	if scoped {
		return fmt.Errorf("清单表 %s 不在所选 Story 数据范围中", p.Table)
	}
	upstream := strings.Join([]string{src.PRD, src.AD, src.Backlog, strings.Join(src.Data, " "), strings.Join(src.Accept, " ")}, "\n")
	if !regexp.MustCompile(`(?:^|[^a-zA-Z0-9_/-])`+regexp.QuoteMeta(p.Route)+`(?:$|[^a-zA-Z0-9_/-])`).MatchString(upstream) ||
		!regexp.MustCompile(`\b`+regexp.QuoteMeta(p.Table)+`\b`).MatchString(upstream) {
		return fmt.Errorf("清单路由或表名无法在冻结的需求、架构和 Story 数据范围中核对")
	}
	visible := JavaPrototypeText(src.Prototype)
	if strings.TrimSpace(p.Title) == "" || !strings.Contains(visible, p.Title) || len(p.Columns) == 0 || len(p.Columns) > 40 {
		return fmt.Errorf("清单标题或表头无法与冻结的原型核对")
	}
	columns := map[string]string{}
	for _, col := range p.Columns {
		if !listName.MatchString(col.Name) || columns[col.Name] != "" || javaListSQLTypes[col.Type] == "" || (col.Label != "" && !strings.Contains(visible, col.Label)) {
			return fmt.Errorf("清单列 %q 缺少合法类型、唯一字段名或原型表头", col.Name)
		}
		columns[col.Name] = col.Type
	}
	if columns[p.Key] != "text" || !slices.ContainsFunc(p.Columns, func(c JavaListColumn) bool { return c.Label != "" }) || len(p.Roles) == 0 || len(p.Rows) == 0 || len(p.Rows) > 50 || len(p.Cases) > 100 {
		return fmt.Errorf("清单规格缺少文本主键、可见列、角色或可执行验收数据")
	}
	for role, rule := range p.Roles {
		if !listRole.MatchString(role) || (rule != "all" && rule != "deny" && columns[rule] != "text") {
			return fmt.Errorf("角色 %q 缺少合法的数据范围", role)
		}
	}
	for _, role := range slices.Sorted(maps.Keys(auth.Rules)) {
		if p.Roles[role] != auth.Rules[role] {
			return fmt.Errorf("角色 %q 的清单权限与所选 Story 的阶段验收范围不一致", role)
		}
	}
	if len(auth.Rules) != 0 && len(p.Roles) != len(auth.Rules) {
		return fmt.Errorf("清单方案引入了所选 Story 阶段验收未确认的角色")
	}
	ids := map[string]bool{}
	for _, row := range p.Rows {
		if id := row[p.Key]; id == "" || ids[id] || len(row) != len(columns) {
			return fmt.Errorf("验收数据必须有唯一主键并覆盖声明的所有列")
		} else {
			ids[id] = true
		}
		for name, value := range row {
			if columns[name] == "" || len([]rune(value)) > 255 {
				return fmt.Errorf("验收数据包含未声明的字段或超长值 %q", name)
			}
		}
	}
	return validateJavaListCases(src, p, ids, auth)
}

func JavaPrototypeText(prototype string) string {
	parts := []string{prototypeTag.ReplaceAllString(prototypeCode.ReplaceAllString(prototype, ""), " ")}
	// 部分交互原型在 JS 模板字符串中声明表头。只取字面标题与表头，既不执行脚本也不保留示例数据。
	for _, block := range prototypeScript.FindAllStringSubmatch(prototype, -1) {
		for _, label := range prototypeLabel.FindAllStringSubmatch(block[1], -1) {
			if !strings.Contains(label[1], "${") {
				parts = append(parts, label[1])
			}
		}
	}
	return strings.Join(strings.Fields(html.UnescapeString(strings.Join(parts, " "))), " ")
}

func validateJavaListCases(src JavaListSources, p JavaListPlan, ids map[string]bool, auth javaListAuth) error {
	covered := map[int]bool{}
	roles := map[string]bool{}
	var populated, empty, forbidden, unauthenticated bool
	for _, tc := range p.Cases {
		if tc.AC < 1 || tc.AC > len(src.Accept) || (tc.Role != "" && !listRole.MatchString(tc.Role)) ||
			(tc.Status != 200 && tc.Status != 403 && !(auth.Signed() && tc.Status == 401)) || (tc.Status == 200 && p.Roles[tc.Role] == "") ||
			tc.IDs == nil || (tc.Status != 200 && len(tc.IDs) != 0) ||
			(tc.EmptyTable && (tc.Status != 200 || len(tc.IDs) != 0)) ||
			(auth.Signed() && (tc.Role == "") != (tc.Status == 401)) {
			return fmt.Errorf("验收用例的条件序号、会话角色、HTTP 状态或预期主键缺失")
		}
		for i, id := range tc.IDs {
			if !ids[id] || (i > 0 && tc.IDs[i-1] >= id) {
				return fmt.Errorf("验收用例的预期主键必须来自合成数据并按顺序列出")
			}
		}
		covered[tc.AC], roles[tc.Role] = true, true
		populated = populated || tc.Status == 200 && len(tc.IDs) > 0
		empty = empty || tc.Status == 200 && len(tc.IDs) == 0
		forbidden = forbidden || tc.Status == 403
		unauthenticated = unauthenticated || tc.Status == 401
	}
	if len(covered) != len(src.Accept) || !populated || !empty || !forbidden {
		return fmt.Errorf("验收必须覆盖每条 Story 条件、正常清单、合法空清单和拒绝访问")
	}
	if auth.Signed() && !unauthenticated {
		return fmt.Errorf("签名会话的清单验收缺少匿名 401 用例")
	}
	for role := range p.Roles {
		if !roles[role] {
			return fmt.Errorf("验收缺少角色 %q 的业务断言", role)
		}
	}
	return nil
}

//go:embed java_story/*
var javaStoryTemplates embed.FS

type javaListTemplate struct {
	JavaListPlan
	Root, Module, SeedSQL, FixtureRows, PageJSON string
	Auth                                         javaListAuth
}

func renderJavaStory(name string, data any) (string, error) {
	source, err := javaStoryTemplates.ReadFile("java_story/" + name)
	if err != nil {
		return "", err
	}
	funcs := template.FuncMap{"java": javaStringLiteral, "sqlType": func(t string) string { return javaListSQLTypes[t] }}
	tmpl, err := template.New(name).Delims("[[", "]]").Funcs(funcs).Parse(string(source))
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return "", err
	}
	return buf.String(), nil
}

func javaListTemplateData(root string, p JavaListPlan, auth javaListAuth) javaListTemplate {
	columns := make([]string, 0, len(p.Columns))
	params := make([]string, 0, len(p.Columns))
	var visible []JavaListColumn
	for _, col := range p.Columns {
		columns = append(columns, col.Name)
		params = append(params, "?")
		if col.Label != "" {
			visible = append(visible, col)
		}
	}
	page, _ := json.Marshal(struct {
		Title   string           `json:"title"`
		Route   string           `json:"route"`
		Key     string           `json:"key"`
		Columns []JavaListColumn `json:"columns"`
	}{p.Title, p.Route, p.Key, visible})
	rows, _ := json.Marshal(p.Rows)
	seed := fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)", p.Table, strings.Join(columns, ", "), strings.Join(params, ", "))
	return javaListTemplate{p, root, "list_" + p.Table, seed, string(rows), string(page), auth}
}

const javaSourceDir = "backend/src/main/java/"
const javaResourceDir = "backend/src/main/resources/"
const javaMigrationDir = javaResourceDir + "db/migration/common/"
const javaStoryPageDir = "frontend/src/stories/"

const javaStoryReceiptDir = "docs/story-inputs/"
const V4Receipt = javaStoryReceiptDir + "i3-pbc-v4.json"

var javaMigrationName = regexp.MustCompile(`^V([0-9]{1,8})__([a-z0-9_]+)\.sql$`)

type javaStoryReceipt struct {
	Story       string            `json:"story"`
	Versions    map[string]string `json:"versions"`
	InputSHA256 string            `json:"inputSha256"`
	Cases       []string          `json:"cases"`
	Files       map[string]string `json:"files"`
	Retained    []string          `json:"retained,omitempty"`
	PhaseRules  map[string]string `json:"phaseRules,omitempty"`
}

func javaSHA256(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }

func readJavaStoryReceipt(body string) javaStoryReceipt {
	var receipt javaStoryReceipt
	_ = json.Unmarshal([]byte(body), &receipt)
	return receipt
}

func JavaStoryPrepared(files map[string]string, story string, versions map[string]string) bool {
	for name, body := range files {
		if !strings.HasPrefix(name, javaStoryReceiptDir) {
			continue
		}
		receipt := readJavaStoryReceipt(body)
		if receipt.Story != story {
			continue
		}
		match := true
		for _, key := range []string{"prd", "ad", "proto", "at", "backlog", "protoDigest", "storyInput"} {
			match = match && receipt.Versions[key] == versions[key]
		}
		if match {
			return true
		}
	}
	return false
}

func HasJavaStoryFiles(files map[string]string) bool {
	for file := range files {
		if strings.HasPrefix(file, javaStoryReceiptDir) {
			return true
		}
	}
	return false
}

func ownedJavaStoryFile(files map[string]string, path, content string) bool {
	for name, body := range files {
		if strings.HasPrefix(name, javaStoryReceiptDir) && readJavaStoryReceipt(body).Files[path] == javaSHA256(content) {
			return true
		}
	}
	return false
}

// JavaStoryTests returns the business cases recorded for a generated source tree.
// The build runner still obtains their outcomes from Surefire.
func JavaStoryTests(files map[string]string) ([]string, error) {
	var cases []string
	for name, body := range files {
		if !strings.HasPrefix(name, javaStoryReceiptDir) {
			continue
		}
		receipt := readJavaStoryReceipt(body)
		if len(receipt.Files) < 6 || len(receipt.Cases) == 0 {
			return nil, fmt.Errorf("Java/Vue Story 生成证据 %s 缺少业务文件或用例", name)
		}
		for path, digest := range receipt.Files {
			if javaSHA256(files[path]) != digest {
				return nil, fmt.Errorf("Java/Vue Story 生成证据与 %s 不匹配", path)
			}
		}
		cases = append(cases, receipt.Cases...)
	}
	return slices.Sorted(slices.Values(cases)), nil
}

func recordJavaStory(files map[string]string, root, path, page string, src JavaListSources, plan JavaListPlan, auth javaListAuth, retained []string) error {
	encoded, err := json.Marshal(src)
	if err != nil {
		return err
	}
	receipt := javaStoryReceipt{Story: src.Story, Versions: src.Versions, InputSHA256: javaSHA256(string(encoded)), Retained: retained, PhaseRules: auth.Rules,
		Files: map[string]string{page: javaSHA256(files[page])}}
	for _, file := range []string{"frontend/src/App.vue", "frontend/src/i3-story/App.vue", javaSourceDir + strings.ReplaceAll(root, ".", "/") + "/common/SessionController.java"} {
		if value := files[file]; value != "" {
			receipt.Files[file] = javaSHA256(value)
		}
	}
	for name, content := range files {
		if strings.Contains(name, "/"+path) || strings.HasSuffix(name, "__list_"+plan.Table+".sql") {
			receipt.Files[name] = javaSHA256(content)
		}
	}
	class := strings.ReplaceAll(strings.TrimSuffix(path, "/"), "/", ".") + ".StoryListTest"
	for i := range plan.Cases {
		receipt.Cases = append(receipt.Cases, fmt.Sprintf("%s.storyCase%d", class, i))
	}
	if auth.Signed() {
		receipt.Cases = append(receipt.Cases, class+".signedIdentityAndExpiration")
	}
	name := javaStoryReceiptDir + plan.Table + ".json"
	if previous, ok := files[name]; ok && readJavaStoryReceipt(previous).Story != src.Story {
		return fmt.Errorf("表 %q 已由其他 Story 交付，需要确认增量方案", plan.Table)
	}
	body, err := json.MarshalIndent(receipt, "", "  ")
	if err != nil {
		return err
	}
	files[name] = string(body) + "\n"
	return nil
}

func javaNextMigration(files map[string]string, name string) (string, error) {
	latest := 0
	for file := range files {
		if !strings.HasPrefix(file, javaMigrationDir) {
			continue
		}
		match := javaMigrationName.FindStringSubmatch(strings.TrimPrefix(file, javaMigrationDir))
		if len(match) == 0 {
			return "", fmt.Errorf("无法安全追加迁移：无法识别 %s", file)
		}
		if match[2] == name {
			return file, nil
		}
		var number int
		_, _ = fmt.Sscan(match[1], &number)
		latest = max(latest, number)
	}
	return fmt.Sprintf("%sV%03d__%s.sql", javaMigrationDir, latest+1, name), nil
}

const javaBaseRoot = "com.gzw.supervision"

// JavaNeutralFiles is the reusable engineering structure. Business content comes
// from JavaStoryFiles or the user's own source tree.
func JavaNeutralFiles(unit, ad string) (map[string]string, error) {
	root, err := JavaRootPackage(unit, ad)
	if err != nil {
		return nil, err
	}
	files, err := javaNeutralFiles(root)
	if err != nil {
		return nil, err
	}
	test, err := renderJavaStory("ScaffoldHealthTest.java", struct{ Root string }{root})
	if err != nil {
		return nil, err
	}
	files["backend/src/test/java/"+strings.ReplaceAll(root, ".", "/")+"/ScaffoldHealthTest.java"] = test
	return files, nil
}

func javaNeutralFiles(root string) (map[string]string, error) {
	path := javaSourceDir + strings.ReplaceAll(root, ".", "/") + "/"
	replace := strings.NewReplacer(javaBaseRoot, root, "SupervisionApplication", "Application", "supervision-service", "story-service", "supervision-frontend", "story-frontend")
	files := map[string]string{
		"backend/pom.xml": replace.Replace(strings.NewReplacer("<groupId>com.gzw</groupId>", "<groupId>com.i3.pbc</groupId>",
			"<java.version>21</java.version>", "<java.version>21</java.version>\n    <start-class>"+root+".Application</start-class>").Replace(javaVuePOM)),
		path + "Application.java":                  replace.Replace(javaVueApplication),
		path + "common/DecimalJsonConfig.java":     replace.Replace(strings.Replace(javaVueDecimalConfig, "按 AD 1.0.3 ADR-01 将", "将", 1)),
		path + "common/SchemaMigrationRunner.java": replace.Replace(javaBusinessMigrationRunner()),
		"frontend/package.json":                    replace.Replace(javaVuePackageJSON),
		"frontend/vite.config.js":                  javaVueViteConfig,
	}
	for name, target := range map[string]string{
		"application.yml": javaResourceDir + "application.yml", "SessionController.java": path + "common/SessionController.java",
		"HealthController.java": path + "HealthController.java", "principal.sql": javaMigrationDir + "V001__principal.sql",
		"index.html": "frontend/index.html", "main.ts": "frontend/src/main.ts", "App.vue": "frontend/src/App.vue", "README.md": "README.md",
	} {
		value, err := renderJavaStory(name, struct{ Root string }{root})
		if err != nil {
			return nil, err
		}
		files[target] = value
	}
	return files, nil
}

func javaStoryBase(root string, base map[string]string, auth javaListAuth) (map[string]string, []string, error) {
	neutral, err := javaNeutralFiles(root)
	if err != nil || len(base) == 0 {
		return neutral, nil, err
	}
	app := javaSourceDir + strings.ReplaceAll(root, ".", "/") + "/Application.java"
	if !strings.Contains(base[app], "package "+root+";") {
		return nil, nil, fmt.Errorf("现有工程没有可核对的 Java 根包 %s，请保留原代码并选择兼容的增量方案", root)
	}
	files := cloneJavaFiles(base)
	standalone := files["frontend/stories/index.html"] != ""
	if standalone {
		for path, source := range javaStoryEntry(neutral) {
			if files[path] != source && !(auth.Signed() && strings.HasSuffix(path, "/App.vue") && ownedJavaStoryFile(files, path, files[path])) {
				return nil, nil, fmt.Errorf("保留已修改的清单附加入口 %s", path)
			}
		}
	}
	for path, source := range neutral {
		if path == javaMigrationDir+"V001__principal.sql" {
			principal, err := javaNextMigration(files, "principal")
			if err != nil || files[principal] == "" {
				return nil, nil, fmt.Errorf("现有工程缺少清单所需的会话账号迁移")
			}
			continue
		}
		if _, exists := files[path]; !exists {
			return nil, nil, fmt.Errorf("现有工程缺少清单所需的共用文件 %s", path)
		}
		if !standalone && (path == "frontend/src/App.vue" || path == "frontend/src/main.ts" || path == "frontend/index.html") && files[path] != source &&
			!(auth.Signed() && path == "frontend/src/App.vue" && ownedJavaStoryFile(files, path, files[path])) {
			return nil, nil, fmt.Errorf("保留手写前端入口 %s，请确认清单的增量接入位置", path)
		}
	}
	return files, nil, nil
}

func javaBusinessMigrationRunner() string {
	source := JavaVueSchemaMigrationRunner()
	before, rest, _ := strings.Cut(source, "  private void seedDefaultEnterpriseAndUsersIfNeeded() {")
	_, after, _ := strings.Cut(rest, "  private static boolean isAlterAddColumnStatement(")
	source = before + "  private static boolean isAlterAddColumnStatement(" + after
	return strings.NewReplacer(
		" * 4) 种子数据受独立哨兵 SEED_V001 保护，仅在哨兵不存在且业务表为空时初始化一次，绝不覆盖真实业务数据。\n", "",
		"  private static final String SEED_SENTINEL_VERSION = \"SEED_V001\";\n", "",
		"\n    seedDefaultEnterpriseAndUsersIfNeeded();\n", "",
	).Replace(source)
}

type JavaStoryBase struct {
	Files          map[string]string
	LegacyOrigin   map[string]string
	LegacyDeployed bool
}

func JavaStoryFiles(unit string, src JavaListSources, plan JavaListPlan, base JavaStoryBase) (map[string]string, []string, error) {
	if err := ValidateJavaListSources(src); err != nil {
		return nil, nil, err
	}
	auth, err := javaAuthForStory(src)
	if err != nil {
		return nil, nil, err
	}
	if err := validateJavaListPlan(src, plan, auth); err != nil {
		return nil, nil, err
	}
	root, err := JavaRootPackage(unit, src.AD)
	if err != nil {
		return nil, nil, err
	}
	var files map[string]string
	var preserved []string
	if IsLegacyJavaTemplate(base.LegacyOrigin) && base.Files[javaSourceDir+"com/gzw/supervision/SupervisionApplication.java"] != "" {
		files, preserved, root, err = migrateJavaStoryTemplate(root, base, auth)
	} else {
		files, preserved, err = javaStoryBase(root, base.Files, auth)
	}
	if err != nil {
		return nil, preserved, err
	}
	if auth.Signed() {
		if err := configureJavaListAuth(files, root, src.Story, auth); err != nil {
			return nil, preserved, err
		}
	}
	data := javaListTemplateData(root, plan, auth)
	path := strings.ReplaceAll(root, ".", "/") + "/" + data.Module + "/"
	for _, filename := range []string{"ListController.java", "ListService.java", "ListRepository.java", "StoryListTest.java", "list.sql"} {
		target := javaSourceDir + path + filename
		switch filename {
		case "StoryListTest.java":
			target = "backend/src/test/java/" + path + filename
		case "list.sql":
			target, err = javaNextMigration(files, "list_"+plan.Table)
			if err != nil {
				return nil, preserved, err
			}
		}
		content, err := renderJavaStory(filename, data)
		if err != nil {
			return nil, preserved, err
		}
		if previous, exists := files[target]; exists && previous != content && (filename == "list.sql" || !ownedJavaStoryFile(files, target, previous)) {
			return nil, preserved, fmt.Errorf("清单生成与现有文件 %s 冲突，请保留历史迁移并使用人工增量修改", target)
		}
		files[target] = content
	}
	page := javaStoryPageDir + plan.Table + ".json"
	if previous, exists := files[page]; exists && previous != data.PageJSON && !ownedJavaStoryFile(files, page, previous) {
		return nil, preserved, fmt.Errorf("保留已修改的清单页面 %s，请先处理冲突", page)
	}
	for file, content := range files {
		if file != page && strings.HasPrefix(file, javaStoryPageDir) && strings.Contains(content, `"route":"`+plan.Route+`"`) {
			return nil, preserved, fmt.Errorf("清单路由 %q 已被另一个业务模块占用", plan.Route)
		}
	}
	files[page] = data.PageJSON
	if err := recordJavaStory(files, root, path, page, src, plan, auth, preserved); err != nil {
		return nil, preserved, err
	}
	return files, preserved, nil
}

func cloneJavaFiles(files map[string]string) map[string]string {
	result := map[string]string{}
	maps.Copy(result, files)
	return result
}

// 只允许同一 Story 的无手改 V4 工程随契约再生成。按原始摘要核对，而非按文件名猜测归属。
func ValidateV4Base(files map[string]string, story string) error {
	receipt := readJavaStoryReceipt(files[V4Receipt])
	if receipt.Story != story || len(receipt.Files)+1 != len(files) || len(receipt.Cases) == 0 {
		return fmt.Errorf("V4 初始化不能覆盖存量代码，请按工程 Skill 增量合并并保留迁移历史")
	}
	_, err := JavaStoryTests(files)
	return err
}

// V4 的实际验收方法名由 generate.py 按输入顺序生成。完整工程摘要同时保护迁移、原型和测试。
func RecordV4Story(files map[string]string, src JavaListSources, entity string, count int) error {
	input, err := json.Marshal(src)
	if err != nil {
		return err
	}
	receipt := javaStoryReceipt{Story: src.Story, Versions: src.Versions, InputSHA256: javaSHA256(string(input)), Files: map[string]string{}}
	for i := 1; i <= count; i++ {
		receipt.Cases = append(receipt.Cases, fmt.Sprintf("pbc.%sTest.acceptance%d", entity, i))
	}
	for name, body := range files {
		receipt.Files[name] = javaSHA256(body)
	}
	b, err := json.MarshalIndent(receipt, "", "  ")
	if err != nil {
		return err
	}
	files[V4Receipt] = string(b) + "\n"
	return nil
}

// V4Receipt 路径也是旧工作台识别 PBC 工程的入口。保留此前快照，活动回执覆盖整棵新树和累计用例。
func RecordPBCIncrement(files map[string]string, src JavaListSources, test string) error {
	old := readJavaStoryReceipt(files[V4Receipt])
	encoded, err := json.Marshal(src)
	if err != nil {
		return err
	}
	history := "docs/story-history/" + javaSHA256(files[V4Receipt]) + ".json"
	if _, ok := files[history]; ok {
		return fmt.Errorf("历史回执重复")
	}
	files[history] = files[V4Receipt]
	cases := old.Cases
	if !slices.Contains(cases, test) {
		cases = append(cases, test)
	}
	current := javaStoryReceipt{Story: src.Story, Versions: src.Versions, InputSHA256: javaSHA256(string(encoded)), Cases: cases, Files: map[string]string{}}
	for k, v := range files {
		if k != V4Receipt {
			current.Files[k] = javaSHA256(v)
		}
	}
	b, err := json.MarshalIndent(current, "", "  ")
	if err != nil {
		return err
	}
	files[V4Receipt] = string(b) + "\n"
	return nil
}

// 允许已有业务扩展，禁止把漂移的工具链、迁移或验收用例重新签成可信基线。
func ValidatePBCIncrement(files map[string]string) error {
	receipt := readJavaStoryReceipt(files[V4Receipt])
	if len(receipt.Cases) == 0 || len(receipt.Files) < 6 || receipt.Files["pbc.json"] == "" {
		return fmt.Errorf("需要已登记的 PBC 基线")
	}
	for path, digest := range receipt.Files {
		body, ok := files[path]
		if !ok {
			return fmt.Errorf("缺少基线文件 %s", path)
		}
		if javaSHA256(body) != digest && !strings.HasPrefix(path, "backend/src/main/java/pbc/modules/") && !strings.HasPrefix(path, "frontend/src/modules/") {
			return fmt.Errorf("基线文件 %s 已变更，请先核对", path)
		}
	}
	for path := range files {
		if path != V4Receipt && receipt.Files[path] == "" && !strings.HasPrefix(path, "backend/src/main/java/pbc/modules/") && !strings.HasPrefix(path, "frontend/src/modules/") {
			return fmt.Errorf("存在未登记的文件 %s，请先核对基线", path)
		}
	}
	return nil
}
