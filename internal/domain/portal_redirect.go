package domain

import (
	"cmp"
	"errors"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

type LegacyRedirectRule struct {
	ID             string `json:"id"`
	SourcePattern  string `json:"sourcePattern"`
	TargetTemplate string `json:"targetTemplate"`
	StatusCode     int    `json:"statusCode"`
	PreserveQuery  bool   `json:"preserveQuery"`
	SourceUnitID   string `json:"sourceUnitId"`
	Note           string `json:"note"`
}

type RedirectResult struct {
	Matched       bool   `json:"matched"`
	RuleID        string `json:"ruleId"`
	Target        string `json:"target"`
	StatusCode    int    `json:"statusCode"`
	PreserveQuery bool   `json:"preserveQuery"`
}

var redirectToken = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)
var redirectLiteral = regexp.MustCompile(`^[\pL\pN._~-]+$`)

func safePath(s string) bool {
	return strings.HasPrefix(s, "/") && !strings.Contains(s, "//") && !strings.ContainsAny(s, "\\%?# \t") && cleanField(s) && (s == "/" || path.Clean(s) == strings.TrimSuffix(s, "/"))
}

func parts(s string) []string { return strings.Split(strings.TrimPrefix(s, "/"), "/") }

func param(s string) bool { return strings.HasPrefix(s, ":") || strings.HasPrefix(s, "*") }

func parsePattern(s string, refs map[string]byte) error {
	if !safePath(s) {
		return errors.New("仅允许站内绝对路径")
	}
	seg := parts(s)
	names := map[string]bool{}
	for i, v := range seg {
		if !param(v) {
			if v != "" && !redirectLiteral.MatchString(v) {
				return errors.New("非法路径片段")
			}
			continue
		}
		n := v[1:]
		if !redirectToken.MatchString(n) || v[0] == '*' && i != len(seg)-1 || names[n] && refs == nil || refs != nil && refs[n] != v[0] {
			return errors.New("非法、重复或未定义的路径参数")
		}
		names[n] = true
	}
	return nil
}

func rank(s string) int {
	if strings.Contains(s, "*") {
		return 2
	}
	if strings.Contains(s, ":") {
		return 1
	}
	return 0
}

func orderedRules(rs []LegacyRedirectRule) []LegacyRedirectRule {
	out := append([]LegacyRedirectRule{}, rs...)
	slices.SortFunc(out, func(a, b LegacyRedirectRule) int {
		return cmp.Or(cmp.Compare(rank(a.SourcePattern), rank(b.SourcePattern)), cmp.Compare(a.ID, b.ID))
	})
	return out
}

// 按段比较两种模式是否可能相交，参数名不同也不能绕过环路检查。
func overlaps(a, b string) bool {
	x, y := parts(a), parts(b)
	for i := 0; i < min(len(x), len(y)); i++ {
		if strings.HasPrefix(x[i], "*") || strings.HasPrefix(y[i], "*") {
			return true
		}
		if !param(x[i]) && !param(y[i]) && x[i] != y[i] {
			return false
		}
	}
	return len(x) == len(y)
}

func ValidateRedirectRules(rs []LegacyRedirectRule) error {
	ids := map[string]bool{}
	for _, r := range rs {
		if !redirectLiteral.MatchString(r.ID) || r.ID == "." || r.ID == ".." || ids[r.ID] || !slices.Contains([]int{301, 302, 307, 308}, r.StatusCode) {
			return errors.New("规则 ID 或状态码不合法")
		}
		ids[r.ID] = true
		if err := parsePattern(r.SourcePattern, nil); err != nil {
			return err
		}
		refs := map[string]byte{}
		for _, p := range parts(r.SourcePattern) {
			if param(p) {
				refs[p[1:]] = p[0]
			}
		}
		dest, q, _ := strings.Cut(r.TargetTemplate, "?")
		decoded, err := url.QueryUnescape(q)
		if err != nil || !cleanField(decoded) {
			return errors.New("目标查询串含控制字符或转义错误")
		}
		if _, err := url.ParseQuery(q); err != nil || !cleanField(q) || strings.ContainsAny(q, "#$: *\\") {
			return errors.New("目标查询串不合法")
		}
		if err := parsePattern(dest, refs); err != nil {
			return err
		}
	}
	// 从每条规则出发的最长路径。深度上限也阻止恶意长链耗尽递归栈。
	longest := make([]int, len(rs))
	var walk func(int, int) (int, error)
	walk = func(i, depth int) (int, error) {
		if depth > 3 || longest[i] < 0 {
			return 0, errors.New("重定向成环或超过三跳")
		}
		if longest[i] > 0 {
			return longest[i], nil
		}
		longest[i] = -1
		r := rs[i]
		dest, _, _ := strings.Cut(r.TargetTemplate, "?")
		length := 1
		for j, next := range rs {
			if i != j && rank(r.SourcePattern) == rank(next.SourcePattern) && overlaps(r.SourcePattern, next.SourcePattern) {
				return 0, errors.New("来源路径冲突")
			}
			if overlaps(dest, next.SourcePattern) {
				n, err := walk(j, depth+1)
				if err != nil {
					return 0, err
				}
				length = max(length, n+1)
				if length > 3 {
					return 0, errors.New("重定向超过三跳")
				}
			}
		}
		longest[i] = length
		return length, nil
	}
	for i := range rs {
		if _, err := walk(i, 1); err != nil {
			return err
		}
	}
	return nil
}

func capture(pattern, s string) map[string]string {
	x, y := parts(pattern), parts(s)
	m := map[string]string{}
	for i, p := range x {
		if i >= len(y) {
			return nil
		}
		if strings.HasPrefix(p, "*") {
			m[p] = strings.Join(y[i:], "/")
			return m
		}
		if param(p) {
			if y[i] == "" {
				return nil
			}
			m[p] = y[i]
		} else if p != y[i] {
			return nil
		}
	}
	if len(x) != len(y) {
		return nil
	}
	return m
}

func ResolveLegacyRedirect(rs []LegacyRedirectRule, raw string) (RedirectResult, error) {
	var result RedirectResult
	u, err := url.ParseRequestURI(raw)
	if err != nil || !safePath(u.Path) || u.IsAbs() || u.Host != "" {
		return result, errors.New("请求路径不合法")
	}
	ordered := orderedRules(rs)
	for hop := 0; ; hop++ {
		found := false
		for _, r := range ordered {
			args := capture(r.SourcePattern, u.Path)
			if args == nil {
				continue
			}
			if hop >= 3 {
				return RedirectResult{}, errors.New("重定向成环或超过三跳")
			}
			dest, q, _ := strings.Cut(r.TargetTemplate, "?")
			seg := parts(dest)
			for i, p := range seg {
				if param(p) {
					seg[i] = args[p]
				}
			}
			target := "/" + strings.Join(seg, "/")
			if !safePath(target) || !safePath(dest) {
				return RedirectResult{}, errors.New("目标路径不合法")
			}
			values, _ := url.ParseQuery(q)
			if r.PreserveQuery {
				for k, v := range u.Query() {
					values[k] = append(values[k], v...)
				}
			}
			u = &url.URL{Path: target, RawQuery: values.Encode()}
			if hop == 0 {
				result = RedirectResult{true, r.ID, "", r.StatusCode, r.PreserveQuery}
			}
			result.Target = u.String()
			found = true
			break
		}
		if !found {
			return result, nil
		}
	}
}

// ExportPortalRoutes 由网关适配器提供 BFF 节点，环境绑定不接受浏览器覆盖。
func ExportPortalRoutes(env PortalEnvironment, rs []LegacyRedirectRule, node string) ([]map[string]any, error) {
	if err := ValidateRedirectRules(rs); err != nil {
		return nil, err
	}
	headers := map[string]string{"X-Portal-Project": env.ProjectID, "X-Portal-Env": env.EnvID}
	routes := []map[string]any{{
		"uri": "/portal-manifest.json", "methods": []string{"GET"}, "upstream": map[string]any{"type": "roundrobin", "nodes": map[string]int{node: 1}}, "priority": 100,
		"plugins": map[string]any{"proxy-rewrite": map[string]any{"headers": map[string]any{"set": headers, "remove": []string{"X-Tenant-Id", "X-User-Id", "X-User-Roles", "X-Org-Scope", "X-Project-Id", "X-Agent-Id", "X-Ginloop-Auth-Mode", "X-Trace-Id"}}}},
	}}
	for _, r := range orderedRules(rs) {
		seg := parts(r.SourcePattern)
		refs := map[string]string{}
		for i, p := range seg {
			if !param(p) {
				seg[i] = regexp.QuoteMeta(p)
				continue
			}
			refs[p] = "$" + strconv.Itoa(len(refs)+1)
			// 网关直接替换捕获组，不能让变量带入反斜杠、控制字符或协议相对路径。
			seg[i] = `([\p{L}\p{N}._~-]+)`
			if p[0] == '*' {
				seg[i] = `([\p{L}\p{N}._~-]+(?:/[\p{L}\p{N}._~-]+)*)`
			}
		}
		dest, q, has := strings.Cut(r.TargetTemplate, "?")
		out := parts(dest)
		for i, p := range out {
			if param(p) {
				out[i] = refs[p]
			}
		}
		target := "/" + strings.Join(out, "/")
		if has {
			target += "?" + q
		}
		re := "^/" + strings.Join(seg, "/") + "$"
		plugin := map[string]any{"regex_uri": []string{re, target}, "ret_code": r.StatusCode, "append_query_string": r.PreserveQuery}
		// APISIX 先比较 URI 前缀。保留静态部分，避免被已有 /app/<slug>/* 吞掉。
		uri := r.SourcePattern
		if i := strings.IndexAny(uri, ":*"); i >= 0 {
			uri = uri[:i] + "*"
		}
		routes = append(routes, map[string]any{"name": "legacy-" + r.ID, "uri": uri, "priority": 90 - rank(r.SourcePattern), "vars": [][]string{{"uri", "~~", re}}, "plugins": map[string]any{"redirect": plugin}})
	}
	return routes, nil
}
