package domain

import (
	"strings"
	"testing"
)

func TestSpecSyncDiff(t *testing.T) {
	for _, tc := range []struct{ base, platform, repo, want string }{
		{"", "p", "", "push_ready"}, {"", "", "r", "pull_ready"}, {"b", "p", "b", "push_ready"}, {"b", "b", "r", "pull_ready"}, {"b", "p", "r", "conflict"}, {"", "p", "r", "conflict"}, {"b", "x", "x", "unchanged"}, {"b", "b", "", "pull_ready"},
	} {
		m := func(sha string) map[string]string { return map[string]string{"plan.md": sha} }
		d := EvaluateSpecSync(m(tc.base), m(tc.platform), m(tc.repo))
		if len(d.Files) != 3 || d.Files[1].State != tc.want || d.Conflict != (tc.want == "conflict") {
			t.Fatalf("%v: %+v", tc, d)
		}
	}
}

func TestSpecSyncLayout(t *testing.T) {
	m := SpecSyncManifest{Items: map[string]SpecFeature{"A": {FeatureDir: "specs/001-a"}}}
	for active, want := range map[string]string{"specs/001-a": "specs/B", "specs/002-b": "specs/002-b", ".specify/specs/B": ".specify/specs/B", "specs/../foo": "", "/etc": "", "specs/..": "", "specs/x\\y": ""} {
		got, err := m.Directory("B", active)
		if got != want || (err != nil) != (want == "") {
			t.Fatalf("%q: %q %v", active, got, err)
		}
	}
	body := "---\nname: title\n---\n # 中文\r\n"
	if got := StripSpecSyncHeader(SpecMarkdown(body, "B", 12)); got != body {
		t.Fatal(got)
	}
	raw := AttachSpecSyncHeader(body, "B", 12)
	if StripSpecSyncHeader(raw) != body || !strings.Contains(raw, SpecSHA(body)) {
		t.Fatal(raw)
	}
	for _, bad := range []string{body, "<!-- i3-spec-sync: -->\nbody", "<!-- i3-spec-sync: { -->\nbody"} {
		if StripSpecSyncHeader(bad) != bad {
			t.Fatal(bad)
		}
	}
}
