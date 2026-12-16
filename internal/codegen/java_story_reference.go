package codegen

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
)

const javaListMinEvidence = 8

type javaListRoleReference struct {
	Ref, Role, Rule, Quote string
}

type javaListCaseReference struct {
	Ref, Quote string
	Case       JavaListCase
	ScopeKnown bool
}

type JavaListEvidence struct {
	Roles       []javaListRoleReference
	Cases       []javaListCaseReference
	FrozenCases bool
}

var (
	javaListWords    = regexp.MustCompile(`\b[A-Za-z][A-Za-z0-9_-]*\b`)
	javaListStoryRef = regexp.MustCompile(`(?i)\b(?:US|ST)-[a-z0-9]+(?:[-_][a-z0-9]+)*\b`)
	javaListAlias    = regexp.MustCompile(`\[\s*((?i:US|ST)-[A-Za-z0-9_-]+)\s*\]`)
	javaListRoleID   = regexp.MustCompile(`(?i)^(?:R|ROLE)-[0-9]+$`)
	javaListScope    = regexp.MustCompile(`\b[a-z][a-z0-9]*_[a-z0-9_]+\b`)
	javaListStatus   = regexp.MustCompile(`\b(?:200|401|403)\b`)
	javaListAC       = regexp.MustCompile(`(?i)\bAC-([0-9]+)\b`)
	javaListIDQuote  = regexp.MustCompile("\\x60([A-Za-z0-9][A-Za-z0-9_.-]*)\\x60")
)

func javaListHas(text string, terms ...string) bool {
	return slices.ContainsFunc(terms, func(term string) bool { return strings.Contains(text, term) })
}

// 需求侧别名必须由所选 Backlog 标题明确关联，不能把全册中出现的编号都纳入。
func javaListBacklogScope(src JavaListSources) (string, []string) {
	ids := []string{strings.ToUpper(src.Story)}
	lines := strings.Split(src.Backlog, "\n")
	items := domain.ParseBacklogMarkdown(src.Backlog).Items
	for i, item := range items {
		if item.Kind != "Story" || !strings.EqualFold(item.ID, src.Story) {
			continue
		}
		first := item.Line - 1
		for _, alias := range javaListAlias.FindAllStringSubmatch(lines[first], -1) {
			ids = append(ids, strings.ToUpper(alias[1]))
		}
		end := len(lines)
		for _, next := range items[i+1:] {
			if next.Kind == "Story" {
				end = next.Line - 1
				break
			}
		}
		return strings.Join(lines[first:end], "\n"), ids
	}
	return "", ids
}

func javaListOtherStory(line string, aliases []string) bool {
	return slices.ContainsFunc(javaListStoryRef.FindAllString(line, -1), func(id string) bool {
		return !slices.Contains(aliases, strings.ToUpper(id))
	})
}

func javaListDeclaredRoles(prd string) map[string]bool {
	roles := map[string]bool{}
	inRoleSection := false
	for line := range strings.SplitSeq(prd, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "#") {
			inRoleSection = strings.Contains(line, "角色")
		}
		if inRoleSection && strings.HasPrefix(line, "|") {
			code := strings.Trim(strings.TrimSpace(javaListCells(line)[0]), "`")
			if listRole.MatchString(code) {
				roles[code] = true
			}
		}
	}
	if len(roles) == 0 {
		// 旧自然材料中的编号式角色仍受支持。需求和阶段编号不是角色。
		for _, word := range javaStoryRole.FindAllString(prd, -1) {
			if javaListRoleID.MatchString(word) {
				roles[word] = true
			}
		}
	}
	return roles
}

func javaListRolesIn(line string, known map[string]bool) []string {
	var roles []string
	for _, role := range javaListWords.FindAllString(line, -1) {
		if known[role] && !slices.Contains(roles, role) {
			roles = append(roles, role)
		}
	}
	return roles
}

func javaListCells(line string) []string {
	cells := strings.Split(strings.Trim(line, "|"), "|")
	for i := range cells {
		cells[i] = strings.TrimSpace(cells[i])
	}
	return cells
}

// 完整证据来自同一个原文行。相邻列不得拼接成来源里不存在的引文。
func JavaListEvidenceForStory(src JavaListSources) (JavaListEvidence, error) {
	auth, err := javaAuthForStory(src)
	if err != nil {
		return JavaListEvidence{}, err
	}
	var out JavaListEvidence
	rules := map[string]string{}
	add := func(role, rule, quote string) error {
		if len([]rune(quote)) < javaListMinEvidence {
			return nil
		}
		if current, ok := rules[role]; ok {
			if current != rule {
				return fmt.Errorf("角色 %q 的清单权限引文冲突", role)
			}
			return nil
		}
		out.Roles = append(out.Roles, javaListRoleReference{fmt.Sprintf("R%d", len(out.Roles)+1), role, rule, quote})
		rules[role] = rule
		return nil
	}
	backlog, aliases := javaListBacklogScope(src)
	for _, role := range slices.Sorted(maps.Keys(auth.Rules)) {
		if err := add(role, auth.Rules[role], auth.Evidence[role]); err != nil {
			return out, err
		}
	}
	if !auth.Signed() {
		material := strings.Join([]string{strings.Join(src.Accept, "\n"), backlog, src.PRD, src.AD}, "\n")
		for line := range strings.SplitSeq(material, "\n") {
			if javaListOtherStory(line, aliases) {
				continue
			}
			for _, clause := range strings.FieldsFunc(line, func(r rune) bool { return strings.ContainsRune("。；;，", r) }) {
				if !javaListHas(clause, "清单", "列表", "记录", "预约") {
					continue
				}
				role, rule := javaListUnsignedClaim(clause)
				if role != "" {
					if err := add(role, rule, strings.TrimSpace(line)); err != nil {
						return out, err
					}
				}
			}
		}
	}
	out.Cases, err = javaListCaseReferences(src, aliases, rules)
	if err != nil {
		return out, err
	}
	out.FrozenCases = javaListCasesComplete(src, auth, out, rules)
	return out, nil
}

func javaListUnsignedClaim(clause string) (string, string) {
	if !javaListHas(clause, "角色", "员工", "用户", "账号") {
		return "", ""
	}
	roles := slices.DeleteFunc(javaListWords.FindAllString(clause, -1), func(word string) bool {
		return len(word) < 3 || word != strings.ToUpper(word) ||
			javaListHas(word, "AC-", "AT-", "TC-", "US-", "ST-") || slices.Contains([]string{"GET", "HTTP", "URL", "API", "SQL"}, word)
	})
	slices.Sort(roles)
	roles = slices.Compact(roles)
	if len(roles) != 1 {
		return "", ""
	}
	switch {
	case javaListHas(clause, "拒绝", "无权读取", "不能读取", "没有读取权限", "不得读取"):
		return roles[0], "deny"
	case javaListHas(clause, "所有", "全部", "全量") && javaListHas(clause, "可读", "可以读", "可查", "能读", "可见") &&
		!javaListHas(clause, "本人", "本部门", "所属", "只限", "仅限", "不能", "不得", "禁止"):
		return roles[0], "all"
	case javaListHas(clause, "本人", "账号") && javaListHas(clause, "仅", "只能", "等于"):
		if fields := javaListScope.FindAllString(clause, -1); len(fields) == 1 {
			return roles[0], fields[0]
		}
	}
	return "", ""
}

func javaListCaseReferences(src JavaListSources, aliases []string, rules map[string]string) ([]javaListCaseReference, error) {
	match := map[string]bool{}
	for role := range rules {
		match[role] = true
	}
	var out []javaListCaseReference
	var header []string
	section := true
	for lineNo, raw := range strings.Split(src.AT, "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "#") {
			if javaListStoryRef.MatchString(line) {
				section = !javaListOtherStory(line, aliases)
			}
			header = nil
		}
		if !section || len([]rune(line)) < javaListMinEvidence || javaListOtherStory(line, aliases) || !javaListHas(line, "清单", "列表", "业务数据", "预约") {
			// 表头本身没有业务词，仍须限定后续断言列。
			if section && strings.HasPrefix(line, "|") {
				cells := javaListCells(line)
				if slices.Contains(cells, "预期") || slices.Contains(cells, "预期结果") {
					header = cells
				}
			}
			continue
		}
		expected, scope, roleText := line, "", line
		scopeKnown, exactRole := false, false
		if strings.HasPrefix(line, "|") {
			cells := javaListCells(line)
			expected = cells[len(cells)-1]
			if len(header) == len(cells) {
				for i, label := range header {
					switch label {
					case "会话角色", "角色":
						roleText, exactRole = strings.Trim(cells[i], "`"), true
					case "账号范围", "作用域":
						scope, scopeKnown = strings.Trim(cells[i], "`"), true
					case "预期", "预期结果":
						expected = cells[i]
					}
				}
			}
		}
		if exactRole {
			for _, code := range javaListWords.FindAllString(roleText, -1) {
				if !match[code] {
					roleText = ""
					break
				}
			}
		}
		if scope == "—" || scope == "-" {
			scope = ""
		}
		roles := javaListRolesIn(roleText, match)
		if javaListHas(roleText, "匿名", "未登录", "无会话", "未认证") {
			roles = append(roles, "")
		}
		statuses := javaListStatus.FindAllString(expected, -1)
		if len(statuses) != 1 || len(roles) == 0 {
			if exactRole {
				return nil, fmt.Errorf("冻结 AT 第 %d 行的用例引文缺少明确的角色或 HTTP 结果", lineNo+1)
			}
			continue
		}
		status, _ := strconv.Atoi(statuses[0])
		// 一条自然材料可服务多个角色，但声明了多条 AC 时须指出具体哪一条。
		ac := 0
		if hits := javaListAC.FindAllStringSubmatch(line, -1); len(hits) == 1 {
			ac, _ = strconv.Atoi(hits[0][1])
		} else if len(src.Accept) == 1 {
			ac = 1
		}
		if ac < 1 || ac > len(src.Accept) {
			if exactRole {
				return nil, fmt.Errorf("冻结 AT 第 %d 行的用例引文缺少明确的验收条件编号", lineNo+1)
			}
			continue
		}
		ids := []string{}
		empty := javaListHas(expected, "空清单", "空列表", "空集", "空数组", "[]", "无记录") &&
			!javaListHas(expected, "不得为空", "不为空", "不是空", "不得返回空", "不能返回空")
		if empty && javaListIDQuote.MatchString(expected) {
			return nil, fmt.Errorf("冻结 AT 第 %d 行同时声明空清单与预期主键", lineNo+1)
		}
		if status == 200 && !empty {
			if !javaListHas(expected, "编号", "主键", "只返回", "仅返回") {
				continue
			}
			for _, id := range javaListIDQuote.FindAllStringSubmatch(expected, -1) {
				ids = append(ids, id[1])
			}
			if len(ids) == 0 {
				continue
			}
			slices.Sort(ids)
			if len(slices.Compact(slices.Clone(ids))) != len(ids) {
				continue
			}
		}
		for _, role := range roles {
			rule := rules[role]
			valid := status == 200 && rule != "" && rule != "deny" ||
				status == 401 && role == "" ||
				status == 403 && (rule == "deny" || role == "")
			if !valid {
				if exactRole {
					return nil, fmt.Errorf("冻结 AT 第 %d 行的用例引文与该角色的授权范围冲突", lineNo+1)
				}
				continue
			}
			caseScopeKnown := scopeKnown || rule == "all" || rule == "deny" || role == ""
			c := JavaListCase{AC: ac, Role: role, Scope: scope, Status: status, IDs: ids,
				EmptyTable: status == 200 && empty && rule == "all" && javaListHas(line, "空库", "空表", "数据库没有", "数据库无")}
			if status == 200 && empty && rule == "all" && !c.EmptyTable {
				continue
			}
			out = append(out, javaListCaseReference{fmt.Sprintf("A%d", len(out)+1), line, c, caseScopeKnown})
		}
	}
	return out, javaListConflictingCases(out)
}

func javaListConflictingCases(refs []javaListCaseReference) error {
	type subject struct {
		role, scope string
		emptyTable  bool
	}
	seen := map[subject]JavaListCase{}
	for _, ref := range refs {
		c := ref.Case
		if !ref.ScopeKnown {
			continue
		}
		key := subject{c.Role, c.Scope, c.EmptyTable}
		if previous, exists := seen[key]; exists && (previous.Status != c.Status || !slices.Equal(previous.IDs, c.IDs)) {
			return fmt.Errorf("冻结 AT 中同一角色及范围的用例引文互相冲突")
		}
		seen[key] = c
	}
	return nil
}

func javaListCasesComplete(src JavaListSources, auth javaListAuth, catalog JavaListEvidence, roles map[string]string) bool {
	cases := make([]JavaListCase, 0, len(catalog.Cases))
	ids := map[string]bool{}
	seen := map[string]bool{}
	for _, e := range catalog.Cases {
		signature := fmt.Sprintf("%s/%s/%t", e.Case.Role, e.Case.Scope, e.Case.EmptyTable)
		if !e.ScopeKnown || seen[signature] {
			return false
		}
		seen[signature] = true
		cases = append(cases, e.Case)
		for _, id := range e.Case.IDs {
			ids[id] = true
		}
	}
	return len(roles) != 0 && validateJavaListCases(src, JavaListPlan{Roles: roles, Cases: cases}, ids, auth) == nil
}

func (e JavaListEvidence) ResolveModelPlan(p JavaListPlan) (JavaListPlan, error) {
	return e.resolve(p, true)
}

func (e JavaListEvidence) resolve(p JavaListPlan, model bool) (JavaListPlan, error) {
	p.RoleEvidence = maps.Clone(p.RoleEvidence)
	p.Cases = slices.Clone(p.Cases)
	if len(e.Roles) == 0 {
		return p, fmt.Errorf("缺少角色归属明确的清单需求引文")
	}
	if model && p.Roles == nil && p.RoleEvidence == nil {
		p.Roles, p.RoleEvidence = map[string]string{}, map[string]string{}
		for _, role := range e.Roles {
			p.Roles[role.Role], p.RoleEvidence[role.Role] = role.Rule, role.Quote
		}
	}
	if len(p.Roles) != len(e.Roles) || len(p.RoleEvidence) != len(e.Roles) {
		return p, fmt.Errorf("清单角色需求引文不完整或包含未授权角色")
	}
	for _, role := range e.Roles {
		ref := p.RoleEvidence[role.Role]
		if p.Roles[role.Role] != role.Rule || !javaListRefMatches(ref, role.Ref, role.Quote, model) {
			return p, fmt.Errorf("角色 %q 的需求引文与来源或授权范围不符", role.Role)
		}
		p.RoleEvidence[role.Role] = role.Quote
	}
	if model && p.Cases == nil && e.FrozenCases {
		for _, ref := range e.Cases {
			item := ref.Case
			item.Evidence = ref.Quote
			p.Cases = append(p.Cases, item)
		}
	}
	for i, item := range p.Cases {
		refs := 0
		for _, ref := range e.Cases {
			c := ref.Case
			if javaListRefMatches(item.Evidence, ref.Ref, ref.Quote, model) && item.AC == c.AC &&
				item.Role == c.Role && item.Status == c.Status && item.EmptyTable == c.EmptyTable &&
				(!ref.ScopeKnown || item.Scope == c.Scope) && slices.Equal(item.IDs, c.IDs) {
				refs++
				p.Cases[i].Evidence = ref.Quote
			}
		}
		if refs != 1 {
			return p, fmt.Errorf("第 %d 组 AT 用例引文无法唯一核对其归属与断言", i+1)
		}
	}
	return p, nil
}

func javaListRefMatches(value, ref, quote string, model bool) bool {
	value = strings.TrimSpace(value)
	return model && value == ref || len([]rune(value)) >= javaListMinEvidence && value == quote
}
