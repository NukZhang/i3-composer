package domain

import (
	"reflect"
	"strings"
	"testing"
)

func TestPortalManifest(t *testing.T) {
	m, err := ParseCapabilityManifest([]byte(maintenanceManifest))
	if err != nil {
		t.Fatal(err)
	}
	m.Portal.Menus = append(m.Portal.Menus, ManifestMenu{ID: "first", Title: "一级", GroupOrder: -1})
	env := PortalEnvironment{"p", "uat", "非生产", "uat"}
	u := PortalUnit{ID: m.Metadata.ID, Kind: "pbc", ManifestDigest: "lock"}
	batches := []PortalBatch{{"b", "p", "uat", "active", []PortalUnit{u}}, {"old", "p", "uat", "rolledback", []PortalUnit{{ID: "gone"}}}}
	ms := map[PortalLock]*CapabilityManifest{{"b", u.ID}: &m}
	build := func() PortalManifest { return BuildPortalManifest(env, batches, ms, nil, NonProdTestContext{}) }
	a := build()
	if !reflect.DeepEqual(a, build()) || len(a.Menus) != 2 || a.Menus[0].ID != "first" || len(a.MicroApps) != 1 {
		t.Fatal(a)
	}
	batches[0].Units[0].ManifestDigest = "other"
	if a.ETag == build().ETag {
		t.Fatal("锁变化未刷新")
	}
	delete(ms, PortalLock{"b", u.ID})
	if b := build(); len(b.Menus) != 0 || b.MicroApps[0].ManifestStatus != "unknown" {
		t.Fatal(b)
	}
}

func TestLegacyRedirect(t *testing.T) {
	rule := func(id, s, d string) LegacyRedirectRule {
		return LegacyRedirectRule{ID: id, SourcePattern: s, TargetTemplate: d, StatusCode: 301, PreserveQuery: true}
	}
	rs := []LegacyRedirectRule{rule("wild", "/old/*rest", "/docs/*rest"), rule("param", "/old/:id", "/asset/:id"), rule("exact", "/old/home", "/home")}
	if err := ValidateRedirectRules(rs); err != nil {
		t.Fatal(err)
	}
	for s, want := range map[string]string{"/old/home": "/home", "/old/42?q=1": "/asset/42?q=1", "/old/a/b": "/docs/a/b", "/other": ""} {
		got, err := ResolveLegacyRedirect(rs, s)
		if err != nil || got.Target != want {
			t.Fatal(s, got, err)
		}
	}
	for _, bad := range []string{"//evil", "https://evil.example", "javascript:alert(1)", "/\\evil", "/%2fhost", "/a\r\n", "/a/:unknown", "/old/:id", "/../a"} {
		if ValidateRedirectRules([]LegacyRedirectRule{rule("r", "/old/:id", bad)}) == nil {
			t.Error(bad)
		}
	}
	chain := []LegacyRedirectRule{rule("a", "/a", "/b"), rule("b", "/b", "/c"), rule("c", "/c", "/d")}
	if err := ValidateRedirectRules(chain); err != nil {
		t.Fatal(err)
	}
	if got, err := ResolveLegacyRedirect(chain, "/a"); err != nil || got.Target != "/d" {
		t.Fatal(got, err)
	}
	for _, extra := range []LegacyRedirectRule{rule("d", "/d", "/e"), rule("d", "/d", "/a"), rule("d", "/a", "/e"), {ID: "f", SourcePattern: "/f", TargetTemplate: "/g", StatusCode: 303}} {
		if ValidateRedirectRules(append(chain, extra)) == nil {
			t.Fatal(extra)
		}
	}
	routes, err := ExportPortalRoutes(PortalEnvironment{EnvID: "uat"}, rs, "bff")
	if err != nil || len(routes) != 4 || routes[0]["uri"] != "/portal-manifest.json" {
		t.Fatal(routes, err)
	}
	plugin := routes[2]["plugins"].(map[string]any)["redirect"].(map[string]any)
	if plugin["regex_uri"].([]string)[1] != "/asset/$1" || plugin["ret_code"] != 301 {
		t.Fatal(plugin)
	}
}

func TestNonProdContext(t *testing.T) {
	for _, e := range []PortalEnvironment{{Tier: "PROD"}, {Tier: "Production"}, {EnvName: "生产环境"}, {EnvID: "prod"}} {
		if !e.Production() {
			t.Fatal(e)
		}
	}
	if (PortalEnvironment{EnvName: "非生产环境"}).Production() {
		t.Fatal("误判")
	}
	p := NonProdContextPreset{ID: "x", UserID: "u", Roles: []string{"a", "b"}}
	c := NonProdTestContext{true, "x", []NonProdContextPreset{p}}
	h, err := BuildSecurityContextHeaders(PortalEnvironment{ProjectID: "p"}, c, "")
	if err != nil || len(h) != 5 || h["X-Tenant-Id"] != "default" || h["X-User-Roles"] != "a,b" {
		t.Fatal(h, err)
	}
	for _, id := range []string{"", "x", strings.Repeat("\n", 2)} {
		c.Presets = append(c.Presets[:1], NonProdContextPreset{ID: id, UserID: "u"})
		if c.Validate() == nil {
			t.Fatal(id)
		}
	}
}
