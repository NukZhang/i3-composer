package specgen

import (
	_ "embed"
	"fmt"
	"go/format"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
)

//go:embed backlog_preview.go.tmpl
var backlogPreviewSource []byte

// BacklogFiles 让预览操作在已绑定的 Docker 容器内走本地服务，避免 IP 复用时转发给别的容器。
func BacklogFiles(spec domain.ServiceSpec) (map[string]string, error) {
	files, err := Files(spec, domain.GoLayeredV1)
	if err != nil {
		return nil, err
	}
	const mainDeclaration = "func main() {"
	entry := files[domain.GoServiceEntry]
	if strings.Count(entry, mainDeclaration) != 1 {
		return nil, fmt.Errorf("Backlog 服务入口缺少预览命令装配位置")
	}
	files[domain.GoServiceEntry] = strings.Replace(entry, mainDeclaration,
		mainDeclaration+"\n\tif runBacklogPreviewCommand() {\n\t\treturn\n\t}", 1)
	preview, err := format.Source(backlogPreviewSource)
	if err != nil {
		return nil, err
	}
	files["cmd/service/backlog_preview.go"] = string(preview)
	return files, nil
}
