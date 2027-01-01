package bff

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/pipeline"
	"github.com/zhangkun/i3-composer/internal/store"
)

func browserFact(t *testing.T, h *harness, typ string, data any) {
	t.Helper()
	if _, err := h.st.Append(t.Context(), "fee", typ, "seed", data); err != nil {
		t.Fatal(err)
	}
}

func browserGate(t *testing.T, h *harness, key string, ok, unknown bool) {
	t.Helper()
	resp, out := h.do(t, "GET", "/api/state?pbc=fee", nil, RoleSA)
	if resp.StatusCode != 200 {
		t.Fatal(out)
	}
	for _, g := range out["gates"].(map[string]any)["all"].([]any) {
		gate := g.(map[string]any)
		if gate["key"] == key {
			if gate["ok"] != ok || (gate["unknown"] == true) != unknown {
				t.Fatal(gate)
			}
			return
		}
	}
	t.Fatal("没有门禁", key)
}
func browserRun(t *testing.T, h *harness, passed bool) {
	t.Helper()
	wait := make(chan struct{})
	h.bff.browserRunner = func(ctx context.Context, j pipeline.BrowserJob) (store.VisualDiffResult, store.E2EVerifyResult) {
		<-wait
		p := store.VisualPageDiff{PageID: "root", TotalPixels: 1000, MaxDiffRatio: .005, Passed: passed, BaselineDigest: "a", ActualDigest: "b", DiffDigest: "c"}
		if !passed {
			p.DiffPixels = 10
			p.DiffRatio = .01
		}
		return store.VisualDiffResult{Commit: j.Head.No, Digest: j.Head.Digest, PrototypeDigest: j.Prototype, MaxDiffRatio: j.Threshold, Status: "completed", Pages: []store.VisualPageDiff{p}}, store.E2EVerifyResult{Commit: j.Head.No, Status: "completed", Total: 1, Pass: 1}
	}
	for _, first := range []bool{true, false} {
		resp, out := h.do(t, "POST", "/api/units/fee/verify/browser", map[string]any{}, RoleSA)
		if resp.StatusCode != 202 || out["started"] != first {
			close(wait)
			t.Fatal(resp.StatusCode, out)
		}
	}
	close(wait)
	for deadline := time.Now().Add(5 * time.Second); h.bff.browserStatus("fee").Running; {
		if time.Now().After(deadline) {
			t.Fatal("timeout")
		}
		time.Sleep(time.Millisecond)
	}
	resp, out := h.do(t, "GET", "/api/units/fee/verify/browser", nil, RoleSA)
	if resp.StatusCode != 200 || out["visual"] == nil || out["e2e"] == nil {
		t.Fatal(out)
	}
}

func TestBrowserVerifyVisualGate(t *testing.T) {
	h := newHarness(t)
	taggedUnit(t, h, "fee")
	browserFact(t, h, store.FactPrototypeImported, store.PrototypeImport{MediaType: "text/html", Digest: "proto"})
	before, _ := h.st.Load(t.Context(), "fee")
	for _, path := range []string{"browser", "visual/waive"} {
		resp, _ := h.do(t, "POST", "/api/units/fee/verify/"+path, map[string]any{}, "")
		if resp.StatusCode != 403 {
			t.Fatal(resp.StatusCode)
		}
	}
	after, _ := h.st.Load(t.Context(), "fee")
	if len(before) != len(after) {
		t.Fatal("越权落账")
	}
	browserGate(t, h, "visual", true, true)
	browserRun(t, h, true)
	browserGate(t, h, "visual", true, false)
	browserGate(t, h, "e2e", true, false)
	browserFact(t, h, store.FactPrototypeImported, store.PrototypeImport{MediaType: "text/html", Digest: "changed"})
	browserGate(t, h, "visual", true, true)
	browserRun(t, h, false)
	browserGate(t, h, "visual", false, false)
	browserFact(t, h, store.FactCommitCreated, domain.Commit{No: "1.0.2", Digest: "next"})
	browserGate(t, h, "visual", true, true)
	browserGate(t, h, "e2e", true, true)
}

func TestTagBlockedByVisualDiff(t *testing.T) {
	h := newHarness(t)
	taggedUnit(t, h, "fee")
	browserFact(t, h, store.FactPrototypeImported, store.PrototypeImport{MediaType: "text/html", Digest: "proto"})
	browserRun(t, h, false)
	resp, out := h.do(t, "POST", "/api/units/fee/tag", nil, RoleSA)
	if resp.StatusCode != 400 || !strings.Contains(fmt.Sprint(out), "1 页差异") {
		t.Fatal(resp.StatusCode, out)
	}
	resp, out = h.do(t, "POST", "/api/units/fee/verify/visual/waive", store.VisualWaiver{Commit: "1.0.1", PageID: "root", Reason: "人工复核"}, RoleSA)
	if resp.StatusCode != 201 || out["unhandledDiffs"] != float64(0) {
		t.Fatal(resp.StatusCode, out)
	}
	browserGate(t, h, "visual", true, false)
	e := store.E2EVerifyResult{Commit: "1.0.1", Status: "completed", Total: 1, Failures: []string{"case1"}}
	browserFact(t, h, store.FactAcceptanceE2ERun, e)
	resp, out = h.do(t, "POST", "/api/units/fee/tag", nil, RoleSA)
	if resp.StatusCode != 400 || !strings.Contains(fmt.Sprint(out), "失败用例") {
		t.Fatal(resp.StatusCode, out)
	}
	e.Failures = nil
	e.Pass = 1
	browserFact(t, h, store.FactAcceptanceE2ERun, e)
	resp, out = h.do(t, "POST", "/api/units/fee/tag", nil, RoleSA)
	if resp.StatusCode != 201 {
		t.Fatal(resp.StatusCode, out)
	}
	facts, _ := h.st.Load(t.Context(), "fee")
	for _, f := range facts {
		if f.Type == store.FactGateEvaluated && strings.Contains(string(f.Payload), `"key":"visual"`) && strings.Contains(string(f.Payload), `"key":"e2e"`) {
			return
		}
	}
	t.Fatal("打 tag 缺少门禁快照")
}
