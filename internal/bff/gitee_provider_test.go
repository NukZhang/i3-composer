package bff

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/pipeline"
	"github.com/zhangkun/i3-composer/internal/store"
)

type giteeFixtureTransport func(*http.Request) (*http.Response, error)

func (f giteeFixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestGiteePublicProjectStaticBaselineAndCredentialBoundary(t *testing.T) {
	h := newHarness(t)
	setSecretKey(t)
	// 即使服务已经配置执行侧，Gitee 绑定和刷新也只读取清单。
	h.bff.Pipe = &pipeline.Pipeline{}
	handler := h.bff.Handler()
	const token = "synthetic-gitee-credential"
	const first = "1111111111111111111111111111111111111111"
	const next = "2222222222222222222222222222222222222222"
	const repo = "/api/v5/repos/team/fixture"
	var calls atomic.Int32
	var treeCalls, manifestCalls, repoStatus, manifestStatus atomic.Int32
	var advanced, madePrivate, incompleteTree, privacyUnknown atomic.Bool
	var privateAfterBranch, privateAfterTree, unknownAfterManifest atomic.Bool
	client := &http.Client{Transport: giteeFixtureTransport(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		if r.Method != http.MethodGet || r.URL.Scheme != "https" || r.URL.Host != "gitee.com" || strings.Contains(r.URL.String(), token) {
			t.Error("Gitee HTTP 只允许固定域 GET，令牌不能在 URL 中")
		}
		if r.Header.Get("Authorization") != "Bearer "+token {
			t.Error("Gitee 请求必须使用已绑定的凭据")
		}
		sha := first
		if advanced.Load() {
			sha = next
		}
		status, body := 200, ""
		switch r.URL.Path {
		case "/api/v5/user":
			body = `{"id":81}`
		case repo:
			body = fmt.Sprintf(`{"full_name":"team/fixture","public":%t,"default_branch":"release/one"}`, !madePrivate.Load())
			if privacyUnknown.Load() {
				body = `{"full_name":"team/fixture","default_branch":"release/one"}`
			}
			if denied := repoStatus.Load(); denied != 0 {
				status, body = int(denied), token
			}
		case repo + "/branches/release/one":
			body = fmt.Sprintf(`{"name":"release/one","commit":{"sha":%q}}`, sha)
			if privateAfterBranch.Load() {
				madePrivate.Store(true)
			}
		case repo + "/git/trees/" + sha:
			treeCalls.Add(1)
			if r.URL.Query().Get("recursive") != "1" {
				t.Error("仓库树需要递归读取")
			}
			body = `{"tree":[{"path":"go.mod","type":"blob"},{"path":"a_test.go","type":"blob"}],"truncated":false}`
			if incompleteTree.Load() {
				body = `{"tree":[]}`
			}
			if privateAfterTree.Load() {
				madePrivate.Store(true)
			}
		case repo + "/contents/go.mod":
			manifestCalls.Add(1)
			if r.URL.Query().Get("ref") != sha {
				t.Error("仓库清单读取需要锁定已核对提交")
			}
			body = fmt.Sprintf(`{"type":"file","encoding":"base64","content":%q}`, base64.StdEncoding.EncodeToString([]byte("module fixture\n\ngo 1.24\n")))
			if denied := manifestStatus.Load(); denied != 0 {
				status, body = int(denied), token
			}
			if unknownAfterManifest.Load() {
				privacyUnknown.Store(true)
			}
		default:
			t.Errorf("unexpected HTTP path %s", r.URL.EscapedPath())
			status = 404
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	oldSCM, oldCred := scmHTTPClient, gitCredHTTPClient
	scmHTTPClient, gitCredHTTPClient = client, client
	t.Cleanup(func() { scmHTTPClient, gitCredHTTPClient = oldSCM, oldCred })

	credentials := "/api/integrations/git-credentials"
	input := `{"provider":"gitee","token":` + fmt.Sprintf("%q", token) + `}`
	if got := archiveRequest(t, handler, "", http.MethodPost, credentials, input); got.Code != 403 {
		t.Fatalf("访客保存凭据 = %d", got.Code)
	}
	created := archiveRequest(t, handler, RoleSA, http.MethodPost, credentials, input)
	var cred credentialResponse
	if created.Code != 201 || json.Unmarshal(created.Body.Bytes(), &cred) != nil || cred.ID == "" || strings.Contains(created.Body.String(), token) {
		t.Fatal("凭据应只返回脱敏元信息")
	}
	assertHTTP := func(role Role, method, path, body string, code int, contains string) {
		t.Helper()
		got := archiveRequest(t, handler, role, method, path, body)
		if got.Code != code || !strings.Contains(got.Body.String(), contains) || strings.Contains(got.Body.String(), token) {
			t.Errorf("%s %s = %d, expected %d containing %q", method, path, got.Code, code, contains)
		}
	}
	assertHTTP(RoleSA, http.MethodPost, credentials+"/"+cred.ID+"/test", "", 200, `"ok":true`)
	assertHTTP(RoleSA, http.MethodPost, credentials, fmt.Sprintf(`{"id":%q,"provider":"github","token":"replacement"}`, cred.ID), 400, "不能跨提供方轮换")
	github := archiveRequest(t, handler, RoleSA, http.MethodPost, credentials, `{"provider":"github","token":"fixture-github"}`)
	var githubCred credentialResponse
	if github.Code != 201 || json.Unmarshal(github.Body.Bytes(), &githubCred) != nil || githubCred.ID == "" {
		t.Fatal("GitHub 凭据夹具未创建")
	}
	assertHTTP(RoleSA, http.MethodPost, credentials, fmt.Sprintf(`{"id":%q,"provider":"gitee","token":"replacement"}`, githubCred.ID), 400, "不能跨提供方轮换")

	binding := fmt.Sprintf(`{"provider":"gitee","repo":"https://gitee.com/team/fixture.git","credentialId":%q}`, cred.ID)
	project := postTestProject(handler, RolePA, "create-gitee", `{"name":"Gitee 测试项目","repo":`+binding+`}`)
	if project.Code != 201 || project.ID == "" {
		t.Fatalf("create project: %+v", project)
	}
	baselinePath := "/api/projects/" + project.ID + "/repo/baseline"
	assertHTTP(RoleSA, http.MethodGet, baselinePath, "", 200, `"behind":false`)
	advanced.Store(true)
	assertHTTP(RoleSA, http.MethodGet, baselinePath, "", 200, `"behind":true`)
	assertHTTP(RoleSA, http.MethodPost, baselinePath, "", 200, `"result":"unknown"`)
	incompleteTree.Store(true)
	assertHTTP(RoleSA, http.MethodPost, baselinePath, "", 502, "判不了 Gitee 仓库树")
	incompleteTree.Store(false)

	for _, status := range []int32{401, 403} {
		before := calls.Load()
		repoStatus.Store(status)
		assertHTTP(RolePA, http.MethodPost, baselinePath, "", 502, fmt.Sprintf("HTTP %d", status))
		if calls.Load() != before+1 {
			t.Fatal("鉴权失败后不得尝试匿名或继续读取")
		}
	}
	repoStatus.Store(0)
	manifestStatus.Store(403)
	assertHTTP(RolePA, http.MethodPost, baselinePath, "", 502, "HTTP 403")
	manifestStatus.Store(0)

	beforeTrees := treeCalls.Load()
	privateAfterBranch.Store(true)
	assertHTTP(RolePA, http.MethodPost, baselinePath, "", 502, "明确公开的证据")
	if treeCalls.Load() != beforeTrees {
		t.Fatal("分支读取后仓库已转私有，不能再请求树")
	}
	privateAfterBranch.Store(false)
	madePrivate.Store(false)

	beforeManifests := manifestCalls.Load()
	privateAfterTree.Store(true)
	assertHTTP(RolePA, http.MethodPost, baselinePath, "", 502, "明确公开的证据")
	if manifestCalls.Load() != beforeManifests {
		t.Fatal("仓库树读取后仓库已转私有，不能再读取清单")
	}
	privateAfterTree.Store(false)
	madePrivate.Store(false)

	unknownAfterManifest.Store(true)
	assertHTTP(RolePA, http.MethodPost, baselinePath, "", 502, "明确公开的证据")
	unknownAfterManifest.Store(false)
	privacyUnknown.Store(false)

	projectBase := "/api/projects/" + project.ID
	assertHTTP(RolePA, http.MethodPost, projectBase+"/repo/test", "", 200, `"ok":true`)
	const unitID, tag = "gitee-fixture", "v1"
	backlogFact(t, h.st, unitsLog, store.FactUnitCreated, store.Unit{ID: unitID, Proj: project.ID, Name: "Gitee 单元", Kind: "pbc"})
	backlogFact(t, h.st, unitID, store.FactCommitCreated, store.CommitCreated{Commit: domain.Commit{No: "1.0.1"}})
	backlogFact(t, h.st, unitID, store.FactTagCreated, map[string]string{"tag": tag, "commit": "1.0.1"})
	unitReviewPath := "/api/units/" + unitID + "/review"
	before := calls.Load()
	assertHTTP(RolePA, http.MethodPost, projectBase+"/repo", strings.Replace(binding, cred.ID, githubCred.ID, 1), 400, "凭据提供方")
	assertHTTP(RolePA, http.MethodPost, projectBase+"/repo", binding[:len(binding)-1]+`,"autoPr":true}`, 400, "Gitee 目前仅支持")
	assertHTTP(RolePA, http.MethodPost, projectBase+"/repo/commit", `{"files":{"f":"c"}}`, 400, "Gitee 目前仅支持")
	assertHTTP(RolePA, http.MethodPost, projectBase+"/issues/sync", `{"unit":"fixture"}`, 400, "需求同步未接入")
	assertHTTP("", http.MethodPost, unitReviewPath, `{"tag":"v1"}`, 403, "权限不足")
	assertHTTP(RolePA, http.MethodPost, unitReviewPath, `{"tag":"v1"}`, 400, "Gitee 目前仅支持")
	assertHTTP(RolePA, http.MethodGet, unitReviewPath, "", 200, `"review":null`)
	backlogFact(t, h.st, unitID, store.FactReviewOpened, map[string]string{
		"tag": tag, "commit": "1.0.1", "provider": "github", "repo": "team/previous", "number": "12", "url": "https://github.com/team/previous/pull/12",
	})
	assertHTTP(RolePA, http.MethodGet, unitReviewPath, "", 200, "仓库已换绑，保留原评审记录")
	if calls.Load() != before {
		t.Fatal("服务端拒绝未接入能力时不应访问 Gitee")
	}

	madePrivate.Store(true)
	assertHTTP(RolePA, http.MethodPost, baselinePath, "", 502, "明确公开的证据")
	if calls.Load() != before+1 {
		t.Fatal("仓库公开证据缺失后不应继续读分支或源码")
	}
	assertHTTP(RoleSA, http.MethodDelete, credentials+"/"+cred.ID, "", 200, `"revoked":true`)
	before = calls.Load()
	assertHTTP(RoleSA, http.MethodPost, credentials+"/"+cred.ID+"/test", "", 200, `"ok":false`)
	assertHTTP(RolePA, http.MethodPost, baselinePath, "", 502, "已吊销")
	if calls.Load() != before {
		t.Fatal("吊销后不应访问 Gitee")
	}

	facts, err := h.st.Load(t.Context(), projectsLog)
	if err != nil {
		t.Fatal(err)
	}
	baselines, err := store.RepoBaselines(facts)
	if err != nil {
		t.Fatal(err)
	}
	b := baselines[project.ID]
	if b == nil || b.Head != next || b.Commit != next || b.Repo != "team/fixture" || b.Branch != "release/one" || b.Test == nil || b.Test.Result != "unknown" {
		t.Fatalf("latest baseline = %+v", b)
	}
	baselineCount := 0
	for _, fact := range facts {
		if fact.Type == store.FactRepoBaseline {
			baselineCount++
		}
	}
	if baselineCount != 2 {
		t.Fatalf("only create and refresh should append a baseline, got %d", baselineCount)
	}
}
