package pipeline

import (
	"maps"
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
