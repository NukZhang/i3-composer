package bff

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 制品文件上传（US-005 / US-006 / US-007：#143 / #144 / #145）。
//
// 上传和「保存草稿」落的是同一条事实 artifact.drafted：草稿之后还要被收敛、提交进版本线，
// 上传只是「这份正文是从文件来的」——另开一条事实会让版本线里出现两种来源不同的版本，
// 而它们本来是同一种东西。区别只在 payload 里多出的 file 字段。

// utf8BOM 是 UTF-8 文件开头的字节序标记：编辑器常默认写上，它不是正文的一部分。
const utf8BOM = "\ufeff"

const (
	artifactUploadLimit = 1 << 20 // 单份制品正文上限 1 MiB：它是 md，不是二进制制品
	artifactFormLimit   = artifactUploadLimit + (64 << 10)
	// artifactNoteLimit 是落账的备注长度上限：备注是人读的一行说明，不是正文。
	artifactNoteLimit = 120
)

// uploadableArtifact 判定这个制品能不能走「上传文件」。
//
// 原型不走这里：它是 HTML/图片/PDF，有自己的导入、快照与沙箱预览（#146）。
// Backlog 也不走：它由 AT 生成，不是人上传的输入。
func uploadableArtifact(t domain.Artifact) bool {
	switch t {
	case domain.PRD, domain.AD, domain.AT:
		return true
	}
	return false
}

// artifactAction 是制品的中文名，用在拒绝原因里。
func artifactAction(t domain.Artifact) string {
	switch t {
	case domain.PRD:
		return "PRD"
	case domain.AD:
		return "AD"
	case domain.AT:
		return "AT"
	case domain.Backlog:
		return "Backlog"
	}
	return string(t)
}

// uploadArtifact 把一份 md 文件落成该制品的新版本。
//
// 拒绝要说得清缺什么（宪法 II）：没选单元、选错单元、不是 md、空文件、
// 不是 UTF-8 文本、带了二进制控制字符，各自回各自的原文，而不是一句「上传失败」。
func (s *Server) uploadArtifact(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	t := domain.Artifact(strings.TrimSpace(r.URL.Query().Get("artifact")))
	if !uploadableArtifact(t) {
		return fmt.Errorf("%w：制品类型只能是 %s 之一", errBadRequest, uploadableList())
	}
	if err := c.requireSigned(); err != nil {
		return err
	}
	// 上传必须显式指定单元：回落默认单元等于「把文件传进了另一个单元的账本」（#43）。
	// 单元必须在注册表里：没登记的 id 回 404，而不是在账本里凭空开一条线。
	if err := requireExplicitUnit(r); err != nil {
		return err
	}
	unit, err := s.registeredUnit(r.Context(), c.PBC)
	if err != nil {
		return err
	}
	by := s.seat(c)
	audit := unitUploadRejection(unit, string(t))

	data, name, err := readMarkdownUpload(w, r)
	if err != nil {
		return s.rejectUpload(r, c.Role, audit, "multipart-single-file", nil, err)
	}
	text, note, err := artifactTextFromUpload(t, name, data)
	if err != nil {
		return s.rejectUpload(r, c.Role, audit, "markdown-format", data, err)
	}
	v, err := s.load(r, c.PBC)
	if err != nil {
		return err
	}
	latest := func(x domain.Artifact) string { return domain.Latest(v.Versions, x) }
	nv, err := domain.NextVersion(latest(t))
	if err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	ver := domain.Version{
		T: t, V: nv, At: nowStamp(), By: by,
		Source: domain.SourceManualUpload, DF: domain.DeriveRefs(t, latest), St: domain.StDraft,
		MD: text, Note: note, File: name,
	}
	if _, err := s.Log.Append(r.Context(), c.PBC, store.FactArtifactDrafted, by, ver); err != nil {
		return err
	}
	s.publish(c.PBC, "artifact.drafted", map[string]any{"artifact": string(t), "version": nv, "file": name})
	s.TriggerDefaultGitLabDocSync(c.PBC, by, fmt.Sprintf("同步上传 %s %s（%s）", artifactAction(t), nv, name))
	writeJSON(w, http.StatusCreated, map[string]any{
		"artifact": t, "version": nv, "proj": r.URL.Query().Get("proj"), "pbc": c.PBC,
		"by": by, "at": ver.At, "source": ver.Source, "file": name,
	})
	return nil
}

// seat 是写事实时落的 actor。
//
// 会话里只有角色（Subject 是另一个分支在做的 #15，本分支还没有主体名）：
// 上传人记角色，不编一个名字。
func (s *Server) seat(c reqCtx) string { return c.Role.String() }

func uploadableList() string {
	out := make([]string, 0, 3)
	for _, t := range []domain.Artifact{domain.PRD, domain.AD, domain.AT} {
		out = append(out, string(t))
	}
	return strings.Join(out, " / ")
}

// readMarkdownUpload 读 multipart 的 file 字段：只收一个文件，大小有上限。
func readMarkdownUpload(w http.ResponseWriter, r *http.Request) ([]byte, string, error) {
	r.Body = http.MaxBytesReader(w, r.Body, artifactFormLimit)
	form, err := r.MultipartReader()
	if err != nil {
		return nil, "", fmt.Errorf("%w：请通过 multipart 的 file 字段上传文件", errBadRequest)
	}
	file, err := form.NextRawPart()
	if err != nil {
		return nil, "", artifactUploadError(err)
	}
	name := path.Base(strings.ReplaceAll(file.FileName(), "\\", "/"))
	if file.FormName() != "file" || name == "." || name == ".." || name == "/" ||
		len(name) > 255 || !utf8.ValidString(name) || strings.ContainsFunc(name, unicode.IsControl) {
		return nil, "", fmt.Errorf("%w：需要一个带有效文件名的 file 字段", errBadRequest)
	}
	data, err := io.ReadAll(io.LimitReader(file, artifactUploadLimit+1))
	if len(data) > artifactUploadLimit {
		return nil, "", fmt.Errorf("%w：制品文件不能超过 1 MiB", errTooLarge)
	}
	if err != nil {
		return nil, "", artifactUploadError(err)
	}
	if _, err := form.NextRawPart(); err != io.EOF {
		return nil, "", artifactUploadError(err)
	}
	return data, name, nil
}

func artifactUploadError(err error) error {
	var limit *http.MaxBytesError
	if errors.As(err, &limit) {
		return fmt.Errorf("%w：制品文件不能超过 1 MiB", errTooLarge)
	}
	return fmt.Errorf("%w：上传表单必须包含且仅包含一个完整文件", errBadRequest)
}

// validateArtifactMarkdownText 校验纯文本 Markdown 正文（供上传与 MCP 导入共用）：
// 限制 1 MiB、非空、合法 UTF-8、剥离 UTF-8 BOM、统一 \r\n → \n、禁止除 \n/\t 外的控制字符。
func validateArtifactMarkdownText(t domain.Artifact, raw string) (string, error) {
	label := artifactAction(t)
	if len(raw) == 0 {
		return "", fmt.Errorf("%w：%s 不能为空", errBadRequest, label)
	}
	if len(raw) > artifactUploadLimit {
		return "", fmt.Errorf("%w：%s 正文不能超过 1 MiB", errTooLarge, label)
	}
	if !utf8.ValidString(raw) {
		return "", fmt.Errorf("%w：%s 不是 UTF-8 文本，需要可读的 markdown", errBadRequest, label)
	}
	text := strings.TrimPrefix(raw, utf8BOM)
	text = strings.ReplaceAll(text, "\r\n", "\n")
	if strings.TrimSpace(text) == "" {
		return "", fmt.Errorf("%w：%s 只有空白，没有可保存的内容", errBadRequest, label)
	}
	for _, r := range text {
		if r == '\n' || r == '\t' {
			continue
		}
		if unicode.IsControl(r) {
			return "", fmt.Errorf("%w：%s 含有二进制控制字符（U+%04X），不是可读的 markdown", errBadRequest, label, r)
		}
	}
	return text, nil
}

// sanitizeArtifactFileName 校验并清理可选来源文件名（防止路径穿越与控制字符）。
func sanitizeArtifactFileName(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	name := path.Base(strings.ReplaceAll(raw, "\\", "/"))
	if name == "." || name == ".." || name == "/" || len(name) > 255 || !utf8.ValidString(name) || strings.ContainsFunc(name, unicode.IsControl) {
		return "", fmt.Errorf("%w：来源文件名 %q 无效", errBadRequest, raw)
	}
	return name, nil
}

// artifactTextFromUpload 校验正文并给出落账备注。
//
// 只认扩展名与 mime 都对得上 text/markdown 的文件：.md 里塞一段 HTML 仍然能在编辑器里读，
// 但改了扩展名的图片、zip、docx 不该被当成「PRD 正文」存进版本线——那会让后续按版本
// 引用的环节读到一个解析不了的东西。BOM 剥掉，行尾统一成 \n：否则同一份内容在
// 不同系统上算出的正文不一致，「同一版本的正文」就说不清了。
func artifactTextFromUpload(t domain.Artifact, name string, data []byte) (string, string, error) {
	label := artifactAction(t)
	ext := strings.ToLower(path.Ext(name))
	if ext != ".md" && ext != ".markdown" {
		return "", "", fmt.Errorf("%w：%s 只接受 .md 文件", errBadRequest, label)
	}
	if len(data) == 0 {
		return "", "", fmt.Errorf("%w：%s 文件是空的", errBadRequest, label)
	}
	if !utf8.Valid(data) {
		return "", "", fmt.Errorf("%w：%s 不是 UTF-8 文本，需要可读的 markdown", errBadRequest, label)
	}
	text, err := validateArtifactMarkdownText(t, string(data))
	if err != nil {
		return "", "", err
	}
	// 扩展名与内容都要对得上 markdown：改了扩展名的图片、zip 在这一步被挡下，
	// 而不是变成一版「解析不了的 PRD」进版本线。
	if media := http.DetectContentType(data); media != "text/plain; charset=utf-8" {
		return "", "", fmt.Errorf("%w：%s 的内容类型是 %s，不是可读的 markdown", errBadRequest, label, media)
	}
	note := "手动上传 " + name
	if r := []rune(note); len(r) > artifactNoteLimit {
		note = string(r[:artifactNoteLimit])
	}
	return text, note, nil
}

// loadArtifactUnitView 取某个单元的注册信息与完整投影视图，并核对单元在注册表里。
//
// 与 /api/state 同一口径：注册表里没有的 id 是 404，在注册表里、日志还空的是 200 空版本线。
func (s *Server) loadArtifactUnitView(ctx context.Context, pbc string) (store.Unit, *store.View, error) {
	u, err := s.registeredUnit(ctx, pbc)
	if err != nil {
		return store.Unit{}, nil, err
	}
	facts, err := s.Log.Load(ctx, pbc)
	if err != nil {
		return store.Unit{}, nil, err
	}
	v, err := store.Project(pbc, facts)
	if err != nil {
		return store.Unit{}, nil, err
	}
	return u, v, nil
}

// artifactVersions 是版本列表：上传之后「点任意版本就能看到那一版」的读取口。
//
// 列表给元数据（版本、来源、上传人、时间、文件名、字数），正文按 ?v= 单独取：
// 版本列表是给人扫一眼的，不是把几万字正文一次性搬过去。
func (s *Server) artifactVersions(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	t := domain.Artifact(strings.TrimSpace(r.URL.Query().Get("artifact")))
	if !t.Valid() {
		return fmt.Errorf("%w：未知制品 %q", errBadRequest, t)
	}
	if err := requireExplicitUnit(r); err != nil {
		return err
	}
	u, view, err := s.loadArtifactUnitView(r.Context(), c.PBC)
	if err != nil {
		return err
	}
	vs := view.Versions[t]
	var projName string
	if t == domain.AD && u.Proj != "" {
		if pv, perr := s.loadProjects(r.Context()); perr == nil && pv != nil {
			for _, p := range pv.Projects {
				if p.ID == u.Proj {
					projName = p.Name
					break
				}
			}
		}
	}
	want := strings.TrimSpace(r.URL.Query().Get("v"))
	out := make([]map[string]any, 0, len(vs))
	for _, v := range vs {
		if want != "" && v.V != want {
			continue
		}
		md := v.MD
		if t == domain.AD && strings.TrimSpace(md) == "" && v.Structured != nil && !v.Structured.IsMacroSkeleton() {
			av := view.ADAuthorizations()
			auth := domain.ADAuthorizationFor(u.ID, v, vs, av.Grants, av.Revokes)
			grantID := ""
			if auth.Auth != nil {
				grantID = auth.Auth.GrantID
			}
			md = domain.EffectiveADMarkdown(v, domain.ADMarkdownMeta{
				ProjectID:   u.Proj,
				ProjectName: projName,
				UnitID:      u.ID,
				UnitName:    u.Name,
				Version:     v.V,
				StageScope:  v.Structured.StageScope,
				By:          v.By,
				At:          v.At,
				Confirmed:   v.Structured.Confirmed,
				ConfirmedBy: v.Structured.ConfirmedBy,
				ConfirmedAt: v.Structured.ConfirmedAt,
				Authorized:  auth.Authorized,
				GrantID:     grantID,
			})
		}
		row := map[string]any{
			"v": v.V, "at": v.At, "by": v.By, "source": v.Source, "st": v.St,
			"note": v.Note, "df": v.DF, "words": len([]rune(md)),
		}
		if v.File != "" {
			row["file"] = v.File
		}
		if v.External != nil {
			row["external"] = v.External
		}
		if want != "" {
			row["md"] = md
		}
		out = append(out, row)
	}
	if want != "" && len(out) == 0 {
		return fmt.Errorf("%w：%s 没有版本 %s", errNotFound, artifactAction(t), want)
	}
	writeJSONGzip(w, r, http.StatusOK, map[string]any{"pbc": c.PBC, "artifact": t, "versions": out})
	return nil
}
