package domain

import (
	"encoding/json"
	"os"
	"testing"
)

// adSchemaBaseDir 是手写 schema 所在的目录：从 internal/domain 往上两层是仓库根。
const adSchemaBaseDir = "../../docs/"

// adSchemaDoc 是 schema 文件里单测要读的部分。
type adSchemaDoc struct {
	Properties map[string]json.RawMessage `json:"properties"`
	Defs       map[string]struct {
		Properties map[string]json.RawMessage `json:"properties"`
	} `json:"$defs"`
}

// readADSchemaFile 读手写 schema，只取顶层 properties（字段集合）。
func readADSchemaFile(t *testing.T) adSchemaDoc {
	t.Helper()
	raw, err := os.ReadFile(adSchemaBaseDir + "ad-design-model-v2.schema.json")
	if err != nil {
		t.Fatalf("读取 schema 失败：%v", err)
	}
	var doc adSchemaDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("schema 不是合法 JSON：%v", err)
	}
	if len(doc.Properties) == 0 {
		t.Fatal("schema 没有顶层 properties")
	}
	return doc
}
