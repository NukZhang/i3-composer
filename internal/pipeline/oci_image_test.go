package pipeline

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/zhangkun/i3-composer/internal/artifacts"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
)

func TestOCIImageRegistryReadback(t *testing.T) {
	for _, scenario := range []string{"ok", "missing", "mismatch", "rejected"} {
		t.Run(scenario, func(t *testing.T) {
			payload := []byte("jar")
			digest := artifacts.DigestOf([]byte("manifest"))
			repo := "registry.test/team/asset"
			useBacklogTestDockerSocket(t, func(w http.ResponseWriter, r *http.Request) {
				path := strings.TrimPrefix(r.URL.Path, backlogDockerAPI)
				if path != "/build" && r.Header.Get("X-Registry-Auth") == "" {
					t.Error("缺少认证")
				}
				switch path {
				case "/build":
					var labels map[string]string
					if json.Unmarshal([]byte(r.URL.Query().Get("labels")), &labels) != nil || len(labels) != 5 || labels["org.ginloop.artifact-digest"] != artifacts.DigestOf(payload) || labels["org.ginloop.manifest-digest"] != digest || labels["org.ginloop.tag"] != "v1" || labels["org.ginloop.commit"] != "c1" || labels["org.ginloop.unit"] != "asset" {
						t.Error(labels)
					}
					tr := tar.NewReader(r.Body)
					if _, err := tr.Next(); err != nil {
						t.Error(err)
					}
					raw, _ := io.ReadAll(tr)
					if !bytes.Equal(raw, payload) {
						t.Error("制品不符")
					}
					if _, err := tr.Next(); err != nil {
						t.Error(err)
					}
					raw, _ = io.ReadAll(tr)
					if !bytes.Contains(raw, []byte("21-jre")) {
						t.Error("JRE 版本错误")
					}
					fmt.Fprintln(w, `{"stream":"done"}`)
				case "/images/" + repo + "/push":
					if scenario == "rejected" {
						fmt.Fprintln(w, `{"error":"secret-plaintext"}`)
						return
					}
					if scenario == "missing" {
						fmt.Fprintln(w, `{"status":"latest"}`)
						return
					}
					fmt.Fprintf(w, `{"aux":{"Digest":%q}}`, digest)
				case "/distribution/" + repo + "@" + digest + "/json":
					got := digest
					if scenario == "mismatch" {
						got = artifacts.DigestOf(nil)
					}
					fmt.Fprintf(w, `{"Descriptor":{"digest":%q}}`, got)
				default:
					t.Errorf("意外请求 %s", path)
					w.WriteHeader(404)
				}
			})
			t.Setenv("I3_OCI_DOCKER_SOCKET", os.Getenv("BACKLOG_RUN_DOCKER_SOCKET"))
			b, err := NewOCIBuilder("registry.test/team", "test", "secret-plaintext")
			if err != nil {
				t.Fatal(err)
			}
			r, err := b.BuildAndPush(t.Context(), OCIBuildRequest{Unit: "asset", Tag: "v1", Commit: "c1", ManifestDigest: digest, ArtifactDigest: artifacts.DigestOf(payload), Payload: payload, Kind: "jar"})
			if scenario == "ok" {
				if err != nil || r.ImageRef != repo+"@"+digest || r.ImageDigest != digest {
					t.Fatal(r, err)
				}
			} else if err == nil || strings.Contains(err.Error(), "secret-plaintext") {
				t.Fatal("必须拒绝且不回显密钥")
			}
		})
	}
}
func TestOCIImageStatic(t *testing.T) {
	for _, name := range []string{"dist/index.html", "../index.html"} {
		var buf bytes.Buffer
		z := zip.NewWriter(&buf)
		w, _ := z.Create(name)
		fmt.Fprint(w, "hello")
		z.Close()
		_, err := ociContext(OCIBuildRequest{Kind: "vue", Payload: buf.Bytes()})
		if (err == nil) != (name == "dist/index.html") {
			t.Fatal(name, err)
		}
	}
}
