package pipeline

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/logsafe"
	"github.com/zhangkun/i3-composer/internal/store"
)

//go:embed scripts/browser_verify.cjs
var browserScript []byte

type BrowserRoute struct {
	PageID           string `json:"pageId"`
	Route            string `json:"route"`
	Selector         string `json:"selector,omitempty"`
	BaselineSelector string `json:"baselineSelector,omitempty"`
}
type BrowserOptions struct {
	Commit       string         `json:"commit"`
	Viewport     []int          `json:"viewport"`
	MaxDiffRatio *float64       `json:"maxDiffRatio"`
	Routes       []BrowserRoute `json:"routes"`
	RunE2E       bool           `json:"runE2E"`
	RunVisual    bool           `json:"runVisual"`
}

type BrowserJob struct {
	Head      domain.Commit  `json:"-"`
	Prototype string         `json:"-"`
	Threshold float64        `json:"-"`
	Visual    bool           `json:"-"`
	Routes    []BrowserRoute `json:"routes"`
	Viewports [][]int        `json:"viewports"`
	Spec      map[string]any `json:"spec"`
	E2E       bool           `json:"runE2E"`
	Base      string         `json:"base"`
	HTML      string         `json:"html"`
	Password  string         `json:"password"`
}

var errBrowserInput = errors.New("浏览器验收清单、路由、视口或阈值无效")

func NewBrowserJob(head domain.Commit, proto string, files map[string]string, o BrowserOptions) (BrowserJob, error) {
	j := BrowserJob{Head: head, Prototype: proto, Visual: o.RunVisual, E2E: o.RunE2E, Threshold: .005, Routes: o.Routes}
	if !j.Visual && !j.E2E {
		return j, errBrowserInput
	}
	if o.MaxDiffRatio != nil {
		j.Threshold = *o.MaxDiffRatio
	}
	if j.Threshold < 0 || j.Threshold > 1 {
		return j, errBrowserInput
	}
	if j.Visual && proto != "" {
		if len(j.Routes) == 0 {
			if raw, ok := files["docs/prototype/mapping.json"]; ok {
				var m struct {
					Routes, Pages []BrowserRoute
					Endpoint      string
				}
				if json.Unmarshal([]byte(raw), &m) != nil {
					return j, errBrowserInput
				}
				j.Routes = m.Routes
				if len(j.Routes) == 0 {
					j.Routes = m.Pages
				}
				if len(j.Routes) == 0 && m.Endpoint == "" {
					return j, errBrowserInput
				}
			}
			if len(j.Routes) == 0 {
				j.Routes = []BrowserRoute{{PageID: "root", Route: "/"}}
			}
		}
		if o.Viewport != nil {
			j.Viewports = [][]int{o.Viewport}
		} else if raw, ok := files["docs/prototype/manifest.json"]; ok {
			var m struct{ Viewports [][]int }
			if json.Unmarshal([]byte(raw), &m) != nil {
				return j, errBrowserInput
			}
			j.Viewports = m.Viewports
		}
		if len(j.Viewports) == 0 {
			j.Viewports = [][]int{{1680, 1000}}
		}
		if len(j.Routes)*len(j.Viewports) > 144 {
			return j, errBrowserInput
		}
		for _, v := range j.Viewports {
			if len(v) != 2 || v[0] < 1 || v[1] < 1 || v[0] > 4096 || v[1] > 4096 {
				return j, errBrowserInput
			}
		}
		seen := map[string]bool{}
		for _, r := range j.Routes {
			u, err := url.ParseRequestURI(r.Route)
			if err != nil || u.IsAbs() || !strings.HasPrefix(r.Route, "/") || strings.HasPrefix(r.Route, "//") || strings.ContainsAny(r.Route, "\\?\r\n") || len(r.Route) > 1024 || !backlogRunKeyPattern.MatchString(r.PageID) || seen[r.PageID] || logsafe.Text(r.Route) != r.Route || logsafe.Text(r.PageID) != r.PageID {
				return j, errBrowserInput
			}
			seen[r.PageID] = true
		}
	}
	var inputs []string
	if _, ok := files["e2e-spec.json"]; ok {
		inputs = []string{"e2e-spec.json"}
	} else if files["pbc.json"] != "" && files["database/fixtures/dataset.json"] != "" {
		inputs = []string{"pbc.json", "database/fixtures/dataset.json"}
	}
	for _, name := range inputs {
		if json.Unmarshal([]byte(files[name]), &j.Spec) != nil || j.Spec == nil {
			return j, errBrowserInput
		}
	}
	return j, nil
}

type browserReport struct {
	Counts                     []int
	Version                    string
	VisualError                bool
	Pass, Total, ConsoleErrors int
	Failures                   []string
}
type browserRunner func(context.Context, BrowserJob, string, string) error

func (p *Pipeline) VerifyBrowser(ctx context.Context, j BrowserJob) (store.VisualDiffResult, store.E2EVerifyResult) {
	if os.Getenv(backlogDockerSocket) != "" {
		return p.browserAcceptance(ctx, j, "docker", p.browserDocker)
	}
	// 仅允许受信任的本地工程显式启用进程模式，Docker 故障不得静默降级。
	if os.Getenv("I3_ACCEPTANCE_ALLOW_LOCAL") == "1" {
		return p.browserAcceptance(ctx, j, "local", p.browserLocal)
	}
	return p.browserAcceptance(ctx, j, "", nil)
}

func (p *Pipeline) browserAcceptance(ctx context.Context, j BrowserJob, sandbox string, run browserRunner) (store.VisualDiffResult, store.E2EVerifyResult) {
	ctx, cancel := context.WithTimeout(ctx, 180*time.Second)
	defer cancel()
	d := store.VisualDiffResult{Commit: j.Head.No, Digest: j.Head.Digest, PrototypeDigest: j.Prototype, MaxDiffRatio: j.Threshold, Status: "no_prototype"}
	e := store.E2EVerifyResult{Commit: j.Head.No, Digest: j.Head.Digest, Status: "skipped", Sandbox: sandbox}
	visual := j.Visual && j.Prototype != ""
	if visual {
		d.Status = "error"
		d.Error = "浏览器或原型比对执行失败"
	}
	if j.E2E && j.Spec != nil {
		e.Status = "error"
	}
	if (!visual && e.Status == "skipped") || run == nil || p == nil || p.Store == nil {
		return d, e
	}
	if visual {
		b, err := p.Store.Get(j.Prototype)
		if err != nil || len(b) == 0 {
			visual = false
		} else {
			j.HTML = string(b)
		}
	}
	if j.Spec != nil {
		j.Password = os.Getenv("I3_ACCEPTANCE_FIXTURE_PASSWORD")
	}
	dir, err := os.MkdirTemp(p.Work, "verify-browser-")
	if err != nil {
		return d, e
	}
	defer os.RemoveAll(dir)
	app, out := filepath.Join(dir, "app"), filepath.Join(dir, "out")
	if os.Mkdir(app, 0700) != nil || os.Mkdir(out, 0700) != nil {
		return d, e
	}
	bin, err := p.Store.Get(j.Head.Digest)
	if err != nil {
		return d, e
	}
	if j.Head.Execution != nil {
		if j.Head.Execution.ValidateNode() != nil || unpackNodeBundle(app, bin) != nil {
			return d, e
		}
	} else {
		name := "candidate"
		if isZipMagic(bin) {
			name += ".jar"
		}
		if os.WriteFile(filepath.Join(app, name), bin, 0700) != nil {
			return d, e
		}
	}
	if run(ctx, j, app, out) != nil || ctx.Err() != nil {
		return d, e
	}
	raw, err := os.ReadFile(filepath.Join(out, "result.json"))
	var report browserReport
	if err != nil || json.Unmarshal(raw, &report) != nil || report.Version == "" {
		return d, e
	}
	if e.Status == "error" && report.Total > 0 && report.Pass >= 0 && report.Pass+len(report.Failures) == report.Total {
		e.Status = "completed"
		e.Pass, e.Total, e.ConsoleErrors, e.Failures = report.Pass, report.Total, report.ConsoleErrors, report.Failures
	}
	if !visual || report.VisualError || len(report.Counts) == 0 || len(report.Counts) != len(j.Routes)*len(j.Viewports) {
		return d, e
	}
	failed := map[string]bool{}
	for i, count := range report.Counts {
		r, v := j.Routes[i%len(j.Routes)], j.Viewports[i/len(j.Routes)]
		total := v[0] * v[1]
		if count < 0 || count > total {
			return d, e
		}
		page := store.VisualPageDiff{PageID: r.PageID, Route: r.Route, Viewport: [2]int(v), TotalPixels: total, DiffPixels: count, DiffRatio: float64(count) / float64(total), MaxDiffRatio: j.Threshold}
		page.Passed = page.DiffRatio <= j.Threshold
		if !page.Passed {
			failed[r.PageID] = true
		}
		for kind, target := range map[string]*string{"baseline": &page.BaselineDigest, "actual": &page.ActualDigest, "diff": &page.DiffDigest} {
			b, err := os.ReadFile(filepath.Join(out, fmt.Sprintf("%d-%s.png", i, kind)))
			if err != nil {
				return d, e
			}
			cfg, err := png.DecodeConfig(bytes.NewReader(b))
			if err != nil || cfg.Width != v[0] || cfg.Height != v[1] {
				return d, e
			}
			if _, err = png.Decode(bytes.NewReader(b)); err != nil {
				return d, e
			}
			if *target, _, err = p.Store.Put(b); err != nil {
				return d, e
			}
		}
		d.Pages = append(d.Pages, page)
	}
	d.Status, d.Error, d.BrowserVersion, d.UnhandledDiffs = "completed", "", report.Version, len(failed)
	return d, e
}

func browserCommand(app string) []string {
	if _, err := os.Stat(filepath.Join(app, nodeEntry)); err == nil {
		return []string{"node", nodeEntry}
	}
	if _, err := os.Stat(filepath.Join(app, "candidate.jar")); err == nil {
		return []string{"java", "-jar", "candidate.jar"}
	}
	return []string{"./candidate"}
}
func browserEnv(data string) []string {
	return []string{"I3_SPEC_DATA_DIR=" + data, "I3_DATA_DIR=" + data, "HOME=" + data, "TMPDIR=" + data}
}

func (p *Pipeline) browserLocal(ctx context.Context, j BrowserJob, app, out string) error {
	if p.Dep == nil {
		return errBrowserInput
	}
	cmd := browserCommand(app)
	candidate := exec.Command(cmd[0], cmd[1:]...)
	candidate.Dir = app
	candidate.Env = append(browserEnv(app), "PATH="+os.Getenv("PATH"))
	id := filepath.Base(filepath.Dir(app))
	inst, err := p.Dep.DeployCommand(ctx, id, "verify-browser", j.Head.No, j.Head.Digest, candidate, nil)
	if err != nil {
		return err
	}
	defer p.Dep.StopInstance(id, "verify-browser", inst.RuntimeID, inst.URL)
	if !inst.BrowserReady {
		return errBrowserInput
	}
	j.Base = inst.URL
	data, err := json.Marshal(j)
	if err != nil {
		return err
	}
	script, input := filepath.Join(out, "verify.cjs"), filepath.Join(out, "input.json")
	if err = os.WriteFile(script, browserScript, 0600); err != nil {
		return err
	}
	if err = os.WriteFile(input, data, 0600); err != nil {
		return err
	}
	runner := exec.CommandContext(ctx, "node", script, input, out)
	// Playwright 在 SIGTERM 时主动关闭浏览器，宽限期结束后再强制回收。
	runner.Cancel = func() error { return runner.Process.Signal(syscall.SIGTERM) }
	runner.WaitDelay = 5 * time.Second
	runner.Dir = out
	runner.Env = append(browserEnv(out), "PATH="+os.Getenv("PATH"), "NODE_PATH="+os.Getenv("NODE_PATH"), "CHROMIUM_PATH="+os.Getenv("CHROMIUM_PATH"))
	return runner.Run()
}

func (p *Pipeline) browserDocker(ctx context.Context, j BrowserJob, app, out string) (err error) {
	engine, err := backlogDockerEngineForEnv(backlogDockerSocket)
	if err != nil {
		return err
	}
	defer engine.client.CloseIdleConnections()
	name := fmt.Sprintf("i3-verify-%x", rand.Text()[:12])
	image := os.Getenv("I3_ACCEPTANCE_E2E_IMAGE")
	if image == "" {
		image = "i3-composer-e2e:local"
	}
	// 创建请求超时也可能已由 daemon 执行。使用随机名称和独立清理上下文。
	remove := func(path string) {
		clean, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if e := engine.json(clean, "DELETE", path, nil, nil); e != nil && !backlogDockerStatus(e, 404) {
			err = errors.Join(err, e)
		}
	}
	defer remove("/networks/" + name)
	if err = engine.json(ctx, "POST", "/networks/create", map[string]any{"Name": name, "Internal": true, "Driver": "bridge"}, nil); err != nil {
		return err
	}
	start := func(id, img string, cmd, env []string, files string) error {
		cfg := map[string]any{
			"Image": img, "Entrypoint": cmd, "WorkingDir": "/opt", "User": backlogServiceUser, "Env": env,
			"HostConfig": map[string]any{
				"NetworkMode": name,
				"Tmpfs":       map[string]string{"/data": "rw,nosuid,nodev,size=256m,mode=1777"},
				"Memory":      2 << 30, "PidsLimit": 256, "CapDrop": []string{"ALL"},
				"SecurityOpt": []string{"no-new-privileges"},
			},
		}
		if err := engine.json(ctx, "POST", "/containers/create?name="+id, cfg, nil); err != nil {
			return err
		}
		var buf bytes.Buffer
		tw := tar.NewWriter(&buf)
		if err := filepath.WalkDir(files, func(path string, f fs.DirEntry, err error) error {
			if err != nil || f.IsDir() {
				return err
			}
			rel, err := filepath.Rel(files, path)
			if err != nil {
				return err
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if err = tw.WriteHeader(&tar.Header{Name: filepath.ToSlash(rel), Mode: 0555, Size: int64(len(b))}); err != nil {
				return err
			}
			_, err = tw.Write(b)
			return err
		}); err != nil {
			return err
		}
		if err := tw.Close(); err != nil {
			return err
		}
		res, err := engine.request(ctx, "PUT", "/containers/"+id+"/archive?path=/opt", "application/x-tar", &buf)
		if err != nil {
			return err
		}
		res.Body.Close()
		return engine.json(ctx, "POST", "/containers/"+id+"/start", nil, nil)
	}
	server, runner := name+"-app", name+"-runner"
	defer remove("/containers/" + server + "?force=1&v=1")
	cmd := browserCommand(app)
	runtimeImage := image
	if cmd[0] == "java" {
		runtimeImage = "eclipse-temurin:21-jre"
	}
	env := append(browserEnv("/data"), "ADDR=0.0.0.0:8080", "ENV=verify-browser", "SERVER_PORT=8080", "COMMIT="+j.Head.No)
	if err = start(server, runtimeImage, cmd, env, app); err != nil {
		return err
	}
	j.Base = "http://" + server + ":8080"
	data, err := json.Marshal(j)
	if err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(out, "input.json"), data, 0600); err != nil {
		return err
	}
	defer remove("/containers/" + runner + "?force=1&v=1")
	if err = start(runner, image, []string{"node", "/opt/i3-acceptance/browser_verify.cjs", "/opt/input.json", "/out"}, browserEnv("/data"), out); err != nil {
		return err
	}
	var exit struct{ StatusCode int }
	if err = engine.json(ctx, "POST", "/containers/"+runner+"/wait", nil, &exit); err != nil {
		return err
	}
	if exit.StatusCode != 0 {
		return fmt.Errorf("Playwright 退出码 %d", exit.StatusCode)
	}
	res, err := engine.request(ctx, "GET", "/containers/"+runner+"/archive?path=/out", "", nil)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	tr := tar.NewReader(io.LimitReader(res.Body, 512<<20))
	for {
		h, e := tr.Next()
		if e == io.EOF {
			return nil
		}
		if e != nil {
			return e
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		file := filepath.Base(h.Name)
		if file != "result.json" && !strings.HasSuffix(file, ".png") {
			continue
		}
		if h.Size > 72<<20 {
			return errBrowserInput
		}
		b, e := io.ReadAll(tr)
		if e != nil {
			return e
		}
		if e = os.WriteFile(filepath.Join(out, file), b, 0600); e != nil {
			return e
		}
	}
}
