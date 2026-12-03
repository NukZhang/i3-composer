package specgen

import (
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
)

func TestBacklogFilesIncludeWorkspaceContract(t *testing.T) {
	required := true
	files, err := BacklogFiles(domain.BacklogRunContract{
		Spec: domain.ServiceSpec{Fields: []domain.SpecField{{
			Name: "kind", Label: "类型", Kind: "enum", Required: &required, Values: []string{"A", "B"},
		}}},
		Stories: []domain.BacklogRunStoryContract{{StoryID: "US-001", Actions: []string{"register"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{
		"go.mod":                          "module ",
		domain.GoServiceEntry:             "runBacklogPreviewCommand",
		"cmd/service/backlog_preview.go":  "GET /_i3/structure",
		"api/openapi.yaml":                "/records/{id}:",
		"Dockerfile":                      "go build",
		"internal/httpapi/health_test.go": "func TestHealthEndpoint",
	} {
		if !strings.Contains(files[path], want) {
			t.Errorf("代码工作区缺少 %s 的模板内容 %q", path, want)
		}
	}
	generated := files["cmd/service/backlog_preview.go"]
	if !strings.Contains(generated, "<label>类型 <input") || !strings.Contains(generated, "field_kind") ||
		strings.Contains(generated, "<select") || strings.Contains(generated, "<h2>查询记录</h2>") {
		t.Error("容器结构页应沿用交互预览的枚举文本框，且只显示已选的登记表单")
	}
	for _, rule := range []string{`"additionalProperties":false`, `"required":["kind"]`, `"enum":["A","B"]`} {
		if !strings.Contains(files["api/openapi.yaml"], rule) {
			t.Errorf("接口契约缺少规则 %q", rule)
		}
	}
}
