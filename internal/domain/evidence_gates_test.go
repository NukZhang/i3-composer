package domain

import (
	"strings"
	"testing"
)

// ISS-06：四类证据各一条闸。证据齐全才判绿；缺任何一条都必须「判不了」，
// 而且不能通过 GatesPass——缺证据伪装成通过是宪法 II 明令禁止的形状。
func TestEvidenceGatesRequireEveryPiece(t *testing.T) {
	const (
		logDigest = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
		baseSHA   = "abcdefabcdefabcdefabcdefabcdefabcdefabcd"
	)
	full := CommitEvidence{
		Files:        3,
		ChangeStatus: "compared",
		Commands: []CommitCommand{
			{Stage: "check", Command: "go vet -mod=readonly ./..."},
			{Stage: "test", Command: "go test -json -count=1 ./..."},
		},
		WorktreeBaseSHA: baseSHA,
		TestLogDigest:   logDigest,
	}
	gates := EvidenceGates(full)
	if len(gates) != 4 {
		t.Fatalf("四类证据应各有一条闸，实际 %d 条：%+v", len(gates), gates)
	}
	for _, key := range []string{"diff", "commands", "worktree", "tests"} {
		g := gateByKey(t, gates, key)
		if !g.OK || g.Unknown {
			t.Fatalf("证据齐全时 %s 应判过，实际 %+v", key, g)
		}
	}
	if !GatesPass(gates) {
		t.Fatal("四类证据齐全时闸表应全过")
	}
	if strings.Contains(gateByKey(t, gates, "commands").Detail, "go vet") {
		t.Fatalf("命令闸的说明只点名阶段，不应复制命令正文：%q", gateByKey(t, gates, "commands").Detail)
	}

	// 逐项缺失：只缺那一项时，那一项必须判不了，其余照旧，整表不通过。
	for _, tc := range []struct {
		name   string
		edit   func(CommitEvidence) CommitEvidence
		key    string
		detail string
	}{
		{"缺文件清单", func(e CommitEvidence) CommitEvidence { e.Files = 0; return e }, "diff", "文件清单"},
		{"缺变更对照", func(e CommitEvidence) CommitEvidence { e.ChangeStatus = ""; return e }, "diff", "变更对照"},
		{"基线比不了", func(e CommitEvidence) CommitEvidence { e.ChangeStatus = "unknown"; return e }, "diff", "提交包摘要"},
		{"缺命令清单", func(e CommitEvidence) CommitEvidence { e.Commands = nil; return e }, "commands", "命令"},
		{"缺 worktree 基线", func(e CommitEvidence) CommitEvidence { e.WorktreeBaseSHA = ""; return e }, "worktree", "基线"},
		{"缺测试结果", func(e CommitEvidence) CommitEvidence { e.TestLogDigest = ""; return e }, "tests", "测试"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := EvidenceGates(tc.edit(full))
			g := gateByKey(t, got, tc.key)
			if !g.Unknown || g.OK {
				t.Fatalf("证据缺失时必须 OK=false 且 Unknown=true，实际 %+v", g)
			}
			if !strings.Contains(g.Detail, "判不了") || !strings.Contains(g.Detail, tc.detail) {
				t.Fatalf("要说清判不了以及缺的是什么，实际 %q", g.Detail)
			}
			if GatesPass(got) {
				t.Fatalf("%s 缺失时闸表不得通过：%+v", tc.key, got)
			}
		})
	}

	// 证据在但本身有毛病：判「不通过」，不是「判不了」——两种要分得开。
	for _, tc := range []struct {
		name string
		edit func(CommitEvidence) CommitEvidence
		key  string
	}{
		{"worktree 基线不是 Git 对象", func(e CommitEvidence) CommitEvidence { e.WorktreeBaseSHA = "not-a-git-object"; return e }, "worktree"},
		{"测试摘要格式非法", func(e CommitEvidence) CommitEvidence { e.TestLogDigest = "sha256:short"; return e }, "tests"},
		{"命令清单有空项", func(e CommitEvidence) CommitEvidence {
			e.Commands = []CommitCommand{{Stage: "check"}}
			return e
		}, "commands"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := gateByKey(t, EvidenceGates(tc.edit(full)), tc.key)
			if g.OK || g.Unknown {
				t.Fatalf("证据在但不对时应判不通过且不标判不了，实际 %+v", g)
			}
		})
	}

	// 全部为空：四条都是判不了，一条绿勾都不能有。
	empty := EvidenceGates(CommitEvidence{})
	if len(empty) != 4 || GatesPass(empty) {
		t.Fatalf("空证据必须四闸判不了且整表不通过：%+v", empty)
	}
	for _, g := range empty {
		if g.OK || !g.Unknown {
			t.Fatalf("空证据的 %s 闸不得判过：%+v", g.Key, g)
		}
	}
}

func gateByKey(t *testing.T, gates []Gate, key string) Gate {
	t.Helper()
	for _, g := range gates {
		if g.Key == key {
			return g
		}
	}
	t.Fatalf("闸表里没有 %s：%+v", key, gates)
	return Gate{}
}
