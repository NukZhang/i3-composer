package codegen

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// 普通材料若足以确定结构和断言，就不让模型重抄字段、权限或主键。
// 语义不完整时交给原有规划器，并继续按原文核验，不能回退到业务样例。
func JavaListFromDocuments(src JavaListSources) (JavaListPlan, bool, error) {
	evidence, err := JavaListEvidenceForStory(src)
	if err != nil {
		return JavaListPlan{}, false, err
	}
	view := JavaListPresentationFor(src, evidence)
	if view.Schema != nil && evidence.FrozenCases {
		plan, err := evidence.ResolveModelPlan(JavaListPlan{})
		if err != nil {
			return plan, false, err
		}
		plan, err = view.ResolveModelPlan(plan)
		if err != nil {
			return plan, false, err
		}
		if fillListFixtures(&plan) {
			return plan, true, ValidateJavaListPlanEvidence(src, plan)
		}
	}
	return signedCollectionPlan(src, evidence)
}

// 预期集合完全来自 AT。只构造能满足所有已知作用域的隔离测试行，冲突时拒绝猜测。
func fillListFixtures(p *JavaListPlan) bool {
	rows := map[string]map[string]string{}
	for _, tc := range p.Cases {
		for _, id := range tc.IDs {
			if rows[id] == nil {
				rows[id] = map[string]string{p.Key: id}
			}
			field := p.Roles[tc.Role]
			if field != "all" {
				if tc.Scope == "" || rows[id][field] != "" && rows[id][field] != tc.Scope {
					return false
				}
				rows[id][field] = tc.Scope
			}
		}
	}
	for _, id := range slices.Sorted(maps.Keys(rows)) {
		for _, col := range p.Columns {
			if _, ok := rows[id][col.Name]; !ok {
				rows[id][col.Name] = col.Name + "-" + id
			}
		}
		p.Rows = append(p.Rows, rows[id])
	}
	return true
}

var (
	listTitleElement = regexp.MustCompile(`(?i)<(?:div|h[1-3])\b[^>]*class=["'][^"']*\bpage-title\b[^"']*["'][^>]*>\s*([^<]+)<`)
	listTableElement = regexp.MustCompile(`(?is)<table\b[^>]*>(.*?)</table\s*>`)
	listDataCell     = regexp.MustCompile(`(?is)<td\b[^>]*>(.*?)</td\s*>`)
	listProperty     = regexp.MustCompile(`\$\{(?:[a-zA-Z]+\()?\w+\.([a-zA-Z_][a-zA-Z_0-9]*)\)?\}`)
	listMinimum      = regexp.MustCompile(`(?:≥|不少于|至少)\s*([0-9]{1,2})\s*条`)
)

// 有的原型同时有静态帮助表格和脚本内的业务表格。只读字面列绑定，绝不运行脚本或读取数组。
func boundListColumns(src JavaListSources, table string) ([]JavaListColumn, string) {
	var result []JavaListColumn
	key := ""
	for _, m := range listTableElement.FindAllStringSubmatch(src.Prototype, -1) {
		headers := javaListHTMLHeader.FindAllStringSubmatch(m[1], -1)
		cells := listDataCell.FindAllStringSubmatch(m[1], -1)
		if len(headers) == 0 || len(headers) != len(cells) {
			continue
		}
		if result != nil {
			return nil, ""
		}
		seen := map[string]bool{}
		for i, cell := range cells {
			refs := listProperty.FindAllStringSubmatch(cell[1], -1)
			if len(refs) != 1 {
				return nil, ""
			}
			prop := strings.ToLower(refs[0][1])
			field := ""
			for _, entry := range src.Data {
				name := strings.TrimPrefix(entry, table+".")
				if !strings.HasPrefix(entry, table+".") || !listName.MatchString(name) {
					return nil, ""
				}
				if prop == name || strings.ReplaceAll(name, "_", "") == prop || strings.HasSuffix(name, "_"+prop) || strings.TrimSuffix(name, "_at") == prop || prop == "dept" && name == "department" {
					if field != "" {
						return nil, ""
					}
					field = name
				}
			}
			if field == "" || seen[field] {
				return nil, ""
			}
			seen[field] = true
			if prop == "id" || strings.HasSuffix(field, "_id") && i == 0 {
				key = field
			}
			result = append(result, JavaListColumn{Name: field, Label: strings.TrimSpace(headers[i][1]), Type: "text"})
		}
		for _, entry := range src.Data {
			name := strings.TrimPrefix(entry, table+".")
			if !seen[name] {
				result = append(result, JavaListColumn{Name: name, Type: "text"})
			}
		}
	}
	return result, key
}

// 阶段 AT 以“全量且与数据库一致”定义集合时，测试使用独立合成主键。
// 不按 PBC 名称或 Story 编号分支。仅处理明确签名、全量/拒绝且没有逐条主键断言的查询。
func signedCollectionPlan(src JavaListSources, e JavaListEvidence) (JavaListPlan, bool, error) {
	var p JavaListPlan
	auth, err := javaAuthForStory(src)
	if err != nil || !auth.Signed() || len(auth.Rules) == 0 || len(src.Data) == 0 {
		return p, false, err
	}
	backlog, aliases := javaListBacklogScope(src)
	for _, ref := range e.Cases {
		if len(ref.Case.IDs) > 0 {
			return p, false, nil
		}
	}
	p.Story = src.Story
	p.Table, _, _ = strings.Cut(src.Data[0], ".")
	for _, m := range listTitleElement.FindAllStringSubmatch(prototypeCode.ReplaceAllString(src.Prototype, ""), -1) {
		title := strings.TrimSpace(m[1])
		if javaListHas(title, "清单", "列表") && strings.Contains(backlog, title) {
			if p.Title != "" && p.Title != title {
				return p, false, nil
			}
			p.Title = title
		}
	}
	if p.Title == "" {
		return p, false, nil
	}
	for _, m := range javaListADRead.FindAllStringSubmatch(src.AD, -1) {
		if !strings.HasSuffix(m[1], "/") && regexp.MustCompile(regexp.QuoteMeta(m[1])+`(?:$|[^a-zA-Z0-9_/-])`).MatchString(backlog) && m[1] != auth.Me {
			if p.Route != "" && p.Route != m[1] {
				return p, false, nil
			}
			p.Route = m[1]
		}
	}
	if p.Route == "" {
		return p, false, nil
	}
	p.Columns, p.Key = boundListColumns(src, p.Table)
	if p.Key == "" {
		return p, false, nil
	}
	for _, c := range p.Columns {
		if c.Label != "" && !strings.Contains(backlog, c.Label) {
			return p, false, nil
		}
	}
	grants := map[string]string{}
	known := javaListDeclaredRoles(src.PRD)
	var anonymous, empty string
	count := 1
	for _, line := range storyATLines(src.AT, aliases) {
		if !strings.HasPrefix(strings.TrimSpace(line), "|") {
			continue
		}
		cells := javaListCells(line)
		expected := cells[len(cells)-1]
		if javaListHas(expected, "匿名", "未登录") && strings.Contains(expected, "401") {
			anonymous = line
		}
		if javaListHas(expected, "空集合", "空列表", "空清单") && javaListHas(line, "零行", "空库", "无记录") {
			empty = line
		}
		if !javaListHas(expected, "看到全部", "返回全部", "展示全部", "显示全部", "返回全量") || !javaListHas(line, "清单", "列表") || javaListHas(expected, "不得", "不能", "禁止", "不可", "本人", "本部门", "仅限", "所属", "本组", "本区域", "本团队", "本单位", "自己的") {
			continue
		}
		if javaListIDQuote.MatchString(expected) {
			return p, false, nil
		}
		for _, role := range javaListRolesIn(line, known) {
			grants[role] = line
		}
		if m := listMinimum.FindStringSubmatch(line); m != nil {
			var n int
			fmt.Sscan(m[1], &n)
			count = max(count, n)
		}
	}
	if anonymous == "" || len(grants) == 0 || count > 50 {
		return p, false, nil
	}
	p.Roles = maps.Clone(auth.Rules)
	p.RoleEvidence = maps.Clone(auth.Evidence)
	ids := make([]string, count)
	for i := range ids {
		ids[i] = fmt.Sprintf("F%03d", i+1)
	}
	positive := ""
	for _, role := range slices.Sorted(maps.Keys(p.Roles)) {
		tc := JavaListCase{Role: role, Status: 403, IDs: []string{}, Evidence: p.RoleEvidence[role]}
		switch p.Roles[role] {
		case "all":
			if grants[role] == "" {
				return p, false, nil
			}
			positive = role
			tc.Status, tc.IDs, tc.Evidence = 200, ids, grants[role]
		case "deny":
			if grants[role] != "" {
				return p, false, fmt.Errorf("阶段 AT 同时允许和拒绝角色 %s 读取清单", role)
			}
		default:
			return p, false, nil
		}
		p.Cases = append(p.Cases, tc)
	}
	if positive == "" {
		return p, false, nil
	}
	// 同一查询在空表上也必须正常返回。额外回归不代表后续独立空态故事已验收。
	p.Cases = append(p.Cases, JavaListCase{Role: positive, Status: 200, EmptyTable: true, IDs: []string{}, Evidence: empty},
		JavaListCase{Status: 401, IDs: []string{}, Evidence: anonymous})
	if !bindCollectionCases(&p, src.Accept, known) {
		return p, false, nil
	}
	if !fillListFixtures(&p) {
		return p, false, nil
	}
	return p, true, nil
}

// 阶段材料可能在章节标题标注 Story，表格行内省略编号。
func storyATLines(at string, aliases []string) []string {
	var lines []string
	active := true
	for raw := range strings.SplitSeq(at, "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "#") && javaListStoryRef.MatchString(line) {
			active = !javaListOtherStory(line, aliases)
		}
		if active && !javaListOtherStory(line, aliases) {
			lines = append(lines, line)
		}
	}
	return lines
}

// 准入时可把一条验收口径拆成多条。每个用例只绑定能用它实际核对的条件。
// 例如两个获授权角色都断言整行内容，可分别覆盖全量和字段条件。
func bindCollectionCases(p *JavaListPlan, accept []string, known map[string]bool) bool {
	if len(accept) == 0 {
		return false
	}
	for i, ac := range accept {
		if javaListHas(ac, "新建", "新增", "修改", "删除", "保存", "分页", "导出", "筛选", "排序", "提交评审") {
			return false
		}
		roles := javaListRolesIn(ac, known)
		status := 200
		empty := javaListHas(ac, "空集合", "空列表", "空清单", "零行")
		switch {
		case len(accept) == 1:
			if !javaListHas(ac, "列表", "清单") || !javaListHas(ac, "全部", "所有", "全量") {
				return false
			}
			for n := range p.Cases {
				p.Cases[n].AC = 1
			}
			return true
		case strings.Contains(ac, "401") && javaListHas(ac, "匿名", "过期", "未登录"):
			status = 401
		case strings.Contains(ac, "403") && javaListHas(ac, "拒绝", "无权", "禁止"):
			status = 403
		case empty:
		case javaListHas(ac, "全部", "所有", "全量") && strings.Contains(ac, p.Route):
		default:
			rest := ac
			for _, col := range p.Columns {
				if col.Label != "" {
					var ok bool
					_, rest, ok = strings.Cut(rest, col.Label)
					if !ok {
						return false
					}
				}
			}
		}
		matched := false
		for j, c := range p.Cases {
			if c.AC != 0 || c.Status != status || c.EmptyTable != empty || len(roles) > 0 && !slices.Contains(roles, c.Role) {
				continue
			}
			p.Cases[j].AC = i + 1
			matched = true
			break
		}
		if !matched {
			return false
		}
	}
	return !slices.ContainsFunc(p.Cases, func(c JavaListCase) bool { return c.AC == 0 })
}
