package bff

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/store"
)

const manifestYAML = `apiVersion: ginloop.io/v1alpha1
kind: CapabilityManifest
metadata: {id: heating, slug: pbc02, name: 维护, version: 1.0.0, assetKind: pbc}
northSouth:
  prefix: /api/v1/pbc02
  routes:
    - id: sample
      method: GET
      externalPath: /api/v1/pbc02/sample/{code}
      internalPath: /api/sample/{code}
`

func TestCapabilityManifestHTTP(t *testing.T) {
	h := newHarness(t)
	proj := createOverviewProject(t, h, "供热项目")
	createProjectUnit(t, h, proj, "heating", "维护管理")
	const url = "/api/units/heating/manifest"
	check := func(method, path string, body any, role Role, status int) map[string]any {
		t.Helper()
		res, out := h.do(t, method, path, body, role)
		if res.StatusCode != status {
			t.Fatalf("%s %s: %d %v", method, path, res.StatusCode, out)
		}
		return out
	}
	load := func(id string) []store.Fact {
		t.Helper()
		facts, err := h.st.Load(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		return facts
	}
	before := load("heating")
	v, err := store.Project("heating", before)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(v)
	if err != nil || strings.Contains(string(raw), "capabilityManifest") {
		t.Fatal("旧投影改变", err)
	}
	if check("GET", url, nil, RolePA, 200)["unknown"] != true {
		t.Fatal("未登记误判")
	}
	check("GET", "/api/units/missing/manifest", nil, RolePA, 404)
	check("PUT", url, map[string]string{"yaml": manifestYAML}, "", 403)
	for _, bad := range []string{"invalid", strings.ReplaceAll(manifestYAML, "assetKind: pbc", "assetKind: model"), strings.ReplaceAll(manifestYAML, "heating", "other"), strings.ReplaceAll(manifestYAML, "/api/v1/pbc02/sample", "/api/sample"), manifestYAML + "apiKey: sk-proj-secretvalue"} {
		out := check("PUT", url, map[string]string{"yaml": bad}, RolePA, 400)
		data, _ := json.Marshal(out)
		if strings.Contains(string(data), "secretvalue") {
			t.Fatal("响应回显密钥")
		}
	}
	if !reflect.DeepEqual(before, load("heating")) {
		t.Fatal("非法请求留下事实")
	}
	for _, version := range []string{"1.0.0", "1.1.0"} {
		doc := strings.ReplaceAll(manifestYAML, "1.0.0", version)
		saved := check("PUT", url, map[string]string{"yaml": doc + "# omitted comment\n"}, RolePA, 200)
		if got := check("GET", url, nil, RolePA, 200); !reflect.DeepEqual(got, saved) {
			t.Fatal(got, saved)
		}
	}
	facts := load("heating")
	last := facts[len(facts)-1]
	if len(facts) != len(before)+2 || last.Type != store.FactCapabilityManifestSaved || last.Actor != RolePA.String() {
		t.Fatal(last)
	}
	view, err := store.Project("heating", facts)
	if err != nil || view.CapabilityManifest == nil || view.CapabilityManifest.Manifest.Metadata.Version != "1.1.0" || view.CapabilityManifest.Manifest.Runtime.Port != 8080 {
		t.Fatal(view, err)
	}
	validate := "/api/projects/" + proj + "/manifests/validate"
	other := createOverviewProject(t, h, "另一个项目")
	createProjectUnit(t, h, other, "outside", "其他")
	check("PUT", "/api/units/outside/manifest", map[string]string{"yaml": strings.ReplaceAll(manifestYAML, "heating", "outside")}, RolePA, 200)
	if out := check("POST", validate, nil, RolePA, 200); len(out["errors"].([]any)) != 0 || out["unknown"] == true {
		t.Fatal(out)
	}
	createProjectUnit(t, h, proj, "energy", "能碳")
	check("PUT", "/api/units/energy/manifest", map[string]string{"yaml": strings.ReplaceAll(manifestYAML, "heating", "energy")}, RolePA, 200)
	energy := load("energy")
	if out := check("POST", validate, map[string]any{}, RolePA, 200); len(out["errors"].([]any)) == 0 {
		t.Fatal(out)
	}
	naked := strings.ReplaceAll(manifestYAML, "/api/v1/pbc02/sample", "/api/sample")
	second := strings.NewReplacer("pbc02", "pbc03", "heating", "energy", "{code}", ":id").Replace(naked)
	out := check("POST", validate, map[string]any{"manifests": []string{naked, second}}, RolePA, 200)
	errors := out["errors"].([]any)
	if len(errors) != 3 || errors[0].(map[string]any)["code"] != "NAKED_ROUTE_PREFIX" || errors[2].(map[string]any)["code"] != "ROUTE_COLLISION" {
		t.Fatal(out)
	}
	check("POST", validate, map[string]any{"manifests": []string{"bad"}}, RolePA, 400)
	check("POST", "/api/projects/missing/manifests/validate", nil, RolePA, 404)
	if !reflect.DeepEqual(facts, load("heating")) || !reflect.DeepEqual(energy, load("energy")) {
		t.Fatal("联检改变单元账本")
	}
}
