package pipeline

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"slices"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
)

const maxBacklogWorkspace = 4 << 20

var ErrBacklogWorkspaceInvalid = errors.New("代码工作区制品无法解包")

// SaveBacklogWorkspace 保存实际生成的文件。ZIP 条目按路径排序，活动重放可复用相同内容。
func (p *Pipeline) SaveBacklogWorkspace(files map[string]string) (string, error) {
	if p.Store == nil {
		return "", fmt.Errorf("未配置代码工作区制品仓库")
	}
	for _, name := range []string{
		"go.mod", domain.GoServiceEntry, "cmd/service/backlog_preview.go", "internal/domain/service.go",
		"internal/httpapi/handler.go", "internal/httpapi/health_test.go", "internal/filestore/store.go", "api/openapi.yaml", "Dockerfile",
	} {
		if strings.TrimSpace(files[name]) == "" {
			return "", fmt.Errorf("模板缺少必需文件 %s", name)
		}
	}
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	var size int
	for _, name := range slices.Sorted(maps.Keys(files)) {
		content := files[name]
		size += len(content)
		if !fs.ValidPath(name) || name == "." || strings.ContainsAny(name, "\\:\x00\r\n\t") ||
			strings.Contains("/"+strings.ToLower(name)+"/", "/.git/") {
			return "", fmt.Errorf("模板包含非法工作区路径 %.256q", name)
		}
		if size > maxBacklogWorkspace {
			return "", fmt.Errorf("代码工作区超过 4 MiB")
		}
		file, err := writer.Create(name)
		if err != nil {
			return "", err
		}
		if _, err := io.WriteString(file, content); err != nil {
			return "", err
		}
	}
	if err := writer.Close(); err != nil {
		return "", err
	}
	digest, _, err := p.Store.PutVerified(buffer.Bytes())
	return digest, err
}

func (p *Pipeline) ReadBacklogWorkspace(digest string) ([]byte, error) {
	return p.readBacklogArtifact(digest, "代码工作区")
}

func (p *Pipeline) ReadBacklogBuildLog(digest string) ([]byte, error) {
	return p.readBacklogArtifact(digest, "镜像构建日志")
}

func (p *Pipeline) ReadBacklogTestLog(digest string) ([]byte, error) {
	return p.readBacklogArtifact(digest, "测试日志")
}

func (p *Pipeline) readBacklogArtifact(digest, kind string) ([]byte, error) {
	if p == nil || p.Store == nil {
		return nil, fmt.Errorf("未配置%s制品仓库", kind)
	}
	if !backlogSHA256.MatchString(digest) {
		return nil, fmt.Errorf("%s版本格式无效", kind)
	}
	return p.Store.Get(digest)
}

// LoadBacklogWorkspace 回读同一份内容用于后续步骤，避免活动重试时使用更新后的模板。
func (p *Pipeline) LoadBacklogWorkspace(digest string) (map[string]string, error) {
	data, err := p.ReadBacklogWorkspace(digest)
	if err != nil {
		return nil, err
	}
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("%w：%w", ErrBacklogWorkspaceInvalid, err)
	}
	files := make(map[string]string, len(archive.File))
	remaining := int64(maxBacklogWorkspace)
	for _, file := range archive.File {
		reader, err := file.Open()
		if err != nil {
			return nil, fmt.Errorf("%w：%w", ErrBacklogWorkspaceInvalid, err)
		}
		content, err := io.ReadAll(io.LimitReader(reader, remaining+1))
		_ = reader.Close()
		if err != nil {
			return nil, fmt.Errorf("%w：%w", ErrBacklogWorkspaceInvalid, err)
		}
		remaining -= int64(len(content))
		if remaining < 0 {
			return nil, fmt.Errorf("%w：工作区超过 4 MiB", ErrBacklogWorkspaceInvalid)
		}
		files[file.Name] = string(content)
	}
	return files, nil
}
