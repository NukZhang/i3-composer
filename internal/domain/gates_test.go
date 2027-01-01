package domain

import "testing"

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
