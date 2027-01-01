package bff

import (
	"fmt"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

func TestSecurityPolicyAndTagGate(t *testing.T) {
	h := newHarness(t)
	taggedUnit(t, h, "fee")
	setupOpsProjectAndAgentUnit(t, h, "p-scan", "审计", "", "", false)
	const route = "/api/ops/security-policy"
	policy := domain.DefaultSecurityPolicy()
	policy.RequireScanBeforeTag = true
	before, _ := h.st.Load(t.Context(), store.OpsLog)
	for _, role := range []Role{RoleBA, ""} {
		if r, out := h.do(t, "PUT", route, policy, role); r.StatusCode != 403 {
			t.Fatal(r.StatusCode, out)
		}
	}
	after, _ := h.st.Load(t.Context(), store.OpsLog)
	if len(before) != len(after) {
		t.Fatal("越权写入")
	}
	save := func() {
		t.Helper()
		if r, out := h.do(t, "PUT", route, policy, RoleSA); r.StatusCode != 200 {
			t.Fatal(r.StatusCode, out)
		}
	}
	tag := func(status int) {
		t.Helper()
		r, out := h.do(t, "POST", "/api/units/fee/tag", nil, RoleSA)
		if r.StatusCode != status || status == 400 && !strings.Contains(fmt.Sprint(out), "安全扫描") {
			t.Fatal(r.StatusCode, out)
		}
	}
	save()
	tag(400)
	scan := store.SecurityScanResult{Commit: "1.0.1", Status: "completed"}
	for _, f := range []store.SecurityFinding{{Tool: "trivy-secret", ID: "key"}, {Tool: "trivy-vuln", ID: "CVE-1", Severity: "CRITICAL"}, {Tool: "semgrep", ID: "rule", Severity: "ERROR"}} {
		scan.Findings = []store.SecurityFinding{f}
		if _, err := h.st.Append(t.Context(), "fee", store.FactSecurityScanRun, "x-qa", scan); err != nil {
			t.Fatal(err)
		}
		tag(400)
	}
	policy.Waivers = []domain.SecurityWaiver{{ID: "rule", Reason: "仅测试", ExpiresAt: "2000-01-01T00:00:00Z"}}
	save()
	tag(400)
	policy.Waivers[0].ExpiresAt = "2099-01-01T00:00:00Z"
	save()
	tag(201)
	if r, out := h.do(t, "GET", "/api/projects/p-scan/ops", nil, RoleSA); r.StatusCode != 200 || !strings.Contains(fmt.Sprint(out["configAudits"]), store.FactOpsSecurityPolicyUpdated) {
		t.Fatal(r.StatusCode, out["configAudits"])
	}
}

func TestContractDaprVerifyFlow(t *testing.T) {
	h := newHarness(t)
	taggedUnit(t, h, "pbc-01")
	for _, kind := range []string{"security", "contract-dapr"} {
		url := "/api/units/pbc-01/verify/" + kind
		if r, out := h.do(t, "POST", url, map[string]string{"commit": "old"}, RoleSA); r.StatusCode != 400 {
			t.Fatal(out)
		}
		if r, out := h.do(t, "POST", url, nil, RoleSA); r.StatusCode != 202 {
			t.Fatal(r.StatusCode, out)
		}
		if r, out := h.do(t, "GET", url, nil, RoleSA); r.StatusCode != 200 || out["commit"] != "1.0.1" {
			t.Fatal(r.StatusCode, out)
		}
	}
	ev := store.ContractDaprVerifyResult{Commit: "1.0.1", OpenAPI: "passed", Status: "passed", HasOutbox: true, Messages: []store.DaprMessageEvidence{{Topic: "meter.created", EventID: "evt", Source: "pbc-01", SpecVersion: "1.0", CloudEventDigest: "sha256:fixture", OutboxDrained: true}}}
	if _, err := h.st.Append(t.Context(), "pbc-01", store.FactContractDaprVerified, "x-qa", ev); err != nil {
		t.Fatal(err)
	}
	if r, out := h.do(t, "GET", "/api/units/pbc-01/verify/contract-dapr", nil, RoleSA); r.StatusCode != 200 || !strings.Contains(fmt.Sprint(out["messages"]), "evt") {
		t.Fatal(out)
	}
}
