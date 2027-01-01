package domain

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestProtoSemantic(t *testing.T) {
	raw := []byte(`<style>:root {--bg:#fff} [data-theme="dark"] {--bg:#111}</style>
 <nav><a href="/monitor">监测</a></nav>
 <main data-page="P2-01" data-route="/monitor"><div class="filters"><input name="stationCode"><select id="dateRange"></select></div>
 <table><tr><th>站点</th></tr></table>
 <div data-drawer="detail"><section data-drawer="history"><span data-metric="supplyTemp" data-unit="℃">供温</span></section></div></main>
 <div data-page="P2-02" data-route="/alerts"><h1>告警</h1></div>`)
	s := ParsePrototypeSemantic("demo.html", raw)
	if !s.ZeroCDNPassed || s.Themes.Dark["--bg"] != "#111" || s.Themes.Light["--bg"] != "#fff" || len(s.Pages) != 2 {
		t.Fatal(s)
	}
	p := s.Pages[0]
	if p.PageID != "P2-01" || p.Title != "监测" || p.DrawerDepth != 2 || len(p.Filters) != 2 || p.Columns[0] != "站点" || !p.MetricFields[0].RequireDataComplete {
		t.Fatal(p)
	}
	raw = append(raw, []byte(`<script src="https://cdn.example/app.js"></script><link href="//cdn.example/app.css">`)...)
	s = ParsePrototypeSemantic("demo.html", raw)
	if s.ZeroCDNPassed || len(s.ExternalLinks) != 2 {
		t.Fatal(s)
	}
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("无 python3")
	}
	path := filepath.Join(t.TempDir(), "demo.html")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("python3", "-B", "-c", "import sys,json,prototype;print(json.dumps(prototype.extract_semantic_spec(sys.argv[1])))", path)
	cmd.Dir = "../../.agents/skills/i3-pbc/scripts"
	out, err := cmd.CombinedOutput()
	var py PrototypeSemanticSpec
	if err != nil || json.Unmarshal(out, &py) != nil || !reflect.DeepEqual(s, py) {
		t.Fatalf("go=%+v python=%s %v", s, out, err)
	}
}
func TestDepWhitelistDiff(t *testing.T) {
	allow := func(d Dependency) bool { return (d.Coord == "a:b" || d.Coord == "dayjs") && d.Version == "1.2.3" }
	base := `<project><parent>fixed</parent><dependencies></dependencies><build/></project>`
	next := strings.Replace(base, "</dependencies>", "<dependency><groupId>a</groupId><artifactId>b</artifactId><version>1.2.3</version></dependency></dependencies>", 1)
	if err := ValidatePomWhitelistDiff(base, next, allow); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{strings.Replace(next, "fixed", "bad", 1), strings.Replace(next, "<build/>", "<build>bad</build>", 1), strings.Replace(next, "</dependency>", "<scope>system</scope></dependency>", 1), strings.Replace(next, "1.2.3", "1.2.4", 1)} {
		if ValidatePomWhitelistDiff(base, bad, allow) == nil {
			t.Fatal(bad)
		}
	}
	pkg := `{"dependencies":{"vue":"3.5.13"}}`
	added := `{"dependencies":{"vue":"3.5.13","dayjs":"1.2.3"}}`
	if ValidatePackageJSONWhitelistDiff(pkg, added, allow) != nil {
		t.Fatal(added)
	}
	for _, bad := range []string{"^4.0.0", "~1.2.3", "*", "LATEST", "1.2.3-SNAPSHOT", "1.2.3-rc-SNAPSHOT", "1.x", "file:foo"} {
		if ValidatePackageJSONWhitelistDiff(pkg, strings.Replace(added, "1.2.3", bad, 1), func(Dependency) bool { return true }) == nil {
			t.Error(bad)
		}
	}
	for _, bad := range []string{`{"dependencies":{"dayjs":"1.2.3"}}`, `{"dependencies":{"vue":"3.5.13","dayjs":"1.2.3"},"scripts":{}}`, `{"dependencies":{"vue":"3.5.13","other":"1.2.3"}}`} {
		if ValidatePackageJSONWhitelistDiff(pkg, bad, allow) == nil {
			t.Error(bad)
		}
	}
}
