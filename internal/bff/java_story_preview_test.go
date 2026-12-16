package bff

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/pipeline"
	"github.com/zhangkun/i3-composer/internal/store"
)

func TestIL2GM8SignedPreviewRealJar(t *testing.T) {
	jar := os.Getenv("IL2GM8_SIGNED_JAR")
	if jar == "" {
		t.Skip("需要隔离 MySQL 与已构建的合成 Story JAR")
	}
	const unit, commit = "qa-signed-preview", "1.0.1"
	const loginPath, mePath, listPath = "/api/auth/login", "/api/auth/me", "/api/pbc02/projects"
	db := os.Getenv("DM_JDBC_URL")
	if !strings.HasPrefix(db, "jdbc:mysql://db:3306/il2gm8_followup?") {
		t.Fatal("只接受由专项内网脚本创建的 MySQL 夹具")
	}
	h := newHarness(t)
	b := h.bff
	pipe, err := pipeline.New(h.st, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	pipe.Store = artifacts.New(t.TempDir())
	b.Pipe = pipe
	t.Cleanup(pipe.StopAll)
	registerUnit(t, h.st, unit)
	bytes, err := os.ReadFile(jar)
	if err != nil {
		t.Fatal(err)
	}
	digest := fmt.Sprintf("sha256:%x", sha256.Sum256(bytes))
	appendFixture := func(kind string, value any) {
		t.Helper()
		if _, err := h.st.Append(t.Context(), unit, kind, "qa", value); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("java", "-jar", jar)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "DM_JDBC_URL=" + db, "DM_DRIVER_CLASS_NAME=com.mysql.cj.jdbc.Driver",
		"DM_USERNAME=" + os.Getenv("DM_USERNAME"), "DM_PASSWORD=" + os.Getenv("DM_PASSWORD"), "I3_SPEC_DATA_DIR=" + t.TempDir()}
	// 仅给进程夹具登记预览实例。产品的发布或启动接口无需调用。
	instance, err := pipe.Dep.DeployCommand(t.Context(), unit, "test", commit, digest, cmd, nil)
	if err != nil {
		t.Fatal(err)
	}
	appendFixture(store.FactCommitCreated, store.CommitCreated{Commit: domain.Commit{No: commit}, Checks: []domain.Check{{ID: "AC-01", ST: "todo"}}})
	appendFixture(store.FactTestRun, store.TestResult{Commit: commit, Pass: 6, Total: 6})
	appendFixture(store.FactBuildSucceeded, map[string]any{"commit": commit, "digest": digest, "binary": true})
	appendFixture(store.FactDeploySucceeded, map[string]any{"commit": commit, "env": "test", "url": instance.URL, "runtimeId": instance.RuntimeID, "status": "success"})
	client := &http.Client{Timeout: 10 * time.Second}
	credentials := func(role string) string {
		data, _ := json.Marshal(map[string]string{"username": "qa-" + role, "password": os.Getenv("IL2GM8_SIGNED_PASSWORD"), "role": "R-03"})
		return string(data)
	}
	authHeader := func(raw []byte) string {
		t.Helper()
		var session struct{ Token string }
		if err := json.Unmarshal(raw, &session); err != nil || session.Token == "" {
			t.Fatal("登录未发放凭证")
		}
		return "Bearer " + session.Token
	}
	send := func(method, path, body, authorization string) (int, int, []byte) {
		t.Helper()
		r, err := http.NewRequestWithContext(t.Context(), method, instance.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if method == http.MethodPost {
			r.Header.Set("Content-Type", "application/json")
		}
		r.Header.Set("Authorization", authorization)
		response, err := client.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		payload, err := io.ReadAll(response.Body)
		if err != nil {
			t.Fatal(err)
		}
		return response.StatusCode, len(response.Cookies()), payload
	}
	if result, _, _ := send(http.MethodGet, listPath, "", ""); result != 401 {
		t.Fatalf("应用同源匿名读取应为 401，实际 %d", result)
	}
	for _, role := range []string{"R-01", "R-02", "R-03"} {
		status, cookies, body := send(http.MethodPost, loginPath, credentials(role), "")
		if status != 200 || cookies != 0 {
			t.Fatalf("签名登录状态异常 %d", status)
		}
		bearer := authHeader(body)
		identityStatus, _, identityBody := send(http.MethodGet, mePath, "", bearer)
		var identity struct{ Username, Role string }
		if err := json.Unmarshal(identityBody, &identity); err != nil || identityStatus != 200 || identity.Role != role || identity.Username != "qa-"+role {
			t.Fatal("当前身份与持久化账号不符")
		}
		listStatus, _, data := send(http.MethodGet, listPath+"?role=R-03", "", bearer)
		if role == "R-01" && listStatus != 403 || role != "R-01" && listStatus != 200 {
			t.Fatalf("阶段角色 %s 的清单状态异常 %d", role, listStatus)
		}
		if listStatus == 200 {
			var rows []map[string]string
			if err := json.Unmarshal(data, &rows); err != nil || len(rows) != 2 || len(rows[0]) != 6 || rows[0]["id"] != "P1" || rows[1]["id"] != "P2" {
				t.Fatal("授权角色未读取 MySQL 两条六列记录")
			}
		}
		t.Logf("应用同源 %s login=%d me=%d list=%d", role, status, identityStatus, listStatus)
	}
	handler := b.Handler()
	call := func(method, path, body, origin, bearer string, cookie *http.Cookie) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if method == http.MethodPost {
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Origin", origin)
		}
		if bearer != "" {
			req.Header.Set("Authorization", bearer)
		}
		if cookie != nil {
			req.AddCookie(cookie)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	const wb = "http://127.0.0.1:8188"
	state := call(http.MethodGet, wb+"/api/state?pbc="+unit, "", "", "", nil)
	var projection struct{ TestApp struct{ URL string } }
	if err := json.Unmarshal(state.Body.Bytes(), &projection); err != nil || projection.TestApp.URL == "" {
		t.Fatalf("预览实例投影未提供入口，状态 %d", state.Code)
	}
	issuer := httptest.NewRecorder()
	b.Sess.Issue(issuer, RoleDA)
	open := call(http.MethodGet, wb+projection.TestApp.URL, "", "", "", issuer.Result().Cookies()[0])
	location, err := url.Parse(open.Header().Get("Location"))
	if err != nil || open.Code != 303 || !strings.HasSuffix(location.Host, ".pbc.localhost:8188") {
		t.Fatalf("工作台签名入口异常 %d", open.Code)
	}
	handoff := call(http.MethodGet, location.String(), "", "", "", nil)
	if handoff.Code != 303 || len(handoff.Result().Cookies()) != 1 {
		t.Fatalf("运行域换票异常 %d", handoff.Code)
	}
	app := location.Scheme + "://" + location.Host
	ticket := handoff.Result().Cookies()[0]
	page := call(http.MethodGet, app+"/", "", "", "", ticket)
	login := call(http.MethodPost, app+loginPath, credentials("R-02"), app, "", ticket)
	if page.Code != 200 || login.Code != 200 || len(login.Result().Cookies()) != 0 {
		t.Fatalf("工作台页面或登录异常 page=%d login=%d", page.Code, login.Code)
	}
	bearer := authHeader(login.Body.Bytes())
	if status, _, _ := send(http.MethodGet, listPath, "", bearer); status != 200 {
		t.Fatal("从预览入口登录取得的应用签名在同一 JAR 直连时应有效")
	}
	identity := call(http.MethodGet, app+mePath, "", "", bearer, ticket)
	list := call(http.MethodGet, app+listPath, "", "", bearer, ticket)
	if identity.Code != 401 || list.Code != 401 {
		t.Fatalf("工作台的应用凭据隔离发生变化 me=%d list=%d", identity.Code, list.Code)
	}
	t.Logf("同一 JAR %s 签名预览 open=%d handoff=%d page=%d login=%d Set-Cookie=false me=%d list=%d，同一 Bearer 直连 GET 200", digest, open.Code, handoff.Code, page.Code, login.Code, identity.Code, list.Code)
}
