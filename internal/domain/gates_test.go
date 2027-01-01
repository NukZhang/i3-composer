package domain

import (
	"strings"
	"testing"
)

func TestMigrationGate(t *testing.T) {
	for _, tc := range []struct {
		status              string
		strict, ok, unknown bool
	}{{"passed", true, true, false}, {"failed", false, false, false}, {"unknown", false, true, true}, {"", true, false, true}} {
		var ev *MigrationEvidence
		if tc.status != "" {
			ev = &MigrationEvidence{tc.status}
		}
		if g := MigrationGate(ev, true, tc.strict); g.OK != tc.ok || g.Unknown != tc.unknown {
			t.Fatal(g)
		}
	}
}

func TestSpecGateSupportsATAndACNumbering(t *testing.T) {
	mk := func(atMD, testCode string) Gate {
		vs := map[Artifact][]Version{
			AT: {{T: AT, V: "1.0.1", MD: atMD}},
			Code: {{
				T:     Code,
				V:     "1.0.1",
				DF:    []Ref{{T: AT, V: "1.0.1"}},
				Files: map[string]string{"main_test.go": testCode},
			}},
		}
		c := Commit{No: "1.0.1", Tree: map[Artifact]string{AT: "1.0.1", Code: "1.0.1"}}
		return specGate(c, vs)
	}

	t.Run("AT-01 与 AT-05 均命中落点标记时通过", func(t *testing.T) {
		g := mk(
			"### AT-01 五个页面可达\n- Given: a\n### AT-05 设备注册校验\n- Given: b\n",
			"package main\n// TestPages：AT-01\n// TestRegister：AT-05\n",
		)
		if !g.OK || g.Unknown {
			t.Fatalf("应通过符合规格闸，实际：%+v", g)
		}
	})

	t.Run("AC-01 与 AT-05 混合编号缺一不可", func(t *testing.T) {
		g := mk(
			"### AC-01 基础查询\n### AT-05 设备注册校验\n",
			"package main\n// TestQuery：AC-01\n",
		)
		if g.OK || g.Unknown || !strings.Contains(g.Detail, "AT-05") {
			t.Fatalf("缺少 AT-05 落点时应报不通过并点名 AT-05，实际：%+v", g)
		}
	})

	t.Run("仅有 AT 声明但代码无落点标记时判不了而不是说没有声明", func(t *testing.T) {
		g := mk(
			"### AT-01 五个页面可达\n### AT-05 设备注册校验\n",
			"package main\nfunc TestSomething() {}\n",
		)
		if !g.Unknown || strings.Contains(g.Detail, "没有 AC 声明") {
			t.Fatalf("应识别出 AT 声明并提示缺少落点标记，实际：%+v", g)
		}
	})
}

func TestADDesignActionsForCanConfirm(t *testing.T) {
	c := &ADContract{
		SchemaVersion: 2,
		PBCs:          []ADPBC{{ID: "PBC-001", Name: "能碳管理域"}},
	}
	draftView := ADDesignWorkbenchView{Confirmed: false, Design: c}
	a := ADDesignActionsFor(draftView, true)
	if !a.CanConfirm || a.CanAuthorize {
		t.Fatalf("未确认无阻断草稿应允许确认、不允许直接授权：%+v", a)
	}
	if a.Reason["authorize"] == "" {
		t.Fatalf("未确认时应给出不可授权原因：%+v", a)
	}

	confirmedView := ADDesignWorkbenchView{Confirmed: true, Design: c}
	b := ADDesignActionsFor(confirmedView, true)
	if b.CanConfirm || !b.CanAuthorize || b.Reason["confirm"] == "" {
		t.Fatalf("已确认草稿应允许授权并说明无需重复确认：%+v", b)
	}

	ro := ADDesignActionsFor(draftView, false)
	if ro.CanConfirm || ro.Reason["confirm"] == "" {
		t.Fatalf("无写权限应禁止确认并说明原因：%+v", ro)
	}
}
