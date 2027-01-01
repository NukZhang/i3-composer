package pipeline

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/deployer"
	"github.com/zhangkun/i3-composer/internal/domain"
)

func browserFixture(t *testing.T) (*Pipeline, BrowserJob) {
	t.Helper()
	p := &Pipeline{Store: artifacts.New(t.TempDir()), Work: t.TempDir()}
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for name, body := range map[string]string{"package.json": nodeManifest, nodeEntry: `import http from 'node:http'
const [host,port]=process.env.ADDR.split(':')
http.createServer((req,res)=>{
  res.setHeader('Content-Type','text/html;charset=utf-8')
  res.end(req.url==='/'?'<main>中文</main>':'<main style="background:black;height:200px">中文</main>')
}).listen(+port,host,()=>console.error('listen='+process.env.ADDR))`} {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	put := func(b []byte) string {
		d, _, err := p.Store.Put(b)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	plan := domain.NodeExecutionPlan()
	j, err := NewBrowserJob(domain.Commit{No: "1", Digest: put(buf.Bytes()), Execution: &plan}, put([]byte("<main>中文</main>")), map[string]string{"docs/prototype/mapping.json": `{"pages":[{"pageId":"root","route":"/"},{"pageId":"other","route":"/other","selector":"main"}]}`}, BrowserOptions{RunVisual: true, RunE2E: true})
	if err != nil {
		t.Fatal(err)
	}
	return p, j
}
func TestBrowserAcceptanceDockerLive(t *testing.T) {
	if os.Getenv("I3_VERIFY_LIVE") != "1" {
		t.Skip("需要独立 Docker Engine 与 e2e 镜像")
	}
	p, j := browserFixture(t)
	d, e := p.browserAcceptance(t.Context(), j, "docker", func(ctx context.Context, j BrowserJob, a, b string) error {
		err := p.browserDocker(ctx, j, a, b)
		if err != nil {
			t.Log(err)
		}
		return err
	})
	t.Logf("%+v", d)
	if d.Status != "completed" || d.UnhandledDiffs != 1 || d.Pages[0].DiffPixels != 0 || e.Status != "skipped" {
		t.Fatal(d, e)
	}
}
func TestBrowserAcceptance(t *testing.T) {
	p, j := browserFixture(t)
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, 1680, 1000))); err != nil {
		t.Fatal(err)
	}
	run := func(ctx context.Context, j BrowserJob, app, out string) error {
		counts := []int{}
		if j.HTML != "" {
			for i := range j.Routes {
				counts = append(counts, 8400+i)
				for _, kind := range []string{"baseline", "actual", "diff"} {
					if err := os.WriteFile(filepath.Join(out, fmt.Sprintf("%d-%s.png", i, kind)), b.Bytes(), 0600); err != nil {
						return err
					}
				}
			}
		}
		data, _ := json.Marshal(browserReport{Version: "stub", Counts: counts, Total: 2, Pass: 1, Failures: []string{"case2"}})
		return os.WriteFile(filepath.Join(out, "result.json"), data, 0600)
	}
	j.Spec = map[string]any{}
	d, e := p.browserAcceptance(t.Context(), j, "stub", run)
	if d.Status != "completed" || d.UnhandledDiffs != 1 || !d.Pages[0].Passed || d.Pages[1].Passed || d.Pages[0].DiffDigest != artifacts.DigestOf(b.Bytes()) || e.Pass != 1 {
		t.Fatal(d, e)
	}
	j.Routes = j.Routes[:1]
	d, _ = p.browserAcceptance(t.Context(), j, "stub", run)
	if d.Status != "completed" || d.UnhandledDiffs != 0 {
		t.Fatal(d)
	}
	j.Prototype = ""
	d, e = p.browserAcceptance(t.Context(), j, "stub", run)
	if d.Status != "no_prototype" || e.Status != "completed" {
		t.Fatal(d, e)
	}
	if files, err := os.ReadDir(p.Work); err != nil || len(files) != 0 {
		t.Fatal(files, err)
	}
}
func TestBrowserAcceptanceDockerCleanup(t *testing.T) {
	p, j := browserFixture(t)
	sock := filepath.Join("/tmp", filepath.Base(t.TempDir())+"-il7l5w-"+fmt.Sprint(os.Getpid())+".sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(backlogDockerSocket, sock)
	var mu sync.Mutex
	var removed []string
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	srv := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/wait") {
			cancel()
			return
		}
		if r.Method == "DELETE" {
			mu.Lock()
			removed = append(removed, r.URL.Path)
			mu.Unlock()
		}
	})}
	go srv.Serve(l)
	defer srv.Close()
	d, _ := p.browserAcceptance(ctx, j, "docker", p.browserDocker)
	mu.Lock()
	defer mu.Unlock()
	if d.Status != "error" || len(removed) != 3 || !strings.Contains(removed[2], "/networks/") {
		t.Fatal(d, removed)
	}
	if files, err := os.ReadDir(p.Work); err != nil || len(files) != 0 {
		t.Fatal(files, err)
	}
}

func TestBrowserAcceptanceManifest(t *testing.T) {
	files := map[string]string{
		"docs/prototype/manifest.json":   `{"viewports":[[1680,1000],[1200,480]]}`,
		"pbc.json":                       `{"slug":"ledger"}`,
		"database/fixtures/dataset.json": `{"cases":[]}`,
		"tests/visual/compare.cjs":       "throw Error()",
	}
	opts := BrowserOptions{RunVisual: true, RunE2E: true}
	j, err := NewBrowserJob(domain.Commit{}, "html", files, opts)
	if err != nil || len(j.Viewports) != 2 || len(j.Routes) != 1 || j.Routes[0].Route != "/" || j.Spec["slug"] != "ledger" || j.Spec["cases"] == nil {
		t.Fatal(j, err)
	}
	for _, route := range []string{"https://outside", "//outside", "/\\outside", "/?token=secret"} {
		opts.Routes = []BrowserRoute{{PageID: "bad", Route: route}}
		if _, err := NewBrowserJob(domain.Commit{}, "html", files, opts); err == nil {
			t.Fatal(route)
		}
	}
}

func TestBrowserAcceptanceLocalLive(t *testing.T) {
	if os.Getenv("I3_VERIFY_LOCAL_LIVE") != "1" {
		t.Skip("需要 Node、Playwright 和 Chromium")
	}
	p, j := browserFixture(t)
	p.Dep = deployer.New()
	t.Setenv(backlogDockerSocket, "")
	t.Setenv("I3_ACCEPTANCE_ALLOW_LOCAL", "1")
	d, e := p.VerifyBrowser(t.Context(), j)
	t.Logf("%+v", d)
	if d.Status != "completed" || d.UnhandledDiffs != 1 || d.Pages[0].DiffPixels != 0 || e.Status != "skipped" {
		t.Fatal(d, e)
	}
	if files, err := os.ReadDir(p.Work); err != nil || len(files) != 0 || len(p.Dep.Running()) != 0 {
		t.Fatal(files, err, p.Dep.Running())
	}
}
