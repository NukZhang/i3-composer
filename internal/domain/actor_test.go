package domain

import (
	"strings"
	"testing"
)

// #15 第一步：actor 能解析成「角色 + 主体」，旧值不能变形。
func TestParseActorKeepsOldValuesIntact(t *testing.T) {
	// 旧账本里出现过的全部形状：四个真人角色、种子、机器 worker、Dapr 投递。
	old := []string{"BA", "PA", "DA", "SA", "seed", "x-fe", "x-qa", "i3-bff", "i3-pipeline", "dapr"}
	for _, raw := range old {
		a := ParseActor(raw)
		if a.Bad {
			t.Fatalf("%q 是旧账本里的合法 actor，不该判成解析失败", raw)
		}
		if a.Role != raw || a.Subject != "" {
			t.Fatalf("%q 应解析成只有角色、没有主体，实际 %+v", raw, a)
		}
		// 回写必须一字不差：旧事实重放时不能悄悄变成 "BA:" 这种新形状。
		if a.String() != raw {
			t.Fatalf("%q 回写成 %q，旧账本会变形", raw, a.String())
		}
		if !a.Anonymous() {
			t.Fatalf("%q 应算「没记主体」", raw)
		}
	}
}

func TestParseActorSplitsRoleAndSubject(t *testing.T) {
	cases := []struct{ raw, role, sub string }{
		{"DA:zk", "DA", "zk"},
		{"agent:qa-agent@task-123", "agent", "qa-agent@task-123"},
		// 主体里可以再有冒号：只按第一个切，别把 host:port 切碎。
		{"DA:zk@host:22", "DA", "zk@host:22"},
		{" BA : zk ", "BA", "zk"},
		{"seed:nightly", "seed", "nightly"},
	}
	for _, c := range cases {
		a := ParseActor(c.raw)
		if a.Bad || a.Role != c.role || a.Subject != c.sub {
			t.Fatalf("%q 应解析成 role=%q sub=%q，实际 %+v", c.raw, c.role, c.sub, a)
		}
	}
	if !ParseActor("DA:zk").Human() {
		t.Error("DA:zk 应算真人角色")
	}
	if !ParseActor("agent:qa@task-1").Machine() {
		t.Error("agent:... 应算机器主体")
	}
	if ParseActor("seed").Human() {
		t.Error("seed 不是四个真人角色之一，不该算 Human")
	}
}

// 解析不了就如实标 Bad，不猜成某个角色——猜出来的主体比没有更糟。
func TestParseActorMarksUnparseable(t *testing.T) {
	for _, raw := range []string{"", "   ", "DA:", " :zk"} {
		a := ParseActor(raw)
		if !a.Bad {
			t.Fatalf("%q 应判成解析不了，实际 %+v", raw, a)
		}
		if !strings.Contains(a.Display(), "无法解析") {
			t.Fatalf("%q 的展示要说「无法解析」，实际 %q", raw, a.Display())
		}
	}
}

// 页面上的三种说法必须分得开：有主体 / 只有角色 / 解析不了。
func TestActorDisplayNeverFakesSubject(t *testing.T) {
	if got := ParseActor("DA:zk").Display(); got != "DA · zk" {
		t.Fatalf("有主体应显示「DA · zk」，实际 %q", got)
	}
	// 关键：旧事实只能显示「未记主体」，不能拿今天的会话名去反填。
	if got := ParseActor("DA").Display(); !strings.Contains(got, "未记主体") {
		t.Fatalf("旧事实应显示「未记主体」，实际 %q", got)
	}
	if got := ParseActor("").Display(); !strings.Contains(got, "无法解析") {
		t.Fatalf("解析不了要说解析不了，实际 %q", got)
	}
}

func TestAuthorRejectsUnsafeParts(t *testing.T) {
	ok := []struct{ role, sub, want string }{
		{"DA", "", "DA"},        // 不填名字：与 #15 之前完全一致的字节
		{"DA", "zk", "DA:zk"},   // 填了名字：带上主体
		{"SA", " 张昆 ", "SA:张昆"}, // 两端空白 trim 掉
	}
	for _, c := range ok {
		got, err := Author(c.role, c.sub)
		if err != nil || got != c.want {
			t.Fatalf("Author(%q,%q) 应得 %q，实际 %q / %v", c.role, c.sub, c.want, got, err)
		}
	}
	bad := []struct{ role, sub string }{
		{"", "zk"},     // 没有角色，写出来的 actor 无从解析
		{"D:A", "zk"},  // 角色段带冒号，解析时会被切进主体
		{"DA", "a\nb"}, // 换行会把一行事实写成两行
		{"DA", "a\r\nb"},
	}
	for _, c := range bad {
		if got, err := Author(c.role, c.sub); err == nil {
			t.Fatalf("Author(%q,%q) 应报错，实际得到了 %q", c.role, c.sub, got)
		}
	}
}
