package domain

import (
	"path"
	"regexp"
	"slices"
	"strings"
)

// 全仓唯一权威技术栈与数据库方言解析内核（Gitee #IL7NPK）。
//
// 为什么把所有栈判定收敛到 domain 一处：过去 codegen、pipeline、wf、bff 各自维护了五套
// 关键词与兜底逻辑，不仅漏判「Go HTTP 服务」「后端 Go」等常见中英文表述，还会在默认栈
// 从 Go 切到企业标准 Java V5 时让存量含 go.mod 的单元被不同环节互相打架。统一为 P0→P4
// 五级优先级后，生成、Workflow 存量保护、AI 整改、评审提示与页面展示共用同一口径。

const (
	UnitStackJavaVue    = "java_vue"
	UnitStackGo         = "go"
	UnitStackTypeScript = "typescript"
	UnitStackPython     = "python"

	DBDialectPostgreSQL = "postgresql"
	DBDialectMySQL      = "mysql"

	StackSourceLegacyProfile = "legacy_profile"
	StackSourceExecutionPlan = "execution_plan"
	StackSourceADExplicit    = "ad_explicit"
	StackSourceExistingRepo  = "existing_repo"
	StackSourceDefaultJava   = "default_java"
)

// StackResolveInput 汇聚判定单元技术栈所需的全部事实。
type StackResolveInput struct {
	Profile              string
	DemoBilling          bool
	ExecutionPlan        *ExecutionPlan
	ADText               string
	ADContract           *ADContract
	ExistingFiles        map[string]string
	ExistingFilePaths    []string
	ExistingIsGoScaffold bool
}

// StackDecision 是五级优先级解析后的确定性结论。
type StackDecision struct {
	Stack        string   `json:"stack"`
	Source       string   `json:"source"`
	Declared     []string `json:"declared,omitempty"`
	FrontendHint string   `json:"frontendHint,omitempty"`
	Unsupported  bool     `json:"unsupported,omitempty"`
}

// ExplicitADStack 描述从 AD 正文显式提取出的技术栈声明。
type ExplicitADStack struct {
	Stack        string
	Declared     []string
	FrontendHint string
	Unsupported  bool
}

var (
	// Java 显式声明：使用 \b 避免命中 JavaScript；覆盖 Spring Boot / Java / JDK / Maven / MyBatis / i3-pbc。
	adExplicitJavaRe      = regexp.MustCompile(`(?i)spring\s*boot|springboot|\bjava(?:\s*(?:8|11|17|21))?\b|\bjdk\s*(?:8|11|17|21)\b|\bmaven\b|\bmybatis(?:-plus)?\b|\bi3-pbc\b|\bquarkus\b|\bmicronaut\b`)
	adExplicitSpringRe    = regexp.MustCompile(`(?i)spring\s*boot|springboot`)
	adExplicitBackendGoRe = regexp.MustCompile(`(?i)(?:后端|服务端|服务侧)\s*(?:采用|使用|基于|为|是|[：:])?\s*(?:golang|go)(?:[^a-z0-9_]|$)`)
	// Go 显式声明：覆盖中文与英文技术短语，严格避免命中 GinCode / Django / MongoDB / logo / go to。
	// 注意 RE2 中 \b 仅识别 ASCII 词字符，中文词尾不得追加 \b。
	adExplicitGoRe = regexp.MustCompile(
		`(?i)\bgolang\b|` +
			`\bgo\s+1\.\d+|` +
			`\bgo\s*(?:语言|服务|单模块|微服务|后端|标准库|工程|模块|应用|接口)|` +
			`\bgo\s+(?:http|gin|echo|fiber|chi|grpc|rest|api)\b|` +
			`(?:后端|服务端|采用|使用|基于|语言|技术栈|开发语言|实现语言|主语言)\s*[：:为是]?\s*go(?:[^a-z0-9_]|$)|` +
			`\bgo\s*[+＋/]\s*(?:gin|echo|fiber|chi|dapr|sqlite|mysql|postgres|postgresql|redis|vue|html|js|react|标准库)|` +
			`\bgin\s*(?:框架|路由|服务|web|http)`,
	)
	// Node / TypeScript 后端显式声明。
	adExplicitNodeRe         = regexp.MustCompile(`(?i)\bnode\.?js\b|\bnode\s*(?:18|20|22|24)\b|\bnode24\b|\bnestjs\b|\bexpress(?:\.?js)?\b|\bfastify\b|\bkoa\b|\bdeno\b|\bbun\b`)
	adExplicitTSWordRe       = regexp.MustCompile(`(?i)\btypescript\b`)
	adVueWithTSFrontendRe    = regexp.MustCompile(`(?i)(?:vue\s*3|vue3)[^。\n;；]*\btypescript\b|\btypescript\b[^。\n;；]*(?:vue\s*3|vue3)`)
	adExplicitPythonRe       = regexp.MustCompile(`(?i)\bpython(?:\s*3(?:\.\d+)?)?\b|\bfastapi\b|\bdjango\b|\bflask\b`)
	adExplicitFrontendVue3Re = regexp.MustCompile(`(?i)\bvue\s*3\b|\bvue3\b`)

	// 数据库方言显式声明：默认 PostgreSQL 16+，仅在显式声明 MySQL / MariaDB 且未声明 PostgreSQL 时切 MySQL。
	adDBPostgresRe = regexp.MustCompile(`(?i)\bpostgresql(?:\s*1[0-9]\+?)?\b|\bpostgres\b|\bpg\s*1[0-9]\+?\b|\bpg1[0-9]\b|\btimescaledb\b`)
	adDBMySQLRe    = regexp.MustCompile(`(?i)\bmysql(?:\s*8(?:\.\d+)?)?\b|\bmariadb\b`)
)

// ParseExplicitADStack 从 AD 正文中识别显式声明的后端语言与前端提示。
// 未显式声明任何后端语言时返回 Stack == ""，由调用方按既有仓库特征（P3）或默认 Java（P4）继续判定。
func ParseExplicitADStack(adText string) ExplicitADStack {
	text := strings.TrimSpace(adText)
	if text == "" {
		return ExplicitADStack{}
	}
	hasVue := adExplicitFrontendVue3Re.MatchString(text)
	hasJava := adExplicitJavaRe.MatchString(text)
	hasGo := adExplicitGoRe.MatchString(text)
	hasPython := adExplicitPythonRe.MatchString(text)
	hasNode := adExplicitNodeRe.MatchString(text)
	hasTS := adExplicitTSWordRe.MatchString(text)

	// "前端 Vue 3 + TypeScript" 中的 TypeScript 仅修饰 Vue 3 前端，不代表后端是 Node.js/TS。
	tsIsBackend := hasNode || (hasTS && !hasJava && !hasGo && !hasPython && !(hasVue && adVueWithTSFrontendRe.MatchString(text)))

	var out ExplicitADStack
	addDeclared := func(label string) {
		if !slices.Contains(out.Declared, label) {
			out.Declared = append(out.Declared, label)
		}
	}
	if hasVue {
		out.FrontendHint = "Vue 3"
		addDeclared("Vue 3")
	}
	if hasJava {
		if adExplicitSpringRe.MatchString(text) {
			addDeclared("Java Spring Boot")
		} else {
			addDeclared("Java")
		}
	}
	if hasGo {
		addDeclared("Go")
	}
	if hasPython {
		addDeclared("Python")
	}
	if tsIsBackend {
		addDeclared("TypeScript / Node.js")
	}

	switch {
	case hasJava && !hasGo:
		out.Stack = UnitStackJavaVue
	case hasGo && !hasJava:
		out.Stack = UnitStackGo
	case hasJava && hasGo:
		// 同时提到两种语言时（例如说明迁移背景或前端/网关对比），优先看「后端 Go」明确归属。
		if adExplicitBackendGoRe.MatchString(text) {
			out.Stack = UnitStackGo
		} else {
			out.Stack = UnitStackJavaVue
		}
	case hasPython:
		out.Stack = UnitStackPython
		out.Unsupported = true
	case tsIsBackend:
		out.Stack = UnitStackTypeScript
	}
	return out
}

// ParseDBDialect 按 AD 契约与正文确定数据库方言。
// 规则：AD 未显式指定数据库时默认返回 "postgresql"（PostgreSQL 16+）；
// 仅当 ADContract.Datastores 或 ADText 显式指定 MySQL / MariaDB 且未指定 PostgreSQL 时返回 "mysql"。
func ParseDBDialect(adText string, contract *ADContract) string {
	if contract != nil {
		sawPG, sawMySQL := false, false
		for _, ds := range contract.Datastores {
			probe := strings.TrimSpace(ds.Kind + " " + ds.Name)
			if probe == "" {
				continue
			}
			if adDBPostgresRe.MatchString(probe) {
				sawPG = true
			} else if adDBMySQLRe.MatchString(probe) {
				sawMySQL = true
			}
		}
		if sawPG {
			return DBDialectPostgreSQL
		}
		if sawMySQL {
			return DBDialectMySQL
		}
	}
	text := strings.TrimSpace(adText)
	if text != "" {
		if adDBPostgresRe.MatchString(text) {
			return DBDialectPostgreSQL
		}
		if adDBMySQLRe.MatchString(text) {
			return DBDialectMySQL
		}
	}
	return DBDialectPostgreSQL
}

// ExtractExistingStackFingerprint 从代码文件树提炼最小技术栈特征（仅保留关键工程清单文件或代表后缀），
// 供 Workflow GenerationInput 跨 Activity 传递，避免把完整源码正文塞进 Dapr Workflow 状态。
func ExtractExistingStackFingerprint(files map[string]string) (paths []string, isGoScaffold bool) {
	if len(files) == 0 {
		return nil, false
	}
	manifests := []string{
		"backend/pom.xml",
		"pom.xml",
		"build.gradle",
		"build.gradle.kts",
		"pbc.yaml",
		"go.mod",
		"tsconfig.json",
		"package.json",
		"pyproject.toml",
		"requirements.txt",
	}
	for _, m := range manifests {
		if strings.TrimSpace(files[m]) != "" {
			paths = append(paths, m)
		}
	}
	if len(paths) == 0 {
		// 没有根级构建清单时，按源码后缀保留至多 1 个代表路径用于兜底识别。
		var firstJava, firstGo, firstTS, firstPy string
		for p, content := range files {
			if strings.TrimSpace(content) == "" {
				continue
			}
			switch {
			case firstJava == "" && strings.HasSuffix(p, ".java"):
				firstJava = p
			case firstGo == "" && strings.HasSuffix(p, ".go"):
				firstGo = p
			case firstTS == "" && strings.HasSuffix(p, ".ts"):
				firstTS = p
			case firstPy == "" && strings.HasSuffix(p, ".py"):
				firstPy = p
			}
		}
		for _, rep := range []string{firstJava, firstGo, firstTS, firstPy} {
			if rep != "" {
				paths = append(paths, rep)
			}
		}
	}
	return paths, IsGoScaffoldTree(files)
}

// IsGoScaffoldTree 判断现有 Go 代码树是否仅为平台生成的最小脚手架（或空占位桩）。
// 仅当其为纯脚手架时，P2 显式 Java AD 才允许纠偏覆盖；非脚手架存量 go.mod 工程一律受 P3 锁定保护。
func IsGoScaffoldTree(files map[string]string) bool {
	if len(files) == 0 || strings.TrimSpace(files["go.mod"]) == "" {
		return false
	}
	mainGo := files["main.go"]
	if strings.Contains(mainGo, `i3ScaffoldHealthScope = "scaffold"`) {
		return true
	}
	// 兼容仅包含 go.mod + 极简占位 main.go（无任何业务路由或子包）的测试/占位脚手架。
	allowed := map[string]bool{
		"go.mod":             true,
		"main.go":            true,
		"main_test.go":       true,
		"README.md":          true,
		"README.scaffold.md": true,
	}
	for p := range files {
		if !allowed[p] {
			return false
		}
	}
	trimmed := strings.TrimSpace(mainGo)
	if trimmed == "" {
		return true
	}
	if strings.Contains(trimmed, "HandleFunc") || strings.Contains(trimmed, "http.Handle") || strings.Contains(trimmed, "NewRouter") || strings.Contains(trimmed, "ListenAndServe") {
		return false
	}
	return strings.Count(trimmed, "\n") <= 3
}

func detectExistingRepoStack(files map[string]string, extraPaths []string) (stack string, isGoScaffold bool) {
	present := map[string]bool{}
	for p, content := range files {
		if strings.TrimSpace(content) != "" {
			present[path.Clean(p)] = true
		}
	}
	for _, p := range extraPaths {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			present[path.Clean(trimmed)] = true
		}
	}
	if len(present) == 0 {
		return "", false
	}

	if present["backend/pom.xml"] || present["pom.xml"] || present["build.gradle"] || present["build.gradle.kts"] || present["pbc.yaml"] {
		return UnitStackJavaVue, false
	}
	if present["go.mod"] {
		return UnitStackGo, len(files) > 0 && IsGoScaffoldTree(files)
	}
	if present["tsconfig.json"] || present["package.json"] {
		return UnitStackTypeScript, false
	}
	if present["pyproject.toml"] || present["requirements.txt"] {
		return UnitStackPython, false
	}

	hasJava, hasGo, hasTS, hasPy := false, false, false, false
	for p := range present {
		switch {
		case strings.HasSuffix(p, ".java"):
			hasJava = true
		case strings.HasSuffix(p, ".go"):
			hasGo = true
		case strings.HasSuffix(p, ".ts"):
			hasTS = true
		case strings.HasSuffix(p, ".py"):
			hasPy = true
		}
	}
	switch {
	case hasJava && !hasGo:
		return UnitStackJavaVue, false
	case hasGo:
		return UnitStackGo, false
	case hasTS:
		return UnitStackTypeScript, false
	case hasPy:
		return UnitStackPython, false
	}
	return "", false
}

// ResolveUnitStack 按严格 P0→P4 五级优先级解析单元目标技术栈。
//
// 优先级：
//   - P0：历史显式领域 Profile（material-inbound）或演示缴费种子（DemoBilling）→ go
//   - P1：显式 ExecutionPlan（Node/TypeScript 执行方案）→ typescript
//   - P2：AD 显式声明开发语言 → 严格按 AD（非脚手架存量 go.mod 仍受 P3 锁定保护；仅纯 Go 脚手架允许显式 Java AD 纠偏）
//   - P3：存量仓库源码特征（go.mod / pom.xml / backend/pom.xml / pbc.yaml / tsconfig.json / pyproject.toml）→ 保持存量栈
//   - P4：空仓且 AD 未指定任何其他开发语言 → 默认企业标准 Java V5（java_vue）
func ResolveUnitStack(in StackResolveInput) StackDecision {
	// P0: 历史显式 Profile / 演示种子
	if in.Profile == ProfileMaterialInbound || in.DemoBilling {
		return StackDecision{
			Stack:    UnitStackGo,
			Source:   StackSourceLegacyProfile,
			Declared: []string{"Go"},
		}
	}

	// P1: 显式 ExecutionPlan（当前仅 Node 24 / TypeScript 执行方案使用该结构）
	if in.ExecutionPlan != nil && strings.Contains(strings.ToLower(in.ExecutionPlan.Executor), "typescript") {
		return StackDecision{
			Stack:    UnitStackTypeScript,
			Source:   StackSourceExecutionPlan,
			Declared: []string{"TypeScript / Node.js"},
		}
	}
	// 兼容未写明 Executor 名称但显式传入 Node ExecutionPlan 的调用方
	if in.ExecutionPlan != nil && strings.TrimSpace(in.ExecutionPlan.Executor) != "" &&
		!strings.Contains(strings.ToLower(in.ExecutionPlan.Executor), "go") &&
		!strings.Contains(strings.ToLower(in.ExecutionPlan.Executor), "java") {
		return StackDecision{
			Stack:    UnitStackTypeScript,
			Source:   StackSourceExecutionPlan,
			Declared: []string{"TypeScript / Node.js"},
		}
	}

	ad := ParseExplicitADStack(in.ADText)
	repoStack, repoIsGoScaffold := detectExistingRepoStack(in.ExistingFiles, in.ExistingFilePaths)
	isGoScaffold := in.ExistingIsGoScaffold || repoIsGoScaffold

	// P2 & P3 协同：
	// 1. 若仓内已有非脚手架的真实存量代码，且 AD 未声明语言（或存量是真实业务 Go 工程），P3 锁死存量技术栈；
	// 2. 若仓内仅为纯 Go 脚手架且 AD 显式声明 Java，P2 允许纠偏切到 Java；
	// 3. 若空仓且 AD 显式声明了任意语言，P2 严格尊重 AD 声明。
	if repoStack != "" {
		if ad.Stack == UnitStackJavaVue && repoStack == UnitStackGo && isGoScaffold {
			return StackDecision{
				Stack:        UnitStackJavaVue,
				Source:       StackSourceADExplicit,
				Declared:     ad.Declared,
				FrontendHint: ad.FrontendHint,
			}
		}
		if ad.Stack != "" && ad.Stack == repoStack {
			return StackDecision{
				Stack:        ad.Stack,
				Source:       StackSourceADExplicit,
				Declared:     ad.Declared,
				FrontendHint: ad.FrontendHint,
				Unsupported:  ad.Unsupported,
			}
		}
		return StackDecision{
			Stack:        repoStack,
			Source:       StackSourceExistingRepo,
			Declared:     ad.Declared,
			FrontendHint: ad.FrontendHint,
			Unsupported:  repoStack == UnitStackPython,
		}
	}

	if in.ExecutionPlan != nil {
		return StackDecision{
			Stack:    UnitStackTypeScript,
			Source:   StackSourceExecutionPlan,
			Declared: []string{"TypeScript / Node.js"},
		}
	}

	// P2（空仓场景）：严格按 AD 显式声明
	if ad.Stack != "" {
		return StackDecision{
			Stack:        ad.Stack,
			Source:       StackSourceADExplicit,
			Declared:     ad.Declared,
			FrontendHint: ad.FrontendHint,
			Unsupported:  ad.Unsupported,
		}
	}

	// P4：空仓且 AD 未显式指定语言 → 默认走企业标准 Java V5 模板
	return StackDecision{
		Stack:        UnitStackJavaVue,
		Source:       StackSourceDefaultJava,
		Declared:     ad.Declared,
		FrontendHint: ad.FrontendHint,
	}
}
