package pipeline

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/store"
)

func TestDepOverlayCache(t *testing.T) {
	for _, eco := range []string{"maven", "npm"} {
		t.Run(eco, func(t *testing.T) {
			ctx := t.Context()
			mirror, cache, work := t.TempDir(), t.TempDir(), t.TempDir()
			check := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			write := func(path string, data []byte) {
				t.Helper()
				check(os.MkdirAll(filepath.Dir(path), 0755))
				check(os.WriteFile(path, data, 0644))
			}
			e := store.DepWhitelistEntry{ID: "demo", Coord: "demo", Version: "1.2.3", License: "MIT", Reason: "离线验证", Ecosystem: eco}
			var buf bytes.Buffer
			if eco == "maven" {
				e.Coord = "demo:demo"
				t.Setenv("I3_MAVEN_MIRROR", mirror)
				t.Setenv("I3_APPROVED_M2_CACHE", cache)
				_, names := cachePaths(e.Dependency())
				write(filepath.Join(mirror, names[0]), []byte(`<project><modelVersion>4.0.0</modelVersion><groupId>demo</groupId><artifactId>demo</artifactId><version>1.2.3</version></project>`))
				jar := zip.NewWriter(&buf)
				if JavaVueToolchainReady() {
					src := filepath.Join(work, "demo", "Lib.java")
					write(src, []byte("package demo; public class Lib {}"))
					check(exec.Command("javac", src).Run())
					class, err := os.ReadFile(filepath.Join(work, "demo", "Lib.class"))
					check(err)
					w, err := jar.Create("demo/Lib.class")
					check(err)
					_, err = w.Write(class)
					check(err)
				}
				check(jar.Close())
				write(filepath.Join(mirror, names[1]), buf.Bytes())
				write(filepath.Join(work, "pom.xml"), []byte(`<project><modelVersion>4.0.0</modelVersion><parent><groupId>org.springframework.boot</groupId><artifactId>spring-boot-starter-parent</artifactId><version>3.3.5</version></parent><groupId>example</groupId><artifactId>test</artifactId><version>1.0.0</version><dependencies><dependency><groupId>demo</groupId><artifactId>demo</artifactId><version>1.2.3</version></dependency></dependencies></project>`))
				write(filepath.Join(work, "src/main/java/App.java"), []byte("class App { demo.Lib lib; }"))
			} else {
				t.Setenv("I3_NPM_MIRROR", mirror)
				t.Setenv("I3_APPROVED_NPM_CACHE", cache)
				_, names := cachePaths(e.Dependency())
				gz := gzip.NewWriter(&buf)
				tw := tar.NewWriter(gz)
				for name, body := range map[string]string{"package.json": `{"name":"demo","version":"1.2.3","main":"index.js"}`, "index.js": "export default 42"} {
					check(tw.WriteHeader(&tar.Header{Name: "package/" + name, Mode: 0644, Size: int64(len(body))}))
					_, err := tw.Write([]byte(body))
					check(err)
				}
				check(tw.Close())
				check(gz.Close())
				write(filepath.Join(mirror, names[0]), buf.Bytes())
				write(filepath.Join(work, "frontend/package.json"), []byte(`{"dependencies":{"demo":"1.2.3"}}`))
				write(filepath.Join(work, "frontend/index.html"), []byte(`<script type="module">import answer from 'demo';console.log(answer)</script>`))
			}
			sidecar := httptest.NewServer(newATLedgerState())
			defer sidecar.Close()
			log := store.New(dapr.New(sidecar.URL), "fake")
			check(log.Ensure(ctx, "integrations"))
			record := func(kind string) { _, err := log.Append(ctx, "integrations", kind, "SA", e); check(err) }
			record(store.FactDepWhitelistProposed)
			if _, err := SyncDepCache(ctx, e); err == nil {
				t.Fatal("未审批")
			}
			record(store.FactDepWhitelistApproved)
			e.Status = "approved"
			digest, err := SyncDepCache(ctx, e)
			check(err)
			e.SHA256 = digest
			record(store.FactDepCacheSynced)
			p := &Pipeline{Log: log}
			manifest := filepath.Join(work, "pom.xml")
			if eco == "npm" {
				manifest = filepath.Join(work, "frontend/package.json")
			}
			_, err = p.overlay(ctx, eco, manifest, t.TempDir())
			check(err)
			if JavaVueToolchainReady() {
				if eco == "maven" {
					out, err := p.runMaven(ctx, work, "compile")
					if err != nil {
						t.Fatalf("%v %s", err, out)
					}
				} else {
					_, err := p.buildVueFrontend(ctx, work)
					check(err)
				}
			} else {
				t.Log("仅核验缓存，当前环境缺少 Java/Vue 离线工具链")
			}
			_, names := cachePaths(e.Dependency())
			path := filepath.Join(cache, digest, filepath.Base(names[0]))
			check(os.Chmod(path, 0644))
			write(path, []byte("bad"))
			if _, err = p.overlay(ctx, eco, manifest, t.TempDir()); err == nil {
				t.Fatal("摘要不符")
			}
			check(os.Remove(path))
			data, err := os.ReadFile(filepath.Join(mirror, names[0]))
			check(err)
			write(path, data)
			record(store.FactDepWhitelistRevoked)
			if _, err = p.overlay(ctx, eco, manifest, t.TempDir()); err == nil {
				t.Fatal("已撤销")
			}
		})
	}
}
