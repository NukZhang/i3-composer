// Package workbuddyskills 内嵌 Ginloop WorkBuddy Skill 套件并打包为可下载的 .zip 压缩包。
//
// 使用 Go //go:embed 直接将仓库内 workbuddy-skills/ 随二进制编译打包，
// 确保本地运行、单元测试与 Docker 容器运行均不依赖宿主机外挂目录。
package workbuddyskills

import (
	"archive/zip"
	"bytes"
	"embed"
	"io/fs"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/docs"
)

//go:embed i3-brd-composer i3-prd-composer i3-at-composer i3-proto-composer i3-project-sync README.md install.sh
var FS embed.FS

// ZipFilename 是下载 Skill 套件时的默认文件名。
const ZipFilename = "i3-workbuddy-skills.zip"

// QuickstartZipEntry 是套件压缩包根目录随附的快速开始指南文件名，与 docs/WORKBUDDY_QUICKSTART.md 同源。
const QuickstartZipEntry = "WORKBUDDY_QUICKSTART.md"

// fixedModTime 保证相同源文件产出的 zip 字节序列稳定可复现。
var fixedModTime = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// BuildZip 将内嵌的全部 5 个 Skill 目录、README.md、install.sh 与同源快速开始指南打包为标准 zip 字节流。
func BuildZip() ([]byte, error) {
	entries := map[string][]byte{}
	if err := fs.WalkDir(FS, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		base := path.Base(p)
		if base == ".DS_Store" || strings.HasSuffix(base, ".go") {
			return nil
		}
		data, err := FS.ReadFile(p)
		if err != nil {
			return err
		}
		entries[p] = data
		return nil
	}); err != nil {
		return nil, err
	}
	if docs.WorkBuddyQuickstartMarkdown != "" {
		entries[QuickstartZipEntry] = []byte(docs.WorkBuddyQuickstartMarkdown)
	}

	paths := make([]string, 0, len(entries))
	for p := range entries {
		paths = append(paths, p)
	}
	sort.Strings(paths)

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, p := range paths {
		data := entries[p]
		hdr := &zip.FileHeader{
			Name:     p,
			Method:   zip.Deflate,
			Modified: fixedModTime,
		}
		if p == "install.sh" || strings.HasSuffix(p, ".py") {
			hdr.SetMode(0o755)
		} else {
			hdr.SetMode(0o644)
		}
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			_ = zw.Close()
			return nil, err
		}
		if _, err := w.Write(data); err != nil {
			_ = zw.Close()
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
