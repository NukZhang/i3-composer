package pipeline

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/codegen"
	"github.com/zhangkun/i3-composer/internal/wf"
)

// 验证生成阶段在 Go / Java 路径都会落盘 i3-units.json，并把判定依据写入说明（Gitee #IL3DV0）。
func TestCodeEmitsUnitManifestAndCrossUnitReport(t *testing.T) {
	t.Run("Go DDD 路径落盘 i3-units.json 且说明写清判定依据", func(t *testing.T) {
		pipe := newTestPipeline(t)
		files, err := pipe.Code(t.Context(), wf.GenerationInput{
			Unit: wf.UnitInfo{ID: "fee", Kind: "pbc"}, Title: "批量生成缴费单", ADText: "# AD\n后端采用 Go 1.24 服务。\n", ADContract: dddContract(),
		})
		if err != nil {
			t.Fatal(err)
		}
		m, err := codegen.ParseUnitPackageManifest(files[codegen.UnitPackageManifestFile])
		if err != nil {
			t.Fatalf("Go 生成产物应包含合法 i3-units.json：%v", err)
		}
		if m.Unit != "fee" || !slices.Equal(m.Units["fee"], []string{"i3/fee"}) {
			t.Fatalf("Go 单元映射不符：%#v", m)
		}
		if !strings.Contains(files["README.md"], "跨单元引用校验") || !strings.Contains(files["README.md"], "i3-units.json") || !strings.Contains(files["README.md"], "判不了") {
			t.Fatalf("README 应写明跨单元判定依据与单单元映射的判不了口径：%s", files["README.md"])
		}
	})

	t.Run("Java+Vue 路径落盘 i3-units.json 且同根包新增公共模块不误报", func(t *testing.T) {
		fakeJavaToolchain(t)
		original := javaNeutralFiles
		t.Cleanup(func() { javaNeutralFiles = original })
		javaNeutralFiles = func(unit, ad string) (map[string]string, error) {
			files, err := original(unit, ad)
			if err != nil {
				return nil, err
			}
			// 构造历史白名单里没有的新增公共模块 telemetry：按工程级映射属于本单元根包，不得误报。
			files["backend/src/main/java/org/qa/archives/telemetry/AuditTracer.java"] = "package org.qa.archives.telemetry;\npublic class AuditTracer {}\n"
			files["backend/src/main/java/org/qa/archives/domain/ArchiveService.java"] = "package org.qa.archives.domain;\nimport org.qa.archives.telemetry.AuditTracer;\npublic class ArchiveService {}\n"
			return files, nil
		}
		pipe := newTestPipeline(t)
		ad := "# 架构设计\n前端 Vue 3 + TypeScript，后端 Java 21 + Spring Boot 3\nJava 根包：org.qa.archives"
		files, err := pipe.Code(t.Context(), wf.GenerationInput{
			Unit: wf.UnitInfo{ID: "archives", Kind: "pbc"}, Title: "档案库", ADText: ad, ADContract: dddContract(),
		})
		if err != nil {
			t.Fatalf("新增公共模块不应被误报拦截：%v", err)
		}
		m, err := codegen.ParseUnitPackageManifest(files[codegen.UnitPackageManifestFile])
		if err != nil {
			t.Fatalf("Java 生成产物应包含合法 i3-units.json：%v", err)
		}
		if m.Unit != "archives" || !slices.Equal(m.Units["archives"], []string{"org.qa.archives"}) {
			t.Fatalf("Java 单元映射应匹配 AD 根包：%#v", m)
		}
		if !strings.Contains(files["README.md"], "跨单元引用校验") || !strings.Contains(files["README.md"], "i3-units.json") {
			t.Fatalf("Java README 应写入跨单元判定依据：%s", files["README.md"])
		}
	})
}

// 验证 V4/V5 工程生成与增量更新自动维护 i3-units.json，并在多单元共享 pbc 根包时
// 不误报新增公共模块、且能拦截真引用其它单元的包（Gitee #IL3DV0）。
func TestV4AndV5UnitPackageManifestAndCrossUnitGuard(t *testing.T) {
	if os.Getenv("I3_PBC_SKILL_DIR") == "" {
		t.Setenv("I3_PBC_SKILL_DIR", "../../.agents/skills/i3-pbc")
	}
	root, err := v4SkillRoot()
	if err != nil {
		t.Fatal(err)
	}
	readExample := func(name string) string {
		b, err := os.ReadFile(filepath.Join(root, "examples", name+".json"))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	var ops []json.RawMessage
	if err := json.Unmarshal([]byte(readExample("v5-increments")), &ops); err != nil {
		t.Fatal(err)
	}

	p := &Pipeline{Work: t.TempDir(), Store: artifacts.New(t.TempDir())}
	prd := "项目编号 项目名称 负责人 阶段 预算（万元） 进度（%） 项目名称编辑 项目成员 预算明细 预计完成日期"
	digest, _, err := p.Store.Put([]byte("<main>" + prd + "</main>"))
	if err != nil {
		t.Fatal(err)
	}
	in := wf.GenerationInput{
		Unit: wf.UnitInfo{ID: "pm", Kind: "pbc"}, Title: "项目管理", ProtoDigest: digest,
		ADText: "Spring Boot 3 Vue 3 MySQL\nGET /api/projects\nPOST /api/projects\n",
		Accept: []string{"按范围授权"},
		Story:  &wf.StoryGenerationInput{ID: "US-01", PRD: prd, Data: []string{"biz_projects", "pbc_outbox"}, AT: v5Fence + "\n" + readExample("v5-project") + "\n```\n"},
	}

	files, _, err := p.JavaStoryCode(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	m1, err := codegen.ParseUnitPackageManifest(files[codegen.UnitPackageManifestFile])
	if err != nil {
		t.Fatalf("V5 初始工程应落盘合法 i3-units.json：%v", err)
	}
	if !slices.Equal(m1.Units["pm"], []string{"pbc.modules.project"}) || !slices.Equal(m1.Shared, []string{"pbc.infrastructure", "pbc.shared"}) {
		t.Fatalf("V5 初始映射不符：%#v", m1)
	}

	// 推进到第一个 extend 增量（新增子模块 pbc.modules.member），确认映射自动追加子包。
	cur := files
	for i := 0; i < 2; i++ {
		var op struct{ Story, Name, Mode string }
		if err := json.Unmarshal(ops[i], &op); err != nil {
			t.Fatal(err)
		}
		in.Story.ID = op.Story
		in.Story.BaseCode = cur
		in.Story.AT += v5Fence + "\n" + string(ops[i]) + "\n```\n"
		if op.Mode == "extend" {
			in.Story.Data = append(in.Story.Data, "biz_"+op.Name)
		}
		in.ADText += "GET /api/projects/{id}/" + op.Name + "\nPOST /api/projects/{id}/" + op.Name + "\n"
		cur, _, err = p.JavaStoryCode(t.Context(), in)
		if err != nil {
			t.Fatal(err)
		}
	}
	m2, err := codegen.ParseUnitPackageManifest(cur[codegen.UnitPackageManifestFile])
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(m2.Units["pm"], "pbc.modules.project") || !slices.Contains(m2.Units["pm"], "pbc.modules.member") {
		t.Fatalf("V5 增量扩展后 i3-units.json 应包含新增子模块：%#v", m2.Units["pm"])
	}

	// 同工程登记其它单元 order → pbc.modules.order：
	// 1) 新增公共模块 pbc.telemetry.Metrics 不误报；
	// 2) 真引用 pbc.modules.order.domain.Order 必须拦截并点名来源与目标单元 order。
	multi := maps.Clone(cur)
	m2.Units["order"] = []string{"pbc.modules.order"}
	rendered, err := codegen.RenderUnitPackageManifest(m2)
	if err != nil {
		t.Fatal(err)
	}
	multi[codegen.UnitPackageManifestFile] = rendered
	multi["backend/src/main/java/pbc/modules/project/service/TelemetryProbe.java"] = "package pbc.modules.project.service;\nimport pbc.telemetry.Metrics;\npublic class TelemetryProbe {}\n"

	repClean := codegen.CheckCrossUnit("pm", nil, multi)
	if len(repClean.Violations) != 0 || !repClean.OK() {
		t.Fatalf("V5 多单元映射下新增公共模块 pbc.telemetry 不应误报：%+v", repClean)
	}

	leakPath := "backend/src/main/java/pbc/modules/project/service/OrderLeak.java"
	multi[leakPath] = "package pbc.modules.project.service;\nimport pbc.modules.order.domain.Order;\npublic class OrderLeak {}\n"
	repLeak := codegen.CheckCrossUnit("pm", nil, multi)
	if len(repLeak.Violations) != 1 || repLeak.Violations[0].TargetUnit != "order" || repLeak.Violations[0].Source != leakPath {
		t.Fatalf("V5 真引用其它单元包必须拦截并点名来源与目标单元 order：%+v", repLeak)
	}

	// AD 闸同样优先读取 BaseCode 中的 i3-units.json：新增公共模块放行，引用其它单元拦截。
	fakeJavaToolchain(t)
	adWithCommon := in
	adWithCommon.ADText = "Spring Boot 3 Vue 3\n```java\nimport pbc.telemetry.Metrics;\n```\n"
	adWithCommon.Story = &wf.StoryGenerationInput{BaseCode: map[string]string{codegen.UnitPackageManifestFile: rendered}}
	if err := refuseCrossUnitInAD(specOf(adWithCommon), adWithCommon.Story.BaseCode); err != nil {
		t.Fatalf("AD 正文引用新公共模块在有显式映射时不应误报：%v", err)
	}
	adWithLeak := adWithCommon
	adWithLeak.ADText = "Spring Boot 3 Vue 3\n```java\nimport pbc.modules.order.domain.Order;\n```\n"
	if err := refuseCrossUnitInAD(specOf(adWithLeak), adWithLeak.Story.BaseCode); err == nil || !strings.Contains(err.Error(), "order") {
		t.Fatalf("AD 正文引用其它单元包应拦截并点名 order：%v", err)
	}
}
