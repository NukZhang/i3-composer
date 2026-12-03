package specgen

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"go/format"
	"html/template"
	"strconv"
	"strings"

	"github.com/zhangkun/i3-composer/internal/backlogui"
	"github.com/zhangkun/i3-composer/internal/domain"
)

//go:embed backlog_preview.go.tmpl
var backlogPreviewSource string

//go:embed backlog_structure.html
var backlogStructureSource string

var backlogStructure = template.Must(backlogui.Template("backlog-structure").Parse(backlogStructureSource))

//go:embed backlog_openapi.yaml
var backlogOpenAPI string

//go:embed backlog_Dockerfile
var backlogDockerfile string

//go:embed backlog_health_test.go.tmpl
var backlogHealthTest string

// BacklogGeneratorVersion 标识固定的全栈工程师生成器和工作区模板版本。
const BacklogGeneratorVersion = "go-backlog-workspace/v2"

// BacklogFiles 让预览操作在已绑定的 Docker 容器内走本地服务，避免 IP 复用时转发给别的容器。
func BacklogFiles(contract domain.BacklogRunContract) (map[string]string, error) {
	spec := contract.Spec
	files, err := Files(spec, domain.GoLayeredV1)
	if err != nil {
		return nil, err
	}
	const mainDeclaration = "func main() {"
	entry := files[domain.GoServiceEntry]
	if strings.Count(entry, mainDeclaration) != 1 {
		return nil, fmt.Errorf("Backlog 服务入口缺少预览命令装配位置")
	}
	const defaultHandler = "httpapi.New(domain.New(store))"
	if strings.Count(entry, defaultHandler) != 1 {
		return nil, fmt.Errorf("Backlog 服务入口缺少运行界面装配位置")
	}
	entry = strings.Replace(entry, defaultHandler, "withBacklogStructure("+defaultHandler+")", 1)
	files[domain.GoServiceEntry] = strings.Replace(entry, mainDeclaration,
		mainDeclaration+"\n\tif runBacklogPreviewCommand() {\n\t\treturn\n\t}", 1)
	var structure bytes.Buffer
	view := struct {
		Entity string
		Forms  backlogui.Forms
	}{Entity: spec.Entity, Forms: backlogui.ForRun(contract, true)}
	if err := backlogStructure.Execute(&structure, view); err != nil {
		return nil, err
	}
	previewCode := strings.Replace(backlogPreviewSource, "BACKLOG_STRUCTURE_HTML", strconv.Quote(structure.String()), 1)
	preview, err := format.Source([]byte(previewCode))
	if err != nil {
		return nil, err
	}
	files["cmd/service/backlog_preview.go"] = string(preview)
	api, err := backlogAPI(spec)
	if err != nil {
		return nil, err
	}
	files["api/openapi.yaml"] = api
	files["Dockerfile"] = backlogDockerfile
	files["internal/httpapi/health_test.go"] = backlogHealthTest
	return files, nil
}

func backlogAPI(spec domain.ServiceSpec) (string, error) {
	properties := make(map[string]map[string]any, len(spec.Fields))
	var required []string
	for _, field := range spec.Fields {
		rule := map[string]any{"type": "string", "description": field.Label}
		if field.Kind == "enum" {
			rule["enum"] = field.Values
		}
		if *field.Required {
			// 与服务的 strings.TrimSpace 保持同一组 Unicode 空白字符。
			rule["pattern"] = `[^\t-\r \u0085\u00A0\u1680\u2000-\u200A\u2028\u2029\u202F\u205F\u3000]`
			required = append(required, field.Name)
		}
		properties[field.Name] = rule
	}
	schema := map[string]any{"type": "object", "properties": properties, "additionalProperties": false}
	if len(required) != 0 {
		schema["required"] = required
	}
	fields, err := json.Marshal(schema)
	if err != nil {
		return "", err
	}
	return strings.Replace(backlogOpenAPI, "RECORD_FIELDS_SCHEMA", string(fields), 1), nil
}
