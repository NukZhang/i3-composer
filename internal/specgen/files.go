// Package specgen 把确认过的服务规格转换成可离线构建的服务源码。
package specgen

import (
	"bytes"
	"embed"
	"fmt"
	"go/format"
	"io/fs"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"text/template"

	"github.com/zhangkun/i3-composer/internal/domain"
)

//go:embed module
var module embed.FS

const scenarioFile = "internal/httpapi/scenarios_test.go"

var scenarioID = regexp.MustCompile(`^AC-[0-9]+$`)

// Files 生成以模块根目录为基准的相对路径和文件内容。
func Files(spec domain.ServiceSpec, architecture string) (map[string]string, error) {
	if err := validateRules(spec); err != nil {
		return nil, err
	}
	if architecture == domain.NodeLayeredV1 {
		return nodeFiles(spec)
	}
	if architecture != "" && architecture != domain.GoLayeredV1 {
		return nil, fmt.Errorf("不支持的结构约定 %q", architecture)
	}
	files := map[string]string{"go.mod": "module " + domain.GoSpecModule + "\n\ngo 1.22\n"}
	err := fs.WalkDir(module, "module", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		name := strings.TrimSuffix(strings.TrimPrefix(path, "module/"), ".tmpl")
		if architecture == "" && (name == "README.md" || name == "internal/filestore/repository.go") {
			return nil
		}
		if name == scenarioFile && len(spec.Scenarios) == 0 {
			return nil
		}
		contents, err := module.ReadFile(path)
		if err != nil {
			return err
		}
		if name == "README.md" {
			files[name] = string(contents)
			return nil
		}
		// 已批准的旧轮次仍按原方案生成根入口，避免重试时换掉制品字节。
		if name == "main.go" && architecture == domain.GoLayeredV1 {
			name = domain.GoServiceEntry
		}
		switch name {
		case "internal/domain/schema.go", scenarioFile:
			contents, err = render(name, contents, spec, architecture == domain.GoLayeredV1)
			if err != nil {
				return fmt.Errorf("生成 %s: %w", name, err)
			}
		}
		formatted, err := format.Source(contents)
		if err != nil {
			return fmt.Errorf("格式化 %s: %w", name, err)
		}
		files[name] = string(formatted)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return files, nil
}

func render(name string, source []byte, spec domain.ServiceSpec, layered bool) ([]byte, error) {
	tmpl, err := template.New(name).Funcs(template.FuncMap{
		"quote":    strconv.Quote,
		"testName": domain.SpecTestName,
		"layered":  func() bool { return layered },
	}).Parse(string(source))
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := tmpl.Execute(&out, spec); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// 澄清与覆盖范围由交付流程检查。这里拒绝无法执行的规则，允许场景的预期在真实运行时失败。
func validateRules(spec domain.ServiceSpec) error {
	fields := make(map[string]bool, len(spec.Fields))
	for _, field := range spec.Fields {
		if strings.TrimSpace(field.Name) == "" || fields[field.Name] {
			return fmt.Errorf("字段名称 %q 为空或重复", field.Name)
		}
		fields[field.Name] = true
		if field.Required == nil {
			return fmt.Errorf("字段 %q 缺少必填规则", field.Name)
		}
		switch field.Kind {
		case "text":
			if len(field.Values) != 0 {
				return fmt.Errorf("文本字段 %q 不能声明枚举值", field.Name)
			}
		case "enum":
			if len(field.Values) == 0 {
				return fmt.Errorf("枚举字段 %q 缺少允许值", field.Name)
			}
		default:
			return fmt.Errorf("字段 %q 的类型 %q 未受支持", field.Name, field.Kind)
		}
	}

	tests := make(map[string]bool, len(spec.Scenarios))
	for _, scenario := range spec.Scenarios {
		name := domain.SpecTestName(scenario.ID)
		if !scenarioID.MatchString(scenario.ID) || tests[name] {
			return fmt.Errorf("场景 %q 的测试名不合法或重复", scenario.ID)
		}
		tests[name] = true
		status := scenario.ExpectedStatus
		switch scenario.Action {
		case "register":
			if status != http.StatusCreated && status != http.StatusBadRequest {
				return fmt.Errorf("场景 %s 的登记状态 %d 未受支持", scenario.ID, status)
			}
		case "lookup":
			if status != http.StatusOK && status != http.StatusNotFound {
				return fmt.Errorf("场景 %s 的查询状态 %d 未受支持", scenario.ID, status)
			}
			if scenario.LookupExisting == nil {
				return fmt.Errorf("场景 %s 缺少查询前记录是否已登记的规则", scenario.ID)
			}
		default:
			return fmt.Errorf("场景 %s 的操作 %q 未受支持", scenario.ID, scenario.Action)
		}
	}
	return nil
}
