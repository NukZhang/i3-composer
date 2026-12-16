package codegen

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
)

// 跨单元约束与契约一致性校验（Gitee #IL2RJB）。
//
// 两件事都在**生成阶段**做完，不留到事后评审：
//   - 跨单元：生成出来的代码只要引用了别的单元的内部包，直接报错，不产出文件；
//   - 一致性：契约里每条接口 / 事件 / 实体都要在代码里找到对应物，缺的列出来。
//
// 一致性结论不判绿：它只回答「哪些契约条目在代码里找不到落点」，找到多少不说明业务对。

// CrossUnitViolations 扫描生成出来的文件，返回跨单元引用的违规说明。
//
// 判据三条，都只用契约里已有的信息，不引入额外登记：
//  1. 模块路径按单元 id 派生（`i3/<unit>`，与生成器写的 go.mod 同一规则）；
//     因此 `i3/<别的单元>/internal/...` 一定是另一个单元的内部包——直接违规；
//  2. 引用别的单元模块（`i3/<别的单元>/...`）而契约没声明这条依赖——违规：
//     跨单元只能经契约声明的 API 或事件；
//  3. Java 侧同理：`<根包>.<别的单元>.` 这类包不认。
//
// 只按语言判：`.go` 只看 Go import，`.java` 只看 Java import。别的文件（JSON、
// 文档、前端资源）一律不扫——它们没有 import 语义，硬按「行首是引号」去猜会把
// 契约里的 `"$ref": "i3/v1"` 这类值当成 Go 包的引用，把正常工程判成违规。
//
// self 是本单元 id；deps 是契约里声明的依赖。
func CrossUnitViolations(self string, deps []domain.ADDependency, files map[string]string) []string {
	self = strings.TrimSpace(self)
	declared := declaredUnits(deps)
	var out []string
	for _, path := range sortedFilePaths(files) {
		body := files[path]
		switch {
		case strings.HasSuffix(path, ".go"):
			out = append(out, scanGoImports(self, declared, path, body)...)
		case strings.HasSuffix(path, ".java"):
			// Java 的包根可以由 AD 指定（如 org.qa.archives），按文件自己的
			// package 声明推前缀，不写死默认包根——否则换了根包的工程扫不到跨单元引用。
			out = append(out, scanJavaImports(self, declared, javaPackageRoot(body), path, body)...)
		}
	}
	sort.Strings(out)
	return out
}

// CrossUnitADViolations 扫 AD 正文里写明的 import，返回跨单元引用的违规说明。
//
// 为什么连 AD 正文一起扫：Java 与 Go 的生成器都从 AD 派生代码，AD 里写死
// 「import 别的单元的内部包」等于把人要写的引用提前声明了；等代码落到树里
// 再拦就晚了一步（而且 Java 中性骨架并不原样抄 AD，树里根本看不到这行）。
// 判据与 CrossUnitViolations 完全同一套：声明过的依赖放行，内部包一律拦。
func CrossUnitADViolations(self string, deps []domain.ADDependency, adText string) []string {
	self = strings.TrimSpace(self)
	if strings.TrimSpace(adText) == "" {
		return nil
	}
	declared := declaredUnits(deps)
	prefixes := []string{javaBaseRoot}
	if root, err := JavaRootPackage(self, adText); err == nil && root != javaBaseRoot {
		prefixes = append([]string{root}, prefixes...)
	}
	seen := map[string]bool{}
	var out []string
	keep := func(vs []string) {
		for _, v := range vs {
			if seen[v] {
				continue
			}
			seen[v] = true
			out = append(out, v)
		}
	}
	// AD 正文没有扩展名，两种语法都试：Go 只认显式的 import 语句，
	// Java 只认 import 声明——都不会把正文里的普通引号文本当成引用。
	keep(scanGoImports(self, declared, "AD 正文", adText))
	for _, prefix := range prefixes {
		keep(scanJavaImports(self, declared, prefix, "AD 正文", adText))
	}
	sort.Strings(out)
	return out
}

// scanGoImports 扫 Go 源码（或 AD 正文）里的 import 语句。
//
// 只认 import 语句与 import 块里的那一行：不在 import 上下文里出现的引号
// 文本（字符串字面量、JSON、注释）一律不当引用——那正是误报的来源。
func scanGoImports(self string, declared map[string]bool, label, body string) []string {
	var out []string
	inBlock := false
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case !inBlock && strings.HasPrefix(trimmed, "import ("):
			inBlock = true
			continue
		case inBlock && trimmed == ")":
			inBlock = false
			continue
		}
		var spec string
		if inBlock {
			spec = trimmed
		} else if rest, ok := strings.CutPrefix(trimmed, "import "); ok {
			spec = strings.TrimSpace(rest)
		} else {
			continue
		}
		imp, ok := quotedPath(spec)
		if !ok {
			continue
		}
		if v := crossUnitImport(self, declared, imp); v != "" {
			out = append(out, label+"："+v)
		}
	}
	return out
}

// quotedPath 从 `"i3/x/y"` 或 `alias "i3/x/y"` 里取出模块路径。
func quotedPath(spec string) (string, bool) {
	start := strings.Index(spec, `"`)
	if start < 0 {
		return "", false
	}
	end := strings.Index(spec[start+1:], `"`)
	if end < 0 {
		return "", false
	}
	return spec[start+1 : start+1+end], true
}

// scanJavaImports 扫 Java 源码（或 AD 正文）里的 import 声明。
func scanJavaImports(self string, declared map[string]bool, prefix, label, body string) []string {
	var out []string
	for _, line := range strings.Split(body, "\n") {
		if pkg := javaUnitPackage(line, prefix); pkg != "" && pkg != self && !declared[pkg] {
			out = append(out, label+"：引用了单元 "+pkg+" 的 Java 包，跨单元只能经契约声明的 API 或事件")
		}
	}
	return out
}

// declaredUnits 把契约里声明的依赖单元收成集合：跨单元只经这些单元的 API / 事件。
func declaredUnits(deps []domain.ADDependency) map[string]bool {
	declared := make(map[string]bool, len(deps))
	for _, d := range deps {
		if u := strings.TrimSpace(d.Unit); u != "" {
			declared[u] = true
		}
	}
	return declared
}

// DeclaredDeps 给出生成阶段可用的依赖单元清单；没有已确认契约时为空。
//
// 单独给一个入口，是因为 Java 与 Go 两条路径都要用同一份「声明了哪些依赖」，
// 而契约可能不存在（回退 AD 正文）。调用方不该各自读一遍 ADContract 再拼，
// 免得两条路径对「什么算已声明」的理解慢慢走偏。
func DeclaredDeps(c *domain.ADContract) []domain.ADDependency {
	if c == nil {
		return nil
	}
	return c.Dependencies
}

// crossUnitImport 判一条 import 路径是不是跨单元引用；不是则返回空串。
func crossUnitImport(self string, declared map[string]bool, imp string) string {
	imp = strings.TrimSpace(imp)
	if imp == "" || !strings.Contains(imp, "/") {
		return ""
	}
	// Go 模块路径形如 i3/<unit>/...；不是这条形状的（标准库、本模块根）不归这里判。
	parts := strings.Split(imp, "/")
	if parts[0] != "i3" || len(parts) < 2 {
		return ""
	}
	unit := parts[1]
	if unit == "" || unit == self {
		return ""
	}
	rest := strings.Join(parts[2:], "/")
	if rest == "internal" || strings.HasPrefix(rest, "internal/") {
		return "直接引用了单元 " + unit + " 的内部包 " + imp + "；跨单元只能经契约声明的 API 或事件"
	}
	if !declared[unit] {
		return "引用了单元 " + unit + " 的包 " + imp + "，但契约没有声明这条依赖"
	}
	return ""
}

// javaPackageRoot 取文件自己的 Java 包根（package 声明里从第 4 段起算的公共前缀）。
//
// com.gzw.supervision.fee.domain 与 org.qa.archives.fee.api 两种写法都要认：
// 判跨单元引用必须按工程实际的根包，而不是某个默认包名。
func javaPackageRoot(body string) string {
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "package ") {
			continue
		}
		name := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(trimmed, "package "), ";"))
		parts := strings.Split(name, ".")
		for len(parts) > 0 && javaSharedPackage(parts[len(parts)-1]) {
			parts = parts[:len(parts)-1]
		}
		return strings.Join(parts, ".")
	}
	return ""
}

// javaSharedPackage 是分层与工程公共包的最后一段：它们不是单元名。
func javaSharedPackage(part string) bool {
	switch part {
	case "domain", "application", "interfaces", "infrastructure", "common", "invest", "runtime",
		"rest", "events", "memory", "api", "service", "controller", "dto", "mapper", "repository", "event":
		return true
	}
	return false
}

// javaUnitPackage 取一行 Java import 里的单元包名（<包根>.<unit>.…）。
//
// prefix 是这个文件实际的包根；为空时退回历史默认包根 com.gzw.supervision，
// 让没有 package 声明的碎片文件仍能判。
func javaUnitPackage(line, prefix string) string {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "import ") {
		return ""
	}
	name := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(trimmed, "import "), ";"))
	if prefix == "" {
		prefix = javaBaseRoot
	}
	if !strings.HasPrefix(name, prefix+".") {
		return ""
	}
	parts := strings.Split(strings.TrimPrefix(name, prefix+"."), ".")
	if len(parts) < 2 {
		return ""
	}
	// 生成器自己写的共享包（domain / application / interfaces / infrastructure / common / invest …）
	// 属于本工程内部，不按单元判。
	if javaSharedPackage(parts[0]) {
		return ""
	}
	return parts[0]
}

// CoverageGap 是一条「契约里有、代码里找不到」的条目。
type CoverageGap struct {
	Kind string `json:"kind"` // api | event | entity
	Ref  string `json:"ref"`
	Text string `json:"text"`
}

// CoverageReport 是一次契约一致性的结论。
//
// Checked 是被检查的条目数，Gaps 是找不到落点的条目。两者一起看才有意义：
// 0 条契约时不能报「全对上了」——那只是没东西可查。
type CoverageReport struct {
	Checked int           `json:"checked"`
	Gaps    []CoverageGap `json:"gaps"`
	// Note 是给人看的一句话（写进交付说明的那条）。
	Note string `json:"note"`
}

// OK 只在「检查过、且没有缺口」时为真。没有契约条目时它仍是 false：
// 没东西可查不等于对上了（缺证据不判绿，宪法 II）。
func (r CoverageReport) OK() bool { return r.Checked > 0 && len(r.Gaps) == 0 }

// CheckContractCoverage 校验「契约 + 生成出来的文件树」是否逐条对得上。
//
// 对应物按生成器的同一套命名判（ShapeOf），所以这里不另立一套规则：
//   - 接口：路由注册行里出现「方法 + 路径」；
//   - 事件：代码里出现该主题字符串常量；
//   - 实体：代码里出现实体原名（生成物保留了 AD 原名）。
func CheckContractCoverage(c *domain.ADContract, files map[string]string) CoverageReport {
	rep := CoverageReport{Gaps: []CoverageGap{}}
	if c == nil {
		rep.Note = "没有已确认契约，一致性校验判不了"
		return rep
	}
	shape := ShapeOf(Spec{ADContract: c})
	joined := strings.Join(sortedFileContents(files), "\n")

	for _, api := range shape.APIs {
		rep.Checked++
		route := api.Method + " " + api.Path
		if !routeRegistered(joined, api) {
			rep.Gaps = append(rep.Gaps, CoverageGap{Kind: "api", Ref: route,
				Text: fmt.Sprintf("契约里的接口 %s 在代码里没有路由", route)})
			continue
		}
		if !strings.Contains(joined, api.Ident+"Request") && !strings.Contains(joined, api.Ident+"Response") {
			rep.Gaps = append(rep.Gaps, CoverageGap{Kind: "api", Ref: route,
				Text: fmt.Sprintf("契约里的接口 %s 有路由但没有对应的 DTO（%sRequest / %sResponse）", route, api.Ident, api.Ident)})
		}
	}
	for _, e := range shape.Events {
		rep.Checked++
		if !strings.Contains(joined, e.Topic) {
			rep.Gaps = append(rep.Gaps, CoverageGap{Kind: "event", Ref: e.Topic,
				Text: "契约里的事件 " + e.Topic + " 在代码里没有主题常量或载荷结构"})
		}
	}
	for _, ent := range shape.Entities {
		rep.Checked++
		if !strings.Contains(joined, ent.Name) && !strings.Contains(joined, ent.Ident) {
			rep.Gaps = append(rep.Gaps, CoverageGap{Kind: "entity", Ref: ent.Name,
				Text: "契约里的实体 " + ent.Name + " 在代码里没有对应结构"})
		}
	}
	switch {
	case rep.Checked == 0:
		rep.Note = "契约没有可核对的条目，一致性判不了"
	case len(rep.Gaps) == 0:
		rep.Note = fmt.Sprintf("契约 %d 条，代码里都找到对应物（只说明找得到，不说明业务正确）", rep.Checked)
	default:
		rep.Note = fmt.Sprintf("契约 %d 条，代码里缺 %d 条：%s", rep.Checked, len(rep.Gaps),
			strings.Join(func() []string {
				out := make([]string, 0, len(rep.Gaps))
				for _, g := range rep.Gaps {
					out = append(out, g.Ref)
				}
				return out
			}(), "、"))
	}
	return rep
}

// routeRegistered 判路由是不是**真的挂上了**，而不是只在别处以字符串出现。
//
// 两条生成路径各有一种挂载写法：
//   - Go：mux.HandleFunc("方法 路径", …)
//   - Java：new Route("方法", "路径", …)
//
// 只认这两种：把「字符串在某处出现过」当成挂上了，会让删掉注册行的代码仍然判得上。
func routeRegistered(joined string, api dddAPI) bool {
	route := api.Method + " " + api.Path
	if strings.Contains(joined, "HandleFunc("+strconv.Quote(route)) {
		return true
	}
	return strings.Contains(joined, "new Route("+javaStringLiteral(api.Method)+", "+javaStringLiteral(api.Path))
}

func sortedFilePaths(files map[string]string) []string {
	out := make([]string, 0, len(files))
	for p := range files {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

func sortedFileContents(files map[string]string) []string {
	paths := sortedFilePaths(files)
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		out = append(out, files[p])
	}
	return out
}

// FallbackNotice 是「本版代码由 AD 正文生成、未使用已确认契约」的那句话。
//
// 生成物要把它写进 README / 交付说明：不允许假装用了契约。reason 来自
// domain.ADResolution.Reason（为什么回退），生成器不自己编一句解释。
func FallbackNotice(reason string) string {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "这一版 AD 没有可用的已确认结构化契约"
	}
	return "本版代码由 AD 正文生成，未使用已确认契约。" + reason
}

// ApplyFallbackNotice 把回退说明写进生成产物的 README（没有 README 时补一个）。
//
// 只加一句说明，不改生成器已经写好的其它内容：回退仍然产出原来那套脚手架，
// 差别只在「说清这一版没吃契约」。
func ApplyFallbackNotice(files map[string]string, reason string) {
	if files == nil {
		return
	}
	notice := FallbackNotice(reason)
	if _, ok := files["README.md"]; ok {
		files["README.md"] = notice + "\n\n" + files["README.md"]
		return
	}
	files["README.fallback.md"] = "# 交付说明\n\n" + notice + "\n"
}

// ApplyCoverageNote 把一致性结论写进生成产物的说明里（不判绿）。
//
// 有 README.md 就接在它后面，没有就单独写一份说明：结论必须能被人读到，
// 而不是只留在接口返回值里。
func ApplyCoverageNote(files map[string]string, rep CoverageReport) {
	if files == nil {
		return
	}
	var b strings.Builder
	b.WriteString("## 契约 → 代码一致性\n\n")
	b.WriteString(rep.Note)
	b.WriteString("\n")
	if len(rep.Gaps) > 0 {
		b.WriteString("\n缺口逐条：\n\n")
		for _, g := range rep.Gaps {
			fmt.Fprintf(&b, "- [%s] %s\n", g.Kind, g.Text)
		}
	}
	if readme, ok := files["README.md"]; ok {
		files["README.md"] = readme + "\n" + b.String()
		return
	}
	files["README.coverage.md"] = "# 交付说明\n\n" + b.String()
}
