package store

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
)

// AD 授权事实的重放（Gitee #IL48ZS T6）。
//
// 三条：
//   - 授权与撤销只追加：重放按账本顺序得出「当前有效授权」，被撤销的仍在历史里；
//   - 旧账本没有这两条事实：View 的字节不变，授权视图是空视图（迁移口径的输入）；
//   - 载荷与本账单元对不上时如实报错，不把它读成「没有授权」。

func authTestVersion(v string, c domain.ADContract) domain.Version {
	c.Confirmed = true
	c.ConfirmedBy, c.ConfirmedAt = "PO", "12-18 10:00"
	c.ExtractedFrom = v
	return domain.Version{T: domain.AD, V: v, MD: "# AD " + v, St: domain.StDraft, Structured: &c}
}

func grantPayload(t *testing.T, v domain.Version, id string) domain.ADAuthorization {
	t.Helper()
	g, issues := domain.NewADAuthorization("fee", v, nil, "PO", "12-18 10:05", "m", "s", 0)
	if len(issues) != 0 {
		t.Fatalf("构造授权失败：%+v", issues)
	}
	g.GrantID = id
	return g
}

func TestProjectADAuthorizationsReplay(t *testing.T) {
	c := domain.ADContract{APIs: []domain.ADAPI{{Method: "GET", Path: "/api/x", Response: "id"}}}
	v := authTestVersion("1.0.1", c)
	g1 := grantPayload(t, v, "ADG-fee-1")
	facts := []Fact{
		factOf(t, 1, FactArtifactDrafted, v),
		factOf(t, 2, FactADAuthorizationGranted, g1),
	}
	view, err := Project("fee", facts)
	if err != nil {
		t.Fatal(err)
	}
	auth := view.ADAuthorizations()
	if len(auth.Grants) != 1 || auth.Current == nil || auth.Current.GrantID != "ADG-fee-1" {
		t.Fatalf("授权应原样重放：%+v", auth)
	}
	if auth.Writes() != 1 {
		t.Fatalf("写次数用于 ETag：%d", auth.Writes())
	}
	// 撤销后当前授权为空，但事实与历史都还在。
	rev := domain.NewADAuthorizationRevocation("fee", g1, "PO", "12-18 11:00", domain.ADRevokeReasonManual, false)
	facts = append(facts, factOf(t, 3, FactADAuthorizationRevoked, rev))
	view, err = Project("fee", facts)
	if err != nil {
		t.Fatal(err)
	}
	auth = view.ADAuthorizations()
	if auth.Current != nil {
		t.Fatalf("撤销之后不该还有当前授权：%+v", auth.Current)
	}
	if len(auth.Grants) != 1 || len(auth.Revokes) != 1 {
		t.Fatalf("历史不能删：%+v", auth)
	}
	if len(auth.History) != 1 || !auth.History[0].Revoked || auth.History[0].Revocation == nil {
		t.Fatalf("审计视图要标出被撤销的那条：%+v", auth.History)
	}
	// 撤销之后再授权：当前授权是新的 GrantID。
	g2 := grantPayload(t, v, "ADG-fee-2")
	facts = append(facts, factOf(t, 4, FactADAuthorizationGranted, g2))
	view, _ = Project("fee", facts)
	if cur := view.ADAuthorizations().Current; cur == nil || cur.GrantID != "ADG-fee-2" {
		t.Fatalf("撤销后再授权应取新的 GrantID：%+v", cur)
	}
	// 重放是纯函数：两次结果一致。
	again, _ := Project("fee", facts)
	a, _ := json.Marshal(view.ADAuthorizations())
	b, _ := json.Marshal(again.ADAuthorizations())
	if string(a) != string(b) {
		t.Fatalf("两次重放的授权视图不一致：\n%s\n%s", a, b)
	}
}

func TestProjectOldLedgerHasNoAuthorizationTrace(t *testing.T) {
	// 旧账本：没有任何授权事实。View 的 JSON 不变，授权视图是空视图。
	c := domain.ADContract{Confirmed: true, ConfirmedBy: "PO", ConfirmedAt: "12-16 10:00"}
	facts := []Fact{
		factOf(t, 1, FactPBCCreated, map[string]string{"name": "收费"}),
		factOf(t, 2, FactArtifactDrafted, authTestVersion("1.0.1", c)),
	}
	v, err := Project("fee", facts)
	if err != nil {
		t.Fatal(err)
	}
	auth := v.ADAuthorizations()
	if auth == nil || len(auth.Grants) != 0 || len(auth.Revokes) != 0 || auth.Current != nil {
		t.Fatalf("旧账本应读成空授权视图：%+v", auth)
	}
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"adAuth", "authorization", "grantId"} {
		if strings.Contains(string(raw), key) {
			t.Fatalf("旧账本的 View 字节里不该出现授权字段（%s）：%s", key, raw)
		}
	}
	// 迁移口径的输入就是这份空视图：已确认的旧单元按 legacy 处理。
	st := domain.ADAuthorizationOf("fee", v.Versions[domain.AD], auth.Grants, auth.Revokes)
	if !st.Authorized || !st.Legacy {
		t.Fatalf("旧单元应走迁移口径：%+v", st)
	}
}

func TestProjectADAuthorizationRejectsMismatchedUnit(t *testing.T) {
	c := domain.ADContract{APIs: []domain.ADAPI{{Method: "GET", Path: "/api/x", Response: "id"}}}
	v := authTestVersion("1.0.1", c)
	g := grantPayload(t, v, "ADG-fee-1")
	g.Unit = "notice" // 写错了账本：授权给了别的单元
	facts := []Fact{
		factOf(t, 1, FactArtifactDrafted, v),
		factOf(t, 2, FactADAuthorizationGranted, g),
	}
	if _, err := Project("fee", facts); err == nil {
		t.Fatal("载荷单元与本账不一致时要报错，不能读成「没有授权」")
	}
}
