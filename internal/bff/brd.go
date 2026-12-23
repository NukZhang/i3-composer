package bff

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

const (
	brdTextLimit = 1 << 20
	brdNoteLimit = 512 << 10
	// JSON 可以把一个正文字节转义为六个字节。正文和保存说明分开计量。
	brdJSONLimit = 6*brdTextLimit + brdNoteLimit + (4 << 10)
	brdFormLimit = brdTextLimit + (64 << 10)
	// 确认请求体只带一句理由（Gitee #IL2RJ8），不需要正文级别的额度。
	brdConfirmBodyLimit = 8 << 10
)

// loadBRD 读某个项目的 BRD 版本线（v2.7 起 BRD 挂在项目上）。
func (s *Server) loadBRD(ctx context.Context, proj string) (*store.BRDView, error) {
	facts, err := s.sharedLog().Load(ctx, unitsLog)
	if err != nil {
		return nil, err
	}
	return store.ProjectBRD(facts, proj)
}

// brdProj 保留不传项目号时读取种子项目的旧入口。
func brdProj(r *http.Request) string {
	p := strings.TrimSpace(r.URL.Query().Get("proj"))
	if p == "" {
		return store.DefaultProject
	}
	return p
}

func (s *Server) brd(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	v, err := s.loadBRD(r.Context(), brdProj(r))
	if err != nil {
		return err
	}
	// 最新正文供编辑器使用，旧版本正文按需读取。
	for i := range v.Vers {
		v.Vers[i].Text = ""
	}
	// 评审结论随版本线一起下发（Gitee #IL2RJ8）：条目正文只在 reviews 里，按版本查；
	// review / reviewStale 是「当前这一版的结论、还作不作数」——stale 是读时判断，
	// 评审的 v 不是当前最新版就算失效，账本里那条事实一个字不改。
	review, stale := v.ReviewState()
	// 模板解析与缺失检查（Gitee #IL5685）：只要当前有正文，立即按标准模板检查缺失项并回传页面。
	var templateCheck *domain.BRDTemplateReport
	if strings.TrimSpace(v.Text) != "" {
		file := v.V
		if latest := v.Latest(); latest != nil && strings.TrimSpace(latest.File) != "" {
			file = latest.File
		}
		rep := domain.AnalyzeBRDTemplate(v.Text, domain.BRDParseOptions{File: file})
		templateCheck = &rep
	}
	writeJSON(w, http.StatusOK, struct {
		*store.BRDView
		Review        *store.BRDReview          `json:"review"`
		ReviewStale   bool                      `json:"reviewStale"`
		KnowledgeBase bool                      `json:"knowledgeBase"`
		KnowledgeNote string                    `json:"knowledgeNote"`
		ReviewScope   string                    `json:"reviewScope"`
		ReviewStatus  *brdReviewRun             `json:"reviewStatus,omitempty"`
		TemplateCheck *domain.BRDTemplateReport `json:"templateCheck,omitempty"`
	}{
		BRDView: v, Review: review, ReviewStale: stale,
		KnowledgeBase: brdReviewKnowledgeBaseIntegrated, KnowledgeNote: brdReviewKBNote,
		ReviewScope: brdReviewScope(), ReviewStatus: s.getBRDReviewRun(brdProj(r)),
		TemplateCheck: templateCheck,
	})
	return nil
}

// brdTemplate 提供标准 BRD 模板下载（默认 .md 附件，?format=json 返回结构化定义与正文，#IL5685）。
func (s *Server) brdTemplate(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	projectName := strings.TrimSpace(r.URL.Query().Get("projectName"))
	md := domain.BRDStandardTemplateMarkdown(projectName)
	if strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("format")), "json") {
		writeJSON(w, http.StatusOK, map[string]any{
			"version":  domain.BRDStandardTemplateVersion,
			"filename": domain.BRDStandardTemplateFilename,
			"markdown": md,
			"sections": domain.BRDStandardTemplateSections(),
		})
		return nil
	}
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{
		"filename": domain.BRDStandardTemplateFilename,
	}))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = io.WriteString(w, md)
	return nil
}

// checkBRDTemplate 按标准模板实时解析草稿正文，返回缺失章节、识别统计与修复提醒（不落账，#IL5685）。
func (s *Server) checkBRDTemplate(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, brdJSONLimit))
	if err != nil {
		return brdBodyError(err)
	}
	if !utf8.Valid(body) {
		return fmt.Errorf("%w：BRD 必须使用 UTF-8", errBadRequest)
	}
	var in struct {
		Text string `json:"text"`
		File string `json:"file"`
	}
	if err := json.Unmarshal(body, &in); err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	if len(in.Text) > brdTextLimit {
		return fmt.Errorf("%w：BRD 正文不能超过 1 MiB", errTooLarge)
	}
	report := domain.AnalyzeBRDTemplate(in.Text, domain.BRDParseOptions{File: strings.TrimSpace(in.File)})
	writeJSON(w, http.StatusOK, report)
	return nil
}

func (s *Server) requireBRDProject(ctx context.Context, project string) error {
	exists, err := s.projectExists(ctx, project)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("%w：项目 %s 不存在", errNotFound, project)
	}
	return nil
}

func (s *Server) saveBRD(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.requireSigned(); err != nil {
		return err
	}
	project := brdProj(r)
	// 旧账本的种子项目在引入项目登记前已经能保存 BRD。
	if project != store.DefaultProject {
		if err := s.requireBRDProject(r.Context(), project); err != nil {
			return err
		}
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, brdJSONLimit))
	if err != nil {
		return brdBodyError(err)
	}
	var in struct {
		Text string `json:"text"`
		Note string `json:"note"`
	}
	if !utf8.Valid(body) {
		return fmt.Errorf("%w：BRD 必须使用 UTF-8", errBadRequest)
	}
	if err := json.Unmarshal(body, &in); err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	if err := validateBRDText(in.Text); err != nil {
		return err
	}
	if strings.TrimSpace(in.Note) == "" {
		in.Note = "保存 BRD 草稿"
	}
	encodedNote, err := json.Marshal(in.Note)
	if err != nil {
		return err
	}
	if len(encodedNote) > brdNoteLimit {
		return fmt.Errorf("%w：BRD 保存说明过长", errTooLarge)
	}
	return s.writeBRDDraft(w, r, project, c.Role, brdDraft{Text: in.Text, Note: in.Note})
}

func (s *Server) uploadBRD(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.requireSigned(); err != nil {
		return err
	}
	project := r.PathValue("id")
	if queryProject := r.URL.Query().Get("proj"); queryProject != "" && queryProject != project {
		return fmt.Errorf("%w：BRD 上传的项目必须与路径一致", errBadRequest)
	}
	if err := s.requireBRDProject(r.Context(), project); err != nil {
		return err
	}
	name, original, err := readBRDUpload(w, r)
	if err != nil {
		event := uploadRejection{ProjectID: project, Target: "brd"}
		return s.rejectUpload(r, c.Role, event, "markdown-upload", nil, err)
	}
	return s.writeBRDDraft(w, r, project, c.Role, brdDraft{
		File: name, TextBase64: original, Note: "上传 Markdown",
	})
}

func readBRDUpload(w http.ResponseWriter, r *http.Request) (string, []byte, error) {
	r.Body = http.MaxBytesReader(w, r.Body, brdFormLimit)
	reader, err := r.MultipartReader()
	if err != nil {
		return "", nil, brdBodyError(err)
	}
	// 读取原始 part，避免 MIME 传输解码改写待留存的字节。
	part, err := reader.NextRawPart()
	if err != nil {
		return "", nil, brdBodyError(err)
	}
	name := path.Base(strings.ReplaceAll(part.FileName(), "\\", "/"))
	ext := strings.ToLower(path.Ext(name))
	if part.FormName() != "file" || (ext != ".md" && ext != ".markdown") || !utf8.ValidString(name) {
		return "", nil, fmt.Errorf("%w：请选择一个 .md 或 .markdown 文件", errBadRequest)
	}
	original, err := io.ReadAll(io.LimitReader(part, brdTextLimit+1))
	if err != nil {
		return "", nil, brdBodyError(err)
	}
	if !utf8.Valid(original) || bytes.IndexByte(original, 0) >= 0 {
		return "", nil, fmt.Errorf("%w：BRD 文件必须是 UTF-8 Markdown 文本", errBadRequest)
	}
	if err := validateBRDText(string(original)); err != nil {
		return "", nil, err
	}
	if _, err := reader.NextRawPart(); err != io.EOF {
		if err != nil {
			return "", nil, brdBodyError(err)
		}
		return "", nil, fmt.Errorf("%w：BRD 上传只接受一个文件字段", errBadRequest)
	}
	// multipart 在结束边界停止，继续读完以便对附在边界后的数据也执行总量限制。
	if _, err := io.Copy(io.Discard, r.Body); err != nil {
		return "", nil, brdBodyError(err)
	}
	return name, original, nil
}

func validateBRDText(text string) error {
	if len(text) > brdTextLimit {
		return fmt.Errorf("%w：BRD 正文不能超过 1 MiB", errTooLarge)
	}
	if strings.TrimSpace(strings.TrimPrefix(text, "\ufeff")) == "" {
		return fmt.Errorf("%w：BRD 不能为空", errBadRequest)
	}
	return nil
}

func brdBodyError(err error) error {
	var overflow *http.MaxBytesError
	if errors.As(err, &overflow) {
		return fmt.Errorf("%w：BRD 请求体过大", errTooLarge)
	}
	// 解析器错误可包含请求头和边界原文，返回请求格式说明即可。
	return fmt.Errorf("%w：BRD 请求格式不完整或无效", errBadRequest)
}

func (s *Server) brdVersion(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	v, err := s.findBRDVersion(r)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) brdOriginal(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	v, err := s.findBRDVersion(r)
	if err != nil {
		return err
	}
	if v.File == "" || v.Original == "" {
		return fmt.Errorf("%w：BRD %s 没有上传原件", errNotFound, v.V)
	}
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": v.File}))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = io.WriteString(w, v.Original)
	return nil
}

func (s *Server) findBRDVersion(r *http.Request) (store.BRDVersion, error) {
	v, err := s.loadBRD(r.Context(), r.PathValue("id"))
	if err != nil {
		return store.BRDVersion{}, err
	}
	version := r.PathValue("version")
	if found := v.Version(version); found != nil {
		return *found, nil
	}
	return store.BRDVersion{}, fmt.Errorf("%w：BRD 版本 %s 不存在", errNotFound, version)
}

func (s *Server) confirmBRD(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.requireSigned(); err != nil {
		return err
	}
	project, version := r.PathValue("id"), r.PathValue("version")
	if queryProject := r.URL.Query().Get("proj"); queryProject != "" && queryProject != project {
		return fmt.Errorf("%w：BRD 确认的项目必须与路径一致", errBadRequest)
	}
	ctx := r.Context()
	if project != store.DefaultProject {
		if err := s.requireBRDProject(ctx, project); err != nil {
			return err
		}
	}
	// 理由只在「评审结论为有阻断项」时强制（Gitee #IL2RJ8）。老客户端不带这个字段，
	// 空串就是「没带理由」；是否允许空由这一刻的评审结论决定，而不是由请求格式决定。
	// 请求体可能完全没有（老客户端直接 POST 空 body），读失败只按「没带理由」处理。
	reason, err := readBRDConfirmReason(w, r)
	if err != nil {
		return err
	}
	log := s.sharedLog()
	for range 8 {
		facts, err := log.Load(ctx, unitsLog)
		if err != nil {
			return err
		}
		brd, err := store.ProjectBRD(facts, project)
		if err != nil {
			return err
		}
		draft := brd.Version(version)
		if draft == nil {
			return fmt.Errorf("%w：BRD 版本 %s 不存在", errNotFound, version)
		}
		review := brd.ReviewOf(version)
		// 回执带评审状态（Gitee #IL2RJ8）：reviewed=false 就是「未评审」，
		// 不给一个看着像通过的结论；verdict 只在真的评审过时才是三档之一。
		result := map[string]any{
			"proj": project, "v": version, "st": domain.StAccepted,
			"reviewed": review != nil, "reviewVerdict": "", "reason": "",
		}
		if review != nil {
			result["reviewVerdict"] = review.Verdict
		}
		if draft.St == domain.StAccepted {
			// 重试旧确认只返回原结果，不能把较新的确认版本换回去。
			result["reason"] = draft.ConfirmReason
			writeJSON(w, http.StatusOK, result)
			return nil
		}
		if draft != brd.Latest() || draft.St != domain.StDraft {
			return fmt.Errorf("%w：BRD %s 已不是最新草稿，请刷新后重新选择版本", store.ErrSnapshotChanged, version)
		}
		if review != nil && review.Verdict == store.BRDVerdictBlock && reason == "" {
			// 有阻断项还确认，必须留下为什么。这里直接拒绝，不落任何事实：
			// 「被拒的确认」不是一次确认，写进账本只会让历史看起来像确认过。
			return fmt.Errorf("%w：这一版评审结论为有阻断项，请填写确认理由后再提交", errBadRequest)
		}
		if !validBacklogMarkdown(draft.Text) {
			return fmt.Errorf("%w：请保存有效的 UTF-8 Markdown 正文再提交确认", errBadRequest)
		}
		// 确认与保存复用同一个游标。若有人先保存了新版，重试仍核对用户原来选的版本。
		_, err = log.Append(ctx, unitsLog, store.FactBRDConfirmed, c.Role.String(),
			store.BRDConfirmation{Proj: project, V: version, DraftSeq: draft.Seq, Reason: reason},
			store.AppendCondition{AfterSeq: len(facts)})
		if errors.Is(err, store.ErrSnapshotChanged) {
			continue
		}
		if err != nil {
			return err
		}
		result["reason"] = reason
		s.publish(unitsLog, store.FactBRDConfirmed, map[string]any{"proj": project, "v": version})
		writeJSON(w, http.StatusOK, result)
		return nil
	}
	return store.ErrAppendBusy
}

// readBRDConfirmReason 读确认请求体里的理由。
//
// 没有请求体、或 body 为空，都按「没带理由」处理：老客户端就是这样调确认的，
// 兼容性不能靠调用方补字段。带了 body 但不是合法 JSON 才算请求错误。
func readBRDConfirmReason(w http.ResponseWriter, r *http.Request) (string, error) {
	if r.Body == nil {
		return "", nil
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, brdConfirmBodyLimit))
	if err != nil {
		var overflow *http.MaxBytesError
		if errors.As(err, &overflow) {
			return "", fmt.Errorf("%w：确认请求体过大", errTooLarge)
		}
		return "", fmt.Errorf("%w：确认请求体读取失败", errBadRequest)
	}
	if strings.TrimSpace(string(raw)) == "" {
		return "", nil
	}
	var in struct {
		Reason *string `json:"reason"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return "", fmt.Errorf("%w：确认请求体应为 JSON 对象", errBadRequest)
	}
	if in.Reason == nil {
		return "", nil
	}
	return normalizeBRDConfirmReason(*in.Reason)
}

type brdDraft struct {
	Note       string `json:"note"`
	Text       string `json:"text,omitempty"`
	File       string `json:"file,omitempty"`
	TextBase64 []byte `json:"textBase64,omitempty"`
	// Source 是这一版正文的来源。人工路径（编辑/上传）不填，回落成旧口径：
	// 有 file 是「手动上传」，没有是「手动编辑」——老账本重放不受影响。
	Source string `json:"source,omitempty"`
	// External 是外部文档出处（Gitee #IL2RJ7）；只有连接器拉取才会带。
	External *store.BRDExternal `json:"external,omitempty"`
}

func (s *Server) writeBRDDraft(w http.ResponseWriter, r *http.Request, project string, role Role, draft brdDraft) error {
	// 人工路径显式标来源：老账本没有这个字段时重放不受影响（缺省空串），
	// 但新落的事实要说清这一版是谁写进来的，页面才好把「WorkBuddy」和人工编辑分开。
	if draft.Source == "" {
		draft.Source = domain.SourceManual
		if draft.File != "" {
			draft.Source = domain.SourceManualUpload
		}
	}
	version, err := s.appendBRDDraft(r.Context(), project, role.String(), draft, false)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, map[string]any{"v": version, "proj": project})
	return nil
}

func (s *Server) appendBRDDraft(ctx context.Context, project, by string, draft brdDraft, initial bool) (string, error) {
	for range 8 {
		facts, err := s.sharedLog().Load(ctx, unitsLog)
		if err != nil {
			return "", err
		}
		cur, err := store.ProjectBRD(facts, project)
		if err != nil {
			return "", err
		}
		if initial && len(cur.Vers) > 0 {
			return cur.V, nil
		}
		version := nextBRDVersion(cur)
		// 版本号和初始模板的判断同一次落链，避免迟来的初始化覆盖人工草稿。
		_, err = s.sharedLog().Append(ctx, unitsLog, store.FactBRDSaved, by,
			newBRDSavedPayload(project, version, nowStamp(), by, "draft", draft),
			store.AppendCondition{AfterSeq: len(facts)})
		if errors.Is(err, store.ErrSnapshotChanged) {
			continue
		}
		if err != nil {
			return "", err
		}
		s.publish("units", "brd.saved", map[string]any{"v": version, "proj": project})
		return version, nil
	}
	return "", store.ErrAppendBusy
}

// brdSavedPayload 是 brd.saved 的落账形状。
//
// 人工保存、连接器拉取与 MCP 提交（Gitee #IL367H）三条写入路径共用它：
// 各自拼一份 payload 时，字段名或状态值差一个字，重放就会静默丢一版。
type brdSavedPayload struct {
	Proj string `json:"proj"`
	V    string `json:"v"`
	At   string `json:"at"`
	By   string `json:"by"`
	St   string `json:"st"`
	brdDraft
}

// newBRDSavedPayload 装配一条 brd.saved 载荷，并切换大正文的编码。
//
// 小草稿保留旧事实的 text 字段。大草稿用 Base64，避免 JSON 转义超过 Dapr 的 4 MiB 请求限制。
// draft 按值传入，调用方的变量不受影响。
func newBRDSavedPayload(project, version, at, by, st string, draft brdDraft) brdSavedPayload {
	if len(draft.Text) > 512<<10 {
		draft.TextBase64 = []byte(draft.Text)
		draft.Text = ""
	}
	return brdSavedPayload{Proj: project, V: version, At: at, By: by, St: st, brdDraft: draft}
}

func nextBRDVersion(cur *store.BRDView) string {
	if len(cur.Vers) == 0 {
		// 第一版是 0.1，不是 1.1：新项目刚开始写，还没到「能对外」的版本。
		return "v0.1"
	}
	// 0.x 阶段就在 0.x 上递增（0.1 → 0.2）：把 0.1 强行提到 1.2 会假装
	// 这份 BRD 已经「到 1 了」，评审时会误读成熟度。
	major, minor := -1, -1
	for _, v := range cur.Vers {
		var a, b int
		if _, err := fmt.Sscanf(v.V, "v%d.%d", &a, &b); err == nil {
			if a > major || (a == major && b > minor) {
				major, minor = a, b
			}
		}
	}
	if major < 0 {
		return "v0.1"
	}
	if major == 0 {
		return fmt.Sprintf("v0.%d", minor+1)
	}
	return fmt.Sprintf("v1.%d", minor+1)
}
