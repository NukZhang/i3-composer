// Package pipeline 是「执行侧」的真实实现：把账本上的制品变成跑起来的东西。
//
// 它把四件事接在一起：
//
//	账本（制品内容） → 生成器 → 真实代码/文档
//	真实代码        → 构建器 → 二进制 + 内容 digest
//	二进制          → 产物仓库 → 按 digest 取回
//	二进制          → 部署器 → 进程 + 健康检查
//
// 每一步的产物都进账本（artifact.drafted / build.succeeded / deploy.succeeded），
// 所以「构建出的是什么」「部署的是哪个字节」都能从事实里查出来。
package pipeline

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/builder"
	"github.com/zhangkun/i3-composer/internal/codegen"
	"github.com/zhangkun/i3-composer/internal/deployer"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

func stamp() string { return time.Now().Format("01-02 15:04") }

type Input struct {
	wf.GenerationInput
	Prototype string
}
type StoryCodegenResult struct {
	Files map[string]string
	Test  string
}

// Pipeline 是执行侧的实现集合。
type Pipeline struct {
	Log   *store.Store
	Store *artifacts.Store
	Dep   *deployer.Deployer
	Work  string // 工作区根目录（临时目录）
	// LogFor 给出任意一本账的日志。执行侧不猜自己连的是哪本账：
	// 单元登记在哪本书里，就从哪本书里读。
	LogFor func(prefix string) *store.Store
	// PlanJavaList 复用现有员工模型，把冻结材料转换为受控生成器的数据输入。
	StoryCodegen func(context.Context, Input, string) (StoryCodegenResult, error)
	PlanJavaList func(context.Context, string, codegen.JavaListSources) (codegen.JavaListPlan, error)
}

// Root 是产物仓库根目录。产物不在仓库里时要把它报出来：
// 账本记 digest，不记「字节放在哪个目录」，换目录重启后就对不上了（#52）。
func (p *Pipeline) Root() string { return p.Store.Root() }

// logOf 按前缀取账本；没有 LogFor 时用 Log。
func (p *Pipeline) logOf(prefix string) *store.Store {
	if p.LogFor != nil {
		if s := p.LogFor(prefix); s != nil {
			return s
		}
	}
	return p.Log
}

// New 造一个执行侧。
func New(log *store.Store, work string) (*Pipeline, error) {
	if work == "" {
		work = filepath.Join(os.TempDir(), "i3-composer-work")
	}
	if err := os.MkdirAll(work, 0o755); err != nil {
		return nil, err
	}
	return &Pipeline{
		Log:   log,
		Store: artifacts.New(""),
		Dep:   deployer.New(),
		Work:  work,
	}, nil
}

// specOf 拼出生成器需要的输入。
func specOf(in wf.GenerationInput) codegen.Spec {
	u := in.Unit
	name := u.Name
	if name == "" {
		name = u.ID
	}
	return codegen.Spec{
		UnitID:   u.ID,
		UnitName: name,
		Kind:     u.Kind,
		Profile:  u.Profile,
		Title:    in.Title,
		Change:   in.Change,
		Accept:   in.Accept,
		ADText:   in.ADText,
		// 已确认的结构化契约原样带进生成上下文（#IL2RJA）；没有就是 nil，回退到 ADText。
		ADContract: in.ADContract,
		// 回退原因由 domain 判，这里只转交（#IL2RJB）：生成产物要写清「没用已确认契约」。
		ADStructure:          in.ADStructure,
		At:                   stamp(),
		ExistingStackFiles:   in.ExistingStackFiles,
		ExistingIsGoScaffold: in.ExistingIsGoScaffold,
	}
}

// specOf 是方法形式的入口：Acceptances 拿到的是拆开的 (unit, title, change)，
// 拼回 GenerationInput 后交给包级 specOf，保证与 Code/Doc 走同一套 profile 与术语。
func (p *Pipeline) specOf(ctx context.Context, in wf.GenerationInput) codegen.Spec {
	return specOf(in)
}

// Doc 产出文档类制品的内容。
func (p *Pipeline) Doc(_ context.Context, in wf.GenerationInput, t domain.Artifact) (string, error) {
	if err := generationRefusal(in); err != nil {
		return "", err
	}
	docs := codegen.Docs(specOf(in))
	md, ok := docs[t]
	if !ok {
		return "", fmt.Errorf("制品 %s 没有可生成的文档", t)
	}
	return md, nil
}

// Acceptances 把 AT 制品里的验收标准做成清单条目。
//
// 文档里写着什么，账本里就得有对应的待验条目——否则「文档说一套、账本里没有」：
// 新拆出来的单元照样能打 tag（#70）。所以清单从**提交树里那一版 AT 正文**派生
// （DeliveryChecksFromAT），结构化设计渲染出的 AT 与模板 AT 共用这一个入口，
// 不会出现「文档写 AT-001、清单记 AC-1」这种对不上的情况。
//
// 为什么按提交树取、而不是按最新版：`Check.Commit` 的语义是「这条 AC 出自哪个
// 提交的 AT」（#70）。账本里审计之后又落了一版 AT 草稿时，最新版与 HEAD 树的 AT
// 可能不是同一版；读最新版会让清单比提交里那一版多出或少掉条目，清单与提交就对不上。
// 没有提交（还没落 HEAD）时才回退到最新版：此时没有「哪一版属于这个提交」可判。
//
// 账本读不到或正文解析不出条目时，回退到生成侧的 Acceptance()：模板路径里有
// 正文为空、只有工作项口径的情形（例如 Agent 单元的验收输入），这条回退保住旧行为。
// Commit 由调用方填，因为「这份 AT 属于哪个提交」只有落账那一刻才知道。
func (p *Pipeline) Acceptances(ctx context.Context, u wf.UnitInfo, title, change string) []domain.Check {
	if at := p.commitATText(ctx, u.ID); at != "" {
		if checks := domain.DeliveryChecksFromAT(at); len(checks) > 0 {
			return checks
		}
	}
	out := []domain.Check{}
	// 复用生成侧取 spec 的唯一入口：Acceptances 与 Code/Doc 必须看到同一份术语与 profile。
	spec := p.specOf(ctx, wf.GenerationInput{Unit: u, Title: title, Change: change})
	for _, a := range spec.Acceptance() {
		out = append(out, domain.Check{ID: a.ID, N: a.Name, G: a.Given, W: a.When, T: a.Then, ST: domain.CheckTodo})
	}
	return out
}

// commitATText 读「清单要绑定的那一版 AT」正文：优先 HEAD 提交树里钉住的那一版，
// 没有提交时才退回最新版。读不到时返回空串（判不了，不猜）。
//
// 这里不改清单归属、不写事实：只回答「这一版 AT 写的是什么」，
// 让清单与文档说的是同一件事。
func (p *Pipeline) commitATText(ctx context.Context, unit string) string {
	log := p.logOf(unit)
	if log == nil || strings.TrimSpace(unit) == "" {
		return ""
	}
	facts, err := log.Load(ctx, unit)
	if err != nil {
		return ""
	}
	v, err := store.Project(unit, facts)
	if err != nil {
		return ""
	}
	if len(v.Commits) > 0 {
		if ver, ok := domain.Find(v.Versions, domain.AT, v.Commits[0].Tree[domain.AT]); ok {
			return ver.MD
		}
	}
	at, ok := domain.LatestVersion(v.Versions, domain.AT)
	if !ok {
		return ""
	}
	return at.MD
}

// Code 产出代码类制品的文件。
//
// PBC 与组合单元产出可编译的 Go 服务；Agent 单元产出的是编排定义本身
// （它的产物是「一份编排 + 一个 digest」，不是一个进程）。
func (p *Pipeline) Code(ctx context.Context, in wf.GenerationInput) (map[string]string, error) {
	// 授权闸（Gitee #IL48ZS T6）与评测闸（Gitee #IL48ZS T11）：严格口径下未授权、
	// 或 v2 设计没有通过且未失效的评测，都不得生成代码。
	// 这一层是最后一道：即使上游忘了拦，也不会有不该构建的内容被生成出来。
	if err := generationRefusal(in); err != nil {
		return nil, err
	}
	spec := specOf(in)
	if spec.Kind == "agent" {
		return agentFiles(spec), nil
	}
	// 契约闸（Gitee #IL2RJB）：有已确认结构契约的单元先生成前校验，不合格直接拒绝，
	// 错误逐条点名。没有已确认契约的单元照旧读 AD 正文，回退原因写进交付说明。
	// 这一步放在技术栈分流之前：Java 与 Go 两条路径共用同一道闸。
	if spec.ADContract != nil {
		registered, known := p.registeredUnits(ctx, spec.UnitID)
		issues := domain.ValidateADContractForCodegen(spec.UnitID, *spec.ADContract, registered, known)
		if blocking := domain.CodegenBlockingADIssues(issues); len(blocking) > 0 {
			lines := make([]string, 0, len(blocking))
			for _, i := range blocking {
				lines = append(lines, i.Where+"："+i.Text)
			}
			return nil, fmt.Errorf("已确认的 AD 契约有 %d 处不能生成的问题：%s", len(blocking), strings.Join(lines, "；"))
		}
	}
	// 跨单元引用的第一道：AD 正文里写死的 import。
	//
	// 放在技术栈分流之前，是因为两条路径都从 AD 派生代码，AD 里写明
	// 「import 别的单元的内部包」等于把违规提前定了；而 Java 中性骨架并不原样抄
	// AD 正文，等扫生成树时那行已经消失——只扫树会把这条漏掉。
	var baseFiles map[string]string
	if in.Story != nil {
		baseFiles = in.Story.BaseCode
	}
	if err := refuseCrossUnitInAD(spec, baseFiles); err != nil {
		return nil, err
	}
	decision := domain.ResolveUnitStack(domain.StackResolveInput{
		Profile:              spec.Profile,
		DemoBilling:          spec.DemoBilling,
		ADText:               spec.ADText,
		ADContract:           spec.ADContract,
		ExistingFiles:        baseFiles,
		ExistingFilePaths:    spec.ExistingStackFiles,
		ExistingIsGoScaffold: spec.ExistingIsGoScaffold,
	})
	if decision.Stack == domain.UnitStackPython {
		return nil, fmt.Errorf("AD 架构声明为 Python，当前内置执行器尚未内置 Python 编译与测试工具链；已拦截执行，拒绝静默降级生成其他语言代码")
	}
	// 当解析栈为 Java（AD 显式声明 Java、仓内已有 Java 工程，或 AD 未指定语言且空仓默认企业标准 Java V5）时，
	// 严格禁止静默退回 Go 脚手架覆盖已有代码：若当前运行容器缺少 JDK 21 / Maven / Vue 3 工具链，
	// 直接报错拦截并指出缺失项，要求使用仓库根目录 Dockerfile 的 app 阶段镜像运行（#IL1PPO / #IL7NPK）。
	if decision.Stack == domain.UnitStackJavaVue {
		if missing := JavaVueToolchainMissing(); len(missing) > 0 {
			prefix := "AD 架构声明为 Java Spring Boot / Vue 3"
			if decision.Source == domain.StackSourceDefaultJava {
				prefix = "AD 未显式指定语言，默认采用企业标准 Java Spring Boot 3 (V5) / Vue 3"
			}
			return nil, fmt.Errorf("%s，但当前运行容器缺少离线工具链（%s）；已拦截执行，拒绝静默降级为 Go 脚手架覆盖源码，请使用仓库根目录 Dockerfile 构建完整镜像后重试", prefix, strings.Join(missing, "、"))
		}
		if in.Story != nil {
			// 冻结 Story 走清单/V4/V5 生成器：它自带「路由必须在已确认契约的接口里」
			// 的核对（见 JavaStoryCode / generateV4），所以不再叠加 DDD 一致性说明——
			// 那套按 `new Route(...)` 认路由，Spring 注解写法的工程会被误判成缺路由，
			// 误报比不报更糟。契约文件仍随这次生成一起落盘。
			files, _, err := p.JavaStoryCode(ctx, in)
			if err != nil {
				return nil, err
			}
			// 这条路径要读冻结材料与既有代码，生成前判不了，所以产物一出来就扫；
			// AD 正文那道闸在上面已经拦过一遍，这里补的是「既有代码里本来就有的引用」。
			if _, err := refuseCrossUnit(spec, files); err != nil {
				return nil, err
			}
			return files, nil
		}
		out, err := javaNeutralFiles(spec.UnitID, spec.ADText)
		if err != nil {
			return nil, err
		}
		if err := codegen.EnrichJavaV5Spec(spec, out); err != nil {
			return nil, err
		}
		// 已确认契约的 DDD 分层（#IL2RJB）：领域 / 应用 / 接口 / 基础设施四层按契约逐条生成，
		// 补在企业标准 Java V5 + Vue 3 工程之上；当 ADText 为空（默认 Java V5）时显式对齐根包，
		// 保证 DDDJavaVueFiles 与 V5 工程处于同一 Java 根包下可编译。
		dddSpec := spec
		if strings.TrimSpace(dddSpec.ADText) == "" {
			if root, err := codegen.JavaRootPackage(spec.UnitID, spec.ADText); err == nil && root != "" {
				dddSpec.ADText = "Java 根包：" + root
			}
		}
		for _, f := range dddJavaVueFiles(dddSpec) {
			if _, taken := out[f.Path]; taken {
				continue
			}
			out[f.Path] = f.Content
		}
		// 已确认的结构化契约同样进这一条生成上下文（#IL2RJA）：前端接口与后端控制器
		// 都按它对齐，而不是再从 AD 散文里读一遍。
		for p, content := range codegen.ADContractFiles(spec) {
			if _, taken := out[p]; taken {
				continue
			}
			out[p] = content
		}
		// 工程级 unit → package 显式映射（#IL3DV0）：供跨单元校验与评审共用，不再靠白名单枚举。
		if err := codegen.ApplyUnitPackageManifest(spec, out, nil); err != nil {
			return nil, err
		}
		// 跨单元只经 API / 事件：Java 与 Go 用同一个入口扫整棵树，口径只有一份。
		crossRep, err := refuseCrossUnit(spec, out)
		if err != nil {
			return nil, err
		}
		p.finishCodegen(spec, out, crossRep)
		return out, nil
	}
	out := map[string]string{}
	if spec.ADContract != nil {
		// 契约先行（#IL2RJB）：已确认契约逐条落成 DDD 分层代码——接口变路由与 DTO、
		// 事件变主题与载荷、数据模型变实体与仓储接口。领域模板（材料入库）只在没有
		// 已确认契约时生效：有契约就以契约为准，不让模板口径盖过人对契约的确认。
		for path, content := range dddGoFiles(spec) {
			out[path] = content
		}
	} else {
		for _, f := range codegen.Files(spec) {
			out[f.Path] = f.Content
		}
	}
	// 已确认的结构化 AD 契约放进生成上下文（#IL2RJA）：代码与评审都能按字段读，
	// 不用再从散文里猜。没有已确认契约时 ADContractFiles 返回空表，这里什么也不加——
	// 未确认的结构不会出现在交付物里，回退原因写在 ADStructure 上。
	for p, content := range codegen.ADContractFiles(spec) {
		if _, taken := out[p]; taken {
			continue
		}
		out[p] = content
	}
	// 工程级 unit → package 显式映射（#IL3DV0）：落盘到工程根目录，供跨单元校验优先使用。
	if err := codegen.ApplyUnitPackageManifest(spec, out, nil); err != nil {
		return nil, err
	}
	// 跨单元只经 API / 事件：整棵生成树扫一遍，有一条就整体拒绝，不落半成品。
	// 放在拼完契约文件之后扫，是为了让「哪条路径生成的文件」不再影响判定——
	// 曾经只在 Go 分支里扫，Java 分支漏了同一件事。
	crossRep, err := refuseCrossUnit(spec, out)
	if err != nil {
		return nil, err
	}
	p.finishCodegen(spec, out, crossRep)
	return out, nil
}

// authorizationRefusal 把「严格口径下未授权」翻成生成侧的错误。
//
// 为什么在 Code/Doc 入口再判一次而不是只靠 wf：执行侧是真正写出制品的那一层，
// 它自己能说清拒绝原因，就不必依赖每个调用方都记得先看一眼 AuthorizationBlock。
func authorizationRefusal(in wf.GenerationInput) error {
	block := in.AuthorizationBlock
	if block == nil {
		return nil
	}
	return fmt.Errorf("AD 未授权，拒绝生成：%s（%s）", block.Text, block.Code)
}

// generationRefusal 是执行侧的总入口：授权闸 + 评测闸（Gitee #IL48ZS T11）。
//
// 两道闸分别由 domain.ADGenerationBlock 与 domain.ADEvaluationBuildGate 给出结论，
// 发起端（BFF、Workflow）已经算好时放在 in 里；执行侧只把它们翻成错误。
// 分开写两条错误文案是为了让「未授权」与「评测不通过」在回执里一眼分得清——
// 前者要去授权，后者要去补评测，处理路径不同。
func generationRefusal(in wf.GenerationInput) error {
	if err := authorizationRefusal(in); err != nil {
		return err
	}
	// 评测闸本身由评测函数判（授权已在上一步判过，这里不再重判）。
	// 执行侧不读账：它拿的是上游给的证据（记录 + 绑定），用同一个领域函数再判一次。
	// 上游没给证据时这里不判——没有证据不等于没有评测，凭空判会拦掉旧路径。
	gate := domain.ADEvaluationBuildGate(in.ADContract, in.EvalRecords, in.EvalBinding)
	if gate.Passed {
		return nil
	}
	return fmt.Errorf("AD 评测未通过，拒绝生成：%s（%s）", gate.Block.Text, gate.Block.Code)
}

// refuseCrossUnit 扫生成出来的文件树，有跨单元引用就返回点名错误，并返回带判定依据的报告。
//
// 两条技术栈路径、三种生成器都走这一个入口：口径只有一份，谁都不用记「我这条
// 路径扫没扫」。self 是本单元 id；已声明的依赖从已确认契约里取，没有契约时为空——
// 那意味着任何指向别的单元的包都算未声明，仍然拦。
func refuseCrossUnit(spec codegen.Spec, files map[string]string) (codegen.CrossUnitReport, error) {
	deps := codegen.DeclaredDeps(spec.ADContract)
	rep := codegen.CheckCrossUnit(spec.UnitID, deps, files)
	if bad := rep.Messages(); len(bad) > 0 {
		return rep, fmt.Errorf("生成的代码出现跨单元内部引用，已拒绝产出：%s", strings.Join(bad, "；"))
	}
	return rep, nil
}

// refuseCrossUnitInAD 扫 AD 正文里写死的跨单元 import，判据与生成树同一套。
//
// 若既有基线已含有效的 i3-units.json，则优先按工程级映射判定，避免误拦新增公共模块；
// 没有映射时回退兼容启发式。
func refuseCrossUnitInAD(spec codegen.Spec, baseFiles map[string]string) error {
	deps := codegen.DeclaredDeps(spec.ADContract)
	var manifest *codegen.UnitPackageManifest
	if baseFiles != nil && strings.TrimSpace(baseFiles[codegen.UnitPackageManifestFile]) != "" {
		if parsed, err := codegen.ParseUnitPackageManifest(baseFiles[codegen.UnitPackageManifestFile]); err == nil {
			manifest = &parsed
		}
	}
	if bad := codegen.CheckCrossUnitAD(spec.UnitID, deps, spec.ADText, manifest).Messages(); len(bad) > 0 {
		return fmt.Errorf("AD 正文出现跨单元内部引用，已拒绝生成：%s", strings.Join(bad, "；"))
	}
	return nil
}

// finishCodegen 给生成产物补说明：契约一致性结论 + 跨单元判定依据 + 回退说明。
//
// 一致性结论与跨单元依据都只写进说明，不判绿；回退说明只在没有已确认契约时出现，
// 并且原因原样来自 domain 的判定（生成器不自己编一句解释）。
func (p *Pipeline) finishCodegen(spec codegen.Spec, out map[string]string, crossRep codegen.CrossUnitReport) {
	if spec.ADContract != nil {
		codegen.ApplyCoverageNote(out, codegen.CheckContractCoverage(spec.ADContract, out))
		codegen.ApplyCrossUnitNote(out, crossRep)
		return
	}
	reason := ""
	if spec.ADStructure != nil {
		reason = spec.ADStructure.Reason
	}
	codegen.ApplyFallbackNotice(out, reason)
	codegen.ApplyCrossUnitNote(out, crossRep)
}

// registeredUnits 读单元登记，返回「在册单元 id → 是否登记」与「登记是否读得到」。
//
// 读不到登记（没有账本、账本失联）时 known=false：契约里指向别的单元的依赖
// 这时判不了，生成继续，但只给提示不阻断（宪法 II：缺证据不判绿，也不当违规）。
func (p *Pipeline) registeredUnits(ctx context.Context, self string) (map[string]bool, bool) {
	log := p.Log
	if log == nil {
		return nil, false
	}
	facts, _, err := log.RegistryFacts(ctx, "units")
	if err != nil {
		return nil, false
	}
	if len(facts) == 0 {
		// 登记账本为空：可能真没登记过，也可能是隔离实例读错了账。
		// 只把自己的 id 当已知，其余一律判不了。
		return map[string]bool{self: true}, false
	}
	uv, err := store.ProjectUnits(facts)
	if err != nil {
		return nil, false
	}
	out := make(map[string]bool, len(uv.Units)+len(uv.Removed))
	for _, u := range uv.Units {
		out[u.ID] = true
	}
	for id := range uv.Removed {
		out[id] = true
	}
	return out, true
}

// dddGoFiles 是契约分层生成器的入口。留成变量只为一件事：让单测能塞一个
// 「故意写了跨单元内部引用」的生成器，验证 Code 真的会在落文件之前拦住，
// 而不是只有扫描函数自己单测过。
var dddGoFiles = codegen.DDDGoFiles

// dddJavaVueFiles / javaNeutralFiles 同理，给 Java 路径留同一对测试缝：
// 生成器本身不写跨单元引用，只有把生成器换掉，才能验证 Code 真的在 return 前扫过。
var (
	dddJavaVueFiles  = codegen.DDDJavaVueFiles
	javaNeutralFiles = codegen.JavaNeutralFiles
)

// agentFiles 是 Agent 单元的代码制品：一份可读可评审的定义。
//
// 它的「构建」是内容摘要（编排变了 digest 就变），它的「部署」没有独立进程。
func agentFiles(spec codegen.Spec) map[string]string {
	def := map[string]any{
		"unit":      spec.UnitID,
		"name":      spec.UnitName,
		"version":   "0.1.0",
		"title":     spec.Title,
		"generated": spec.At,
		"stages":    []string{"方案", "原型", "构建", "验证", "发布"},
	}
	b, _ := json.MarshalIndent(def, "", "  ")
	return map[string]string{
		"agent/definition.json": string(b),
		"agent/README.md": fmt.Sprintf(`# %s · Agent 定义

> 由 X-全栈工程师生成 · %s

本单元交付的是一份编排定义，不是一个进程。
它的构建产物是「编排 + digest」：编排变了，digest 就变；没换 digest 就不是新版本。

改动会经过四闸：上游闭合 / 工具白名单 / digest 一致 / 评测达标。
`, spec.UnitName, spec.At),
	}
}

// Test 真跑测试。
//
// 只有登记为 Agent 的单元能用编排结构检查代替服务测试。
func (p *Pipeline) Test(ctx context.Context, pbc, commit string, kind domain.UnitKind, files map[string]string, execution ...*domain.ExecutionPlan) (wf.TestOut, error) {
	if len(execution) != 0 && execution[0] != nil {
		if kind != domain.KindPBC {
			return wf.TestOut{}, fmt.Errorf("TypeScript 执行方案仅支持 PBC")
		}
		return p.testNode(ctx, files, execution[0])
	}
	if len(files) == 0 {
		return wf.TestOut{}, fmt.Errorf("制品里没有可测的文件")
	}
	if kind == domain.KindAgent {
		checks, failures := validateAgentFiles(files)
		out := wf.TestOut{Pass: checks - len(failures), Total: checks, Failures: failures}
		if len(failures) != 0 {
			return out, fmt.Errorf("Agent 定义校验失败：%s", strings.Join(failures, "、"))
		}
		return out, nil
	}
	if IsJavaVueFiles(files) {
		return p.testJavaVue(ctx, files)
	}
	return testDeliveryGo(ctx, pbc+"\x00"+commit, files, runBacklogTestSandbox)
}

func testDeliveryGo(ctx context.Context, runID string, files map[string]string, run backlogTestRunner) (wf.TestOut, error) {
	var out wf.TestOut
	if _, ok := files["go.mod"]; !ok {
		return wf.TestOut{}, fmt.Errorf("服务制品缺少 go.mod，Go 执行方案需要模块声明")
	}
	var log backlogTestLog
	execution, err := run(ctx, runID, files, &log)
	out.Sandbox = execution.sandbox
	cases := log.finish()
	for _, test := range cases {
		switch test.Status {
		case "passed":
			out.Passed = append(out.Passed, test.Name)
		case "failed":
			out.Failures = append(out.Failures, test.Name)
		}
	}
	out.Pass, out.Total = len(out.Passed), len(out.Passed)+len(out.Failures)
	out.Output = deliveryGoTestOutput(&log)
	hasBusinessTest := false
	for _, name := range out.Passed {
		if name != codegen.ScaffoldHealthTest {
			hasBusinessTest = true
			break
		}
	}
	onlyHealthTest := !hasBusinessTest
	// 纯脚手架或仅在 /healthz 做技术改动但无任何业务实现时，仍保持 TestScopeScaffold；
	// 已具备真实业务路由/业务包且运行通过了非脚手架业务单测时，不再因残留 i3ScaffoldHealthScope 常量误标为脚手架（#IL7LQF）。
	if onlyHealthTest || (codegen.IsScaffoldRuntime(files["main.go"]) && !codegen.HasBusinessImplementation(files)) {
		out.Scope = domain.TestScopeScaffold
	}
	if ctx.Err() != nil {
		return out, ctx.Err()
	}
	if err != nil {
		return out, fmt.Errorf("%s", backlogSandboxReportError(err))
	}
	if detail := log.evidenceError(cases); detail != "" {
		return out, fmt.Errorf("%s", detail)
	}
	if execution.exitCode != 0 {
		if out.Output == "" {
			return out, fmt.Errorf("go test 未通过，请核对工具链和测试代码")
		}
		return out, fmt.Errorf("go test 失败：%s", out.Output)
	}
	if out.Total == 0 || out.Total != out.Pass {
		return out, fmt.Errorf("go test 没有全部通过的有效用例")
	}
	return out, nil
}

func deliveryGoTestOutput(log *backlogTestLog) string {
	const limit = 8192

	var diag strings.Builder
	// 1) 优先拼装编译错误与根因包，完整保留 file.go:line:col 诊断行，不被后续通过用例日志顶出窗口（#IL281E）。
	if len(log.buildErrors) > 0 || len(log.failedBuildPkgs) > 0 {
		if len(log.failedBuildPkgs) > 0 {
			fmt.Fprintf(&diag, "=== 编译错误（根因包：%s）===\n", strings.Join(log.failedBuildPkgs, "、"))
		} else {
			diag.WriteString("=== 编译错误 ===\n")
		}
		if len(log.buildErrors) > 0 {
			diag.WriteString(strings.Join(log.buildErrors, "\n"))
			diag.WriteByte('\n')
		}
	}

	// 2) 其次拼装失败单测诊断，过滤通过用例的 === RUN / --- PASS / ok 噪声。
	var failedBlocks []string
	for _, tc := range log.cases {
		if tc.row.Status != "failed" {
			continue
		}
		lines := log.failedTestOutputs[tc.key]
		if len(lines) == 0 && tc.row.Actual != "" {
			lines = []string{tc.row.Actual}
		}
		if len(lines) == 0 {
			failedBlocks = append(failedBlocks, fmt.Sprintf("--- FAIL: %s (%s)", tc.row.Name, tc.row.Package))
			continue
		}
		var block strings.Builder
		fmt.Fprintf(&block, "[%s] %s\n", tc.row.Package, tc.row.Name)
		block.WriteString(strings.Join(lines, "\n"))
		failedBlocks = append(failedBlocks, block.String())
	}
	if len(failedBlocks) > 0 {
		if diag.Len() > 0 {
			diag.WriteByte('\n')
		}
		diag.WriteString("=== 失败单测诊断 ===\n")
		diag.WriteString(strings.Join(failedBlocks, "\n"))
	}

	var text string
	if diag.Len() > 0 {
		text = strings.TrimSpace(diag.String())
		// 诊断段首部是最先出现的编译器报错与首个失败用例，超限时优先保留头部而非截尾。
		if len(text) > limit {
			text = strings.ToValidUTF8(text[:limit], "…") + "\n…"
		}
	} else {
		// 既无编译错误也无失败用例时，回退原始尾部日志以保留常规运行线索。
		var output strings.Builder
		for _, line := range bytes.Split(log.content.Bytes(), []byte{'\n'}) {
			if len(line) == 0 {
				continue
			}
			var event struct{ Output string }
			if err := json.Unmarshal(line, &event); err == nil {
				output.WriteString(event.Output)
			} else {
				output.Write(line)
				output.WriteByte('\n')
			}
		}
		text = strings.TrimSpace(output.String())
		if len(text) > limit {
			text = "…" + strings.ToValidUTF8(text[len(text)-limit:], "…")
		}
	}

	if log.eventLost {
		text += "\n" + lostGoTestEvent
	} else if log.clipped {
		text += "\n测试日志超过保留范围"
	}
	return strings.TrimSpace(text)
}

// validateAgentFiles 校验 Agent 定义：JSON 能解析、关键字段在、阶段齐全。
func validateAgentFiles(files map[string]string) (int, []string) {
	total := 0
	var fails []string
	def, ok := files["agent/definition.json"]
	if !ok {
		return 1, []string{"缺少 agent/definition.json"}
	}
	total++
	var m map[string]any
	if err := json.Unmarshal([]byte(def), &m); err != nil {
		return total, []string{"definition.json 不是合法 JSON：" + err.Error()}
	}
	for _, k := range []string{"unit", "name", "version", "stages"} {
		total++
		if _, has := m[k]; !has {
			fails = append(fails, "定义缺少字段 "+k)
		}
	}
	total++
	if st, ok := m["stages"].([]any); !ok || len(st) != 5 {
		fails = append(fails, "Agent 必须走五个阶段")
	}
	return total, fails
}

// Build 真构建。
//
// 编译型产物：go build 出二进制，digest 是二进制字节的 sha256（内容寻址）。
// 非编译型产物（Agent 定义）：digest 是文件内容的 sha256，同样内容寻址。
func (p *Pipeline) Build(ctx context.Context, pbc, commit string, kind domain.UnitKind, files map[string]string, execution ...*domain.ExecutionPlan) (wf.BuildOut, error) {
	if len(execution) != 0 && execution[0] != nil {
		if kind != domain.KindPBC {
			return wf.BuildOut{}, fmt.Errorf("TypeScript 执行方案仅支持 PBC")
		}
		return p.buildNode(ctx, files, execution[0])
	}
	if len(files) == 0 {
		return wf.BuildOut{}, fmt.Errorf("制品里没有可构建的文件")
	}
	if kind != domain.KindAgent {
		if IsJavaVueFiles(files) {
			return p.buildJavaVue(ctx, pbc, commit, files)
		}
		if _, ok := files["go.mod"]; !ok {
			return wf.BuildOut{}, fmt.Errorf("服务制品缺少 go.mod，Go 执行方案需要模块声明")
		}
		dir, err := p.workspace(pbc, commit)
		if err != nil {
			return wf.BuildOut{}, err
		}
		if err := builder.Materialize(dir, toFiles(files)); err != nil {
			return wf.BuildOut{}, err
		}
		target := goBuildTarget(files)
		res, err := builder.BuildPackage(ctx, dir, target)
		if err != nil {
			return wf.BuildOut{}, err
		}
		bin, err := os.ReadFile(res.Binary)
		if err != nil {
			return wf.BuildOut{}, err
		}
		d, size, err := p.Store.Put(bin)
		if err != nil {
			return wf.BuildOut{}, err
		}
		return wf.BuildOut{
			Digest: d, Size: size, Binary: true,
			Detail: fmt.Sprintf("go build %s · %d 字节 · %s", res.Package, size, res.GoVersion),
		}, nil
	}
	// 构建活动可能单独重试，须先确认定义有效再保存内容摘要。
	if _, failures := validateAgentFiles(files); len(failures) != 0 {
		return wf.BuildOut{}, fmt.Errorf("Agent 定义校验失败：%s", strings.Join(failures, "、"))
	}
	// 保留定义制品的摘要算法，旧版本仍可按原规则复算。
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	var buf strings.Builder
	for _, p := range paths {
		fmt.Fprintf(&buf, "%s\n%s\n", p, files[p])
	}
	d, size, err := p.Store.Put([]byte(buf.String()))
	if err != nil {
		return wf.BuildOut{}, err
	}
	return wf.BuildOut{Digest: d, Size: size, Binary: false,
		Detail: fmt.Sprintf("内容摘要（%d 个文件，无独立进程）", len(paths))}, nil
}

// goBuildTarget 统一决定 Go 交付单元的编译入口，保证本地构建与跨架构构建口径一致。
// 保留旧模块的根入口；新版方案只生成 cmd/service 时走子包入口。
func goBuildTarget(files map[string]string) string {
	if files[domain.GoServiceEntry] != "" && !domain.HasRootGoSource(files) {
		return "./cmd/service"
	}
	return "."
}

// BuildGoForTarget 在独立的目标平台子目录下交叉编译静态 Go 二进制（CGO_ENABLED=0），
// 绝不覆盖提交工作区根目录下的本地原生 app.bin，也不改写产物仓库中锁定的原生 digest。
// 仅供远端 SSH SIT 遇到跨架构 Go 产物时按锁定提交重建目标平台可执行文件。
func (p *Pipeline) BuildGoForTarget(ctx context.Context, pbc, commit string, files map[string]string, goos, goarch string) ([]byte, string, error) {
	if len(files) == 0 {
		return nil, "", fmt.Errorf("制品里没有可构建的文件")
	}
	if strings.TrimSpace(files["go.mod"]) == "" {
		return nil, "", fmt.Errorf("服务制品缺少 go.mod，Go 执行方案需要模块声明")
	}
	goos = strings.TrimSpace(goos)
	goarch = strings.TrimSpace(goarch)
	if goos == "" || goarch == "" {
		return nil, "", fmt.Errorf("跨架构构建必须指定目标 GOOS 与 GOARCH")
	}
	base, err := p.workspace(pbc, commit)
	if err != nil {
		return nil, "", err
	}
	// 落盘到 <work>/<pbc>/<commit>/<goos>-<goarch> 独立子目录，避免覆盖本地原生 app.bin，
	// 并在写入前清空该目标子目录以防同提交重试残留旧文件。
	dir := filepath.Join(base, safeName(goos)+"-"+safeName(goarch))
	if err := os.RemoveAll(dir); err != nil {
		return nil, "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, "", err
	}
	if err := builder.Materialize(dir, toFiles(files)); err != nil {
		return nil, "", err
	}
	res, err := builder.BuildPackageForTarget(ctx, dir, goBuildTarget(files), goos, goarch)
	if err != nil {
		return nil, "", err
	}
	bin, err := os.ReadFile(res.Binary)
	if err != nil {
		return nil, "", err
	}
	digest := artifacts.DigestOf(bin)
	if digest != res.Digest {
		return nil, "", fmt.Errorf("跨架构构建产物摘要不一致：构建返回 %s，复算 %s", res.Digest, digest)
	}
	return bin, digest, nil
}

// Deploy 真部署：把产物跑起来，等它健康。
//
// 没有可执行产物（Agent 定义）时如实说「没有独立进程」，不编一个 URL。
func (p *Pipeline) Deploy(ctx context.Context, pbc, env, commit, digest string, binary bool, execution ...*domain.ExecutionPlan) (wf.DeployResult, error) {
	if binary {
		isolated, err := p.Store.RequiresIsolatedRuntime(digest)
		if err != nil {
			return wf.DeployResult{}, err
		}
		if isolated {
			return wf.DeployResult{}, fmt.Errorf("此制品需要独立运行环境，当前本机进程部署不支持")
		}
	}
	if len(execution) != 0 && execution[0] != nil {
		if !binary {
			return wf.DeployResult{}, fmt.Errorf("TypeScript 提交缺少可部署产物")
		}
		return p.deployNode(ctx, pbc, env, commit, digest, execution[0])
	}
	if !binary {
		return wf.DeployResult{Skipped: true, Detail: "该产物没有独立进程（编排 + digest 即交付物）"}, nil
	}
	bin, err := p.Store.Get(digest)
	if err != nil {
		return wf.DeployResult{}, err
	}
	// Spring Boot 打包产物是可执行 JAR（ZIP 魔数 PK\x03\x04），走 java -jar 进程部署。
	if isZipMagic(bin) {
		return p.deployJavaJar(ctx, pbc, env, commit, digest, bin)
	}
	path, err := p.binPath(pbc, env, commit, digest)
	if err != nil {
		return wf.DeployResult{}, err
	}
	// 同一环境重发同一摘要时旧进程可能仍在执行。原子替换路径，旧进程仍可使用原文件，
	// Linux 也允许新部署完整落盘之后再收旧进程。
	tmp, err := os.CreateTemp(filepath.Dir(path), ".app-*.tmp")
	if err != nil {
		return wf.DeployResult{}, err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(bin)
	if err == nil {
		err = tmp.Chmod(0o755)
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return wf.DeployResult{}, err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return wf.DeployResult{}, err
	}
	runtimeEnv, err := p.previewRuntimeEnv(pbc, env)
	if err != nil {
		return wf.DeployResult{}, err
	}
	inst, err := p.Dep.Deploy(ctx, pbc, env, commit, digest, path, runtimeEnv...)
	if err != nil {
		return wf.DeployResult{}, err
	}
	return wf.DeployResult{RuntimeID: inst.RuntimeID, URL: inst.URL, PID: inst.PID, Health: inst.Health}, nil
}

// specDataDir 返回某本账、单元与环境对应的持久化数据目录。
// 该目录落在产物仓库的 spec-data 下，独立于每次运行的临时工作目录，
// 避免版本切换或进程回收清理临时目录时误删业务持久化数据。
func (p *Pipeline) specDataDir(pbc, env string) (string, error) {
	prefix := ""
	if p.Log != nil {
		prefix = p.Log.Prefix()
	}
	identity := artifacts.DigestOf([]byte(prefix + "\x00" + pbc + "\x00" + env))
	dir, err := filepath.Abs(filepath.Join(p.Store.Root(), "spec-data", strings.TrimPrefix(identity, "sha256:")))
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

// previewRuntimeEnv 统一生成本机预览进程的数据目录与单元标识环境变量：
// 同时注入兼容旧脚手架的 I3_SPEC_DATA_DIR 与新版统一的 I3_DATA_DIR、I3_UNIT_ID。
func (p *Pipeline) previewRuntimeEnv(pbc, env string) ([]string, error) {
	dir, err := p.specDataDir(pbc, env)
	if err != nil {
		return nil, err
	}
	return []string{
		"I3_SPEC_DATA_DIR=" + dir,
		"I3_DATA_DIR=" + dir,
		"I3_UNIT_ID=" + pbc,
	}, nil
}

// Stop 停掉某个部署（回滚用）。
func (p *Pipeline) Stop(pbc, env string) { p.Dep.Stop(pbc, env) }

// StopUnit 停掉指定交付单元在全部环境下的本机预览/部署进程（#IL7NK9）。
func (p *Pipeline) StopUnit(unitID string) int {
	if p == nil || p.Dep == nil {
		return 0
	}
	return p.Dep.StopUnit(unitID)
}

// PurgeUnitDirs 安全删除指定交付单元的本地构建工作目录（<WORK_DIR>/<unitID>）
// 与全部环境的本机预览持久化目录（<ARTIFACT_DIR>/spec-data/<hash>）（#IL7NK9）。
func (p *Pipeline) PurgeUnitDirs(unitID string, extraEnvs []string) (int, error) {
	unitID = strings.TrimSpace(unitID)
	if p == nil || unitID == "" || strings.ContainsAny(unitID, `/\`) || unitID == "." || unitID == ".." || strings.Contains(unitID, "..") {
		return 0, fmt.Errorf("单元目录标识非法：%q", unitID)
	}
	removed := 0
	if strings.TrimSpace(p.Work) != "" {
		workDir := filepath.Join(p.Work, unitID)
		if _, err := os.Stat(workDir); err == nil {
			if err := os.RemoveAll(workDir); err != nil {
				return removed, fmt.Errorf("删除单元构建工作目录失败：%w", err)
			}
			removed++
		}
	}
	if p.Store != nil && strings.TrimSpace(p.Store.Root()) != "" {
		prefix := ""
		if p.Log != nil {
			prefix = p.Log.Prefix()
		}
		envs := map[string]bool{"dev": true, "test": true, "SIT": true, "UAT": true, "预发": true, "生产": true}
		for _, env := range extraEnvs {
			if env = strings.TrimSpace(env); env != "" {
				envs[env] = true
			}
		}
		for env := range envs {
			identity := artifacts.DigestOf([]byte(prefix + "\x00" + unitID + "\x00" + env))
			dir := filepath.Join(p.Store.Root(), "spec-data", strings.TrimPrefix(identity, "sha256:"))
			if _, err := os.Stat(dir); err == nil {
				if err := os.RemoveAll(dir); err != nil {
					return removed, fmt.Errorf("删除单元预览数据目录失败：%w", err)
				}
				removed++
			}
		}
	}
	return removed, nil
}

// StopAll 停掉所有部署。服务退出前必须调它——
// 部署起的进程是这个流水线起的，不收就留在机器上。
func (p *Pipeline) StopAll() { p.Dep.StopAll() }

// Alive 判定部署是否还在跑。
func (p *Pipeline) Alive(pbc, env string) bool { return p.Dep.Alive(pbc, env) }

// binPath 给出某次部署用的可执行文件路径。
//
// 文件名按摘要 + 环境分：同一份构建产物推到 SIT 与 UAT，是**两个**正在运行的进程，
// 必须各自有一份文件。归到提交目录下是为了排查时一眼看到它是哪个版本的部署。
// 重发同一版本使用同一路径，部署写入通过原子替换保留旧进程正在使用的文件。
func (p *Pipeline) binPath(pbc, env, commit, digest string) (string, error) {
	dir, err := p.workspace(pbc, commit)
	if err != nil {
		return "", err
	}
	sum := digest
	if i := strings.Index(sum, ":"); i >= 0 {
		sum = sum[i+1:]
	}
	if len(sum) > 16 {
		sum = sum[:16]
	}
	return filepath.Join(dir, "app-"+safeName(env)+"-"+sum+".bin"), nil
}

// safeName 把环境名变成文件名里安全的片段（只留字母数字和横竖线）。
func safeName(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}
	if b.Len() == 0 {
		return "default"
	}
	return b.String()
}

// workspace 给出某个提交的工作目录（同一提交复用，便于复算）。
func (p *Pipeline) workspace(pbc, commit string) (string, error) {
	dir := filepath.Join(p.Work, pbc, commit)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

func toFiles(m map[string]string) []builder.File {
	paths := make([]string, 0, len(m))
	for p := range m {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	out := make([]builder.File, 0, len(paths))
	for _, p := range paths {
		out = append(out, builder.File{Path: p, Content: m[p]})
	}
	return out
}
