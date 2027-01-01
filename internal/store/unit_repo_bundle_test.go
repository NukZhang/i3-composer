package store

import (
	"encoding/json"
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
		"生成源码", "打 tag 进池", "12/12", "maven-offline", "sha256:build-digest-108",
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

func TestBuildUnitRepoFilesPreservesPerCommitTestEvidenceAndExportsTasksAndClarify(t *testing.T) {
	mustJSON := func(v any) []byte {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	facts := []Fact{
		{Seq: 1, At: "2026-12-11T01:00:00Z", Type: FactPBCCreated, Actor: "PA", Payload: mustJSON(map[string]any{"name": "项目视图"})},
		{Seq: 2, At: "2026-12-11T01:01:00Z", Type: FactItemCreated, Actor: "BA", Payload: mustJSON(Item{ID: "US-01", Title: "查看全部项目清单", Kind: "Story", Type: "feature", Mode: "fast", PBC: "pbc02", Run: "idea", St: "todo", Steps: []Step{{K: "artifacts", N: "生成源码"}}})},
		{Seq: 3, At: "2026-12-11T01:01:01Z", Type: FactItemCreated, Actor: "BA", Payload: mustJSON(Item{ID: "US-02", Title: "发起人权限过滤", Kind: "Story", Type: "feature", Mode: "fast", PBC: "pbc02", Run: "idea", St: "todo", Steps: []Step{{K: "artifacts", N: "生成源码"}}})},
		{Seq: 4, At: "2026-12-11T01:01:02Z", Type: FactItemCreated, Actor: "BA", Payload: mustJSON(Item{ID: "US-03", Title: "按部门筛选项目", Kind: "Story", Type: "feature", Mode: "fast", PBC: "pbc02", Run: "idea", St: "todo", Steps: []Step{{K: "artifacts", N: "生成源码"}}})},
		{Seq: 5, At: "2026-12-11T01:01:03Z", Type: FactItemCreated, Actor: "BA", Payload: mustJSON(Item{ID: "T-031", Title: "后端部门筛选接口", Kind: "Task", Parent: "US-03", PT: 2, Owner: "x-fe", PBC: "pbc02", Run: "verified", St: "done"})},
		{Seq: 6, At: "2026-12-11T01:01:04Z", Type: FactItemCreated, Actor: "BA", Payload: mustJSON(Item{ID: "T-032", Title: "前端部门下拉联动", Kind: "Task", Parent: "US-03", PT: 1, Owner: "x-ui", PBC: "pbc02", Run: "verified", St: "done"})},
		// US-01 交付（commit 1.0.1，1/1 scaffold）
		{Seq: 7, At: "2026-12-11T01:10:00Z", Type: FactItemRunStarted, Actor: "DA", Payload: mustJSON(map[string]any{"id": "US-01"})},
		{Seq: 8, At: "2026-12-11T01:10:10Z", Type: FactCommitCreated, Actor: "i3-pipeline", Payload: mustJSON(CommitCreated{Commit: domain.Commit{No: "1.0.1", At: "01:10"}})},
		{Seq: 9, At: "2026-12-11T01:10:20Z", Type: FactTestRun, Actor: "x-qa", Payload: mustJSON(map[string]any{"id": "US-01", "commit": "1.0.1", "pass": 1, "total": 1, "scope": "scaffold", "by": "x-qa"})},
		{Seq: 10, At: "2026-12-11T01:10:25Z", Type: FactBuildSucceeded, Actor: "x-ops", Payload: mustJSON(map[string]any{"id": "US-01", "commit": "1.0.1", "digest": "sha256:digest-101"})},
		{Seq: 11, At: "2026-12-11T01:10:30Z", Type: FactItemVerified, Actor: "i3-pipeline", Payload: mustJSON(map[string]any{"id": "US-01", "version": "1.0.1"})},
		// US-02 交付（commit 1.0.2，14/14）
		{Seq: 12, At: "2026-12-11T01:20:00Z", Type: FactItemRunStarted, Actor: "DA", Payload: mustJSON(map[string]any{"id": "US-02"})},
		{Seq: 13, At: "2026-12-11T01:20:10Z", Type: FactCommitCreated, Actor: "i3-pipeline", Payload: mustJSON(CommitCreated{Commit: domain.Commit{No: "1.0.2", At: "01:20"}})},
		{Seq: 14, At: "2026-12-11T01:20:20Z", Type: FactTestRun, Actor: "x-qa", Payload: mustJSON(map[string]any{"id": "US-02", "commit": "1.0.2", "pass": 14, "total": 14, "by": "x-qa"})},
		{Seq: 15, At: "2026-12-11T01:20:25Z", Type: FactBuildSucceeded, Actor: "x-ops", Payload: mustJSON(map[string]any{"id": "US-02", "commit": "1.0.2", "digest": "sha256:digest-102"})},
		{Seq: 16, At: "2026-12-11T01:20:30Z", Type: FactItemVerified, Actor: "i3-pipeline", Payload: mustJSON(map[string]any{"id": "US-02", "version": "1.0.2"})},
		// US-03 新直通交付（完整 Spec Kit 产出 + commit 1.0.3，15/15）
		{Seq: 17, At: "2026-12-11T01:30:00Z", Type: FactItemRunStarted, Actor: "DA", Payload: mustJSON(map[string]any{"id": "US-03"})},
		{Seq: 18, At: "2026-12-11T01:30:02Z", Type: FactItemNote, Actor: "i3-pipeline", Payload: mustJSON(ItemNote{ID: "US-03", Kind: "system", Action: "ai_specify", Stage: "specify", Text: "## 1. 业务目标\n支持按立项部门筛选。", Questions: []string{"默认是否选中全部部门？（推荐：默认全部）"}, By: "i3-pipeline"})},
		{Seq: 19, At: "2026-12-11T01:30:03Z", Type: FactItemNote, Actor: "i3-pipeline", Payload: mustJSON(ItemNote{ID: "US-03", Kind: "system", Action: "clarify_auto_resolved", Stage: "clarify", Text: "1. 默认选中全部部门。", By: "i3-pipeline"})},
		{Seq: 20, At: "2026-12-11T01:30:04Z", Type: FactItemNote, Actor: "ai:deepseek-v4.1-flash", Payload: mustJSON(ItemNote{ID: "US-03", Kind: "ai", Action: "ai_plan", Stage: "plan", Model: "deepseek-v4.1-flash", Tokens: 400, Ms: 900, Text: "## 1. 澄清决议采纳\n默认全部。\n\n## 4. 实施任务与验收清单\n- [ ] 接口支持 department 参数\n- [ ] 单测覆盖筛选组合", By: "deepseek-v4.1-flash"})},
		{Seq: 21, At: "2026-12-11T01:30:10Z", Type: FactCommitCreated, Actor: "i3-pipeline", Payload: mustJSON(CommitCreated{Commit: domain.Commit{No: "1.0.3", At: "01:30"}})},
		{Seq: 22, At: "2026-12-11T01:30:20Z", Type: FactTestRun, Actor: "x-qa", Payload: mustJSON(map[string]any{"id": "US-03", "commit": "1.0.3", "pass": 15, "total": 15, "by": "x-qa"})},
		{Seq: 23, At: "2026-12-11T01:30:25Z", Type: FactBuildSucceeded, Actor: "x-ops", Payload: mustJSON(map[string]any{"id": "US-03", "commit": "1.0.3", "digest": "sha256:digest-103"})},
		{Seq: 24, At: "2026-12-11T01:30:28Z", Type: FactItemNote, Actor: "ai:deepseek-v4.1-flash", Payload: mustJSON(ItemNote{ID: "US-03", Kind: "ai", Action: "ai_review", Stage: "review", Model: "deepseek-v4.1-flash", Tokens: 260, Ms: 750, Text: "## 1. 评审结论\n结论：通过。", By: "deepseek-v4.1-flash"})},
		{Seq: 25, At: "2026-12-11T01:30:30Z", Type: FactItemVerified, Actor: "i3-pipeline", Payload: mustJSON(map[string]any{"id": "US-03", "version": "1.0.3"})},
	}

	v, err := Project("pbc02", facts)
	if err != nil {
		t.Fatalf("Project failed: %v", err)
	}
	files := BuildUnitRepoFiles(UnitRepoBundleInput{
		ProjectName: "研发治理",
		Unit:        Unit{ID: "pbc02", Name: "项目视图"},
		View:        v,
	})

	// 1) US-01 / US-02 / US-03 各自的 audit.md 都必须命中各自提交的真实测试证据，不能再误报「判不了」。
	// 只看证据章节：五步归因表在没有模型记录时本就该写「判不了」（Gitee #IL2RJC），
	// 那不是测试证据缺失，不能与这里的断言混为一谈。
	evidence := func(md string) string {
		start := strings.Index(md, "## 4. 真实测试、构建与部署证据")
		if start < 0 {
			return ""
		}
		return md[start:]
	}
	if ev := evidence(files["specs/US-01/audit.md"]); !strings.Contains(ev, "1/1") || strings.Contains(ev, "判不了") {
		t.Fatalf("US-01 audit.md 应保留 1.0.1 的 1/1 测试证据：\n%s", files["specs/US-01/audit.md"])
	}
	if ev := evidence(files["specs/US-02/audit.md"]); !strings.Contains(ev, "14/14") || strings.Contains(ev, "判不了") {
		t.Fatalf("US-02 audit.md 应保留 1.0.2 的 14/14 测试证据：\n%s", files["specs/US-02/audit.md"])
	}
	if !strings.Contains(files["specs/US-03/audit.md"], "15/15") {
		t.Fatalf("US-03 audit.md 应保留 1.0.3 的 15/15 测试证据：\n%s", files["specs/US-03/audit.md"])
	}

	// 2) US-03 必须导出全套 6 个文件，含确定性基线 spec.md、clarify_auto_resolved、plan.md、tasks.md、review.md、audit.md
	for _, want := range []string{
		"specs/US-03/spec.md",
		"specs/US-03/clarify.md",
		"specs/US-03/plan.md",
		"specs/US-03/tasks.md",
		"specs/US-03/review.md",
		"specs/US-03/audit.md",
	} {
		if files[want] == "" {
			t.Fatalf("缺少期望导出的文件 %q", want)
		}
	}
	if !strings.Contains(files["specs/US-03/spec.md"], "确定性基线模板") {
		t.Fatalf("kind=system 的 spec.md 应显式标注确定性基线模板：\n%s", files["specs/US-03/spec.md"])
	}
	if !strings.Contains(files["specs/US-03/clarify.md"], "直通自动采纳推荐方案") {
		t.Fatalf("clarify.md 应展示 clarify_auto_resolved 决议：\n%s", files["specs/US-03/clarify.md"])
	}
	for _, substr := range []string{"T-031", "后端部门筛选接口", "T-032", "接口支持 department 参数"} {
		if !strings.Contains(files["specs/US-03/tasks.md"], substr) {
			t.Fatalf("tasks.md 缺少 %q：\n%s", substr, files["specs/US-03/tasks.md"])
		}
	}
}

func TestBuildUnitRepoFilesRendersStructuredADAndMacroAD(t *testing.T) {
	detailContract := &domain.ADContract{
		SchemaVersion: domain.ADContractSchemaVersion,
		StageScope:    domain.ADStageScopePBCDetail,
		SourceVersions: &domain.ADSourceVersions{
			BRD:        "v1.0",
			PRD:        "1.0.2",
			AT:         "1.0.1",
			MacroRunID: "adrun-macro-01",
		},
		PBCs: []domain.ADPBC{{
			ID:             "PBC-001",
			Name:           "物联接入域",
			Responsibility: "负责设备接入、遥测采集与协议适配",
			Boundary:       "不负责资产台账主数据维护",
		}},
		Aggregates: []domain.ADAggregate{{
			ID:       "AGG-001",
			PBCID:    "PBC-001",
			Name:     "接入通道聚合",
			Root:     "GatewayChannel",
			Commands: []domain.ADCommand{{ID: "CMD-001", Name: "注册通道"}},
			DomainEvents: []domain.ADDomainEvent{{
				ID:    "EV-001",
				Name:  "通道已上线",
				Topic: "iot.channel.online",
			}},
		}},
		Tables: []domain.ADTable{{
			ID:    "TBL-001",
			PBCID: "PBC-001",
			Name:  "iot_gateway_channel",
			Columns: []domain.ADColumn{
				{Name: "id", Type: "BIGINT", PrimaryKey: true, Nullable: false},
				{Name: "device_code", Type: "VARCHAR(64)", Nullable: false},
			},
		}},
		APIs: []domain.ADAPI{{
			ID:            "API-001",
			ProviderPBCID: "PBC-001",
			Direction:     "north_south",
			Name:          "注册设备通道",
			Method:        "POST",
			Path:          "/api/iot/channels",
		}},
		Events: []domain.ADEvent{{
			ID:            "EV-001",
			ProducerPBCID: "PBC-001",
			Direction:     "pub",
			Name:          "通道已上线",
			Topic:         "iot.channel.online",
		}},
	}
	macroRun := &ADDesignRunView{
		Run: domain.ADDesignRun{
			RunID:      "adrun-macro-01",
			ProjectID:  "pb77f",
			Mode:       domain.ADDesignModeMacro,
			BRDVersion: "v1.0",
			Model:      "claude-sonnet",
		},
		State:      domain.ADDesignStateDone,
		FinishedAt: "2026-04-20T10:00:00Z",
		Design: &domain.ADContract{
			SchemaVersion: domain.ADContractSchemaVersion,
			StageScope:    domain.ADStageScopeMacroSkeleton,
			PBCs:          detailContract.PBCs,
		},
	}

	// 1) 存量结构化详细 AD（MD 为空）+ 项目宏观 AD：自动生成 docs/ad.md、docs/ad-contract.json、docs/project-ad.md
	in := UnitRepoBundleInput{
		ProjectName:    "GinSpace 平台",
		Unit:           Unit{ID: "pbc-iot", Name: "物联接入域", Code: "PBC-IOT", Proj: "pb77f"},
		ProjectMacroAD: macroRun,
		View: &View{
			PBC:  "pbc-iot",
			Name: "物联接入域",
			Versions: map[domain.Artifact][]domain.Version{
				domain.AD: {{
					T:          domain.AD,
					V:          "1.0.2",
					St:         domain.StDraft,
					By:         "x-architect",
					At:         "2026-04-20T10:05:00Z",
					MD:         "",
					Structured: detailContract,
				}},
			},
		},
	}
	files := BuildUnitRepoFiles(in)
	filesAgain := BuildUnitRepoFiles(in)
	if !maps.Equal(files, filesAgain) {
		t.Fatal("BuildUnitRepoFiles must be deterministic for structured AD fallback")
	}
	for _, want := range []string{"docs/ad.md", "docs/ad-contract.json", "docs/project-ad.md", "README.md"} {
		if strings.TrimSpace(files[want]) == "" {
			t.Fatalf("missing expected file %q", want)
		}
	}
	if !domain.IsGeneratedADMarkdown(files["docs/ad.md"]) {
		t.Fatalf("docs/ad.md should carry generated marker header:\n%s", files["docs/ad.md"][:min(200, len(files["docs/ad.md"]))])
	}
	for _, substr := range []string{"物联接入域", "iot_gateway_channel", "/api/iot/channels", "iot.channel.online", "erDiagram"} {
		if !strings.Contains(files["docs/ad.md"], substr) {
			t.Fatalf("docs/ad.md missing %q", substr)
		}
	}
	if !strings.Contains(files["docs/ad-contract.json"], `"iot_gateway_channel"`) {
		t.Fatalf("docs/ad-contract.json missing expected table content")
	}
	if !strings.Contains(files["docs/project-ad.md"], "adrun-macro-01") || !strings.Contains(files["docs/project-ad.md"], "flowchart LR") {
		t.Fatalf("docs/project-ad.md missing macro details:\n%s", files["docs/project-ad.md"])
	}
	readme := files["README.md"]
	if !strings.Contains(readme, "Ginloop") || strings.Contains(readme, "i3 Composer") {
		t.Fatalf("README.md should use Ginloop branding without i3 Composer:\n%s", readme)
	}
	for _, ref := range []string{"docs/ad.md", "docs/ad-contract.json", "docs/project-ad.md"} {
		if !strings.Contains(readme, ref) {
			t.Fatalf("README.md should index %q:\n%s", ref, readme)
		}
	}

	// 2) macro_skeleton 骨架版本不产出 docs/ad.md 与 docs/ad-contract.json，但仍产出项目宏观 docs/project-ad.md
	skeletonContract := &domain.ADContract{
		SchemaVersion: domain.ADContractSchemaVersion,
		StageScope:    domain.ADStageScopeMacroSkeleton,
		PBCs:          detailContract.PBCs,
	}
	skelFiles := BuildUnitRepoFiles(UnitRepoBundleInput{
		ProjectName:    "GinSpace 平台",
		Unit:           Unit{ID: "pbc-skel", Name: "待细化域", Proj: "pb77f"},
		ProjectMacroAD: macroRun,
		View: &View{
			PBC: "pbc-skel",
			Versions: map[domain.Artifact][]domain.Version{
				domain.AD: {{T: domain.AD, V: "1.0.1", St: domain.StDraft, MD: "", Structured: skeletonContract}},
			},
		},
	})
	if _, ok := skelFiles["docs/ad.md"]; ok {
		t.Fatal("macro_skeleton should not emit docs/ad.md")
	}
	if _, ok := skelFiles["docs/ad-contract.json"]; ok {
		t.Fatal("macro_skeleton should not emit docs/ad-contract.json")
	}
	if strings.TrimSpace(skelFiles["docs/project-ad.md"]) == "" {
		t.Fatal("macro_skeleton unit should still include docs/project-ad.md when project macro AD exists")
	}
}

func TestUnitRepoBundleCleanDelivery(t *testing.T) {
	in := UnitRepoBundleInput{View: &View{Items: map[string]*Item{"US": {ID: "US", Run: "done"}}, Versions: map[domain.Artifact][]domain.Version{domain.Code: {{Files: map[string]string{"app.go": "ok", ".i3-state/data": "private", ".env": "private", "specs/source/audit.md": "private", ".env.example": "sample"}}}}}}
	if _, ok := BuildUnitRepoFiles(in)["specs/US/audit.md"]; !ok {
		t.Fatal("旧导出应保留审计")
	}
	in.CleanDelivery = true
	files := BuildUnitRepoFiles(in)
	if files["app.go"] != "ok" || files[".env.example"] != "sample" || len(files) != 3 || strings.Contains(files["README.md"], "audit.md") {
		t.Fatal(files)
	}
}
