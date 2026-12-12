package bff

import (
	"errors"
	"fmt"
	"net/http"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/zhangkun/i3-composer/internal/agentexec"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 对话附件（Gitee #IL2D3O）。
//
// 会话附件和制品上传是两种东西：制品上传只收 .md 且必须落在登记单元上；会话附件是
// 「随一句话带进来的输入」，允许 .md/.txt/.json 三类纯文本，不需要单元，也不需要版本线。
// 但它们共享同一条硬边界：只认文本，二进制、HTML 与图片一律不进会话账本。
//
// 存储形态与消息正文一致：每份附件正文单独 PutVerified 到私有转录目录，账本只记
// name/kind/digest/bytes 的引用，投影时按 digest 与字节数回读并复核。

const (
	// 单条 512 KiB：附件是文本，不是制品；超过这个量级的输入不该走对话。
	sessionAttachmentLimit = 512 << 10
	// 单条消息附件合计 2 MiB：四份 512 KiB 的正文，已经接近上下文预算的一半。
	sessionAttachmentsTotalLimit = 2 << 20
	// 单条消息最多 8 份：附件列表本身要能在输入框上方一排 chip 里放得下。
	sessionAttachmentCountLimit = 8
	// 附件正文也要吃进 maxSessionContext；超出的部分按这个预算先裁掉并写明原文字节数。
	sessionAttachmentTruncatedNote = "\n…（已截断，原文 %d 字节）"
)

// sessionAttachmentKind 把 mime 与扩展名归一到账本里的三档 Kind。
// 只接受 text/markdown、text/plain、application/json 三类，扩展名也必须对得上：
// 一份改了扩展名的图片既骗不过 http.DetectContentType，也骗不过这里的组合判定。
func sessionAttachmentKind(name, mime string) (string, error) {
	ext := strings.ToLower(path.Ext(name))
	switch {
	case mime == "text/markdown" && (ext == ".md" || ext == ".markdown"):
		return "markdown", nil
	case mime == "text/plain" && ext == ".txt":
		return "text", nil
	case mime == "application/json" && ext == ".json":
		return "json", nil
	}
	return "", fmt.Errorf("%w：只能上传 .md/.markdown/.txt/.json 纯文本（收到 %s）", errBadRequest, mime)
}

// validateSessionAttachmentName 校验文件名：basename 后仍须是合法 UTF-8、无控制字符、
// 不为目录占位名、长度不超 255。
func validateSessionAttachmentName(name string) error {
	if name == "" || name != strings.TrimSpace(name) || name == "." || name == ".." ||
		len(name) > 255 || !utf8.ValidString(name) || strings.ContainsFunc(name, unicode.IsControl) {
		return fmt.Errorf("%w：附件文件名不合法", errBadRequest)
	}
	return nil
}

// sessionAttachmentText 校验正文并归一化，判定顺序与 artifactTextFromUpload 一致：
// 非空 → UTF-8 → 控制字符 → 内容类型。返回归一化后的正文（去掉 BOM、\r\n 统一为 \n）。
func sessionAttachmentText(name, body string) (string, error) {
	if body == "" {
		return "", fmt.Errorf("%w：文件是空的", errBadRequest)
	}
	if !utf8.ValidString(body) {
		return "", fmt.Errorf("%w：不是 UTF-8 文本", errBadRequest)
	}
	text := strings.TrimPrefix(body, utf8BOM)
	text = strings.ReplaceAll(text, "\r\n", "\n")
	if strings.TrimSpace(text) == "" {
		return "", fmt.Errorf("%w：只有空白，没有可用的内容", errBadRequest)
	}
	for _, r := range text {
		if r == '\n' || r == '\t' {
			continue
		}
		if unicode.IsControl(r) {
			return "", fmt.Errorf("%w：含有二进制控制字符（U+%04X），不是可读文本", errBadRequest, r)
		}
	}
	// 内容嗅探挡下改了扩展名的图片、zip 等：判定只看开头字节，和制品上传同一判据。
	media := http.DetectContentType([]byte(text))
	if media != "text/plain; charset=utf-8" {
		return "", fmt.Errorf("%w：内容类型是 %s，不是可读文本", errBadRequest, media)
	}
	return text, nil
}

// validateSessionAttachments 逐条校验并给出归一化结果。
// 错误要具体到「哪一条、为什么」（宪法 II）：每条原因都带序号与文件名。
// 具体原因写在错误里，同时用 errTooLarge 表示「体积超限」、errBadRequest 表示「类型/内容不符」，
// 由 wrap 统一映射成 413 与 400 —— 模型收到的拒绝理由仍是可核对的那一句。
func validateSessionAttachments(inputs []sessionAttachmentInput) ([]domain.SessionAttachment, error) {
	if len(inputs) == 0 {
		return nil, nil
	}
	if len(inputs) > sessionAttachmentCountLimit {
		return nil, fmt.Errorf("%w：单条消息最多 %d 份附件（收到 %d 份）：%w", errTooLarge, sessionAttachmentCountLimit, len(inputs), errAttachmentDetail)
	}
	out := make([]domain.SessionAttachment, 0, len(inputs))
	total := 0
	for i, in := range inputs {
		name := shortestBaseName(in.Name)
		// 文件名不合法时只报序号：连名字本身都不可信，不把它回显给页面。
		if err := validateSessionAttachmentName(name); err != nil {
			return nil, fmt.Errorf("%w（第 %d 份附件）：%w", err, i+1, errAttachmentDetail)
		}
		label := fmt.Sprintf("（第 %d 份附件：%s）", i+1, name)
		kind, err := sessionAttachmentKind(name, strings.TrimSpace(in.Mime))
		if err != nil {
			return nil, fmt.Errorf("%w%s：%w", err, label, errAttachmentDetail)
		}
		if len(in.Text) > sessionAttachmentLimit {
			return nil, fmt.Errorf("%w%s 超过单份 512 KiB 上限（实际 %d 字节）：%w", errTooLarge, label, len(in.Text), errAttachmentDetail)
		}
		text, err := sessionAttachmentText(name, in.Text)
		if err != nil {
			return nil, fmt.Errorf("%w%s：%w", err, label, errAttachmentDetail)
		}
		total += len(text)
		if total > sessionAttachmentsTotalLimit {
			return nil, fmt.Errorf("%w：单条消息附件合计超过 2 MiB（到第 %d 份已为 %d 字节）：%w", errTooLarge, i+1, total, errAttachmentDetail)
		}
		out = append(out, domain.SessionAttachment{Name: name, Kind: kind, Text: text})
	}
	return out, nil
}

// shortestBaseName 取 basename，并把反斜杠视作分隔符（Windows 路径也会从浏览器带进来）。
func shortestBaseName(name string) string {
	return path.Base(strings.ReplaceAll(name, "\\", "/"))
}

// sessionAttachmentRefs 把已落盘的附件正文引用化，写进消息事实。
func sessionAttachmentRefs(list []domain.SessionAttachment) []store.SessionAttachmentRef {
	if len(list) == 0 {
		return nil
	}
	out := make([]store.SessionAttachmentRef, 0, len(list))
	for _, att := range list {
		out = append(out, store.SessionAttachmentRef{Name: att.Name, Kind: att.Kind, Digest: att.Digest, Bytes: att.Bytes})
	}
	return out
}

// storeSessionAttachments 逐份写私有转录目录，回填 digest 与字节数。
// 写入失败时整条消息不入账：宁可让用户重试，也不落一条引用读不回来的消息。
func (s *Server) storeSessionAttachments(list []domain.SessionAttachment) ([]domain.SessionAttachment, error) {
	if len(list) == 0 {
		return nil, nil
	}
	for i := range list {
		digest, size, err := s.agentSessions.transcripts.PutVerified([]byte(list[i].Text))
		if err != nil {
			return nil, err
		}
		list[i].Digest = digest
		list[i].Bytes = size
	}
	return list, nil
}

// loadSessionAttachments 按账本里的引用回读正文，并核对 digest 与字节数。
// 消息正文读不回来就整条消息不可核对（errSessionEvidence）；附件也一样：
// 附件缺失会让模型收到的输入与账本记录不一致，不能降级成空附件继续答。
func (s *Server) loadSessionAttachments(refs []store.SessionAttachmentRef, requestBudget int) ([]domain.SessionAttachment, error) {
	if len(refs) == 0 {
		return nil, nil
	}
	out := make([]domain.SessionAttachment, 0, len(refs))
	for _, ref := range refs {
		if ref.Bytes < 1 || ref.Bytes > sessionAttachmentLimit {
			return nil, errSessionEvidence
		}
		body, err := s.agentSessions.transcripts.GetSized(ref.Digest, ref.Bytes)
		if err != nil || int64(len(body)) != ref.Bytes {
			return nil, errSessionEvidence
		}
		out = append(out, domain.SessionAttachment{Name: ref.Name, Kind: ref.Kind, Digest: ref.Digest, Bytes: ref.Bytes, Text: string(body)})
	}
	return fitSessionAttachments(out, requestBudget)
}

// fitSessionAttachments 把附件正文裁进剩余上下文预算。
// 预算不够时按先后顺序保留靠前的附件、对最后一份注明截断；连截断后的最小骨架都放不下时
// 返回 errTooLarge，由调用方回 413 —— 绝不静默丢整段历史换附件。
func fitSessionAttachments(list []domain.SessionAttachment, budget int) ([]domain.SessionAttachment, error) {
	if len(list) == 0 {
		return nil, nil
	}
	var out []domain.SessionAttachment
	left := budget
	for _, att := range list {
		envelope := len(agentexec.ComposeUserInput("", []domain.SessionAttachment{att})) - len(att.Text)
		if envelope >= left {
			return nil, errTooLarge
		}
		room := left - envelope
		if len(att.Text) <= room {
			out = append(out, att)
			left -= envelope + len(att.Text)
			continue
		}
		note := fmt.Sprintf(sessionAttachmentTruncatedNote, len(att.Text))
		// 保留完整 rune 边界；按字节切会在多字节字符中间断开，模型读到乱码。
		cut := room - len(note)
		if cut <= 0 {
			return nil, errTooLarge
		}
		for cut > 0 && !utf8.RuneStart(att.Text[cut]) {
			cut--
		}
		att.Text = att.Text[:cut] + note
		out = append(out, att)
		left = 0
	}
	return out, nil
}

// sessionAttachmentResponseData 是事件行里附件元数据的展示形态：文件名与大小。
// 正文不随事件下发，避免把附件正文搬进页面时间线；需要正文时走专用读取接口。
// sessionAttachmentRow 是事件行里附件元数据的展示形态：文件名、大小与回读用的 digest。
// digest 是内容哈希（不透明），不是正文；下发它是为了让页面「查看」能按账本里的引用
// 回读正文，时间线本身仍不搬正文。
type sessionAttachmentRow struct {
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	Size   int64  `json:"bytes"`
	Label  string `json:"size"`
	Digest string `json:"digest"`
}

func sessionAttachmentRows(refs []store.SessionAttachmentRef) []sessionAttachmentRow {
	if len(refs) == 0 {
		return nil
	}
	out := make([]sessionAttachmentRow, 0, len(refs))
	for _, ref := range refs {
		out = append(out, sessionAttachmentRow{Name: ref.Name, Kind: ref.Kind, Size: ref.Bytes,
			Label: humanBytes(ref.Bytes), Digest: ref.Digest})
	}
	return out
}

// errAttachmentDetail 标记「这条错误带着可展示的附件拒绝原因」，避免把内部哨兵文案抛给页面。
var errAttachmentDetail = errors.New("附件被拒绝")

// attachmentRejectionDetail 取出包装在哨兵错误外面的具体原因（哪一条附件、为什么）。
func attachmentRejectionDetail(err error) (string, bool) {
	if !errors.Is(err, errAttachmentDetail) {
		return "", false
	}
	for _, sentinel := range []error{errTooLarge, errBadRequest} {
		if errors.Is(err, sentinel) {
			detail := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(err.Error(), sentinel.Error()), errAttachmentDetail.Error()))
			detail = strings.TrimSpace(strings.TrimPrefix(detail, "："))
			detail = strings.TrimSpace(strings.TrimSuffix(detail, "："))
			if detail != "" {
				return detail, true
			}
		}
	}
	return "", false
}

// humanBytes 是给页面看的附件大小：与输入框 chip 上的文案同一口径（前端另有实现，格式保持一致）。
func humanBytes(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KiB", float64(n)/1024)
	}
	return fmt.Sprintf("%.1f MiB", float64(n)/(1024*1024))
}

// sessionRequestModel 校验并解析本轮请求的模型名：空值或默认模型都返回空串（由执行器沿用默认），
// 非空且不在白名单时回 422 MODEL_NOT_ALLOWED。任何事实落账之前调用（Gitee #IL2D3K）。
func (s *Server) sessionRequestModel(model string) (string, error) {
	name := strings.TrimSpace(model)
	if name == "" || name == s.DefaultModelName() {
		return "", nil
	}
	if !s.ModelCatalogAllows(name) {
		return "", fmt.Errorf("%w：%s", errModelNotAllowed, name)
	}
	return name, nil
}

// attachmentReadResponse 私有转录的附件回读入参只接受 digest+bytes，不接受文件名或路径。
func (s *Server) sessionAttachmentContent(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	view, err := s.readableAgentSession(w, r, c)
	if err != nil {
		return err
	}
	digest := r.URL.Query().Get("digest")
	id := r.PathValue("attachment")
	if digest == "" || id == "" {
		return errBadRequest
	}
	for _, message := range view.Messages {
		for _, ref := range message.Attachments {
			if ref.Digest != digest || ref.Name != id {
				continue
			}
			body, err := s.agentSessions.transcripts.GetSized(ref.Digest, ref.Bytes)
			if err != nil || int64(len(body)) != ref.Bytes {
				sessionEvidenceUnavailable(w)
				return nil
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"name": ref.Name, "kind": ref.Kind, "digest": ref.Digest, "bytes": ref.Bytes, "text": string(body),
			})
			return nil
		}
	}
	return errNotFound
}
