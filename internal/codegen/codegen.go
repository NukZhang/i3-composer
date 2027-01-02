// Package codegen 是 X worker 的产物生成器：把一条工作项变成真实的制品内容。
//
// 为什么要有它：以前的「生成制品」只落一条带 note 的版本，内容是空的。
// 于是下游的测试、构建、部署都只能对着空壳编数字——那不是执行侧，
// 是脚手架。这里的生成器产出真的东西：
//
//   - 文档类（PRD / AD / AT / Backlog）：markdown 正文，可读可编辑。
//   - 代码类（code）：一个能 `go build`、能 `go test` 的 Go 模块，
//     没有对应领域实现时只生成标明范围的脚手架。
//
// 生成是确定性的：同样的输入永远得到同样的字节，所以 digest 可复算。
//
// 模板用占位符替换而不是 fmt.Sprintf：生成的代码里有 % 和 {}，
// 交给 Sprintf 会被当成格式符吃掉。
package codegen

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
)

// Spec 是一次生成所需的全部输入。
type Spec struct {
	UnitID      string   // 交付单元 id
	UnitName    string   // 交付单元名
	Kind        string   // pbc | agent | hybrid
	Profile     string   // 业务 PBC 的制品类型，空表示无领域模板
	DemoBilling bool     // 保留显式演示数据的缴费模板
	Accept      []string // 账本中由业务人员填写的工作项口径
	ADText      string   // 单元最新 AD 架构正文，用于按架构声明选择技术栈
	// ADContract 是**已确认**的结构化 AD 契约（Gitee #IL2RJA）。非 nil 时它就是
	// 本单元的权威契约：生成上下文（代码里的契约文件、文档的契约段落）一律读它，
	// 而不是再从 ADText 里猜。nil 表示回退到 ADText——回退原因由调用方写进
	// ADStructure（未确认 / 有阻断 / 没有结构），生成器不自己发明一句解释。
	ADContract *domain.ADContract
	// ADStructure 是「这一版 AD 的契约以谁为准」的结论（Gitee #IL2RJB）。
	// 没有已确认契约时，生成侧从这里取回退原因写进交付说明——原因只由 domain 判，
	// 生成器不自己发明一句解释。nil 表示调用方读不到 AD 结论（判不了）。
	ADStructure   *domain.ADResolution
	ProtoHTML     string // 单元最新已上传的 HTML 交互原型全文，用于 100% 还原原型界面
	ProtoFileName string // 原型文件名（如 prototype.html）
	Title                string   // 工作项标题
	Change               string   // new | feature | defect | backlog | doc
	At                   string   // 时间戳
	ExistingStackFiles   []string // 存量代码树的关键工程清单路径（用于保护已有 go.mod 等存量工程不误切）
	ExistingIsGoScaffold bool     // 存量 Go 代码是否仅为平台生成的最小脚手架
}

// Acceptance 是一条验收标准。
type Acceptance struct {
	ID    string
	Name  string
	Given string
	When  string
	Then  string
}

// Acceptance 是本单元的验收标准清单。
//
// 文档（AT）与代码（单元测试）共用同一份清单：文档里写「Then 什么」，
// 测试里就断言什么。这样「文档说一套、代码做另一套」不会发生。
//
// 有领域模板（material 入库）或显式演示（DemoBilling）时用各自的清单；
// 否则只给「这套骨架本来就能被验的」五条——健康检查、列表、幂等、统计一致、
// 错误可读。业务口径（费率、上限、状态流转）必须来自 spec 制品，
// 不能由模板替客户拍板（#93）。
func (s Spec) Acceptance() []Acceptance {
	if s.Profile == domain.ProfileMaterialInbound {
		return materialAcceptance
	}
	if !s.DemoBilling {
		criteria, _ := s.scaffoldCriteria()
		return criteria
	}
	w := s.Terms().Word
	return []Acceptance{
		{ID: "AC-1", Name: "健康检查可用", Given: "服务已启动", When: "请求 /healthz", Then: "返回 200 且带单元标识"},
		{ID: "AC-2", Name: w + "列表可读", Given: "单元内有若干条" + w, When: "请求列表接口", Then: "返回非空列表，每条都有 id 与业务字段"},
		{ID: "AC-3", Name: "批量生成幂等", Given: "带同一个幂等键提交两次", When: "调用生成接口", Then: "只入账一次，第二次返回同一结果"},
		{ID: "AC-4", Name: "统计口径一致", Given: "列表非空", When: "请求统计接口", Then: "条数与列表一致"},
		{ID: "AC-5", Name: "错误可读", Given: "请求体不是合法 JSON", When: "调用生成接口", Then: "返回 400 且带一句原因"},
	}
}

// render 做占位符替换。{{KEY}} 会被替换成对应值。
func render(tmpl string, subs map[string]string) string {
	pairs := make([]string, 0, len(subs)*2)
	for k, v := range subs {
		pairs = append(pairs, "{{"+k+"}}", v)
	}
	return strings.NewReplacer(pairs...).Replace(tmpl)
}

// Docs 生成文档类制品的 markdown 正文。
//
// AT 由 ATText 统一给出：有结构化设计时渲染设计口径，没有时沿用原模板。
func Docs(s Spec) map[domain.Artifact]string {
	if !s.DemoBilling && s.Profile != domain.ProfileMaterialInbound {
		out := s.scaffoldDocs()
		out[domain.AT] = s.ATText()
		return out
	}
	out := map[domain.Artifact]string{}
	out[domain.PRD] = s.prd()
	out[domain.Proto] = s.proto()
	out[domain.AD] = s.ad()
	out[domain.AT] = s.ATText()
	out[domain.Backlog] = s.backlog()
	return out
}

// structuredAT 在契约带验收场景时渲染结构化 AT（Gitee #IL48ZS T7）。
//
// 走「设计优先、模板兜底」：有已确认且已授权的契约、且契约里真的有
// AcceptanceScenarios，才用确定性渲染；其余一律沿用原来的模板路径——旧单元
// 没有结构化设计，不能一刀切死。
//
// 渲染不调模型，也不写执行状态：同一份契约永远得到同一串字节。
func (s Spec) structuredAT() (string, bool) {
	if s.ADContract == nil || len(s.ADContract.AcceptanceScenarios) == 0 {
		return "", false
	}
	md, _ := domain.RenderATFromDesign(*s.ADContract)
	return md, true
}

// ATText 给出这一版 AT 的正文（结构化优先，模板兜底）。
//
// 清单与文档必须从同一份正文派生：pipeline.Acceptances 走的就是它，避免出现
// 「AT 里写 AT-001、账本里记 AC-1」这种文档说一套、账本里没有的情况。
func (s Spec) ATText() string {
	if md, ok := s.structuredAT(); ok {
		return md
	}
	if !s.DemoBilling && s.Profile != domain.ProfileMaterialInbound {
		// 模板路径里 AT 由 scaffoldDocs 一并产出（含占位标识与待补口径）：
		// 这里取同一份产出，单独再拼一份会与文档里那一版不一致。
		return s.scaffoldDocs()[domain.AT]
	}
	return s.at()
}

// proto 是原型说明：这块交付物长什么样、用户怎么用它。
func (s Spec) proto() string {
	if s.Profile == domain.ProfileMaterialInbound {
		return "# 材料入库原型\n\n入库单按类型带出来源单据、资产归属与财务口径，提交前核对计划余量。库房收发存明细支持按入库单号追溯。可操作界面随当前构建的业务制品发布。"
	}
	return render(protoTmpl, map[string]string{
		"UNIT": s.UnitName, "TITLE": s.Title, "AT": s.At,
	})
}

func (s Spec) prd() string {
	if s.Profile == domain.ProfileMaterialInbound {
		return "# 材料入库\n\n支持采购入库和甲供入库。确认前核对来源与计划余量，确认后按单号追溯材料、数量及归属。"
	}
	goal := map[string]string{
		"new":     "新增一个此前不存在的交付能力",
		"feature": "在已有能力上扩展边界",
		"defect":  "修掉一个已经暴露的问题",
		"backlog": "把待办登记进需求池",
		"doc":     "只补文档，不动行为",
	}[s.Change]
	if goal == "" {
		goal = "交付一件可验收的东西"
	}
	return render(prdTmpl, map[string]string{
		"UNIT": s.UnitName, "TITLE": s.Title, "AT": s.At, "GOAL": goal,
	})
}

func (s Spec) ad() string {
	if s.Profile == domain.ProfileMaterialInbound {
		return "# 材料入库技术方案\n\nPOST /api/inbounds 校验来源、库房、单位及余量。确认事实固化入库明细与扣减后余量，GET /api/inbounds/{单号} 回放追溯。数量按千分位整数存算。"
	}
	return render(adTmpl, map[string]string{
		"UNIT": s.UnitName, "TITLE": s.Title, "AT": s.At, "PLURAL": s.Terms().Plural,
	})
}

func (s Spec) at() string {
	return render(atTmpl, map[string]string{
		"UNIT": s.UnitName, "TITLE": s.Title, "AT": s.At, "AC": s.acceptance(),
	})
}

func (s Spec) acceptance() string {
	var b strings.Builder
	for _, a := range s.Acceptance() {
		fmt.Fprintf(&b, "### %s %s\n- Given：%s\n- When：%s\n- Then：%s\n\n", a.ID, a.Name, a.Given, a.When, a.Then)
	}
	return b.String()
}

func (s Spec) backlog() string {
	var b strings.Builder
	b.WriteString(render(backlogTmpl, map[string]string{
		"UNIT": s.UnitName, "TITLE": s.Title, "AT": s.At, "ID": s.UnitID,
	}))
	for _, a := range s.Acceptance() {
		fmt.Fprintf(&b, "- [ ] %s 实现并自测：%s\n", a.ID, a.Then)
	}
	return b.String()
}

// Code 生成代码类制品：一个能编译、能测试的 Go 模块。
//
// 有领域模板（material 入库）或显式演示（DemoBilling）时走各自实现；
// 否则生成通用骨架——它实现的是 AT 里与业务无关的那几条
// （健康、列表、幂等、统计一致），`go test` 跑的是真实现，
// 而不是对着空壳编出来的条数。术语跟标题走，不夹带写死口径（#93）。
func Code(s Spec) map[string]string {
	if s.Profile == domain.ProfileMaterialInbound {
		return materialCode(s)
	}
	if !s.DemoBilling {
		return s.scaffoldCode()
	}
	subs := codeSubs(s)
	subs["UNITID"] = s.UnitID
	return map[string]string{
		"go.mod":       render(goModTmpl, subs),
		"main.go":      render(mainTmpl, subs),
		"main_test.go": render(mainTestTmpl, subs),
	}
}

// Files 把代码制品落成「路径 → 内容」的形式，顺序稳定：
// map 遍历顺序不定，而 digest 必须与顺序无关。
func Files(s Spec) []File {
	m := Code(s)
	paths := make([]string, 0, len(m))
	for p := range m {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	out := make([]File, 0, len(paths))
	for _, p := range paths {
		out = append(out, File{Path: p, Content: m[p]})
	}
	return out
}

// File 是一个文件。
type File struct {
	Path    string
	Content string
}

// JSON 是给 Agent 定义用的稳定 JSON 编码。
func JSON(v any) string {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return "{}"
	}
	return string(b)
}

// ADContractFiles 把已确认的结构化 AD 契约落成生成上下文里的一个文件（Gitee #IL2RJA）。
//
// 为什么落成文件而不是塞进模板字符串：契约要能被生成侧和评审侧按字段读，
// JSON 不依赖渲染风格；同一份契约渲染出的字节与顺序都是确定的，digest 可复算。
//
// 只有 ADContract 非 nil（已确认且校验通过）时才产出。未确认时返回空表——
// 宁可不带契约，也不能把一份没人确认过的结构当成权威塞进交付物。
func ADContractFiles(s Spec) map[string]string {
	if s.ADContract == nil {
		return nil
	}
	return map[string]string{
		"ad-contract.json": domain.RenderADContract(*s.ADContract),
	}
}
