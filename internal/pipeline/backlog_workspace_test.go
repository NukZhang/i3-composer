package pipeline

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/specgen"
)

func TestBacklogWorkspaceKeepsGeneratedFilesAndRejectsMissingTemplate(t *testing.T) {
	p := &Pipeline{Store: artifacts.New(t.TempDir())}
	files, err := specgen.BacklogFiles(domain.BacklogRunContract{})
	if err != nil {
		t.Fatal(err)
	}
	digest, err := p.SaveBacklogWorkspace(files)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := p.LoadBacklogWorkspace(digest)
	if err != nil || !maps.Equal(loaded, files) {
		t.Fatalf("工作区回读失败：%v", err)
	}
	if again, err := p.SaveBacklogWorkspace(files); err != nil || again != digest {
		t.Fatalf("生成同一工作区必须复用版本：%q %v", again, err)
	}
	delete(files, "internal/filestore/store.go")
	if invalid, err := p.SaveBacklogWorkspace(files); invalid != "" || err == nil ||
		!strings.Contains(err.Error(), "internal/filestore/store.go") {
		t.Fatalf("缺少模板依赖时应指出路径并拒绝生成版本：%q %v", invalid, err)
	}
	if versions, err := p.Store.List(); err != nil || len(versions) != 1 {
		t.Fatalf("失败的生成不应留下代码版本：%v %v", versions, err)
	}
}

func TestBacklogWorkspaceRegenerationRestoresCorruptArchive(t *testing.T) {
	p := &Pipeline{Store: artifacts.New(t.TempDir())}
	files, err := specgen.BacklogFiles(domain.BacklogRunContract{})
	if err != nil {
		t.Fatal(err)
	}
	digest, err := p.SaveBacklogWorkspace(files)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(p.Store.Root(), "blobs", "sha256", strings.TrimPrefix(digest, "sha256:"))
	if err := os.WriteFile(path, []byte("损坏的测试归档"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := p.LoadBacklogWorkspace(digest); !errors.Is(err, artifacts.ErrDigestMismatch) {
		t.Fatalf("损坏归档不能作为工作区证据：%v", err)
	}
	if regenerated, err := p.SaveBacklogWorkspace(files); err != nil || regenerated != digest {
		t.Fatalf("重新生成同一工作区应恢复原摘要：%q %v", regenerated, err)
	}
	if got, err := p.LoadBacklogWorkspace(digest); err != nil || !maps.Equal(got, files) {
		t.Fatalf("重新生成后的工作区未通过回读核对：%v", err)
	}
}
