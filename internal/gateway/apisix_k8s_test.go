package gateway

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

type fakeCluster struct{ data string }

func (f *fakeCluster) Apply(_ context.Context, data string) error { f.data = data; return nil }
func (*fakeCluster) Health(context.Context) GatewayHealth         { return Healthy }
func TestK8s(t *testing.T) {
	a := &K8sCRDAdapter{HistoryDir: t.TempDir()}
	b := checkRender(t, a, Kubernetes, "apisix-crd.yaml")
	ctx := context.Background()
	if _, err := a.Apply(ctx, b); err == nil || a.Health(ctx) != Unknown {
		t.Fatal("未配置集群")
	}
	f := &fakeCluster{}
	a.Applier = f
	if _, err := a.Apply(ctx, b); err != nil {
		t.Fatal(err)
	}
	data := f.data
	dec := yaml.NewDecoder(strings.NewReader(data))
	counts := map[string]int{}
	for {
		var doc object
		err := dec.Decode(&doc)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		kind := doc["kind"].(string)
		if doc["apiVersion"] != "apisix.apache.org/v2" || doc["metadata"].(object)["namespace"] != "ginspace-sit" {
			t.Fatal(doc)
		}
		counts[kind]++
		if kind == "ApisixRoute" {
			for _, v := range doc["spec"].(object)["http"].([]any) {
				if v.(object)["plugin_config_name"] != profileID {
					t.Fatal(v)
				}
			}
		}
	}
	if counts["ApisixRoute"] != 4 || counts["ApisixUpstream"] != 4 || counts["ApisixPluginConfig"] != 1 {
		t.Fatal(counts)
	}
	f.data = ""
	if _, err := a.Rollback(ctx, b.BundleDigest); err != nil || f.data != data {
		t.Fatal(err)
	}
}

func TestKubectlScope(t *testing.T) {
	ctx := context.Background()
	if err := (Kubectl{}).Apply(ctx, ""); err == nil || (Kubectl{}).Health(ctx) != Unknown {
		t.Fatal("缺少 kubeconfig")
	}
	dir := t.TempDir()
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("RESULT", filepath.Join(dir, "result"))
	script := `#!/bin/sh
echo "$@" >> "$RESULT"
if [ "$3" = apply ]; then
  cat >/dev/null
  exit "$FAIL"
fi
`
	if err := os.WriteFile(filepath.Join(dir, "kubectl"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	k := Kubectl{Kubeconfig: "test-config"}
	b, err := render(heating(Kubernetes), Kubernetes)
	if err != nil {
		t.Fatal(err)
	}
	data := b.Files["apisix-crd.yaml"]
	t.Setenv("FAIL", "1")
	if k.Apply(ctx, data) == nil {
		t.Fatal("未报告应用失败")
	}
	t.Setenv("FAIL", "0")
	if err := k.Apply(ctx, data); err != nil {
		t.Fatal(err)
	}
	result, err := os.ReadFile(os.Getenv("RESULT"))
	if err != nil {
		t.Fatal(err)
	}
	log := string(result)
	if strings.Count(log, "apply --server-side -f -") != 2 || strings.Count(log, "delete ") != 1 || !strings.Contains(log, "--namespace ginspace-sit --selector ginloop.io/project=p-ginspace,ginloop.io/gateway-inventory,ginloop.io/gateway-inventory!=") {
		t.Fatal(log)
	}
}
