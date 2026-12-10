package store

import (
	"fmt"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/zhangkun/i3-composer/internal/domain"
)

// UnitRepoBundleInput 是构建单个交付单元「工程文件 + 源码」完整仓库文件集的输入。
type UnitRepoBundleInput struct {
	ProjectName   string
	Unit          Unit
	BRD           *BRDView
	View          *View
	ReadPrototype func(meta PrototypeImport) ([]byte, error)
}

// BuildUnitRepoFiles 将交付单元的工程文档（BRD/PRD/AD/AT/Backlog/原型）与全部源码
// 统一整理为可直接提交到 GitLab 独立仓库的文件集合：
//   - 业务源码保留原相对路径放在仓库根目录，克隆后即可直接构建运行；
//   - 工程文档放在 docs/，交互原型放在 prototype/；
//   - 若源码本身未提供 README.md，则生成一份包含项目/单元/版本索引的 README.md。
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
			if ver, ok := latestArtifactVersion(v, spec.art); ok && strings.TrimSpace(ver.MD) != "" {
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

	// 4) 若源码中没有 README.md，则生成单元工程索引说明，保证空单元首次同步也有有意义的提交内容。
	if _, exists := files["README.md"]; !exists {
		files["README.md"] = buildUnitReadme(in, codeVersion, len(codeFiles), docSummary)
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

func buildUnitReadme(in UnitRepoBundleInput, codeVersion string, codeCount int, docSummary []string) string {
	var b strings.Builder
	title := strings.TrimSpace(in.Unit.Name)
	if title == "" {
		title = in.Unit.ID
	}
	fmt.Fprintf(&b, "# %s\n\n", title)
	b.WriteString("本仓库由 **i3 Composer** 自动托管，按「一个交付单元一个仓库」统一沉淀工程文档、交互原型与业务源码。\n\n")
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
	return b.String()
}
