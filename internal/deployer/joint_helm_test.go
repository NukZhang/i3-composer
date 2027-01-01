package deployer

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestJointHelm(t *testing.T) {
	s := jointFixture(t)
	f := &jointFake{units: s.Units}
	d := HelmJointDeployer{f}
	s.Units[0].HasMigrations = true
	s.Units[0].SQL = map[string]string{"V1__a.sql": "select 1;"}
	b, e := d.Render(s)
	checkRender(t, b, e)
	out, e := d.Deploy(t.Context(), s)
	if e != nil || out.HelmRevision != 7 || !strings.Contains(f.calls[0], "--atomic --wait") {
		t.Fatal(out, e, f.calls)
	}
	if _, ok := os.LookupEnv("I3_CHECK_RENDER"); ok {
		cmd := exec.Command("helm", "template", "../../deploy/helm/ginloop-release", "-f", filepath.Join(s.Dir, "values.rendered.yaml"))
		raw, e := cmd.CombinedOutput()
		if e != nil || strings.Count(string(raw), "dapr.io/enabled") != 3 || !strings.Contains(string(raw), "pre-install,pre-upgrade") {
			t.Fatal(e, string(raw))
		}
	}
	s.Previous = &JointRollbackSpec{Target: s, Revision: 4}
	f.fail = "rollout status deployment/ginloop-p-sit-pbc-02"
	if _, e = d.Deploy(t.Context(), s); e == nil || !strings.Contains(strings.Join(f.calls, " "), "helm rollback ginloop-p-sit 4 -n sit --wait") {
		t.Fatal(e, f.calls)
	}
}
