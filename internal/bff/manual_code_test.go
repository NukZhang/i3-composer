package bff

import (
	"net/http"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 人工代码修改（US-022 / Gitee #IL0GEU）：浏览与保存的底座已存在，
// 这里补齐验收标准里尚未成立的两条——
//  1. 保存成功时记录修改者（角色）与基线、文件差异；
//  2. 新草稿让旧测试、镜像和预览状态失效，并让页面看得见「失效」。
// 判据只认账本投影与接口返回，不看页面。

// manualCodeDraft 存一版人工代码草稿，返回版本号。
// from 为提交或上一版草稿的版本号；空串表示不带基线（只有账本里还没有代码时成立）。
func manualCodeDraft(t *testing.T, h *harness, unit, from string, files map[string]string) string {
	t.Helper()
	body := map[string]any{"artifact": "code", "files": files}
	if from != "" {
		body["fromCode"] = from
	}
	resp, out := h.do(t, http.MethodPost, "/api/artifacts?pbc="+unit, body, RoleDA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("保存代码草稿应 201，实际 %d %v", resp.StatusCode, out)
	}
	v, _ := out["version"].(string)
	if v == "" {
		t.Fatalf("保存草稿应返回版本号：%v", out)
	}
	return v
}

// versionRow 从状态投影里取指定制品、指定版本号的版本。
func versionRow(t *testing.T, h *harness, unit, artifact, version string) map[string]any {
	t.Helper()
	_, st := h.do(t, http.MethodGet, "/api/state?pbc="+unit, nil, RoleBA)
	rows, ok := st["versions"].(map[string]any)[artifact].([]any)
	if !ok {
		t.Fatalf("投影里没有 %s 版本线：%v", artifact, st["versions"])
	}
	for _, row := range rows {
		ver, _ := row.(map[string]any)
		if ver["v"] == version {
			return ver
		}
	}
	t.Fatalf("投影里找不到 %s 版本 %s：%v", artifact, version, rows)
	return nil
}

func codeVersion(t *testing.T, h *harness, unit, version string) map[string]any {
	t.Helper()
	return versionRow(t, h, unit, "code", version)
}

func TestManualCodeDraftRecordsEditorBaselineAndFileChanges(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "fee")
	seedCommit(t, h.st, "fee") // 基线代码 1.0.1（无文件内容）

	first := manualCodeDraft(t, h, "fee", "1.0.1", map[string]string{"main.go": "package main\n"})
	ver := codeVersion(t, h, "fee", first)
	// 修改者记角色，不记 X worker：页面上写的是「谁改的」，会话里只有角色。
	if ver["by"] != "DA" {
		t.Fatalf("人工修改的修改者应记为 DA，实际 %v", ver["by"])
	}
	// 基线是保存时读到的版本：第一版从提交的 1.0.1 起改。
	if ver["base"] != "1.0.1" {
		t.Fatalf("第一版草稿的基线应是 1.0.1，实际 %v", ver["base"])
	}
	if got, _ := ver["changed"].([]any); len(got) != 1 || got[0] != "main.go" {
		t.Fatalf("第一版文件差异应只有新增的 main.go，实际 %v", ver["changed"])
	}

	// 第二版：改 main.go、加 internal/x.go，差异按路径列出。
	second := manualCodeDraft(t, h, "fee", first, map[string]string{
		"main.go":       "package main\n\nfunc main() {}\n",
		"internal/x.go": "package internal\n",
	})
	next := codeVersion(t, h, "fee", second)
	if next["by"] != "DA" || next["base"] != first {
		t.Fatalf("第二版应记录修改者 DA 与基线 %s：%v", first, next)
	}
	changed, _ := next["changed"].([]any)
	if len(changed) != 2 || changed[0] != "internal/x.go" || changed[1] != "main.go" {
		t.Fatalf("第二版差异应按路径列出 internal/x.go 与 main.go，实际 %v", changed)
	}
}

// 文档制品的修改者同样记角色：此前人工保存 PRD 记的是 x-ba worker，页面把
// 「谁改的」显示成团队名。上传路径一直记角色，保存路径应与它同一口径。
func TestManualDocDraftRecordsEditorRole(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "fee")
	seedCommit(t, h.st, "fee")
	resp, out := h.do(t, http.MethodPost, "/api/artifacts?pbc=fee",
		map[string]any{"artifact": "prd", "text": "# 新需求"}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("保存 PRD 应 201，实际 %d %v", resp.StatusCode, out)
	}
	ver := versionRow(t, h, "fee", "prd", out["version"].(string))
	if ver["by"] != "PA" {
		t.Fatalf("人工保存 PRD 的修改者应记为 PA，实际 %v", ver["by"])
	}
}

// 文档草稿不动代码：PRD / AD 存成草稿时，HEAD 的测试、镜像和预览仍然代表当前代码，
// 不能把它们一起判成失效——那会让人以为改了一行需求就把交付证据作废了。
func TestManualDocDraftKeepsCommittedEvidence(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "catalog")
	const commit = "1.0.1"
	const digest = "sha256:catalog-binary"
	for _, fact := range []store.PendingFact{
		{Type: store.FactArtifactDrafted, Payload: domain.Version{T: domain.Code, V: commit, At: "11-20 17:20", By: "x-fe",
			Source: "生成", St: domain.StAccepted, Files: map[string]string{"main.go": "package main\n"}}},
		{Type: store.FactCommitCreated, Payload: store.CommitCreated{
			Commit: domain.Commit{No: commit, Digest: digest}, Checks: []domain.Check{{ID: "AC-01", ST: "todo"}},
		}},
		{Type: store.FactTestRun, Payload: store.TestResult{Commit: commit, Pass: 1, Total: 1}},
		{Type: store.FactBuildSucceeded, Payload: map[string]any{"commit": commit, "digest": digest, "binary": true}},
	} {
		if _, err := h.st.Append(t.Context(), "catalog", fact.Type, "test", fact.Payload); err != nil {
			t.Fatal(err)
		}
	}
	resp, out := h.do(t, http.MethodPost, "/api/artifacts?pbc=catalog",
		map[string]any{"artifact": "prd", "text": "# 需求草稿"}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("保存 PRD 草稿应 201，实际 %d %v", resp.StatusCode, out)
	}
	_, after := h.do(t, http.MethodGet, "/api/state?pbc=catalog", nil, RoleBA)
	if _, has := after["invalidated"]; has {
		t.Fatalf("只有文档草稿时不该标注旧证据失效：%v", after["invalidated"])
	}
}

// 新草稿使旧证据失效：HEAD 的测试、镜像和预览都不再代表当前工作区。
func TestManualCodeDraftInvalidatesCommittedEvidence(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "catalog")
	const commit = "1.0.1"
	const digest = "sha256:catalog-binary"
	for _, fact := range []store.PendingFact{
		{Type: store.FactArtifactDrafted, Payload: domain.Version{T: domain.Code, V: commit, At: "11-20 17:20", By: "x-fe",
			Source: "生成", St: domain.StAccepted, Files: map[string]string{"main.go": "package main\n"}}},
		{Type: store.FactCommitCreated, Payload: store.CommitCreated{
			Commit: domain.Commit{No: commit, Digest: digest}, Checks: []domain.Check{{ID: "AC-01", ST: "todo"}},
		}},
		{Type: store.FactTestRun, Payload: store.TestResult{Commit: commit, Pass: 1, Total: 1}},
		{Type: store.FactBuildSucceeded, Payload: map[string]any{"commit": commit, "digest": digest, "binary": true}},
	} {
		if _, err := h.st.Append(t.Context(), "catalog", fact.Type, "test", fact.Payload); err != nil {
			t.Fatal(err)
		}
	}

	// 保存草稿之前：证据对 HEAD 有效，没有失效标注。
	_, before := h.do(t, http.MethodGet, "/api/state?pbc=catalog", nil, RoleBA)
	if _, has := before["invalidated"]; has {
		t.Fatalf("没有待提交草稿时不该标注失效：%v", before["invalidated"])
	}

	version := manualCodeDraft(t, h, "catalog", commit, map[string]string{"main.go": "package main\n"})
	_, after := h.do(t, http.MethodGet, "/api/state?pbc=catalog", nil, RoleBA)
	inval, ok := after["invalidated"].(map[string]any)
	if !ok {
		t.Fatalf("新草稿应标注旧证据失效：%v", after)
	}
	if inval["draft"] != version {
		t.Fatalf("失效标注应指向新草稿 %s，实际 %v", version, inval["draft"])
	}
	for _, key := range []string{"tests", "builds", "preview"} {
		if inval[key] != true {
			t.Fatalf("新草稿应使 %s 失效：%v", key, inval)
		}
	}
	if reason, _ := inval["reason"].(string); reason == "" {
		t.Fatalf("失效要给出可读理由：%v", inval)
	}
	// 预览入口不能继续拿旧镜像冒充当前工作区。
	app, ok := after["testApp"].(map[string]any)
	if !ok {
		t.Fatalf("验收状态缺少业务入口：%v", after["testApp"])
	}
	if reason, _ := app["reason"].(string); reason == "" || app["startUrl"] != nil {
		t.Fatalf("有未提交草稿时不应再给出启动入口：%v", app)
	}
}
