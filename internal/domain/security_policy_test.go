package domain

import "testing"

func TestSecurityPolicy(t *testing.T) {
	p := DefaultSecurityPolicy()
	if ValidateSecurityPolicy(p) != nil || !p.BlockOnSecrets || !p.BlockOnSemgrepError || p.RequireScanBeforeTag {
		t.Fatal(p)
	}
	p.Waivers = []SecurityWaiver{{ID: "CVE-1", ExpiresAt: "2027-01-01T00:00:00Z"}}
	if ValidateSecurityPolicy(p) == nil {
		t.Fatal("不可省略审批人与原因")
	}
}
func TestSecurityScanGate(t *testing.T) {
	p := DefaultSecurityPolicy()
	for _, required := range []bool{false, true} {
		p.RequireScanBeforeTag = required
		if g := SecurityScanGate(nil, p, ""); !g.Unknown || g.OK == required {
			t.Fatal(g)
		}
	}
	now := "2027-01-01T00:00:00Z"
	ev := &SecurityScanEvidence{Unit: "pbc-01", Status: "completed", Findings: []SecurityFinding{{Tool: "trivy-vuln", ID: "CVE-1", Severity: "CRITICAL"}}}
	p.Waivers = []SecurityWaiver{{ID: "CVE-1", Reason: "测试", ApprovedBy: "SA", ScopeUnit: "pbc-01", ExpiresAt: "2027-01-02T00:00:00Z"}}
	if g := SecurityScanGate(ev, p, now); !g.OK || g.Unknown {
		t.Fatal(g)
	}
	if g := SecurityScanGate(ev, p, p.Waivers[0].ExpiresAt); g.OK || g.Unknown {
		t.Fatal(g)
	}
	ev.Unit = "pbc-02"
	if SecurityScanGate(ev, p, now).OK {
		t.Fatal("跨单元豁免")
	}
	ev.Status = "unknown"
	for _, f := range []SecurityFinding{{Tool: "trivy-secret", ID: "CVE-1"}, {Tool: "semgrep", Severity: "ERROR"}} {
		ev.Findings = []SecurityFinding{f}
		if g := SecurityScanGate(ev, p, now); g.OK || g.Unknown {
			t.Fatal(g)
		}
	}
}
func TestContractDaprGate(t *testing.T) {
	if g := ContractDaprGate(nil, true); !g.Unknown || g.OK {
		t.Fatal(g)
	}
	ev := &ContractDaprEvidence{Status: "not_applicable", OpenAPI: "passed"}
	if g := ContractDaprGate(ev, false); !g.OK || g.Unknown {
		t.Fatal(g)
	}
	ev.Extra = []string{"GET /wild"}
	if g := ContractDaprGate(ev, false); g.OK || g.Unknown {
		t.Fatal(g)
	}
}
