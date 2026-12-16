package codegen

import (
	"fmt"
	"html"
	"regexp"
	"slices"
	"strings"
)

type JavaListPresentation struct {
	Title   string
	Headers []string
	Fields  []string
	Schema  *javaListDeclaredSchema
}

type javaListDeclaredSchema struct {
	Story, Route, Table, Key string
	Columns                  []JavaListColumn
}

var (
	javaListHTMLTitle  = regexp.MustCompile(`(?is)<h1\b[^>]*>([^<]{1,180})</h1\s*>`)
	javaListHTMLHeader = regexp.MustCompile(`(?is)<th\b[^>]*>([^<]{1,180})</th\s*>`)
	javaListFieldLabel = regexp.MustCompile(`\b([a-z][a-z0-9_]*)\s*=\s*([^\s、，。；;（(]+)`)
	javaListADRead     = regexp.MustCompile(`\bGET\s+` + "`?" + `(/api/[a-z0-9/-]+)`)
	javaListTextKey    = regexp.MustCompile(`\b([a-z][a-z0-9_]*)\s*=\s*[^\s、，。；;（(]+[（(]文本主键[）)]`)
)

func JavaListPresentationFor(src JavaListSources, evidence JavaListEvidence) JavaListPresentation {
	var p JavaListPresentation
	visible := prototypeCode.ReplaceAllString(src.Prototype, "")
	if headings := javaListHTMLTitle.FindAllStringSubmatch(visible, -1); len(headings) == 1 {
		p.Title = strings.TrimSpace(html.UnescapeString(headings[0][1]))
	}
	for _, match := range javaListHTMLHeader.FindAllStringSubmatch(visible, -1) {
		p.Headers = append(p.Headers, strings.TrimSpace(html.UnescapeString(match[1])))
	}
	if len(p.Headers) == 0 {
		return p
	}
	fields := map[string]string{}
	seen := map[string]string{}
	for _, entry := range javaListFieldLabel.FindAllStringSubmatch(src.AD, -1) {
		field, label := entry[1], entry[2]
		if !slices.Contains(p.Headers, label) || !slices.ContainsFunc(src.Data, func(declared string) bool {
			return declared == field || strings.HasSuffix(declared, "."+field)
		}) {
			continue
		}
		if fields[label] != "" && fields[label] != field || seen[field] != "" && seen[field] != label {
			return p
		}
		fields[label], seen[field] = field, label
	}
	if len(fields) != len(p.Headers) {
		return p
	}
	for _, label := range p.Headers {
		p.Fields = append(p.Fields, fields[label])
	}
	p.Schema = javaListDeclaredTextSchema(src, p, evidence)
	return p
}

// 仅在 AD 显式声明了唯一查询、文本主键和文本字段时，冻结材料可以直接确定表结构。
func javaListDeclaredTextSchema(src JavaListSources, p JavaListPresentation, evidence JavaListEvidence) *javaListDeclaredSchema {
	if len(p.Fields) == 0 || len(src.Data) == 0 {
		return nil
	}
	table, _, ok := strings.Cut(src.Data[0], ".")
	if !ok || !listName.MatchString(table) || !strings.Contains(src.AD, table+" 所有字段均为文本。") {
		return nil
	}
	if slices.ContainsFunc(src.Data, func(s string) bool { return !strings.HasPrefix(s, table+".") }) {
		return nil
	}
	schema := &javaListDeclaredSchema{Story: src.Story, Table: table}
	for line := range strings.SplitSeq(src.AD, "\n") {
		if !slices.Contains(javaListWords.FindAllString(line, -1), table) {
			continue
		}
		for _, route := range javaListADRead.FindAllStringSubmatch(line, -1) {
			if schema.Route != "" && schema.Route != route[1] {
				return nil
			}
			schema.Route = route[1]
		}
		for _, key := range javaListTextKey.FindAllStringSubmatch(line, -1) {
			if schema.Key != "" && schema.Key != key[1] {
				return nil
			}
			schema.Key = key[1]
		}
	}
	if p.Title == "" || !listRoute.MatchString(schema.Route) || !slices.Contains(p.Fields, schema.Key) {
		return nil
	}
	for i, field := range p.Fields {
		schema.Columns = append(schema.Columns, JavaListColumn{Name: field, Label: p.Headers[i], Type: "text"})
	}
	for _, role := range evidence.Roles {
		field := role.Rule
		if field != "all" && field != "deny" && !slices.ContainsFunc(schema.Columns, func(col JavaListColumn) bool { return col.Name == field }) {
			if !slices.Contains(src.Data, table+"."+field) {
				return nil
			}
			schema.Columns = append(schema.Columns, JavaListColumn{Name: field, Type: "text"})
		}
	}
	if len(schema.Columns) != len(src.Data) {
		return nil
	}
	return schema
}

func (p JavaListPresentation) ResolveModelPlan(plan JavaListPlan) (JavaListPlan, error) {
	if p.Title != "" {
		if plan.Title != "" && plan.Title != p.Title {
			return plan, fmt.Errorf("清单标题与冻结原型不一致")
		}
		plan.Title = p.Title
	}
	if schema := p.Schema; schema != nil {
		if plan.Story != "" && plan.Story != schema.Story || plan.Route != "" && plan.Route != schema.Route ||
			plan.Table != "" && plan.Table != schema.Table || plan.Key != "" && plan.Key != schema.Key ||
			plan.Columns != nil && !slices.Equal(plan.Columns, schema.Columns) {
			return plan, fmt.Errorf("清单规格与冻结 AD 的查询或字段声明不一致")
		}
		plan.Story, plan.Route, plan.Table, plan.Key = schema.Story, schema.Route, schema.Table, schema.Key
		plan.Columns = slices.Clone(schema.Columns)
		return plan, nil
	}
	if len(p.Fields) == 0 {
		return plan, nil
	}
	columns := make([]JavaListColumn, 0, len(plan.Columns))
	for i, field := range p.Fields {
		at := slices.IndexFunc(plan.Columns, func(col JavaListColumn) bool { return col.Name == field })
		if at < 0 {
			return plan, fmt.Errorf("清单规格缺少冻结原型字段 %q", field)
		}
		col := plan.Columns[at]
		if col.Label != "" && col.Label != p.Headers[i] {
			return plan, fmt.Errorf("清单列 %q 的表头与冻结原型不一致", col.Name)
		}
		col.Label = p.Headers[i]
		columns = append(columns, col)
	}
	for _, col := range plan.Columns {
		if !slices.Contains(p.Fields, col.Name) {
			if col.Label != "" {
				return plan, fmt.Errorf("清单列 %q 不应新增可见表头", col.Name)
			}
			columns = append(columns, col)
		}
	}
	if len(columns) != len(plan.Columns) {
		return plan, fmt.Errorf("清单列名称重复")
	}
	plan.Columns = columns
	return plan, nil
}
