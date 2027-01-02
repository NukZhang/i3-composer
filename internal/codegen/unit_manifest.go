package codegen

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
)

// UnitPackageManifestFile 是工程级「单元 → 包路径」显式映射的文件名（Gitee #IL3DV0）。
//
// 放在工程根目录（与 ad-contract.json 同级）：生成器落盘、跨单元校验与评审共用
// 这一份显式事实，不再靠硬编码的包名白名单去猜「哪段包名是公共模块、哪段是别的单元」。
const UnitPackageManifestFile = "i3-units.json"

// UnitPackageManifest 记录工程级的「单元 id → 包路径前缀」显式映射（Gitee #IL3DV0）。
//
// 为什么不只写当前单元自己的包：多单元共享同一个根包时（例如 V4/V5 的 pbc.modules.*
// 或企业统一根包 org.qa.archives.*），只有把各单元各自归属哪些包写明，跨单元判定
// 才能既不误报新增的公共模块（如 audit / telemetry），又能准确拦下真引用别的单元包。
type UnitPackageManifest struct {
	SchemaVersion int `json:"schemaVersion"`
	// Unit 是本工程所属的当前交付单元 id（单单元工程写入；多单元共享清单时可省略）。
	Unit string `json:"unit,omitempty"`
	// Units 是「单元 id → 该单元拥有的包路径前缀列表」的显式映射。
	// Go 写模块/包路径（如 "i3/fee"、"github.com/acme/billing"），
	// Java 写包前缀（如 "org.qa.archives.archive"、"pbc.modules.supplier"）。
	Units map[string][]string `json:"units"`
	// Shared 是显式声明的工程级公共包前缀（可选）。
	// 当某个单元占了较宽的根包、但根包下存在公共子包时，Shared 中更长的前缀优先判为公共包。
	Shared []string `json:"shared,omitempty"`
}

// ParseUnitPackageManifest 解析并校验工程级 i3-units.json。
//
// 校验不通过（非法 JSON、空映射、不支持的版本、包归属冲突）必须显式返回错误，
// 调用方据此标「判不了」或拒绝覆盖，绝不静默丢弃损坏的映射。
func ParseUnitPackageManifest(raw string) (UnitPackageManifest, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return UnitPackageManifest{}, fmt.Errorf("%s 内容为空", UnitPackageManifestFile)
	}
	var m UnitPackageManifest
	dec := json.NewDecoder(strings.NewReader(trimmed))
	if err := dec.Decode(&m); err != nil {
		return UnitPackageManifest{}, fmt.Errorf("%s 不是合法 JSON：%w", UnitPackageManifestFile, err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return UnitPackageManifest{}, fmt.Errorf("%s 只能包含一个 JSON 对象", UnitPackageManifestFile)
	}
	return normalizeUnitPackageManifest(m)
}

func normalizeUnitPackageManifest(m UnitPackageManifest) (UnitPackageManifest, error) {
	if m.SchemaVersion != 0 && m.SchemaVersion != 1 {
		return UnitPackageManifest{}, fmt.Errorf("%s 不支持的 schemaVersion：%d", UnitPackageManifestFile, m.SchemaVersion)
	}
	if len(m.Units) == 0 {
		return UnitPackageManifest{}, fmt.Errorf("%s 未声明任何 unit → package 映射", UnitPackageManifestFile)
	}
	norm := UnitPackageManifest{
		SchemaVersion: 1,
		Unit:          strings.TrimSpace(m.Unit),
		Units:         make(map[string][]string, len(m.Units)),
	}
	// 按确定顺序校验并合并：即便原 JSON 出现空白差异，报错和输出字节也完全稳定。
	rawUnits := make([]string, 0, len(m.Units))
	for u := range m.Units {
		rawUnits = append(rawUnits, u)
	}
	sort.Strings(rawUnits)

	owner := map[string]string{}
	for _, rawUnit := range rawUnits {
		unit := strings.TrimSpace(rawUnit)
		if unit == "" {
			return UnitPackageManifest{}, fmt.Errorf("%s 包含空的单元标识", UnitPackageManifestFile)
		}
		pkgs, err := cleanPackages(m.Units[rawUnit])
		if err != nil {
			return UnitPackageManifest{}, fmt.Errorf("%s 中单元 %s %w", UnitPackageManifestFile, unit, err)
		}
		if len(pkgs) == 0 {
			return UnitPackageManifest{}, fmt.Errorf("%s 中单元 %s 未声明有效包路径", UnitPackageManifestFile, unit)
		}
		// 合并 trim 后同名的单元键，并检测跨单元同包冲突。
		existing := norm.Units[unit]
		for _, pkg := range pkgs {
			if prev, taken := owner[pkg]; taken && prev != unit {
				return UnitPackageManifest{}, fmt.Errorf("%s 包归属冲突：包路径 %s 同时归属单元 %s 与 %s", UnitPackageManifestFile, pkg, prev, unit)
			}
			owner[pkg] = unit
			existing = append(existing, pkg)
		}
		norm.Units[unit] = uniqueSorted(existing)
	}

	shared, err := cleanPackages(m.Shared)
	if err != nil {
		return UnitPackageManifest{}, fmt.Errorf("%s 的 shared %w", UnitPackageManifestFile, err)
	}
	for _, pkg := range shared {
		if prev, taken := owner[pkg]; taken {
			return UnitPackageManifest{}, fmt.Errorf("%s 包归属冲突：包路径 %s 同时声明为单元 %s 与公共包", UnitPackageManifestFile, pkg, prev)
		}
	}
	if len(shared) > 0 {
		norm.Shared = shared
	}
	return norm, nil
}

// RenderUnitPackageManifest 把映射编码为确定性 JSON（键与切片均有序，digest 可复算）。
func RenderUnitPackageManifest(m UnitPackageManifest) (string, error) {
	norm, err := normalizeUnitPackageManifest(m)
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(norm); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// BuildUnitPackageManifest 从本次生成的文件树推导工程级 unit → package 映射，
// 并保留既有基线（或已有映射）里登记的其它单元与公共包。
//
// 之所以从生成树里的真实包声明推导、而不是只按 unitID 猜：
//   - V4 / V5 的业务包是 pbc.modules.<entity>，与单元 id 无关；
//   - 遗留模板迁移可能保留 com.gzw.supervision；
//   - 多单元仓库已有其它单元的映射，生成单个单元时不能把同工程其它单元的登记抹掉。
func BuildUnitPackageManifest(spec Spec, files map[string]string, existing map[string]string) (UnitPackageManifest, error) {
	var base UnitPackageManifest
	hasBase := false
	rawBase := ""
	if files != nil && strings.TrimSpace(files[UnitPackageManifestFile]) != "" {
		rawBase = files[UnitPackageManifestFile]
	} else if existing != nil && strings.TrimSpace(existing[UnitPackageManifestFile]) != "" {
		rawBase = existing[UnitPackageManifestFile]
	}
	if rawBase != "" {
		parsed, err := ParseUnitPackageManifest(rawBase)
		if err != nil {
			return UnitPackageManifest{}, err
		}
		base = parsed
		hasBase = true
	}

	self := strings.TrimSpace(spec.UnitID)
	if self == "" && hasBase {
		self = base.Unit
	}

	out := UnitPackageManifest{
		SchemaVersion: 1,
		Unit:          self,
		Units:         map[string][]string{},
	}
	peerOwned := map[string]bool{}
	sharedSet := map[string]bool{}
	if hasBase {
		for u, pkgs := range base.Units {
			copied := append([]string(nil), pkgs...)
			out.Units[u] = copied
			if u != self {
				for _, p := range copied {
					peerOwned[p] = true
				}
			}
		}
		for _, p := range base.Shared {
			sharedSet[p] = true
		}
	}

	discoveredSelf, discoveredShared := discoverUnitPackages(self, spec.ADText, files, peerOwned)
	if self != "" {
		merged := append([]string(nil), out.Units[self]...)
		for _, p := range discoveredSelf {
			if peerOwned[p] || sharedSet[p] {
				continue
			}
			merged = append(merged, p)
		}
		merged = uniqueSorted(merged)
		if len(merged) > 0 {
			out.Units[self] = merged
		}
	}

	// 只把不与任何单元完全重名的发现结果并入 shared。
	allUnitPkgs := map[string]bool{}
	for _, pkgs := range out.Units {
		for _, p := range pkgs {
			allUnitPkgs[p] = true
		}
	}
	for _, p := range discoveredShared {
		if !allUnitPkgs[p] {
			sharedSet[p] = true
		}
	}
	if len(sharedSet) > 0 {
		out.Shared = sortedSetKeys(sharedSet)
	}
	return normalizeUnitPackageManifest(out)
}

// ApplyUnitPackageManifest 为生成产物落盘 i3-units.json。
//
// 仅在存在当前单元标识或既有映射时写入；写盘走确定性格式，便于内容寻址与回执校验。
func ApplyUnitPackageManifest(spec Spec, files map[string]string, existing map[string]string) error {
	if files == nil {
		return nil
	}
	hasExisting := strings.TrimSpace(files[UnitPackageManifestFile]) != "" ||
		(existing != nil && strings.TrimSpace(existing[UnitPackageManifestFile]) != "")
	if strings.TrimSpace(spec.UnitID) == "" && !hasExisting {
		return nil
	}
	manifest, err := BuildUnitPackageManifest(spec, files, existing)
	if err != nil {
		return err
	}
	rendered, err := RenderUnitPackageManifest(manifest)
	if err != nil {
		return err
	}
	files[UnitPackageManifestFile] = rendered
	return nil
}

// discoverUnitPackages 从生成树的真实声明（go.mod / V4-V5 pbc.modules / Application.java / AD 根包）
// 收集当前单元拥有的包路径与工程级公共包。
func discoverUnitPackages(self, adText string, files map[string]string, peerOwned map[string]bool) (selfPkgs []string, sharedPkgs []string) {
	if mod := goModulePath(files["go.mod"]); mod != "" {
		selfPkgs = append(selfPkgs, mod)
	}

	if isV4V5PBCProject(files) {
		mods := map[string]bool{}
		for _, path := range sortedFilePaths(files) {
			if !strings.HasSuffix(path, ".java") {
				continue
			}
			const modPrefix = "backend/src/main/java/pbc/modules/"
			if rest, ok := strings.CutPrefix(path, modPrefix); ok {
				if seg, _, hasSlash := strings.Cut(rest, "/"); hasSlash && seg != "" {
					pkg := "pbc.modules." + seg
					if !peerOwned[pkg] {
						mods[pkg] = true
					}
				}
				continue
			}
			if strings.HasPrefix(path, "backend/src/main/java/pbc/infrastructure/") {
				sharedPkgs = append(sharedPkgs, "pbc.infrastructure")
			} else if strings.HasPrefix(path, "backend/src/main/java/pbc/shared/") {
				sharedPkgs = append(sharedPkgs, "pbc.shared")
			}
		}
		selfPkgs = append(selfPkgs, sortedSetKeys(mods)...)
	}
	if len(selfPkgs) == 0 && hasJavaSourceFiles(files) {
		if root := discoverJavaEntryRoot(files); root != "" && !peerOwned[root] {
			selfPkgs = append(selfPkgs, root)
		} else if root, err := JavaRootPackage(self, adText); err == nil && root != "" && !peerOwned[root] {
			selfPkgs = append(selfPkgs, root)
		} else if root := discoverJavaFallbackRoot(files); root != "" && !peerOwned[root] {
			selfPkgs = append(selfPkgs, root)
		}
	}

	if len(selfPkgs) == 0 && self != "" {
		decision := domain.ResolveUnitStack(domain.StackResolveInput{
			ADText:        adText,
			ExistingFiles: files,
		})
		if decision.Stack == domain.UnitStackJavaVue {
			if root, err := JavaRootPackage(self, adText); err == nil && root != "" {
				selfPkgs = append(selfPkgs, root)
			}
		} else {
			selfPkgs = append(selfPkgs, "i3/"+self)
		}
	}
	return uniqueSorted(selfPkgs), uniqueSorted(sharedPkgs)
}

func goModulePath(goMod string) string {
	for _, line := range strings.Split(goMod, "\n") {
		trimmed := strings.TrimSpace(line)
		if rest, ok := strings.CutPrefix(trimmed, "module "); ok {
			if idx := strings.Index(rest, "//"); idx >= 0 {
				rest = rest[:idx]
			}
			return normalizePackagePrefix(strings.Trim(strings.TrimSpace(rest), `"`))
		}
	}
	return ""
}

func isV4V5PBCProject(files map[string]string) bool {
	if strings.TrimSpace(files["pbc.yaml"]) != "" {
		return true
	}
	for path := range files {
		if strings.HasPrefix(path, "backend/src/main/java/pbc/modules/") {
			return true
		}
	}
	return false
}

func hasJavaSourceFiles(files map[string]string) bool {
	for path := range files {
		if strings.HasSuffix(path, ".java") {
			return true
		}
	}
	return false
}

// discoverJavaEntryRoot 从 Spring Boot 入口类（Application.java / SupervisionApplication.java）
// 的 package 声明读取真实根包，避免把夹带在其它目录下的测试/泄漏文件误认成当前单元根包。
func discoverJavaEntryRoot(files map[string]string) string {
	for _, path := range sortedFilePaths(files) {
		if !strings.HasPrefix(path, javaSourceDir) {
			continue
		}
		if strings.HasSuffix(path, "/Application.java") || strings.HasSuffix(path, "/SupervisionApplication.java") {
			if pkg := javaDeclaredPackage(files[path]); pkg != "" {
				return pkg
			}
		}
	}
	return ""
}

func discoverJavaFallbackRoot(files map[string]string) string {
	for _, path := range sortedFilePaths(files) {
		if !strings.HasPrefix(path, javaSourceDir) || !strings.HasSuffix(path, ".java") {
			continue
		}
		if root := javaPackageRoot(files[path]); root != "" {
			return root
		}
	}
	return ""
}

func javaDeclaredPackage(body string) string {
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "package ") {
			continue
		}
		rest := strings.TrimSpace(strings.TrimPrefix(trimmed, "package "))
		if idx := strings.Index(rest, "//"); idx >= 0 {
			rest = strings.TrimSpace(rest[:idx])
		}
		if before, _, ok := strings.Cut(rest, ";"); ok {
			rest = strings.TrimSpace(before)
		}
		return normalizePackagePrefix(rest)
	}
	return ""
}

func normalizePackagePrefix(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.TrimRight(s, "./")
	return strings.TrimSpace(s)
}

func cleanPackages(in []string) ([]string, error) {
	out := make([]string, 0, len(in))
	for _, raw := range in {
		p := normalizePackagePrefix(raw)
		if p == "" {
			continue
		}
		if strings.ContainsAny(p, " \t\r\n") {
			return nil, fmt.Errorf("包含非法包路径 %q", raw)
		}
		out = append(out, p)
	}
	return uniqueSorted(out), nil
}

func uniqueSorted(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

func sortedSetKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
