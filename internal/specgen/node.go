package specgen

import (
	"embed"
	"encoding/json"
	"io/fs"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
)

//go:embed node
var nodeModule embed.FS

const nodeSchemaFile = "src/domain/schema.ts"
const nodeScenarioFile = "test/scenarios.test.ts"

func nodeFiles(spec domain.ServiceSpec) (map[string]string, error) {
	files := make(map[string]string)
	err := fs.WalkDir(nodeModule, "node", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		source, err := nodeModule.ReadFile(path)
		if err != nil {
			return err
		}
		name := strings.TrimPrefix(path, "node/")
		files[name] = string(source)
		return nil
	})
	if err != nil {
		return nil, err
	}
	entity, _ := json.Marshal(spec.Entity)
	fields, _ := json.Marshal(spec.Fields)
	files[nodeSchemaFile] = "export type Rule = { name: string; label: string; kind: 'text' | 'enum'; required: boolean; values?: string[] };\n" +
		"export const entity = " + string(entity) + ";\nexport const rules: Rule[] = " + string(fields) + ";\n"
	if len(spec.Scenarios) == 0 {
		delete(files, nodeScenarioFile)
	} else {
		cases := make([]struct {
			domain.SpecScenario
			Test string `json:"test"`
		}, 0, len(spec.Scenarios))
		for _, scenario := range spec.Scenarios {
			if scenario.Input == nil {
				scenario.Input = map[string]string{}
			}
			cases = append(cases, struct {
				domain.SpecScenario
				Test string `json:"test"`
			}{scenario, domain.SpecTestName(scenario.ID)})
		}
		data, _ := json.Marshal(cases)
		var markers strings.Builder
		for _, scenario := range spec.Scenarios {
			markers.WriteString("// " + domain.SpecTestName(scenario.ID) + "：" + scenario.ID + "\n")
		}
		files[nodeScenarioFile] = markers.String() + strings.Replace(files[nodeScenarioFile], "/* SPEC_CASES */ []", string(data), 1)
	}
	return files, nil
}
