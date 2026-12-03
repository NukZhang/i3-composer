package specgen

import (
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
)

func TestBacklogFilesIncludeWorkspaceContract(t *testing.T) {
	required := true
	files, err := BacklogFiles(domain.ServiceSpec{Fields: []domain.SpecField{{
		Name: "kind", Label: "类型", Kind: "enum", Required: &required, Values: []string{"A", "B"},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{
		"go.mod":                          "module ",
		domain.GoServiceEntry:             "runBacklogPreviewCommand",
		"api/openapi.yaml":                "/records/{id}:",
		"Dockerfile":                      "go build",
		"internal/httpapi/health_test.go": "func TestHealthEndpoint",
	} {
		if !strings.Contains(files[path], want) {
			t.Errorf("代码工作区缺少 %s 的模板内容 %q", path, want)
		}
	}
	for _, rule := range []string{`"additionalProperties":false`, `"required":["kind"]`, `"enum":["A","B"]`} {
		if !strings.Contains(files["api/openapi.yaml"], rule) {
			t.Errorf("接口契约缺少规则 %q", rule)
		}
	}
}
