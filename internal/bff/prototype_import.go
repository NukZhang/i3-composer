package bff

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"math"
	"mime"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

const (
	prototypeFileLimit = 20 << 20
	prototypeFormLimit = prototypeFileLimit + (64 << 10)
	prototypeMaxSide   = 8192
	prototypeMaxPixels = 16 << 20
	prototypeHTMLCSP   = "sandbox allow-same-origin; default-src 'none'; base-uri 'none'; script-src 'none'; " +
		"style-src 'unsafe-inline'; img-src data:; font-src data:; form-action 'none'; frame-ancestors 'self'"
	// 预览允许页面内联脚本和表单事件，嵌入文档使用独立源权限。
	prototypeNativeCSP = "sandbox allow-scripts allow-forms; default-src 'none'; base-uri 'none'; script-src 'unsafe-inline' data: blob:; " +
		"style-src 'unsafe-inline'; img-src data: blob:; font-src data: blob:; media-src data: blob:; form-action 'none'; frame-ancestors 'self'"
	// 原型原件按不可变 seq + digest 寻址，采用 private 缓存与 ETag 条件校验（304）提速二次回看。
	prototypeCacheControl = "private, max-age=300, must-revalidate"
)

var nativeAnnotationScriptDigest = func() string {
	sum := sha256.Sum256(nativeAnnotationScript)
	return hex.EncodeToString(sum[:4])
}()

var errUnitRegistrationChanged = errors.New("单元登记已变化，请刷新后重新上传")

func (s *Server) uploadPrototypeImport(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	return s.savePrototypeImport(w, r, c, false)
}

func (s *Server) uploadDeliveryPrototype(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	return s.savePrototypeImport(w, r, c, true)
}

func (s *Server) savePrototypeImport(w http.ResponseWriter, r *http.Request, c reqCtx, delivery bool) error {
	if err := c.requireSigned(); err != nil {
		return err
	}
	if err := requireExplicitUnit(r); err != nil {
		return err
	}
	unit, err := s.prototypeUploadRegistration(r, c.PBC)
	if err != nil {
		return err
	}
	audit := unitUploadRejection(unit, "prototype")
	data, name, err := readPrototypeUpload(w, r)
	if err != nil {
		return s.rejectUpload(r, c.Role, audit, "multipart-single-file", nil, err)
	}
	var meta store.PrototypeImport
	if delivery {
		switch {
		case isPrototypeZip(name, data):
			bundled, outName, missing, zerr := unpackAndInlinePrototypeZip(data, name)
			if zerr != nil {
				return s.rejectUpload(r, c.Role, audit, "delivery-zip", data, zerr)
			}
			data = bundled
			name = outName
			meta.MediaType = "text/html"
			if len(missing) > 0 {
				meta.MissingAssets = missing
				meta.RelativeAssetsWarning = formatRelativeAssetsWarning(missing)
			}
		case strings.EqualFold(path.Ext(name), ".html") && validPrototypeHTML(data):
			meta.MediaType = "text/html"
			if missing := detectMissingRelativeHTMLAssets(data); len(missing) > 0 {
				meta.MissingAssets = missing
				meta.RelativeAssetsWarning = formatRelativeAssetsWarning(missing)
			}
		default:
			rejection := fmt.Errorf("%w：交付原型仅支持有效的 UTF-8 .html 文件或含相对静态资源的 .zip 原型包", errBadRequest)
			return s.rejectUpload(r, c.Role, audit, "delivery-html", data, rejection)
		}
	} else {
		if isPrototypeZip(name, data) {
			bundled, outName, missing, zerr := unpackAndInlinePrototypeZip(data, name)
			if zerr != nil {
				return s.rejectUpload(r, c.Role, audit, "prototype-zip", data, zerr)
			}
			data = bundled
			name = outName
			meta = store.PrototypeImport{MediaType: "text/html"}
			if len(missing) > 0 {
				meta.MissingAssets = missing
				meta.RelativeAssetsWarning = formatRelativeAssetsWarning(missing)
			}
		} else {
			meta, err = validatePrototypeFile(r.Context(), data)
			if err != nil {
				return s.rejectUpload(r, c.Role, audit, "prototype-format", data, err)
			}
			if meta.MediaType == "text/html" {
				if missing := detectMissingRelativeHTMLAssets(data); len(missing) > 0 {
					meta.MissingAssets = missing
					meta.RelativeAssetsWarning = formatRelativeAssetsWarning(missing)
				}
			}
		}
	}
	meta.FileName = name
	var draftBase *store.View
	if delivery {
		// 先读原型版本，再复核登记。另一个实例追加的复登事实也会使这个快照失效。
		draftBase, err = s.load(r, c.PBC)
		if err != nil {
			return err
		}
	}
	if s.Pipe == nil || s.Pipe.Store == nil {
		return errors.New("原件制品仓库未配置")
	}

	// 作废后同 ID 可复用，写入前必须确认还在上传开始时的登记上。
	s.unitRegistryMu.Lock()
	defer s.unitRegistryMu.Unlock()
	current, err := s.registeredUnit(r.Context(), c.PBC)
	if errors.Is(err, errNotFound) {
		return errUnitRegistrationChanged
	}
	if err != nil {
		return err
	}
	if current.RegistrySeq != unit.RegistrySeq {
		return errUnitRegistrationChanged
	}
	if delivery && current.Kind != domain.KindPBC.String() {
		return fmt.Errorf("%w：请先选择 PBC，再上传交付原型", errBadRequest)
	}
	meta.Digest, meta.Size, err = s.Pipe.Store.Put(data)
	if err != nil {
		return fmt.Errorf("保存原型原件失败：%w", err)
	}
	// 有原件才落链。追加失败时保留按摘要存放的字节，避免误删其他导入引用的同一份原件。
	if delivery {
		meta.ProjectID = current.Proj
		active, checkErr := s.registeredUnit(r.Context(), c.PBC)
		if errors.Is(checkErr, errNotFound) || (checkErr == nil && active.RegistrySeq != unit.RegistrySeq) {
			return errUnitRegistrationChanged
		}
		if checkErr != nil {
			return checkErr
		}
		meta, err = s.appendDeliveryPrototype(r, c, draftBase, meta)
		if err == nil {
			writeJSON(w, http.StatusCreated, meta)
		}
		return err
	}
	fact, err := s.Log.Append(r.Context(), c.PBC, store.FactPrototypeImported, c.Role.String(), meta)
	if err != nil {
		return err
	}
	// Append 落链后的 Log.Notify 已向所有 SSE 订阅会话发送刷新提示。
	meta.Seq, meta.By, meta.At = fact.Seq, fact.Actor, fact.At
	writeJSON(w, http.StatusCreated, meta)
	return nil
}

func (s *Server) appendDeliveryPrototype(r *http.Request, c reqCtx, v *store.View, meta store.PrototypeImport) (store.PrototypeImport, error) {
	latest := func(t domain.Artifact) string { return domain.Latest(v.Versions, t) }
	version, err := domain.NextVersion(latest(domain.Proto))
	if err != nil {
		return meta, err
	}
	meta.DeliveryVersion = version
	draft := domain.Version{
		T: domain.Proto, V: version, By: c.Role.String(), At: nowStamp(),
		Source: domain.SourceManualUpload, St: domain.StDraft, Note: meta.FileName,
		DF: domain.DeriveRefs(domain.Proto, latest), PrototypeImportSeq: v.Seq + 1,
	}
	// 原件与草稿共用一条事实。历史回放不会看到一个尚无原件的版本。
	fact, err := s.Log.Append(r.Context(), c.PBC, store.FactArtifactDrafted, c.Role.String(),
		store.PrototypeDeliveryDraft{Version: draft, Original: &meta}, store.AppendCondition{AfterSeq: v.Seq})
	if err != nil {
		return meta, err
	}
	meta.Seq, meta.By, meta.At = fact.Seq, fact.Actor, fact.At
	return meta, nil
}

func (s *Server) prototypeUploadRegistration(r *http.Request, pbc string) (store.Unit, error) {
	var expected int
	if values, present := r.URL.Query()["createdSeq"]; present {
		var err error
		expected, err = strconv.Atoi(values[0])
		if len(values) != 1 || err != nil || expected < 1 {
			return store.Unit{}, fmt.Errorf("%w：createdSeq 必须是正整数登记序号", errBadRequest)
		}
	}

	// 只在读取登记时持锁，慢上传和格式校验不能阻塞单元作废或复登。
	s.unitRegistryMu.Lock()
	defer s.unitRegistryMu.Unlock()
	unit, err := s.registeredUnit(r.Context(), pbc)
	if err != nil {
		return store.Unit{}, err
	}
	if expected > 0 && unit.RegistrySeq != expected {
		return store.Unit{}, errUnitRegistrationChanged
	}
	return unit, nil
}

func requireExplicitUnit(r *http.Request) error {
	ids := r.URL.Query()["pbc"]
	if len(ids) != 1 || strings.TrimSpace(ids[0]) == "" {
		return fmt.Errorf("%w：请先创建或选择交付单元（需要 ?pbc=<单元 id>）", errBadRequest)
	}
	return nil
}

func readPrototypeUpload(w http.ResponseWriter, r *http.Request) ([]byte, string, error) {
	r.Body = http.MaxBytesReader(w, r.Body, prototypeFormLimit)
	form, err := r.MultipartReader()
	if err != nil {
		return nil, "", fmt.Errorf("%w：请通过 multipart 的 file 字段上传原型", errBadRequest)
	}
	file, err := form.NextRawPart()
	if err != nil {
		return nil, "", prototypeUploadError(err)
	}
	name := path.Base(strings.ReplaceAll(file.FileName(), "\\", "/"))
	if file.FormName() != "file" || name == "." || name == ".." || name == "/" ||
		len(name) > 255 || !utf8.ValidString(name) || strings.ContainsFunc(name, unicode.IsControl) {
		return nil, "", fmt.Errorf("%w：需要一个带有效文件名的 file 字段", errBadRequest)
	}
	data, err := io.ReadAll(io.LimitReader(file, prototypeFileLimit+1))
	if len(data) > prototypeFileLimit {
		return nil, "", fmt.Errorf("%w：原型文件不能超过 20 MiB", errTooLarge)
	}
	if err != nil {
		return nil, "", prototypeUploadError(err)
	}
	// 读到结束分隔符才确认收到了完整的表单。
	if _, err := form.NextRawPart(); err != io.EOF {
		return nil, "", prototypeUploadError(err)
	}
	return data, name, nil
}

func prototypeUploadError(err error) error {
	var limit *http.MaxBytesError
	if errors.As(err, &limit) {
		return fmt.Errorf("%w：原型文件不能超过 20 MiB", errTooLarge)
	}
	return fmt.Errorf("%w：上传表单必须包含且仅包含一个完整文件", errBadRequest)
}

func validatePrototypeFile(ctx context.Context, data []byte) (store.PrototypeImport, error) {
	switch mediaType := http.DetectContentType(data); mediaType {
	case "image/png":
		return validatePrototypeImage(data, mediaType, png.DecodeConfig, png.Decode)
	case "image/jpeg":
		return validatePrototypeImage(data, mediaType, jpeg.DecodeConfig, jpeg.Decode)
	case "application/pdf":
		if err := validatePrototypePDF(ctx, data); err != nil {
			return store.PrototypeImport{}, err
		}
		return store.PrototypeImport{MediaType: mediaType}, nil
	}
	if validPrototypeHTML(data) {
		return store.PrototypeImport{MediaType: "text/html"}, nil
	}
	return store.PrototypeImport{}, fmt.Errorf("%w：原型文件格式不受支持，仅支持 PNG、JPEG、PDF 和 UTF-8 HTML", errBadRequest)
}

func validatePrototypeImage(data []byte, mediaType string, config func(io.Reader) (image.Config, error), decode func(io.Reader) (image.Image, error)) (store.PrototypeImport, error) {
	dims, err := config(bytes.NewReader(data))
	if err != nil {
		return store.PrototypeImport{}, fmt.Errorf("%w：图片头无效", errBadRequest)
	}
	// 先按轴和像素总量限额，再完整解码，避免小文件声明超大画布。
	if dims.Width <= 0 || dims.Height <= 0 || dims.Width > prototypeMaxSide ||
		dims.Height > prototypeMaxSide || dims.Width*dims.Height > prototypeMaxPixels {
		return store.PrototypeImport{}, fmt.Errorf("%w：图片最多 8192 像素一边、16777216 像素总量", errBadRequest)
	}
	img, err := decode(bytes.NewReader(data))
	if err != nil || img.Bounds().Dx() != dims.Width || img.Bounds().Dy() != dims.Height {
		return store.PrototypeImport{}, fmt.Errorf("%w：图片内容不完整或尺寸不一致", errBadRequest)
	}
	return store.PrototypeImport{MediaType: mediaType, Width: dims.Width, Height: dims.Height}, nil
}

var prototypePDFTrailer = regexp.MustCompile(`(?:^|[\r\n])startxref[ \t]*[\r\n]+[ \t]*([0-9]+)[ \t]*[\r\n]+%%EOF$`)

func validatePrototypePDF(ctx context.Context, data []byte) error {
	if len(data) < len("%PDF-1.0\n%%EOF") || !bytes.HasPrefix(data, []byte("%PDF-")) ||
		(data[5] != '1' && data[5] != '2') || data[6] != '.' || data[7] < '0' || data[7] > '9' ||
		(data[8] != '\n' && data[8] != '\r') {
		return fmt.Errorf("%w：PDF 文件头无效", errBadRequest)
	}
	end := bytes.TrimRight(data, "\x00\t\n\f\r ")
	match := prototypePDFTrailer.FindSubmatch(end[max(0, len(end)-1024):])
	if match == nil {
		return fmt.Errorf("%w：PDF 缺少有效的 startxref 或结束标记", errBadRequest)
	}
	offset, err := strconv.Atoi(string(match[1]))
	if err != nil || offset < 9 || offset >= len(end) {
		return fmt.Errorf("%w：PDF 交叉引用偏移无效", errBadRequest)
	}

	// 只解析结构和首页内容流，限制对象、解压和遍历开销；实际绘制留给浏览器。
	conf := model.NewStatelessConfiguration()
	conf.Offline = true
	conf.Limits = model.ResourceLimits{
		MaxInputBytes:        prototypeFileLimit,
		MaxObjectBytes:       2 << 20,
		MaxStreamBytes:       prototypeFileLimit,
		MaxDecodeBytes:       16 << 20,
		MaxObjectCount:       100_000,
		MaxObjectStreamCount: 10_000,
		MaxObjectStreamFirst: 1 << 20,
		MaxXRefEntries:       100_000,
		MaxRecursionDepth:    64,
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	doc, err := api.ReadContext(ctx, bytes.NewReader(data), conf)
	switch {
	case errors.Is(err, pdfcpu.ErrWrongPassword), errors.Is(err, pdfcpu.ErrUnsupportedEncryptionFeature),
		errors.Is(err, pdfcpu.ErrPermissionDenied), err == nil && doc.Encrypt != nil:
		return fmt.Errorf("%w：请上传未加密的 PDF", errBadRequest)
	case err != nil:
		return fmt.Errorf("%w：PDF 交叉引用或文档结构无效，或超出解析限制", errBadRequest)
	}
	if err := doc.EnsurePageCount(); err != nil {
		return fmt.Errorf("%w：PDF 缺少有效的页面树", errBadRequest)
	}
	page, _, attrs, err := doc.PageDict(ctx, 1, false)
	if err != nil || attrs.MediaBox == nil ||
		!(attrs.MediaBox.Width() > 0 && attrs.MediaBox.Width() < math.Inf(1)) ||
		!(attrs.MediaBox.Height() > 0 && attrs.MediaBox.Height() < math.Inf(1)) {
		return fmt.Errorf("%w：PDF 缺少尺寸有效的首页", errBadRequest)
	}
	// 读取结构时兼容常见的 PDF 变体，解码首页时要求损坏的内容流明确报错。
	doc.XRefTable.ValidationMode = model.ValidationStrict
	if _, err := doc.PageContent(page, 1); err != nil && !errors.Is(err, model.ErrNoContent) {
		return fmt.Errorf("%w：PDF 首页内容流损坏或超出解析限制", errBadRequest)
	}
	return nil
}

func validPrototypeHTML(data []byte) bool {
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return false
	}
	z := html.NewTokenizer(bytes.NewReader(data))
	for {
		switch z.Next() {
		case html.ErrorToken:
			return false
		case html.DoctypeToken:
			name := strings.TrimSpace(z.Token().Data)
			if i := strings.IndexAny(name, " \t\n\f\r"); i >= 0 {
				name = name[:i]
			}
			if strings.EqualFold(name, "html") {
				return true
			}
		case html.StartTagToken, html.SelfClosingTagToken:
			tag, _ := z.TagName()
			switch atom.Lookup(tag) {
			case atom.Svg, atom.Math:
				// 内嵌图形可随 HTML 预览，独立的 XML 图形不属于导入格式。
				return false
			case 0:
			default:
				return true
			}
		}
	}
}

func (s *Server) scopedPrototypeImport(r *http.Request, pbc string, seq int) (store.PrototypeImport, error) {
	if err := requireExplicitUnit(r); err != nil {
		return store.PrototypeImport{}, err
	}
	unit, err := s.registeredUnit(r.Context(), pbc)
	if err != nil {
		return store.PrototypeImport{}, err
	}
	v, err := s.load(r, pbc)
	if err != nil {
		return store.PrototypeImport{}, err
	}
	for _, meta := range v.ProtoImports {
		if meta.Seq == seq && (meta.ProjectID == "" || meta.ProjectID == unit.Proj) {
			return meta, nil
		}
	}
	return store.PrototypeImport{}, fmt.Errorf("%w：此单元没有序号 %d 的原型导入", errNotFound, seq)
}

func (s *Server) prototypeImportForRequest(r *http.Request, c reqCtx) (store.PrototypeImport, error) {
	if err := c.require(ActView); err != nil {
		return store.PrototypeImport{}, err
	}
	rawSeq := r.PathValue("seq")
	seq, err := strconv.Atoi(rawSeq)
	if err != nil || seq <= 0 || strconv.Itoa(seq) != rawSeq {
		return store.PrototypeImport{}, fmt.Errorf("%w：需要正整数导入序号", errBadRequest)
	}
	return s.scopedPrototypeImport(r, c.PBC, seq)
}

func (s *Server) readPrototypeImport(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	return s.servePrototypeImport(w, r, c, false)
}

func (s *Server) readNativePrototypeImport(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	return s.servePrototypeImport(w, r, c, true)
}

func (s *Server) servePrototypeImport(w http.ResponseWriter, r *http.Request, c reqCtx, nativeHTML bool) error {
	meta, err := s.prototypeImportForRequest(r, c)
	if err != nil {
		return err
	}
	if nativeHTML && meta.MediaType != "text/html" {
		return fmt.Errorf("%w：交互预览只支持 HTML 文件", errBadRequest)
	}
	if s.Pipe == nil || s.Pipe.Store == nil {
		return errors.New("原件制品仓库未配置")
	}
	data, err := s.Pipe.Store.Get(meta.Digest)
	if err != nil {
		return fmt.Errorf("读取原型原件失败：%w", err)
	}
	if int64(len(data)) != meta.Size {
		return errors.New("原型原件与账本字节数不符")
	}

	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", prototypeCacheControl)
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	mediaType, disposition := meta.MediaType, "attachment"
	injectedNative := false
	switch mediaType {
	case "image/png", "image/jpeg":
		disposition = "inline"
	case "text/html":
		mediaType += "; charset=utf-8"
		policy := prototypeHTMLCSP
		if nativeHTML {
			policy = prototypeNativeCSP
		}
		h.Set("Content-Security-Policy", policy)
		h.Set("X-Frame-Options", "SAMEORIGIN")
		h.Set("X-DNS-Prefetch-Control", "off")
		h.Set("Referrer-Policy", "no-referrer")
		h.Add("Vary", "Sec-Fetch-Dest, Sec-Fetch-Mode, Sec-Fetch-Site")
		h.Add("Vary", "Accept-Encoding")
		dest := r.Header.Get("Sec-Fetch-Dest")
		mode := r.Header.Get("Sec-Fetch-Mode")
		site := r.Header.Get("Sec-Fetch-Site")
		// 内网 HTTP 可能没有 Fetch Metadata；响应头沙箱在内联路径上继续生效。
		if (dest == "" && mode == "" && site == "") ||
			(dest == "iframe" && mode == "navigate" && site == "same-origin") {
			disposition = "inline"
			if nativeHTML {
				data = nativeHTMLWithAnnotations(data)
				injectedNative = true
			}
		}
	case "application/pdf":
		// 在线评审由 PDF.js 读取字节，直接导航保留原件下载。
	default:
		return errors.New("账本中的原型媒体类型不受支持")
	}

	etag := prototypeETag(meta.Digest, disposition, injectedNative)
	if etag != "" {
		h.Set("ETag", etag)
		if prototypeETagMatches(r.Header.Get("If-None-Match"), etag) {
			w.WriteHeader(http.StatusNotModified)
			return nil
		}
	}

	h.Set("Content-Type", mediaType)
	h.Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": meta.FileName}))

	// 对 HTML/文本响应按 Accept-Encoding 启用 gzip 压缩（Range 请求保留原字节切片路径），显著降低公网传输体积。
	if strings.HasPrefix(meta.MediaType, "text/") && r.Header.Get("Range") == "" && acceptsGzipEncoding(r.Header.Get("Accept-Encoding")) {
		var gzBuf bytes.Buffer
		gz, gerr := gzip.NewWriterLevel(&gzBuf, gzip.BestSpeed)
		if gerr == nil {
			if _, werr := gz.Write(data); werr == nil && gz.Close() == nil {
				h.Set("Content-Encoding", "gzip")
				h.Set("Content-Length", strconv.Itoa(gzBuf.Len()))
				w.WriteHeader(http.StatusOK)
				if r.Method != http.MethodHead {
					_, _ = w.Write(gzBuf.Bytes())
				}
				return nil
			}
		}
	}

	http.ServeContent(w, r, meta.FileName, time.Time{}, bytes.NewReader(data))
	return nil
}

func prototypeETag(digest, disposition string, injectedNative bool) string {
	clean := strings.TrimPrefix(strings.TrimSpace(digest), "sha256:")
	if clean == "" {
		return ""
	}
	if len(clean) > 24 {
		clean = clean[:24]
	}
	mode := "raw-" + disposition
	if injectedNative {
		mode = "native-" + disposition + "-" + nativeAnnotationScriptDigest
	}
	return fmt.Sprintf(`"proto-%s-%s"`, clean, mode)
}

func prototypeETagMatches(headerVal, etag string) bool {
	headerVal = strings.TrimSpace(headerVal)
	if headerVal == "" || etag == "" {
		return false
	}
	if headerVal == "*" {
		return true
	}
	normTarget := strings.TrimPrefix(etag, "W/")
	for _, part := range strings.Split(headerVal, ",") {
		cand := strings.TrimSpace(part)
		if cand == "" {
			continue
		}
		if cand == etag || strings.TrimPrefix(cand, "W/") == normTarget {
			return true
		}
	}
	return false
}

func acceptsGzipEncoding(headerVal string) bool {
	for _, part := range strings.Split(strings.ToLower(headerVal), ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		enc, params, _ := strings.Cut(part, ";")
		if strings.TrimSpace(enc) != "gzip" {
			continue
		}
		if strings.Contains(strings.ReplaceAll(params, " ", ""), "q=0") &&
			!strings.Contains(strings.ReplaceAll(params, " ", ""), "q=0.") {
			return false
		}
		return true
	}
	return false
}

func decodePrototypeLine(raw json.RawMessage) (*store.AnnoLine, error) {
	var p struct{ X1, Y1, X2, Y2 *float64 }
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, fmt.Errorf("%w：批注需要画线坐标 x1、y1、x2、y2", errBadRequest)
	}
	for _, coordinate := range []*float64{p.X1, p.Y1, p.X2, p.Y2} {
		if coordinate == nil || *coordinate < 0 || *coordinate > 1 {
			return nil, fmt.Errorf("%w：画线的四个坐标都必须介于 0 和 1 之间", errBadRequest)
		}
		// 状态存储会重编码 JSON 数值，落链前留六位小数，并用整数中间值统一 -0 和 0。
		const precision = 1_000_000
		*coordinate = float64(int(math.Round(*coordinate*precision))) / precision
	}
	if *p.X1 == *p.X2 && *p.Y1 == *p.Y2 {
		return nil, fmt.Errorf("%w：画线的两个端点不能重合", errBadRequest)
	}
	return &store.AnnoLine{X1: *p.X1, Y1: *p.Y1, X2: *p.X2, Y2: *p.Y2}, nil
}
