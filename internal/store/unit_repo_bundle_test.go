package store

import (
	"maps"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
)

func TestBuildUnitRepoFilesIncludesDocsPrototypeAndSource(t *testing.T) {
	v := &View{
		PBC:  "pbc-demo",
		Name: "智慧监管平台",
		Versions: map[domain.Artifact][]domain.Version{
			domain.PRD:     {{T: domain.PRD, V: "1.0.1", MD: "# PRD 正文"}},
			domain.AD:      {{T: domain.AD, V: "1.0.1", MD: "# AD 架构设计"}},
			domain.AT:      {{T: domain.AT, V: "1.0.2", MD: "# AT 验收用例"}},
			domain.Backlog: {{T: domain.Backlog, V: "1.0.1", MD: "# Backlog"}},
			domain.Proto:   {{T: domain.Proto, V: "1.0.1", MD: "# 原型说明", PrototypeImportSeq: 9}},
			domain.Code: {{
				T: domain.Code,
				V: "1.0.8",
				Files: map[string]string{
					"backend/pom.xml":       "<project/>",
					"frontend/index.html":   "<html>ok</html>",
					"../outside-should-drop": "nope",
				},
			}},
		},
		Commits: []domain.Commit{{No: "1.0.8", Tag: "v1.0.3", Tree: domain.Tree{domain.Code: "1.0.8"}}},
		ProtoImports: []PrototypeImport{{
			Seq:       9,
			FileName:  "prototype.html",
			MediaType: "text/html",
			Digest:    "sha256:abc",
			Size:      22,
		}},
	}
	files := BuildUnitRepoFiles(UnitRepoBundleInput{
		ProjectName: "国资监管平台",
		Unit:        Unit{ID: "pbc-demo", Name: "智慧监管平台", Code: "PBC-DEMO", Proj: "pb34f"},
		BRD:         &BRDView{V: "v0.3", Text: "# BRD 需求说明书"},
		View:        v,
		ReadPrototype: func(meta PrototypeImport) ([]byte, error) {
			return []byte("<!doctype html><h1>原型</h1>"), nil
		},
	})
	for _, want := range []string{
		"README.md",
		"docs/brd.md",
		"docs/prd.md",
		"docs/ad.md",
		"docs/at.md",
		"docs/backlog.md",
		"prototype/proto.md",
		"prototype/prototype.html",
		"backend/pom.xml",
		"frontend/index.html",
	} {
		if files[want] == "" {
			t.Fatalf("missing expected repo file %q in %v", want, files)
		}
	}
	if _, bad := files["../outside-should-drop"]; bad {
		t.Fatal("path traversal file must not be included")
	}
}

func TestProjectUnitsReplaysUnitRepoBound(t *testing.T) {
	facts := []Fact{
		{Seq: 1, Type: FactUnitCreated, Payload: mustJSON(Unit{ID: "svc", Name: "服务单元", Kind: "pbc", Proj: "p1"})},
		{Seq: 2, Type: FactUnitRepoBound, Payload: mustJSON(map[string]any{
			"id": "svc",
			"repo": UnitRepoBinding{
				Provider: "gitlab",
				BaseURL:  "http://49.233.223.86:8929",
				Repo:     "i3-products/svc",
				WebURL:   "http://49.233.223.86:8929/i3-products/svc",
				Branch:   "main",
				Managed:  true,
			},
		})},
	}
	uv, err := ProjectUnits(facts)
	if err != nil {
		t.Fatal(err)
	}
	if len(uv.Units) != 1 || uv.Units[0].Repo == nil || uv.Units[0].Repo.Repo != "i3-products/svc" || !uv.Units[0].Repo.Managed {
		t.Fatalf("unexpected units projection: %+v", uv.Units)
	}
}

func TestBuildUnitRepoFilesExportsItemSpecsAndAudit(t *testing.T) {
	steps := StepPlan("sit")
	steps[0].St, steps[0].At = "done", "12-10 10:01"
	steps[1].St, steps[1].At = "done", "12-10 10:02"
	steps[2].St, steps[2].At = "done", "12-10 10:03"
	steps[3].St, steps[3].At = "done", "12-10 10:04"
	steps[4].St, steps[4].At = "done", "12-10 10:05"
	steps[5].St, steps[5].At = "done", "12-10 10:06"

	v := &View{
		PBC:  "pbc-demo",
		Name: "智慧监管平台",
		Commits: []domain.Commit{
			{No: "1.0.8", Tag: "v1.0.3", Digest: "sha256:build-digest-108"},
		},
		Builds: map[string]string{
			"1.0.8": "sha256:build-digest-108",
		},
		Test: &TestResult{
			ItemID:  "US-01",
			Commit:  "1.0.8",
			Pass:    12,
			Total:   12,
			Sandbox: "maven-offline",
			Scope:   "unit+mockmvc",
			At:      "12-10 10:04",
			By:      "i3-pipeline",
		},
		Deploys: []Deploy{
			{
				ID:     "US-01",
				Tag:    "v1.0.3",
				Commit: "1.0.8",
				URL:    "http://127.0.0.1:18080",
				Env:    "sit",
				Status: "running",
				At:     "12-10 10:10",
				By:     "OA",
			},
		},
		Items: map[string]*Item{
			// 从未碰过的待办 Task 不应生成垃圾目录
			"T-011": {ID: "T-011", Title: "未启动子任务", Kind: "Task", St: "todo", Run: "idea", PBC: "pbc-demo"},
			"T-012": {ID: "T-012", Title: "空状态待办任务", Kind: "Task", St: "todo", Run: "", PBC: "pbc-demo"},
			// 完整 Spec Kit 闭环 + 真实执行证据的 Story
			"US-01": {
				ID:       "US-01",
				Title:    "投资六表元数据建模",
				Kind:     "Story",
				Type:     "feature",
				St:       "done",
				Run:      "tagged",
				Owner:    "BA",
				PBC:      "pbc-demo",
				Version:  "1.0.8",
				Tag:      "v1.0.3",
				URL:      "http://127.0.0.1:18080",
				Accept:   []string{"幂等建表并通过 MockMvc 查库断言"},
				Data:     []string{"dm8.fg_01_invest", "dm8.fg_02_partner"},
				AcceptBy: "BA 业务",
				ComplyBy: "SA 系统",
				Admit: &AdmitInfo{
					St:      "admitted",
					Waivers: []string{"历史基线已确认"},
					By:      "PA",
					At:      "12-10 09:55",
				},
				Steps: steps,
				Notes: []ItemNote{
					{
						ID:        "US-01",
						Kind:      "ai",
						Action:    "ai_specify",
						Stage:     "specify",
						Text:      "## 1. 旧版规格草稿",
						Questions: []string{"旧问题 1"},
						Model:     "deepseek-v4.1-flash",
						Tokens:    100,
						Ms:        500,
						By:        "deepseek-v4.1-flash",
						At:        "12-10 09:30",
					},
					{
						ID:        "US-01",
						Kind:      "ai",
						Action:    "ai_specify",
						Stage:     "specify",
						Text:      "## 1. 最新业务目标\n基于 DM8 与 H2 建表。",
						Questions: []string{"持股比例是否允许小于 100%？", "阈值是否首版固定？"},
						Model:     "deepseek-v4.1-flash",
						Tokens:    321,
						Ms:        1280,
						RequestID: "req-spec-2",
						By:        "deepseek-v4.1-flash",
						At:        "12-10 09:40",
					},
					{
						ID:     "US-01",
						Kind:   "user",
						Action: "clarify_answer",
						Stage:  "clarify",
						Text:   "1. 允许小于 100% 并提示；2. 首版固定阈值。",
						By:     "BA",
						At:     "12-10 09:45",
					},
					{
						ID:        "US-01",
						Kind:      "ai",
						Action:    "ai_plan",
						Stage:     "plan",
						Text:      "## 1. 澄清决议采纳\n采用 Spring Boot 3 三层 JDBC 落库。",
						Model:     "deepseek-v4.1-flash",
						Tokens:    456,
						Ms:        1600,
						By:        "deepseek-v4.1-flash",
						At:        "12-10 09:50",
					},
					{
						ID:        "US-01",
						Kind:      "ai",
						Action:    "ai_review",
						Stage:     "review",
						Text:      "## 1. 评审结论\n结论：通过（可进入 AT 验收打 tag 与 SIT 部署）",
						Model:     "deepseek-v4.1-flash",
						Tokens:    389,
						Ms:        1420,
						By:        "deepseek-v4.1-flash",
						At:        "12-10 10:05",
					},
				},
			},
			// 无 AI 笔记但已跑过执行（failed）的 Story：仅生成 audit.md，且不误报 US-01 的测试数字
			"US-02": {
				ID:           "US-02",
				Title:        "失败回溯示例",
				Kind:         "Story",
				Type:         "defect",
				St:           "doing",
				Run:          "failed",
				Owner:        "DA",
				PBC:          "pbc-demo",
				Failed:       "编译失败",
				FailedStatus: "FAILED",
			},
		},
	}

	in := UnitRepoBundleInput{
		ProjectName: "国资监管平台",
		Unit:        Unit{ID: "pbc-demo", Name: "智慧监管平台", Code: "PBC-DEMO", Proj: "pb34f"},
		View:        v,
	}
	files := BuildUnitRepoFiles(in)
	filesAgain := BuildUnitRepoFiles(in)
	if !maps.Equal(files, filesAgain) {
		t.Fatal("BuildUnitRepoFiles output must be deterministic across calls")
	}

	// 1) 未触碰的 Task 不应生成目录
	for p := range files {
		if strings.HasPrefix(p, "specs/T-011/") || strings.HasPrefix(p, "specs/T-012/") {
			t.Fatalf("untouched todo task should not generate specs file: %s", p)
		}
	}

	// 2) US-01 应生成 spec.md / clarify.md / plan.md / review.md / audit.md
	for _, want := range []string{
		"specs/US-01/spec.md",
		"specs/US-01/clarify.md",
		"specs/US-01/plan.md",
		"specs/US-01/review.md",
		"specs/US-01/audit.md",
	} {
		if files[want] == "" {
			t.Fatalf("missing expected spec file %q", want)
		}
	}
	// spec.md 取最新一轮 ai_specify 并含元信息头部
	for _, substr := range []string{"US-01", "投资六表元数据建模", "deepseek-v4.1-flash", "321", "1280 ms", "12-10 09:40", "最新业务目标"} {
		if !strings.Contains(files["specs/US-01/spec.md"], substr) {
			t.Fatalf("specs/US-01/spec.md missing %q:\n%s", substr, files["specs/US-01/spec.md"])
		}
	}
	if strings.Contains(files["specs/US-01/spec.md"], "旧版规格草稿") {
		t.Fatalf("specs/US-01/spec.md should use latest ai_specify note, got:\n%s", files["specs/US-01/spec.md"])
	}
	// clarify.md 汇总问题与人工决策时间线
	for _, substr := range []string{"持股比例是否允许小于 100%", "首版固定阈值", "12-10 09:45", "BA", "允许小于 100% 并提示"} {
		if !strings.Contains(files["specs/US-01/clarify.md"], substr) {
			t.Fatalf("specs/US-01/clarify.md missing %q:\n%s", substr, files["specs/US-01/clarify.md"])
		}
	}
	// plan.md 与 review.md
	if !strings.Contains(files["specs/US-01/plan.md"], "Spring Boot 3 三层 JDBC") || !strings.Contains(files["specs/US-01/plan.md"], "456") {
		t.Fatalf("unexpected plan.md:\n%s", files["specs/US-01/plan.md"])
	}
	if !strings.Contains(files["specs/US-01/review.md"], "结论：通过") || !strings.Contains(files["specs/US-01/review.md"], "389") {
		t.Fatalf("unexpected review.md:\n%s", files["specs/US-01/review.md"])
	}
	// audit.md 包含基本信息、准入、6 步链路、真实测试/构建/部署证据与交互时间线
	for _, substr := range []string{
		"US-01", "1.0.8", "v1.0.3", "admitted", "dm8.fg_01_invest", "BA 业务", "SA 系统",
		"生成制品", "打 tag 进池", "12/12", "maven-offline", "sha256:build-digest-108",
		"http://127.0.0.1:18080", "ai_specify", "clarify_answer", "ai_plan", "ai_review",
	} {
		if !strings.Contains(files["specs/US-01/audit.md"], substr) {
			t.Fatalf("specs/US-01/audit.md missing %q:\n%s", substr, files["specs/US-01/audit.md"])
		}
	}

	// 3) US-02 仅生成 audit.md，且缺少测试证据时明确写「判不了」
	if files["specs/US-02/audit.md"] == "" {
		t.Fatal("expected specs/US-02/audit.md for failed item")
	}
	for _, unexpected := range []string{"specs/US-02/spec.md", "specs/US-02/clarify.md", "specs/US-02/plan.md", "specs/US-02/review.md"} {
		if _, exists := files[unexpected]; exists {
			t.Fatalf("unexpected file %q for item without AI/clarify notes", unexpected)
		}
	}
	if !strings.Contains(files["specs/US-02/audit.md"], "编译失败") || !strings.Contains(files["specs/US-02/audit.md"], "判不了") {
		t.Fatalf("unexpected US-02 audit.md:\n%s", files["specs/US-02/audit.md"])
	}

	// 4) README.md 新增「Spec 过程与审计目录（`specs/`）」章节并稳定列出 US-01 与 US-02
	readme := files["README.md"]
	if !strings.Contains(readme, "## Spec 过程与审计目录（`specs/`）") {
		t.Fatalf("README.md missing specs section:\n%s", readme)
	}
	idx1 := strings.Index(readme, "`specs/US-01/`")
	idx2 := strings.Index(readme, "`specs/US-02/`")
	if idx1 < 0 || idx2 < 0 || idx1 > idx2 {
		t.Fatalf("README.md should list specs/US-01/ before specs/US-02/:\n%s", readme)
	}
}
