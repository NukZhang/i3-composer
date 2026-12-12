package gitwt

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"
)

const (
	// maxReadableFileSize 限制回读账本时的单文件大小上限（2 MiB），过滤二进制大垃圾与构建产物。
	maxReadableFileSize = 2 << 20
	binaryProbeBytes    = 8 << 10
)

var skippedReadDirs = map[string]struct{}{
	".git":         {},
	"node_modules": {},
	".next":        {},
	".cache":       {},
	"__pycache__":  {},
	".venv":        {},
}

var skippedReadFiles = map[string]struct{}{
	".git":      {},
	".DS_Store": {},
	"Thumbs.db": {},
}

// validateWorktreeRelPath 校验并规范化 worktree 内的相对文件路径（POSIX 斜杠分隔），
// 严格拒绝路径穿越、绝对路径、反斜杠、空段以及任何指向 .git 的路径。
func validateWorktreeRelPath(raw string) (string, error) {
	if raw == "" {
		return "", errors.New("文件路径不能为空")
	}
	if strings.ContainsRune(raw, 0) || strings.ContainsRune(raw, '\\') {
		return "", fmt.Errorf("非法文件路径: %q", raw)
	}
	if strings.HasPrefix(raw, "/") {
		return "", fmt.Errorf("不允许绝对路径: %q", raw)
	}
	// 拒绝 Windows 盘符形式（如 C:foo）。
	if len(raw) >= 2 && raw[1] == ':' && ((raw[0] >= 'a' && raw[0] <= 'z') || (raw[0] >= 'A' && raw[0] <= 'Z')) {
		return "", fmt.Errorf("不允许带盘符的路径: %q", raw)
	}

	parts := strings.Split(raw, "/")
	for _, seg := range parts {
		if seg == "" || seg == "." || seg == ".." {
			return "", fmt.Errorf("路径包含非法或穿越片段: %q", raw)
		}
		if strings.EqualFold(seg, ".git") {
			return "", fmt.Errorf("禁止访问 .git 元数据路径: %q", raw)
		}
	}
	clean := path.Clean(raw)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || strings.HasPrefix(clean, "/") {
		return "", fmt.Errorf("路径穿越被拒绝: %q", raw)
	}
	return clean, nil
}

func validateWorktreeRoot(worktreePath string) (string, error) {
	if strings.TrimSpace(worktreePath) == "" {
		return "", errors.New("worktreePath 不能为空")
	}
	absRoot, err := filepath.Abs(worktreePath)
	if err != nil {
		return "", fmt.Errorf("解析 worktree 路径失败: %w", err)
	}
	info, err := os.Stat(absRoot)
	if err != nil {
		return "", fmt.Errorf("worktree 目录不存在或不可访问: %w", err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("worktree 路径不是目录: %s", absRoot)
	}
	evalRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		return "", fmt.Errorf("解析 worktree 真实路径失败: %w", err)
	}
	return evalRoot, nil
}

func isWithinRoot(evalRoot, candidate string) bool {
	rel, err := filepath.Rel(evalRoot, candidate)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// SyncFilesToWorktree 将账本代码快照安全同步到指定 worktree：
//   - 先全量校验目标路径合法性（拒绝路径穿越、.git 写入与文件/目录重叠）
//   - 清理工作树中已从快照移除的旧文件与空目录（始终保留 .git）
//   - 按确定性顺序写入新增/变更文件，并防止通过符号链接写逃逸
func (m *Manager) SyncFilesToWorktree(worktreePath string, files map[string]string) error {
	evalRoot, err := validateWorktreeRoot(worktreePath)
	if err != nil {
		return err
	}

	// 1. 预校验所有输入路径，保证出错时不破坏工作树现场。
	normalized := make(map[string]string, len(files))
	sortedKeys := make([]string, 0, len(files))
	for rawPath, content := range files {
		clean, err := validateWorktreeRelPath(rawPath)
		if err != nil {
			return err
		}
		if _, dup := normalized[clean]; dup {
			return fmt.Errorf("存在重复文件路径: %q", clean)
		}
		normalized[clean] = content
		sortedKeys = append(sortedKeys, clean)
	}
	sort.Strings(sortedKeys)

	// 检查是否存在互相重叠的「文件 vs 目录」路径（如同时存在 "a" 与 "a/b"）。
	for _, rel := range sortedKeys {
		for dir := path.Dir(rel); dir != "."; dir = path.Dir(dir) {
			if _, conflict := normalized[dir]; conflict {
				return fmt.Errorf("文件路径与目录冲突: %q 与 %q", dir, rel)
			}
		}
	}

	// 记录需要保留的目录前缀集合，方便后续清理被删除的文件与空目录。
	keepDirs := make(map[string]struct{})
	for _, rel := range sortedKeys {
		for dir := path.Dir(rel); dir != "."; dir = path.Dir(dir) {
			keepDirs[dir] = struct{}{}
		}
	}

	// 2. 遍历现有工作树，删除不在目标快照中的文件/符号链接与冲突类型项（跳过 .git）。
	var existingDirs []string
	err = filepath.WalkDir(evalRoot, func(fullPath string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if fullPath == evalRoot {
			return nil
		}
		name := d.Name()
		if strings.EqualFold(name, ".git") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		relOS, err := filepath.Rel(evalRoot, fullPath)
		if err != nil {
			return err
		}
		rel := filepath.ToSlash(relOS)

		// 符号链接一律先移除（避免后续写入穿透符号链接逃逸到 worktree 外部）。
		if d.Type()&os.ModeSymlink != 0 {
			return os.Remove(fullPath)
		}

		if d.IsDir() {
			// 若旧目录与新快照中的普通文件同名，则整棵目录删除。
			if _, wantFile := normalized[rel]; wantFile {
				if err := os.RemoveAll(fullPath); err != nil {
					return err
				}
				return filepath.SkipDir
			}
			existingDirs = append(existingDirs, fullPath)
			return nil
		}

		// 普通文件：若既不在目标快照文件集合中，或与目标目录同名，则删除。
		if _, wantFile := normalized[rel]; !wantFile {
			return os.Remove(fullPath)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("清理 worktree 旧文件失败: %w", err)
	}

	// 自底向上清理不再需要的空目录。
	sort.Slice(existingDirs, func(i, j int) bool {
		return len(existingDirs[i]) > len(existingDirs[j])
	})
	for _, dirPath := range existingDirs {
		relOS, err := filepath.Rel(evalRoot, dirPath)
		if err != nil {
			continue
		}
		rel := filepath.ToSlash(relOS)
		if _, keep := keepDirs[rel]; keep {
			continue
		}
		_ = os.Remove(dirPath) // 仅在为空时删除，非空忽略
	}

	// 3. 写入所有目标文件。
	for _, rel := range sortedKeys {
		target := filepath.Join(evalRoot, filepath.FromSlash(rel))
		if !isWithinRoot(evalRoot, target) {
			return fmt.Errorf("目标路径越界被拒绝: %q", rel)
		}

		parent := filepath.Dir(target)
		if err := os.MkdirAll(parent, 0o755); err != nil {
			return fmt.Errorf("创建目录 %q 失败: %w", path.Dir(rel), err)
		}
		// 再次校验解析符号链接后的真实父目录仍在 worktree 内。
		evalParent, err := filepath.EvalSymlinks(parent)
		if err != nil || !isWithinRoot(evalRoot, evalParent) {
			return fmt.Errorf("父目录符号链接逃逸被拒绝: %q", rel)
		}

		content := []byte(normalized[rel])
		mode := fs.FileMode(0o644)
		if info, statErr := os.Lstat(target); statErr == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				if err := os.Remove(target); err != nil {
					return fmt.Errorf("移除旧符号链接 %q 失败: %w", rel, err)
				}
			} else if info.IsDir() {
				if err := os.RemoveAll(target); err != nil {
					return fmt.Errorf("替换冲突目录 %q 失败: %w", rel, err)
				}
			} else {
				mode = info.Mode().Perm()
				if existing, readErr := os.ReadFile(target); readErr == nil && bytes.Equal(existing, content) {
					continue
				}
			}
		}

		if err := os.WriteFile(target, content, mode); err != nil {
			return fmt.Errorf("写入文件 %q 失败: %w", rel, err)
		}
	}

	return nil
}

// ReadWorktreeFiles 回读 worktree 内的源码文件树，过滤 .git、常见依赖缓存目录、
// 符号链接以及二进制或超大文件，并确保所有返回键均为安全的 POSIX 相对路径。
func (m *Manager) ReadWorktreeFiles(worktreePath string) (map[string]string, error) {
	evalRoot, err := validateWorktreeRoot(worktreePath)
	if err != nil {
		return nil, err
	}

	files := make(map[string]string)
	err = filepath.WalkDir(evalRoot, func(fullPath string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if fullPath == evalRoot {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if strings.EqualFold(name, ".git") {
				return filepath.SkipDir
			}
			if _, skip := skippedReadDirs[name]; skip {
				return filepath.SkipDir
			}
			return nil
		}

		// 跳过符号链接，防止读取工作树外部敏感文件。
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if strings.EqualFold(name, ".git") {
			return nil
		}
		if _, skip := skippedReadFiles[name]; skip {
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}

		info, err := d.Info()
		if err != nil {
			return err
		}
		if info.Size() > maxReadableFileSize {
			return nil
		}

		relOS, err := filepath.Rel(evalRoot, fullPath)
		if err != nil {
			return err
		}
		rel, err := validateWorktreeRelPath(filepath.ToSlash(relOS))
		if err != nil {
			return nil
		}

		data, err := os.ReadFile(fullPath)
		if err != nil {
			return fmt.Errorf("读取文件 %q 失败: %w", rel, err)
		}
		if isLikelyBinary(data) {
			return nil
		}
		files[rel] = string(data)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("回读 worktree 文件树失败: %w", err)
	}
	return files, nil
}

// isLikelyBinary 判定内容是否为二进制文件：包含 NUL 字节或非有效 UTF-8 文本即过滤。
func isLikelyBinary(data []byte) bool {
	if len(data) == 0 {
		return false
	}
	sample := data
	if len(sample) > binaryProbeBytes {
		sample = sample[:binaryProbeBytes]
	}
	if bytes.IndexByte(sample, 0) >= 0 {
		return true
	}
	if !utf8.Valid(data) {
		return true
	}
	return false
}
