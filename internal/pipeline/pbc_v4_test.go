package pipeline

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/codegen"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/wf"
)

func TestV4StoryDelivery(t *testing.T) {
	if os.Getenv("I3_PBC_SKILL_DIR") == "" {
		t.Setenv("I3_PBC_SKILL_DIR", "../../.agents/skills/i3-pbc")
	}
	root, err := v4SkillRoot()
	if err != nil {
		t.Fatal(err)
	}
	sample, err := os.ReadFile(filepath.Join(root, "examples/suppliers.json"))
	if err != nil {
		t.Fatal(err)
	}
	p := &Pipeline{Work: t.TempDir(), Store: artifacts.New(t.TempDir())}
	digest, _, err := p.Store.Put([]byte("<h1>供应商名录</h1><table><th>供应商名称</th><th>评级</th></table>"))
	if err != nil {
		t.Fatal(err)
	}
	in := wf.GenerationInput{Unit: wf.UnitInfo{ID: "vendor", Kind: "pbc"}, Title: "供应商名录", ProtoDigest: digest,
		ADText: "Spring Boot 3 Vue 3 MySQL i3-pbc-v4\nGET /api/suppliers\nPOST /api/suppliers",
		Accept: []string{"当采购员查询时，则只看到本区供应商"},
		Story: &wf.StoryGenerationInput{ID: "SUP-001", Data: []string{"biz_suppliers"}, PRD: "供应商名称和评级，director 全量，buyer 读写本区。",
			AT: v4Fence + "\n" + string(sample) + "\n```", Versions: map[string]string{"at": "1.0.1", "protoDigest": digest}}}
	files, _, err := p.JavaStoryCode(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"pbc.yaml", "integrations.yaml", "contracts/openapi/api.json", "database/migrations.lock.json", "frontend/src/modules/supplier/views/SupplierList.vue", "backend/src/main/java/pbc/modules/supplier/controller/SupplierController.java", ".agents/skills/speckit-plan/SKILL.md", ".agents/skills/i3-pbc-integration/SKILL.md", "docs/prototype/original/index.html", codegen.V4Receipt} {
		if files[path] == "" {
			t.Fatal("缺少", path)
		}
	}
	tests, err := codegen.JavaStoryTests(files)
	if err != nil || len(tests) != 2 || tests[0] != "pbc.SupplierTest.acceptance1" {
		t.Fatal(tests, err)
	}
	if os.Getenv("I3_TEST_V4_BUILD") == "1" {
		result, err := p.Test(t.Context(), "vendor", "1.0.1", domain.KindPBC, files)
		if err != nil || result.Total < 2 || result.Pass != result.Total {
			t.Fatal(err, result.Output)
		}
		built, err := p.Build(t.Context(), "vendor", "1.0.1", domain.KindPBC, files)
		if err != nil || built.Digest == "" {
			t.Fatal(err)
		}
		t.Log(result.Pass, built.Digest)
	}
	for name, change := range map[string]func(*wf.GenerationInput){
		"异域表":   func(i *wf.GenerationInput) { i.Story.Data = []string{"biz_projects"} },
		"错故事":   func(i *wf.GenerationInput) { i.Story.ID = "OTHER" },
		"重复":    func(i *wf.GenerationInput) { i.Story.AT += "\n" + i.Story.AT },
		"错误原型":  func(i *wf.GenerationInput) { i.Story.PRD = "项目名称" },
		"缺少写接口": func(i *wf.GenerationInput) { i.ADText = "GET /api/suppliers" },
		"缺少契约":  func(i *wf.GenerationInput) { i.Story.AT = "无" },
		"手写存量":  func(i *wf.GenerationInput) { i.Story.BaseCode = map[string]string{"custom": "keep"} },
	} {
		t.Run(name, func(t *testing.T) {
			bad := in
			story := *in.Story
			bad.Story = &story
			change(&bad)
			if got, _, err := p.JavaStoryCode(t.Context(), bad); err == nil || len(got) > 0 {
				t.Fatal("未阻断", err)
			}
		})
	}
	in.Story.BaseCode = files
	if _, _, err = p.JavaStoryCode(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	in.Story.AT = strings.Replace(in.Story.AT, `"story":`, `"unique":"name", "story":`, 1)
	in.Story.Versions["at"] = "1.0.2"
	next, _, err := p.JavaStoryCode(t.Context(), in)
	if err != nil || !strings.Contains(next["database/migrations/common/V004__unique_key.sql"], "f_name") {
		t.Fatal("增加唯一索引失败", err)
	}
	for name, body := range files {
		if strings.HasPrefix(name, "database/migrations/common/") && next[name] != body {
			t.Fatal("历史迁移变化", name)
		}
	}
	in.Story.AT = strings.Replace(in.Story.AT, `"unique":"name", `, "", 1)
	in.Story.BaseCode = next
	if _, _, err := p.JavaStoryCode(t.Context(), in); err == nil {
		t.Fatal("不能删除已有唯一索引")
	}
	in.Story.BaseCode = files
	files["database/migrations/common/V001__business.sql"] += "-- edit"
	if _, _, err = p.JavaStoryCode(t.Context(), in); err == nil || !strings.Contains(err.Error(), "不匹配") {
		t.Fatal("迁移漂移", err)
	}
}
