package codegen

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
)

// 跨单元约束与契约一致性校验（Gitee #IL2RJB / #IL3DV0）。
//
// 两件事都在**生成阶段**做完，不留到事后评审：
//   - 跨单元：优先依据工程根的 i3-units.json（unit → package 显式映射）判定，不再靠
//     硬编码包名白名单枚举；缺失映射的既有工程保持兼容启发式，并在报告中写明判定依据与
//     「判不了」边界；只要扫到违规跨单元引用就直接报错，不产出文件；
//   - 一致性：契约里每条接口 / 事件 / 实体都要在代码里找到对应物，缺的列出来。
//
// 一致性结论与无映射跨单元结论都不判绿：缺证据就标 Unknown / 判不了（宪法 II）。

// CrossUnitBasis 说明跨单元校验所依据的证据来源（Gitee #IL3DV0）。
type CrossUnitBasis string

const (
	// CrossUnitBasisManifest 依据工程根的 i3-units.json 显式 unit → package 映射判定。
	CrossUnitBasisManifest CrossUnitBasis = "manifest"
	// CrossUnitBasisLegacy 既有工程缺少 i3-units.json，回退兼容启发式（Go i3/<unit> 与 Java 根包+历史白名单）。
	CrossUnitBasisLegacy CrossUnitBasis = "legacy"
	// CrossUnitBasisUnknown 映射损坏、空映射或包归属冲突等导致显式判定不可用。
	CrossUnitBasisUnknown CrossUnitBasis = "unknown"
)

// CrossUnitViolation 是一条结构化的跨单元违规记录：点名来源、引用包与目标单元。
type CrossUnitViolation struct {
	Source     string `json:"source"`
	Import     string `json:"import"`
	TargetUnit string `json:"targetUnit"`
	Internal   bool   `json:"internal,omitempty"`
	Message    string `json:"message"`
}

// CrossUnitReport 是一次跨单元校验的完整结论（Gitee #IL3DV0）。
//
// 与 CoverageReport 同一立场（宪法 II）：
//   - 只有依据有效显式映射（包含当前单元与其它单元）、扫描到源码且无违规时 OK() 为真；
//   - 缺失映射（旧工程兼容）、仅登记单单元、映射损坏或无源码可检时 Unknown=true 且 OK() 为假，
//     Note 写明判定依据与「判不了」原因，绝不默默判绿。
type CrossUnitReport struct {
	Basis        CrossUnitBasis       `json:"basis"`
	ManifestFile string               `json:"manifestFile,omitempty"`
	ScannedFiles int                  `json:"scannedFiles"`
	MappedUnits  int                  `json:"mappedUnits"`
	Unknown      bool                 `json:"unknown"`
	Violations   []CrossUnitViolation `json:"violations"`
	Note         string               `json:"note"`
}

// OK 只在「依据显式映射完整比对过、扫描到源码且无违规」时为真；判不了时恒为假。
func (r CrossUnitReport) OK() bool {
	return !r.Unknown && r.ScannedFiles > 0 && len(r.Violations) == 0
}

// Messages 返回排序后的违规说明列表，供错误提示与兼容调用方使用。
func (r CrossUnitReport) Messages() []string {
	if len(r.Violations) == 0 {
		return nil
	}
	out := make([]string, 0, len(r.Violations))
	for _, v := range r.Violations {
		out = append(out, v.Message)
	}
	return out
}

// BasisLabel 返回便于人读的判定依据标签。
func (r CrossUnitReport) BasisLabel() string {
	switch r.Basis {
	case CrossUnitBasisManifest:
		if r.ManifestFile != "" {
			return "工程级显式映射（" + r.ManifestFile + "）"
		}
		return "工程级显式映射"
	case CrossUnitBasisLegacy:
		return "兼容启发式（缺少 i3-units.json，沿用历史白名单）"
	default:
		if r.ManifestFile != "" {
			return "判不了（" + r.ManifestFile + " 无效或不可用）"
		}
		return "判不了（缺少可用的工程级映射）"
	}
}

// CrossUnitViolations 扫描生成出来的文件，返回跨单元引用的违规说明。
//
// 优先级（Gitee #IL3DV0）：
//  1. 若文件树中存在有效的 i3-units.json，按其中的 unit → package 与 shared 最长前缀匹配判定，
//     不再依赖历史包名白名单；
//  2. 若不存在 i3-units.json（既有无映射工程），回退到兼容启发式（Go `i3/<unit>` 与 Java 根包+历史白名单）；
//  3. 若 i3-units.json 存在但损坏/空/冲突，回退兼容启发式兜底并在 CheckCrossUnit 报告中标明判不了。
//
// 只按语言判：`.go` 只看 Go import，`.java` 只看 Java import。非源码文件（JSON、Markdown、Vue）一律不扫。
func CrossUnitViolations(self string, deps []domain.ADDependency, files map[string]string) []string {
	return CheckCrossUnit(self, deps, files).Messages()
}

// CheckCrossUnit 扫描文件树并返回带判定依据与「判不了」口径的完整报告（Gitee #IL3DV0）。
func CheckCrossUnit(self string, deps []domain.ADDependency, files map[string]string) CrossUnitReport {
	self = strings.TrimSpace(self)
	declared := declaredUnits(deps)
	rep := CrossUnitReport{Violations: []CrossUnitViolation{}}

	rawManifest, hasManifest := files[UnitPackageManifestFile]
	if hasManifest {
		manifest, err := ParseUnitPackageManifest(rawManifest)
		if err != nil {
			// 映射存在但损坏/冲突：绝不静默判绿，同时用兼容启发式兜底，避免已知形状的真违规漏过。
			rep.Basis = CrossUnitBasisUnknown
			rep.ManifestFile = UnitPackageManifestFile
			rep.Unknown = true
			rep.ScannedFiles, rep.Violations = scanFilesLegacy(self, declared, files)
			if len(rep.Violations) > 0 {
				rep.Note = fmt.Sprintf("工程级映射 %s 不可用（%s），按显式映射判不了；已回退兼容启发式扫描 %d 个源码文件并检出 %d 处违规",
					UnitPackageManifestFile, err.Error(), rep.ScannedFiles, len(rep.Violations))
			} else {
				rep.Note = fmt.Sprintf("工程级映射 %s 不可用（%s），按显式映射判不了（已回退兼容启发式扫描 %d 个源码文件，未发现已知形状违规，但不能判绿）",
					UnitPackageManifestFile, err.Error(), rep.ScannedFiles)
			}
			return rep
		}
		rep.Basis = CrossUnitBasisManifest
		rep.ManifestFile = UnitPackageManifestFile
		rep.MappedUnits = len(manifest.Units)
		if self == "" {
			self = manifest.Unit
		}
		_, selfMapped := manifest.Units[self]
		peerUnits := countPeerUnits(manifest, self)
		// 仅登记当前单个单元时，本单元与 shared 仍完全按映射放行（不靠白名单），
		// 仅对未落在当前根包下的遗留命名空间（Go i3/<unit>、未占用的 com.gzw.supervision.<unit>）做补充检查。
		allowLegacyGo := peerUnits == 0
		allowLegacyJavaBase := peerUnits == 0 &&
			!manifestCoversJavaRoot(manifest.Units[self], javaBaseRoot) &&
			!manifestCoversJavaRoot(manifest.Shared, javaBaseRoot)

		rep.ScannedFiles, rep.Violations = scanFilesWithManifest(self, declared, &manifest, allowLegacyGo, allowLegacyJavaBase, files)
		switch {
		case rep.ScannedFiles == 0:
			rep.Unknown = true
			rep.Note = fmt.Sprintf("依据工程级映射 %s（已登记 %d 个单元），但未扫描到 Go/Java 源码文件，跨单元引用判不了",
				UnitPackageManifestFile, rep.MappedUnits)
		case self == "":
			rep.Unknown = true
			rep.Note = fmt.Sprintf("依据工程级映射 %s（已登记 %d 个单元），但未指定当前单元标识，跨单元归属判不了",
				UnitPackageManifestFile, rep.MappedUnits)
		case !selfMapped:
			rep.Unknown = true
			if len(rep.Violations) > 0 {
				rep.Note = fmt.Sprintf("依据工程级映射 %s（已登记 %d 个单元，但缺少当前单元 %s 的映射），扫描 %d 个源码文件检出 %d 处跨单元违规；当前单元自身边界判不了",
					UnitPackageManifestFile, rep.MappedUnits, self, rep.ScannedFiles, len(rep.Violations))
			} else {
				rep.Note = fmt.Sprintf("依据工程级映射 %s（已登记 %d 个单元，但缺少当前单元 %s 的映射），扫描 %d 个源码文件未发现已登记单元违规；当前单元自身边界判不了",
					UnitPackageManifestFile, rep.MappedUnits, self, rep.ScannedFiles)
			}
		case peerUnits == 0:
			rep.Unknown = true
			if len(rep.Violations) > 0 {
				rep.Note = fmt.Sprintf("依据工程级映射 %s（仅登记当前单元 %s，未登记其它单元包映射），扫描 %d 个源码文件检出 %d 处违规；未登记的其它单元跨单元边界判不了",
					UnitPackageManifestFile, self, rep.ScannedFiles, len(rep.Violations))
			} else {
				rep.Note = fmt.Sprintf("依据工程级映射 %s（仅登记当前单元 %s，未登记其它单元包映射），本单元与已声明公共包不依赖白名单，扫描 %d 个源码文件未发现违规；因缺少其它单元包映射，跨单元边界判不了",
					UnitPackageManifestFile, self, rep.ScannedFiles)
			}
		default:
			rep.Unknown = false
			if len(rep.Violations) > 0 {
				rep.Note = fmt.Sprintf("依据工程级映射 %s（已登记 %d 个单元），扫描 %d 个源码文件检出 %d 处跨单元违规（不依赖包名白名单）",
					UnitPackageManifestFile, rep.MappedUnits, rep.ScannedFiles, len(rep.Violations))
			} else {
				rep.Note = fmt.Sprintf("依据工程级映射 %s（已登记 %d 个单元），扫描 %d 个源码文件，未发现跨单元违规（不依赖包名白名单）",
					UnitPackageManifestFile, rep.MappedUnits, rep.ScannedFiles)
			}
		}
		return rep
	}

	// 既有无映射工程：保持原兼容启发式（只认能判的形状，历史白名单保留兼容），
	// 同时明确标 Unknown=true 并在 Note 里写清依据与「判不了」，避免默默判绿。
	rep.Basis = CrossUnitBasisLegacy
	rep.Unknown = true
	rep.ScannedFiles, rep.Violations = scanFilesLegacy(self, declared, files)
	switch {
	case rep.ScannedFiles == 0:
		rep.Note = fmt.Sprintf("未找到工程级映射 %s，且未扫描到 Go/Java 源码文件，跨单元引用判不了", UnitPackageManifestFile)
	case len(rep.Violations) > 0:
		rep.Note = fmt.Sprintf("未找到工程级映射 %s，已回退兼容启发式（仅认 Go i3/<unit> 与 Java 根包+历史白名单形状），扫描 %d 个源码文件检出 %d 处跨单元违规；其余未识别包形状判不了",
			UnitPackageManifestFile, rep.ScannedFiles, len(rep.Violations))
	default:
		rep.Note = fmt.Sprintf("未找到工程级映射 %s，已回退兼容启发式（仅认 Go i3/<unit> 与 Java 根包+历史白名单形状），扫描 %d 个源码文件未发现已知形状违规；缺少显式 unit → package 映射，跨单元边界判不了",
			UnitPackageManifestFile, rep.ScannedFiles)
	}
	return rep
}

// CrossUnitADViolations 扫 AD 正文里写明的 import，返回跨单元引用的违规说明。
//
// 为什么连 AD 正文一起扫：Java 与 Go 的生成器都从 AD 派生代码，AD 里写死
// 「import 别的单元的内部包」等于把人要写的引用提前声明了；等代码落到树里
// 再拦就晚了一步（而且 Java 中性骨架并不原样抄 AD，树里根本看不到这行）。
// 判据与 CrossUnitViolations 完全同一套：声明过的依赖放行，内部包一律拦。
func CrossUnitADViolations(self string, deps []domain.ADDependency, adText string) []string {
	return CheckCrossUnitAD(self, deps, adText, nil).Messages()
}

// CheckCrossUnitAD 扫 AD 正文里的 import，若提供工程级映射则优先据此判定（Gitee #IL3DV0）。
func CheckCrossUnitAD(self string, deps []domain.ADDependency, adText string, manifest *UnitPackageManifest) CrossUnitReport {
	self = strings.TrimSpace(self)
	rep := CrossUnitReport{Violations: []CrossUnitViolation{}}
	if strings.TrimSpace(adText) == "" {
		if manifest != nil {
			rep.Basis = CrossUnitBasisManifest
			rep.ManifestFile = UnitPackageManifestFile
			rep.MappedUnits = len(manifest.Units)
			rep.Unknown = true
			rep.Note = "AD 正文为空，跨单元引用判不了"
			return rep
		}
		rep.Basis = CrossUnitBasisLegacy
		rep.Unknown = true
		rep.Note = fmt.Sprintf("AD 正文为空且无工程级映射 %s，跨单元引用判不了", UnitPackageManifestFile)
		return rep
	}

	declared := declaredUnits(deps)
	rep.ScannedFiles = 1
	if manifest != nil {
		norm, err := normalizeUnitPackageManifest(*manifest)
		if err != nil {
			rep.Basis = CrossUnitBasisUnknown
			rep.ManifestFile = UnitPackageManifestFile
			rep.Unknown = true
			rep.Violations = scanADLegacy(self, declared, adText)
			rep.Note = fmt.Sprintf("工程级映射 %s 不可用（%s），AD 正文按显式映射判不了；已回退兼容启发式扫描", UnitPackageManifestFile, err.Error())
			return rep
		}
		rep.Basis = CrossUnitBasisManifest
		rep.ManifestFile = UnitPackageManifestFile
		rep.MappedUnits = len(norm.Units)
		if self == "" {
			self = norm.Unit
		}
		_, selfMapped := norm.Units[self]
		peerUnits := countPeerUnits(norm, self)
		allowLegacyGo := peerUnits == 0
		allowLegacyJavaBase := peerUnits == 0 &&
			!manifestCoversJavaRoot(norm.Units[self], javaBaseRoot) &&
			!manifestCoversJavaRoot(norm.Shared, javaBaseRoot)

		var vs []CrossUnitViolation
		vs = append(vs, scanGoImportsWithManifest(self, declared, &norm, allowLegacyGo, "AD 正文", adText)...)
		vs = append(vs, scanJavaImportsWithManifest(self, declared, &norm, allowLegacyJavaBase, "AD 正文", adText)...)
		rep.Violations = sortAndDedupViolations(vs)
		if self == "" || !selfMapped || peerUnits == 0 {
			rep.Unknown = true
			rep.Note = fmt.Sprintf("依据工程级映射 %s（已登记 %d 个单元）扫描 AD 正文；因映射未覆盖全部同工程单元，未登记包边界判不了",
				UnitPackageManifestFile, rep.MappedUnits)
		} else if len(rep.Violations) > 0 {
			rep.Note = fmt.Sprintf("依据工程级映射 %s（已登记 %d 个单元）扫描 AD 正文，检出 %d 处跨单元违规（不依赖包名白名单）",
				UnitPackageManifestFile, rep.MappedUnits, len(rep.Violations))
		} else {
			rep.Note = fmt.Sprintf("依据工程级映射 %s（已登记 %d 个单元）扫描 AD 正文，未发现跨单元违规（不依赖包名白名单）",
				UnitPackageManifestFile, rep.MappedUnits)
		}
		return rep
	}

	rep.Basis = CrossUnitBasisLegacy
	rep.Unknown = true
	rep.Violations = scanADLegacy(self, declared, adText)
	if len(rep.Violations) > 0 {
		rep.Note = fmt.Sprintf("未提供工程级映射 %s，AD 正文已按兼容启发式检出 %d 处跨单元违规；其余未识别包形状判不了",
			UnitPackageManifestFile, len(rep.Violations))
	} else {
		rep.Note = fmt.Sprintf("未提供工程级映射 %s，AD 正文按兼容启发式未发现已知形状违规；缺少显式 unit → package 映射，跨单元边界判不了",
			UnitPackageManifestFile)
	}
	return rep
}

func scanADLegacy(self string, declared map[string]bool, adText string) []CrossUnitViolation {
	prefixes := []string{javaBaseRoot}
	if root, err := JavaRootPackage(self, adText); err == nil && root != javaBaseRoot {
		prefixes = append([]string{root}, prefixes...)
	}
	var out []CrossUnitViolation
	// AD 正文没有扩展名，两种语法都试：Go 只认显式的 import 语句，
	// Java 只认 import 声明——都不会把正文里的普通引号文本当成引用。
	out = append(out, scanGoImportsLegacy(self, declared, "AD 正文", adText)...)
	for _, prefix := range prefixes {
		out = append(out, scanJavaImportsLegacy(self, declared, prefix, "AD 正文", adText)...)
	}
	return sortAndDedupViolations(out)
}

func scanFilesLegacy(self string, declared map[string]bool, files map[string]string) (int, []CrossUnitViolation) {
	scanned := 0
	var out []CrossUnitViolation
	for _, path := range sortedFilePaths(files) {
		body := files[path]
		switch {
		case strings.HasSuffix(path, ".go"):
			scanned++
			out = append(out, scanGoImportsLegacy(self, declared, path, stripBlockComments(body, true))...)
		case strings.HasSuffix(path, ".java"):
			scanned++
			clean := stripBlockComments(body, false)
			// Java 的包根可以由 AD 指定（如 org.qa.archives），按文件自己的
			// package 声明推前缀，不写死默认包根——否则换了根包的工程扫不到跨单元引用。
			out = append(out, scanJavaImportsLegacy(self, declared, javaPackageRoot(clean), path, clean)...)
		}
	}
	return scanned, sortAndDedupViolations(out)
}

func scanFilesWithManifest(self string, declared map[string]bool, manifest *UnitPackageManifest, allowLegacyGo, allowLegacyJavaBase bool, files map[string]string) (int, []CrossUnitViolation) {
	scanned := 0
	var out []CrossUnitViolation
	for _, path := range sortedFilePaths(files) {
		body := files[path]
		switch {
		case strings.HasSuffix(path, ".go"):
			scanned++
			out = append(out, scanGoImportsWithManifest(self, declared, manifest, allowLegacyGo, path, stripBlockComments(body, true))...)
		case strings.HasSuffix(path, ".java"):
			scanned++
			out = append(out, scanJavaImportsWithManifest(self, declared, manifest, allowLegacyJavaBase, path, stripBlockComments(body, false))...)
		}
	}
	return scanned, sortAndDedupViolations(out)
}

// stripBlockComments 剥离 Go / Java 源码中的 /* ... */ 块注释，保留换行，跳过字符串字面量。
// 避免块注释里被注释掉的 import 触发误报。
func stripBlockComments(body string, goRawString bool) string {
	if !strings.Contains(body, "/*") {
		return body
	}
	out := make([]byte, len(body))
	copy(out, body)
	for i := 0; i < len(body); {
		switch {
		case body[i] == '"':
			i++
			for i < len(body) {
				if body[i] == '\\' && i+1 < len(body) {
					i += 2
					continue
				}
				if body[i] == '"' {
					i++
					break
				}
				i++
			}
		case body[i] == '\'':
			// 跳过 Go rune / Java char 字面量（例如 '"'），避免单引号里的双引号打乱字符串状态。
			i++
			for i < len(body) && body[i] != '\n' {
				if body[i] == '\\' && i+1 < len(body) {
					i += 2
					continue
				}
				if body[i] == '\'' {
					i++
					break
				}
				i++
			}
		case goRawString && body[i] == '`':
			i++
			for i < len(body) && body[i] != '`' {
				i++
			}
			if i < len(body) {
				i++
			}
		case body[i] == '/' && i+1 < len(body) && body[i+1] == '/':
			for i < len(body) && body[i] != '\n' {
				i++
			}
		case body[i] == '/' && i+1 < len(body) && body[i+1] == '*':
			end := strings.Index(body[i+2:], "*/")
			if end < 0 {
				return string(out)
			}
			limit := i + 2 + end + 2
			for j := i; j < limit; j++ {
				if out[j] != '\n' {
					out[j] = ' '
				}
			}
			i = limit
		default:
			i++
		}
	}
	return string(out)
}

type manifestMatchKind int

const (
	manifestMatchNone manifestMatchKind = iota
	manifestMatchShared
	manifestMatchUnit
)

type manifestMatch struct {
	kind    manifestMatchKind
	unit    string
	pkg     string
	subpath string
}

// resolveManifestImport 按最长包前缀把一条 import 归属到「公共包」「某单元」或「未登记」。
//
// 必须做边界匹配（Go 按 `/`、Java 按 `.`）并取最长前缀：
//   - 防止 `i3/fee` 误伤 `i3/feedback/api`，或 `org.qa.fee` 误伤 `org.qa.feedback.Foo`；
//   - 多单元共享父根包时（如单元 A 占 `org.qa`，单元 B 占 `org.qa.b`，公共包占 `org.qa.audit`），
//     最长前缀确保更具体的子包优先命中自己的归属。
func resolveManifestImport(manifest *UnitPackageManifest, imp, sep string) manifestMatch {
	if manifest == nil || imp == "" {
		return manifestMatch{}
	}
	best := manifestMatch{}
	better := func(pkg string) bool { return len(pkg) > len(best.pkg) }

	for _, pkg := range manifest.Shared {
		if sub, ok := matchPackagePrefix(imp, pkg, sep); ok && better(pkg) {
			best = manifestMatch{kind: manifestMatchShared, pkg: pkg, subpath: sub}
		}
	}
	for unit, pkgs := range manifest.Units {
		for _, pkg := range pkgs {
			if sub, ok := matchPackagePrefix(imp, pkg, sep); ok && better(pkg) {
				best = manifestMatch{kind: manifestMatchUnit, unit: unit, pkg: pkg, subpath: sub}
			}
		}
	}
	return best
}

func matchPackagePrefix(imp, pkg, sep string) (string, bool) {
	if pkg == "" || imp == "" {
		return "", false
	}
	if imp == pkg {
		return "", true
	}
	if rest, ok := strings.CutPrefix(imp, pkg+sep); ok {
		return rest, true
	}
	return "", false
}

func isInternalSubpath(subpath, sep string) bool {
	if subpath == "" {
		return false
	}
	for _, seg := range strings.Split(subpath, sep) {
		if seg == "internal" {
			return true
		}
	}
	return false
}

func countPeerUnits(m UnitPackageManifest, self string) int {
	n := 0
	for u := range m.Units {
		if u != self {
			n++
		}
	}
	return n
}

func manifestCoversJavaRoot(pkgs []string, root string) bool {
	for _, p := range pkgs {
		if p == root || strings.HasPrefix(p, root+".") || strings.HasPrefix(root, p+".") {
			return true
		}
	}
	return false
}

// extractGoImports 扫 Go 源码（或 AD 正文）里的 import 语句。
//
// 只认 import 语句与 import 块里的路径：不在 import 上下文里出现的引号文本
// （字符串字面量、JSON、注释）一律不当引用——那正是误报的来源。
func extractGoImports(body string) []string {
	var out []string
	inBlock := false
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "//") {
			continue
		}
		if !inBlock && strings.HasPrefix(trimmed, "import (") {
			rest := strings.TrimSpace(strings.TrimPrefix(trimmed, "import ("))
			if before, ok := strings.CutSuffix(rest, ")"); ok {
				if imp, ok := quotedPath(before); ok {
					out = append(out, imp)
				}
				continue
			}
			inBlock = true
			if rest != "" && !strings.HasPrefix(rest, "//") {
				if imp, ok := quotedPath(rest); ok {
					out = append(out, imp)
				}
			}
			continue
		}
		if inBlock && strings.HasPrefix(trimmed, ")") {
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
		// 去掉行尾注释再取路径，避免注释里的引号被当成包名。
		if idx := strings.Index(spec, "//"); idx >= 0 {
			spec = strings.TrimSpace(spec[:idx])
		}
		if imp, ok := quotedPath(spec); ok {
			out = append(out, imp)
		}
	}
	return out
}

func scanGoImportsWithManifest(self string, declared map[string]bool, manifest *UnitPackageManifest, allowLegacyGo bool, label, body string) []CrossUnitViolation {
	var out []CrossUnitViolation
	for _, imp := range extractGoImports(body) {
		m := resolveManifestImport(manifest, imp, "/")
		switch m.kind {
		case manifestMatchShared:
			continue
		case manifestMatchUnit:
			if m.unit == self {
				continue
			}
			if isInternalSubpath(m.subpath, "/") {
				out = append(out, CrossUnitViolation{
					Source: label, Import: imp, TargetUnit: m.unit, Internal: true,
					Message: label + "：直接引用了单元 " + m.unit + " 的内部包 " + imp + "；跨单元只能经契约声明的 API 或事件",
				})
				continue
			}
			if !declared[m.unit] {
				out = append(out, CrossUnitViolation{
					Source: label, Import: imp, TargetUnit: m.unit,
					Message: label + "：引用了单元 " + m.unit + " 的包 " + imp + "，但契约没有声明这条依赖",
				})
			}
		case manifestMatchNone:
			if allowLegacyGo {
				if v, ok := legacyGoViolation(self, declared, label, imp); ok {
					out = append(out, v)
				}
			}
		}
	}
	return out
}

func scanGoImportsLegacy(self string, declared map[string]bool, label, body string) []CrossUnitViolation {
	var out []CrossUnitViolation
	for _, imp := range extractGoImports(body) {
		if v, ok := legacyGoViolation(self, declared, label, imp); ok {
			out = append(out, v)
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

// parseJavaImport 从一行 Java 源码（或 AD 代码块）中取出 import 目标全名。
// 支持 `import a.b.C;`、`import static a.b.C.m;`、`import a.b.*;`、制表符与行尾注释。
func parseJavaImport(line string) string {
	trimmed := strings.TrimSpace(line)
	if len(trimmed) <= len("import") || !strings.HasPrefix(trimmed, "import") || (trimmed[len("import")] != ' ' && trimmed[len("import")] != '\t') {
		return ""
	}
	rest := strings.TrimSpace(trimmed[len("import"):])
	if len(rest) > len("static") && strings.HasPrefix(rest, "static") && (rest[len("static")] == ' ' || rest[len("static")] == '\t') {
		rest = strings.TrimSpace(rest[len("static"):])
	}
	if idx := strings.Index(rest, "//"); idx >= 0 {
		rest = strings.TrimSpace(rest[:idx])
	}
	if before, _, ok := strings.Cut(rest, ";"); ok {
		rest = strings.TrimSpace(before)
	}
	// 排除散文句子（如 "import 别的单元的内部包"）：合法 Java import 不含空白与引号，且至少含一个 `.`。
	if rest == "" || !strings.Contains(rest, ".") || strings.ContainsAny(rest, " \t\"'()[]{}") {
		return ""
	}
	return rest
}

func scanJavaImportsWithManifest(self string, declared map[string]bool, manifest *UnitPackageManifest, allowLegacyJavaBase bool, label, body string) []CrossUnitViolation {
	var out []CrossUnitViolation
	for _, line := range strings.Split(body, "\n") {
		imp := parseJavaImport(line)
		if imp == "" {
			continue
		}
		m := resolveManifestImport(manifest, imp, ".")
		switch m.kind {
		case manifestMatchShared:
			continue
		case manifestMatchUnit:
			if m.unit == self {
				continue
			}
			if isInternalSubpath(m.subpath, ".") {
				out = append(out, CrossUnitViolation{
					Source: label, Import: imp, TargetUnit: m.unit, Internal: true,
					Message: label + "：直接引用了单元 " + m.unit + " 的内部包 " + imp + "；跨单元只能经契约声明的 API 或事件",
				})
				continue
			}
			if !declared[m.unit] {
				out = append(out, CrossUnitViolation{
					Source: label, Import: imp, TargetUnit: m.unit,
					Message: label + "：引用了单元 " + m.unit + " 的 Java 包 " + imp + "，但契约没有声明这条依赖；跨单元只能经契约声明的 API 或事件",
				})
			}
		case manifestMatchNone:
			if allowLegacyJavaBase {
				if v, ok := legacyJavaViolation(self, declared, javaBaseRoot, label, imp); ok {
					out = append(out, v)
				}
			}
		}
	}
	return out
}

// scanJavaImportsLegacy 是无映射既有工程的兼容扫描：按文件根包与历史白名单判定。
func scanJavaImportsLegacy(self string, declared map[string]bool, prefix, label, body string) []CrossUnitViolation {
	var out []CrossUnitViolation
	for _, line := range strings.Split(body, "\n") {
		imp := parseJavaImport(line)
		if imp == "" {
			continue
		}
		if v, ok := legacyJavaViolation(self, declared, prefix, label, imp); ok {
			out = append(out, v)
		}
	}
	return out
}

func legacyJavaViolation(self string, declared map[string]bool, prefix, label, imp string) (CrossUnitViolation, bool) {
	if prefix == "" {
		prefix = javaBaseRoot
	}
	if !strings.HasPrefix(imp, prefix+".") {
		return CrossUnitViolation{}, false
	}
	parts := strings.Split(strings.TrimPrefix(imp, prefix+"."), ".")
	if len(parts) < 2 {
		return CrossUnitViolation{}, false
	}
	// 无映射既有工程的兼容兜底：保留历史公共包白名单，有 i3-units.json 时不再走这里。
	if javaSharedPackage(parts[0]) {
		return CrossUnitViolation{}, false
	}
	unit := parts[0]
	if unit == "" || unit == self {
		return CrossUnitViolation{}, false
	}
	subpath := strings.Join(parts[1:], ".")
	if isInternalSubpath(subpath, ".") {
		return CrossUnitViolation{
			Source: label, Import: imp, TargetUnit: unit, Internal: true,
			Message: label + "：直接引用了单元 " + unit + " 的内部包 " + imp + "；跨单元只能经契约声明的 API 或事件",
		}, true
	}
	if !declared[unit] {
		return CrossUnitViolation{
			Source: label, Import: imp, TargetUnit: unit,
			Message: label + "：引用了单元 " + unit + " 的 Java 包 " + imp + "，但契约没有声明这条依赖；跨单元只能经契约声明的 API 或事件",
		}, true
	}
	return CrossUnitViolation{}, false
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

// legacyGoViolation 判一条 Go import 路径是不是 i3/<unit>/... 形状的跨单元引用。
func legacyGoViolation(self string, declared map[string]bool, label, imp string) (CrossUnitViolation, bool) {
	imp = strings.TrimSpace(imp)
	if imp == "" || !strings.Contains(imp, "/") {
		return CrossUnitViolation{}, false
	}
	// Go 模块路径形如 i3/<unit>/...；不是这条形状的（标准库、第三方包）不归兼容启发式判。
	parts := strings.Split(imp, "/")
	if parts[0] != "i3" || len(parts) < 2 {
		return CrossUnitViolation{}, false
	}
	unit := parts[1]
	if unit == "" || unit == self {
		return CrossUnitViolation{}, false
	}
	rest := strings.Join(parts[2:], "/")
	if isInternalSubpath(rest, "/") {
		return CrossUnitViolation{
			Source: label, Import: imp, TargetUnit: unit, Internal: true,
			Message: label + "：直接引用了单元 " + unit + " 的内部包 " + imp + "；跨单元只能经契约声明的 API 或事件",
		}, true
	}
	if !declared[unit] {
		return CrossUnitViolation{
			Source: label, Import: imp, TargetUnit: unit,
			Message: label + "：引用了单元 " + unit + " 的包 " + imp + "，但契约没有声明这条依赖",
		}, true
	}
	return CrossUnitViolation{}, false
}

func sortAndDedupViolations(in []CrossUnitViolation) []CrossUnitViolation {
	if len(in) == 0 {
		return []CrossUnitViolation{}
	}
	seen := make(map[string]bool, len(in))
	out := make([]CrossUnitViolation, 0, len(in))
	for _, v := range in {
		if seen[v.Message] {
			continue
		}
		seen[v.Message] = true
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Message < out[j].Message
	})
	return out
}

// javaPackageRoot 取文件自己的 Java 包根（去掉末尾已知分层/兼容公共包段后的公共前缀）。
//
// com.gzw.supervision.fee.domain 与 org.qa.archives.fee.api 两种写法都要认：
// 仅用于无 i3-units.json 的既有工程兼容路径。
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

// javaSharedPackage 是无映射既有工程兼容用的历史分层与公共包白名单。
//
// 新工程一律走 i3-units.json 显式映射，不再往这里追加包名（Gitee #IL3DV0）。
func javaSharedPackage(part string) bool {
	switch part {
	case "domain", "application", "interfaces", "infrastructure", "common", "invest", "runtime",
		"rest", "events", "memory", "api", "service", "controller", "dto", "mapper", "repository", "event":
		return true
	}
	return false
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

// ApplyCrossUnitNote 把跨单元引用校验的判定依据与结论写进生成产物的说明里（Gitee #IL3DV0）。
//
// 依据必须可追溯（显式映射 i3-units.json / 兼容启发式 / 判不了），
// 缺映射或仅单单元映射时明确写「判不了」，避免默默看起来像已通过。
func ApplyCrossUnitNote(files map[string]string, rep CrossUnitReport) {
	if files == nil {
		return
	}
	var b strings.Builder
	b.WriteString("## 跨单元引用校验\n\n")
	fmt.Fprintf(&b, "- 判定依据：%s\n", rep.BasisLabel())
	switch {
	case len(rep.Violations) > 0:
		fmt.Fprintf(&b, "- 结论：发现 %d 处跨单元违规\n", len(rep.Violations))
	case rep.Unknown:
		b.WriteString("- 结论：判不了\n")
	default:
		b.WriteString("- 结论：未发现跨单元违规\n")
	}
	b.WriteString("- 说明：" + rep.Note + "\n")
	if len(rep.Violations) > 0 {
		b.WriteString("\n违规逐条：\n\n")
		for _, v := range rep.Violations {
			fmt.Fprintf(&b, "- %s\n", v.Message)
		}
	}
	if readme, ok := files["README.md"]; ok {
		files["README.md"] = readme + "\n" + b.String()
		return
	}
	files["README.cross-unit.md"] = "# 交付说明\n\n" + b.String()
}
