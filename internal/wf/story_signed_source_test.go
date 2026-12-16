package wf_test

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/codegen"
	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/pipeline"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

// The fixture never records material body text, credentials, or model output.
func TestIL2GM8OriginalSignedScope(t *testing.T) {
	dir := os.Getenv("IL2GM8_ORIGINAL_DIR")
	if dir == "" {
		t.Skip("需要显式挂载经授权的只读原材料")
	}
	read := func(path string) string {
		t.Helper()
		body, err := os.ReadFile(filepath.Join(dir, path))
		if err != nil {
			t.Fatal(err)
		}
		return string(body)
	}
	backlog, prd, ad, at := read("inputs/backlog-p5735.md"), read("inputs/prd-p5735.md"), read("inputs/ad-p5735.md"), read("at-stages/AT-p5735-stage-1.md")
	proto := read("inputs/05-原型-项目视图与评审管理.html")
	if os.Getenv("IL2GM8_SPLIT") == "1" {
		backlog, at = read("inputs/backlog-split.md"), read("inputs/at-split.md")
	}
	if strings.Contains(at, codegen.JavaListFence) {
		t.Fatal("本验收要求使用无专用代码块的原始材料")
	}
	var selected domain.ParsedBacklogItem
	parsed := domain.ParseBacklogMarkdown(backlog)
	for _, candidate := range parsed.Items {
		if candidate.ID == "US-01" && candidate.Kind == "Story" {
			selected = candidate
		}
	}
	if len(parsed.Errors) != 0 || selected.ID == "" || len(selected.Accept) == 0 {
		t.Fatal("原 Backlog 未解析出所选 Story 及验收条件")
	}
	if os.Getenv("IL2GM8_SPLIT") == "1" {
		var form struct {
			Accept []string `json:"accept"`
		}
		if json.Unmarshal([]byte(read("inputs/admission.json")), &form) != nil || len(form.Accept) != 5 {
			t.Fatal("缺少五条准入条件")
		}
		selected.Accept = form.Accept
	}
	state := httptest.NewServer(newFakeState())
	t.Cleanup(state.Close)
	log := store.New(dapr.New(state.URL), "fake", "il2gm8_original_")
	pipe, err := pipeline.New(log, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	pipe.Store = artifacts.New(t.TempDir())
	const unit = "qa-signed-source"
	appendFact := func(event string, payload any) int {
		t.Helper()
		fact, err := log.Append(t.Context(), unit, event, "qa", payload)
		if err != nil {
			t.Fatal("写入隔离验收账本失败")
		}
		return fact.Seq
	}
	view := func() *store.View {
		t.Helper()
		facts, err := log.Load(t.Context(), unit)
		if err != nil {
			t.Fatal("读取隔离验收账本失败")
		}
		v, err := store.Project(unit, facts)
		if err != nil {
			t.Fatal("重放隔离验收账本失败")
		}
		return v
	}
	appendFact(store.FactPBCCreated, map[string]string{"name": "独立阶段验收"})
	digest, _, err := pipe.Store.Put([]byte(proto))
	if err != nil {
		t.Fatal("写入临时原型制品失败")
	}
	seq := appendFact(store.FactPrototypeImported, store.PrototypeImport{Digest: digest, MediaType: "text/html", FileName: "qa-input.html"})
	for _, version := range []domain.Version{
		{T: domain.PRD, MD: prd}, {T: domain.AD, MD: ad}, {T: domain.AT, MD: at},
		{T: domain.Proto, PrototypeImportSeq: seq}, {T: domain.Backlog, MD: backlog},
	} {
		version.V, version.St, version.Source = "1.0.1", domain.StAccepted, domain.SourceManualUpload
		appendFact(store.FactArtifactDrafted, version)
	}
	appendFact(store.FactItemCreated, store.Item{ID: selected.ID, PBC: unit, Title: selected.Title, Kind: "Story", Type: "feature", Mode: "fast",
		Run: "idea", St: "todo", Accept: selected.Accept, Data: selected.Data, AcceptBy: selected.AcceptBy, ComplyBy: selected.ComplyBy})
	u := wf.UnitInfo{ID: unit, Kind: "pbc"}
	frozen := wf.JavaStoryGenerationInput(u, selected.ID, view())
	rules, signed, err := codegen.JavaListPhaseRules(codegen.JavaListSources{Story: selected.ID, Accept: frozen.Accept,
		PRD: frozen.Story.PRD, AD: frozen.ADText, AT: frozen.Story.AT, Backlog: frozen.Story.Backlog})
	if err != nil || !signed || rules["R-01"] != "deny" || rules["R-02"] != "all" || rules["R-03"] != "all" {
		t.Fatal("冻结材料的会话方式或阶段授权范围不符")
	}
	t.Logf("冻结阶段范围 core=%t，限制角色拒绝清单，两种授权角色读取全量", signed)
	in := wf.StepInput{Input: wf.Input{PBC: unit, Ledger: log.Prefix(), ItemID: selected.ID, Mode: "fast", Unit: &u,
		Title: selected.Title, Type: "feature", Env: "test", RunSpecStages: true,
		OrdinaryStart: &wf.OrdinaryStart{OpID: "qa/ordinary/claim", By: "qa", AfterSeq: view().Seq}}, OpID: "qa/ordinary/artifacts"}
	act := &wf.Activities{D: wf.Deps{Log: log, Exec: pipe}}
	result, err := act.GenArtifacts(t.Context(), in)
	if err != nil {
		t.Fatal("GenArtifacts 调用失败")
	}
	if !result.OK {
		in.OpID += "/blocked"
		if _, err := act.Blocked(t.Context(), wf.BlockInput{StepInput: in, Reason: result.Detail, By: "i3-pipeline"}); err != nil {
			t.Fatal("写入隔离阻断事实失败")
		}
	}
	v := view()
	if !result.OK || len(v.Versions[domain.Code]) == 0 {
		t.Fatalf("应能从无专用块的原件生成业务清单，条件数 %d，字段数 %d，结果 %s", len(selected.Accept), len(selected.Data), result.Detail)
	}
	files := v.Versions[domain.Code][len(v.Versions[domain.Code])-1].Files
	page := files["frontend/src/stories/project.json"]
	if !strings.Contains(page, "/api/pbc02/projects") || strings.Count(page, `"label"`) != 6 || strings.Contains(files["frontend/index.html"], "visibleProjects") {
		t.Fatal("原始清单页面与接口不一致")
	}
	if len(v.Tags) != 0 || len(v.Builds) != 0 || v.Test != nil {
		t.Fatal("仅生成不得代替业务验收")
	}
	if output := os.Getenv("IL2GM8_OUTPUT"); output != "" {
		tests, err := pipe.Test(t.Context(), unit, "attempt", domain.KindPBC, files)
		if err != nil || tests.Total == 0 || tests.Pass != tests.Total {
			t.Fatalf("真实 Maven 测试失败 %d/%d %v", tests.Pass, tests.Total, err)
		}
		built, err := pipe.Build(t.Context(), unit, "attempt", domain.KindPBC, files)
		if err != nil {
			t.Fatal(err)
		}
		jar, err := pipe.Store.Get(built.Digest)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(output, "original.jar"), jar, 0600); err != nil {
			t.Fatal(err)
		}
		t.Logf("原件生成测试 %d/%d，构建 %s", tests.Pass, tests.Total, built.Digest)
	}
}
