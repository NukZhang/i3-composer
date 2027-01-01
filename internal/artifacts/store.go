// Package artifacts 是一个内容寻址的产物仓库：按 digest 存取构建产物。
//
// 为什么需要它：构建与部署是两个 activity，中间可能隔着进程重启。
// 只把 digest 写进账本不够——部署时得真能把那个字节取回来跑起来。
//
// 布局：<root>/blobs/sha256/<hex>。文件名就是内容摘要，所以
// 「取回来的字节是不是真的那个 digest」可以随时复算核对。
//
// 它是本机文件实现，不是镜像仓库；接真仓库时换掉这一层即可，
// 上层契约（Put/Get/Exists）不变。
package artifacts

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Store 是产物仓库。
type Store struct {
	root    string
	private bool
}

// New 造一个仓库。root 为空时用环境变量 ARTIFACT_DIR，
// 再为空就用 ./.i3-artifacts。
func New(root string) *Store {
	if root == "" {
		root = os.Getenv("ARTIFACT_DIR")
	}
	if root == "" {
		root = ".i3-artifacts"
	}
	return &Store{root: root}
}

// NewPrivate 使用单独的根目录，避免转录落到构建或发布使用的制品命名空间。
func NewPrivate(root string) (*Store, error) {
	if !filepath.IsAbs(root) {
		return nil, errors.New("私有制品目录必须是绝对路径")
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, err
	}
	st, err := os.Lstat(root)
	if err != nil {
		return nil, err
	}
	if !st.IsDir() || st.Mode().Perm() != 0o700 {
		return nil, errors.New("私有制品根必须是真实目录且权限为 0700")
	}
	return &Store{root: root, private: true}, nil
}

// Root 是仓库根目录。
func (s *Store) Root() string { return s.root }

// DigestOf 算字节的摘要，格式与账本里一致：sha256:<hex>。
func DigestOf(b []byte) string {
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// Put 存一份产物，按内容寻址。返回 digest 与字节数。
//
// 同一个 digest 存两次是安全的：内容一样，文件一样。
func (s *Store) Put(b []byte) (string, int64, error) {
	return s.put(b, false)
}

// PutVerified 修复需要重新生成的制品，先核对同名文件，再原子发布与摘要匹配的内容。
func (s *Store) PutVerified(b []byte) (string, int64, error) {
	return s.put(b, true)
}

func (s *Store) put(b []byte, verify bool) (string, int64, error) {
	d := DigestOf(b)
	hexPart := strings.TrimPrefix(d, "sha256:")
	dir := filepath.Join(s.root, "blobs", "sha256")
	dirMode, fileMode := os.FileMode(0o755), os.FileMode(0o644)
	if s.private {
		dirMode, fileMode = 0o700, 0o600
	}
	if err := os.MkdirAll(dir, dirMode); err != nil {
		return "", 0, err
	}
	path := filepath.Join(dir, hexPart)
	if st, err := os.Stat(path); err == nil {
		if !verify {
			return d, st.Size(), nil
		}
		if _, err := s.GetSized(d, int64(len(b))); err == nil {
			return d, st.Size(), nil
		} else if !errors.Is(err, ErrDigestMismatch) && !errors.Is(err, os.ErrNotExist) {
			return "", 0, err
		}
	}
	// 并发写同一摘要时，每次写入要有自己的临时路径，否则会覆盖对方尚未发布的字节。
	tmpDir, err := os.MkdirTemp(dir, ".put-*")
	if err != nil {
		return "", 0, err
	}
	defer os.RemoveAll(tmpDir)
	tmp := filepath.Join(tmpDir, hexPart)
	if err := os.WriteFile(tmp, b, fileMode); err != nil {
		return "", 0, err
	}
	if err := os.Rename(tmp, path); err != nil {
		return "", 0, err
	}
	return d, int64(len(b)), nil
}

// PutIsolated 给制品摘要标记运行边界。先写标记，发布字节后本机部署入口才能读到制品。
func (s *Store) PutIsolated(b []byte) (string, int64, error) {
	dir := filepath.Join(s.root, "isolated")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", 0, err
	}
	name := strings.TrimPrefix(DigestOf(b), "sha256:")
	if err := os.WriteFile(filepath.Join(dir, name), nil, 0o644); err != nil {
		return "", 0, err
	}
	return s.Put(b)
}

func (s *Store) RequiresIsolatedRuntime(digest string) (bool, error) {
	name, ok := strings.CutPrefix(digest, "sha256:")
	if !ok || len(name) != 64 {
		return false, nil
	}
	if _, err := hex.DecodeString(name); err != nil {
		return false, nil
	}
	_, err := os.Stat(filepath.Join(s.root, "isolated", name))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

var ErrDigestMismatch = errors.New("产物内容与 digest 不符")

func ValidDigest(digest string) bool {
	hexPart, ok := strings.CutPrefix(digest, "sha256:")
	if !ok || len(hexPart) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(hexPart)
	return err == nil && hexPart == strings.ToLower(hexPart)
}

// Get 按 digest 取回产物，并核对内容确实对得上这个 digest。
func (s *Store) Get(digest string) ([]byte, error) {
	return s.get(digest, -1)
}

// GetSized 依据已提交的字节数限制读取量，损坏的制品不能令会话无界读取。
func (s *Store) GetSized(digest string, size int64) ([]byte, error) {
	if size < 0 || size == int64(^uint64(0)>>1) {
		return nil, errors.New("产物字节数非法")
	}
	return s.get(digest, size)
}

func (s *Store) get(digest string, size int64) ([]byte, error) {
	if s.private && !ValidDigest(digest) {
		return nil, errors.New("私有制品 digest 格式非法")
	}
	hexPart := strings.TrimPrefix(digest, "sha256:")
	if hexPart == digest || hexPart == "" {
		return nil, fmt.Errorf("digest 格式非法：%q", digest)
	}
	path := filepath.Join(s.root, "blobs", "sha256", hexPart)
	var b []byte
	var err error
	if size < 0 {
		b, err = os.ReadFile(path)
	} else {
		var file *os.File
		file, err = os.Open(path)
		if err == nil {
			b, err = io.ReadAll(io.LimitReader(file, size+1))
			_ = file.Close()
		}
	}
	if err != nil {
		return nil, fmt.Errorf("产物 %s 不在仓库里：%w", digest, err)
	}
	if size >= 0 && int64(len(b)) != size {
		return nil, fmt.Errorf("%w：字节数与已提交记录不符", ErrDigestMismatch)
	}
	if got := DigestOf(b); got != digest {
		return nil, fmt.Errorf("%w：期望 %s，实际 %s", ErrDigestMismatch, digest, got)
	}
	return b, nil
}

// Exists 判定某个 digest 是否在仓库里。
func (s *Store) Exists(digest string) bool {
	hexPart := strings.TrimPrefix(digest, "sha256:")
	if hexPart == digest || hexPart == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(s.root, "blobs", "sha256", hexPart))
	return err == nil
}

// List 列出仓库里所有产物的 digest。
func (s *Store) List() ([]string, error) {
	dir := filepath.Join(s.root, "blobs", "sha256")
	ents, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	out := make([]string, 0, len(ents))
	for _, e := range ents {
		if e.IsDir() || strings.HasSuffix(e.Name(), ".tmp") {
			continue
		}
		out = append(out, "sha256:"+e.Name())
	}
	return out, nil
}

// Delete 物理删除指定 digest 对应的制品文件及孤立运行标记（如存在）。
// 仅接受合法 sha256:<64位小写hex> 摘要，防止路径穿越；文件已不存在时返回 (false, nil)。
func (s *Store) Delete(digest string) (bool, error) {
	if !ValidDigest(digest) {
		return false, fmt.Errorf("digest 格式非法：%q", digest)
	}
	hexPart := strings.TrimPrefix(digest, "sha256:")
	blobPath := filepath.Join(s.root, "blobs", "sha256", hexPart)
	isolatedPath := filepath.Join(s.root, "isolated", hexPart)

	removed := false
	if err := os.Remove(blobPath); err == nil {
		removed = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if err := os.Remove(isolatedPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return removed, err
	}
	return removed, nil
}

// SweepResult 是 CAS 引用 Mark-and-Sweep GC 的清扫统计。
type SweepResult struct {
	Scanned      int      `json:"scanned"`
	Kept         int      `json:"kept"`
	Deleted      int      `json:"deleted"`
	GraceSkipped int      `json:"graceSkipped"`
	FreedBytes   int64    `json:"freedBytes"`
	Errors       []string `json:"errors,omitempty"`
}

// SweepUnreferenced 依据全量存活账本收集到的 live digest 集合，物理回收未被引用的 CAS blob 与 isolated 标记。
//
// 安全边界：
//   - 内容寻址允许跨项目去重，仅当 digest 明确不在 live 集合中才回收；
//   - 对修改时间晚于 now-grace 的文件跳过，防止并发上传/构建尚未落账的在途制品被误删。
func (s *Store) SweepUnreferenced(live map[string]bool, grace time.Duration, now time.Time) (SweepResult, error) {
	var res SweepResult
	if s == nil {
		return res, nil
	}
	if now.IsZero() {
		now = time.Now()
	}
	dir := filepath.Join(s.root, "blobs", "sha256")
	ents, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return res, nil
		}
		return res, err
	}
	for _, e := range ents {
		if e.IsDir() || strings.HasPrefix(e.Name(), ".") || strings.HasSuffix(e.Name(), ".tmp") {
			continue
		}
		digest := "sha256:" + e.Name()
		if !ValidDigest(digest) {
			continue
		}
		res.Scanned++
		if live[digest] {
			res.Kept++
			continue
		}
		info, err := e.Info()
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				res.Errors = append(res.Errors, fmt.Sprintf("stat %s: %v", e.Name(), err))
			}
			continue
		}
		if grace > 0 && now.Sub(info.ModTime()) < grace {
			res.GraceSkipped++
			continue
		}
		deleted, err := s.Delete(digest)
		if err != nil {
			res.Errors = append(res.Errors, fmt.Sprintf("delete %s: %v", e.Name(), err))
			continue
		}
		if deleted {
			res.Deleted++
			res.FreedBytes += info.Size()
		}
	}

	// 顺带清理没有对应 blob 的残留 isolated 标记文件。
	isoDir := filepath.Join(s.root, "isolated")
	if isoEnts, err := os.ReadDir(isoDir); err == nil {
		for _, e := range isoEnts {
			if e.IsDir() {
				continue
			}
			digest := "sha256:" + e.Name()
			if !ValidDigest(digest) || live[digest] || s.Exists(digest) {
				continue
			}
			if info, err := e.Info(); err == nil && grace > 0 && now.Sub(info.ModTime()) < grace {
				continue
			}
			_ = os.Remove(filepath.Join(isoDir, e.Name()))
		}
	}
	return res, nil
}
