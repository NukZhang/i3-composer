package bff

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/store"
)

func buildTestZip(t *testing.T, entries map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestPrototypeZipUnpackAndAutoInlineAssets(t *testing.T) {
	s, blobs, handler, _ := prototypeReviewFixture(t)
	_ = s
	pngData := prototypeReviewImage(t, func(w *bytes.Buffer, img image.Image) error { return png.Encode(w, img) })
	zipBytes := buildTestZip(t, map[string][]byte{
		"demo/index.html": []byte(`<!doctype html><html><head>
			<link rel="stylesheet" href="assets/proto.css">
		</head><body>
			<h1>园区原型</h1>
			<img src="assets/logo.png" alt="logo">
			<script src="assets/proto.js"></script>
		</body></html>`),
		"demo/assets/proto.css": []byte(`body { background: #123456; background-image: url("logo.png"); }`),
		"demo/assets/proto.js":  []byte(`window.__PROTO_READY__ = true; console.log("</script>");`),
		"demo/assets/logo.png":  pngData,
		"__MACOSX/._index.html": []byte("junk"),
	})

	// 1) 评审导入 .zip 原型包
	resp := uploadPrototypeFixture(t, handler, "?pbc=fee", "park-proto.zip", zipBytes, RolePA)
	reviewStatus(t, resp, http.StatusCreated)
	var meta store.PrototypeImport
	if err := json.Unmarshal(resp.Body.Bytes(), &meta); err != nil {
		t.Fatal(err)
	}
	if meta.MediaType != "text/html" || meta.FileName != "park-proto.html" {
		t.Fatalf("ZIP 应转为 text/html 与 .html 文件名，实得 %+v", meta)
	}
	if len(meta.MissingAssets) != 0 || meta.RelativeAssetsWarning != "" {
		t.Fatalf("同包齐全资源不应报缺失告警：%+v", meta)
	}
	inlined, err := blobs.Get(meta.Digest)
	if err != nil {
		t.Fatal(err)
	}
	htmlStr := string(inlined)
	for _, want := range []string{
		"background: #123456",
		"data:image/png;base64,",
		"window.__PROTO_READY__ = true",
		`<\/script>`,
		`data-inlined-from="assets/proto.css"`,
		`data-inlined-from="assets/proto.js"`,
	} {
		if !strings.Contains(htmlStr, want) {
			t.Fatalf("内联后 HTML 应包含 %q，实得：\n%s", want, htmlStr)
		}
	}
	if strings.Contains(htmlStr, `href="assets/proto.css"`) || strings.Contains(htmlStr, `src="assets/proto.js"`) || strings.Contains(htmlStr, `src="assets/logo.png"`) {
		t.Fatalf("内联后不应残留相对外部引用：\n%s", htmlStr)
	}

	// 2) 交付原型上传同样支持 .zip 包
	seedCommit(t, s.Log, "fee")
	body, ct := prototypeMultipart(t, "delivery-pack.zip", zipBytes)
	dResp := prototypeReviewRequest(handler, http.MethodPost, "/api/prototype-deliveries?pbc=fee", body, ct, RolePA, nil)
	reviewStatus(t, dResp, http.StatusCreated)
	var dMeta store.PrototypeImport
	if err := json.Unmarshal(dResp.Body.Bytes(), &dMeta); err != nil {
		t.Fatal(err)
	}
	if dMeta.DeliveryVersion == "" || dMeta.MediaType != "text/html" || dMeta.FileName != "delivery-pack.html" {
		t.Fatalf("交付 .zip 上传回执异常：%+v", dMeta)
	}
}

func TestPrototypeZipRejectsZipSlipAndLimits(t *testing.T) {
	s, blobs, handler, _ := prototypeReviewFixture(t)

	// 1) Zip Slip 路径穿越必须拦截
	for _, badPath := range []string{"../evil.html", "a/../../etc/passwd", "/abs/index.html", `a\..\evil.html`} {
		zipBytes := buildTestZip(t, map[string][]byte{
			badPath: []byte("<!doctype html><h1>bad</h1>"),
		})
		resp := uploadPrototypeFixture(t, handler, "?pbc=fee", "slip.zip", zipBytes, RolePA)
		reviewStatus(t, resp, http.StatusBadRequest)
		if !strings.Contains(resp.Body.String(), "已拒绝") {
			t.Fatalf("路径穿越 %q 应明确拒绝，实得 %s", badPath, resp.Body.String())
		}
	}

	// 2) 文件数超限必须拦截
	many := map[string][]byte{"index.html": []byte("<!doctype html><h1>ok</h1>")}
	for i := 0; i < prototypeZipMaxFiles+5; i++ {
		many["assets/f"+strconv.Itoa(i)+".txt"] = []byte("x")
	}
	respMany := uploadPrototypeFixture(t, handler, "?pbc=fee", "many.zip", buildTestZip(t, many), RolePA)
	reviewStatus(t, respMany, http.StatusBadRequest)
	if !strings.Contains(respMany.Body.String(), "文件数超过上限") {
		t.Fatalf("文件数超限应明确提示，实得 %s", respMany.Body.String())
	}

	// 3) 解压后总大小超限（高压缩比零字节炸弹）必须拒绝 413
	bigZero := bytes.Repeat([]byte("A"), prototypeZipMaxTotalBytes+1024)
	respBomb := uploadPrototypeFixture(t, handler, "?pbc=fee", "bomb.zip", buildTestZip(t, map[string][]byte{
		"index.html": []byte("<!doctype html><h1>ok</h1>"),
		"big.css":    bigZero,
	}), RolePA)
	reviewStatus(t, respBomb, http.StatusRequestEntityTooLarge)

	facts, _ := s.Log.Load(t.Context(), "fee")
	if len(facts) != 0 {
		t.Fatalf("被拒的 ZIP 请求不得落账：%v", facts)
	}
	if list, _ := blobs.List(); len(list) != 0 {
		t.Fatalf("被拒的 ZIP 请求不得写入制品仓：%v", list)
	}
}

func TestPrototypeStandaloneHTMLDetectsMissingRelativeAssets(t *testing.T) {
	_, _, handler, _ := prototypeReviewFixture(t)
	rawHTML := []byte(`<!doctype html><html><head>
		<link rel="stylesheet" href="assets/proto.css">
		<link rel="stylesheet" href="https://cdn.example.com/ok.css">
	</head><body>
		<h1>孤立原型</h1>
		<img src="assets/banner.png">
		<img src="data:image/png;base64,AAAA">
		<script src="./assets/proto.js"></script>
	</body></html>`)

	resp := uploadPrototypeFixture(t, handler, "?pbc=fee", "orphan.html", rawHTML, RolePA)
	reviewStatus(t, resp, http.StatusCreated)
	var meta store.PrototypeImport
	if err := json.Unmarshal(resp.Body.Bytes(), &meta); err != nil {
		t.Fatal(err)
	}
	if len(meta.MissingAssets) != 3 {
		t.Fatalf("应检出 3 处未内联相对资源，实得 %v", meta.MissingAssets)
	}
	joined := strings.Join(meta.MissingAssets, ",")
	for _, want := range []string{"assets/proto.css", "assets/banner.png", "./assets/proto.js"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missingAssets 应包含 %q，实得 %v", want, meta.MissingAssets)
		}
	}
	if !strings.Contains(meta.RelativeAssetsWarning, ".zip") || !strings.Contains(meta.RelativeAssetsWarning, "assets/proto.css") {
		t.Fatalf("relativeAssetsWarning 应包含清晰指引与缺失示例，实得 %q", meta.RelativeAssetsWarning)
	}
}

func TestPrototypeImportGzipCompressionAndETag304(t *testing.T) {
	_, _, handler, _ := prototypeReviewFixture(t)
	// 构造真实体积较大的 HTML 原型，验证 gzip 显著压缩且解压后完全一致。
	var big strings.Builder
	big.WriteString("<!doctype html><html><head><style>.card{padding:12px;border:1px solid #ddd;}</style></head><body><h1>智慧园区原型</h1>")
	for i := 0; i < 600; i++ {
		big.WriteString("<div class=\"card\">设备台账监控行条目：编号 DEV-0001 状态 运行中 位置 A栋3层</div>\n")
	}
	big.WriteString("</body></html>")
	rawHTML := []byte(big.String())

	up := uploadPrototypeFixture(t, handler, "?pbc=fee", "large.html", rawHTML, RolePA)
	reviewStatus(t, up, http.StatusCreated)
	var meta store.PrototypeImport
	if err := json.Unmarshal(up.Body.Bytes(), &meta); err != nil {
		t.Fatal(err)
	}

	frameHeaders := map[string]string{
		"Sec-Fetch-Dest":  "iframe",
		"Sec-Fetch-Mode":  "navigate",
		"Sec-Fetch-Site":  "same-origin",
		"Accept-Encoding": "gzip, deflate, br",
	}
	nativePath := "/api/prototype-imports/" + strconv.Itoa(meta.Seq) + "/native?pbc=fee"
	resp := prototypeReviewRequest(handler, http.MethodGet, nativePath, nil, "", RoleBA, frameHeaders)
	reviewStatus(t, resp, http.StatusOK)

	if got := resp.Header().Get("Content-Encoding"); got != "gzip" {
		t.Fatalf("HTML 响应应启用 gzip 压缩，实得 Content-Encoding=%q", got)
	}
	if cc := resp.Header().Get("Cache-Control"); cc != prototypeCacheControl {
		t.Fatalf("Cache-Control 应为 %q，实得 %q", prototypeCacheControl, cc)
	}
	vary := strings.Join(resp.Header().Values("Vary"), ", ")
	if !strings.Contains(vary, "Accept-Encoding") {
		t.Fatalf("Vary 应包含 Accept-Encoding，实得 %q", vary)
	}
	etag := resp.Header().Get("ETag")
	if etag == "" {
		t.Fatal("原型预览响应必须带 ETag")
	}
	if resp.Body.Len() >= len(rawHTML)/3 {
		t.Fatalf("gzip 压缩效果不足：raw=%d, compressed=%d", len(rawHTML), resp.Body.Len())
	}
	gr, err := gzip.NewReader(bytes.NewReader(resp.Body.Bytes()))
	if err != nil {
		t.Fatalf("gzip 解压失败：%v", err)
	}
	plain, err := io.ReadAll(gr)
	_ = gr.Close()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(plain, []byte("智慧园区原型")) || !bytes.Contains(plain, nativeAnnotationScript) {
		t.Fatalf("gzip 解压后正文与交互批注脚本不完整")
	}

	// 携带 If-None-Match 命中强 ETag 应返回 304 Not Modified 且空响应体
	condHeaders := map[string]string{
		"Sec-Fetch-Dest":  "iframe",
		"Sec-Fetch-Mode":  "navigate",
		"Sec-Fetch-Site":  "same-origin",
		"Accept-Encoding": "gzip",
		"If-None-Match":   etag,
	}
	resp304 := prototypeReviewRequest(handler, http.MethodGet, nativePath, nil, "", RoleBA, condHeaders)
	reviewStatus(t, resp304, http.StatusNotModified)
	if resp304.Body.Len() != 0 {
		t.Fatalf("304 响应体必须为空，实得 %d 字节", resp304.Body.Len())
	}

	// 下载态（attachment）与内联态（inline）ETag 必须不同，避免缓存串味
	dlResp := prototypeReviewRequest(handler, http.MethodGet, nativePath, nil, "", RoleBA, map[string]string{
		"Sec-Fetch-Dest": "document",
		"Sec-Fetch-Mode": "navigate",
		"Sec-Fetch-Site": "none",
	})
	reviewStatus(t, dlResp, http.StatusOK)
	if dlResp.Header().Get("ETag") == etag {
		t.Fatalf("inline 与 attachment 的 ETag 不应冲突：%q", etag)
	}
}
