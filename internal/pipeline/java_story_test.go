package pipeline

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/codegen"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/wf"
)

func TestIL2GM8LegacyProjectsOffline(t *testing.T) {
	input, output := os.Getenv("IL2GM8_LEGACY_OUTPUT"), os.Getenv("IL2GM8_OUTPUT")
	if input == "" || output == "" {
		t.Skip("离线 Java/Vue 容器接收由旧模板整改测试生成的目录")
	}
	work := t.TempDir()
	p := &Pipeline{Work: work, Store: artifacts.New(filepath.Join(work, "blob"))}
	for _, fixture := range []struct {
		name string
		want int
	}{{"before", 10}, {"cleaned", 3}, {"protected", 13}} {
		t.Run(fixture.name, func(t *testing.T) {
			files := map[string]string{}
			source := os.DirFS(filepath.Join(input, fixture.name))
			if err := fs.WalkDir(source, ".", func(name string, entry fs.DirEntry, err error) error {
				if err != nil || entry.IsDir() {
					return err
				}
				data, err := fs.ReadFile(source, name)
				if err == nil {
					files[name] = string(data)
				}
				return err
			}); err != nil {
				t.Fatal(err)
			}
			assertIL2GM8TestAndBuild(t, p, "legacy-"+fixture.name, output, files, fixture.want)
		})
	}
}

func TestIL2GM8NeutralScaffoldHasNoBusinessPass(t *testing.T) {
	if os.Getenv("IL2GM8_OUTPUT") == "" {
		t.Skip("离线 Java/Vue 容器执行中性结构探针")
	}
	p := &Pipeline{Work: t.TempDir()}
	files, err := p.Code(t.Context(), wf.GenerationInput{Unit: wf.UnitInfo{ID: "9-scaffold", Kind: "pbc"}, ADText: "Java 21 Spring Boot 3 Vue 3"})
	if err != nil {
		t.Fatal(err)
	}
	result, err := p.Test(t.Context(), "9-scaffold", "synthetic", domain.KindPBC, files)
	if err != nil || result.Total != 1 || result.Pass != 1 || result.Scope != domain.TestScopeScaffold {
		t.Fatalf("通用健康测试只能记为脚手架检查：%+v %v", result, err)
	}
	t.Logf("真实 Surefire 健康探针 %d/%d，scope=%s", result.Pass, result.Total, result.Scope)
}

func syntheticJavaList(t *testing.T, p *Pipeline, equipment, changed bool) (wf.GenerationInput, codegen.JavaListPlan) {
	t.Helper()
	unit, id, title, route, table := "9.PBC-A", "US-44", "项目清单", "/api/pbc02/projects", "project"
	columns := []codegen.JavaListColumn{
		{Name: "id", Label: "编号", Type: "text"}, {Name: "name", Label: "项目名称", Type: "text"},
		{Name: "region", Label: "地区", Type: "text"}, {Name: "owner", Label: "负责人", Type: "text"},
		{Name: "state", Label: "状态", Type: "text"}, {Name: "phase", Label: "阶段", Type: "text"},
		{Name: "team", Type: "text"},
	}
	rows := []map[string]string{
		{"id": "P1", "name": "合成项目甲", "region": "B", "owner": "甲", "state": "有效", "phase": "方案", "team": "A"},
		{"id": "P2", "name": "合成项目乙", "region": "A", "owner": "乙", "state": "有效", "phase": "构建", "team": "B"},
	}
	if equipment {
		unit, id, title, route, table = "9 PBC A", "US-07", "仪器清单", "/api/lab/instruments", "lab_instrument"
		columns = []codegen.JavaListColumn{
			{Name: "id", Label: "仪器编号", Type: "text"}, {Name: "model", Label: "型号", Type: "text"},
			{Name: "room", Label: "库室", Type: "text"}, {Name: "checked_at", Label: "校准日期", Type: "date"},
			{Name: "steward", Type: "text"},
		}
		rows = []map[string]string{
			{"id": "L1", "model": "合成光谱仪", "room": "B", "checked_at": "2026-12-01", "steward": "A"},
			{"id": "L2", "model": "合成测压计", "room": "A", "checked_at": "2026-12-02", "steward": "B"},
		}
	}
	roleColumn, viewerColumn := "team", "owner"
	if equipment {
		roleColumn, viewerColumn = "steward", "room"
	}
	coordinatorID := rows[0]["id"]
	if changed {
		roleColumn, coordinatorID = "region", rows[1]["id"]
	}
	plan := codegen.JavaListPlan{Story: id, Title: title, Route: route, Table: table, Key: "id", Columns: columns, Rows: rows,
		Roles: map[string]string{"ADMIN": "all", "COORDINATOR": roleColumn, "VIEWER": viewerColumn},
		Cases: []codegen.JavaListCase{
			{AC: 1, Role: "ADMIN", Scope: "任意", Status: 200, IDs: []string{rows[0]["id"], rows[1]["id"]}},
			{AC: 2, Role: "COORDINATOR", Scope: "A", Status: 200, IDs: []string{coordinatorID}},
			{AC: 3, Role: "VIEWER", Scope: rows[0][viewerColumn], Status: 200, IDs: []string{rows[0]["id"]}},
			{AC: 4, Role: "COORDINATOR", Scope: "no-records", Status: 200, IDs: []string{}},
			{AC: 5, Status: 403, IDs: []string{}},
			{AC: 5, Role: "UNASSIGNED", Scope: "A", Status: 403, IDs: []string{}},
		},
	}
	var proto strings.Builder
	proto.WriteString("<!doctype html><h1>" + title + "</h1><table><thead><tr>")
	for _, col := range columns {
		if col.Label != "" {
			proto.WriteString("<th>" + col.Label + "</th>")
		}
	}
	proto.WriteString(`</tr></thead></table><script>const visibleProjects = [{name:"prototype-only"}];</script>`)
	digest, _, err := p.Store.Put([]byte(proto.String()))
	if err != nil {
		t.Fatal(err)
	}
	ad := "Java 21 + Spring Boot 3 + Vue 3，关系库 MySQL，后端按会话登录身份授权，角色规则依据需求。"
	input := wf.GenerationInput{Unit: wf.UnitInfo{ID: unit, Kind: "pbc"}, Title: title, Change: "new", ADText: ad, ProtoDigest: digest,
		Accept: []string{"管理员读取全部持久记录", "协调员按 " + roleColumn + " 范围查询", "查看员按 " + viewerColumn + " 范围查询", "有效会话可得到空清单", "无授权会话拒绝查询"},
		Story: &wf.StoryGenerationInput{ID: id, Data: []string{table},
			PRD:      title + "通过 GET " + route + " 查询持久表 " + table + "。协调员按 " + roleColumn + " 授权。",
			Versions: map[string]string{"prd": "1.0.1", "ad": "1.0.1", "at": "1.0.1", "proto": "1.0.1", "protoDigest": digest},
		},
	}
	setSyntheticAT(t, &input, plan)
	return input, plan
}

func setSyntheticAT(t *testing.T, input *wf.GenerationInput, plan codegen.JavaListPlan) {
	t.Helper()
	encoded, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	input.Story.AT = "# 约定的合成验收口径\n\n" + codegen.JavaListFence + "\n" + string(encoded) + "\n```\n"
}

func TestIL2GM8JavaStoryGeneration(t *testing.T) {
	root := t.TempDir()
	p := &Pipeline{Work: root, Store: artifacts.New(filepath.Join(root, "blob"))}
	project, projectPlan := syntheticJavaList(t, p, false, false)
	projectFiles, _, err := p.JavaStoryCode(t.Context(), project)
	if err != nil {
		t.Fatal(err)
	}
	equipment, _ := syntheticJavaList(t, p, true, false)
	equipmentFiles, _, err := p.JavaStoryCode(t.Context(), equipment)
	if err != nil {
		t.Fatal(err)
	}
	changed, _ := syntheticJavaList(t, p, false, true)
	changed.Story.BaseCode = projectFiles
	changed.Story.Versions["prd"], changed.Story.Versions["at"] = "1.0.2", "1.0.2"
	changedFiles, _, err := p.JavaStoryCode(t.Context(), changed)
	if err != nil {
		t.Fatal(err)
	}
	projectRoot, _ := codegen.JavaRootPackage(project.Unit.ID, project.ADText)
	equipmentRoot, _ := codegen.JavaRootPackage(equipment.Unit.ID, equipment.ADText)
	if projectRoot == equipmentRoot || strings.Contains(projectRoot, "gzw") {
		t.Fatalf("两个规范化后同形的 PBC 必须有独立合法根包：%s %s", projectRoot, equipmentRoot)
	}
	rootPath := strings.ReplaceAll(projectRoot, ".", "/")
	// 同 PBC 的另一 Story 复用应用入口，带入已交付的手写业务及自己的迁移文件。
	addition, additionPlan := syntheticJavaList(t, p, true, false)
	addition.Unit.ID = project.Unit.ID
	addition.Story.BaseCode = map[string]string{}
	for name, value := range projectFiles {
		addition.Story.BaseCode[name] = value
	}
	custom := "backend/src/main/java/" + rootPath + "/InvestmentController.java"
	customSQL := "backend/src/main/resources/db/migration/common/V003__approved_capital.sql"
	addition.Story.BaseCode[custom] = "package " + projectRoot + `;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.RestController;
@RestController class InvestmentController {
  private final JdbcTemplate jdbc;
  InvestmentController(JdbcTemplate jdbc) { this.jdbc = jdbc; }
  @GetMapping("/api/authorized-investments") Object approved() {
    return jdbc.queryForList("SELECT id FROM approved_capital ORDER BY id", String.class);
  }
}
`
	addition.Story.BaseCode[customSQL] = "CREATE TABLE IF NOT EXISTS approved_capital (id VARCHAR(64) PRIMARY KEY);\n"
	setSyntheticAT(t, &addition, additionPlan)
	addedFiles, _, err := p.JavaStoryCode(t.Context(), addition)
	if err != nil || addedFiles[custom] != addition.Story.BaseCode[custom] || addedFiles[customSQL] != addition.Story.BaseCode[customSQL] {
		t.Fatalf("同 PBC 增量必须保留手写投资模块及历史迁移：%v", err)
	}
	if addedFiles["backend/src/main/resources/db/migration/common/V004__list_lab_instrument.sql"] == "" ||
		addedFiles["frontend/src/stories/project.json"] != projectFiles["frontend/src/stories/project.json"] {
		t.Fatal("缺少另一个 Story 的增量迁移，或已有清单被改动")
	}
	srcPath := "backend/src/main/java/" + rootPath + "/list_project/ListService.java"
	testPath := "backend/src/test/java/" + rootPath + "/list_project/StoryListTest.java"
	if !strings.Contains(projectFiles[srcPath], `repository.scoped("team"`) || !strings.Contains(changedFiles[srcPath], `repository.scoped("region"`) ||
		!strings.Contains(projectFiles[testPath], `"COORDINATOR", "A", 200, List.of("P1")`) || !strings.Contains(changedFiles[testPath], `"COORDINATOR", "A", 200, List.of("P2")`) {
		t.Fatal("角色范围的两版源码与独立预期均应对应当前输入")
	}
	for _, files := range []map[string]string{projectFiles, equipmentFiles} {
		for path, contents := range files {
			for _, forbidden := range []string{"prototype-only", "visibleProjects", "/api/v1/invest", "inv_record", "com.gzw.supervision", "SEED_V001"} {
				if strings.Contains(path, forbidden) || strings.Contains(contents, forbidden) {
					t.Fatalf("新工程 %s 混入旧模板内容 %q", path, forbidden)
				}
			}
		}
		if cases, err := codegen.JavaStoryTests(files); err != nil || len(cases) != 6 {
			t.Fatalf("用例追溯失败：%v %v", cases, err)
		}
	}

	t.Run("missing-inputs-and-template-mismatch", func(t *testing.T) {
		missing := project
		missing.ProtoDigest = ""
		if result, _, err := p.JavaStoryCode(t.Context(), missing); err == nil || len(result) != 0 {
			t.Fatal("缺失冻结原型必须阻断生成")
		}
		bad := project
		copyStory := *project.Story
		bad.Story = &copyStory
		wrong := projectPlan
		wrong.Route = "/api/v1/invest/records"
		wrong.Table = "inv_record"
		setSyntheticAT(t, &bad, wrong)
		if result, _, err := p.JavaStoryCode(t.Context(), bad); err == nil || len(result) != 0 {
			t.Fatal("与冻结需求不符的模板必须阻断生成")
		}
	})
	output := os.Getenv("IL2GM8_OUTPUT")
	if output == "" {
		return
	}
	if !JavaVueToolchainReady() {
		t.Fatalf("需可用 JDK 21、离线 Maven、Vue 工具链：%v", JavaVueToolchainMissing())
	}
	for _, fixture := range []struct {
		name string
		in   wf.GenerationInput
		want int
	}{
		{"projects", project, 6}, {"instruments", equipment, 6}, {"project-role-change", changed, 6}, {"same-pbc-addition", addition, 12},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			files, err := p.Code(t.Context(), fixture.in)
			if err != nil {
				t.Fatal(err)
			}
			assertIL2GM8TestAndBuild(t, p, fixture.name, output, files, fixture.want)
		})
	}
	t.Run("role-assertion-must-fail", func(t *testing.T) {
		bad := changed
		projectPlan.Roles["COORDINATOR"] = "region"
		setSyntheticAT(t, &bad, projectPlan)
		files, err := p.Code(t.Context(), bad)
		if err != nil {
			t.Fatal(err)
		}
		result, err := p.Test(t.Context(), bad.Unit.ID, "wrong-case", domain.KindPBC, files)
		if err == nil || result.Pass != 5 || result.Total != 6 {
			t.Fatalf("交叉使用旧验收预期应真实失败：%+v %v", result, err)
		}
		t.Logf("Surefire %d/%d，失败用例 %v", result.Pass, result.Total, result.Failures)
	})
}

func assertIL2GM8TestAndBuild(t *testing.T, p *Pipeline, name, output string, files map[string]string, count int) {
	t.Helper()
	res, err := p.Test(t.Context(), name, "synthetic", domain.KindPBC, files)
	if err != nil || res.Total != count || res.Pass != count {
		t.Fatalf("离线执行失败：%+v %v", res, err)
	}
	t.Logf("Surefire %d/%d %v", res.Pass, res.Total, res.Passed)
	build, err := p.Build(t.Context(), name, "synthetic", domain.KindPBC, files)
	if err != nil || build.Digest == "" {
		t.Fatalf("离线构建失败：%+v %v", build, err)
	}
	jar, err := p.Store.Get(build.Digest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(output, name+".jar"), jar, 0600); err != nil {
		t.Fatal(err)
	}
	for path, contents := range files {
		name := filepath.Join(output, name, path)
		if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("Boot jar %s，%d bytes", build.Digest, build.Size)
}
