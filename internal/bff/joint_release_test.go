package bff

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/deployer"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

type jointTestCLI struct {
	calls    []string
	fail     string
	revision int
}

func jointImage(id string) string {
	return "registry.test/team/" + id + "@" + artifacts.DigestOf([]byte("registry/"+id))
}
func (f *jointTestCLI) Run(_ context.Context, c deployer.Command) ([]byte, error) {
	cmd := c.Name + " " + strings.Join(c.Args, " ")
	f.calls = append(f.calls, cmd)
	if f.fail != "" && strings.Contains(cmd, f.fail) {
		f.fail = ""
		return nil, errors.New("hidden-password")
	}
	last := c.Args[len(c.Args)-1]
	switch {
	case strings.Contains(cmd, " port "):
		return []byte("127.0.0.1:1234"), nil
	case strings.Contains(cmd, " ps -q "):
		return []byte(last), nil
	case c.Name == "docker" && c.Args[0] == "inspect":
		return []byte(fmt.Sprintf(`{"Image":%q,"Labels":{"org.ginloop.commit":"c1"}}`, jointImage(last))), nil
	case c.Name == "helm" && c.Args[0] == "upgrade":
		f.revision++
		return []byte(fmt.Sprintf(`{"name":%q,"version":%d}`, c.Args[2], f.revision)), nil
	case c.Name == "kubectl" && c.Args[0] == "get":
		return []byte(jointImage(strings.Split(c.Args[2], "-")[3])), nil
	case c.Name == "pg_dump":
		return nil, os.WriteFile(strings.TrimPrefix(last, "--file="), []byte("dump"), 0600)
	case c.Name == "flyway" && last == "info":
		return []byte(`{"migrations":[{"version":"1","state":"Pending"}]}`), nil
	}
	return nil, nil
}
func TestJointRelease(t *testing.T) {
	for _, mode := range []string{"compose", "helm"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("I3_JOINT_SIT_ROOT", "../..")
			t.Setenv("I3_JOINT_SIT_NAMESPACE", "heating-sit")
			t.Setenv("I3_JOINT_SIT_SNAPSHOTS", t.TempDir())
			h := newHarness(t)
			cli := &jointTestCLI{}
			h.bff.jointRunner = cli
			if _, e := h.st.Append(t.Context(), projectsLog, store.FactProjectCreated, "PA", map[string]string{"id": "p1", "name": "项目"}); e != nil {
				t.Fatal(e)
			}
			b := store.ReleaseBatch{Proj: "p1", Env: "SIT", Mode: "full", By: "SA"}
			for i, id := range []string{"asset", "maint", "energy"} {
				registerUnitInProject(t, h.st, id, "pbc", "p1")
				add := func(kind string, x any) { appendReleaseReviewFact(t, h.st, id, kind, x) }
				var files map[string]string
				if i == 1 {
					sql := "ALTER TABLE a DROP COLUMN b;"
					files = map[string]string{"database/migrations.lock.json": fmt.Sprintf(`{"V1__change.sql":"%x"}`, sha256.Sum256([]byte(sql))), "database/migrations/common/V1__change.sql": sql}
				}
				add(store.FactArtifactDrafted, domain.Version{T: domain.Code, V: "1", St: domain.StAccepted, Files: files})
				add(store.FactCommitCreated, domain.Commit{No: "c1", Tree: domain.Tree{domain.Code: "1"}})
				digest := artifacts.DigestOf([]byte("registry/" + id))
				add(store.FactBuildSucceeded, map[string]any{"commit": "c1", "digest": digest, "binary": true})
				add(store.FactTagCreated, map[string]any{"commit": "c1", "tag": "v1", "digest": digest})
				b.Units = append(b.Units, store.ReleaseUnit{ID: id, Kind: "pbc", Tag: "v1", Commit: "c1", Binary: true, Digest: digest, ImageDigest: digest, ImageRef: jointImage(id), DeployOrder: i + 1})
			}
			deploy := func() error {
				return h.bff.executeJoint(httptest.NewRecorder(), httptest.NewRequest("POST", "/", nil), b, mode, nil)
			}
			cli.fail = "validate"
			if e := deploy(); e == nil || len(cli.calls) != 1 {
				t.Fatal(e, cli.calls)
			}
			if e := deploy(); e != nil {
				t.Fatal(e)
			}
			if mode == "compose" {
				cli.fail = "port energy"
			} else {
				cli.fail = "rollout status deployment/ginloop-p1-sit-energy"
			}
			if e := deploy(); e == nil {
				t.Fatal("健康检查失败仍上线")
			}
			view, e := h.bff.loadReleases(t.Context())
			if e != nil || view.Batches[0].Status != "failed" || view.Batches[1].Status != "active" {
				t.Fatal(view, e)
			}
			previous := view.Batches[1]
			if e = deploy(); e != nil {
				t.Fatal(e)
			}
			view, e = h.bff.loadReleases(t.Context())
			if e != nil {
				t.Fatal(e)
			}
			current := view.Batches[0]
			rollback := func(body map[string]any, want int) {
				body["id"] = current.ID
				resp, out := h.do(t, "POST", "/api/projects/p1/orch/rollback", body, RoleSA)
				if resp.StatusCode != want || want == 409 && out["restoreRequired"] != true {
					t.Fatal(resp.StatusCode, out)
				}
			}
			n := len(cli.calls)
			rollback(map[string]any{}, 409)
			rollback(map[string]any{"restoreSnapshot": true, "snapshotRef": "wrong"}, 409)
			if n != len(cli.calls) {
				t.Fatal("未确认就执行恢复")
			}
			rollback(map[string]any{"restoreSnapshot": true, "snapshotRefs": current.Remote.SnapshotRefs}, 200)
			all := strings.Join(cli.calls[n:], " ")
			expect := "--force-recreate"
			if mode == "helm" {
				expect = fmt.Sprintf("helm rollback ginloop-p1-sit %d -n", previous.Remote.HelmRevision)
			}
			if !strings.Contains(all, expect) || !strings.Contains(all, "pg_restore") {
				t.Fatal(all)
			}
			view, e = h.bff.loadReleases(t.Context())
			if e != nil || view.Batches[0].Status != "rolledback" || view.Batches[2].Status != "active" {
				t.Fatal(view, e)
			}
			snap, err := h.bff.obsSnapshot(t.Context(), domain.ObservabilityProfile{Proj: "p1", Env: "SIT"})
			if err != nil || snap.BatchID != previous.ID || len(snap.Targets) != 12 {
				t.Fatal(err, snap)
			}
			if mode == "helm" {
				data, err := snap.Kubernetes(domain.ObservabilityProfile{Namespace: "monitoring"})
				if err != nil || !strings.Contains(string(data), "app: ginloop-p1-sit-asset") || !strings.Contains(string(data), "ginloop-p1-sit-asset.heating-sit.svc:8080") || !strings.Contains(string(data), "namespaceSelector:") {
					t.Fatal(err, string(data))
				}
			} else if snap.Targets[0].Address != "asset:8080" {
				t.Fatal(snap)
			}
			t.Setenv("I3_JOINT_UAT_MODE", "helm")
			t.Setenv("I3_JOINT_UAT_SNAPSHOTS", t.TempDir())
			resp, out := h.do(t, "POST", "/api/projects/p1/orch/advance", map[string]string{"from": previous.ID, "to": "UAT"}, RoleSA)
			if resp.StatusCode != 201 {
				t.Fatal(resp.StatusCode, out)
			}
			view, e = h.bff.loadReleases(t.Context())
			if e != nil || view.Batches[0].Remote.DeployMode != "helm" || view.Batches[0].Units[2].ImageRef != previous.Units[2].ImageRef {
				t.Fatal(view, e)
			}
		})
	}
}
