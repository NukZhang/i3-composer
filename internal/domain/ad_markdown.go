package domain

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// 结构化 AD 契约的无损、确定性 Markdown 渲染器（Gitee #IL7KX4）。
//
// 设计原则：
//   - 单一事实源：ver.Structured（ADContract v2）仍是页面可视化评审、确定性校验闸、
//     授权摘要与代码生成的权威源；docs/ad.md 是由本文件纯函数无损派生的完整中文
//     Markdown 正文，便于人评审、Git 行级 diff 追踪及下游 Backlog/Spec/Plan 消费；
//   - 字节级确定性：不读时钟、不遍历未排序 map，同一输入任意次调用逐字节一致；
//   - 零误报冲突：首行写入 `<!-- ginloop:ad-markdown-generated schema=N digest=sha256:... -->`，
//     其中 digest 复用 ADStructureDigest（不改动既有摘要语义）；ResolveADStructure 校验
//     摘要一致时跳过由 Mermaid/DLQ/引文造成的假 ADMarkdownConflicts，一旦人工改动正文则
//     立即恢复真实漂移检测。

const adMarkdownGeneratedPrefix = "<!-- ginloop:ad-markdown-generated "

var adMarkdownGeneratedDigestRe = regexp.MustCompile(`^<!--\s*ginloop:ad-markdown-generated\b[^>]*\bdigest=(sha256:[0-9a-f]{64})\b[^>]*-->$`)

// ADMarkdownMeta 是渲染 AD Markdown 时附带的外部上下文元数据（项目/单元/版本/确认与授权状态）。
// 全部字段均可选，缺省时自动从 ADContract 自身字段补齐，绝不编造不存在的值。
type ADMarkdownMeta struct {
	ProjectID   string
	ProjectName string
	UnitID      string
	UnitName    string
	Version     string
	StageScope  string
	RunID       string
	By          string
	At          string
	Confirmed   bool
	ConfirmedBy string
	ConfirmedAt string
	Authorized  bool
	GrantID     string
}

// IsGeneratedADMarkdown 判一份 AD Markdown 正文是否由 RenderADMarkdown / RenderProjectMacroADMarkdown 自动派生。
func IsGeneratedADMarkdown(md string) bool {
	first := adMarkdownFirstNonEmptyLine(md)
	return strings.HasPrefix(first, adMarkdownGeneratedPrefix) && strings.HasSuffix(first, "-->")
}

// ADMarkdownGeneratedDigest 读取自动派生 Markdown 首行记录的结构内容摘要（sha256:...）。
// 若正文不是自动派生格式或缺少合法摘要，返回 "", false。
func ADMarkdownGeneratedDigest(md string) (string, bool) {
	first := adMarkdownFirstNonEmptyLine(md)
	if !strings.HasPrefix(first, adMarkdownGeneratedPrefix) {
		return "", false
	}
	m := adMarkdownGeneratedDigestRe.FindStringSubmatch(first)
	if len(m) != 2 {
		return "", false
	}
	return m[1], true
}

func adMarkdownFirstNonEmptyLine(md string) string {
	s := strings.TrimPrefix(md, "\ufeff")
	for _, raw := range strings.Split(s, "\n") {
		line := strings.TrimSpace(raw)
		if line != "" {
			return line
		}
	}
	return ""
}

// EffectiveADMarkdown 读出一版 AD 的有效 Markdown 正文：
// 优先返回账本中已持久化的 v.MD；当历史版本仅存 Structured（v.MD 为空）且不是纯宏观骨架时，
// 读时确定性兜底渲染，确保存量单元无需重跑模型即可通过 Backlog 前置检查与 Spec/Plan 消费。
func EffectiveADMarkdown(v Version, meta ADMarkdownMeta) string {
	if strings.TrimSpace(v.MD) != "" {
		return v.MD
	}
	if v.Structured == nil || v.Structured.IsMacroSkeleton() {
		return ""
	}
	if strings.TrimSpace(meta.Version) == "" {
		meta.Version = v.V
	}
	if strings.TrimSpace(meta.By) == "" {
		meta.By = v.By
	}
	if strings.TrimSpace(meta.At) == "" {
		meta.At = v.At
	}
	return RenderADMarkdown(*v.Structured, meta)
}

// RenderADMarkdown 将 ADContract 无损、确定性地渲染为 13 章节完整中文 Markdown 文档。
func RenderADMarkdown(c ADContract, meta ADMarkdownMeta) string {
	norm := NormalizeADContract(c)
	schemaVer := EffectiveADSchemaVersion(norm)
	digest := ADStructureDigest(norm)
	idx := newADMDIndex(norm)

	scope := strings.TrimSpace(meta.StageScope)
	if scope == "" {
		scope = strings.TrimSpace(norm.StageScope)
	}
	if scope == "" {
		if schemaVer >= ADContractSchemaVersion {
			scope = ADStageScopeFull
		} else {
			scope = "legacy_v1"
		}
	}
	confirmed := meta.Confirmed || norm.Confirmed
	confirmedBy := firstMDNonEmpty(meta.ConfirmedBy, norm.ConfirmedBy)
	confirmedAt := firstMDNonEmpty(meta.ConfirmedAt, norm.ConfirmedAt)
	runID := strings.TrimSpace(meta.RunID)
	if runID == "" && norm.SourceVersions != nil && strings.TrimSpace(norm.SourceVersions.MacroRunID) != "" && scope == ADStageScopeMacroSkeleton {
		runID = strings.TrimSpace(norm.SourceVersions.MacroRunID)
	}

	titleSubject := firstMDNonEmpty(meta.UnitName)
	if titleSubject == "" && len(norm.PBCs) == 1 {
		titleSubject = firstMDNonEmpty(norm.PBCs[0].Name, norm.PBCs[0].ID)
	}
	if titleSubject == "" {
		titleSubject = firstMDNonEmpty(meta.UnitID, meta.ProjectName, meta.ProjectID, "架构设计")
	}

	var b strings.Builder
	fmt.Fprintf(&b, "%sschema=%d digest=%s -->\n\n", adMarkdownGeneratedPrefix, schemaVer, digest)
	if strings.TrimSpace(meta.Version) != "" {
		fmt.Fprintf(&b, "# %s · 架构设计文档（AD %s）\n\n", titleSubject, strings.TrimSpace(meta.Version))
	} else {
		fmt.Fprintf(&b, "# %s · 架构设计文档（AD）\n\n", titleSubject)
	}
	if norm.IsMacroSkeleton() {
		b.WriteString("> **提示**：当前版本为阶段一宏观战略骨架（`macro_skeleton`），仅含宏观领域与 PBC 边界，尚未生成 C–F 详细设计（聚合、物理表、接口、事件与时序）。\n\n")
	}

	// ---------- 1. 文档元信息与上游追溯指纹 ----------
	b.WriteString("## 1. 文档元信息与上游追溯指纹\n\n")
	b.WriteString("| 字段 | 值 |\n| --- | --- |\n")
	if meta.ProjectName != "" || meta.ProjectID != "" {
		fmt.Fprintf(&b, "| 所属项目 | %s |\n", mdCell(formatIDName(meta.ProjectID, meta.ProjectName)))
	}
	if meta.UnitName != "" || meta.UnitID != "" {
		fmt.Fprintf(&b, "| 交付单元 | %s |\n", mdCell(formatIDName(meta.UnitID, meta.UnitName)))
	}
	if len(norm.PBCs) == 1 {
		fmt.Fprintf(&b, "| 目标 PBC | %s |\n", mdCell(formatIDName(norm.PBCs[0].ID, norm.PBCs[0].Name)))
	}
	if strings.TrimSpace(meta.Version) != "" {
		fmt.Fprintf(&b, "| AD 版本 | `%s` |\n", mdCell(meta.Version))
	}
	fmt.Fprintf(&b, "| 契约粒度 | `%s`（%s） |\n", mdCell(scope), mdCell(adStageScopeLabel(scope)))
	fmt.Fprintf(&b, "| Schema 版本 | `v%d` |\n", schemaVer)
	fmt.Fprintf(&b, "| 结构内容摘要 | `%s` |\n", digest)
	if strings.TrimSpace(norm.ExtractedFrom) != "" {
		fmt.Fprintf(&b, "| 派生来源 | `%s` |\n", mdCell(norm.ExtractedFrom))
	}
	if runID != "" {
		fmt.Fprintf(&b, "| 设计运行号 | `%s` |\n", mdCell(runID))
	}
	if strings.TrimSpace(meta.By) != "" {
		fmt.Fprintf(&b, "| 产出方 | %s |\n", mdCell(meta.By))
	}
	if strings.TrimSpace(meta.At) != "" {
		fmt.Fprintf(&b, "| 产出时间 | %s |\n", mdCell(meta.At))
	}
	confirmText := "未确认"
	if confirmed {
		confirmText = "已确认"
		if confirmedBy != "" || confirmedAt != "" {
			confirmText += fmt.Sprintf("（%s / %s）", mdDash(confirmedBy), mdDash(confirmedAt))
		}
	}
	fmt.Fprintf(&b, "| 结构确认状态 | %s |\n", mdCell(confirmText))
	authText := "未授权"
	if meta.Authorized {
		authText = "已授权"
		if strings.TrimSpace(meta.GrantID) != "" {
			authText += "（`" + strings.TrimSpace(meta.GrantID) + "`）"
		}
	}
	fmt.Fprintf(&b, "| 构建授权状态 | %s |\n", mdCell(authText))

	if sv := norm.SourceVersions; sv != nil {
		b.WriteString("\n### 1.1 上游输入源版本指纹（`sourceVersions`）\n\n")
		b.WriteString("| 上游制品 | 版本 / 运行号 | 内容摘要（SHA-256） | 备注 |\n| --- | --- | --- | --- |\n")
		writeSourceVersionRow(&b, "项目 BRD", sv.BRD, sv.BRDDigest, "")
		macroRef := firstMDNonEmpty(sv.MacroRunID, sv.MacroAD)
		writeSourceVersionRow(&b, "项目宏观 AD", macroRef, "", "")
		prdNote := ""
		if sv.SkipPRD {
			prdNote = "显式跳过 PRD 快速生成"
		}
		writeSourceVersionRow(&b, "本 PBC PRD", sv.PRD, sv.PRDDigest, prdNote)
		writeSourceVersionRow(&b, "本 PBC AT", sv.AT, sv.ATDigest, "")
		writeSourceVersionRow(&b, "本 PBC 原型", sv.Proto, sv.ProtoDigest, "")
	}

	// ---------- 2. 宏观战略与 PBC 边界 ----------
	b.WriteString("\n## 2. 宏观战略与 PBC 边界\n\n")
	writeStrategicSection(&b, norm, idx, false)

	// ---------- 3. 业务事实与需求基线 ----------
	b.WriteString("\n## 3. 业务事实与需求基线\n\n")
	writeBusinessFactsSection(&b, norm, idx)

	// ---------- 4. 四色领域概念模型 ----------
	b.WriteString("\n## 4. 四色领域概念模型\n\n")
	writeConceptsSection(&b, norm, idx)

	// ---------- 5. PBC 技术架构与资源归属 ----------
	b.WriteString("\n## 5. PBC 技术架构与资源归属\n\n")
	writeTechnicalArchSection(&b, norm, idx)

	// ---------- 6. DDD 战术领域模型 ----------
	b.WriteString("\n## 6. DDD 战术领域模型\n\n")
	writeTacticalSection(&b, norm, idx)

	// ---------- 7. 物理数据模型与迁移 ----------
	b.WriteString("\n## 7. 物理数据模型与迁移\n\n")
	writePhysicalModelSection(&b, norm, idx)

	// ---------- 8. 接口契约（南北向 / 东西向） ----------
	b.WriteString("\n## 8. 接口契约（南北向 / 东西向）\n\n")
	writeAPIsSection(&b, norm, idx)

	// ---------- 9. 事件契约与可靠投递规范 ----------
	b.WriteString("\n## 9. 事件契约与可靠投递规范\n\n")
	writeEventsSection(&b, norm, idx)

	// ---------- 10. 交互时序（系统跨域 / PBC 域内） ----------
	b.WriteString("\n## 10. 交互时序（系统跨域 / PBC 域内）\n\n")
	writeSequencesSection(&b, norm, idx)

	// ---------- 11. 验收设计（AT 用例、活动流与追溯矩阵） ----------
	b.WriteString("\n## 11. 验收设计（AT 用例、活动流与追溯矩阵）\n\n")
	writeAcceptanceSection(&b, norm, idx)

	// ---------- 12. 架构决策记录（ADR） ----------
	b.WriteString("\n## 12. 架构决策记录（ADR）\n\n")
	writeDecisionsSection(&b, norm, idx)

	// ---------- 13. 待确认问题与对象级确认台账 ----------
	b.WriteString("\n## 13. 待确认问题与对象级确认台账\n\n")
	writeQuestionsAndConfirmAuditSection(&b, norm)

	return strings.TrimRight(b.String(), "\n") + "\n"
}

// RenderProjectMacroADMarkdown 将项目级宏观 AD 快照渲染为独立可追踪的 docs/project-ad.md。
func RenderProjectMacroADMarkdown(c ADContract, meta ADMarkdownMeta) string {
	norm := NormalizeADContract(c)
	schemaVer := EffectiveADSchemaVersion(norm)
	digest := ADStructureDigest(norm)
	idx := newADMDIndex(norm)

	title := firstMDNonEmpty(meta.ProjectName, meta.ProjectID, "项目级宏观架构设计")
	scope := firstMDNonEmpty(meta.StageScope, norm.StageScope, ADDesignModeMacro)

	var b strings.Builder
	fmt.Fprintf(&b, "%sschema=%d digest=%s -->\n\n", adMarkdownGeneratedPrefix, schemaVer, digest)
	fmt.Fprintf(&b, "# %s · 项目级宏观架构设计（Project AD）\n\n", title)

	b.WriteString("## 1. 宏观运行元信息\n\n")
	b.WriteString("| 字段 | 值 |\n| --- | --- |\n")
	if meta.ProjectName != "" || meta.ProjectID != "" {
		fmt.Fprintf(&b, "| 所属项目 | %s |\n", mdCell(formatIDName(meta.ProjectID, meta.ProjectName)))
	}
	if strings.TrimSpace(meta.RunID) != "" {
		fmt.Fprintf(&b, "| 宏观运行号 | `%s` |\n", mdCell(meta.RunID))
	}
	if strings.TrimSpace(meta.Version) != "" {
		fmt.Fprintf(&b, "| 锁定 BRD 版本 | `%s` |\n", mdCell(meta.Version))
	}
	fmt.Fprintf(&b, "| 运行模式 | `%s` |\n", mdCell(scope))
	fmt.Fprintf(&b, "| Schema 版本 | `v%d` |\n", schemaVer)
	fmt.Fprintf(&b, "| 结构内容摘要 | `%s` |\n", digest)
	if strings.TrimSpace(meta.By) != "" {
		fmt.Fprintf(&b, "| 执行者 / 模型 | %s |\n", mdCell(meta.By))
	}
	if strings.TrimSpace(meta.At) != "" {
		fmt.Fprintf(&b, "| 完成时间 | %s |\n", mdCell(meta.At))
	}
	fmt.Fprintf(&b, "| 规模摘要 | 领域 %d / 子域 %d / 限界上下文 %d / 上下文映射 %d / PBC %d / 概念 %d / 需求 %d |\n",
		len(norm.Domains), len(norm.Subdomains), len(norm.BoundedContexts),
		len(norm.ContextMappings), len(norm.PBCs), len(norm.Concepts), len(norm.Requirements))

	b.WriteString("\n## 2. 战略域划分与 PBC 边界总览\n\n")
	writeStrategicSection(&b, norm, idx, true)

	b.WriteString("\n## 3. 业务事实与需求基线\n\n")
	writeBusinessFactsSection(&b, norm, idx)

	b.WriteString("\n## 4. 四色领域概念模型\n\n")
	writeConceptsSection(&b, norm, idx)

	if len(norm.OpenQuestions) > 0 {
		b.WriteString("\n## 5. 待确认问题（Open Questions）\n\n")
		writeOpenQuestionsTable(&b, norm.OpenQuestions)
	}
	if len(norm.Decisions) > 0 {
		b.WriteString("\n## 6. 项目级架构决策记录（ADR）\n\n")
		writeDecisionsSection(&b, norm, idx)
	}
	return strings.TrimRight(b.String(), "\n") + "\n"
}

// ---------- 索引与名称解析（纯查找，绝不依赖 map 遍历顺序） ----------

type adMDIndex struct {
	domains    map[string]string
	subdomains map[string]string
	contexts   map[string]string
	pbcs       map[string]string
	concepts   map[string]string
	actors     map[string]string
	aggregates map[string]string
	components map[string]string
	tables     map[string]string
	useCases   map[string]string
	scenarios  map[string]string
	reqs       map[string]string
	rules      map[string]string
	allLabels  map[string]string
}

func newADMDIndex(c ADContract) adMDIndex {
	idx := adMDIndex{
		domains:    map[string]string{},
		subdomains: map[string]string{},
		contexts:   map[string]string{},
		pbcs:       map[string]string{},
		concepts:   map[string]string{},
		actors:     map[string]string{},
		aggregates: map[string]string{},
		components: map[string]string{},
		tables:     map[string]string{},
		useCases:   map[string]string{},
		scenarios:  map[string]string{},
		reqs:       map[string]string{},
		rules:      map[string]string{},
		allLabels:  map[string]string{},
	}
	reg := func(m map[string]string, id, name string) {
		id = strings.TrimSpace(id)
		name = strings.TrimSpace(name)
		if id == "" {
			return
		}
		if name != "" {
			m[id] = name
			if _, ok := idx.allLabels[id]; !ok {
				idx.allLabels[id] = name
			}
		}
	}
	for _, x := range c.Domains {
		reg(idx.domains, x.ID, x.Name)
	}
	for _, x := range c.Subdomains {
		reg(idx.subdomains, x.ID, x.Name)
	}
	for _, x := range c.BoundedContexts {
		reg(idx.contexts, x.ID, x.Name)
	}
	for _, x := range c.PBCs {
		reg(idx.pbcs, x.ID, x.Name)
	}
	for _, x := range c.Concepts {
		reg(idx.concepts, x.ID, x.Name)
	}
	for _, x := range c.Actors {
		reg(idx.actors, x.ID, x.Name)
	}
	for _, x := range c.Aggregates {
		reg(idx.aggregates, x.ID, x.Name)
	}
	for _, x := range c.Components {
		reg(idx.components, x.ID, x.Name)
	}
	for _, x := range c.Tables {
		label := strings.TrimSpace(x.Name)
		if cn := strings.TrimSpace(x.CnName); cn != "" {
			label = label + "（" + cn + "）"
		}
		reg(idx.tables, x.ID, label)
	}
	for _, x := range c.UseCases {
		reg(idx.useCases, x.ID, x.Name)
	}
	for _, x := range c.Scenarios {
		reg(idx.scenarios, x.ID, x.Name)
	}
	for _, x := range c.Requirements {
		reg(idx.reqs, x.ID, firstMDNonEmpty(x.Title, x.Text))
	}
	for _, x := range c.BusinessRules {
		reg(idx.rules, x.ID, x.Statement)
	}
	for _, x := range c.APIs {
		if id := strings.TrimSpace(x.ID); id != "" {
			label := firstMDNonEmpty(x.Name, strings.TrimSpace(x.Method+" "+x.Path))
			idx.allLabels[id] = label
		}
	}
	for _, x := range c.Events {
		if id := strings.TrimSpace(x.ID); id != "" {
			idx.allLabels[id] = firstMDNonEmpty(x.Name, x.Topic)
		}
	}
	for _, x := range c.AcceptanceScenarios {
		if id := strings.TrimSpace(x.ID); id != "" && strings.TrimSpace(x.Name) != "" {
			idx.allLabels[id] = strings.TrimSpace(x.Name)
		}
	}
	return idx
}

func (idx adMDIndex) ref(m map[string]string, id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return "—"
	}
	if name := m[id]; name != "" && name != id {
		return fmt.Sprintf("`%s` %s", id, name)
	}
	return "`" + id + "`"
}

func (idx adMDIndex) anyRef(id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return "—"
	}
	if name := idx.allLabels[id]; name != "" && name != id {
		return fmt.Sprintf("`%s` %s", id, name)
	}
	return "`" + id + "`"
}

func (idx adMDIndex) refs(m map[string]string, ids []string) string {
	if len(ids) == 0 {
		return "—"
	}
	parts := make([]string, 0, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if m != nil {
			parts = append(parts, idx.ref(m, id))
		} else {
			parts = append(parts, idx.anyRef(id))
		}
	}
	if len(parts) == 0 {
		return "—"
	}
	return strings.Join(parts, "、")
}

// ---------- 各章节渲染 ----------

func writeSourceVersionRow(b *strings.Builder, label, ver, digest, note string) {
	if strings.TrimSpace(ver) == "" && strings.TrimSpace(digest) == "" && strings.TrimSpace(note) == "" {
		fmt.Fprintf(b, "| %s | 未记录 | — | — |\n", mdCell(label))
		return
	}
	verCell := "—"
	if strings.TrimSpace(ver) != "" {
		verCell = "`" + strings.TrimSpace(ver) + "`"
	}
	digCell := "—"
	if strings.TrimSpace(digest) != "" {
		digCell = "`" + strings.TrimSpace(digest) + "`"
	}
	fmt.Fprintf(b, "| %s | %s | %s | %s |\n", mdCell(label), mdCell(verCell), mdCell(digCell), mdCell(mdDash(note)))
}

func writeStrategicSection(b *strings.Builder, c ADContract, idx adMDIndex, includeMacroFlow bool) {
	if len(c.Domains) == 0 && len(c.Subdomains) == 0 && len(c.BoundedContexts) == 0 &&
		len(c.ContextMappings) == 0 && len(c.PBCs) == 0 && len(c.Dependencies) == 0 {
		b.WriteString("暂无宏观战略与边界声明。\n")
		return
	}
	if len(c.Domains) > 0 {
		b.WriteString("### 2.1 顶层业务领域（Domains）\n\n")
		b.WriteString("| ID | 领域名称 | 决策状态 |\n| --- | --- | --- |\n")
		for _, d := range c.Domains {
			fmt.Fprintf(b, "| `%s` | %s | %s |\n", mdCell(mdDash(d.ID)), mdCell(mdDash(d.Name)), mdCell(mdDash(d.DecisionStatus)))
		}
		b.WriteString("\n")
	}
	if len(c.Subdomains) > 0 {
		b.WriteString("### 2.2 子域（Subdomains）\n\n")
		b.WriteString("| ID | 子域名称 | 类型 | 所属领域 |\n| --- | --- | --- | --- |\n")
		for _, s := range c.Subdomains {
			fmt.Fprintf(b, "| `%s` | %s | %s | %s |\n",
				mdCell(mdDash(s.ID)), mdCell(mdDash(s.Name)), mdCell(subdomainKindLabel(s.Kind)), mdCell(idx.ref(idx.domains, s.DomainID)))
		}
		b.WriteString("\n")
	}
	if len(c.BoundedContexts) > 0 {
		b.WriteString("### 2.3 限界上下文（Bounded Contexts）\n\n")
		b.WriteString("| ID | 上下文名称 | 所属子域 |\n| --- | --- | --- |\n")
		for _, bc := range c.BoundedContexts {
			fmt.Fprintf(b, "| `%s` | %s | %s |\n",
				mdCell(mdDash(bc.ID)), mdCell(mdDash(bc.Name)), mdCell(idx.ref(idx.subdomains, bc.SubdomainID)))
		}
		b.WriteString("\n")
	}
	if len(c.ContextMappings) > 0 {
		b.WriteString("### 2.4 上下文映射关系（Context Mappings）\n\n")
		b.WriteString("| ID | 上游上下文（提供方） | 下游上下文（消费方） | 映射模式 |\n| --- | --- | --- | --- |\n")
		for _, m := range c.ContextMappings {
			fmt.Fprintf(b, "| `%s` | %s | %s | %s |\n",
				mdCell(mdDash(m.ID)), mdCell(idx.ref(idx.contexts, m.FromContextID)),
				mdCell(idx.ref(idx.contexts, m.ToContextID)), mdCell(mdDash(m.Kind)))
		}
		b.WriteString("\n")
	}
	if len(c.PBCs) > 0 {
		b.WriteString("### 2.5 业务能力包（PBC）边界清单\n\n")
		b.WriteString("| ID | 名称 | 归属上下文 | 部署单元 | 职责 | 边界 | 依赖上游 PBC | 归属能力/需求 |\n| --- | --- | --- | --- | --- | --- | --- | --- |\n")
		for _, p := range c.PBCs {
			fmt.Fprintf(b, "| `%s` | %s | %s | %s | %s | %s | %s | %s |\n",
				mdCell(mdDash(p.ID)), mdCell(mdDash(p.Name)), mdCell(idx.ref(idx.contexts, p.ContextID)),
				mdCell(mdCodeOrDash(p.DeploymentID)), mdCell(mdDash(p.Responsibility)), mdCell(mdDash(p.Boundary)),
				mdCell(idx.refs(idx.pbcs, p.DependsOnPBCIDs)), mdCell(joinCodeList(p.CapabilityRefs)))
		}
		b.WriteString("\n")
	}
	if includeMacroFlow && (len(c.ContextMappings) > 0 || len(c.PBCs) > 0) {
		b.WriteString("### 2.6 宏观上下文与 PBC 协作关系图\n\n```mermaid\nflowchart LR\n")
		for _, p := range c.PBCs {
			if strings.TrimSpace(p.ID) == "" {
				continue
			}
			fmt.Fprintf(b, "  %s[\"%s %s\"]\n", mmdIdent("PBC", p.ID), mmdQuote(p.ID), mmdQuote(p.Name))
		}
		hasPBCEdge := false
		for _, p := range c.PBCs {
			for _, dep := range p.DependsOnPBCIDs {
				dep = strings.TrimSpace(dep)
				if dep == "" || strings.TrimSpace(p.ID) == "" {
					continue
				}
				fmt.Fprintf(b, "  %s -->|依赖| %s\n", mmdIdent("PBC", p.ID), mmdIdent("PBC", dep))
				hasPBCEdge = true
			}
		}
		if !hasPBCEdge && len(c.ContextMappings) > 0 {
			for _, bc := range c.BoundedContexts {
				if strings.TrimSpace(bc.ID) == "" {
					continue
				}
				fmt.Fprintf(b, "  %s[\"%s %s\"]\n", mmdIdent("CTX", bc.ID), mmdQuote(bc.ID), mmdQuote(bc.Name))
			}
			for _, m := range c.ContextMappings {
				if strings.TrimSpace(m.FromContextID) == "" || strings.TrimSpace(m.ToContextID) == "" {
					continue
				}
				lbl := firstMDNonEmpty(m.Kind, "mapping")
				fmt.Fprintf(b, "  %s -->|\"%s\"| %s\n",
					mmdIdent("CTX", m.FromContextID), mmdQuote(lbl), mmdIdent("CTX", m.ToContextID))
			}
		}
		b.WriteString("```\n\n")
	}
	if len(c.Dependencies) > 0 {
		// 标题保留「依赖」关键词且表头采用「单元 | 类型 | 引用」，兼容 ExtractADStructure。
		b.WriteString("### 2.7 跨单元显式依赖\n\n")
		b.WriteString("| 单元 | 类型 | 引用 |\n| --- | --- | --- |\n")
		for _, d := range c.Dependencies {
			fmt.Fprintf(b, "| `%s` | `%s` | `%s` |\n",
				mdCell(mdDash(d.Unit)), mdCell(mdDash(d.Kind)), mdCell(mdDash(d.Ref)))
		}
		b.WriteString("\n")
	}
}

func writeBusinessFactsSection(b *strings.Builder, c ADContract, idx adMDIndex) {
	if len(c.Requirements) == 0 && len(c.Actors) == 0 && len(c.Scenarios) == 0 && len(c.BusinessRules) == 0 {
		b.WriteString("暂无业务事实记录。\n")
		return
	}
	if len(c.Requirements) > 0 {
		b.WriteString("### 3.1 业务需求清单（Requirements）\n\n")
		b.WriteString("| ID | 标题 | 归属 PBC | 状态 | 来源定位 | 需求正文与引文 |\n| --- | --- | --- | --- | --- | --- |\n")
		for _, r := range c.Requirements {
			body := strings.TrimSpace(r.Text)
			if r.Source != nil && strings.TrimSpace(r.Source.Quote) != "" && strings.TrimSpace(r.Source.Quote) != body {
				if body != "" {
					body += "；引文：" + strings.TrimSpace(r.Source.Quote)
				} else {
					body = "引文：" + strings.TrimSpace(r.Source.Quote)
				}
			}
			fmt.Fprintf(b, "| `%s` | %s | %s | %s | %s | %s |\n",
				mdCell(mdDash(r.ID)), mdCell(mdDash(r.Title)), mdCell(idx.ref(idx.pbcs, r.PBCID)),
				mdCell(mdDash(r.Status)), mdCell(formatSourceLoc(r.Source)), mdCell(mdDash(body)))
		}
		b.WriteString("\n")
	}
	if len(c.Actors) > 0 {
		b.WriteString("### 3.2 参与者与外部系统（Actors）\n\n")
		b.WriteString("| ID | 名称 | 类型 | 来源定位 |\n| --- | --- | --- | --- |\n")
		for _, a := range c.Actors {
			fmt.Fprintf(b, "| `%s` | %s | %s | %s |\n",
				mdCell(mdDash(a.ID)), mdCell(mdDash(a.Name)), mdCell(actorKindLabel(a.Kind)), mdCell(formatSourceLoc(a.Source)))
		}
		b.WriteString("\n")
	}
	if len(c.Scenarios) > 0 {
		b.WriteString("### 3.3 业务场景（Scenarios）\n\n")
		b.WriteString("| ID | 场景名称 | 业务目标 | 参与者 | 关联需求 |\n| --- | --- | --- | --- | --- |\n")
		for _, s := range c.Scenarios {
			fmt.Fprintf(b, "| `%s` | %s | %s | %s | %s |\n",
				mdCell(mdDash(s.ID)), mdCell(mdDash(s.Name)), mdCell(mdDash(s.Goal)),
				mdCell(idx.refs(idx.actors, s.ActorIDs)), mdCell(joinCodeList(s.RequirementIDs)))
		}
		b.WriteString("\n")
	}
	if len(c.BusinessRules) > 0 {
		b.WriteString("### 3.4 业务规则（Business Rules）\n\n")
		b.WriteString("| ID | 规则陈述 | 关联需求 | 关联场景 | 来源定位 |\n| --- | --- | --- | --- | --- |\n")
		for _, r := range c.BusinessRules {
			fmt.Fprintf(b, "| `%s` | %s | %s | %s | %s |\n",
				mdCell(mdDash(r.ID)), mdCell(mdDash(r.Statement)),
				mdCell(joinCodeList(r.RequirementIDs)), mdCell(joinCodeList(r.ScenarioIDs)),
				mdCell(formatSourceLoc(r.Source)))
		}
		b.WriteString("\n")
	}
}

func writeConceptsSection(b *strings.Builder, c ADContract, idx adMDIndex) {
	if len(c.Concepts) == 0 && len(c.ConceptRelations) == 0 {
		b.WriteString("暂无四色领域概念模型记录。\n")
		return
	}
	if len(c.Concepts) > 0 {
		b.WriteString("### 4.1 领域概念清单（Four-Color Concepts）\n\n")
		b.WriteString("| ID | 概念名称 | 四色语义 | 所属领域 | 所属上下文 | 概念定义 |\n| --- | --- | --- | --- | --- | --- |\n")
		for _, con := range c.Concepts {
			fmt.Fprintf(b, "| `%s` | %s | %s | %s | %s | %s |\n",
				mdCell(mdDash(con.ID)), mdCell(mdDash(con.Name)), mdCell(conceptColorLabel(con.Color)),
				mdCell(idx.ref(idx.domains, con.DomainID)), mdCell(idx.ref(idx.contexts, con.ContextID)),
				mdCell(mdDash(con.Definition)))
		}
		b.WriteString("\n")
	}
	if len(c.ConceptRelations) > 0 {
		b.WriteString("### 4.2 概念关系（Concept Relations）\n\n")
		b.WriteString("| ID | 起点概念 | 关系 | 终点概念 |\n| --- | --- | --- | --- |\n")
		for _, rel := range c.ConceptRelations {
			label := strings.TrimSpace(rel.CnLabel)
			if label == "" {
				label = strings.TrimSpace(rel.Kind)
			} else if k := strings.TrimSpace(rel.Kind); k != "" && k != label {
				label = fmt.Sprintf("%s（`%s`）", label, k)
			}
			fmt.Fprintf(b, "| `%s` | %s | %s | %s |\n",
				mdCell(mdDash(rel.ID)), mdCell(idx.ref(idx.concepts, rel.FromConceptID)),
				mdCell(mdDash(label)), mdCell(idx.ref(idx.concepts, rel.ToConceptID)))
		}
		b.WriteString("\n")
	}
}

func writeTechnicalArchSection(b *strings.Builder, c ADContract, idx adMDIndex) {
	if len(c.Components) == 0 && len(c.Datastores) == 0 && len(c.Middleware) == 0 && len(c.Deployments) == 0 {
		b.WriteString("暂无技术组件与部署资源声明。\n")
		return
	}
	if len(c.Components) > 0 {
		// 标题含「组件」、表头含「名称 | 类型 | 端口 | 职责」，兼容 ExtractADStructure。
		b.WriteString("### 5.1 服务组件（Components）\n\n")
		b.WriteString("| ID | 名称 | 类型 | 端口 | 归属 PBC | 职责 |\n| --- | --- | --- | --- | --- | --- |\n")
		for _, comp := range c.Components {
			port := "—"
			if comp.Port > 0 {
				port = fmt.Sprintf("%d", comp.Port)
			}
			fmt.Fprintf(b, "| `%s` | %s | %s | %s | %s | %s |\n",
				mdCell(mdDash(comp.ID)), mdCell(mdDash(comp.Name)), mdCell(mdDash(comp.Type)),
				port, mdCell(idx.ref(idx.pbcs, comp.OwnerPBCID)), mdCell(mdDash(comp.Responsibility)))
		}
		b.WriteString("\n")
	}
	if len(c.Datastores) > 0 {
		b.WriteString("### 5.2 数据存储（Datastores）\n\n")
		b.WriteString("| ID | 名称 | 类型 | 归属 PBC | 归属组件 |\n| --- | --- | --- | --- | --- |\n")
		for _, ds := range c.Datastores {
			fmt.Fprintf(b, "| `%s` | %s | %s | %s | %s |\n",
				mdCell(mdDash(ds.ID)), mdCell(mdDash(ds.Name)), mdCell(mdDash(ds.Kind)),
				mdCell(idx.ref(idx.pbcs, ds.OwnerPBCID)), mdCell(idx.ref(idx.components, ds.OwnerComponentID)))
		}
		b.WriteString("\n")
	}
	if len(c.Middleware) > 0 {
		b.WriteString("### 5.3 中间件（Middleware）\n\n")
		b.WriteString("| ID | 名称 | 类型 | 归属 PBC | 归属组件 |\n| --- | --- | --- | --- | --- |\n")
		for _, mw := range c.Middleware {
			fmt.Fprintf(b, "| `%s` | %s | %s | %s | %s |\n",
				mdCell(mdDash(mw.ID)), mdCell(mdDash(mw.Name)), mdCell(mdDash(mw.Kind)),
				mdCell(idx.ref(idx.pbcs, mw.OwnerPBCID)), mdCell(idx.ref(idx.components, mw.OwnerComponentID)))
		}
		b.WriteString("\n")
	}
	if len(c.Deployments) > 0 {
		b.WriteString("### 5.4 部署单元（Deployments）\n\n")
		b.WriteString("| ID | 名称 | 形态 | 归属 PBC | 包含组件 |\n| --- | --- | --- | --- | --- |\n")
		for _, dep := range c.Deployments {
			fmt.Fprintf(b, "| `%s` | %s | %s | %s | %s |\n",
				mdCell(mdDash(dep.ID)), mdCell(mdDash(dep.Name)), mdCell(deploymentKindLabel(dep.Kind)),
				mdCell(idx.ref(idx.pbcs, dep.PBCID)), mdCell(idx.refs(idx.components, dep.ComponentIDs)))
		}
		b.WriteString("\n")
	}
}

func writeTacticalSection(b *strings.Builder, c ADContract, idx adMDIndex) {
	hasTopTactical := len(c.ValueObjects) > 0 || len(c.DomainServices) > 0 || len(c.Commands) > 0 ||
		len(c.Invariants) > 0 || len(c.StateTransitions) > 0 || len(c.DomainEvents) > 0
	if len(c.Aggregates) == 0 && !hasTopTactical && len(c.Entities) == 0 {
		b.WriteString("暂无 DDD 战术领域模型声明。\n")
		return
	}
	for _, agg := range c.Aggregates {
		fmt.Fprintf(b, "### %s %s\n\n", mdDash(agg.ID), mdDash(agg.Name))
		fmt.Fprintf(b, "- **聚合根**：`%s`\n", mdDash(agg.Root))
		fmt.Fprintf(b, "- **归属 PBC / 上下文**：%s / %s\n", idx.ref(idx.pbcs, agg.PBCID), idx.ref(idx.contexts, agg.ContextID))
		if strings.TrimSpace(agg.Responsibility) != "" {
			fmt.Fprintf(b, "- **业务职责**：%s\n", strings.TrimSpace(agg.Responsibility))
		}
		if strings.TrimSpace(agg.Identity) != "" {
			fmt.Fprintf(b, "- **身份标识**：`%s`\n", strings.TrimSpace(agg.Identity))
		}
		if strings.TrimSpace(agg.Lifecycle) != "" {
			fmt.Fprintf(b, "- **生命周期**：%s\n", strings.TrimSpace(agg.Lifecycle))
		}
		b.WriteString("\n")

		if len(agg.Entities) > 0 {
			b.WriteString("#### 实体（Entities）\n\n")
			b.WriteString("| ID | 实体名 | 身份标识 | 生命周期 | 职责 | 字段列表 |\n| --- | --- | --- | --- | --- | --- |\n")
			for _, e := range agg.Entities {
				fmt.Fprintf(b, "| `%s` | %s | %s | %s | %s | %s |\n",
					mdCell(mdDash(e.ID)), mdCell(mdDash(e.Name)), mdCell(mdCodeOrDash(e.Identity)),
					mdCell(mdDash(e.Lifecycle)), mdCell(mdDash(e.Responsibility)), mdCell(formatADFields(e.Fields)))
			}
			b.WriteString("\n")
		}
		if len(agg.ValueObjects) > 0 {
			b.WriteString("#### 值对象（Value Objects）\n\n")
			b.WriteString("| ID | 名称 | 身份标识 | 生命周期 | 职责 | 字段列表 |\n| --- | --- | --- | --- | --- | --- |\n")
			for _, vo := range agg.ValueObjects {
				fmt.Fprintf(b, "| `%s` | %s | %s | %s | %s | %s |\n",
					mdCell(mdDash(vo.ID)), mdCell(mdDash(vo.Name)), mdCell(mdCodeOrDash(vo.Identity)),
					mdCell(mdDash(vo.Lifecycle)), mdCell(mdDash(vo.Responsibility)), mdCell(formatADFields(vo.Fields)))
			}
			b.WriteString("\n")
		}
		if len(agg.Commands) > 0 {
			b.WriteString("#### 命令（Commands）\n\n")
			b.WriteString("| ID | 命令名 | 依据规则 |\n| --- | --- | --- |\n")
			for _, cmd := range agg.Commands {
				fmt.Fprintf(b, "| `%s` | %s | %s |\n",
					mdCell(mdDash(cmd.ID)), mdCell(mdDash(cmd.Name)), mdCell(joinCodeList(cmd.RuleIDs)))
			}
			b.WriteString("\n")
		}
		if len(agg.Invariants) > 0 {
			b.WriteString("#### 不变量（Invariants）\n\n")
			b.WriteString("| ID | 不变量陈述 | 依据规则 |\n| --- | --- | --- |\n")
			for _, inv := range agg.Invariants {
				fmt.Fprintf(b, "| `%s` | %s | %s |\n",
					mdCell(mdDash(inv.ID)), mdCell(mdDash(inv.Statement)), mdCell(joinCodeList(inv.RuleIDs)))
			}
			b.WriteString("\n")
		}
		if len(agg.StateMachine) > 0 {
			b.WriteString("#### 状态机（State Machine）\n\n")
			b.WriteString("| ID | 起始状态 | 目标状态 | 触发动作 | 依据规则 |\n| --- | --- | --- | --- | --- |\n")
			for _, st := range agg.StateMachine {
				fmt.Fprintf(b, "| `%s` | %s | %s | %s | %s |\n",
					mdCell(mdDash(st.ID)), mdCell(mdDash(st.From)), mdCell(mdDash(st.To)),
					mdCell(mdDash(st.Event)), mdCell(mdCodeOrDash(st.RuleID)))
			}
			b.WriteString("\n")
			writeStateDiagramMermaid(b, agg.StateMachine)
		}
		if len(agg.DomainServices) > 0 {
			b.WriteString("#### 领域服务（Domain Services）\n\n")
			b.WriteString("| ID | 领域服务名 |\n| --- | --- |\n")
			for _, ds := range agg.DomainServices {
				fmt.Fprintf(b, "| `%s` | %s |\n", mdCell(mdDash(ds.ID)), mdCell(mdDash(ds.Name)))
			}
			b.WriteString("\n")
		}
		if len(agg.DomainEvents) > 0 {
			// 列名故意不用「主题」，避免直接运行 ExtractADStructure 时与正式集成事件表混淆。
			b.WriteString("#### 聚合领域消息（Domain Events）\n\n")
			b.WriteString("| ID | 名称 | 关联消息键 |\n| --- | --- | --- |\n")
			for _, dev := range agg.DomainEvents {
				fmt.Fprintf(b, "| `%s` | %s | %s |\n",
					mdCell(mdDash(dev.ID)), mdCell(mdDash(dev.Name)), mdCell(mdCodeOrDash(dev.Topic)))
			}
			b.WriteString("\n")
		}
	}

	if hasTopTactical {
		b.WriteString("### 跨聚合复用战术对象（Top-Level Tactical Declarations）\n\n")
		if len(c.ValueObjects) > 0 {
			b.WriteString("#### 复用值对象\n\n| ID | 名称 | 职责 | 字段列表 |\n| --- | --- | --- | --- |\n")
			for _, vo := range c.ValueObjects {
				fmt.Fprintf(b, "| `%s` | %s | %s | %s |\n",
					mdCell(mdDash(vo.ID)), mdCell(mdDash(vo.Name)), mdCell(mdDash(vo.Responsibility)), mdCell(formatADFields(vo.Fields)))
			}
			b.WriteString("\n")
		}
		if len(c.DomainServices) > 0 {
			b.WriteString("#### 复用领域服务\n\n| ID | 名称 |\n| --- | --- |\n")
			for _, ds := range c.DomainServices {
				fmt.Fprintf(b, "| `%s` | %s |\n", mdCell(mdDash(ds.ID)), mdCell(mdDash(ds.Name)))
			}
			b.WriteString("\n")
		}
		if len(c.Commands) > 0 {
			b.WriteString("#### 复用命令\n\n| ID | 命令名 | 依据规则 |\n| --- | --- | --- |\n")
			for _, cmd := range c.Commands {
				fmt.Fprintf(b, "| `%s` | %s | %s |\n", mdCell(mdDash(cmd.ID)), mdCell(mdDash(cmd.Name)), mdCell(joinCodeList(cmd.RuleIDs)))
			}
			b.WriteString("\n")
		}
		if len(c.Invariants) > 0 {
			b.WriteString("#### 复用不变量\n\n| ID | 不变量陈述 | 依据规则 |\n| --- | --- | --- |\n")
			for _, inv := range c.Invariants {
				fmt.Fprintf(b, "| `%s` | %s | %s |\n", mdCell(mdDash(inv.ID)), mdCell(mdDash(inv.Statement)), mdCell(joinCodeList(inv.RuleIDs)))
			}
			b.WriteString("\n")
		}
		if len(c.StateTransitions) > 0 {
			b.WriteString("#### 复用状态迁移\n\n| ID | 起始状态 | 目标状态 | 触发动作 | 依据规则 |\n| --- | --- | --- | --- | --- |\n")
			for _, st := range c.StateTransitions {
				fmt.Fprintf(b, "| `%s` | %s | %s | %s | %s |\n",
					mdCell(mdDash(st.ID)), mdCell(mdDash(st.From)), mdCell(mdDash(st.To)),
					mdCell(mdDash(st.Event)), mdCell(mdCodeOrDash(st.RuleID)))
			}
			b.WriteString("\n")
			writeStateDiagramMermaid(b, c.StateTransitions)
		}
		if len(c.DomainEvents) > 0 {
			b.WriteString("#### 复用领域消息\n\n| ID | 名称 | 关联消息键 |\n| --- | --- | --- |\n")
			for _, dev := range c.DomainEvents {
				fmt.Fprintf(b, "| `%s` | %s | %s |\n", mdCell(mdDash(dev.ID)), mdCell(mdDash(dev.Name)), mdCell(mdCodeOrDash(dev.Topic)))
			}
			b.WriteString("\n")
		}
	}

	if len(c.Entities) > 0 {
		b.WriteString("### 实体数据模型（Legacy v1 Entities）\n\n")
		b.WriteString("| 实体 | ID | 所属聚合 | 字段 | 关系 |\n| --- | --- | --- | --- | --- |\n")
		for _, ent := range c.Entities {
			fmt.Fprintf(b, "| %s | %s | %s | %s | %s |\n",
				mdCell(mdDash(ent.Name)), mdCell(mdCodeOrDash(ent.ID)), mdCell(idx.ref(idx.aggregates, ent.AggregateID)),
				mdCell(formatADFields(ent.Fields)), mdCell(formatADRelations(ent.Relations)))
		}
		b.WriteString("\n")
	}
}

func writeStateDiagramMermaid(b *strings.Builder, transitions []ADStateTransition) {
	if len(transitions) == 0 {
		return
	}
	stateOrder := make([]string, 0, len(transitions)*2)
	stateID := map[string]string{}
	ensureState := func(raw string) string {
		s := strings.TrimSpace(raw)
		if s == "" {
			return ""
		}
		if id, ok := stateID[s]; ok {
			return id
		}
		id := fmt.Sprintf("S%d", len(stateOrder)+1)
		stateID[s] = id
		stateOrder = append(stateOrder, s)
		return id
	}
	for _, st := range transitions {
		ensureState(st.From)
		ensureState(st.To)
	}
	if len(stateOrder) == 0 {
		return
	}
	b.WriteString("```mermaid\nstateDiagram-v2\n")
	for _, label := range stateOrder {
		fmt.Fprintf(b, "  state \"%s\" as %s\n", mmdQuote(label), stateID[label])
	}
	for _, st := range transitions {
		fromID := stateID[strings.TrimSpace(st.From)]
		toID := stateID[strings.TrimSpace(st.To)]
		if fromID == "" || toID == "" {
			continue
		}
		evt := strings.TrimSpace(st.Event)
		if evt != "" {
			fmt.Fprintf(b, "  %s --> %s : %s\n", fromID, toID, mmdInlineText(evt))
		} else {
			fmt.Fprintf(b, "  %s --> %s\n", fromID, toID)
		}
	}
	b.WriteString("```\n\n")
}

func writePhysicalModelSection(b *strings.Builder, c ADContract, idx adMDIndex) {
	if len(c.Tables) == 0 && len(c.Indexes) == 0 && len(c.Constraints) == 0 && len(c.Migrations) == 0 {
		b.WriteString("暂无物理数据模型与迁移声明。\n")
		return
	}
	if len(c.Tables) > 0 {
		b.WriteString("### 7.1 物理表 ER 关系图\n\n")
		writeERDiagramMermaid(b, c.Tables)
	}
	for _, tbl := range c.Tables {
		heading := fmt.Sprintf("`%s` %s", mdDash(tbl.ID), mdDash(tbl.Name))
		if strings.TrimSpace(tbl.CnName) != "" {
			heading += "（" + strings.TrimSpace(tbl.CnName) + "）"
		}
		fmt.Fprintf(b, "### %s\n\n", heading)
		fmt.Fprintf(b, "- **归属聚合**：%s\n- **归属 PBC**：%s\n\n",
			idx.ref(idx.aggregates, tbl.AggregateID), idx.ref(idx.pbcs, tbl.PBCID))

		if len(tbl.Columns) > 0 {
			b.WriteString("| ID | 列名 | 类型 | 主键 | 可空 |\n| --- | --- | --- | --- | --- |\n")
			for _, col := range tbl.Columns {
				fmt.Fprintf(b, "| `%s` | `%s` | `%s` | %s | %s |\n",
					mdCell(mdDash(col.ID)), mdCell(mdDash(col.Name)), mdCell(mdDash(col.Type)),
					boolCN(col.PrimaryKey), boolCN(col.Nullable))
			}
			b.WriteString("\n")
		}
		if len(tbl.Indexes) > 0 {
			b.WriteString("**索引**：\n\n| ID | 索引名 | 索引列 | 唯一 |\n| --- | --- | --- | --- |\n")
			for _, ix := range tbl.Indexes {
				fmt.Fprintf(b, "| `%s` | `%s` | %s | %s |\n",
					mdCell(mdDash(ix.ID)), mdCell(mdDash(ix.Name)), mdCell(joinCodeList(ix.Columns)), boolCN(ix.Unique))
			}
			b.WriteString("\n")
		}
		if len(tbl.Constraints) > 0 {
			b.WriteString("**约束与外键**：\n\n| ID | 约束名 | 类型 | 源列 | 目标表 | 目标列 | 基数 |\n| --- | --- | --- | --- | --- | --- | --- |\n")
			for _, cons := range tbl.Constraints {
				fmt.Fprintf(b, "| `%s` | %s | `%s` | %s | %s | %s | %s |\n",
					mdCell(mdDash(cons.ID)), mdCell(mdCodeOrDash(cons.Name)), mdCell(mdDash(cons.Kind)),
					mdCell(joinCodeList(cons.Columns)), mdCell(mdCodeOrDash(cons.RefTable)),
					mdCell(joinCodeList(cons.RefColumns)), mdCell(mdDash(cons.Cardinality)))
			}
			b.WriteString("\n")
		}
	}
	if len(c.Indexes) > 0 {
		b.WriteString("### 补充索引（Top-Level Indexes）\n\n| ID | 索引名 | 索引列 | 唯一 |\n| --- | --- | --- | --- |\n")
		for _, ix := range c.Indexes {
			fmt.Fprintf(b, "| `%s` | `%s` | %s | %s |\n",
				mdCell(mdDash(ix.ID)), mdCell(mdDash(ix.Name)), mdCell(joinCodeList(ix.Columns)), boolCN(ix.Unique))
		}
		b.WriteString("\n")
	}
	if len(c.Constraints) > 0 {
		b.WriteString("### 补充约束（Top-Level Constraints）\n\n| ID | 约束名 | 类型 | 源列 | 目标表 | 目标列 | 基数 |\n| --- | --- | --- | --- | --- | --- | --- |\n")
		for _, cons := range c.Constraints {
			fmt.Fprintf(b, "| `%s` | %s | `%s` | %s | %s | %s | %s |\n",
				mdCell(mdDash(cons.ID)), mdCell(mdCodeOrDash(cons.Name)), mdCell(mdDash(cons.Kind)),
				mdCell(joinCodeList(cons.Columns)), mdCell(mdCodeOrDash(cons.RefTable)),
				mdCell(joinCodeList(cons.RefColumns)), mdCell(mdDash(cons.Cardinality)))
		}
		b.WriteString("\n")
	}
	if len(c.Migrations) > 0 {
		b.WriteString("### 数据迁移清单（Migrations）\n\n| ID | 迁移名 | 关联表 |\n| --- | --- | --- |\n")
		for _, m := range c.Migrations {
			fmt.Fprintf(b, "| `%s` | `%s` | %s |\n",
				mdCell(mdDash(m.ID)), mdCell(mdDash(m.Name)), mdCell(idx.refs(idx.tables, m.TableIDs)))
		}
		b.WriteString("\n")
	}
}

func writeERDiagramMermaid(b *strings.Builder, tables []ADTable) {
	if len(tables) == 0 {
		return
	}
	tableByKey := map[string]string{}
	for _, t := range tables {
		entID := mmdEREntity(firstMDNonEmpty(t.Name, t.ID))
		if n := strings.TrimSpace(t.Name); n != "" {
			tableByKey[strings.ToLower(n)] = entID
		}
		if id := strings.TrimSpace(t.ID); id != "" {
			tableByKey[strings.ToLower(id)] = entID
		}
	}
	b.WriteString("```mermaid\nerDiagram\n")
	for _, t := range tables {
		entID := mmdEREntity(firstMDNonEmpty(t.Name, t.ID))
		fkCols := map[string]bool{}
		for _, cons := range t.Constraints {
			if strings.EqualFold(strings.TrimSpace(cons.Kind), "foreign_key") {
				for _, col := range cons.Columns {
					fkCols[strings.ToLower(strings.TrimSpace(col))] = true
				}
			}
		}
		fmt.Fprintf(b, "  %s {\n", entID)
		for _, col := range t.Columns {
			colType := mmdERType(col.Type)
			colName := mmdEREntity(col.Name)
			flags := make([]string, 0, 2)
			if col.PrimaryKey {
				flags = append(flags, "PK")
			}
			if fkCols[strings.ToLower(strings.TrimSpace(col.Name))] {
				flags = append(flags, "FK")
			}
			if len(flags) > 0 {
				fmt.Fprintf(b, "    %s %s %s\n", colType, colName, strings.Join(flags, ","))
			} else {
				fmt.Fprintf(b, "    %s %s\n", colType, colName)
			}
		}
		b.WriteString("  }\n")
	}
	for _, t := range tables {
		srcEnt := mmdEREntity(firstMDNonEmpty(t.Name, t.ID))
		for _, cons := range t.Constraints {
			if !strings.EqualFold(strings.TrimSpace(cons.Kind), "foreign_key") {
				continue
			}
			ref := strings.TrimSpace(cons.RefTable)
			if ref == "" {
				continue
			}
			dstEnt := tableByKey[strings.ToLower(ref)]
			if dstEnt == "" {
				dstEnt = mmdEREntity(ref)
			}
			op := mmdERCardinality(cons.Cardinality)
			label := firstMDNonEmpty(strings.Join(cons.Columns, ","), cons.Name, "fk")
			fmt.Fprintf(b, "  %s %s %s : \"%s\"\n", srcEnt, op, dstEnt, mmdQuote(label))
		}
	}
	b.WriteString("```\n\n")
}

func writeAPIsSection(b *strings.Builder, c ADContract, idx adMDIndex) {
	if len(c.APIs) == 0 && len(c.APISpecs) == 0 {
		b.WriteString("暂无接口契约声明。\n")
		return
	}
	specsByKey := map[string][]ADAPISpec{}
	for _, s := range c.APISpecs {
		k := strings.ToUpper(strings.Join(strings.Fields(s.APIID), " "))
		if k != "" {
			specsByKey[k] = append(specsByKey[k], s)
		}
	}
	seenAPIKey := map[string]bool{}
	var ns, ew, unlabeled []ADAPI
	for _, a := range c.APIs {
		key := strings.ToUpper(strings.TrimSpace(a.Method)) + " " + strings.TrimSpace(a.Path)
		seenAPIKey[key] = true
		dir := strings.TrimSpace(a.Direction)
		if dir == "" {
			for _, sp := range specsByKey[key] {
				if strings.TrimSpace(sp.Direction) != "" {
					dir = strings.TrimSpace(sp.Direction)
					break
				}
			}
		}
		switch dir {
		case ADAPIDirectionNorthSouth:
			ns = append(ns, a)
		case ADAPIDirectionEastWest:
			ew = append(ew, a)
		default:
			unlabeled = append(unlabeled, a)
		}
	}

	writeGroup := func(title string, list []ADAPI) {
		if len(list) == 0 {
			return
		}
		fmt.Fprintf(b, "### %s\n\n", title)
		// 表头精确包含「名称 | 方法 | 路径 | 入参 | 出参 | 错误码」，兼容 ExtractADStructure。
		b.WriteString("| ID | 名称 | 方法 | 路径 | 提供方 | 消费方 | 入参 | 出参 | 错误码 | 版本 / Schema |\n")
		b.WriteString("| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |\n")
		for _, a := range list {
			key := strings.ToUpper(strings.TrimSpace(a.Method)) + " " + strings.TrimSpace(a.Path)
			specs := specsByKey[key]
			provPBC := strings.TrimSpace(a.ProviderPBCID)
			provComp := strings.TrimSpace(a.ProviderComponentID)
			consumers := append([]string(nil), a.Consumers...)
			ver := strings.TrimSpace(a.Version)
			schema := strings.TrimSpace(a.Schema)
			specIDs := []string{}
			for _, sp := range specs {
				if sp.ID != "" {
					specIDs = append(specIDs, sp.ID)
				}
				if provPBC == "" && sp.OwnerPBCID != "" {
					provPBC = strings.TrimSpace(sp.OwnerPBCID)
				}
				if provComp == "" && sp.OwnerComponentID != "" {
					provComp = strings.TrimSpace(sp.OwnerComponentID)
				}
				for _, cid := range sp.ConsumerPBCIDs {
					if !containsTrimmed(consumers, cid) {
						consumers = append(consumers, cid)
					}
				}
				if ver == "" && sp.Version != "" {
					ver = strings.TrimSpace(sp.Version)
				}
				if schema == "" && sp.Schema != "" {
					schema = strings.TrimSpace(sp.Schema)
				}
			}
			provParts := []string{}
			if provPBC != "" {
				provParts = append(provParts, idx.ref(idx.pbcs, provPBC))
			}
			if provComp != "" {
				provParts = append(provParts, idx.ref(idx.components, provComp))
			}
			provStr := "—"
			if len(provParts) > 0 {
				provStr = strings.Join(provParts, " / ")
			}
			verSchema := formatVerSchema(ver, schema, specIDs)
			fmt.Fprintf(b, "| `%s` | %s | `%s` | `%s` | %s | %s | %s | %s | %s | %s |\n",
				mdCell(mdDash(a.ID)), mdCell(mdDash(a.Name)), mdCell(strings.ToUpper(strings.TrimSpace(a.Method))),
				mdCell(strings.TrimSpace(a.Path)), mdCell(provStr), mdCell(idx.refs(nil, consumers)),
				mdCell(mdDash(a.Request)), mdCell(mdDash(a.Response)),
				mdCell(formatAPIErrors(a.Errors)), mdCell(verSchema))
		}
		b.WriteString("\n")
	}

	writeGroup("8.1 南北向接口（North-South）", ns)
	writeGroup("8.2 东西向接口（East-West）", ew)
	writeGroup("8.3 未标注方向接口", unlabeled)

	// 兜底保留未在 apis 中出现但登记在 apiSpecs 中的归属记录，确保零丢失。
	var orphanSpecs []ADAPISpec
	for _, sp := range c.APISpecs {
		k := strings.ToUpper(strings.Join(strings.Fields(sp.APIID), " "))
		if !seenAPIKey[k] {
			orphanSpecs = append(orphanSpecs, sp)
		}
	}
	if len(orphanSpecs) > 0 {
		b.WriteString("### 8.4 补充接口归属规范（APISpecs）\n\n")
		b.WriteString("| ID | 接口标识 | 方向 | 归属 PBC | 归属组件 | 消费方 | 版本 / Schema |\n| --- | --- | --- | --- | --- | --- | --- |\n")
		for _, sp := range orphanSpecs {
			fmt.Fprintf(b, "| `%s` | `%s` | %s | %s | %s | %s | %s |\n",
				mdCell(mdDash(sp.ID)), mdCell(mdDash(sp.APIID)), mdCell(mdDash(sp.Direction)),
				mdCell(idx.ref(idx.pbcs, sp.OwnerPBCID)), mdCell(idx.ref(idx.components, sp.OwnerComponentID)),
				mdCell(idx.refs(nil, sp.ConsumerPBCIDs)), mdCell(formatVerSchema(sp.Version, sp.Schema, nil)))
		}
		b.WriteString("\n")
	}
}

func writeEventsSection(b *strings.Builder, c ADContract, idx adMDIndex) {
	if len(c.Events) == 0 && len(c.EventSpecs) == 0 {
		b.WriteString("暂无事件契约声明。\n")
		return
	}
	specsByKey := map[string][]ADEventSpec{}
	for _, sp := range c.EventSpecs {
		k := NormalizeEventDirection(sp.Direction) + " " + strings.TrimSpace(sp.Topic)
		specsByKey[k] = append(specsByKey[k], sp)
	}
	var pub, sub, unlabeled []ADEvent
	for _, e := range c.Events {
		switch NormalizeEventDirection(e.Direction) {
		case "pub":
			pub = append(pub, e)
		case "sub":
			sub = append(sub, e)
		default:
			unlabeled = append(unlabeled, e)
		}
	}
	writeGroup := func(title string, list []ADEvent) {
		if len(list) == 0 {
			return
		}
		fmt.Fprintf(b, "### %s\n\n", title)
		// 表头包含「名称 | 主题 | 方向 | 载荷」，兼容 ExtractADStructure。
		b.WriteString("| ID | 名称 | 主题 | 方向 | 发布方 | 消费方 | 载荷 | 版本 / Schema |\n")
		b.WriteString("| --- | --- | --- | --- | --- | --- | --- | --- |\n")
		for _, e := range list {
			dir := NormalizeEventDirection(e.Direction)
			if dir == "" {
				dir = strings.TrimSpace(e.Direction)
			}
			specs := specsByKey[dir+" "+strings.TrimSpace(e.Topic)]
			prodPBC := strings.TrimSpace(e.ProducerPBCID)
			prodComp := strings.TrimSpace(e.ProducerComponentID)
			consumers := append([]string(nil), e.Consumers...)
			ver := strings.TrimSpace(e.Version)
			schema := strings.TrimSpace(e.Schema)
			specIDs := []string{}
			for _, sp := range specs {
				if sp.ID != "" {
					specIDs = append(specIDs, sp.ID)
				}
				if prodPBC == "" && sp.ProducerPBCID != "" {
					prodPBC = strings.TrimSpace(sp.ProducerPBCID)
				}
				if prodComp == "" && sp.OwnerComponentID != "" {
					prodComp = strings.TrimSpace(sp.OwnerComponentID)
				}
				for _, cid := range sp.ConsumerPBCIDs {
					if !containsTrimmed(consumers, cid) {
						consumers = append(consumers, cid)
					}
				}
				if ver == "" && sp.Version != "" {
					ver = strings.TrimSpace(sp.Version)
				}
				if schema == "" && sp.Schema != "" {
					schema = strings.TrimSpace(sp.Schema)
				}
			}
			prodParts := []string{}
			if prodPBC != "" {
				prodParts = append(prodParts, idx.ref(idx.pbcs, prodPBC))
			}
			if prodComp != "" {
				prodParts = append(prodParts, idx.ref(idx.components, prodComp))
			}
			prodStr := "—"
			if len(prodParts) > 0 {
				prodStr = strings.Join(prodParts, " / ")
			}
			fmt.Fprintf(b, "| `%s` | %s | `%s` | `%s` | %s | %s | %s | %s |\n",
				mdCell(mdDash(e.ID)), mdCell(mdDash(e.Name)), mdCell(strings.TrimSpace(e.Topic)),
				mdCell(mdDash(dir)), mdCell(prodStr), mdCell(idx.refs(nil, consumers)),
				mdCell(mdDash(e.Payload)), mdCell(formatVerSchema(ver, schema, specIDs)))
		}
		b.WriteString("\n")
	}
	writeGroup("9.1 发布事件（Published）", pub)
	writeGroup("9.2 订阅事件（Subscribed）", sub)
	writeGroup("9.3 未标注方向事件", unlabeled)

	if len(c.EventSpecs) > 0 {
		// 死信列命名为「死信队列（DLQ）」而非「死信主题」，避免 ExtractADStructure 把 DLQ 误认成业务事件主题。
		b.WriteString("### 9.4 事件可靠投递规范（EventSpecs）\n\n")
		b.WriteString("| ID | 主题 | 方向 | 发布方 / 组件 | 消费方 | 幂等键 | 重试策略 | 保序键 | 死信队列（DLQ） | 版本 / Schema |\n")
		b.WriteString("| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |\n")
		for _, sp := range c.EventSpecs {
			ownerParts := []string{}
			if sp.ProducerPBCID != "" {
				ownerParts = append(ownerParts, idx.ref(idx.pbcs, sp.ProducerPBCID))
			}
			if sp.OwnerComponentID != "" {
				ownerParts = append(ownerParts, idx.ref(idx.components, sp.OwnerComponentID))
			}
			ownerStr := "—"
			if len(ownerParts) > 0 {
				ownerStr = strings.Join(ownerParts, " / ")
			}
			fmt.Fprintf(b, "| `%s` | `%s` | `%s` | %s | %s | %s | %s | %s | %s | %s |\n",
				mdCell(mdDash(sp.ID)), mdCell(strings.TrimSpace(sp.Topic)), mdCell(mdDash(NormalizeEventDirection(sp.Direction))),
				mdCell(ownerStr), mdCell(idx.refs(nil, sp.ConsumerPBCIDs)),
				mdCell(mdCodeOrDash(sp.IdempotencyKey)), mdCell(mdDash(sp.RetryPolicy)),
				mdCell(mdCodeOrDash(sp.OrderingKey)), mdCell(mdCodeOrDash(sp.DLQTopic)),
				mdCell(formatVerSchema(sp.Version, sp.Schema, nil)))
		}
		b.WriteString("\n")
	}
}

func writeSequencesSection(b *strings.Builder, c ADContract, idx adMDIndex) {
	if len(c.SystemSequences) == 0 && len(c.PBCSequences) == 0 {
		b.WriteString("暂无交互时序声明。\n")
		return
	}
	if len(c.SystemSequences) > 0 {
		b.WriteString("### 10.1 系统跨域时序（System Sequences）\n\n")
		for _, seq := range c.SystemSequences {
			fmt.Fprintf(b, "#### `%s` %s\n\n", mdDash(seq.ID), mdDash(seq.Name))
			if strings.TrimSpace(seq.ScenarioID) != "" {
				fmt.Fprintf(b, "- **关联场景**：%s\n\n", idx.ref(idx.scenarios, seq.ScenarioID))
			}
			writeSequenceMessages(b, seq.Messages, idx)
		}
	}
	if len(c.PBCSequences) > 0 {
		b.WriteString("### 10.2 PBC 域内时序（PBC Sequences）\n\n")
		for _, seq := range c.PBCSequences {
			fmt.Fprintf(b, "#### `%s` %s\n\n", mdDash(seq.ID), mdDash(seq.Name))
			metaParts := []string{}
			if strings.TrimSpace(seq.PBCID) != "" {
				metaParts = append(metaParts, "**归属 PBC**："+idx.ref(idx.pbcs, seq.PBCID))
			}
			if strings.TrimSpace(seq.ScenarioID) != "" {
				metaParts = append(metaParts, "**关联场景**："+idx.ref(idx.scenarios, seq.ScenarioID))
			}
			if len(metaParts) > 0 {
				b.WriteString("- " + strings.Join(metaParts, " · ") + "\n\n")
			}
			writeSequenceMessages(b, seq.Messages, idx)
		}
	}
}

func writeSequenceMessages(b *strings.Builder, msgs []ADSequenceMessage, idx adMDIndex) {
	if len(msgs) == 0 {
		b.WriteString("（无消息步骤）\n\n")
		return
	}
	b.WriteString("| 序号 | ID | 起点 | 终点 | 模式 | 契约引用 | 分支条件 |\n| --- | --- | --- | --- | --- | --- | --- |\n")
	for i, m := range msgs {
		fmt.Fprintf(b, "| %d | `%s` | %s | %s | %s | %s | %s |\n",
			i+1, mdCell(mdDash(m.ID)), mdCell(idx.anyRef(m.From)), mdCell(idx.anyRef(m.To)),
			mdCell(mdCodeOrDash(m.Kind)), mdCell(mdCodeOrDash(m.Ref)), mdCell(mdDash(m.Branch)))
	}
	b.WriteString("\n")

	// Mermaid sequenceDiagram（位于围栏代码块内）
	participants := []string{}
	pSeen := map[string]bool{}
	addP := func(raw string) string {
		id := strings.TrimSpace(raw)
		if id == "" {
			return ""
		}
		if !pSeen[id] {
			pSeen[id] = true
			participants = append(participants, id)
		}
		return mmdIdent("P", id)
	}
	for _, m := range msgs {
		addP(m.From)
		addP(m.To)
	}
	if len(participants) == 0 {
		return
	}
	b.WriteString("```mermaid\nsequenceDiagram\n")
	for _, pid := range participants {
		label := pid
		if name := idx.allLabels[pid]; name != "" && name != pid {
			label = pid + " " + name
		}
		fmt.Fprintf(b, "  participant %s as %s\n", mmdIdent("P", pid), mmdInlineText(label))
	}
	for _, m := range msgs {
		fromID := mmdIdent("P", m.From)
		toID := mmdIdent("P", m.To)
		if strings.TrimSpace(m.From) == "" || strings.TrimSpace(m.To) == "" {
			continue
		}
		arrow := "->>"
		if strings.EqualFold(strings.TrimSpace(m.Kind), "async") {
			arrow = "-->>"
		}
		text := firstMDNonEmpty(m.Ref, m.ID, "call")
		if br := strings.TrimSpace(m.Branch); br != "" {
			text = "[" + br + "] " + text
		}
		fmt.Fprintf(b, "  %s%s%s: %s\n", fromID, arrow, toID, mmdInlineText(text))
	}
	b.WriteString("```\n\n")
}

func writeAcceptanceSection(b *strings.Builder, c ADContract, idx adMDIndex) {
	if len(c.UseCases) == 0 && len(c.ActivityFlows) == 0 && len(c.AcceptanceScenarios) == 0 &&
		len(c.ATWaivers) == 0 && len(c.TraceLinks) == 0 {
		b.WriteString("暂无验收设计与追溯矩阵记录。\n")
		return
	}
	if len(c.UseCases) > 0 {
		b.WriteString("### 11.1 用例清单（Use Cases）\n\n")
		b.WriteString("| ID | 用例名称 | 参与者 | 覆盖需求 |\n| --- | --- | --- | --- |\n")
		for _, uc := range c.UseCases {
			fmt.Fprintf(b, "| `%s` | %s | %s | %s |\n",
				mdCell(mdDash(uc.ID)), mdCell(mdDash(uc.Name)),
				mdCell(idx.refs(idx.actors, uc.ActorIDs)), mdCell(joinCodeList(uc.RequirementIDs)))
		}
		b.WriteString("\n")
	}
	if len(c.ActivityFlows) > 0 {
		b.WriteString("### 11.2 活动流（Activity Flows）\n\n")
		b.WriteString("| ID | 名称 | 关联用例 | 步骤 |\n| --- | --- | --- | --- |\n")
		for _, af := range c.ActivityFlows {
			steps := make([]string, 0, len(af.Steps))
			for i, st := range af.Steps {
				st = strings.TrimSpace(st)
				if st != "" {
					steps = append(steps, fmt.Sprintf("%d. %s", i+1, st))
				}
			}
			stepStr := "—"
			if len(steps) > 0 {
				stepStr = strings.Join(steps, "<br/>")
			}
			fmt.Fprintf(b, "| `%s` | %s | %s | %s |\n",
				mdCell(mdDash(af.ID)), mdCell(mdDash(af.Name)),
				mdCell(idx.ref(idx.useCases, af.UseCaseID)), mdCellKeepBR(stepStr))
		}
		b.WriteString("\n")
	}
	if len(c.AcceptanceScenarios) > 0 {
		b.WriteString("### 11.3 验收场景（Given / When / Then）\n\n")
		b.WriteString("| ID | 场景名称 | 关联用例 | 覆盖需求 | Given | When | Then |\n| --- | --- | --- | --- | --- | --- | --- |\n")
		for _, at := range c.AcceptanceScenarios {
			fmt.Fprintf(b, "| `%s` | %s | %s | %s | %s | %s | %s |\n",
				mdCell(mdDash(at.ID)), mdCell(mdDash(at.Name)), mdCell(idx.ref(idx.useCases, at.UseCaseID)),
				mdCell(joinCodeList(at.RequirementIDs)),
				mdCell(mdDash(at.Given)), mdCell(mdDash(at.When)), mdCell(mdDash(at.Then)))
		}
		b.WriteString("\n")
	}
	if len(c.ATWaivers) > 0 {
		b.WriteString("### 11.4 高风险检查豁免声明（AT Waivers）\n\n")
		b.WriteString("| 风险类别 | 豁免理由 | 确认人 | 确认时间 |\n| --- | --- | --- | --- |\n")
		for _, w := range c.ATWaivers {
			fmt.Fprintf(b, "| `%s` | %s | %s | %s |\n",
				mdCell(mdDash(w.Kind)), mdCell(mdDash(w.Reason)), mdCell(mdDash(w.By)), mdCell(mdDash(w.At)))
		}
		b.WriteString("\n")
	}
	if len(c.TraceLinks) > 0 {
		b.WriteString("### 11.5 全链路追溯矩阵（Trace Links）\n\n")
		b.WriteString("| 起点类型 | 起点对象 | 终点类型 | 终点对象 |\n| --- | --- | --- | --- |\n")
		for _, tl := range c.TraceLinks {
			fmt.Fprintf(b, "| `%s` | %s | `%s` | %s |\n",
				mdCell(mdDash(tl.FromType)), mdCell(idx.anyRef(tl.FromID)),
				mdCell(mdDash(tl.ToType)), mdCell(idx.anyRef(tl.ToID)))
		}
		b.WriteString("\n")
	}
}

func writeDecisionsSection(b *strings.Builder, c ADContract, idx adMDIndex) {
	if len(c.Decisions) == 0 {
		b.WriteString("暂无架构决策记录（ADR）。\n")
		return
	}
	for _, d := range c.Decisions {
		fmt.Fprintf(b, "### `%s` %s\n\n", mdDash(d.ID), mdDash(d.Title))
		kindText := mdDash(d.Kind)
		if label := ADDecisionKindLabel(d.Kind); label != "" && label != d.Kind {
			kindText = fmt.Sprintf("%s（`%s`）", label, d.Kind)
		}
		fmt.Fprintf(b, "- **决策类别**：%s · **状态**：`%s`\n", kindText, mdDash(d.Status))
		if len(d.RequirementIDs) > 0 {
			fmt.Fprintf(b, "- **依据需求**：%s\n", joinCodeList(d.RequirementIDs))
		}
		if len(d.Constraints) > 0 {
			fmt.Fprintf(b, "- **依据约束**：%s\n", strings.Join(trimNonEmptySlice(d.Constraints), "；"))
		}
		if strings.TrimSpace(d.Choice) != "" {
			fmt.Fprintf(b, "- **选中方案**：`%s`\n", strings.TrimSpace(d.Choice))
		}
		if strings.TrimSpace(d.Rationale) != "" {
			fmt.Fprintf(b, "- **取舍理由**：%s\n", strings.TrimSpace(d.Rationale))
		}
		if len(d.Consequences) > 0 {
			fmt.Fprintf(b, "- **影响后果**：%s\n", strings.Join(trimNonEmptySlice(d.Consequences), "；"))
		}
		if len(d.Affects) > 0 {
			fmt.Fprintf(b, "- **受影响对象**：%s\n", idx.refs(nil, d.Affects))
		}
		if strings.TrimSpace(d.SupersededBy) != "" {
			fmt.Fprintf(b, "- **被取代于**：`%s`\n", strings.TrimSpace(d.SupersededBy))
		}
		if len(d.Options) > 0 {
			b.WriteString("\n| 方案 ID | 方案名称 | 优点 | 缺点 |\n| --- | --- | --- | --- |\n")
			for _, opt := range d.Options {
				fmt.Fprintf(b, "| `%s` | %s | %s | %s |\n",
					mdCell(mdDash(opt.ID)), mdCell(mdDash(opt.Name)),
					mdCell(mdDash(strings.Join(trimNonEmptySlice(opt.Pros), "；"))),
					mdCell(mdDash(strings.Join(trimNonEmptySlice(opt.Cons), "；"))))
			}
		}
		b.WriteString("\n")
	}
}

func writeQuestionsAndConfirmAuditSection(b *strings.Builder, c ADContract) {
	b.WriteString("### 13.1 待确认问题（Open Questions）\n\n")
	if len(c.OpenQuestions) == 0 {
		b.WriteString("暂无待确认问题。\n\n")
	} else {
		writeOpenQuestionsTable(b, c.OpenQuestions)
	}

	b.WriteString("### 13.2 对象级确认台账\n\n")
	cp := c
	objs := adDesignObjects(&cp)
	type auditRow struct {
		key, block, status, by, at, ver string
	}
	var rows []auditRow
	for _, o := range objs {
		if o.Meta == nil {
			continue
		}
		if o.Meta.DecisionStatus == ADDecisionConfirmed || strings.TrimSpace(o.Meta.ConfirmedBy) != "" || strings.TrimSpace(o.Meta.ConfirmedAt) != "" {
			rows = append(rows, auditRow{
				key:    firstMDNonEmpty(o.ID, o.Label, o.Path),
				block:  o.Block,
				status: mdDash(o.Meta.DecisionStatus),
				by:     mdDash(o.Meta.ConfirmedBy),
				at:     mdDash(o.Meta.ConfirmedAt),
				ver:    mdDash(o.Meta.Version),
			})
		}
	}
	if len(rows) == 0 {
		b.WriteString("暂无对象级确认记录。\n")
		return
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].block != rows[j].block {
			return rows[i].block < rows[j].block
		}
		return rows[i].key < rows[j].key
	})
	b.WriteString("| 对象 ID / 键 | 所属块 | 决策状态 | 确认人 | 确认时间 | 对象版本 |\n| --- | --- | --- | --- | --- | --- |\n")
	for _, r := range rows {
		fmt.Fprintf(b, "| `%s` | `%s` | %s | %s | %s | %s |\n",
			mdCell(r.key), mdCell(r.block), mdCell(r.status), mdCell(r.by), mdCell(r.at), mdCell(r.ver))
	}
}

func writeOpenQuestionsTable(b *strings.Builder, oqs []ADOpenQuestion) {
	b.WriteString("| ID | 问题 | 候选项 | 阻断授权 | 关联对象 | 决策状态 |\n| --- | --- | --- | --- | --- | --- |\n")
	for _, q := range oqs {
		opts := mdDash(strings.Join(trimNonEmptySlice(q.Options), " / "))
		fmt.Fprintf(b, "| `%s` | %s | %s | %s | %s | %s |\n",
			mdCell(mdDash(q.ID)), mdCell(mdDash(q.Question)), mdCell(opts),
			boolCN(q.BlocksAuthorization), mdCell(joinCodeList(q.Refs)), mdCell(mdDash(q.DecisionStatus)))
	}
	b.WriteString("\n")
}

// ---------- 格式化与转义辅助 ----------

func mdCell(s string) string {
	s = strings.TrimSpace(s)
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\n", "<br/>")
	s = strings.ReplaceAll(s, "|", "\\|")
	return s
}

func mdCellKeepBR(s string) string {
	s = strings.TrimSpace(s)
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\n", "<br/>")
	s = strings.ReplaceAll(s, "|", "\\|")
	return s
}

func mdDash(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "—"
	}
	return s
}

func mdCodeOrDash(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "—"
	}
	return "`" + s + "`"
}

func firstMDNonEmpty(vs ...string) string {
	for _, v := range vs {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func boolCN(v bool) string {
	if v {
		return "是"
	}
	return "否"
}

func formatIDName(id, name string) string {
	id = strings.TrimSpace(id)
	name = strings.TrimSpace(name)
	switch {
	case name != "" && id != "" && name != id:
		return fmt.Sprintf("%s（`%s`）", name, id)
	case name != "":
		return name
	case id != "":
		return "`" + id + "`"
	default:
		return "—"
	}
}

func joinCodeList(items []string) string {
	clean := trimNonEmptySlice(items)
	if len(clean) == 0 {
		return "—"
	}
	out := make([]string, 0, len(clean))
	for _, item := range clean {
		out = append(out, "`"+item+"`")
	}
	return strings.Join(out, "、")
}

func trimNonEmptySlice(items []string) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		if t := strings.TrimSpace(item); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func containsTrimmed(list []string, target string) bool {
	target = strings.TrimSpace(target)
	if target == "" {
		return true
	}
	for _, x := range list {
		if strings.TrimSpace(x) == target {
			return true
		}
	}
	return false
}

func formatADFields(fields []ADField) string {
	if len(fields) == 0 {
		return "—"
	}
	parts := make([]string, 0, len(fields))
	for _, f := range fields {
		if strings.TrimSpace(f.Name) == "" {
			continue
		}
		item := strings.TrimSpace(f.Name)
		if t := strings.TrimSpace(f.Type); t != "" {
			item += ":" + t
		}
		if f.Required {
			item += "*"
		}
		parts = append(parts, "`"+item+"`")
	}
	if len(parts) == 0 {
		return "—"
	}
	return strings.Join(parts, "、")
}

func formatADRelations(rels []ADRelation) string {
	if len(rels) == 0 {
		return "—"
	}
	parts := make([]string, 0, len(rels))
	for _, r := range rels {
		t := strings.TrimSpace(r.Target)
		if t == "" {
			continue
		}
		item := t
		if n := strings.TrimSpace(r.Name); n != "" {
			item = n + ":" + item
		}
		if k := strings.TrimSpace(r.Kind); k != "" {
			item += "（" + k + "）"
		}
		parts = append(parts, item)
	}
	if len(parts) == 0 {
		return "—"
	}
	return strings.Join(parts, "、")
}

func formatAPIErrors(errs []ADApiError) string {
	if len(errs) == 0 {
		return "—"
	}
	parts := make([]string, 0, len(errs))
	for _, e := range errs {
		code := strings.TrimSpace(e.Code)
		if code == "" {
			continue
		}
		if m := strings.TrimSpace(e.Meaning); m != "" {
			parts = append(parts, code+" "+m)
		} else {
			parts = append(parts, code)
		}
	}
	if len(parts) == 0 {
		return "—"
	}
	return strings.Join(parts, "；")
}

func formatVerSchema(ver, schema string, specIDs []string) string {
	parts := []string{}
	if strings.TrimSpace(ver) != "" {
		parts = append(parts, "v"+strings.TrimPrefix(strings.TrimSpace(ver), "v"))
	}
	if strings.TrimSpace(schema) != "" {
		parts = append(parts, "`"+strings.TrimSpace(schema)+"`")
	}
	if len(specIDs) > 0 {
		parts = append(parts, joinCodeList(specIDs))
	}
	if len(parts) == 0 {
		return "—"
	}
	return strings.Join(parts, " / ")
}

func formatSourceLoc(loc *ADSourceLoc) string {
	if loc == nil {
		return "—"
	}
	parts := []string{}
	if s := strings.TrimSpace(loc.File); s != "" {
		parts = append(parts, s)
	}
	if s := strings.TrimSpace(loc.Section); s != "" {
		parts = append(parts, s)
	}
	if s := strings.TrimSpace(loc.Anchor); s != "" {
		parts = append(parts, "#"+s)
	}
	if loc.LineStart > 0 {
		if loc.LineEnd >= loc.LineStart && loc.LineEnd > 0 {
			parts = append(parts, fmt.Sprintf("L%d-L%d", loc.LineStart, loc.LineEnd))
		} else {
			parts = append(parts, fmt.Sprintf("L%d", loc.LineStart))
		}
	}
	if len(parts) == 0 {
		return "—"
	}
	return strings.Join(parts, " · ")
}

func adStageScopeLabel(scope string) string {
	switch strings.TrimSpace(scope) {
	case ADStageScopePBCDetail:
		return "PBC 级详细 AD（C–F）"
	case ADStageScopeMacroSkeleton:
		return "阶段一宏观战略骨架（A–B）"
	case ADStageScopeFull:
		return "完整架构设计（A–F）"
	case ADDesignModeMacro:
		return "项目宏观 AD（A–B）"
	default:
		return "兼容契约"
	}
}

func subdomainKindLabel(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "core":
		return "核心域（`core`）"
	case "supporting":
		return "支撑域（`supporting`）"
	case "generic":
		return "通用域（`generic`）"
	default:
		return mdDash(kind)
	}
}

func actorKindLabel(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "person":
		return "业务角色（`person`）"
	case "system":
		return "外部系统（`system`）"
	case "org":
		return "组织机构（`org`）"
	default:
		return mdDash(kind)
	}
}

func conceptColorLabel(color string) string {
	switch strings.TrimSpace(color) {
	case ADConceptMomentInterval:
		return "时刻-区间（`moment_interval`）"
	case ADConceptRole:
		return "角色（`role`）"
	case ADConceptPartyPlaceThing:
		return "人-事-物（`party_place_thing`）"
	case ADConceptDescription:
		return "描述（`description`）"
	default:
		return "待确认"
	}
}

func deploymentKindLabel(kind string) string {
	switch strings.TrimSpace(kind) {
	case ADDeploymentService:
		return "微服务（`service`）"
	case ADDeploymentJob:
		return "任务（`job`）"
	case ADDeploymentGateway:
		return "网关（`gateway`）"
	case ADDeploymentStatic:
		return "静态资源（`static`）"
	default:
		return mdDash(kind)
	}
}

func mmdIdent(prefix, raw string) string {
	var b strings.Builder
	b.WriteString(prefix)
	b.WriteByte('_')
	wrote := false
	for _, r := range strings.TrimSpace(raw) {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' {
			b.WriteRune(r)
			wrote = true
		} else {
			b.WriteByte('_')
		}
	}
	if !wrote {
		return prefix + "_node"
	}
	return b.String()
}

func mmdEREntity(raw string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(raw) {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), "_")
	if out == "" {
		return "table_node"
	}
	if out[0] >= '0' && out[0] <= '9' {
		return "t_" + out
	}
	return out
}

func mmdERType(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "string"
	}
	var b strings.Builder
	for _, r := range raw {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
		} else if r == '(' || r == ',' || r == ' ' {
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), "_")
	if out == "" {
		return "string"
	}
	return out
}

func mmdERCardinality(raw string) string {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "1:1":
		return "||--||"
	case "1:N":
		return "||--o{"
	case "N:1":
		return "}o--||"
	case "N:M", "M:N":
		return "}o--o{"
	default:
		return "}o--||"
	}
}

func mmdQuote(s string) string {
	s = strings.TrimSpace(s)
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\"", "'")
	return s
}

func mmdInlineText(s string) string {
	s = mmdQuote(s)
	s = strings.ReplaceAll(s, ";", " ")
	s = strings.ReplaceAll(s, ":", " ")
	return strings.Join(strings.Fields(s), " ")
}
