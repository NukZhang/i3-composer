package bff

import (
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/zhangkun/i3-composer/docs"
	"github.com/zhangkun/i3-composer/internal/domain"
	workbuddyskills "github.com/zhangkun/i3-composer/workbuddy-skills"
)

// 标准模板统一下载、WorkBuddy Skill 套件打包下载、快速开始指南同源读取与 AT 实时解析体检（Gitee #IL5X7M / #IL5XXG）。
//
// 单一来源：
//   - GET /api/templates/{kind}（brd | prd | at）直接复用 domain.*StandardTemplateMarkdown；
//   - GET /api/integrations/mcp/skills.zip 直接打包内嵌的 workbuddy-skills/ 目录；
//   - GET /api/integrations/mcp/quickstart（兼容 .md）直接输出内嵌的 docs/WORKBUDDY_QUICKSTART.md；
//   - POST /api/artifacts/at/check 直接复用 domain.AnalyzeATTemplate，纯只读不落账。

// downloadTemplate 处理 GET /api/templates/{kind}（支持 brd | prd | at）。
func (s *Server) downloadTemplate(w http.ResponseWriter, r *http.Request, _ reqCtx) error {
	kind := strings.ToLower(strings.TrimSpace(r.PathValue("kind")))
	var (
		version  string
		filename string
		markdown string
		sections any
	)
	switch kind {
	case "brd":
		name := strings.TrimSpace(r.URL.Query().Get("projectName"))
		version = domain.BRDStandardTemplateVersion
		filename = domain.BRDStandardTemplateFilename
		markdown = domain.BRDStandardTemplateMarkdown(name)
		sections = domain.BRDStandardTemplateSections()
	case "prd":
		name := strings.TrimSpace(r.URL.Query().Get("unitName"))
		version = domain.PRDStandardTemplateVersion
		filename = domain.PRDStandardTemplateFilename
		markdown = domain.PRDStandardTemplateMarkdown(name)
		sections = domain.PRDStandardTemplateSections()
	case "at":
		name := strings.TrimSpace(r.URL.Query().Get("unitName"))
		version = domain.ATStandardTemplateVersion
		filename = domain.ATStandardTemplateFilename
		markdown = domain.ATStandardTemplateMarkdown(name)
		sections = domain.ATStandardTemplateSections()
	default:
		return fmt.Errorf("%w：模板类型只支持 brd、prd 或 at（收到 %q）", errBadRequest, kind)
	}

	if strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("format")), "json") {
		writeJSON(w, http.StatusOK, map[string]any{
			"kind":     kind,
			"version":  version,
			"filename": filename,
			"markdown": markdown,
			"sections": sections,
		})
		return nil
	}

	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{
		"filename": filename,
	}))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = io.WriteString(w, markdown)
	return nil
}

// mcpSkillsZip 处理 GET /api/integrations/mcp/skills.zip：返回内嵌 WorkBuddy Skill 套件压缩包。
// 套件本身不含任何密钥或业务数据，供配置页与用户直接下载安装。
func (s *Server) mcpSkillsZip(w http.ResponseWriter, _ *http.Request, _ reqCtx) error {
	payload, err := workbuddyskills.BuildZip()
	if err != nil {
		return fmt.Errorf("打包 WorkBuddy Skill 套件失败：%w", err)
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{
		"filename": workbuddyskills.ZipFilename,
	}))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(payload)
	return nil
}

// mcpQuickstart 处理 GET /api/integrations/mcp/quickstart（及 .md 兼容路由）：
// 默认返回纯 Markdown 正文供页面在线阅读；携带 ?download=1 时附加下载头供一键保存分发。
func (s *Server) mcpQuickstart(w http.ResponseWriter, r *http.Request, _ reqCtx) error {
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-cache")
	dl := strings.TrimSpace(r.URL.Query().Get("download"))
	if dl == "1" || strings.EqualFold(dl, "true") {
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", docs.WorkBuddyQuickstartFilename))
	}
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, docs.WorkBuddyQuickstartMarkdown)
	return nil
}

// checkATTemplate 处理 POST /api/artifacts/at/check：对 AT Markdown 正文执行纯只读确定性解析体检。
// 允许空正文返回结构化阻断报告（ready=false, checks=0），避免编辑器清空正文时产生 HTTP 报错。
func (s *Server) checkATTemplate(w http.ResponseWriter, r *http.Request, _ reqCtx) error {
	const atCheckJSONLimit = 6*artifactUploadLimit + (64 << 10)
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, atCheckJSONLimit))
	if err != nil {
		return brdBodyError(err)
	}
	if !utf8.Valid(body) {
		return fmt.Errorf("%w：AT 必须使用合法 UTF-8 编码", errBadRequest)
	}
	var in struct {
		Text string `json:"text"`
		File string `json:"file"`
	}
	if err := json.Unmarshal(body, &in); err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	if strings.IndexByte(in.Text, 0) >= 0 {
		return fmt.Errorf("%w：AT 正文不能包含 NUL 字节", errBadRequest)
	}
	if len(in.Text) > artifactUploadLimit {
		return fmt.Errorf("%w：AT 正文不能超过 1 MiB", errTooLarge)
	}
	report := domain.AnalyzeATTemplate(in.Text, strings.TrimSpace(in.File))
	writeJSON(w, http.StatusOK, report)
	return nil
}
