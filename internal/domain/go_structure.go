package domain

import (
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
)

const (
	GoLayeredV1    = "go-layered-v1"
	GoSpecModule   = "i3/specservice"
	GoServiceEntry = "cmd/service/main.go"
	goDomainPkg      = GoSpecModule + "/internal/domain"
	goHTTPPkg        = GoSpecModule + "/internal/httpapi"
	goStoragePkg     = GoSpecModule + "/internal/filestore"
	goDaprStoragePkg = GoSpecModule + "/internal/daprstore"
)

// StructureCheck 与提交一起落账，重放不需要读取文件或重新运行新版规则。
type StructureCheck struct {
	Failures []string `json:"failures,omitempty"`
}

// CheckGoStructure 只执行新版 Go 技术方案承诺的结构约定。编译和运行证据由流水线另行记录。
func CheckGoStructure(files map[string]string) StructureCheck {
	var result StructureCheck
	for dir, layer := range map[string]string{
		path.Dir(GoServiceEntry): "main",
		"internal/domain":        "domain",
		"internal/httpapi":       "httpapi",
		"internal/filestore":     "filestore",
	} {
		checkGoLayer(files, dir, layer, &result)
	}
	if !declaresSpecModule(files["go.mod"]) {
		result.Failures = append(result.Failures, "go.mod 缺少模块 "+GoSpecModule)
	}
	if files[GoServiceEntry] == "" {
		result.Failures = append(result.Failures, "缺少入口 "+GoServiceEntry)
	}
	if HasRootGoSource(files) {
		result.Failures = append(result.Failures, "根目录 Go 实现与新版应用入口冲突")
	}
	slices.Sort(result.Failures)
	return result
}

// HasRootGoSource 保留旧模块的根包构建入口，即使根包源码没有叫 main.go。
func HasRootGoSource(files map[string]string) bool {
	for name := range files {
		if path.Dir(name) == "." && buildSource(name) {
			return true
		}
	}
	return false
}

func buildSource(name string) bool {
	return strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go")
}

func declaresSpecModule(source string) bool {
	for _, line := range strings.Split(source, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == "module" {
			name := fields[1]
			if quoted, err := strconv.Unquote(name); err == nil {
				name = quoted
			}
			return name == GoSpecModule
		}
	}
	return false
}

func checkGoLayer(files map[string]string, dir, layer string, result *StructureCheck) {
	imports := make(map[string]bool)
	allowed := layerDependencies(layer)
	optional := optionalLayerDependencies(layer)
	var hasPackage, main, wired, model, repository, constructor, adapter bool
	var registers, looksUp bool
	for _, name := range slices.Sorted(maps.Keys(files)) {
		if path.Dir(name) != dir || !buildSource(name) {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, files[name], parser.SkipObjectResolution)
		if err != nil || file.Name.Name != layer {
			result.Failures = append(result.Failures, name+" 无法解析为 "+layer+" 包")
			continue
		}
		hasPackage = true
		aliases := make(map[string]string)
		for _, imp := range file.Imports {
			dependency, _ := strconv.Unquote(imp.Path.Value)
			imports[dependency] = true
			aliases[dependency] = path.Base(dependency)
			if imp.Name != nil {
				aliases[dependency] = imp.Name.Name
			}
			switch {
			case layer == "domain" && (dependency == "net/http" || strings.HasPrefix(dependency, "net/http/")):
				result.Failures = append(result.Failures, name+" 的领域层依赖 HTTP 包 "+dependency)
			case (dependency == GoSpecModule || strings.HasPrefix(dependency, GoSpecModule+"/")) &&
				!slices.Contains(allowed, dependency) && !slices.Contains(optional, dependency):
				result.Failures = append(result.Failures, name+" 越层依赖 "+dependency)
			}
		}
		for _, decl := range file.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				if d.Recv == nil && d.Name.Name == "main" && name == GoServiceEntry && d.Body != nil {
					main = true
					wired = wired || wiresFileRepository(d.Body, aliases)
				}
				if d.Recv == nil && d.Name.Name == "New" && d.Body != nil && len(d.Type.Params.List) == 1 {
					p, _ := d.Type.Params.List[0].Type.(*ast.Ident)
					constructor = constructor || (p != nil && p.Name == "Repository")
				}
				if layer == "domain" {
					switch d.Name.Name {
					case "Register":
						registers = delegatesToRepository(d, "Create")
					case "Lookup":
						looksUp = delegatesToRepository(d, "Find")
					}
				}
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					switch s := spec.(type) {
					case *ast.TypeSpec:
						if s.Name.Name == "Record" {
							_, model = s.Type.(*ast.StructType)
						}
						if s.Name.Name == "Repository" {
							repository = hasRepositoryMethods(s.Type)
						}
					case *ast.ValueSpec:
						if layer == "filestore" && aliases[goDomainPkg] != "" && d.Tok == token.VAR {
							adapter = adapter || assertsRepository(s, aliases[goDomainPkg])
						}
					}
				}
			}
		}
	}
	if !hasPackage {
		result.Failures = append(result.Failures, "缺少 "+dir+" 的 "+layer+" 实现包")
		return
	}
	for _, dep := range allowed {
		if !imports[dep] {
			result.Failures = append(result.Failures, dir+" 缺少对 "+dep+" 的依赖")
		}
	}
	switch {
	case layer == "main" && !main:
		result.Failures = append(result.Failures, GoServiceEntry+" 缺少应用入口 main 函数")
	case layer == "main" && !wired:
		result.Failures = append(result.Failures, GoServiceEntry+" 入口必须把打开的文件存储注入领域服务与 HTTP 适配器")
	case layer == "domain" && (!model || !repository || !constructor):
		result.Failures = append(result.Failures, dir+" 缺少 Record 模型、Repository 存储接口或使用该接口的服务构造器")
	case layer == "filestore" && !adapter:
		result.Failures = append(result.Failures, dir+" 缺少 Store 对领域 Repository 的编译期实现断言")
	}
	if layer == "domain" && !registers {
		result.Failures = append(result.Failures, dir+" 的 Register 必须调用 Repository.Create 并返回其结果")
	}
	if layer == "domain" && !looksUp {
		result.Failures = append(result.Failures, dir+" 的 Lookup 必须调用 Repository.Find 并返回其结果")
	}
}

// 核对组合根的接线，只有导入文件适配器不足以证明启动的 HTTP 服务会使用它。
// 同时兼容新版入口按 Dapr 环境变量分支选择 daprstore 或 filestore 的赋值写法。
func wiresFileRepository(body *ast.BlockStmt, aliases map[string]string) bool {
	repositories := make(map[string]bool)
	ast.Inspect(body, func(n ast.Node) bool {
		assign, ok := n.(*ast.AssignStmt)
		if !ok || (assign.Tok != token.DEFINE && assign.Tok != token.ASSIGN) ||
			len(assign.Lhs) != 2 || len(assign.Rhs) != 1 ||
			packageCall(assign.Rhs[0], aliases[goStoragePkg], "Open") == nil {
			return true
		}
		if store, ok := assign.Lhs[0].(*ast.Ident); ok && store.Name != "_" {
			repositories[store.Name] = true
		}
		return true
	})
	var wired bool
	ast.Inspect(body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || packageCall(call, aliases[goHTTPPkg], "New") == nil || len(call.Args) != 1 {
			return !wired
		}
		service := packageCall(call.Args[0], aliases[goDomainPkg], "New")
		if service != nil && len(service.Args) == 1 {
			if store, ok := service.Args[0].(*ast.Ident); ok {
				wired = wired || repositories[store.Name]
			}
		}
		return !wired
	})
	return wired
}

func packageCall(expr ast.Expr, pkg, name string) *ast.CallExpr {
	call, ok := expr.(*ast.CallExpr)
	if !ok {
		return nil
	}
	member, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || member.Sel.Name != name {
		return nil
	}
	receiver, ok := member.X.(*ast.Ident)
	if !ok || receiver.Name != pkg {
		return nil
	}
	return call
}

// 首版生成器的成功路径直接返回注入仓库的结果，防止只保留声明却走进程内状态。
func delegatesToRepository(fn *ast.FuncDecl, method string) bool {
	if fn.Recv == nil || len(fn.Recv.List) != 1 || len(fn.Recv.List[0].Names) != 1 ||
		fn.Body == nil || len(fn.Body.List) == 0 {
		return false
	}
	ret, ok := fn.Body.List[len(fn.Body.List)-1].(*ast.ReturnStmt)
	if !ok || len(ret.Results) != 1 {
		return false
	}
	call, ok := ret.Results[0].(*ast.CallExpr)
	if !ok {
		return false
	}
	operation, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || operation.Sel.Name != method {
		return false
	}
	repo, ok := operation.X.(*ast.SelectorExpr)
	if !ok || repo.Sel.Name != "repository" {
		return false
	}
	receiver, ok := repo.X.(*ast.Ident)
	return ok && receiver.Name == fn.Recv.List[0].Names[0].Name
}

func layerDependencies(layer string) []string {
	switch layer {
	case "main":
		return []string{goDomainPkg, goHTTPPkg, goStoragePkg}
	case "httpapi", "filestore":
		return []string{goDomainPkg}
	default:
		return nil
	}
}

// optionalLayerDependencies 列出向后兼容的可选层内依赖：
// 组合根 main 可选接入 daprstore，不强制历史提交或离线回退实现必须导入。
func optionalLayerDependencies(layer string) []string {
	if layer == "main" {
		return []string{goDaprStoragePkg}
	}
	return nil
}

func hasRepositoryMethods(expr ast.Expr) bool {
	repository, ok := expr.(*ast.InterfaceType)
	if !ok {
		return false
	}
	var create, find bool
	for _, field := range repository.Methods.List {
		if _, method := field.Type.(*ast.FuncType); method && len(field.Names) == 1 {
			create = create || field.Names[0].Name == "Create"
			find = find || field.Names[0].Name == "Find"
		}
	}
	return create && find
}

func assertsRepository(spec *ast.ValueSpec, domainAlias string) bool {
	if len(spec.Names) != 1 || spec.Names[0].Name != "_" || len(spec.Values) != 1 {
		return false
	}
	target, ok := spec.Type.(*ast.SelectorExpr)
	if !ok || target.Sel.Name != "Repository" {
		return false
	}
	pkg, ok := target.X.(*ast.Ident)
	if !ok || pkg.Name != domainAlias {
		return false
	}
	value, ok := spec.Values[0].(*ast.CallExpr)
	if !ok {
		return false
	}
	pointer, ok := ast.Unparen(value.Fun).(*ast.StarExpr)
	if !ok {
		return false
	}
	impl, ok := pointer.X.(*ast.Ident)
	return ok && impl.Name == "Store"
}
