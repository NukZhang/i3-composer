package wf

import (
	"encoding/json"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 构建锁定授权快照（Gitee #IL48ZS T6）。
//
// 这一组钉住四件事，每条都是「旧行为会读错、新行为必须读对」：
//   - 授权之后又编辑出一版未授权的 AD，生成仍读被授权那一版（不是最新版）；
//   - 编辑使授权内容失效（摘要对不上）后，生成不再用它；
//   - 撤销授权后生成读不到契约；
//   - 没有任何授权事实的旧单元走迁移口径，并在输入里带 legacyAuthorization。

// authSnapshotView 造一份带两版 AD 的账本视图：first 已确认并授权，second 未授权。
func authSnapshotView(t *testing.T, unit string) (*store.View, domain.Version, domain.Version) {
	t.Helper()
	md := "## 接口\n| 方法 | 路径 | 说明 |\n|---|---|---|\n| GET | `/api/x` | 列表 |\n"
	first, _ := domain.ExtractADStructure(md, "1.0.1")
	first.Confirmed, first.ConfirmedBy, first.ConfirmedAt = true, "PO", "12-18 10:00"
	first.ExtractedFrom = "1.0.1"
	second, _ := domain.ExtractADStructure(md, "1.0.2")
	second.APIs = append(second.APIs, domain.ADAPI{Method: "POST", Path: "/api/x/extra", Response: "id"})
	second.Confirmed, second.ConfirmedBy, second.ConfirmedAt = true, "PO", "12-18 12:00"
	second.ExtractedFrom = "1.0.2"
	v1 := domain.Version{T: domain.AD, V: "1.0.1", MD: md, St: domain.StDraft, Structured: &first}
	v2 := domain.Version{T: domain.AD, V: "1.0.2", MD: md, St: domain.StDraft, Structured: &second}
	view := &store.View{
		PBC: unit, Versions: map[domain.Artifact][]domain.Version{domain.AD: {v1, v2}},
		Items: map[string]*store.Item{},
	}
	return view, v1, v2
}

// TestGenerationInputUsesAuthorizedVersionNotLatest 是第一条反证的上位用例：
// 授权 1.0.1、随后又有 1.0.2，生成必须读 1.0.1。
func TestGenerationInputUsesAuthorizedVersionNotLatest(t *testing.T) {
	view, v1, _ := authSnapshotView(t, "x")
	grant, issues := domain.NewADAuthorization("x", v1, nil, "PO", "12-18 10:05", "model-a", "spec-a", 0)
	if len(issues) != 0 {
		t.Fatalf("构造授权失败：%+v", issues)
	}
	facts := []store.Fact{grantFact(t, 3, grant)}
	view = viewWithAuth(t, view, facts)

	in := generationInput(UnitInfo{ID: "x", Kind: "pbc"}, Input{ItemID: "US-01", PBC: "x"}, view)
	if in.ADVersion != "1.0.1" {
		t.Fatalf("生成输入要读被授权的那一版，实际 %q", in.ADVersion)
	}
	if in.ADContract == nil {
		t.Fatal("已授权的契约应进入生成输入")
	}
	for _, a := range in.ADContract.APIs {
		if a.Path == "/api/x/extra" {
			t.Fatalf("生成输入混进了未授权版本的内容：%+v", in.ADContract.APIs)
		}
	}
	if in.ADAuthorization == nil || !in.ADAuthorization.Authorized || in.ADAuthorization.ADVersion != "1.0.1" {
		t.Fatalf("生成输入要带授权结论：%+v", in.ADAuthorization)
	}
	if in.LegacyAuthorization {
		t.Fatal("有授权事实时不该标 legacy")
	}
	ref := domain.ContractRefWithAuthorization("x", in.ADContract, in.ADVersion, in.ADAuthorization)
	if ref == nil || ref.V != "1.0.1" || ref.GrantID != grant.GrantID || ref.Digest == "" {
		t.Fatalf("契约引用要锁定授权的版本、GrantID 与摘要：%+v", ref)
	}
}

// TestGenerationInputRejectsRevokedOrChangedAuthorization：撤销后与内容变更后都不能生成。
func TestGenerationInputRejectsRevokedOrChangedAuthorization(t *testing.T) {
	view, v1, _ := authSnapshotView(t, "x")
	grant, _ := domain.NewADAuthorization("x", v1, nil, "PO", "12-18 10:05", "", "", 0)

	// 撤销：读不到契约，而且**生成必须被拒绝**——不是置空后回退 AD 正文继续跑。
	revoked := domain.NewADAuthorizationRevocation("x", grant, "PO", "12-18 11:00", domain.ADRevokeReasonManual, false)
	view = viewWithAuth(t, view, []store.Fact{grantFact(t, 3, grant), revokeFact(t, 4, revoked)})
	in := generationInput(UnitInfo{ID: "x", Kind: "pbc"}, Input{ItemID: "US-01", PBC: "x"}, view)
	if in.ADContract != nil {
		t.Fatalf("撤销授权后不该再拿契约生成：%+v", in.ADContract)
	}
	if in.ADAuthorization == nil || in.ADAuthorization.Authorized ||
		in.ADAuthorization.Code != domain.CodeADAuthorizationRequired {
		t.Fatalf("输入要说明为什么未授权：%+v", in.ADAuthorization)
	}
	if in.ADStructure == nil || in.ADStructure.Authority != domain.ADAuthorityMarkdown {
		t.Fatalf("未授权时应回退 Markdown：%+v", in.ADStructure)
	}
	if in.AuthorizationBlock == nil || in.AuthorizationBlock.Code != domain.CodeADAuthorizationRequired {
		t.Fatalf("严格口径未授权时生成必须被阻断：%+v", in.AuthorizationBlock)
	}

	// 内容变更：授权指向的版本还在，但结构被改过，摘要对不上。
	changed, _ := domain.ExtractADStructure("## 接口\n| 方法 | 路径 | 说明 |\n|---|---|---|\n| GET | `/api/y` | 改过 |\n", "1.0.1")
	changed.Confirmed, changed.ConfirmedBy, changed.ConfirmedAt = true, "PO", "12-18 10:00"
	changed.ExtractedFrom = "1.0.1"
	view2 := &store.View{
		PBC: "x", Versions: map[domain.Artifact][]domain.Version{
			domain.AD: {{T: domain.AD, V: "1.0.1", MD: "改过", St: domain.StDraft, Structured: &changed}},
		},
		Items: map[string]*store.Item{},
	}
	view2 = viewWithAuth(t, view2, []store.Fact{grantFact(t, 3, grant)})
	in = generationInput(UnitInfo{ID: "x", Kind: "pbc"}, Input{ItemID: "US-01", PBC: "x"}, view2)
	if in.ADContract != nil {
		t.Fatalf("授权内容已变更时不能拿契约生成：%+v", in.ADContract)
	}
	if in.ADAuthorization == nil || in.ADAuthorization.Code != domain.CodeADAuthorizationContentChanged {
		t.Fatalf("要说明是内容变更：%+v", in.ADAuthorization)
	}
	if in.AuthorizationBlock == nil || in.AuthorizationBlock.Code != domain.CodeADAuthorizationContentChanged {
		t.Fatalf("内容变更后生成必须被阻断并原样带出 code：%+v", in.AuthorizationBlock)
	}
}

// TestGenerationInputLegacyAuthorization：旧单元走迁移口径并标明。
func TestGenerationInputLegacyAuthorization(t *testing.T) {
	view, _, _ := authSnapshotView(t, "x")
	// 只保留一版，且没有任何授权事实。
	view.Versions[domain.AD] = view.Versions[domain.AD][:1]
	in := generationInput(UnitInfo{ID: "x", Kind: "pbc"}, Input{ItemID: "US-01", PBC: "x"}, view)
	if !in.LegacyAuthorization {
		t.Fatalf("没有授权事实的旧单元要标 legacyAuthorization：%+v", in.ADAuthorization)
	}
	if in.ADAuthorization == nil || !in.ADAuthorization.Authorized ||
		in.ADAuthorization.Source != domain.ADAuthorizationSourceLegacy {
		t.Fatalf("迁移口径应判已授权并注明来源：%+v", in.ADAuthorization)
	}
	if in.ADContract == nil {
		t.Fatal("迁移口径下旧单元仍应能生成（否则一刀切死既有单元）")
	}
	if in.AuthorizationBlock != nil {
		t.Fatalf("迁移口径不该拦生成：%+v", in.AuthorizationBlock)
	}
	ref := domain.ContractRefWithAuthorization("x", in.ADContract, in.ADVersion, in.ADAuthorization)
	if ref == nil || !ref.Legacy || ref.GrantID != "" {
		t.Fatalf("迁移口径在引用上标记 legacy，而不是编一个 GrantID：%+v", ref)
	}
}

// viewWithAuth 造一份带授权事实的账本视图：generationInput 读的就是它的授权投影。
//
// 为什么绕一圈重放而不是直接塞字段：授权投影只从事实算（View.adAuth 未导出），
// 这样测到的就是生产路径——贴一份字段上去只能测到「函数会不会读它」。
func viewWithAuth(t *testing.T, view *store.View, facts []store.Fact) *store.View {
	t.Helper()
	all := []store.Fact{}
	for i, ver := range view.Versions[domain.AD] {
		all = append(all, adFact(t, i+1, store.FactArtifactDrafted, ver))
	}
	all = append(all, facts...)
	out, err := store.Project(view.PBC, all)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// adFact 造一条不带哈希的事实：这些用例只验投影，不验链。
// design_store_test.go 里的 factOf3 在 wf_test 包里，这里另写一份（同包内不重名）。
func adFact(t *testing.T, seq int, typ string, payload any) store.Fact {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return store.Fact{Seq: seq, Type: typ, Payload: raw, Actor: "test"}
}

// grantFact / revokeFact 造授权与撤销事实。
func grantFact(t *testing.T, seq int, g domain.ADAuthorization) store.Fact {
	t.Helper()
	return adFact(t, seq, store.FactADAuthorizationGranted, g)
}

func revokeFact(t *testing.T, seq int, r domain.ADAuthorizationRevocation) store.Fact {
	t.Helper()
	return adFact(t, seq, store.FactADAuthorizationRevoked, r)
}
