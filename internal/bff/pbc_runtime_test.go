package bff

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/deployer"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/pipeline"
	"github.com/zhangkun/i3-composer/internal/store"
)

func TestIL2GM8ProxyKeepsApplicationSessionIsolated(t *testing.T) {
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
			t.Error("预览代理传递了应用或工作台凭据")
		}
		if r.URL.Path == "/api/i3-session/login" {
			http.SetCookie(w, &http.Cookie{Name: "JSESSIONID", Value: "fixture", HttpOnly: true, Path: "/"})
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.WriteHeader(http.StatusForbidden)
	}))
	defer app.Close()
	target, err := url.Parse(app.URL)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		method, path string
		status       int
	}{
		{http.MethodPost, "/api/i3-session/login", http.StatusNoContent},
		{http.MethodGet, "/api/specimens", http.StatusForbidden},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		req.AddCookie(&http.Cookie{Name: "JSESSIONID", Value: "fixture"})
		req.AddCookie(&http.Cookie{Name: pbcRuntimeCookie, Value: "workbench"})
		req.Header.Set("Authorization", "fixture")
		response := httptest.NewRecorder()
		if err := forwardPBCRuntime(response, req, target); err != nil || response.Code != tc.status || response.Header().Get("Set-Cookie") != "" {
			t.Fatalf("代理边界变化：%v status=%d Set-Cookie=%q", err, response.Code, response.Header().Get("Set-Cookie"))
		}
	}
}

func TestPBCRuntimeUsesExactDeployment(t *testing.T) {
	h := newHarness(t)
	b := NewServer(h.st, dapr.New(h.ds.URL), NewSessions([]byte("test-key")), "dapr")
	pipe, err := pipeline.New(h.st, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	b.Pipe = pipe
	t.Cleanup(pipe.StopAll)
	handler := b.Handler()
	registerUnit(t, h.st, "catalog")
	const commit = "1.0.1"
	const digest = "sha256:catalog-binary"
	appendFact := func(unit, typ string, payload any) {
		t.Helper()
		if _, err := h.st.Append(t.Context(), unit, typ, "test", payload); err != nil {
			t.Fatal(err)
		}
	}
	appendFact("catalog", store.FactCommitCreated, store.CommitCreated{
		Commit: domain.Commit{No: commit}, Checks: []domain.Check{{ID: "AC-01", ST: "todo"}},
	})
	appendFact("catalog", store.FactTestRun, store.TestResult{Commit: commit, Pass: 1, Total: 1})
	appendFact("catalog", store.FactBuildSucceeded, map[string]any{"commit": commit, "digest": digest, "binary": true})

	state := func() map[string]any {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8188/api/state?pbc=catalog", nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		var body map[string]any
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &body) != nil {
			t.Fatalf("state %d: %s", rec.Code, rec.Body.String())
		}
		app, ok := body["testApp"].(map[string]any)
		if !ok {
			t.Fatalf("验收状态缺少业务入口：%v", body["testApp"])
		}
		return app
	}
	if got := state(); got["url"] != nil || got["reason"] == nil {
		t.Fatalf("没有测试进程时必须说明原因：%v", got)
	}

	deploy := func(env string, root bool) (string, string) {
		t.Helper()
		cmd := exec.Command(os.Args[0], "-test.run=^TestPBCRuntimeFixture$")
		cmd.Env = append(os.Environ(), "I3_RUNTIME_FIXTURE=1", fmt.Sprintf("I3_RUNTIME_FIXTURE_ROOT=%t", root))
		instance, err := pipe.Dep.DeployCommand(t.Context(), "catalog", env, commit, digest, cmd, nil)
		if err != nil {
			t.Fatal(err)
		}
		return instance.URL, instance.RuntimeID
	}
	testURL, testID := deploy("test", true)
	appendFact("catalog", store.FactDeploySucceeded, map[string]any{
		"commit": commit, "url": testURL, "runtimeId": testID, "env": "test", "status": "success",
	})
	sitURL, sitID := deploy("SIT", true)
	batch := store.ReleaseBatch{Proj: "p1", Env: "SIT", Status: "active", Units: []store.ReleaseUnit{{
		ID: "catalog", Kind: "pbc", Binary: true, Commit: commit, Tag: "v1.0.0", Digest: digest, URL: sitURL, RuntimeID: sitID, Status: "deployed",
	}}}
	if err := b.recordReleaseBatch(t.Context(), &batch); err != nil {
		t.Fatal(err)
	}
	releasePath := "/api/projects/p1/releases/" + batch.ID + "/units/catalog/open"
	launch := func(method, path string, role Role, status int) *httptest.ResponseRecorder {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method, "http://127.0.0.1:8188"+path, nil)
		if role != "" {
			signed := httptest.NewRecorder()
			b.Sess.Issue(signed, role)
			req.AddCookie(signed.Result().Cookies()[0])
		}
		handler.ServeHTTP(rec, req)
		if rec.Code != status {
			t.Fatalf("入口 %s 角色 %q 返回 %d，期望 %d：%s", path, role, rec.Code, status, rec.Body)
		}
		return rec
	}
	testPath, ok := state()["url"].(string)
	if !ok || testPath == "" {
		t.Fatal("待验提交没有业务入口")
	}
	launch(http.MethodGet, testPath, "", http.StatusForbidden)
	launch(http.MethodGet, testPath, RoleDA, http.StatusSeeOther)
	launch(http.MethodGet, strings.Replace(releasePath, "/p1/", "/wrong/", 1), RoleSA, http.StatusNotFound)
	launch(http.MethodGet, releasePath, "", http.StatusForbidden)
	launch(http.MethodHead, releasePath, "", http.StatusForbidden)
	for _, role := range []Role{RoleBA, RolePA, RoleDA, RoleSA} {
		probe := launch(http.MethodHead, releasePath, role, http.StatusNoContent)
		if probe.Header().Get("Location") != "" || len(probe.Result().Cookies()) != 0 {
			t.Fatalf("HEAD 检查不应签发跳转地址或会话：%v", probe.Header())
		}
	}

	checkApp := func(path string, role Role, id, env string) (*url.URL, *http.Cookie) {
		t.Helper()
		entry, err := url.Parse(launch(http.MethodGet, path, role, http.StatusSeeOther).Header().Get("Location"))
		if err != nil || entry.Host != strings.ToLower(id)+".pbc.localhost:8188" {
			t.Fatalf("入口没有跳到隔离运行域：%v %v", entry, err)
		}
		requestApp := func(method, reqPath string, cookie *http.Cookie, origin string) *httptest.ResponseRecorder {
			t.Helper()
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(method, entry.Scheme+"://"+entry.Host+reqPath, nil)
			if cookie != nil {
				req.AddCookie(cookie)
			}
			if origin != "" {
				req.Header.Set("Origin", origin)
			}
			req.Header.Set("Authorization", "must-not-forward")
			handler.ServeHTTP(rec, req)
			return rec
		}
		if denied := requestApp(http.MethodGet, "/api/items", nil, ""); denied.Code != http.StatusForbidden {
			t.Fatalf("无运行会话：%d", denied.Code)
		}
		bootstrap := requestApp(http.MethodGet, entry.RequestURI(), nil, "")
		cookies := bootstrap.Result().Cookies()
		if bootstrap.Code != http.StatusSeeOther || bootstrap.Header().Get("Location") != "/" ||
			len(cookies) != 1 || !cookies[0].HttpOnly || cookies[0].Domain != "" {
			t.Fatalf("运行会话未受限：%d %v", bootstrap.Code, bootstrap.Header())
		}
		cookie := cookies[0]
		page := requestApp(http.MethodGet, "/", cookie, "")
		if page.Code != 200 || !strings.Contains(page.Body.String(), "<title>catalog</title>") ||
			page.Header().Get("Set-Cookie") != "" || page.Header().Get("Content-Security-Policy") == "" {
			t.Fatalf("业务页没有从隔离运行域返回：%d %v %s", page.Code, page.Header(), page.Body)
		}
		record := requestApp(http.MethodPost, "/api/items", cookie, entry.Scheme+"://"+entry.Host)
		if record.Code != 200 || record.Body.String() != env {
			t.Fatalf("业务请求没有到达 %s 的实际进程：%d %s", env, record.Code, record.Body)
		}
		if denied := requestApp(http.MethodPost, "/api/items", cookie, "http://127.0.0.1:8188"); denied.Code != http.StatusForbidden {
			t.Fatalf("跨域写入未被拒绝：%d", denied.Code)
		}
		workbench := requestApp(http.MethodGet, "/api/state?pbc=catalog", cookie, "")
		if workbench.Code != http.StatusNotFound {
			t.Fatalf("应用域暴露了工作台：%d", workbench.Code)
		}
		if redirect := requestApp(http.MethodGet, "/jump", cookie, ""); redirect.Code != 302 || redirect.Header().Get("Location") != "/api/items?from=jump" {
			t.Fatalf("应用域没有修正应用内部跳转：%d %v", redirect.Code, redirect.Header())
		}
		return entry, cookie
	}
	testEntry, testCookie := checkApp(testPath, RoleBA, testID, "test")
	sitEntry, sitCookie := checkApp(releasePath, RoleSA, sitID, "SIT")
	invalid := httptest.NewRequest(http.MethodGet, sitEntry.Scheme+"://"+sitEntry.Host+"/", nil)
	invalid.AddCookie(testCookie)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, invalid)
	if w.Code != http.StatusForbidden {
		t.Fatalf("不能交换 test/SIT 会话：%d", w.Code)
	}

	newURL, newID := deploy("SIT", false)
	withoutPage := batch
	withoutPage.ID = ""
	withoutPage.Units = append([]store.ReleaseUnit(nil), batch.Units...)
	withoutPage.Units[0].URL = newURL
	withoutPage.Units[0].RuntimeID = newID
	if err := b.recordReleaseBatch(t.Context(), &withoutPage); err != nil {
		t.Fatal(err)
	}
	missing := launch(http.MethodGet, "/api/projects/p1/releases/"+withoutPage.ID+"/units/catalog/open", RoleSA, http.StatusNotFound)
	if !strings.Contains(missing.Body.String(), "未提供可打开的 HTML 首页") {
		t.Fatalf("健康进程缺少业务首页时应给出独立原因：%s", missing.Body)
	}
	launch(http.MethodGet, releasePath, RoleSA, http.StatusNotFound)
	launch(http.MethodHead, releasePath, RoleSA, http.StatusNotFound)
	old := httptest.NewRequest(http.MethodGet, sitEntry.Scheme+"://"+sitEntry.Host+"/", nil)
	old.AddCookie(sitCookie)
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, old)
	if w.Code != http.StatusNotFound {
		t.Fatalf("替换进程后旧 URL 仍能用：%d", w.Code)
	}
	appendFact("catalog", store.FactCommitCreated, store.CommitCreated{
		Commit: domain.Commit{No: "1.0.2"}, Checks: []domain.Check{{ID: "AC-01", ST: "todo"}},
	})
	old = httptest.NewRequest(http.MethodGet, testEntry.Scheme+"://"+testEntry.Host+"/", nil)
	old.AddCookie(testCookie)
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, old)
	if w.Code != http.StatusNotFound {
		t.Fatalf("验收提交变化后旧 URL 仍能用：%d", w.Code)
	}
}

func TestPBCTestStartsBuiltArtifactForPendingAcceptance(t *testing.T) {
	h := newHarness(t)
	b := NewServer(h.st, dapr.New(h.ds.URL), NewSessions([]byte("test-key")), "dapr")
	pipe, err := pipeline.New(h.st, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	pipe.Store = artifacts.New(t.TempDir())
	b.Pipe = pipe
	t.Cleanup(pipe.StopAll)
	api := httptest.NewServer(b.Handler())
	t.Cleanup(api.Close)
	const unit, commit = "catalog", "1.0.1"
	registerUnit(t, h.st, unit)
	build, err := pipe.Build(t.Context(), unit, commit, domain.KindPBC, map[string]string{
		"go.mod": "module catalog\n\ngo 1.26\n",
		"main.go": `package main
import ("fmt"; "net"; "net/http"; "os")
func main() {
	listener, err := net.Listen("tcp", os.Getenv("ADDR"))
	if err != nil { panic(err) }
	fmt.Fprintf(os.Stderr, "listen=%s\n", listener.Addr())
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, "{}")
	})
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, "<title>catalog</title>")
	})
	panic(http.Serve(listener, mux))
}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, fact := range []store.PendingFact{
		{Type: store.FactCommitCreated, Payload: store.CommitCreated{
			Commit: domain.Commit{No: commit}, Checks: []domain.Check{{ID: "AC-01", ST: "todo"}},
		}},
		{Type: store.FactTestRun, Payload: store.TestResult{Commit: commit, Pass: 1, Total: 1}},
		{Type: store.FactBuildSucceeded, Payload: map[string]any{"commit": commit, "digest": build.Digest, "binary": true}},
	} {
		if _, err := h.st.Append(t.Context(), unit, fact.Type, "test", fact.Payload); err != nil {
			t.Fatal(err)
		}
	}
	_, before := h.doOn(t, api, http.MethodGet, "/api/state?pbc="+unit, nil, RoleBA)
	app, ok := before["testApp"].(map[string]any)
	if !ok || app["startUrl"] == nil {
		t.Fatalf("待验制品缺少启动入口：%v", before["testApp"])
	}
	start := app["startUrl"].(string)
	for _, check := range []struct {
		path string
		role Role
		want int
	}{
		{start, "", http.StatusForbidden},
		{strings.Replace(start, commit, "9.9.9", 1), RoleBA, http.StatusConflict},
		{start, RoleDA, http.StatusCreated},
		{start, RoleBA, http.StatusOK},
	} {
		resp, body := h.doOn(t, api, http.MethodPost, check.path, nil, check.role)
		if resp.StatusCode != check.want {
			t.Fatalf("启动返回 %d，期望 %d：%v", resp.StatusCode, check.want, body)
		}
	}
	instance, live := pipe.Dep.Instance(unit, "test")
	if !live || instance.Commit != commit || instance.Digest != build.Digest {
		t.Fatalf("测试实例启动了错误的制品：%+v", instance)
	}
	_, after := h.doOn(t, api, http.MethodGet, "/api/state?pbc="+unit, nil, RoleBA)
	app = after["testApp"].(map[string]any)
	if app["url"] == nil || app["digest"] != build.Digest {
		t.Fatalf("运行实例没有生成业务入口：%v", app)
	}
	facts, err := h.st.Load(t.Context(), unit)
	if err != nil {
		t.Fatal(err)
	}
	var deploys []store.Deploy
	for _, fact := range facts {
		if fact.Type == store.FactDeploySucceeded {
			var deploy store.Deploy
			if err := json.Unmarshal(fact.Payload, &deploy); err != nil {
				t.Fatal(err)
			}
			deploys = append(deploys, deploy)
		}
	}
	if len(deploys) != 1 || deploys[0].RuntimeID != instance.RuntimeID || deploys[0].Env != "test" {
		t.Fatalf("启动和重复提交应只产生一个对应的部署事实：%+v", deploys)
	}
}

func TestPBCRuntimeCannotProxyUnassignedListener(t *testing.T) {
	h := newHarness(t)
	pipe, err := pipeline.New(h.st, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pipe.StopAll)
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			t.Errorf("旧制品地址只能沿用健康核对，收到 %s", r.URL.Path)
		}
	}))
	t.Cleanup(other.Close)
	cmd := exec.Command(os.Args[0], "-test.run=^TestPBCRuntimeFixture$")
	cmd.Env = append(os.Environ(), "I3_RUNTIME_FIXTURE=1", "I3_RUNTIME_FIXTURE_LISTENER="+strings.TrimPrefix(other.URL, "http://"))
	instance, err := pipe.Dep.DeployCommand(t.Context(), "catalog", "test", "1.0.1", "digest", cmd, nil)
	if err != nil {
		t.Fatalf("旧制品仍沿用原部署行为：%v", err)
	}
	if instance.BrowserReady {
		t.Fatal("新业务入口不能转发到未分配的地址")
	}
}

func TestPBCRuntimeStableOriginAcrossUpgradeAndDataBoundary(t *testing.T) {
	t.Setenv("LEDGER_PREFIX", "preview-origin-test/")
	h := newHarness(t)
	b := NewServer(h.st, dapr.New(h.ds.URL), NewSessions([]byte("test-key")), "dapr")
	pipe, err := pipeline.New(h.st, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	b.Pipe = pipe
	t.Cleanup(pipe.StopAll)
	handler := b.Handler()
	registerUnit(t, h.st, "catalog")

	appendFact := func(typ string, payload any) {
		t.Helper()
		if _, err := h.st.Append(t.Context(), "catalog", typ, "test", payload); err != nil {
			t.Fatal(err)
		}
	}
	getStateApp := func() map[string]any {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8188/api/state?pbc=catalog", nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		var body map[string]any
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &body) != nil {
			t.Fatalf("state %d: %s", rec.Code, rec.Body.String())
		}
		app, ok := body["testApp"].(map[string]any)
		if !ok {
			t.Fatalf("state 缺少 testApp：%v", body["testApp"])
		}
		return app
	}
	openAs := func(path string, role Role) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8188"+path, nil)
		signed := httptest.NewRecorder()
		b.Sess.Issue(signed, role)
		req.AddCookie(signed.Result().Cookies()[0])
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	deployFixture := func(env, commit, digest string) deployer.Instance {
		t.Helper()
		cmd := exec.Command(os.Args[0], "-test.run=^TestPBCRuntimeFixture$")
		cmd.Env = append(os.Environ(), "I3_RUNTIME_FIXTURE=1", "I3_RUNTIME_FIXTURE_ROOT=true")
		inst, err := pipe.Dep.DeployCommand(t.Context(), "catalog", env, commit, digest, cmd, nil)
		if err != nil {
			t.Fatal(err)
		}
		return *inst
	}

	// 启动前（未构建完成）也应返回 test 环境数据隔离边界说明。
	beforeBuild := getStateApp()
	if beforeBuild["dataScope"] != "test" {
		t.Fatalf("未启动时也应返回 dataScope=test：%v", beforeBuild)
	}
	boundary, ok := beforeBuild["dataBoundary"].(map[string]any)
	if !ok || boundary["isolatedFrom"] != "SIT" || boundary["preservesAcrossDeploy"] != true || boundary["stableOrigin"] != true {
		t.Fatalf("dataBoundary 元信息不完整：%v", beforeBuild["dataBoundary"])
	}

	// 版本 1.0.1
	appendFact(store.FactCommitCreated, store.CommitCreated{
		Commit: domain.Commit{No: "1.0.1"}, Checks: []domain.Check{{ID: "AC-01", ST: "todo"}},
	})
	appendFact(store.FactTestRun, store.TestResult{Commit: "1.0.1", Pass: 1, Total: 1})
	appendFact(store.FactBuildSucceeded, map[string]any{"commit": "1.0.1", "digest": "sha256:v1", "binary": true})

	// 构建完成、尚未启动时即给出稳定预期的 RuntimeID 与 Origin。
	readyApp := getStateApp()
	wantTestID := deployer.StableRuntimeID("preview-origin-test/", "catalog", "test")
	wantOrigin := "http://" + wantTestID + ".pbc.localhost:8188"
	if readyApp["runtimeId"] != wantTestID || readyApp["origin"] != wantOrigin {
		t.Fatalf("未启动时应给出预期稳定子域：got id=%v origin=%v want id=%q origin=%q",
			readyApp["runtimeId"], readyApp["origin"], wantTestID, wantOrigin)
	}

	inst1 := deployFixture("test", "1.0.1", "sha256:v1")
	appendFact(store.FactDeploySucceeded, map[string]any{
		"commit": "1.0.1", "url": inst1.URL, "runtimeId": inst1.RuntimeID, "env": "test", "status": "success",
	})
	app1 := getStateApp()
	open1 := openAs(app1["url"].(string), RoleBA)
	if open1.Code != http.StatusSeeOther || open1.Header().Get("X-I3-Data-Scope") != "test" {
		t.Fatalf("打开 v1 预览失败：code=%d scope=%q", open1.Code, open1.Header().Get("X-I3-Data-Scope"))
	}
	entry1, err := url.Parse(open1.Header().Get("Location"))
	if err != nil || entry1.Host != wantTestID+".pbc.localhost:8188" {
		t.Fatalf("v1 预览域异常：%v err=%v", entry1, err)
	}

	// 版本 1.0.2 换版重启：RuntimeID 与浏览器预览 Origin 必须保持一致，但 Commit/Digest/StartedAt 更新。
	appendFact(store.FactCommitCreated, store.CommitCreated{
		Commit: domain.Commit{No: "1.0.2"}, Checks: []domain.Check{{ID: "AC-01", ST: "todo"}},
	})
	appendFact(store.FactTestRun, store.TestResult{Commit: "1.0.2", Pass: 1, Total: 1})
	appendFact(store.FactBuildSucceeded, map[string]any{"commit": "1.0.2", "digest": "sha256:v2", "binary": true})
	inst2 := deployFixture("test", "1.0.2", "sha256:v2")
	appendFact(store.FactDeploySucceeded, map[string]any{
		"commit": "1.0.2", "url": inst2.URL, "runtimeId": inst2.RuntimeID, "env": "test", "status": "success",
	})

	app2 := getStateApp()
	if app2["runtimeId"] != app1["runtimeId"] || app2["origin"] != app1["origin"] {
		t.Fatalf("换版本后预览 Origin 必须稳定一致：v1=(%v,%v) v2=(%v,%v)",
			app1["runtimeId"], app1["origin"], app2["runtimeId"], app2["origin"])
	}
	if app2["commit"] != "1.0.2" || app2["digest"] != "sha256:v2" || app2["startedAt"] == "" || app2["startedAt"] == app1["startedAt"] {
		t.Fatalf("换版本后应保留新实例版本与启动时刻：v1=%v v2=%v", app1, app2)
	}
	open2 := openAs(app2["url"].(string), RoleBA)
	if open2.Code != http.StatusSeeOther {
		t.Fatalf("打开 v2 预览失败：%d %s", open2.Code, open2.Body.String())
	}
	entry2, err := url.Parse(open2.Header().Get("Location"))
	if err != nil || entry2.Host != entry1.Host {
		t.Fatalf("换版本重启后跳转 Origin 变化：v1=%q v2=%q", entry1.Host, entry2.Host)
	}

	// SIT 环境与 test 环境严格隔离为不同预览域，且响应头标明 X-I3-Data-Scope=SIT。
	sitInst := deployFixture("SIT", "1.0.2", "sha256:v2")
	if sitInst.RuntimeID == inst2.RuntimeID {
		t.Fatalf("同单元 SIT 与 test 的 RuntimeID 不得冲突：%q", sitInst.RuntimeID)
	}
	batch := store.ReleaseBatch{Proj: "p1", Env: "SIT", Status: "active", Units: []store.ReleaseUnit{{
		ID: "catalog", Kind: "pbc", Binary: true, Commit: "1.0.2", Tag: "v1.0.2", Digest: "sha256:v2",
		URL: sitInst.URL, RuntimeID: sitInst.RuntimeID, Status: "deployed",
	}}}
	if err := b.recordReleaseBatch(t.Context(), &batch); err != nil {
		t.Fatal(err)
	}
	sitOpen := openAs("/api/projects/p1/releases/"+batch.ID+"/units/catalog/open", RoleSA)
	if sitOpen.Code != http.StatusSeeOther || sitOpen.Header().Get("X-I3-Data-Scope") != "SIT" {
		t.Fatalf("打开 SIT 预览失败：code=%d scope=%q", sitOpen.Code, sitOpen.Header().Get("X-I3-Data-Scope"))
	}
	sitEntry, err := url.Parse(sitOpen.Header().Get("Location"))
	if err != nil || sitEntry.Host == entry2.Host || !strings.HasPrefix(sitEntry.Host, sitInst.RuntimeID+".pbc.localhost:") {
		t.Fatalf("SIT 预览域应与 test 严格隔离：test=%q sit=%q", entry2.Host, sitEntry.Host)
	}
}

func TestRuntimeLabelValidationAndDataBoundaryMetadata(t *testing.T) {
	valid := []string{
		deployer.StableRuntimeID("", "orders", "test"),
		deployer.StableRuntimeID("ledger-1/", "orders", "SIT"),
		"abcdefghijklmnopqrstuv2345", // 向后兼容历史 26 位 base32 随机标识
	}
	for _, label := range valid {
		if !runtimeLabel.MatchString(label) {
			t.Fatalf("合法运行域标签被误拒：%q", label)
		}
	}
	invalid := []string{"", "u-123", "u-ABCDEF123456", "a.b", "-u-1234567890ab", "u-1234567890ab-extra", "u-1234567890ag"}
	for _, label := range invalid {
		if runtimeLabel.MatchString(label) {
			t.Fatalf("非法运行域标签未被拒绝：%q", label)
		}
	}

	testB := pbcEnvDataBoundary("test")
	sitB := pbcEnvDataBoundary("SIT")
	if testB.DataScope != "test" || testB.IsolatedFrom != "SIT" || !testB.PreservesAcrossDeploy || !testB.StableOrigin {
		t.Fatalf("test 环境边界元信息异常：%+v", testB)
	}
	if sitB.DataScope != "SIT" || sitB.IsolatedFrom != "test" || !sitB.PreservesAcrossDeploy || !sitB.StableOrigin {
		t.Fatalf("SIT 环境边界元信息异常：%+v", sitB)
	}
}

func TestPBCRuntimeFixture(t *testing.T) {
	if os.Getenv("I3_RUNTIME_FIXTURE") != "1" {
		return
	}
	listener, err := net.Listen("tcp", os.Getenv("ADDR"))
	if err != nil {
		t.Fatal(err)
	}
	reported := os.Getenv("I3_RUNTIME_FIXTURE_LISTENER")
	if reported == "" {
		reported = listener.Addr().String()
	}
	fmt.Fprintf(os.Stderr, "listen=%s\n", reported)
	mux := http.NewServeMux()
	if os.Getenv("I3_RUNTIME_FIXTURE_ROOT") == "true" {
		mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			w.Header().Set("Set-Cookie", "i3_sess=app")
			_, _ = io.WriteString(w, "<title>catalog</title>")
		})
	}
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"ok":true}`)
	})
	mux.HandleFunc("/api/items", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = io.WriteString(w, os.Getenv("ENV"))
	})
	mux.HandleFunc("GET /jump", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "http://"+listener.Addr().String()+"/api/items?from=jump")
		w.WriteHeader(http.StatusFound)
	})
	t.Fatal(http.Serve(listener, mux))
}

func TestStopPBCTestRuntime(t *testing.T) {
	h := newHarness(t)
	b := NewServer(h.st, dapr.New(h.ds.URL), NewSessions([]byte("test-key")), "dapr")
	pipe, err := pipeline.New(h.st, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	b.Pipe = pipe
	t.Cleanup(pipe.StopAll)
	handler := b.Handler()
	registerUnit(t, h.st, "catalog")
	const commit = "1.0.1"
	const digest = "sha256:catalog-binary"
	for _, ev := range []struct {
		typ string
		pl  any
	}{
		{store.FactCommitCreated, store.CommitCreated{Commit: domain.Commit{No: commit}, Checks: []domain.Check{{ID: "AT-01", ST: "todo"}}}},
		{store.FactTestRun, store.TestResult{Commit: commit, Pass: 2, Total: 2}},
		{store.FactBuildSucceeded, map[string]any{"commit": commit, "digest": digest, "binary": true}},
	} {
		if _, err := h.st.Append(t.Context(), "catalog", ev.typ, "test", ev.pl); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestPBCRuntimeFixture$")
	cmd.Env = append(os.Environ(), "I3_RUNTIME_FIXTURE=1", "I3_RUNTIME_FIXTURE_ROOT=true")
	inst, err := pipe.Dep.DeployCommand(t.Context(), "catalog", "test", commit, digest, cmd, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Append(t.Context(), "catalog", store.FactDeploySucceeded, "test", map[string]any{
		"commit": commit, "url": inst.URL, "runtimeId": inst.RuntimeID, "env": "test", "status": "success",
	}); err != nil {
		t.Fatal(err)
	}

	readApp := func() map[string]any {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8188/api/state?pbc=catalog", nil)
		handler.ServeHTTP(rec, req)
		var out map[string]any
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
			t.Fatalf("state %d: %s", rec.Code, rec.Body.String())
		}
		return out["testApp"].(map[string]any)
	}
	before := readApp()
	stopURL, _ := before["stopUrl"].(string)
	if stopURL == "" || before["url"] == nil {
		t.Fatalf("运行中测试实例应返回 url 与 stopUrl，实际：%v", before)
	}

	// 未签名请求停止必须被拒
	anonRec := httptest.NewRecorder()
	handler.ServeHTTP(anonRec, httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8188"+stopURL, nil))
	if anonRec.Code != http.StatusForbidden {
		t.Fatalf("未签名停止应返回 403，实际 %d", anonRec.Code)
	}

	// 已签名停止成功，状态回落为待启动（startUrl 非空、url 为空）
	signed := httptest.NewRecorder()
	b.Sess.Issue(signed, RoleDA)
	stopReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8188"+stopURL, nil)
	stopReq.AddCookie(signed.Result().Cookies()[0])
	stopRec := httptest.NewRecorder()
	handler.ServeHTTP(stopRec, stopReq)
	if stopRec.Code != http.StatusOK {
		t.Fatalf("停止测试实例失败 %d: %s", stopRec.Code, stopRec.Body.String())
	}
	after := readApp()
	if after["url"] != nil || after["startUrl"] == nil {
		t.Fatalf("停止后应返回待启动 startUrl 且不再返回 url，实际：%v", after)
	}
}
