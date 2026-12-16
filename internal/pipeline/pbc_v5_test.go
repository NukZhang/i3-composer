package pipeline

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/codegen"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/wf"
)

func TestPBCV5(t *testing.T) {
	if os.Getenv("I3_PBC_SKILL_DIR") == "" {
		t.Setenv("I3_PBC_SKILL_DIR", "../../.agents/skills/i3-pbc")
	}
	root, err := v4SkillRoot()
	if err != nil {
		t.Fatal(err)
	}
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join(root, "examples", name+".json"))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	var ops []json.RawMessage
	if err := json.Unmarshal([]byte(read("v5-increments")), &ops); err != nil {
		t.Fatal(err)
	}
	for _, fence := range []string{v4Fence, v5Fence} {
		t.Run(fence[3:], func(t *testing.T) {
			p := &Pipeline{Work: t.TempDir(), Store: artifacts.New(t.TempDir())}
			prd := "项目编号 项目名称 负责人 阶段 预算（万元） 进度（%） 项目名称编辑 项目成员 预算明细 预计完成日期"
			digest, _, err := p.Store.Put([]byte("<main>" + prd + "</main>"))
			if err != nil {
				t.Fatal(err)
			}
			in := wf.GenerationInput{Unit: wf.UnitInfo{ID: "pm", Kind: "pbc"}, Title: "项目管理", ProtoDigest: digest, ADText: "Spring Boot 3 Vue 3 MySQL\nGET /api/projects\nPOST /api/projects\n", Accept: []string{"按范围授权"},
				Story: &wf.StoryGenerationInput{ID: "US-01", PRD: prd, Data: []string{"biz_projects", "pbc_outbox"}, AT: fence + "\n" + read("v5-project") + "\n```\n"}}
			files, _, err := p.JavaStoryCode(t.Context(), in)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(files["backend/pom.xml"], "mybatis-plus") != (fence == v5Fence) {
				t.Fatal("持久化框架错误")
			}
			custom := "backend/src/main/java/pbc/modules/project/domain/PolicyNote.java"
			files[custom] = "package pbc.modules.project.domain; // 保留人工扩展\n"
			for i, raw := range ops {
				var op struct{ Story, Name, Mode string }
				if err := json.Unmarshal(raw, &op); err != nil {
					t.Fatal(err)
				}
				in.Story.ID = op.Story
				in.Story.BaseCode = files
				in.Story.AT += v5Fence + "\n" + string(raw) + "\n```\n"
				if op.Mode == "extend" {
					in.Story.Data = append(in.Story.Data, "biz_"+op.Name)
				}
				if _, _, err := p.JavaStoryCode(t.Context(), in); err == nil {
					t.Fatal("放过缺失的 AD 路由")
				}
				for _, method := range []string{"GET", "POST"} {
					in.ADText += method + " /api/projects/{id}/" + op.Name + "\n"
				}
				before := maps.Clone(files)
				next, _, err := p.JavaStoryCode(t.Context(), in)
				if err != nil {
					t.Fatal(err)
				}
				if !maps.Equal(before, files) || next[custom] != before[custom] {
					t.Fatal("污染原工程")
				}
				for k, v := range before {
					if strings.HasPrefix(k, "database/migrations/common/") && next[k] != v {
						t.Fatal(k)
					}
				}
				if i == 0 {
					// 同一条 Story 明确收紧约束，不能再次创建迁移或累计重复用例。
					in.Story.BaseCode = next
					in.Story.AT = strings.Replace(in.Story.AT, string(raw), strings.TrimSuffix(string(raw), "}")+`,"maxLength":100}`, 1)
					revised, _, err := p.JavaStoryCode(t.Context(), in)
					if err != nil {
						t.Fatal(err)
					}
					if revised["database/migrations.lock.json"] != next["database/migrations.lock.json"] ||
						!strings.Contains(revised["backend/src/main/java/pbc/modules/project/controller/ProjectNameChangeController.java"], "@Size(max=100)") {
						t.Fatal("编辑整改未生效或改变了历史迁移")
					}
					next = revised
				}
				cases, err := codegen.JavaStoryTests(next)
				if err != nil || len(cases) != 5+i {
					t.Fatal(cases, err)
				}
				files = next
			}
			in.Story.BaseCode = files
			if _, _, err := p.JavaStoryCode(t.Context(), in); err == nil {
				t.Fatal("重复执行同一增量")
			}
			if os.Getenv("I3_TEST_V5_BUILD") == "1" {
				result, err := p.Test(t.Context(), "pm", "1.0.5", domain.KindPBC, files)
				if err != nil || result.Pass != 13 || result.Total != 13 {
					t.Fatal(err, result.Output)
				}
				built, err := p.Build(t.Context(), "pm", "1.0.5", domain.KindPBC, files)
				if err != nil || built.Digest == "" {
					t.Fatal(err)
				}
				t.Log(result.Pass, built.Digest)
			}
			files["database/migrations/common/V001__business.sql"] += "-- drift"
			if codegen.ValidatePBCIncrement(files) == nil {
				t.Fatal("未识别迁移漂移")
			}
		})
	}
}
