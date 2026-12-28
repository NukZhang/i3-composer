package bff

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

const (
	prototypeZipMaxFiles       = 200
	prototypeZipMaxTotalBytes  = 32 << 20
	prototypeMissingAssetsMax  = 20
)

var (
	prototypeCSSURLRe   = regexp.MustCompile(`(?i)url\(\s*(?:'([^']+)'|"([^"]+)"|([^)'"\s]+))\s*\)`)
	prototypeCloseScrRe = regexp.MustCompile(`(?i)</script`)
	prototypeCloseStyRe = regexp.MustCompile(`(?i)</style`)
	prototypeWinDriveRe = regexp.MustCompile(`^[A-Za-z]:`)
)

func isPrototypeZip(name string, data []byte) bool {
	if strings.EqualFold(path.Ext(strings.TrimSpace(name)), ".zip") {
		return true
	}
	return len(data) >= 4 && data[0] == 'P' && data[1] == 'K' && data[2] == 0x03 && data[3] == 0x04
}

func isIgnorableZipMeta(raw string) bool {
	norm := strings.ReplaceAll(raw, "\\", "/")
	if strings.HasPrefix(norm, "__MACOSX/") || norm == "__MACOSX" {
		return true
	}
	base := path.Base(norm)
	return base == ".DS_Store" || strings.HasPrefix(base, "._")
}

// sanitizeZipEntryPath 严格防范 Zip Slip 路径穿越，拒绝绝对路径、盘符、空字节与含 .. 段路径。
func sanitizeZipEntryPath(raw string) (string, error) {
	if raw == "" || strings.ContainsRune(raw, 0) {
		return "", fmt.Errorf("%w：ZIP 包含非法空文件名", errBadRequest)
	}
	norm := strings.ReplaceAll(raw, "\\", "/")
	if strings.HasPrefix(norm, "/") || prototypeWinDriveRe.MatchString(norm) {
		return "", fmt.Errorf("%w：ZIP 包含不安全的绝对路径 %q（已拒绝）", errBadRequest, raw)
	}
	for _, seg := range strings.Split(norm, "/") {
		if seg == ".." {
			return "", fmt.Errorf("%w：ZIP 包含路径穿越条目 %q（已拒绝）", errBadRequest, raw)
		}
	}
	cleaned := path.Clean(norm)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return "", fmt.Errorf("%w：ZIP 条目路径无效 %q（已拒绝）", errBadRequest, raw)
	}
	return cleaned, nil
}

// unpackAndInlinePrototypeZip 安全解压 .zip 原型包，将入口 HTML 引用的同包相对 CSS/JS/图片等静态资源
// 自动内联为自包含单文件 HTML，零外部相对请求，可直接通过 iframe 沙箱 CSP 完整渲染。
func unpackAndInlinePrototypeZip(data []byte, archiveName string) ([]byte, string, []string, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, "", nil, fmt.Errorf("%w：ZIP 压缩包格式无效或已损坏", errBadRequest)
	}
	files := map[string][]byte{}
	var fileCount int
	var totalBytes int64
	for _, f := range zr.File {
		if isIgnorableZipMeta(f.Name) {
			continue
		}
		if f.Mode()&os.ModeSymlink != 0 {
			return nil, "", nil, fmt.Errorf("%w：ZIP 不允许包含符号链接 %q", errBadRequest, f.Name)
		}
		cleaned, serr := sanitizeZipEntryPath(f.Name)
		if serr != nil {
			return nil, "", nil, serr
		}
		if f.FileInfo().IsDir() || strings.HasSuffix(f.Name, "/") {
			continue
		}
		fileCount++
		if fileCount > prototypeZipMaxFiles {
			return nil, "", nil, fmt.Errorf("%w：ZIP 包内文件数超过上限（最多 %d 个文件）", errBadRequest, prototypeZipMaxFiles)
		}
		rc, oerr := f.Open()
		if oerr != nil {
			return nil, "", nil, fmt.Errorf("%w：无法读取 ZIP 条目 %q", errBadRequest, cleaned)
		}
		remaining := int64(prototypeZipMaxTotalBytes) - totalBytes
		content, rerr := io.ReadAll(io.LimitReader(rc, remaining+1))
		_ = rc.Close()
		if rerr != nil {
			return nil, "", nil, fmt.Errorf("%w：解压 ZIP 条目 %q 失败", errBadRequest, cleaned)
		}
		totalBytes += int64(len(content))
		if totalBytes > prototypeZipMaxTotalBytes {
			return nil, "", nil, fmt.Errorf("%w：ZIP 解压后总大小超过上限（最多 32 MiB）", errTooLarge)
		}
		files[cleaned] = content
	}
	if len(files) == 0 {
		return nil, "", nil, fmt.Errorf("%w：ZIP 包为空，未包含原型文件", errBadRequest)
	}

	entryPath := pickZipEntryHTML(files)
	if entryPath == "" {
		return nil, "", nil, fmt.Errorf("%w：ZIP 包中未找到有效的 UTF-8 HTML 入口文件", errBadRequest)
	}
	baseDir := path.Dir(entryPath)
	if baseDir == "." {
		baseDir = ""
	}
	inlined, missing, err := inlinePrototypeHTMLAssets(files[entryPath], baseDir, files)
	if err != nil {
		return nil, "", nil, err
	}
	if len(inlined) > prototypeFileLimit {
		return nil, "", nil, fmt.Errorf("%w：内联后的单文件原型超过 20 MiB 上限", errTooLarge)
	}
	outName := deriveBundledHTMLName(archiveName, entryPath)
	return inlined, outName, missing, nil
}

func pickZipEntryHTML(files map[string][]byte) string {
	type candidate struct {
		path    string
		depth   int
		isIndex bool
	}
	var cands []candidate
	for p, content := range files {
		ext := strings.ToLower(path.Ext(p))
		if ext != ".html" && ext != ".htm" {
			continue
		}
		if !validPrototypeHTML(content) {
			continue
		}
		depth := strings.Count(p, "/")
		base := strings.ToLower(path.Base(p))
		cands = append(cands, candidate{
			path:    p,
			depth:   depth,
			isIndex: base == "index.html" || base == "index.htm",
		})
	}
	if len(cands) == 0 {
		return ""
	}
	sort.Slice(cands, func(i, j int) bool {
		if cands[i].isIndex != cands[j].isIndex {
			return cands[i].isIndex
		}
		if cands[i].depth != cands[j].depth {
			return cands[i].depth < cands[j].depth
		}
		return cands[i].path < cands[j].path
	})
	return cands[0].path
}

func deriveBundledHTMLName(archiveName, entryPath string) string {
	stem := strings.TrimSuffix(path.Base(strings.ReplaceAll(archiveName, "\\", "/")), path.Ext(archiveName))
	stem = strings.TrimSpace(stem)
	if stem != "" && stem != "." && stem != ".." {
		return stem + ".html"
	}
	base := path.Base(entryPath)
	if strings.EqualFold(path.Ext(base), ".htm") {
		return strings.TrimSuffix(base, path.Ext(base)) + ".html"
	}
	return base
}

func isLocalRelativeAssetRef(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" || strings.HasPrefix(s, "#") || strings.HasPrefix(s, "//") {
		return false
	}
	lower := strings.ToLower(s)
	for _, prefix := range []string{"http://", "https://", "data:", "blob:", "mailto:", "tel:", "javascript:", "about:"} {
		if strings.HasPrefix(lower, prefix) {
			return false
		}
	}
	return true
}

func resolveZipAssetPath(baseDir, ref string) (string, bool) {
	cleanRef := strings.TrimSpace(ref)
	if i := strings.IndexAny(cleanRef, "?#"); i >= 0 {
		cleanRef = cleanRef[:i]
	}
	cleanRef = strings.ReplaceAll(cleanRef, "\\", "/")
	if cleanRef == "" {
		return "", false
	}
	var joined string
	if strings.HasPrefix(cleanRef, "/") {
		joined = path.Clean(strings.TrimPrefix(cleanRef, "/"))
	} else if baseDir != "" {
		joined = path.Clean(baseDir + "/" + cleanRef)
	} else {
		joined = path.Clean(cleanRef)
	}
	if joined == "." || joined == ".." || strings.HasPrefix(joined, "../") || strings.HasPrefix(joined, "/") {
		return "", false
	}
	return joined, true
}

func prototypeAssetMime(filePath string, content []byte) string {
	switch strings.ToLower(path.Ext(filePath)) {
	case ".css":
		return "text/css"
	case ".js", ".mjs":
		return "application/javascript"
	case ".svg":
		return "image/svg+xml"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".ico":
		return "image/x-icon"
	case ".woff2":
		return "font/woff2"
	case ".woff":
		return "font/woff"
	case ".ttf":
		return "font/ttf"
	case ".otf":
		return "font/otf"
	case ".json":
		return "application/json"
	}
	mt := http.DetectContentType(content)
	if i := strings.Index(mt, ";"); i >= 0 {
		mt = strings.TrimSpace(mt[:i])
	}
	return mt
}

func toDataURI(filePath string, content []byte) string {
	mimeType := prototypeAssetMime(filePath, content)
	return "data:" + mimeType + ";base64," + base64.StdEncoding.EncodeToString(content)
}

func inlineCSSURLs(css string, cssDir string, files map[string][]byte, addMissing func(string)) string {
	return prototypeCSSURLRe.ReplaceAllStringFunc(css, func(match string) string {
		sub := prototypeCSSURLRe.FindStringSubmatch(match)
		if len(sub) < 4 {
			return match
		}
		rawRef := strings.TrimSpace(sub[1])
		if rawRef == "" {
			rawRef = strings.TrimSpace(sub[2])
		}
		if rawRef == "" {
			rawRef = strings.TrimSpace(sub[3])
		}
		if !isLocalRelativeAssetRef(rawRef) {
			return match
		}
		if files == nil {
			addMissing(rawRef)
			return match
		}
		target, ok := resolveZipAssetPath(cssDir, rawRef)
		if !ok {
			addMissing(rawRef)
			return match
		}
		blob, exists := files[target]
		if !exists {
			addMissing(rawRef)
			return match
		}
		return `url("` + toDataURI(target, blob) + `")`
	})
}

func getAttr(n *html.Node, key string) (string, int) {
	for i, a := range n.Attr {
		if strings.EqualFold(a.Key, key) {
			return a.Val, i
		}
	}
	return "", -1
}

func removeAttr(n *html.Node, key string) {
	out := n.Attr[:0]
	for _, a := range n.Attr {
		if !strings.EqualFold(a.Key, key) {
			out = append(out, a)
		}
	}
	n.Attr = out
}

func inlinePrototypeHTMLAssets(htmlBytes []byte, baseDir string, files map[string][]byte) ([]byte, []string, error) {
	doc, err := html.Parse(bytes.NewReader(htmlBytes))
	if err != nil {
		return nil, nil, fmt.Errorf("%w：解析原型 HTML 失败：%v", errBadRequest, err)
	}
	missingSeen := map[string]bool{}
	var missing []string
	addMissing := func(ref string) {
		ref = strings.TrimSpace(ref)
		if ref == "" || missingSeen[ref] || len(missing) >= prototypeMissingAssetsMax {
			return
		}
		missingSeen[ref] = true
		missing = append(missing, ref)
	}

	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			// 处理行内 style="...url(...)..."
			if styleVal, idx := getAttr(n, "style"); idx >= 0 && strings.Contains(strings.ToLower(styleVal), "url(") {
				n.Attr[idx].Val = inlineCSSURLs(styleVal, baseDir, files, addMissing)
			}
			switch n.DataAtom {
			case atom.Link:
				rel, _ := getAttr(n, "rel")
				href, hrefIdx := getAttr(n, "href")
				relLower := strings.ToLower(strings.TrimSpace(rel))
				if hrefIdx >= 0 && isLocalRelativeAssetRef(href) {
					if strings.Contains(relLower, "stylesheet") {
						target, ok := resolveZipAssetPath(baseDir, href)
						if ok {
							if blob, exists := files[target]; exists && utf8.Valid(blob) {
								cssDir := path.Dir(target)
								if cssDir == "." {
									cssDir = ""
								}
								inlinedCSS := inlineCSSURLs(string(blob), cssDir, files, addMissing)
								inlinedCSS = prototypeCloseStyRe.ReplaceAllString(inlinedCSS, `<\/style`)
								n.DataAtom = atom.Style
								n.Data = "style"
								n.Attr = []html.Attribute{{Key: "data-inlined-from", Val: href}}
								n.FirstChild = nil
								n.LastChild = nil
								n.AppendChild(&html.Node{Type: html.TextNode, Data: "\n" + inlinedCSS + "\n"})
								return
							}
						}
						addMissing(href)
					} else if strings.Contains(relLower, "icon") {
						if target, ok := resolveZipAssetPath(baseDir, href); ok {
							if blob, exists := files[target]; exists {
								n.Attr[hrefIdx].Val = toDataURI(target, blob)
							}
						}
					}
				}
			case atom.Script:
				src, srcIdx := getAttr(n, "src")
				if srcIdx >= 0 && isLocalRelativeAssetRef(src) {
					target, ok := resolveZipAssetPath(baseDir, src)
					if ok {
						if blob, exists := files[target]; exists && utf8.Valid(blob) {
							jsCode := prototypeCloseScrRe.ReplaceAllString(string(blob), `<\/script`)
							removeAttr(n, "src")
							n.Attr = append(n.Attr, html.Attribute{Key: "data-inlined-from", Val: src})
							n.FirstChild = nil
							n.LastChild = nil
							n.AppendChild(&html.Node{Type: html.TextNode, Data: "\n" + jsCode + "\n"})
							return
						}
					}
					addMissing(src)
				}
			case atom.Img, atom.Source, atom.Audio, atom.Video:
				src, srcIdx := getAttr(n, "src")
				if srcIdx >= 0 && isLocalRelativeAssetRef(src) {
					if target, ok := resolveZipAssetPath(baseDir, src); ok {
						if blob, exists := files[target]; exists {
							n.Attr[srcIdx].Val = toDataURI(target, blob)
						} else {
							addMissing(src)
						}
					} else {
						addMissing(src)
					}
				}
			case atom.Style:
				for c := n.FirstChild; c != nil; c = c.NextSibling {
					if c.Type == html.TextNode && strings.Contains(strings.ToLower(c.Data), "url(") {
						c.Data = inlineCSSURLs(c.Data, baseDir, files, addMissing)
					}
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)

	var out bytes.Buffer
	if err := html.Render(&out, doc); err != nil {
		return nil, nil, fmt.Errorf("渲染内联原型 HTML 失败：%w", err)
	}
	return out.Bytes(), missing, nil
}

// detectMissingRelativeHTMLAssets 扫描孤立单文件 HTML 中引用的本地相对静态资源（CSS/JS/图片/CSS url()），
// 供上传响应给出清晰的非阻断提醒，避免用户误以为沙箱白屏是页面故障。
func detectMissingRelativeHTMLAssets(data []byte) []string {
	doc, err := html.Parse(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	var missing []string
	add := func(ref string) {
		ref = strings.TrimSpace(ref)
		if ref == "" || seen[ref] || len(missing) >= prototypeMissingAssetsMax {
			return
		}
		seen[ref] = true
		missing = append(missing, ref)
	}

	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			if styleVal, idx := getAttr(n, "style"); idx >= 0 && strings.Contains(strings.ToLower(styleVal), "url(") {
				inlineCSSURLs(styleVal, "", nil, add)
			}
			switch n.DataAtom {
			case atom.Link:
				rel, _ := getAttr(n, "rel")
				href, hrefIdx := getAttr(n, "href")
				relLower := strings.ToLower(strings.TrimSpace(rel))
				if hrefIdx >= 0 && isLocalRelativeAssetRef(href) &&
					(strings.Contains(relLower, "stylesheet") || strings.Contains(relLower, "preload") || strings.Contains(relLower, "modulepreload")) {
					add(href)
				}
			case atom.Script:
				if src, idx := getAttr(n, "src"); idx >= 0 && isLocalRelativeAssetRef(src) {
					add(src)
				}
			case atom.Img, atom.Source:
				if src, idx := getAttr(n, "src"); idx >= 0 && isLocalRelativeAssetRef(src) {
					add(src)
				}
			case atom.Style:
				for c := n.FirstChild; c != nil; c = c.NextSibling {
					if c.Type == html.TextNode && strings.Contains(strings.ToLower(c.Data), "url(") {
						inlineCSSURLs(c.Data, "", nil, add)
					}
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return missing
}

func formatRelativeAssetsWarning(missing []string) string {
	if len(missing) == 0 {
		return ""
	}
	sample := missing
	suffix := ""
	if len(sample) > 3 {
		suffix = fmt.Sprintf(" 等 %d 项", len(missing))
		sample = sample[:3]
	}
	return fmt.Sprintf(
		"检测到当前 HTML 引用了未一并上传的本地相对资源（如 %s%s），沙箱预览不会加载外部相对文件；建议上传单文件内联 HTML、含资源的 .zip 包，或经 WorkBuddy 自动内联推送。",
		strings.Join(sample, "、"), suffix,
	)
}
