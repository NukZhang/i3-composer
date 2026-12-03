package bff

import (
	"fmt"
	"html/template"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
	"golang.org/x/net/html"
)

const (
	comparisonHTMLLimit    = 2 << 20
	comparisonControlLimit = 100
)

type backlogUIControl struct {
	Kind     string `json:"kind"`
	Label    string `json:"label"`
	Location string `json:"location"`
	Form     int    `json:"-"`
}

type backlogUIDifference struct {
	Side    string           `json:"side"`
	Control backlogUIControl `json:"control"`
}

type backlogUIReport struct {
	Status         string                `json:"status"`
	Reason         string                `json:"reason,omitempty"`
	PrototypeCount int                   `json:"prototypeCount"`
	RuntimeCount   int                   `json:"runtimeCount"`
	Differences    []backlogUIDifference `json:"differences,omitempty"`
}

type backlogComparisonPage struct {
	RunID, Commit, Environment, PrototypeVersion, PrototypeURL, RuntimeHTML string
	Report                                                                  backlogUIReport
}

var backlogComparisonTemplate = template.Must(template.New("backlog-comparison").Parse(`<!doctype html>
<html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>原型与运行态对比</title>
<style>
:root{color-scheme:light dark;font:16px/1.6 system-ui,sans-serif}
body{margin:0}main{max-width:1240px;margin:auto;padding:24px}
h1{margin:0}h2{font-size:1.12rem}p{margin:8px 0}
.panes{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:16px}
.pane{min-width:0;border:1px solid GrayText;border-radius:8px;padding:12px}
.pane h2{margin:0 0 10px}
iframe{box-sizing:border-box;display:block;width:100%;height:425px;border:0;background:white}
.evidence code{overflow-wrap:anywhere}
li{margin-bottom:8px}li code{display:block;overflow-wrap:anywhere}
@media(max-width:640px){main{padding:16px}.panes{grid-template-columns:1fr}}
</style></head><body>
<main>
<h1>原型与运行态对比</h1>
<p>静态 HTML 表单结构检查 · 未覆盖像素级还原</p>
<p>检查控件名称、类型、数量和所在表单。</p>
<p class="evidence">执行 <code>{{.RunID}}</code> · 环境 {{.Environment}}{{if .Commit}} · 提交 <code>{{.Commit}}</code>{{end}}</p>
<section aria-labelledby="comparison-result">
{{with .Report}}
<h2 id="comparison-result">{{if eq .Status "differences"}}发现结构差异（{{len .Differences}} 项）{{else if eq .Status "matched"}}已检查的表单结构一致{{else}}判不了{{end}}</h2>
{{if .Reason}}<p>{{.Reason}}</p>{{else}}<p>原型 {{.PrototypeCount}} 个命名控件，运行态 {{.RuntimeCount}} 个命名控件。</p>{{end}}
{{if .Differences}}<ul>{{range .Differences}}
<li>{{if eq .Side "prototype"}}运行态缺少{{else}}运行态新增{{end}}：<strong>{{.Control.Label}}</strong>（{{.Control.Kind}}）
<code>{{if eq .Side "prototype"}}原型{{else}}运行态{{end}}位置 {{.Control.Location}}</code></li>
{{end}}</ul>{{end}}{{end}}
</section>
<div class="panes">
<section class="pane" aria-label="锁定原型">
<h2>锁定原型{{if .PrototypeVersion}} · {{.PrototypeVersion}}{{end}}</h2>
{{if .PrototypeURL}}<iframe title="锁定原型" src="{{.PrototypeURL}}" sandbox="allow-same-origin" referrerpolicy="no-referrer" inert></iframe>
{{else}}<p>暂无可核对的 HTML 原型。</p>{{end}}
</section>
<section class="pane" aria-label="实际运行预览">
<h2>实际运行预览</h2>
{{if .RuntimeHTML}}<iframe title="实际运行预览" srcdoc="{{.RuntimeHTML}}" sandbox="" inert></iframe>
{{else}}<p>暂无可核对的运行预览。</p>{{end}}
</section>
</div>
</main></body></html>`))

func (s *Server) readBacklogRunComparison(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := Require(c.Role, ActView); err != nil {
		return err
	}
	scope, run, err := s.loadBacklogRun(r)
	if err != nil {
		return err
	}
	page := backlogComparisonPage{RunID: run.ID, Environment: run.Environment}
	if run.Result != nil {
		page.Commit = run.Result.Commit
	}
	pin, seq, prototype, prototypeReason := s.backlogComparisonPrototype(scope, run)
	page.PrototypeVersion = pin.Version
	if seq != 0 {
		page.PrototypeURL = fmt.Sprintf("/api/prototype-imports/%d?pbc=%s", seq, url.QueryEscape(run.UnitID))
	}
	preview, runtimeReason := s.backlogComparisonRuntime(r, run)
	if preview != "" {
		// 容器 HTML 来自已锁定镜像，仍禁止在工作台框架中加载它引用的资源。
		page.RuntimeHTML = `<!doctype html><meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; form-action 'none'; base-uri 'none'">` + preview
	}
	if prototypeReason != "" || runtimeReason != "" {
		page.Report = backlogUIReport{Status: "unknown", Reason: strings.TrimSpace(prototypeReason + " " + runtimeReason)}
	} else {
		page.Report = compareBacklogUI(prototype, preview)
	}

	w.Header().Set("Cache-Control", "no-store")
	if r.URL.Query().Get("summary") == "1" {
		writeJSON(w, http.StatusOK, page.Report)
		return nil
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// 两个画面继续保留各自内层的沙箱，外层页面也禁止提交表单。
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-src 'self'; form-action 'none'; frame-ancestors 'none'; base-uri 'none'")
	return backlogComparisonTemplate.Execute(w, page)
}

func (s *Server) backlogComparisonPrototype(scope backlogScope, run *store.BacklogRun) (store.BacklogInputPin, int, string, string) {
	index := slices.IndexFunc(run.Inputs, func(pin store.BacklogInputPin) bool { return pin.Kind == string(domain.Proto) })
	if index < 0 {
		return store.BacklogInputPin{}, 0, "", "执行记录没有锁定原型。"
	}
	pin := run.Inputs[index]
	if pin.Format != "html" {
		return pin, 0, "", "锁定的原型没有 HTML 页面可供结构检查。"
	}
	if scope.unit.RegistrySeq != run.RegistrySeq {
		return pin, 0, "", "无法核对执行时的 PBC 登记。"
	}
	content, err := s.backlogPinnedSource(scope, pin)
	if err != nil {
		return pin, 0, "", "无法核对锁定原型的原件与摘要。"
	}
	view, err := store.ProjectAsOf(run.UnitID, scope.unitFacts, pin.SourceSeq)
	if err != nil {
		return pin, 0, "", "无法读取锁定原型的版本记录。"
	}
	ver, ok := domain.LatestVersion(view.Versions, domain.Proto)
	if !ok || ver.PrototypeImportSeq == 0 {
		return pin, 0, "", "锁定版本缺少可预览的 HTML 原件。"
	}
	return pin, ver.PrototypeImportSeq, content, ""
}

func (s *Server) backlogComparisonRuntime(r *http.Request, run *store.BacklogRun) (string, string) {
	if !backlogPreviewReady(run) || s.Pipe == nil {
		return "", "执行尚无可核对的运行预览。"
	}
	response, err := s.executeBacklogRunPreview(r.Context(), run, http.MethodGet, "/_i3/structure", "")
	mediaType, _, _ := mime.ParseMediaType(response.ContentType)
	if err != nil || response.Status != http.StatusOK || mediaType != "text/html" || strings.TrimSpace(response.Body) == "" {
		return "", "锁定的执行容器未返回可核对的 HTML 页面。"
	}
	return response.Body, ""
}

// compareBacklogUI 比较容器页面和锁定原型里各个表单的命名控件，保留同名控件出现的次数及具体位置。
func compareBacklogUI(prototype, runtime string) backlogUIReport {
	expected := backlogUIControls(prototype)
	actual := backlogUIControls(runtime)
	if len(expected) == 0 || len(actual) == 0 {
		return backlogUIReport{
			Status: "unknown",
			Reason: "至少一侧没有可核对的静态命名控件，或页面超出结构检查上限。",
		}
	}
	report := backlogUIReport{Status: "matched", PrototypeCount: len(expected), RuntimeCount: len(actual)}
	type controlKey struct {
		kind, label string
		form        int
	}
	for _, pair := range []struct {
		side        string
		left, right []backlogUIControl
	}{{"prototype", expected, actual}, {"runtime", actual, expected}} {
		available := make(map[controlKey]int, len(pair.right))
		for _, control := range pair.right {
			available[controlKey{control.Kind, control.Label, control.Form}]++
		}
		for _, control := range pair.left {
			key := controlKey{control.Kind, control.Label, control.Form}
			if available[key] > 0 {
				available[key]--
				continue
			}
			report.Differences = append(report.Differences, backlogUIDifference{Side: pair.side, Control: control})
		}
	}
	if len(report.Differences) > 0 {
		report.Status = "differences"
	}
	return report
}

func backlogUIControls(markup string) []backlogUIControl {
	if len(markup) == 0 || len(markup) > comparisonHTMLLimit {
		return nil
	}
	doc, err := html.Parse(strings.NewReader(markup))
	if err != nil {
		return nil
	}
	var controls []*html.Node
	labelsByTarget := make(map[string]*html.Node)
	formOrder := make(map[*html.Node]int)
	formIDs := make(map[string]*html.Node)
	var walk func(*html.Node)
	walk = func(node *html.Node) {
		if skipBacklogUI(node) {
			return
		}
		if node.Type == html.ElementNode && node.Namespace == "" {
			switch node.Data {
			case "form":
				formOrder[node] = len(formOrder) + 1
				if id := backlogUIAttr(node, "id"); id != "" && formIDs[id] == nil {
					formIDs[id] = node
				}
			case "label":
				if id := backlogUIAttr(node, "for"); id != "" && labelsByTarget[id] == nil {
					labelsByTarget[id] = node
				}
			case "input", "textarea", "select", "button":
				controls = append(controls, node)
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(doc)
	if len(controls) > comparisonControlLimit {
		return nil
	}
	out := make([]backlogUIControl, 0, len(controls))
	for _, node := range controls {
		kind, name := identifyBacklogControl(node, labelsByTarget)
		name = strings.Join(strings.Fields(name), " ")
		if kind == "" || name == "" {
			continue
		}
		if len(name) > 300 {
			return nil
		}
		var form int
		if id := backlogUIAttr(node, "form"); id != "" {
			form = formOrder[formIDs[id]]
		} else {
			for parent := node.Parent; parent != nil; parent = parent.Parent {
				if formOrder[parent] != 0 {
					form = formOrder[parent]
					break
				}
			}
		}
		out = append(out, backlogUIControl{Kind: kind, Label: name, Location: backlogUIPath(node), Form: form})
	}
	return out
}

func identifyBacklogControl(node *html.Node, labels map[string]*html.Node) (string, string) {
	kind, name := node.Data, backlogUIAttr(node, "aria-label")
	if node.Data == "input" {
		switch inputType := strings.ToLower(backlogUIAttr(node, "type")); inputType {
		case "hidden":
			return "", ""
		case "submit", "button", "reset":
			if name == "" {
				name = backlogUIAttr(node, "value")
			}
			return "button", name
		case "", "text":
			kind = "input:text"
		default:
			kind = "input:" + inputType
		}
	}
	if name != "" {
		return kind, name
	}
	if node.Data == "button" {
		return kind, backlogUIText(node)
	}
	if label := labels[backlogUIAttr(node, "id")]; label != nil {
		return kind, backlogUIText(label)
	}
	for parent := node.Parent; parent != nil; parent = parent.Parent {
		if parent.Data == "label" && backlogUIAttr(parent, "for") == "" {
			return kind, backlogUIText(parent)
		}
	}
	return kind, ""
}

func backlogUIText(node *html.Node) string {
	var text strings.Builder
	var collect func(*html.Node)
	collect = func(part *html.Node) {
		if skipBacklogUI(part) {
			return
		}
		if part.Type == html.TextNode {
			text.WriteString(part.Data)
			return
		}
		switch part.Data {
		case "input", "select", "textarea":
			return
		}
		for child := part.FirstChild; child != nil; child = child.NextSibling {
			collect(child)
		}
	}
	collect(node)
	return text.String()
}

func skipBacklogUI(node *html.Node) bool {
	if node.Type != html.ElementNode {
		return false
	}
	switch node.Data {
	case "script", "style", "template", "head", "noscript":
		return true
	}
	for _, a := range node.Attr {
		if a.Key == "hidden" || (a.Key == "aria-hidden" && strings.EqualFold(a.Val, "true")) {
			return true
		}
	}
	return false
}

func backlogUIAttr(node *html.Node, key string) string {
	for _, a := range node.Attr {
		if a.Key == key && a.Namespace == "" {
			return a.Val
		}
	}
	return ""
}

func backlogUIPath(node *html.Node) string {
	var parts []string
	for element := node; element != nil && element.Type == html.ElementNode; element = element.Parent {
		order := 1
		for sibling := element.PrevSibling; sibling != nil; sibling = sibling.PrevSibling {
			if sibling.Type == html.ElementNode && sibling.Data == element.Data {
				order++
			}
		}
		parts = append(parts, element.Data+":nth-of-type("+strconv.Itoa(order)+")")
	}
	slices.Reverse(parts)
	return strings.Join(parts, " > ")
}
