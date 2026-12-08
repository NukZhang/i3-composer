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
	writeJSON(w, http.StatusOK, v)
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
	if err := s.requireSignedRole(r, c.Role, ActBrd); err != nil {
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
	if err := s.requireSignedRole(r, c.Role, ActBrd); err != nil {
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
	if err := s.requireSignedRole(r, c.Role, ActBrd); err != nil {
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
		result := map[string]string{"proj": project, "v": version, "st": domain.StAccepted}
		if draft.St == domain.StAccepted {
			// 重试旧确认只返回原结果，不能把较新的确认版本换回去。
			writeJSON(w, http.StatusOK, result)
			return nil
		}
		if draft != brd.Latest() || draft.St != domain.StDraft {
			return fmt.Errorf("%w：BRD %s 已不是最新草稿，请刷新后重新选择版本", store.ErrSnapshotChanged, version)
		}
		if !validBacklogMarkdown(draft.Text) {
			return fmt.Errorf("%w：请保存有效的 UTF-8 Markdown 正文再提交确认", errBadRequest)
		}
		// 确认与保存复用同一个游标。若有人先保存了新版，重试仍核对用户原来选的版本。
		_, err = log.Append(ctx, unitsLog, store.FactBRDConfirmed, c.Role.String(),
			store.BRDConfirmation{Proj: project, V: version, DraftSeq: draft.Seq},
			store.AppendCondition{AfterSeq: len(facts)})
		if errors.Is(err, store.ErrSnapshotChanged) {
			continue
		}
		if err != nil {
			return err
		}
		s.publish(unitsLog, store.FactBRDConfirmed, map[string]any{"proj": project, "v": version})
		writeJSON(w, http.StatusOK, result)
		return nil
	}
	return store.ErrAppendBusy
}

type brdDraft struct {
	Note       string `json:"note"`
	Text       string `json:"text,omitempty"`
	File       string `json:"file,omitempty"`
	TextBase64 []byte `json:"textBase64,omitempty"`
}

func (s *Server) writeBRDDraft(w http.ResponseWriter, r *http.Request, project string, role Role, draft brdDraft) error {
	// 小草稿保留旧事实的 text 字段。大草稿用 Base64，避免 JSON 转义超过 Dapr 的 4 MiB 请求限制。
	if len(draft.Text) > 512<<10 {
		draft.TextBase64 = []byte(draft.Text)
		draft.Text = ""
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
		_, err = s.sharedLog().Append(ctx, unitsLog, store.FactBRDSaved, by, struct {
			Proj string `json:"proj"`
			V    string `json:"v"`
			At   string `json:"at"`
			By   string `json:"by"`
			St   string `json:"st"`
			brdDraft
		}{Proj: project, V: version, At: nowStamp(), By: by, St: "draft", brdDraft: draft},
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
