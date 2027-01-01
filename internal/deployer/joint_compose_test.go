package deployer

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

type jointFake struct {
	calls []string
	fail  string
	units []JointUnit
}

func (f *jointFake) Run(_ context.Context, c Command) ([]byte, error) {
	cmd := c.Name + " " + strings.Join(c.Args, " ")
	f.calls = append(f.calls, cmd)
	if f.fail != "" && strings.Contains(cmd, f.fail) {
		f.fail = ""
		return nil, errors.New("secret")
	}
	args := c.Args
	last := args[len(args)-1]
	switch {
	case strings.Contains(cmd, " port "):
		return []byte("127.0.0.1:8800"), nil
	case strings.Contains(cmd, " ps -q "):
		return []byte(last), nil
	case c.Name == "helm":
		return []byte(`{"name":"ginloop-p-sit","version":7}`), nil
	case c.Name == "flyway" && last == "info":
		return []byte(`{"migrations":[{"state":"Pending","version":"1"}]}`), nil
	case c.Name == "pg_dump" || c.Name == "mysqldump":
		for _, arg := range args {
			if strings.HasPrefix(arg, "--file=") || strings.HasPrefix(arg, "--result-file=") {
				_, path, _ := strings.Cut(arg, "=")
				return nil, os.WriteFile(path, []byte("snapshot"), 0600)
			}
		}
	}
	for _, u := range f.units {
		if c.Name == "kubectl" && strings.Contains(cmd, u.AppID) {
			return []byte(u.Image), nil
		}
		if last == u.ID {
			return []byte(fmt.Sprintf(`{"Image":%q,"Labels":{"org.ginloop.commit":"c1"}}`, u.Image)), nil
		}
	}
	return nil, nil
}
func jointFixture(t *testing.T) JointDeploySpec {
	s := JointDeploySpec{Batch: "REL-01", Name: "ginloop-p-sit", Namespace: "sit", Root: "../..", Dir: t.TempDir(), Environment: "sit", Middleware: MiddlewareBindings{Network: "ginloop-shared-net", Components: t.TempDir(), RedisAddr: "ginloop-redis:6379", PostgresHost: "pg16-shared"}}
	for i := 1; i <= 3; i++ {
		id := fmt.Sprintf("pbc-%02d", i)
		s.Units = append(s.Units, JointUnit{ID: id, AppID: s.Name + "-" + id, Port: 8080, Health: "/healthz", Schema: strings.ReplaceAll(id, "-", "_"), Order: i, Commit: "c1", Image: "registry.local/p/" + id + "@sha256:" + strings.Repeat("a", 64), Env: map[string]string{"PBC_JDBC_URL": "jdbc:postgresql://pg16-shared/postgres", "GINLOOP_TRUST_GATEWAY_HEADERS": "true"}})
	}
	return s
}
func checkRender(t *testing.T, b []byte, e error) {
	var y map[string]any
	if e != nil || yaml.Unmarshal(b, &y) != nil || strings.Count(string(b), "@sha256:") != 3 || !strings.Contains(string(b), "PBC_JDBC_URL") {
		t.Fatal(e, string(b))
	}
}
func TestJointCompose(t *testing.T) {
	s := jointFixture(t)
	f := &jointFake{units: s.Units}
	d := ComposeJointDeployer{f}
	b, e := d.Render(s)
	checkRender(t, b, e)
	if strings.Count(string(b), "daprio/daprd") != 3 || !strings.Contains(string(b), "ginloop-shared-net") {
		t.Fatal(string(b))
	}
	out, e := d.Deploy(t.Context(), s)
	if e != nil {
		t.Fatal(e)
	}
	if _, ok := os.LookupEnv("I3_CHECK_RENDER"); ok {
		cmd := exec.Command("docker", "compose", "-p", s.Name, "-f", filepath.Join(s.Dir, "compose.joint.yaml"), "config", "-q")
		if raw, e := cmd.CombinedOutput(); e != nil {
			t.Fatal(e, string(raw))
		}
	}
	s.Previous = &JointRollbackSpec{Target: s, ManifestDigest: out.RenderedManifestDigest}
	f.fail = "port pbc-03"
	if _, e = d.Deploy(t.Context(), s); e == nil || !strings.Contains(strings.Join(f.calls, " "), "--force-recreate") || strings.Contains(e.Error(), "secret") {
		t.Fatal(e, f.calls)
	}
	f.fail = "port pbc-02"
	s.Previous = nil
	if _, e = d.Deploy(t.Context(), s); e == nil || !strings.Contains(f.calls[len(f.calls)-1], "down --remove-orphans") {
		t.Fatal(e, f.calls)
	}
	s.Units[1].Image = "repo:latest"
	if _, e = d.Render(s); e == nil {
		t.Fatal("可变镜像")
	}
}
