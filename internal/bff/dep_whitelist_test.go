package bff

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

func TestDepWhitelistLifecycle(t *testing.T) {
	h := newHarness(t)
	handler := h.bff.Handler()
	const route = "/api/ops/deps/whitelist"
	call := func(role Role, path, body string, want int) store.DepWhitelistEntry {
		rec := archiveRequest(t, handler, role, "POST", route+path, body)
		if rec.Code != want {
			t.Fatalf("%s %d: %s", path, rec.Code, rec.Body.String())
		}
		var e store.DepWhitelistEntry
		if want < 300 {
			if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil {
				t.Fatal(err)
			}
		}
		return e
	}
	body := `{"ecosystem":"npm","coord":"dayjs","version":"1.2.3","license":"MIT","reason":"日期"}`
	call(RoleSA, "", strings.Replace(body, "1.2.3", "^4.0.0", 1), 400)
	e := call(RoleSA, "", body, 201)
	prefix := "/" + e.ID
	call(RolePA, prefix+"/approve", "", 403)
	call(RoleSA, prefix+"/sync-cache", "", 400)
	if call(RoleSA, prefix+"/approve", "", 200).Status != "approved" {
		t.Fatal(e)
	}
	t.Setenv("I3_APPROVED_NPM_CACHE", "")
	call(RoleSA, prefix+"/sync-cache", "", 502)
	mirror := t.TempDir()
	t.Setenv("I3_APPROVED_NPM_CACHE", t.TempDir())
	t.Setenv("I3_NPM_MIRROR", mirror)
	dir := filepath.Join(mirror, "dayjs", "-")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, "dayjs-1.2.3.tgz"))
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	pkg := []byte(`{"name":"dayjs","version":"1.2.3"}`)
	if err := tw.WriteHeader(&tar.Header{Name: "package/package.json", Size: int64(len(pkg)), Mode: 0644}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(pkg); err != nil {
		t.Fatal(err)
	}
	if tw.Close() != nil || gz.Close() != nil || f.Close() != nil {
		t.Fatal("测试包写入失败")
	}
	synced := call(RoleSA, prefix+"/sync-cache", "", 200)
	if !synced.CacheReady || len(synced.SHA256) != 64 || !h.bff.depAllowed(t.Context(), unitStackJavaVue)(e.Dependency()) {
		t.Fatal(synced)
	}
	rec := archiveRequest(t, handler, RoleSA, "GET", route, "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), synced.SHA256) {
		t.Fatal(rec.Body.String())
	}
	if call(RoleSA, prefix+"/revoke", "", 200).Status != "revoked" {
		t.Fatal(e)
	}
	call(RoleSA, prefix+"/sync-cache", "", 400)
}
func TestAIReworkProtectedFilesWhitelist(t *testing.T) {
	const path = "frontend/package.json"
	base := map[string]string{path: `{"dependencies":{"vue":"3.5.13"}}`}
	patch := reworkPatchSet{Files: map[string]string{path: `{"dependencies":{"vue":"3.5.13","dayjs":"1.2.3"}}`}}
	for _, approved := range []bool{false, true} {
		allow := func(d domain.Dependency) bool { return approved && d.Coord == "dayjs" }
		_, _, err := reworkApplyPatchBlocks(unitStackJavaVue, base, base, patch, allow)
		if (err == nil) != approved {
			t.Fatal(err)
		}
		ws := reworkNewWorkspace(nil, "", "", "", unitStackJavaVue, 1, base, nil)
		ws.allowed = allow
		_, err = ws.toolWriteFile(path, patch.Files[path])
		if (err == nil) != approved {
			t.Fatal(err)
		}
	}
}

func TestStoryCodegenDependencyGuards(t *testing.T) {
	t.Setenv("I3_REWORK_MAX_FILE_BYTES", "")
	const path = "backend/pom.xml"
	const block = "<!-- HUMAN-CUSTOM-START:manual -->\n\n<!-- HUMAN-CUSTOM-END:manual -->"
	const approved = "<dependency><groupId>a</groupId><artifactId>b</artifactId><version>1.2.3</version></dependency>"
	pom := "<project><!--" + strings.Repeat("x", 300<<10) + "--><dependencies>\n" + block + "\n</dependencies></project>"
	base := map[string]string{path: pom}
	allow := func(d domain.Dependency) bool { return d.Coord == "a:b" && d.Version == "1.2.3" }
	for _, tc := range []struct {
		target, insert string
		ok             bool
	}{
		{"</dependencies>", approved, true},
		{"</dependencies>", strings.Replace(approved, "1.2.3", "1.2.4", 1), false},
		{"<!-- HUMAN-CUSTOM-END:manual -->", approved + "\n", false},
	} {
		ws := reworkNewWorkspace(nil, "", "", "", unitStackJavaVue, 1, base, nil)
		ws.allowed = allow
		replace := tc.insert + tc.target
		_, err := ws.toolEditFile(path, tc.target, replace)
		if (err == nil) != tc.ok || !tc.ok && ws.workingFiles[path] != pom {
			t.Fatalf("工具编辑 %s: %v", tc.target, err)
		}
		patch := reworkPatchSet{Patches: map[string][]reworkSearchReplace{path: {{Search: tc.target, Replace: replace}}}}
		result, _, err := reworkApplyPatchBlocks(unitStackJavaVue, base, base, patch, allow)
		if (err == nil) != tc.ok || tc.ok && result[path] != ws.workingFiles[path] {
			t.Fatalf("局部补丁 %s: %v", tc.target, err)
		}
	}
}
