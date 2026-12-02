package dshrunner

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/zhangkun/i3-composer/internal/wf"
)

const (
	Model      = "deepseek-v4.1-flash"
	Version    = "0.2.2-rc.5"
	RunTimeout = 9 * time.Minute

	maxSourceBytes = 2 << 20
	maxRequest     = 8 << 20
	maxResponse    = 40 << 20
)

type request struct {
	Operation string            `json:"operation"`
	Approved  *wf.CodingRequest `json:"approved,omitempty"`
	Files     map[string]string `json:"files,omitempty"`
}

type response struct {
	Coding  *wf.CodingResult `json:"coding,omitempty"`
	Test    *wf.TestOut      `json:"test,omitempty"`
	Binary  []byte           `json:"binary,omitempty"`
	Sandbox string           `json:"sandbox,omitempty"`
	Detail  string           `json:"detail,omitempty"`
	Error   string           `json:"error,omitempty"`
}

func (r request) validate() error {
	switch r.Operation {
	case "implement":
		a := r.Approved
		if len(r.Files) != 0 || a == nil || a.PBC == "" || a.ItemID == "" || a.Round < 1 || a.Revision < 1 ||
			!a.Docs.CompleteDesign() || a.Docs.Digest() != a.DesignSHA {
			return fmt.Errorf("开发输入缺少锁定的规格快照")
		}
		return validateFiles(a.Baseline)
	case "test", "build":
		if r.Approved != nil || r.Files["go.mod"] == "" {
			return fmt.Errorf("测试或构建输入缺少 Go 提交源码")
		}
		return validateFiles(r.Files)
	default:
		return fmt.Errorf("不支持的隔离操作")
	}
}

func validateFiles(files map[string]string) error {
	if len(files) > 150 {
		return fmt.Errorf("源码文件数超出限制")
	}
	var total int
	for name, content := range files {
		if name == "." || !fs.ValidPath(name) || strings.ContainsAny(name, "\\:\x00") || len(name) > 250 {
			return fmt.Errorf("非法源码路径 %q", name)
		}
		for _, segment := range strings.Split(name, "/") {
			if strings.HasPrefix(segment, ".") {
				return fmt.Errorf("隐藏目录或文件不属于源码制品：%s", name)
			}
		}
		if path.Clean(name) != name || !utf8.ValidString(content) || strings.ContainsRune(content, 0) {
			return fmt.Errorf("非法源码文件 %s", name)
		}
		total += len(content)
		if total > maxSourceBytes {
			return fmt.Errorf("源码大小超出限制")
		}
	}
	return nil
}

func decodeOne(r io.Reader, dst any) error {
	d := json.NewDecoder(r)
	d.DisallowUnknownFields()
	if err := d.Decode(dst); err != nil {
		return err
	}
	if d.Decode(new(any)) != io.EOF {
		return fmt.Errorf("输入包含多余内容")
	}
	return nil
}

func encodeHTTP(w http.ResponseWriter, status int, out response) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(out)
}

// 子进程可持续输出，保留有限证据即可。容器回收由上层 deadline 负责。
type cappedBuffer struct {
	bytes.Buffer
	limit    int
	overflow bool
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if remaining := b.limit - b.Len(); len(p) > remaining {
		p = p[:remaining]
		b.overflow = true
	}
	_, _ = b.Buffer.Write(p)
	return n, nil
}

func (b *cappedBuffer) ReadFrom(r io.Reader) (int64, error) {
	// io.Copy 的 ReaderFrom 快路径也需要走大小限制。
	return io.Copy(struct{ io.Writer }{b}, r)
}
