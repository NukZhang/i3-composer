package bff

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/deployer"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/pipeline"
	"github.com/zhangkun/i3-composer/internal/store"
)

type fakeReleaseBuilder struct {
	order   []string
	mutable bool
}

func (b *fakeReleaseBuilder) BuildAndPush(_ context.Context, r pipeline.OCIBuildRequest) (pipeline.OCIBuildReceipt, error) {
	b.order = append(b.order, r.Unit)
	d := artifacts.DigestOf([]byte("registry/" + r.Unit))
	ref := "registry.test/team/" + r.Unit + "@" + d
	if b.mutable {
		ref = "registry.test/team/" + r.Unit + ":latest"
	}
	return pipeline.OCIBuildReceipt{ImageRef: ref, ImageDigest: d}, nil
}
func TestReleasePreflightThreePBCs(t *testing.T) {
	for _, scenario := range []string{"ssh", "compose", "helm", "cycle", "conflict", "orphan", "missing", "mutable", "draft", "drift", "gate", "e2e", "security", "contract", "strict"} {
		t.Run(scenario, func(t *testing.T) {
			h := newHarness(t)
			t.Setenv("I3_JOINT_SIT_ROOT", "../..")
			h.bff.jointRunner = &jointTestCLI{}
			p, err := pipeline.New(h.st, t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			h.bff.Pipe = p
			builder := &fakeReleaseBuilder{mutable: scenario == "mutable"}
			h.bff.ociBuilder = builder
			ids := []string{"asset", "maint", "energy"}
			var picks []map[string]string
			for _, id := range ids {
				registerUnitInProject(t, h.st, id, "pbc", "p1")
				picks = append(picks, map[string]string{"unitId": id, "tag": "v1"})
				manifest := fmt.Sprintf(`apiVersion: ginloop.io/v1alpha1
kind: CapabilityManifest
metadata: {id: %s, slug: %s, name: 示例, version: 1.0.0, assetKind: pbc}
northSouth:
  prefix: /api/v1/%s
  routes: []
`, id, id, id)
				if scenario == "conflict" && id != "energy" {
					manifest = strings.Replace(manifest, "/api/v1/"+id, `""`, 1)
					manifest = strings.Replace(manifest, "routes: []", "routes:\n    - {id: dup, method: GET, externalPath: '/api/conflict/{id}', internalPath: '/api/conflict/{id}'}", 1)
				}
				if scenario == "orphan" && id == "maint" {
					manifest += "events:\n  subscribes: [{topic: asset, deadLetterTopic: dlq}]\n"
				}
				if scenario == "missing" && id == "asset" {
					manifest = ""
				}
				payload := makeZipBytes(t, map[string]string{"META-INF/MANIFEST.MF": "test", "capability-manifest.yaml": manifest})
				digest, _, err := p.Store.Put(payload)
				if err != nil {
					t.Fatal(err)
				}
				add := func(kind string, x any) { appendReleaseReviewFact(t, h.st, id, kind, x) }
				tree := domain.Tree{}
				for _, k := range domain.Order {
					tree[k] = "1"
					add(store.FactArtifactDrafted, domain.Version{T: k, V: "1", St: domain.StAccepted})
				}
				add(store.FactCommitCreated, domain.Commit{No: "c1", Tree: tree, TreeSHA: domain.TreeSHA(tree)})
				add(store.FactBuildSucceeded, map[string]any{"commit": "c1", "digest": digest, "binary": true})
				add(store.FactTestRun, map[string]any{"commit": "c1", "total": 1, "pass": 1})
				add(store.FactCheckDefined, map[string]any{"commit": "c1", "items": []domain.Check{{ID: "AC", ST: domain.CheckPass, Commit: "c1"}}})
				if scenario == "drift" {
					digest = artifacts.DigestOf(nil)
				}
				if scenario == "e2e" && id == "energy" {
					add(store.FactAcceptanceE2ERun, store.E2EVerifyResult{Commit: "c1", Digest: digest, Status: "completed", Total: 1, Failures: []string{"case1"}})
				}
				if scenario == "strict" && id == "energy" {
					policy := domain.DefaultSecurityPolicy()
					policy.ProjectID = "p1"
					policy.RequireScanBeforeTag = true
					appendReleaseReviewFact(t, h.st, store.OpsLog, store.FactOpsSecurityPolicyUpdated, policy)
				}
				if scenario == "security" && id == "energy" {
					add(store.FactSecurityScanRun, store.SecurityScanResult{Commit: "c1", Status: "completed", Findings: []store.SecurityFinding{{Tool: "trivy-secret"}}})
				}
				if scenario == "contract" && id == "energy" {
					add(store.FactContractDaprVerified, store.ContractDaprVerifyResult{Commit: "c1", OpenAPI: "failed", Missing: []string{"GET /missing"}})
				}
				if scenario == "compose" {
					add(store.FactGateEvaluated, store.GateEvaluation{Commit: "c1", Tag: "v1", Gates: []domain.Gate{{Key: "security", Unknown: true, OK: true}, {Key: "contract_dapr", Unknown: true, OK: true}}})
				}
				if scenario == "gate" {
					add(store.FactGateEvaluated, store.GateEvaluation{Commit: "c1", Tag: "v1", Gates: []domain.Gate{{Key: "required", Unknown: true}}})
				}
				add(store.FactTagCreated, map[string]any{"commit": "c1", "tag": "v1", "digest": digest})
				if scenario == "draft" && id == "energy" {
					add(store.FactArtifactDrafted, domain.Version{T: domain.Code, V: "2", St: domain.StDraft})
				}
			}
			edges := []store.BlueprintEdgeFact{{From: "maint", To: "asset"}, {From: "energy", To: "maint"}}
			if scenario == "cycle" {
				edges = append(edges, store.BlueprintEdgeFact{From: "asset", To: "energy"})
			}
			appendReleaseReviewFact(t, h.st, unitsLog, store.FactBlueprintEdge, store.BlueprintEdgeSet{Proj: "p1", Edges: edges})
			slices.Reverse(picks)
			resp, out := h.do(t, "POST", "/api/projects/p1/orch/preflight", map[string]any{"env": "SIT", "units": picks}, RoleSA)
			blocked := map[string]int{"cycle": 0, "conflict": 1, "orphan": 2, "missing": 1, "draft": 3, "drift": 3, "gate": 3, "e2e": 3, "security": 3, "contract": 3, "strict": 3}
			idx, block := blocked[scenario]
			if resp.StatusCode != 200 || out["passed"] != !block {
				t.Fatal(resp.StatusCode, out)
			}
			if block {
				status := out["checks"].([]any)[idx].(map[string]any)["status"]
				want := "fail"
				if scenario == "missing" || scenario == "gate" || scenario == "strict" {
					want = "unknown"
				}
				if status != want {
					t.Fatal(out)
				}
			} else if fmt.Sprint(out["deployOrder"]) != "[asset maint energy]" {
				t.Fatal(out)
			}
			mode := "compose"
			var deployed []string
			if scenario == "ssh" {
				mode = "ssh"
				probe := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					fmt.Fprintf(w, `{"ok":true,"unit":%q,"commit":"c1"}`, strings.Split(r.URL.Path, "/")[2])
				}))
				defer probe.Close()
				target := &sshSITTarget{allUnits: true, pathRouting: true, env: "SIT", publicURL: probe.URL}
				target.client = &fakeSSHSITClient{deployFn: func(_ context.Context, r deployer.SSHDeployRequest, payload []byte) (deployer.SSHDeployResult, error) {
					deployed = append(deployed, r.Unit)
					return deployer.SSHDeployResult{ImageDigest: artifacts.DigestOf(payload), URL: target.unitPublicURL(r.Unit)}, nil
				}}
				h.bff.sshTargets["SIT"] = target
			} else if scenario == "helm" {
				mode = "helm"
			}
			resp, out = h.do(t, "POST", "/api/projects/p1/orch/release", map[string]any{"env": "SIT", "units": []string{"energy", "maint", "asset"}, "deployMode": mode}, RoleSA)
			view, err := h.bff.loadReleases(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if block || scenario == "mutable" {
				if resp.StatusCode != 400 || len(view.Batches) != 0 || block && len(builder.order) > 0 {
					t.Fatal(resp.StatusCode, out)
				}
				return
			}
			if !slices.Equal(builder.order, ids) || len(view.Batches) != 1 {
				t.Fatal(resp.StatusCode, out, builder.order)
			}
			batch := view.Batches[0]
			if mode == "ssh" {
				if resp.StatusCode != 201 || batch.Status != "active" || !slices.Equal(deployed, ids) {
					t.Fatal(resp.StatusCode, out)
				}
				for _, entry := range out["units"].([]any) {
					u := entry.(map[string]any)
					if u["runtimeStatus"] != "running" || u["browserUrl"] != batch.Remote.UnitURLs[u["id"].(string)] {
						t.Fatal(u)
					}
				}
			} else if resp.StatusCode != 201 || batch.Status != "active" || batch.Remote.RenderedManifestDigest == "" {
				t.Fatal(resp.StatusCode, out)
			}
			for i, u := range batch.Units {
				if u.ID != ids[i] || u.DeployOrder != i+1 || !artifacts.ValidDigest(u.ManifestDigest) || !artifacts.ValidDigest(u.ImageDigest) || u.ImageRef != "registry.test/team/"+u.ID+"@"+u.ImageDigest {
					t.Fatal(u)
				}
			}
		})
	}
}
