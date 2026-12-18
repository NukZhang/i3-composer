package wf_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

// 未授权时生成必须被拒绝（PR !233 复核缺陷二）。
//
// 这一组走的是真实的 GenArtifacts 入口：置空 ADContract 再回退 AD 正文继续生成，
// 用例必须红。三条口径：
//   - 严格口径（出现过授权/撤销事实）且当前未撤销授权 → 拒绝，code 原样带出；
//   - 编辑造成内容变更 → 同样拒绝，code=AD_AUTHORIZATION_CONTENT_CHANGED；
//   - 迁移口径（没有任何授权/撤销事实）→ 照旧生成。

// authLedger 造一本带单元登记的账本，并落一版已确认的 AD。
func authLedger(t *testing.T, pbc, md, adVersion string) (*store.Store, *httptest.Server) {
	t.Helper()
	ds := httptest.NewServer(newFakeState())
	t.Cleanup(ds.Close)
	log := store.New(dapr.New(ds.URL), "fake")
	ctx := t.Context()
	if err := log.Ensure(ctx, "units"); err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(ctx, "units", store.FactUnitCreated, "PA", map[string]any{
		"id": pbc, "name": pbc, "kind": "pbc",
	}); err != nil {
		t.Fatal(err)
	}
	if err := log.Ensure(ctx, pbc); err != nil {
		t.Fatal(err)
	}
	c, _ := domain.ExtractADStructure(md, adVersion)
	c.Confirmed, c.ConfirmedBy, c.ConfirmedAt, c.ExtractedFrom = true, "PO", "12-18 10:00", adVersion
	if _, err := log.Append(ctx, pbc, store.FactArtifactDrafted, "x-architect", domain.Version{
		T: domain.AD, V: adVersion, At: "12-18 10:00", By: "x-architect", Source: domain.SourceManual,
		St: domain.StDraft, MD: md, Structured: &c,
	}); err != nil {
		t.Fatal(err)
	}
	return log, ds
}

const authLedgerMD = "# 技术设计\n\n## 接口\n\n| 方法 | 路径 | 说明 | 入参 | 出参 |\n|---|---|---|---|---|\n" +
	"| GET | `/api/auth/fees` | 列表 | account | id |\n\n## 数据模型\n\n| 实体 | 字段 |\n|---|---|\n| 账单 | id:bigint* |\n"

// authStageInput 造一次普通交付的生成步骤输入。
func authStageInput(pbc string) wf.StepInput {
	unit := wf.UnitInfo{ID: pbc, Name: pbc, Kind: "pbc"}
	return wf.StepInput{
		Input: wf.Input{ItemID: "US-01", PBC: pbc, Title: "账单列表", Type: "new", Unit: &unit},
		Step:  0, OpID: "op/artifacts",
	}
}

// TestGenArtifactsRefusesWhenAuthorizationRevoked 是缺陷二的用例：撤销之后生成被拒。
func TestGenArtifactsRefusesWhenAuthorizationRevoked(t *testing.T) {
	const pbc = "auth-refuse"
	log, _ := authLedger(t, pbc, authLedgerMD, "1.0.1")
	ctx := context.Background()
	facts, err := log.Load(ctx, pbc)
	if err != nil {
		t.Fatal(err)
	}
	v, err := store.Project(pbc, facts)
	if err != nil {
		t.Fatal(err)
	}
	ad, _ := domain.ADVersionOf(v.Versions[domain.AD], "1.0.1")
	grant, issues := domain.NewADAuthorization(pbc, ad, nil, "PO", "12-18 10:05", "", "", 0)
	if len(issues) != 0 {
		t.Fatalf("构造授权失败：%+v", issues)
	}
	rev := domain.NewADAuthorizationRevocation(pbc, grant, "PO", "12-18 11:00", domain.ADRevokeReasonManual, false)
	for _, f := range []struct {
		typ     string
		payload any
	}{{store.FactADAuthorizationGranted, grant}, {store.FactADAuthorizationRevoked, rev}} {
		if _, err := log.Append(ctx, pbc, f.typ, "PO", f.payload); err != nil {
			t.Fatal(err)
		}
	}

	// 只要一个 Code 执行器就够：拒绝发生在调用它之前。
	exec := &authRecordingExec{}
	acts := &wf.Activities{D: wf.Deps{Log: log, Exec: exec}}
	in := authStageInput(pbc)
	res, err := acts.GenArtifacts(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if res.OK {
		t.Fatalf("撤销授权后生成必须被拒，实际成功：%+v", res)
	}
	if !strings.Contains(res.Detail, domain.CodeADAuthorizationRequired) {
		t.Fatalf("拒绝要带出稳定 code：%q", res.Detail)
	}
	if exec.calls > 0 {
		t.Fatalf("拒绝之后不该调用生成器：%d 次", exec.calls)
	}
	// 不产出任何制品：账本上只剩那一版 AD 与两条授权事实。
	after, err := log.Load(ctx, pbc)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range after {
		if f.Type != store.FactArtifactDrafted {
			continue
		}
		var ver domain.Version
		if err := json.Unmarshal(f.Payload, &ver); err != nil {
			t.Fatal(err)
		}
		if ver.T != domain.AD {
			t.Fatalf("拒绝生成不该落任何制品，实际落了 %s：%s", ver.T, f.Payload)
		}
	}
}

// TestGenArtifactsRefusesWhenAuthorizationContentChanged：编辑之后内容变更，生成被拒。
func TestGenArtifactsRefusesWhenAuthorizationContentChanged(t *testing.T) {
	const pbc = "auth-changed"
	log, _ := authLedger(t, pbc, authLedgerMD, "1.0.1")
	ctx := context.Background()
	facts, _ := log.Load(ctx, pbc)
	v, _ := store.Project(pbc, facts)
	ad, _ := domain.ADVersionOf(v.Versions[domain.AD], "1.0.1")
	grant, issues := domain.NewADAuthorization(pbc, ad, nil, "PO", "12-18 10:05", "", "", 0)
	if len(issues) != 0 {
		t.Fatalf("构造授权失败：%+v", issues)
	}
	if _, err := log.Append(ctx, pbc, store.FactADAuthorizationGranted, "PO", grant); err != nil {
		t.Fatal(err)
	}
	// 同一版本号下把结构换掉：授权摘要对不上。
	changed, _ := domain.ExtractADStructure(strings.Replace(authLedgerMD, "/api/auth/fees", "/api/auth/bills", 1), "1.0.1")
	changed.Confirmed, changed.ConfirmedBy, changed.ConfirmedAt, changed.ExtractedFrom = true, "PO", "12-18 12:00", "1.0.1"
	if _, err := log.Append(ctx, pbc, store.FactArtifactDrafted, "PA", domain.Version{
		T: domain.AD, V: "1.0.1", At: "12-18 12:00", By: "PA", Source: domain.SourceManual,
		St: domain.StDraft, MD: authLedgerMD, Structured: &changed,
	}); err != nil {
		t.Fatal(err)
	}
	exec := &authRecordingExec{}
	acts := &wf.Activities{D: wf.Deps{Log: log, Exec: exec}}
	res, err := acts.GenArtifacts(ctx, authStageInput(pbc))
	if err != nil {
		t.Fatal(err)
	}
	if res.OK || !strings.Contains(res.Detail, domain.CodeADAuthorizationContentChanged) {
		t.Fatalf("内容变更后生成必须被拒并带出 code：%+v", res)
	}
	if exec.calls > 0 {
		t.Fatalf("拒绝之后不该调用生成器：%d 次", exec.calls)
	}
}

// TestGenArtifactsAllowsLegacyUnitWithoutAuthorizationFacts：迁移口径照旧生成。
func TestGenArtifactsAllowsLegacyUnitWithoutAuthorizationFacts(t *testing.T) {
	const pbc = "auth-legacy"
	log, _ := authLedger(t, pbc, authLedgerMD, "1.0.1")
	exec := &authRecordingExec{}
	acts := &wf.Activities{D: wf.Deps{Log: log, Exec: exec}}
	res, err := acts.GenArtifacts(context.Background(), authStageInput(pbc))
	if err != nil {
		t.Fatal(err)
	}
	if !res.OK {
		t.Fatalf("没有任何授权事实的旧单元不该被拦：%+v", res)
	}
	if exec.calls == 0 {
		t.Fatal("迁移口径下应真的调用生成器")
	}
}

// authRecordingExec 只数调用次数：拒绝发生在调用之前，次数即证据。
type authRecordingExec struct{ calls int }

func (e *authRecordingExec) Doc(context.Context, wf.GenerationInput, domain.Artifact) (string, error) {
	e.calls++
	return "# doc", nil
}

func (e *authRecordingExec) Code(context.Context, wf.GenerationInput) (map[string]string, error) {
	e.calls++
	return map[string]string{"main.go": "package main\n"}, nil
}

func (e *authRecordingExec) Acceptances(context.Context, wf.UnitInfo, string, string) []domain.Check {
	return nil
}

func (e *authRecordingExec) Test(context.Context, string, string, domain.UnitKind, map[string]string, ...*domain.ExecutionPlan) (wf.TestOut, error) {
	return wf.TestOut{Pass: 1, Total: 1}, nil
}

func (e *authRecordingExec) Build(context.Context, string, string, domain.UnitKind, map[string]string, ...*domain.ExecutionPlan) (wf.BuildOut, error) {
	return wf.BuildOut{Digest: "sha256:x"}, nil
}

func (e *authRecordingExec) Deploy(context.Context, string, string, string, string, bool, ...*domain.ExecutionPlan) (wf.DeployResult, error) {
	return wf.DeployResult{URL: "http://127.0.0.1:1", Health: "ok"}, nil
}
