package bff

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/zhangkun/i3-composer/internal/agentexec"
	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/codegen"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/pipeline"
	"github.com/zhangkun/i3-composer/internal/wf"
)

func TestStoryCodegenGuards(t *testing.T) {
	const block = "// === HUMAN-CUSTOM-START:calc-heat-load ===\nload();\n// === HUMAN-CUSTOM-END:calc-heat-load ==="
	const sql = "database/migrations/postgresql/V004__pg_constraints.sql"
	files := map[string]string{"Station.java": block, sql: "SELECT 4;"}
	refreshMigrationLock(files)
	ws := reworkNewWorkspace(&Server{}, "u", "s", domain.KindPBC, unitStackJavaVue, 1, files, nil)
	for p, b := range files {
		if _, e := ws.toolEditFile(p, b, "bad"); e == nil {
			t.Fatal(p)
		}
		if _, e := ws.toolWriteFile(p, "bad"); e == nil {
			t.Fatal(p)
		}
		if _, _, e := reworkApplyPatchBlocks(unitStackJavaVue, files, files, reworkPatchSet{Files: map[string]string{p: "bad"}}); e == nil {
			t.Fatal(p)
		}
		if _, _, e := reworkApplyPatchBlocks(unitStackJavaVue, files, files, reworkPatchSet{Patches: map[string][]reworkSearchReplace{p: {{Search: b, Replace: "bad"}}}}); e == nil {
			t.Fatal(p)
		}
		if ws.workingFiles[p] != b {
			t.Fatal(p)
		}
	}
	for _, root := range []string{migrationRoot, "backend/src/main/resources/db/migration/"} {
		for _, d := range []string{"common", "postgresql", "mysql"} {
			if _, e := ws.toolWriteFile(root+d+"/V004__another.sql", "SELECT 1;"); e == nil {
				t.Fatal(d)
			}
		}
	}
	for _, p := range []string{"contracts/openapi/api.json", "database/migrations/common/V005__big.sql"} {
		body := strings.Repeat("a", 512<<10)
		if _, e := parseAIFilePatches("===FILE: " + p + "===\n" + body + "\n===END_FILE==="); e != nil {
			t.Fatal(e)
		}
		if _, e := ws.toolWriteFile(p, body); e != nil {
			t.Fatal(e)
		}
	}
	if !strings.Contains(ws.workingFiles[migrationLock], "V005__big.sql") {
		t.Fatal("未刷新锁")
	}
	t.Setenv("I3_REWORK_MAX_STEPS", "")
	t.Setenv("I3_REWORK_MAX_FILE_BYTES", "")
	if reworkSteps() != 48 || aiReworkMaxFileBytes("a.java") != 1<<20 || aiReworkMaxFileBytes("a.yaml") != 2<<20 {
		t.Fatal("默认值")
	}
	t.Setenv("I3_REWORK_MAX_STEPS", "51")
	t.Setenv("I3_REWORK_MAX_FILE_BYTES", "20")
	if reworkSteps() != 51 || aiReworkMaxFileBytes("a.sql") != 20 {
		t.Fatal("配置")
	}
}

func TestStoryCodegenLoop(t *testing.T) {
	var step atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if step.Add(1) == 1 {
			fmt.Fprint(w, `{"id":"r","model":"test","choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":"c","type":"function","function":{"name":"write_file","arguments":"{\"path\":\"backend/src/test/java/pbc/StationTest.java\",\"content\":\"class StationTest {}\"}"}}]}}]}`)
		} else {
			fmt.Fprint(w, `{"id":"r","model":"test","choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"pbc.StationTest.acceptance"}}]}`)
		}
	}))
	defer srv.Close()
	model, e := agentexec.NewChatModel(srv.URL, "test", "test")
	if e != nil {
		t.Fatal(e)
	}
	s := &Server{WorkerModel: model}
	input := pipeline.Input{GenerationInput: wf.GenerationInput{Unit: wf.UnitInfo{ID: "station"}, Story: &wf.StoryGenerationInput{ID: "US-02", BaseCode: map[string]string{"pbc.yaml": "kind: PBC"}}}}
	result, e := s.GenerateStoryIncrementalCode(t.Context(), input, t.TempDir())
	if e != nil || result.Test != "pbc.StationTest.acceptance" || len(result.Files) != 2 || len(input.Story.BaseCode) != 1 {
		t.Fatal(e, result)
	}
}

// 从冻结材料经回调走到契约闸，故意在调用 Maven 前分别破坏首列和路由。
func TestStoryCodegenContract(t *testing.T) {
	base := map[string]string{"pbc.yaml": "modules: [station, meter]\narchitecture: {persistence: {access: mybatis-plus}}", "pbc.json": "{}", "backend/pom.xml": "pom", "frontend/package.json": "{}", "scripts/build.sh": "build", "database/migrations/common/V001__station.sql": "CREATE TABLE biz_station (tenant_id varchar(64));"}
	refreshMigrationLock(base)
	if err := codegen.RecordPBCIncrement(base, codegen.JavaListSources{Story: "US-01"}, "pbc.StationTest.acceptance"); err != nil {
		t.Fatal(err)
	}
	p := &pipeline.Pipeline{Work: t.TempDir(), Store: artifacts.New(t.TempDir())}
	digest, _, e := p.Store.Put([]byte("<main>冻结原型</main>"))
	if e != nil {
		t.Fatal(e)
	}
	in := wf.GenerationInput{Unit: wf.UnitInfo{ID: "unit"}, Title: "新增测点", ProtoDigest: digest, ADText: "Spring Boot 3 Vue 3", Accept: []string{"新增"}, Story: &wf.StoryGenerationInput{ID: "US-02", PRD: "测点", Data: []string{"biz_station", "biz_meter"}, AT: "人工验收", BaseCode: base}, ADContract: &domain.ADContract{Tables: []domain.ADTable{{Name: "biz_station"}, {Name: "biz_meter"}, {Name: "biz_other"}}, APISpecs: []domain.ADAPISpec{{APIID: "GET /stations"}, {APIID: "POST /meters"}, {APIID: "GET /external", OwnerPBCID: "other"}}}}
	if _, _, err := p.JavaStoryCode(t.Context(), in); err == nil || !strings.Contains(err.Error(), "StoryCodegen") {
		t.Fatal(err)
	}
	for _, missing := range []string{"tenant_id", "POST /meters", "biz_meter"} {
		p.StoryCodegen = func(_ context.Context, req pipeline.Input, dir string) (pipeline.StoryCodegenResult, error) {
			if len(req.ADContract.Tables) != 2 || len(req.ADContract.APISpecs) != 2 || !strings.Contains(req.Prototype, "冻结原型") {
				t.Fatal(req.ADContract)
			}
			if _, err := os.Stat(filepath.Join(dir, "pbc.yaml")); err != nil {
				t.Fatal(err)
			}
			files := maps.Clone(req.Story.BaseCode)
			files["backend/src/main/java/pbc/StationController.java"] = `@RequestMapping("/stations") class StationController { @GetMapping public void list() {} }`
			if missing != "POST /meters" {
				files["backend/src/main/java/pbc/MeterController.java"] = `@PostMapping("/meters") public void create() {}`
			}
			first := "tenant_id"
			if missing == "tenant_id" {
				first = "id"
			}
			if missing != "biz_meter" {
				files["database/migrations/common/V002__meter.sql"] = "CREATE TABLE biz_meter (" + first + " varchar(64));"
			}
			return pipeline.StoryCodegenResult{Files: files, Test: "pbc.MeterTest.acceptance"}, nil
		}
		if _, _, err := p.JavaStoryCode(t.Context(), in); err == nil || !strings.Contains(err.Error(), missing) {
			t.Fatal(missing, err)
		}
	}
	if len(in.ADContract.Tables) != 3 || len(in.ADContract.APISpecs) != 3 {
		t.Fatal("修改了冻结契约")
	}
}
