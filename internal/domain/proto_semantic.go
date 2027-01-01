package domain

import (
	"bytes"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/net/html"
)

type PrototypeSemanticSpec struct {
	SchemaVersion int             `json:"schemaVersion"`
	SourceFile    string          `json:"sourceFile"`
	ZeroCDNPassed bool            `json:"zeroCdnPassed"`
	ExternalLinks []string        `json:"externalLinks"`
	Themes        ThemeTokenSet   `json:"themes"`
	Pages         []ProtoPageSpec `json:"pages"`
}
type ThemeTokenSet struct {
	Light map[string]string `json:"light"`
	Dark  map[string]string `json:"dark"`
}
type ProtoPageSpec struct {
	PageID       string             `json:"pageId"`
	Title        string             `json:"title"`
	Route        string             `json:"route"`
	Filters      []string           `json:"filters"`
	Columns      []string           `json:"columns"`
	DrawerDepth  int                `json:"drawerDepth"`
	Drawers      []ProtoDrawerSpec  `json:"drawers"`
	MetricFields []ProtoMetricField `json:"metricFields"`
}
type ProtoDrawerSpec struct {
	ID    string `json:"id"`
	Depth int    `json:"depth"`
}
type ProtoMetricField struct {
	Key                 string `json:"key"`
	Label               string `json:"label"`
	Unit                string `json:"unit"`
	RequireDataComplete bool   `json:"requireDataComplete"`
}

var themeRule = regexp.MustCompile(`([^{}]+)\{([^{}]*)\}`)
var themeVar = regexp.MustCompile(`(--[\w-]+)\s*:\s*([^;}]+)`)
var externalAsset = regexp.MustCompile(`(?i)^(https?:)?//`)

func ParsePrototypeSemantic(fileName string, raw []byte) PrototypeSemanticSpec {
	name := filepath.Base(fileName)
	spec := PrototypeSemanticSpec{1, name, true, []string{}, ThemeTokenSet{map[string]string{}, map[string]string{}}, []ProtoPageSpec{}}
	doc, err := html.Parse(bytes.NewReader(raw))
	if err != nil {
		spec.ZeroCDNPassed = false
		return spec
	}
	newPage := func(id string) ProtoPageSpec {
		return ProtoPageSpec{id, "", "", []string{}, []string{}, 0, []ProtoDrawerSpec{}, []ProtoMetricField{}}
	}
	fallback := newPage(strings.TrimSuffix(name, filepath.Ext(name)))
	var content func(*html.Node) string
	content = func(n *html.Node) string {
		if n.Type == html.TextNode {
			return n.Data
		}
		var parts []string
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			parts = append(parts, content(c))
		}
		return strings.Join(strings.Fields(strings.Join(parts, " ")), " ")
	}
	var walk func(*html.Node, int, int, bool, bool)
	walk = func(n *html.Node, index, depth int, nav, filter bool) {
		a := map[string]string{}
		for _, attr := range n.Attr {
			a[attr.Key] = strings.TrimSpace(attr.Val)
		}
		class := func(k string) bool { return slices.Contains(strings.Fields(a["class"]), k) }
		tag := n.Data
		if tag == "style" {
			for _, rule := range themeRule.FindAllStringSubmatch(content(n), -1) {
				sel := strings.NewReplacer(" ", "", "'", "", "\"", "").Replace(rule[1])
				dst := spec.Themes.Light
				if strings.Contains(sel, "[data-theme=dark]") || strings.Contains(sel, ".theme-dark") {
					dst = spec.Themes.Dark
				} else if !strings.Contains(sel, ":root") && !strings.Contains(sel, "[data-theme=light]") {
					continue
				}
				for _, v := range themeVar.FindAllStringSubmatch(rule[2], -1) {
					dst[v[1]] = strings.TrimSpace(v[2])
				}
			}
		}
		if tag == "script" || tag == "link" {
			link := a["src"]
			if tag == "link" {
				link = a["href"]
			}
			if externalAsset.MatchString(link) {
				spec.ExternalLinks = append(spec.ExternalLinks, link)
				spec.ZeroCDNPassed = false
			}
		}
		nav = nav || tag == "nav" || class("sidebar")
		filter = filter || class("filters") || class("filter-bar") || class("tools")
		route := a["data-route"]
		if nav && tag == "a" && route == "" {
			route = a["href"]
		}
		id := firstNonEmptyStr(a["data-page"], route)
		if id != "" {
			index = slices.IndexFunc(spec.Pages, func(p ProtoPageSpec) bool { return p.PageID == id || route != "" && p.Route == route })
			if index < 0 {
				index = len(spec.Pages)
				spec.Pages = append(spec.Pages, newPage(id))
			}
			p := &spec.Pages[index]
			depth = 0
			if a["data-page"] != "" {
				p.PageID = id
			}
			p.Route = firstNonEmptyStr(route, p.Route)
			p.Title = firstNonEmptyStr(a["data-title"], a["title"], p.Title)
			if nav && p.Title == "" {
				p.Title = content(n)
			}
		}
		p := &fallback
		if index >= 0 {
			p = &spec.Pages[index]
		}
		text := func() string { return strings.TrimSpace(content(n)) }
		if (tag == "h1" || tag == "h2" || tag == "title") && p.Title == "" {
			p.Title = text()
		}
		if tag == "th" {
			p.Columns = append(p.Columns, text())
		}
		if tag == "input" || tag == "select" || tag == "textarea" || a["data-filter"] != "" || filter && a["data-field"] != "" {
			k := firstNonEmptyStr(a["data-filter"], a["name"], a["data-field"], a["id"], a["placeholder"])
			if k != "" && !slices.Contains(p.Filters, k) {
				p.Filters = append(p.Filters, k)
			}
		}
		_, drawer := a["data-drawer"]
		if drawer || class("drawer") || class("drawer-stack") {
			depth++
			p.DrawerDepth = max(depth, p.DrawerDepth)
			p.Drawers = append(p.Drawers, ProtoDrawerSpec{firstNonEmptyStr(a["data-drawer"], a["id"]), depth})
		}
		k := firstNonEmptyStr(a["data-metric"], a["data-metric-key"])
		_, complete := a["data-complete"]
		if k == "" && (complete || class("metric") || class("metric-card")) {
			k = firstNonEmptyStr(a["data-field"], a["data-key"], a["id"])
		}
		if k != "" {
			p.MetricFields = append(p.MetricFields, ProtoMetricField{k, firstNonEmptyStr(a["data-label"], a["aria-label"], text(), k), a["data-unit"], true})
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if c.Type == html.ElementNode {
				walk(c, index, depth, nav, filter)
			}
		}
	}
	walk(doc, -1, 0, false, false)
	if len(spec.Pages) == 0 || len(fallback.MetricFields)+len(fallback.Filters)+len(fallback.Columns)+fallback.DrawerDepth > 0 {
		spec.Pages = append(spec.Pages, fallback)
	}
	return spec
}
