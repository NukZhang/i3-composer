package domain

import "testing"

// 环境差异（#IL2RJ0）：只列不一致的单元，落后量按 tag 在账本里的先后算；
// 算不出来（tag 不在历史里、历史为空）时给原因，不编数字。
func TestDiffReleaseEnvsListsTagAndDigestDifferences(t *testing.T) {
	history := map[string][]string{
		// 新的在前
		"u1": {"v3", "v2", "v1"},
		"u2": {"v3", "v2", "v1"},
	}
	envs := []ReleaseEnvTag{
		{Env: "SIT", Unit: "u1", Tag: "v3", Digest: "sha256:c"},
		{Env: "UAT", Unit: "u1", Tag: "v2", Digest: "sha256:b"},
		{Env: "SIT", Unit: "u2", Tag: "v3", Digest: "sha256:c"},
		{Env: "UAT", Unit: "u2", Tag: "v3", Digest: "sha256:d"}, // tag 一样、字节不一样
	}
	diff := DiffReleaseEnvs(envs, history, []string{"SIT", "UAT", "预发", "生产"})
	if len(diff) != 2 {
		t.Fatalf("应列出两个不一致的单元：%+v", diff)
	}
	// 按单元 ID 排序：u1 在前。
	u1 := diff[0]
	if u1.Unit != "u1" || u1.DigestDiffers {
		t.Fatalf("u1 的差异不对：%+v", u1)
	}
	if len(u1.Sides) != 2 || u1.Sides[0].Env != "SIT" || u1.Sides[1].Env != "UAT" {
		t.Fatalf("环境应按 SIT / UAT 顺序排：%+v", u1.Sides)
	}
	if u1.Sides[0].Behind == nil || *u1.Sides[0].Behind != 0 {
		t.Errorf("SIT 是最新的，落后量应为 0：%+v", u1.Sides[0])
	}
	if u1.Sides[1].Behind == nil || *u1.Sides[1].Behind != 1 {
		t.Errorf("UAT 落后 1 个 tag：%+v", u1.Sides[1])
	}
	if u1.CatchUp != "UAT" {
		t.Errorf("应指向落后的环境 UAT：%q", u1.CatchUp)
	}

	u2 := diff[1]
	if u2.Unit != "u2" || !u2.DigestDiffers {
		t.Fatalf("u2 tag 相同但 digest 不同，必须列出来：%+v", u2)
	}
	for _, side := range u2.Sides {
		if side.Behind == nil || *side.Behind != 0 {
			t.Errorf("同 tag 的两边落后量都该是 0：%+v", side)
		}
	}
	if u2.CatchUp != "" {
		t.Errorf("没有落后的环境时不该指路：%q", u2.CatchUp)
	}
}

func TestDiffReleaseEnvsSkipsConsistentAndUnknown(t *testing.T) {
	history := map[string][]string{
		"same": {"v2", "v1"},
		// missing 的 tag 不在历史里
		"missing": {"v2", "v1"},
		// empty 没有历史
		"empty": {},
	}
	envs := []ReleaseEnvTag{
		{Env: "SIT", Unit: "same", Tag: "v2", Digest: "sha256:b"},
		{Env: "UAT", Unit: "same", Tag: "v2", Digest: "sha256:b"},
		{Env: "SIT", Unit: "missing", Tag: "v9"},
		{Env: "UAT", Unit: "missing", Tag: "v2"},
		{Env: "SIT", Unit: "empty", Tag: "v1"},
		{Env: "UAT", Unit: "empty", Tag: "v2"},
		// 只有一个环境在跑：没有对比对象，不参与差异
		{Env: "SIT", Unit: "only", Tag: "v1"},
		// 没有 tag 的记录不参与比较
		{Env: "SIT", Unit: "notag", Tag: ""},
		{Env: "UAT", Unit: "notag", Tag: "v1"},
	}
	diff := DiffReleaseEnvs(envs, history, []string{"SIT", "UAT"})
	if len(diff) != 2 {
		t.Fatalf("只应列出 missing 与 empty：%+v", diff)
	}
	for _, d := range diff {
		switch d.Unit {
		case "missing":
			for _, s := range d.Sides {
				if s.Env == "SIT" {
					if s.Behind != nil || s.Reason == "" {
						t.Fatalf("v9 不在历史里，落后量应为 nil 并给原因：%+v", s)
					}
				}
				if s.Env == "UAT" && (s.Behind == nil || *s.Behind != 0) {
					t.Fatalf("UAT 的 v2 是最新的，落后量 0：%+v", s)
				}
			}
			if d.CatchUp != "" {
				t.Errorf("算不出来时不指路：%q", d.CatchUp)
			}
		case "empty":
			for _, s := range d.Sides {
				if s.Behind != nil || s.Reason == "" {
					t.Fatalf("没有历史时落后量应为 nil 并给原因：%+v", s)
				}
			}
		default:
			t.Fatalf("不应列出 %s", d.Unit)
		}
	}
}

func TestDiffReleaseEnvsDeterministicOrder(t *testing.T) {
	history := map[string][]string{"b": {"v2", "v1"}, "a": {"v2", "v1"}}
	envs := []ReleaseEnvTag{
		{Env: "生产", Unit: "b", Tag: "v1"},
		{Env: "SIT", Unit: "b", Tag: "v2"},
		{Env: "生产", Unit: "a", Tag: "v1"},
		{Env: "SIT", Unit: "a", Tag: "v2"},
	}
	first := DiffReleaseEnvs(envs, history, []string{"SIT", "UAT", "预发", "生产"})
	// 反向输入必须得到同一份结果：排序不依赖 map 迭代序或调用方给的顺序。
	reversed := make([]ReleaseEnvTag, len(envs))
	for i := range envs {
		reversed[i] = envs[len(envs)-1-i]
	}
	second := DiffReleaseEnvs(reversed, history, []string{"SIT", "UAT", "预发", "生产"})
	if len(first) != 2 || len(second) != 2 {
		t.Fatalf("两次都应是两个单元：%+v / %+v", first, second)
	}
	for i := range first {
		if first[i].Unit != second[i].Unit {
			t.Fatalf("单元顺序不一致：%v vs %v", first[i].Unit, second[i].Unit)
		}
		for j := range first[i].Sides {
			if first[i].Sides[j].Env != second[i].Sides[j].Env {
				t.Fatalf("环境顺序不一致：%+v vs %+v", first[i].Sides, second[i].Sides)
			}
		}
	}
	if first[0].Unit != "a" || first[1].Unit != "b" {
		t.Fatalf("单元应按 ID 排序：%+v", first)
	}
	if first[0].Sides[0].Env != "SIT" || first[0].Sides[1].Env != "生产" {
		t.Fatalf("环境应按 ReleaseEnvs 顺序：%+v", first[0].Sides)
	}
}
