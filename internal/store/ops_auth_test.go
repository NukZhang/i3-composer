package store

import (
	"encoding/json"
	"slices"
	"testing"
)

func makeOpsFact(t *testing.T, seq int, typ, actor, at string, payload any) Fact {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return Fact{Seq: seq, At: at, Type: typ, Actor: actor, PBC: OpsLog, Payload: raw}
}

func TestProjectOpsAuthDefaultAndRolePolicyReplay(t *testing.T) {
	defaults := map[string][]string{
		"BA": {"view", "brd", "tag"},
		"SA": {"view", "config", "tag"},
	}

	// 空账本：使用基线权限矩阵，无生产发布授权。
	empty, err := ProjectOpsAuth(nil, defaults)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(empty.RoleActs["BA"], []string{"view", "brd", "tag"}) {
		t.Fatalf("默认 BA 动作异常：%v", empty.RoleActs["BA"])
	}
	if empty.RoleCustom["BA"] || empty.RoleCustom["SA"] {
		t.Fatalf("空账本不应标记为自定义：%v", empty.RoleCustom)
	}
	if ok, _ := empty.HasProdRelease("SA", "p1"); ok {
		t.Fatal("默认不应放行生产发布")
	}

	// 账本覆盖 BA 权限：移除 tag、新增 backlog。
	facts := []Fact{
		makeOpsFact(t, 1, FactOpsRolePolicyUpdated, "SA", "2026-12-23T10:00:00Z", OpsRolePolicyFact{
			Role:    "BA",
			Acts:    []string{"view", "brd", "backlog"},
			Added:   []string{"backlog"},
			Removed: []string{"tag"},
			Reason:  "收紧业务角色打标权限",
			By:      "SA",
			At:      "2026-12-23T10:00:00Z",
		}),
	}
	view, err := ProjectOpsAuth(facts, defaults)
	if err != nil {
		t.Fatal(err)
	}
	if !view.RoleCustom["BA"] || view.RoleCustom["SA"] {
		t.Fatalf("仅 BA 应被标记为自定义：%v", view.RoleCustom)
	}
	if !slices.Equal(view.RoleActs["BA"], []string{"view", "brd", "backlog"}) {
		t.Fatalf("重放后 BA 权限不对：%v", view.RoleActs["BA"])
	}
	if len(view.History) != 1 || view.History[0].Actor != "SA" || view.History[0].Reason != "收紧业务角色打标权限" {
		t.Fatalf("权限变更历史不对：%+v", view.History)
	}
	// 确认传入的 defaults 切片未被篡改。
	if !slices.Equal(defaults["BA"], []string{"view", "brd", "tag"}) {
		t.Fatalf("ProjectOpsAuth 不应修改入参 defaults：%v", defaults["BA"])
	}
}

func TestProjectOpsAuthProdReleaseGrantRevokeAndMemberLifecycle(t *testing.T) {
	defaults := map[string][]string{
		"BA": {"view"},
		"DA": {"view", "tag"},
		"SA": {"view", "config", "tag"},
	}

	facts := []Fact{
		makeOpsFact(t, 1, FactOpsMemberUpdated, "SA", "2026-12-23T10:00:00Z", OpsMemberFact{
			ID: "zhangsan", Name: "张三", Role: "DA", Note: "计费域交付负责人", By: "SA", At: "2026-12-23T10:00:00Z",
		}),
		makeOpsFact(t, 2, FactOpsProdReleaseGranted, "SA", "2026-12-23T10:01:00Z", OpsProdReleaseAuthFact{
			TargetType: "member", TargetID: "zhangsan", TargetName: "张三", Role: "DA", Proj: "p1",
			Reason: "双十二发版值班", By: "SA", At: "2026-12-23T10:01:00Z",
		}),
		makeOpsFact(t, 3, FactOpsProdReleaseGranted, "SA", "2026-12-23T10:02:00Z", OpsProdReleaseAuthFact{
			TargetType: "role", TargetID: "SA", Proj: "",
			Reason: "系统管理员应急发布", By: "SA", At: "2026-12-23T10:02:00Z",
		}),
	}

	view, err := ProjectOpsAuth(facts, defaults)
	if err != nil {
		t.Fatal(err)
	}
	if ok, g := view.HasProdRelease("DA", "p1"); !ok || g == nil || g.TargetID != "zhangsan" {
		t.Fatalf("成员授权应对 p1 的 DA 生效：ok=%v grant=%+v", ok, g)
	}
	if ok, _ := view.HasProdRelease("DA", "p2"); ok {
		t.Fatal("仅限 p1 的授权不应在 p2 生效")
	}
	if ok, _ := view.HasProdRelease("SA", "p2"); !ok {
		t.Fatal("全局 SA 授权应对所有项目生效")
	}
	if ok, _ := view.HasProdRelease("BA", "p1"); ok {
		t.Fatal("未授权的 BA 不应放行")
	}
	if len(view.History) != 3 || view.History[0].Seq != 3 || view.History[2].Seq != 1 {
		t.Fatalf("审计历史应按最新在前排序：%+v", view.History)
	}

	// 成员调岗到 BA 后，该成员的授权跟着角色走，DA 不再因该成员获得权限。
	facts = append(facts, makeOpsFact(t, 4, FactOpsMemberUpdated, "SA", "2026-12-23T10:03:00Z", OpsMemberFact{
		ID: "zhangsan", Name: "张三", Role: "BA", PrevRole: "DA", By: "SA", At: "2026-12-23T10:03:00Z",
	}))
	reassigned, err := ProjectOpsAuth(facts, defaults)
	if err != nil {
		t.Fatal(err)
	}
	if ok, _ := reassigned.HasProdRelease("DA", "p1"); ok {
		t.Fatal("成员调岗后原角色不应残留其成员级授权")
	}
	if ok, _ := reassigned.HasProdRelease("BA", "p1"); !ok {
		t.Fatal("成员调岗后新角色应能命中其未撤销的成员授权")
	}

	// 成员被移除后，其成员级生产发布授权自动失效；显式撤销角色级授权后，SA 也失去生产发布权限。
	facts = append(facts,
		makeOpsFact(t, 5, FactOpsMemberRemoved, "SA", "2026-12-23T10:04:00Z", OpsMemberFact{
			ID: "zhangsan", Name: "张三", Role: "BA", Note: "转组离场", By: "SA", At: "2026-12-23T10:04:00Z",
		}),
		makeOpsFact(t, 6, FactOpsProdReleaseRevoked, "SA", "2026-12-23T10:05:00Z", OpsProdReleaseAuthFact{
			TargetType: "role", TargetID: "SA", Proj: "", Reason: "窗口关闭", By: "SA", At: "2026-12-23T10:05:00Z",
		}),
	)
	revoked, err := ProjectOpsAuth(facts, defaults)
	if err != nil {
		t.Fatal(err)
	}
	if ok, _ := revoked.HasProdRelease("BA", "p1"); ok {
		t.Fatal("成员移除后不应保留生产发布授权")
	}
	if ok, _ := revoked.HasProdRelease("SA", "p1"); ok {
		t.Fatal("撤销后 SA 不应继续拥有生产发布授权")
	}
	if len(revoked.ProdGrants) != 0 || len(revoked.Members) != 0 {
		t.Fatalf("应无剩余生效授权与成员：grants=%v members=%v", revoked.ProdGrants, revoked.Members)
	}
	if len(revoked.History) != 6 {
		t.Fatalf("所有变更（含撤销和移除）都应保留在审计历史中：%d", len(revoked.History))
	}
}
