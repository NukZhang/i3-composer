package store

import (
	"encoding/json"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/zhangkun/i3-composer/internal/domain"
)

// UnitRepoBundleInput 是构建单个交付单元「工程文件 + 源码」完整仓库文件集的输入。
type UnitRepoBundleInput struct {
	CleanDelivery  bool
	ProjectName    string
	Unit           Unit
	BRD            *BRDView
	View           *View
	ProjectMacroAD *ADDesignRunView
	ReadPrototype  func(meta PrototypeImport) ([]byte, error)
}

// BuildUnitRepoFiles 将交付单元的工程文档（BRD/PRD/AD/AT/Backlog/原型）、工作项 Spec Kit
// 过程文档与执行审计（specs/<item-id>/）以及全部源码统一整理为可直接提交到 GitLab 独立仓库的文件集合：
//   - 业务源码保留原相对路径放在仓库根目录，克隆后即可直接构建运行；
//   - 工程文档放在 docs/，交互原型放在 prototype/，工作项过程文档与审计快照放在 specs/<item-id>/；
//   - 若源码本身未提供 README.md，则生成一份包含项目/单元/文档与 Spec 索引的 README.md。
func BuildUnitRepoFiles(in UnitRepoBundleInput) map[string]string {
	files := map[string]string{}
	v := in.View

	// 1) 源码文件优先以原路径写入根目录（HEAD 提交优先，无提交或草稿更新时取最新代码版本）。
	codeVersion := ""
	var codeFiles map[string]string
	if v != nil {
		if len(v.Versions[domain.Code]) > 0 {
			latestCode := v.Versions[domain.Code][len(v.Versions[domain.Code])-1]
			codeVersion = latestCode.V
			codeFiles = latestCode.Files
		}
		if len(codeFiles) == 0 && len(v.Commits) > 0 {
			if cv := v.Commits[0].Tree[domain.Code]; cv != "" {
				if ver, ok := domain.Find(v.Versions, domain.Code, cv); ok {
					codeVersion = ver.V
					codeFiles = ver.Files
				}
			}
		}
		for rawPath, content := range codeFiles {
			clean := sanitizeRepoPath(rawPath)
			if clean == "" {
				continue
			}
			files[clean] = content
		}
	}

	// 2) 工程文档统一落入 docs/ 目录。
	docSummary := make([]string, 0, 8)
	if in.BRD != nil && strings.TrimSpace(in.BRD.Text) != "" {
		files["docs/brd.md"] = in.BRD.Text
		docSummary = append(docSummary, fmt.Sprintf("- `docs/brd.md`（项目 BRD %s）", in.BRD.V))
	}
	if in.ProjectMacroAD != nil && in.ProjectMacroAD.Design != nil {
		macroMeta := domain.ADMarkdownMeta{
			ProjectID:   in.Unit.Proj,
			ProjectName: in.ProjectName,
			RunID:       in.ProjectMacroAD.Run.RunID,
			Version:     in.ProjectMacroAD.Run.BRDVersion,
			StageScope:  in.ProjectMacroAD.Run.Mode,
			By:          in.ProjectMacroAD.Run.Model,
			At:          in.ProjectMacroAD.FinishedAt,
		}
		if macroMD := domain.RenderProjectMacroADMarkdown(*in.ProjectMacroAD.Design, macroMeta); strings.TrimSpace(macroMD) != "" {
			files["docs/project-ad.md"] = macroMD
			docSummary = append(docSummary, fmt.Sprintf("- `docs/project-ad.md`（项目级宏观架构设计 %s）", nonEmptyOrDash(in.ProjectMacroAD.Run.RunID)))
		}
	}
	if v != nil {
		for _, spec := range []struct {
			art  domain.Artifact
			file string
			name string
		}{
			{domain.PRD, "docs/prd.md", "需求规格 PRD"},
			{domain.AD, "docs/ad.md", "架构设计 AD"},
			{domain.AT, "docs/at.md", "验收测试 AT"},
			{domain.Backlog, "docs/backlog.md", "需求池 Backlog"},
		} {
			ver, ok := latestArtifactVersion(v, spec.art)
			if !ok {
				continue
			}
			if spec.art == domain.AD {
				adMD := strings.TrimSpace(ver.MD)
				if adMD == "" && ver.Structured != nil && !ver.Structured.IsMacroSkeleton() {
					av := v.ADAuthorizations()
					auth := domain.ADAuthorizationFor(in.Unit.ID, ver, v.Versions[domain.AD], av.Grants, av.Revokes)
					grantID := ""
					if auth.Auth != nil {
						grantID = auth.Auth.GrantID
					}
					adMD = domain.RenderADMarkdown(*ver.Structured, domain.ADMarkdownMeta{
						ProjectID:   in.Unit.Proj,
						ProjectName: in.ProjectName,
						UnitID:      in.Unit.ID,
						UnitName:    in.Unit.Name,
						Version:     ver.V,
						StageScope:  ver.Structured.StageScope,
						By:          ver.By,
						At:          ver.At,
						Confirmed:   ver.Structured.Confirmed,
						ConfirmedBy: ver.Structured.ConfirmedBy,
						ConfirmedAt: ver.Structured.ConfirmedAt,
						Authorized:  auth.Authorized,
						GrantID:     grantID,
					})
				} else if adMD != "" {
					adMD = ver.MD
				}
				if strings.TrimSpace(adMD) != "" {
					files[spec.file] = adMD
					docSummary = append(docSummary, fmt.Sprintf("- `%s`（%s %s）", spec.file, spec.name, ver.V))
				}
				if ver.Structured != nil && !ver.Structured.IsMacroSkeleton() {
					files["docs/ad-contract.json"] = domain.RenderADContract(*ver.Structured)
					docSummary = append(docSummary, fmt.Sprintf("- `docs/ad-contract.json`（AD 结构化契约原件 %s）", ver.V))
				}
				continue
			}
			if strings.TrimSpace(ver.MD) != "" {
				files[spec.file] = ver.MD
				docSummary = append(docSummary, fmt.Sprintf("- `%s`（%s %s）", spec.file, spec.name, ver.V))
			}
		}

		// 3) 交互原型：文本说明 + 已上传的 UTF-8 原型原件（如 prototype.html）。
		var protoNotes []string
		if ver, ok := latestArtifactVersion(v, domain.Proto); ok {
			if strings.TrimSpace(ver.MD) != "" {
				files["prototype/proto.md"] = ver.MD
				protoNotes = append(protoNotes, fmt.Sprintf("- `prototype/proto.md`（原型文档 %s）", ver.V))
			}
			// 优先找最新绑定到原型版本的交付原件，其次找最近一次评审上传原件。
			var selected *PrototypeImport
			if ver.PrototypeImportSeq > 0 {
				for i := len(v.ProtoImports) - 1; i >= 0; i-- {
					if v.ProtoImports[i].Seq == ver.PrototypeImportSeq {
						meta := v.ProtoImports[i]
						selected = &meta
						break
					}
				}
			}
			if selected == nil && len(v.ProtoImports) > 0 {
				meta := v.ProtoImports[len(v.ProtoImports)-1]
				selected = &meta
			}
			if selected != nil {
				addPrototypeImport(files, *selected, in.ReadPrototype, &protoNotes)
			}
		} else if len(v.ProtoImports) > 0 {
			addPrototypeImport(files, v.ProtoImports[len(v.ProtoImports)-1], in.ReadPrototype, &protoNotes)
		}
		docSummary = append(docSummary, protoNotes...)
	}

	// 4) 工作项 Spec Kit 过程文档与执行审计落入 specs/<item-id>/ 目录。
	// 仅对存在协作/AI 笔记或已发起过执行的工作项生成，避免给从未启动的待办 Task 制造空目录。
	specSummary := appendItemSpecFiles(files, in)

	// 5) 若源码中没有 README.md，则生成单元工程索引说明，保证空单元首次同步也有有意义的提交内容。
	if _, exists := files["README.md"]; !exists {
		files["README.md"] = buildUnitReadme(in, codeVersion, len(codeFiles), docSummary, specSummary)
	}
	if in.CleanDelivery {
		for p := range files {
			if domain.ForbiddenDeliveryPath(p) != nil {
				delete(files, p)
			}
		}
	}
	return files
}

func latestArtifactVersion(v *View, art domain.Artifact) (domain.Version, bool) {
	vers := v.Versions[art]
	if len(vers) == 0 {
		return domain.Version{}, false
	}
	return vers[len(vers)-1], true
}

func addPrototypeImport(files map[string]string, meta PrototypeImport, reader func(PrototypeImport) ([]byte, error), notes *[]string) {
	fileName := path.Base(strings.ReplaceAll(strings.TrimSpace(meta.FileName), "\\", "/"))
	if fileName == "" || fileName == "." || fileName == "/" {
		fileName = "prototype.html"
	}
	if reader != nil && isTextPrototype(meta, fileName) {
		if raw, err := reader(meta); err == nil && len(raw) > 0 && utf8.Valid(raw) {
			target := "prototype/" + fileName
			files[target] = string(raw)
			*notes = append(*notes, fmt.Sprintf("- `%s`（上传原型原件，%d 字节）", target, len(raw)))
			return
		}
	}
	// 非 UTF-8 文本原件（如 PDF/图片）写入清单说明，避免破坏文本提交。
	manifest := fmt.Sprintf("# 交互原型附件清单\n\n- 文件名：%s\n- 媒体类型：%s\n- 大小：%d 字节\n- Digest：`%s`\n",
		fileName, meta.MediaType, meta.Size, meta.Digest)
	files["prototype/MANIFEST.md"] = manifest
	*notes = append(*notes, fmt.Sprintf("- `prototype/MANIFEST.md`（原件 `%s` 摘要索引）", fileName))
}

func isTextPrototype(meta PrototypeImport, fileName string) bool {
	mt := strings.ToLower(strings.TrimSpace(meta.MediaType))
	if strings.HasPrefix(mt, "text/") || strings.Contains(mt, "svg") || strings.Contains(mt, "json") {
		return true
	}
	switch strings.ToLower(path.Ext(fileName)) {
	case ".html", ".htm", ".svg", ".md", ".txt", ".json", ".css", ".js":
		return true
	default:
		return false
	}
}

func sanitizeRepoPath(raw string) string {
	p := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
	p = strings.TrimLeft(p, "/")
	if p == "" {
		return ""
	}
	clean := path.Clean(p)
	if clean == "." || clean == "/" || strings.HasPrefix(clean, "../") || clean == ".." {
		return ""
	}
	return clean
}

func buildUnitReadme(in UnitRepoBundleInput, codeVersion string, codeCount int, docSummary, specSummary []string) string {
	var b strings.Builder
	title := strings.TrimSpace(in.Unit.Name)
	if title == "" {
		title = in.Unit.ID
	}
	fmt.Fprintf(&b, "# %s\n\n", title)
	b.WriteString("本仓库由 **Ginloop** 自动托管，按「一个交付单元一个仓库」统一沉淀工程文档、交互原型、Spec 过程审计与业务源码。\n\n")
	b.WriteString("## 单元信息\n\n")
	if strings.TrimSpace(in.ProjectName) != "" {
		fmt.Fprintf(&b, "- **所属项目**：%s（`%s`）\n", in.ProjectName, in.Unit.Proj)
	}
	fmt.Fprintf(&b, "- **交付单元**：%s（`%s`）\n", title, in.Unit.ID)
	if strings.TrimSpace(in.Unit.Code) != "" {
		fmt.Fprintf(&b, "- **单元编码**：`%s`\n", in.Unit.Code)
	}
	if strings.TrimSpace(in.Unit.Responsibility) != "" {
		fmt.Fprintf(&b, "- **职责边界**：%s\n", in.Unit.Responsibility)
	}
	if in.View != nil && len(in.View.Commits) > 0 {
		fmt.Fprintf(&b, "- **当前提交 HEAD**：`%s`", in.View.Commits[0].No)
		if in.View.Commits[0].Tag != "" {
			fmt.Fprintf(&b, "（Tag `%s`）", in.View.Commits[0].Tag)
		}
		b.WriteString("\n")
	}
	if codeVersion != "" {
		fmt.Fprintf(&b, "- **源码版本**：`%s`（共 %d 个源码文件）\n", codeVersion, codeCount)
	}
	if len(docSummary) > 0 {
		b.WriteString("\n## 工程文档与原型\n\n")
		for _, line := range docSummary {
			b.WriteString(line + "\n")
		}
	}
	if len(specSummary) > 0 {
		b.WriteString("\n## Spec 过程与审计目录（`specs/`）\n\n")
		for _, line := range specSummary {
			b.WriteString(line + "\n")
		}
	}
	return b.String()
}

// shouldExportItemSpec 判断工作项是否应落入 specs/<id>/ 目录：
// 只要存在协作/AI 笔记，或者已经发起/跑过执行（Run 非空且不是 idea），就纳入过程与审计沉淀。
func shouldExportItemSpec(it *Item) bool {
	if it == nil {
		return false
	}
	if len(it.Notes) > 0 || it.SpecDelivery != nil {
		return true
	}
	run := strings.TrimSpace(it.Run)
	return run != "" && run != "idea"
}

func SpecNote(it *Item, name string) (ItemNote, bool) {
	action := domain.SpecAction(name)
	if n, ok := it.specNotes[action]; ok {
		return n, true
	}
	// 兼容直接组装的视图及 item.created 中的旧笔记。
	for i := len(it.Notes) - 1; i >= 0; i-- {
		n := it.Notes[i]
		if n.Action == action && isSpecOutput(n) {
			return n, true
		}
	}
	return ItemNote{}, false
}

// 交付包与显式同步共用同一正文，仓库回流的 Markdown 不再重复套模板。
func SpecDocuments(v *View, it *Item) map[string]string {
	docs := map[string]string{}
	plan, hasPlan := SpecNote(it, "plan.md")
	for _, name := range domain.SpecNames() {
		n, ok := SpecNote(it, name)
		switch {
		case ok && n.Source == "repo-pull":
			docs[name] = n.Text
		case name == "tasks.md":
			if text := buildItemTasksMarkdown(v, it, plan, hasPlan); text != "" {
				docs[name] = text
			}
		case ok:
			heading := "Spec 业务规格"
			if name == "plan.md" {
				heading = "Plan 实施方案与任务"
			}
			docs[name] = buildItemAINoteMarkdown(heading, it, n)
		case it.SpecDelivery != nil:
			heading, text := "Spec 业务规格（结构化规格交付）", it.SpecDelivery.Docs.Spec
			if name == "plan.md" {
				heading, text = "Plan 实施方案（结构化规格交付）", it.SpecDelivery.Docs.Plan
			}
			if strings.TrimSpace(text) != "" {
				docs[name] = buildItemSpecDeliveryMarkdown(heading, it, text)
			}
		}
	}
	return docs
}

func appendItemSpecFiles(files map[string]string, in UnitRepoBundleInput) []string {
	v := in.View
	if v == nil || len(v.Items) == 0 {
		return nil
	}
	summary := make([]string, 0)
	manifest := domain.SpecSyncManifest{Items: map[string]domain.SpecFeature{}}
	active := ""
	for _, itemID := range slices.Sorted(maps.Keys(v.Items)) {
		it := v.Items[itemID]
		if !shouldExportItemSpec(it) {
			continue
		}
		safeID := domain.SafeSpecID(it.ID)
		if safeID == "" {
			safeID = domain.SafeSpecID(itemID)
		}
		if safeID == "" {
			continue
		}
		dir := "specs/" + safeID
		generated := make([]string, 0, 6)

		docs := SpecDocuments(v, it)
		feature := domain.SpecFeature{FeatureDir: dir, Files: map[string]domain.SpecFileBase{}}
		for _, name := range domain.SpecNames() {
			if body, ok := docs[name]; ok {
				n, _ := SpecNote(it, name)
				if name == "tasks.md" && n.Seq == 0 {
					n, _ = SpecNote(it, "plan.md")
				}
				files[dir+"/"+name] = domain.AttachSpecSyncHeader(body, it.ID, n.Seq)
				feature.Files[name] = domain.SpecFileBase{BaseSHA256: domain.SpecSHA(body), PlatformNoteSeq: n.Seq, RepoCommitSHA: n.SourceCommit, SyncedAt: n.At}
				generated = append(generated, "`"+name+"`")
			}
		}
		if len(docs) > 0 {
			manifest.Items[itemID] = feature
			if active == "" {
				active = dir
			}
		}
		if hasItemClarifyEvidence(it) {
			files[dir+"/clarify.md"] = buildItemClarifyMarkdown(it)
			generated = append(generated, "`clarify.md`")
		}
		if reviewNote, ok := latestAINoteByAction(it.Notes, "ai_review"); ok {
			files[dir+"/review.md"] = buildItemAINoteMarkdown("AI 代码评审报告", it, reviewNote)
			generated = append(generated, "`review.md`")
		}

		// 客户交付不附内部执行快照，也不生成指向快照的索引。
		if !in.CleanDelivery {
			files[dir+"/audit.md"] = buildItemAuditMarkdown(in, it)
			generated = append(generated, "`audit.md`")
		}

		if len(generated) == 0 {
			continue
		}
		label := strings.TrimSpace(it.ID)
		if label == "" {
			label = itemID
		}
		if title := strings.TrimSpace(it.Title); title != "" {
			label = label + " " + title
		}
		summary = append(summary, fmt.Sprintf("- `%s/`（%s：%s）", dir, label, strings.Join(generated, "、")))
	}
	if active != "" {
		data, _ := json.MarshalIndent(manifest, "", "  ")
		files[domain.SpecManifestPath] = string(data)
		data, _ = json.Marshal(map[string]string{"feature_directory": active})
		files[domain.SpecFeaturePath] = string(data)
	}
	return summary
}

func latestAINoteByAction(notes []ItemNote, action string) (ItemNote, bool) {
	for i := len(notes) - 1; i >= 0; i-- {
		n := notes[i]
		if n.Kind == "ai" && n.Action == action && strings.TrimSpace(n.Text) != "" {
			return n, true
		}
	}
	return ItemNote{}, false
}

// 人工触发消息不是规格正文，只有带来源的仓库回流例外。
func isSpecOutput(n ItemNote) bool {
	return (n.Kind == "ai" || n.Kind == "system" || n.Source == "repo-pull") && strings.TrimSpace(n.Text) != ""
}

func isClarifyDecisionNote(n ItemNote) bool {
	switch n.Action {
	case "clarify_answer", "clarify_check", "clarify_auto_resolved":
		return true
	}
	return n.Kind == "user" && n.Stage == "clarify"
}

func hasItemClarifyEvidence(it *Item) bool {
	if it == nil {
		return false
	}
	for _, n := range it.Notes {
		if isClarifyDecisionNote(n) || len(n.Questions) > 0 {
			return true
		}
	}
	return it.SpecDelivery != nil && len(it.SpecDelivery.Questions) > 0
}

func buildItemSpecDeliveryMarkdown(heading string, it *Item, body string) string {
	var b strings.Builder
	title := strings.TrimSpace(it.Title)
	if title != "" {
		fmt.Fprintf(&b, "# %s · %s %s\n\n", heading, it.ID, title)
	} else {
		fmt.Fprintf(&b, "# %s · %s\n\n", heading, it.ID)
	}
	fmt.Fprintf(&b, "- **工作项 ID**：`%s`\n", it.ID)
	if title != "" {
		fmt.Fprintf(&b, "- **工作项标题**：%s\n", title)
	}
	if it.SpecDelivery != nil {
		fmt.Fprintf(&b, "- **来源**：结构化规格交付（第 %d 轮 / 修订 %d / 阶段 `%s`）\n",
			it.SpecDelivery.Round, it.SpecDelivery.Revision, it.SpecDelivery.Stage)
	}
	b.WriteString("\n---\n\n")
	b.WriteString(strings.TrimSpace(body))
	b.WriteString("\n")
	return b.String()
}

func buildItemTasksMarkdown(v *View, it *Item, planNote ItemNote, hasPlanNote bool) string {
	if it == nil {
		return ""
	}
	var subTasks []*Item
	if v != nil && it.Kind == "Story" {
		for _, id := range slices.Sorted(maps.Keys(v.Items)) {
			child := v.Items[id]
			if child != nil && child.Parent == it.ID && child.Kind != "Story" {
				subTasks = append(subTasks, child)
			}
		}
	}
	var specTasks string
	if it.SpecDelivery != nil {
		specTasks = strings.TrimSpace(it.SpecDelivery.Docs.Tasks)
	}
	planTasksSection := ""
	if hasPlanNote {
		planTasksSection = extractPlanTasksSection(planNote.Text)
	}
	if len(subTasks) == 0 && specTasks == "" && planTasksSection == "" && !hasPlanNote {
		return ""
	}
	var b strings.Builder
	title := strings.TrimSpace(it.Title)
	if title != "" {
		fmt.Fprintf(&b, "# Tasks 实施任务清单 · %s %s\n\n", it.ID, title)
	} else {
		fmt.Fprintf(&b, "# Tasks 实施任务清单 · %s\n\n", it.ID)
	}
	fmt.Fprintf(&b, "- **工作项 ID**：`%s`\n", it.ID)
	if title != "" {
		fmt.Fprintf(&b, "- **工作项标题**：%s\n", title)
	}
	if len(subTasks) > 0 {
		b.WriteString("\n## 1. Backlog 关联子任务\n\n")
		b.WriteString("| 编号 | 任务标题 | 点数 | 负责人 | 状态 |\n")
		b.WriteString("| --- | --- | --- | --- | --- |\n")
		for _, t := range subTasks {
			pt := "-"
			if t.PT > 0 {
				pt = fmt.Sprintf("%d", t.PT)
			}
			st := nonEmptyOrDash(t.Run)
			if st == "-" {
				st = nonEmptyOrDash(t.St)
			}
			fmt.Fprintf(&b, "| `%s` | %s | %s | %s | `%s` |\n",
				mdTableCell(t.ID),
				mdTableCell(t.Title),
				pt,
				mdTableCell(nonEmptyOrDash(t.Owner)),
				mdTableCell(st),
			)
		}
	}
	if planTasksSection != "" {
		b.WriteString("\n## 2. 方案任务拆解与验收清单（来自 `plan.md`）\n\n")
		b.WriteString(planTasksSection + "\n")
	} else if specTasks != "" {
		b.WriteString("\n## 2. 结构化规格实施任务\n\n")
		b.WriteString(specTasks + "\n")
	} else if hasPlanNote {
		b.WriteString("\n## 2. 方案来源说明\n\n")
		b.WriteString("本工作项的实施方案与任务拆解见同目录 `plan.md`。\n")
	}
	return b.String()
}

// extractPlanTasksSection 从 plan.md 中提取「实施任务 / 任务拆解」章节正文；若未匹配到显式章节则返回空串。
func extractPlanTasksSection(md string) string {
	lines := strings.Split(strings.TrimSpace(md), "\n")
	inSection := false
	var collected []string
	for _, raw := range lines {
		t := strings.TrimSpace(raw)
		if strings.HasPrefix(t, "## ") {
			if inSection {
				break
			}
			lower := strings.ToLower(t)
			if strings.Contains(t, "任务") || strings.Contains(lower, "task") {
				inSection = true
				continue
			}
		}
		if inSection {
			collected = append(collected, raw)
		}
	}
	return strings.TrimSpace(strings.Join(collected, "\n"))
}

func buildItemAINoteMarkdown(heading string, it *Item, n ItemNote) string {
	var b strings.Builder
	title := strings.TrimSpace(it.Title)
	if title != "" {
		fmt.Fprintf(&b, "# %s · %s %s\n\n", heading, it.ID, title)
	} else {
		fmt.Fprintf(&b, "# %s · %s\n\n", heading, it.ID)
	}
	fmt.Fprintf(&b, "- **工作项 ID**：`%s`\n", it.ID)
	if title != "" {
		fmt.Fprintf(&b, "- **工作项标题**：%s\n", title)
	}
	if strings.TrimSpace(n.Model) != "" {
		fmt.Fprintf(&b, "- **生成模型**：`%s`\n", strings.TrimSpace(n.Model))
	} else if n.Kind == "system" {
		b.WriteString("- **生成来源**：确定性基线模板（未调用大模型）\n")
	}
	if n.Tokens > 0 {
		fmt.Fprintf(&b, "- **Token 消耗**：%d\n", n.Tokens)
	}
	if n.Ms > 0 {
		fmt.Fprintf(&b, "- **耗时**：%d ms\n", n.Ms)
	}
	if strings.TrimSpace(n.At) != "" {
		fmt.Fprintf(&b, "- **时间**：%s\n", strings.TrimSpace(n.At))
	}
	if strings.TrimSpace(n.By) != "" {
		fmt.Fprintf(&b, "- **操作人**：%s\n", strings.TrimSpace(n.By))
	}
	if strings.TrimSpace(n.RequestID) != "" {
		fmt.Fprintf(&b, "- **请求 ID**：`%s`\n", strings.TrimSpace(n.RequestID))
	}
	b.WriteString("\n---\n\n")
	b.WriteString(strings.TrimSpace(n.Text))
	b.WriteString("\n")
	return b.String()
}

func buildItemClarifyMarkdown(it *Item) string {
	var b strings.Builder
	title := strings.TrimSpace(it.Title)
	if title != "" {
		fmt.Fprintf(&b, "# Clarify 澄清记录 · %s %s\n\n", it.ID, title)
	} else {
		fmt.Fprintf(&b, "# Clarify 澄清记录 · %s\n\n", it.ID)
	}
	fmt.Fprintf(&b, "- **工作项 ID**：`%s`\n", it.ID)
	if title != "" {
		fmt.Fprintf(&b, "- **工作项标题**：%s\n", title)
	}

	b.WriteString("\n## 待澄清问题清单\n\n")
	var qNotes []ItemNote
	for _, n := range it.Notes {
		if len(n.Questions) > 0 {
			qNotes = append(qNotes, n)
		}
	}
	if len(qNotes) == 0 && it.SpecDelivery != nil && len(it.SpecDelivery.Questions) > 0 {
		for qi, q := range it.SpecDelivery.Questions {
			fmt.Fprintf(&b, "%d. [%s] %s\n", qi+1, strings.TrimSpace(q.Key), strings.TrimSpace(q.Prompt))
		}
	} else if len(qNotes) == 0 {
		b.WriteString("未在账本中记录结构化待澄清问题清单。\n")
	} else {
		for roundIdx, n := range qNotes {
			if len(qNotes) > 1 {
				meta := make([]string, 0, 2)
				if strings.TrimSpace(n.At) != "" {
					meta = append(meta, strings.TrimSpace(n.At))
				}
				if strings.TrimSpace(n.Model) != "" {
					meta = append(meta, "`"+strings.TrimSpace(n.Model)+"`")
				}
				if len(meta) > 0 {
					fmt.Fprintf(&b, "### 第 %d 轮（%s）\n\n", roundIdx+1, strings.Join(meta, " · "))
				} else {
					fmt.Fprintf(&b, "### 第 %d 轮\n\n", roundIdx+1)
				}
			}
			for qi, q := range n.Questions {
				q = strings.TrimSpace(q)
				if q != "" {
					fmt.Fprintf(&b, "%d. %s\n", qi+1, q)
				}
			}
			if roundIdx < len(qNotes)-1 {
				b.WriteString("\n")
			}
		}
	}

	b.WriteString("\n## 澄清检查与决策时间线\n\n")
	var answers []ItemNote
	for _, n := range it.Notes {
		if isClarifyDecisionNote(n) {
			answers = append(answers, n)
		}
	}
	if len(answers) == 0 {
		b.WriteString("暂无人工澄清答复或自动口径检查记录。\n")
	} else {
		for idx, n := range answers {
			at := strings.TrimSpace(n.At)
			if at == "" {
				at = "时间未记录"
			}
			by := strings.TrimSpace(n.By)
			if by == "" {
				by = n.Kind
			}
			act := strings.TrimSpace(n.Action)
			if act == "" {
				act = "clarify"
			}
			actLabel := act
			switch act {
			case "clarify_answer":
				actLabel = "clarify_answer · 人工业务拍板"
			case "clarify_auto_resolved":
				actLabel = "clarify_auto_resolved · 直通自动采纳推荐方案"
			case "clarify_check":
				actLabel = "clarify_check · 直通口径检查无阻塞"
			}
			fmt.Fprintf(&b, "### %d. [%s] %s（`%s`）\n\n", idx+1, at, by, actLabel)
			b.WriteString(strings.TrimSpace(n.Text) + "\n")
			if idx < len(answers)-1 {
				b.WriteString("\n")
			}
		}
	}
	return b.String()
}

// writeAuditStageSection 在审计快照里按五步汇总「谁做的、什么模型、输入哪一版」。
//
// 与页面同源：步骤名字与顺序来自 domain.ItemStages，归类来自 domain.ItemStageOfNoteAction。
// 缺模型或缺输入版本时写「判不了」，不拿配置默认值补齐——审计快照的作用正是
// 让人一眼看出哪一步的归因链条断了。
func writeAuditStageSection(b *strings.Builder, it *Item) {
	notesByStage := map[string][]ItemNote{}
	for _, n := range it.Notes {
		stage, ok := domain.ItemStageOfNoteAction(n.Action)
		if !ok {
			continue
		}
		notesByStage[stage] = append(notesByStage[stage], n)
	}
	b.WriteString("| STEP | 阶段 | 状态 | 执行者 | 模型 | 输入版本 | 最近记录 |\n")
	b.WriteString("| --- | --- | --- | --- | --- | --- | --- |\n")
	for _, def := range domain.ItemStages() {
		st, started, actor, model, inputVer, at := auditStageFacts(def.Key, it, notesByStage[def.Key])
		if !started {
			// 还没做的步骤不写「判不了」：那是「没做」，不是「查不到」。
			fmt.Fprintf(b, "| %d | %s | %s | - | - | - | - |\n",
				def.Index, mdTableCell(def.Name+" / "+def.Label), mdTableCell(st))
			continue
		}
		fmt.Fprintf(b, "| %d | %s | %s | %s | %s | %s | %s |\n",
			def.Index,
			mdTableCell(def.Name+" / "+def.Label),
			mdTableCell(st),
			mdTableCell(orUnknown(actor)),
			mdTableCell(orUnknown(model)),
			mdTableCell(orUnknown(inputVer)),
			mdTableCell(nonEmptyOrDash(at)),
		)
	}
}

// auditStageFacts 只读事实：状态来自工作项与关联提交，执行者/模型来自协作记录，
// 输入版本来自 Backlog / AD / 关联提交 / 验收清单绑定提交。
func auditStageFacts(key string, it *Item, notes []ItemNote) (status string, started bool, actor, model, inputVer, at string) {
	var latest ItemNote
	for _, n := range notes {
		if strings.TrimSpace(n.At) >= strings.TrimSpace(latest.At) {
			latest = n
		}
		if strings.TrimSpace(n.Model) != "" {
			model = strings.TrimSpace(n.Model)
		}
	}
	at = strings.TrimSpace(latest.At)
	if latest.By != "" {
		actor = strings.TrimSpace(latest.By)
	}
	commit := strings.TrimSpace(it.Version)
	tagged := strings.TrimSpace(it.Tag) != "" || it.Run == "tagged" || it.Run == "published"
	switch key {
	case domain.ItemStagePrepare:
		// 准入与 spec 合成 Prepare：状态按两半合看，没有 spec 记录就只说准入。
		switch {
		case it.Admit != nil && it.Admit.St == "admitted":
			status = "准入已通过"
		case it.Admit != nil:
			status = "准入未通过"
		case len(notes) > 0:
			status = "已产出 spec.md"
		default:
			status = "待预检"
		}
		inputVer = strings.TrimSpace(it.AcceptBy)
		if inputVer != "" {
			inputVer = "验收人 " + inputVer
		}
	case domain.ItemStageClarify:
		if len(notes) > 0 {
			status = "已澄清"
		} else {
			status = "无待澄清项"
		}
	case domain.ItemStagePlan:
		if len(notes) > 0 {
			status = "已产出 plan.md"
		} else {
			status = "待方案"
		}
	case domain.ItemStageBuild:
		switch {
		case tagged, it.Run == "verified", it.Run == "waiting":
			status = "机器链路已完成"
		case it.Run == "running":
			status = "执行中"
		case it.Run == "blocked", it.Run == "failed":
			status = "受阻/失败"
		default:
			status = "待执行"
		}
		inputVer = commit
	case domain.ItemStageVerify:
		switch {
		case tagged:
			status = "已打 tag " + strings.TrimSpace(it.Tag)
		case it.Run == "verified", it.Run == "waiting":
			status = "待人工验收"
		default:
			status = "未到验收"
		}
		if tagged {
			actor = "human"
		}
	}
	// started 表示「这一步已经有事实」：有协作记录、有准入结论、或工作项已经推进到该步之后。
	started = len(notes) > 0 || (key == domain.ItemStagePrepare && it.Admit != nil) ||
		((key == domain.ItemStageBuild || key == domain.ItemStageVerify) &&
			(it.Run == "running" || it.Run == "waiting" || it.Run == "verified" || it.Run == "blocked" || it.Run == "failed" || tagged))
	// 已打 tag 的项，Verify 一定发生过。
	if tagged && key == domain.ItemStageVerify {
		started = true
	}
	return status, started, actor, model, inputVer, at
}

// orUnknown 让审计快照里的空归因显式写成「判不了」，而不是一个会被读成「没有」的空格。
func orUnknown(s string) string {
	if strings.TrimSpace(s) == "" {
		return "判不了"
	}
	return strings.TrimSpace(s)
}

func buildItemAuditMarkdown(in UnitRepoBundleInput, it *Item) string {
	var b strings.Builder
	v := in.View
	title := strings.TrimSpace(it.Title)
	if title != "" {
		fmt.Fprintf(&b, "# 执行与审计快照 · %s %s\n\n", it.ID, title)
	} else {
		fmt.Fprintf(&b, "# 执行与审计快照 · %s\n\n", it.ID)
	}

	// 1. 基本信息
	b.WriteString("## 1. 工作项基本信息\n\n")
	fmt.Fprintf(&b, "- **工作项 ID**：`%s`\n", it.ID)
	if title != "" {
		fmt.Fprintf(&b, "- **标题**：%s\n", title)
	}
	kindDesc := strings.TrimSpace(it.Kind)
	if strings.TrimSpace(it.Type) != "" {
		if kindDesc != "" {
			kindDesc += " / " + strings.TrimSpace(it.Type)
		} else {
			kindDesc = strings.TrimSpace(it.Type)
		}
	}
	if kindDesc != "" {
		fmt.Fprintf(&b, "- **类型**：%s\n", kindDesc)
	}
	if strings.TrimSpace(it.Parent) != "" {
		fmt.Fprintf(&b, "- **所属 Story**：`%s`\n", strings.TrimSpace(it.Parent))
	}
	unitID := strings.TrimSpace(it.PBC)
	if unitID == "" {
		unitID = strings.TrimSpace(in.Unit.ID)
	}
	unitName := strings.TrimSpace(in.Unit.Name)
	if unitName != "" && unitID != "" {
		fmt.Fprintf(&b, "- **所属单元**：%s（`%s`）\n", unitName, unitID)
	} else if unitID != "" {
		fmt.Fprintf(&b, "- **所属单元**：`%s`\n", unitID)
	}
	fmt.Fprintf(&b, "- **状态**：需求 `%s` / 执行 `%s`\n", nonEmptyOrDash(it.St), nonEmptyOrDash(it.Run))
	fmt.Fprintf(&b, "- **负责角色**：%s\n", nonEmptyOrDash(it.Owner))
	if strings.TrimSpace(it.By) != "" {
		fmt.Fprintf(&b, "- **最近操作人**：%s\n", strings.TrimSpace(it.By))
	}
	if strings.TrimSpace(it.At) != "" {
		fmt.Fprintf(&b, "- **最近更新时间**：%s\n", strings.TrimSpace(it.At))
	}
	if strings.TrimSpace(it.Version) != "" {
		fmt.Fprintf(&b, "- **关联提交**：`%s`\n", strings.TrimSpace(it.Version))
	} else {
		b.WriteString("- **关联提交**：暂无\n")
	}
	if strings.TrimSpace(it.Tag) != "" {
		fmt.Fprintf(&b, "- **已打 Tag**：`%s`\n", strings.TrimSpace(it.Tag))
	} else {
		b.WriteString("- **已打 Tag**：暂无\n")
	}
	if strings.TrimSpace(it.Blocked) != "" {
		if strings.TrimSpace(it.BlockedBy) != "" {
			fmt.Fprintf(&b, "- **阻塞原因**：%s（阻塞方：%s）\n", strings.TrimSpace(it.Blocked), strings.TrimSpace(it.BlockedBy))
		} else {
			fmt.Fprintf(&b, "- **阻塞原因**：%s\n", strings.TrimSpace(it.Blocked))
		}
	}
	if strings.TrimSpace(it.Failed) != "" {
		if strings.TrimSpace(it.FailedStatus) != "" {
			fmt.Fprintf(&b, "- **失败原因**：%s（状态：`%s`）\n", strings.TrimSpace(it.Failed), strings.TrimSpace(it.FailedStatus))
		} else {
			fmt.Fprintf(&b, "- **失败原因**：%s\n", strings.TrimSpace(it.Failed))
		}
	}

	// 2. 准入记录与补录输入
	hasInputs := len(it.Accept) > 0 || len(it.Data) > 0 || strings.TrimSpace(it.AcceptBy) != "" || strings.TrimSpace(it.ComplyBy) != ""
	if it.Admit != nil || hasInputs {
		b.WriteString("\n## 2. 准入记录与补录输入\n\n")
		if it.Admit != nil {
			meta := make([]string, 0, 2)
			if strings.TrimSpace(it.Admit.By) != "" {
				meta = append(meta, "判定人="+strings.TrimSpace(it.Admit.By))
			}
			if strings.TrimSpace(it.Admit.At) != "" {
				meta = append(meta, "时间="+strings.TrimSpace(it.Admit.At))
			}
			if len(meta) > 0 {
				fmt.Fprintf(&b, "- **准入结论**：`%s`（%s）\n", nonEmptyOrDash(it.Admit.St), strings.Join(meta, "，"))
			} else {
				fmt.Fprintf(&b, "- **准入结论**：`%s`\n", nonEmptyOrDash(it.Admit.St))
			}
			for _, w := range it.Admit.Waivers {
				if strings.TrimSpace(w) != "" {
					fmt.Fprintf(&b, "  - 放行说明：%s\n", strings.TrimSpace(w))
				}
			}
			for _, r := range it.Admit.Reasons {
				if strings.TrimSpace(r) != "" {
					fmt.Fprintf(&b, "  - 未通过原因：%s\n", strings.TrimSpace(r))
				}
			}
		}
		if len(it.Accept) > 0 {
			b.WriteString("- **验收口径**：\n")
			for _, a := range it.Accept {
				if strings.TrimSpace(a) != "" {
					fmt.Fprintf(&b, "  - %s\n", strings.TrimSpace(a))
				}
			}
		}
		if len(it.Data) > 0 {
			fmt.Fprintf(&b, "- **数据范围**：%s\n", strings.Join(it.Data, "、"))
		}
		if strings.TrimSpace(it.AcceptBy) != "" {
			fmt.Fprintf(&b, "- **验收人**：%s\n", strings.TrimSpace(it.AcceptBy))
		}
		if strings.TrimSpace(it.ComplyBy) != "" {
			fmt.Fprintf(&b, "- **合规背责人**：%s\n", strings.TrimSpace(it.ComplyBy))
		}
	} else {
		b.WriteString("\n## 2. 准入记录与补录输入\n\n暂无准入判定与补录输入记录。\n")
	}

	// 3. 五步与机器执行链路
	b.WriteString("\n## 3. 执行链路\n\n")
	writeAuditStageSection(&b, it)

	// 3.1 机器链路逐格状态：这是流水线内部的「跑到哪一格」，不是第二套阶段口径，
	// 每格都标注它归到五步里的哪一步（Gitee #IL2RJC）。
	b.WriteString("\n### 3.1 机器链路逐格\n\n")
	if len(it.Steps) > 0 {
		b.WriteString("| 序号 | 步骤名称 | 标识 | 所属五步 | 状态 | 时间 | 说明 |\n")
		b.WriteString("| --- | --- | --- | --- | --- | --- | --- |\n")
		for idx, st := range it.Steps {
			name := mdTableCell(st.N)
			if st.Human {
				name += "（人工闸）"
			}
			stage, ok := domain.ItemStageOfDeliveryStep(st.K)
			stageLabel := "判不了"
			if ok {
				stageLabel = domain.ItemStageName(stage)
			}
			fmt.Fprintf(&b, "| %d | %s | `%s` | %s | `%s` | %s | %s |\n",
				idx+1,
				name,
				mdTableCell(st.K),
				mdTableCell(stageLabel),
				mdTableCell(nonEmptyOrDash(st.St)),
				mdTableCell(nonEmptyOrDash(st.At)),
				mdTableCell(nonEmptyOrDash(st.D)),
			)
		}
	} else {
		b.WriteString("尚未初始化执行链路步骤。\n")
	}

	// 4. 真实测试、构建与部署证据（严格按工作项/提交归属，缺证据不编造）
	b.WriteString("\n## 4. 真实测试、构建与部署证据\n\n")
	if matchedTest := matchItemTestEvidence(v, it); matchedTest != nil {
		parts := []string{fmt.Sprintf("通过 **%d/%d**", matchedTest.Pass, matchedTest.Total)}
		if strings.TrimSpace(matchedTest.Commit) != "" {
			parts = append(parts, fmt.Sprintf("提交 `%s`", strings.TrimSpace(matchedTest.Commit)))
		}
		if strings.TrimSpace(matchedTest.Sandbox) != "" {
			parts = append(parts, fmt.Sprintf("沙箱 `%s`", strings.TrimSpace(matchedTest.Sandbox)))
		}
		if strings.TrimSpace(matchedTest.Scope) != "" {
			parts = append(parts, fmt.Sprintf("范围 %s", strings.TrimSpace(matchedTest.Scope)))
		}
		if strings.TrimSpace(matchedTest.At) != "" {
			parts = append(parts, fmt.Sprintf("时间 %s", strings.TrimSpace(matchedTest.At)))
		}
		if strings.TrimSpace(matchedTest.By) != "" {
			parts = append(parts, fmt.Sprintf("执行人 %s", strings.TrimSpace(matchedTest.By)))
		}
		fmt.Fprintf(&b, "- **真实测试结果**：%s\n", strings.Join(parts, "，"))
		for _, fail := range matchedTest.Failures {
			if strings.TrimSpace(fail) != "" {
				fmt.Fprintf(&b, "  - 失败项：%s\n", strings.TrimSpace(fail))
			}
		}
	} else {
		b.WriteString("- **真实测试结果**：暂无与本工作项或当前提交匹配的测试证据（判不了）\n")
	}

	if digest := matchItemBuildDigest(v, it); digest != "" {
		fmt.Fprintf(&b, "- **构建产物 Digest**：`%s`（提交 `%s`）\n", digest, strings.TrimSpace(it.Version))
	} else {
		b.WriteString("- **构建产物 Digest**：暂无\n")
	}

	matchedDeploys := matchItemDeploys(v, it)
	if strings.TrimSpace(it.URL) == "" && len(matchedDeploys) == 0 {
		b.WriteString("- **部署 URL**：暂无\n")
	} else {
		if strings.TrimSpace(it.URL) != "" {
			fmt.Fprintf(&b, "- **部署 URL**：%s\n", strings.TrimSpace(it.URL))
		}
		for _, d := range matchedDeploys {
			meta := make([]string, 0, 5)
			if strings.TrimSpace(d.Env) != "" {
				meta = append(meta, "环境 `"+strings.TrimSpace(d.Env)+"`")
			}
			if strings.TrimSpace(d.Status) != "" {
				meta = append(meta, "状态 `"+strings.TrimSpace(d.Status)+"`")
			}
			if strings.TrimSpace(d.Tag) != "" {
				meta = append(meta, "Tag `"+strings.TrimSpace(d.Tag)+"`")
			}
			if strings.TrimSpace(d.Commit) != "" {
				meta = append(meta, "提交 `"+strings.TrimSpace(d.Commit)+"`")
			}
			if strings.TrimSpace(d.At) != "" {
				meta = append(meta, "时间 "+strings.TrimSpace(d.At))
			}
			urlText := strings.TrimSpace(d.URL)
			if urlText == "" {
				urlText = "无独立 URL"
			}
			if len(meta) > 0 {
				fmt.Fprintf(&b, "- **部署记录**：%s（%s）\n", urlText, strings.Join(meta, "，"))
			} else {
				fmt.Fprintf(&b, "- **部署记录**：%s\n", urlText)
			}
		}
	}

	// 5. 全部协作与 AI 交互记录摘要时间线
	b.WriteString("\n## 5. 协作与 AI 交互记录时间线\n\n")
	if len(it.Notes) > 0 {
		b.WriteString("| 序号 | 时间 | 角色 / 来源 | 动作 | 模型 / Tokens | 内容摘要 |\n")
		b.WriteString("| --- | --- | --- | --- | --- | --- |\n")
		for idx, n := range it.Notes {
			actor := strings.TrimSpace(n.By)
			kind := strings.TrimSpace(n.Kind)
			roleLabel := kind
			if actor != "" && actor != kind {
				if kind != "" {
					roleLabel = kind + " / " + actor
				} else {
					roleLabel = actor
				}
			}
			act := strings.TrimSpace(n.Action)
			if strings.TrimSpace(n.Stage) != "" {
				if act != "" {
					act += " (" + strings.TrimSpace(n.Stage) + ")"
				} else {
					act = strings.TrimSpace(n.Stage)
				}
			}
			modelInfo := formatNoteModelMeta(n)
			fmt.Fprintf(&b, "| %d | %s | %s | %s | %s | %s |\n",
				idx+1,
				mdTableCell(nonEmptyOrDash(n.At)),
				mdTableCell(nonEmptyOrDash(roleLabel)),
				mdTableCell(nonEmptyOrDash(act)),
				mdTableCell(modelInfo),
				mdTableCell(summarizeNoteExcerpt(n.Text, 80)),
			)
		}
	} else {
		b.WriteString("暂无协作或 AI 交互记录。\n")
	}
	return b.String()
}

func matchItemTestEvidence(v *View, it *Item) *TestResult {
	if v == nil || it == nil {
		return nil
	}
	// 优先按工作项关联提交号查询历史测试证据，其次按工作项 ID 查询，
	// 避免后续工作项覆盖 v.Test 后导致早期工作项的 audit.md 误报「判不了」（#IL2326）。
	if ver := strings.TrimSpace(it.Version); ver != "" && v.TestsByCommit != nil {
		if tr := v.TestsByCommit[ver]; tr != nil {
			return tr
		}
	}
	if id := strings.TrimSpace(it.ID); id != "" && v.TestsByItem != nil {
		if tr := v.TestsByItem[id]; tr != nil {
			return tr
		}
	}
	if v.Test == nil {
		return nil
	}
	if v.Test.ItemID != "" && v.Test.ItemID == it.ID {
		return v.Test
	}
	if it.Version != "" && v.Test.Commit == it.Version {
		return v.Test
	}
	return nil
}

func matchItemBuildDigest(v *View, it *Item) string {
	if v == nil || it == nil || strings.TrimSpace(it.Version) == "" {
		return ""
	}
	ver := strings.TrimSpace(it.Version)
	if digest := strings.TrimSpace(v.Builds[ver]); digest != "" {
		return digest
	}
	for _, c := range v.Commits {
		if c.No == ver && strings.TrimSpace(c.Digest) != "" {
			return strings.TrimSpace(c.Digest)
		}
	}
	return ""
}

func matchItemDeploys(v *View, it *Item) []Deploy {
	if v == nil || it == nil || len(v.Deploys) == 0 {
		return nil
	}
	var out []Deploy
	for _, d := range v.Deploys {
		if (d.ID != "" && d.ID == it.ID) ||
			(it.Tag != "" && d.Tag == it.Tag) ||
			(it.Version != "" && d.Commit == it.Version) {
			out = append(out, d)
		}
	}
	return out
}

func formatNoteModelMeta(n ItemNote) string {
	parts := make([]string, 0, 3)
	if strings.TrimSpace(n.Model) != "" {
		parts = append(parts, "`"+strings.TrimSpace(n.Model)+"`")
	}
	if n.Tokens > 0 {
		parts = append(parts, fmt.Sprintf("%d tokens", n.Tokens))
	}
	if n.Ms > 0 {
		parts = append(parts, fmt.Sprintf("%dms", n.Ms))
	}
	if len(parts) == 0 {
		return "-"
	}
	return strings.Join(parts, " / ")
}

func summarizeNoteExcerpt(text string, maxRunes int) string {
	for _, rawLine := range strings.Split(text, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		rs := []rune(line)
		if len(rs) > maxRunes {
			return string(rs[:maxRunes]) + "…"
		}
		return line
	}
	return "-"
}

func nonEmptyOrDash(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "-"
	}
	return s
}

func mdTableCell(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "|", "\\|")
	return strings.TrimSpace(s)
}
