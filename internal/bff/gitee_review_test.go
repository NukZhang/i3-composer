package bff

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/scm"
	"github.com/zhangkun/i3-composer/internal/store"
)

const (
	giteeReviewProject = "gitee-fixture"
	giteeReviewUnit    = "gitee-app"
	giteeReviewHead    = "i3/gitee-app/1.0.1"
	giteeReviewSHA     = "1111111111111111111111111111111111111111"
	giteeReviewTarget  = "2222222222222222222222222222222222222222"
	giteeReviewMoved   = "3333333333333333333333333333333333333333"
	giteeReviewTag     = "v1.0.0"
)

type giteeReviewFixture struct {
	mu                            sync.Mutex
	marker, headSHA, prSHA, state string
	mergeable                     string
	loseResponse, exists          bool
	deny, moveOnCreate            bool
	repoID, prHeadRepoID          int64
	defaultBranch, prBase         string
	postStarted, postContinue     chan struct{}
	loseWithoutCreate             bool
	cancelPost                    context.CancelFunc
	posts                         atomic.Int32
	denyStatus                    int
	baseSHA                       string
	historicalClosed              bool
	detailReads                   int
	beforeDetail                  func(int)
	beforeDenial                  func()
}

func installGiteeReviewFixture(t *testing.T, enable, receipt bool) (*harness, *giteeReviewFixture, domain.Commit) {
	t.Helper()
	h := newHarness(t)
	setSecretKey(t)
	cred := h.addCredential(t, "gitee", "", "synthetic-test-token")
	binding := store.RepoBinding{Provider: "gitee", Repo: "team/repo", Branch: "main", CredentialID: cred, Subdir: "app"}
	backlogFact(t, h.st, projectsLog, store.FactProjectCreated, map[string]any{"id": giteeReviewProject, "name": "Fixture", "repo": binding})
	if receipt {
		_, err := h.st.AppendOp(t.Context(), projectsLog, "gitee/repo/commit/"+strings.Repeat("a", 64), store.FactRepoCommitted, "SA", map[string]any{
			"id": giteeReviewProject, "provider": "gitee", "repo": "team/repo", "repoId": 42, "requestDigest": strings.Repeat("b", 64),
			"branch": giteeReviewHead, "base": "main", "baseSha": giteeReviewTarget, "repoCommit": giteeReviewSHA,
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	backlogFact(t, h.st, unitsLog, store.FactUnitCreated, store.Unit{ID: giteeReviewUnit, Kind: "pbc", Proj: giteeReviewProject})
	tree := domain.Tree{domain.Code: "1.0.1"}
	commit := domain.Commit{No: "1.0.1", Tag: giteeReviewTag, Tree: tree, TreeSHA: domain.TreeSHA(tree), Digest: "sha256:fixture"}
	backlogFact(t, h.st, giteeReviewUnit, store.FactArtifactDrafted, domain.Version{T: domain.Code, V: "1.0.1", St: domain.StAccepted, Files: map[string]string{"a.txt": "content"}})
	backlogFact(t, h.st, giteeReviewUnit, store.FactCommitCreated, store.CommitCreated{Commit: commit})
	backlogFact(t, h.st, giteeReviewUnit, store.FactTagCreated, map[string]string{"tag": giteeReviewTag, "commit": commit.No, "treeSha": commit.TreeSHA, "digest": commit.Digest})
	base := ""
	if enable {
		base = "main"
	}
	if err := h.bff.ConfigureGiteeWrite(fmt.Sprintf(`{"project":%q,"repo":"team/repo","repoId":42,"branch":%q,"credentialId":%q,"reviewBase":%q}`, giteeReviewProject, giteeReviewHead, cred, base)); err != nil {
		t.Fatal(err)
	}
	f := &giteeReviewFixture{
		marker:  deliveryReviewMarker(h.st.Prefix(), giteeReviewUnit, giteeReviewTag, commit),
		headSHA: giteeReviewSHA, prSHA: giteeReviewSHA, state: "open", mergeable: "null",
		repoID: 42, prHeadRepoID: 42, defaultBranch: "main", prBase: "main",
		baseSHA: giteeReviewTarget,
	}
	old := scmHTTPClient
	scmHTTPClient = &http.Client{Transport: giteeFixtureTransport(func(r *http.Request) (*http.Response, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer synthetic-test-token" || r.URL.Host != "gitee.com" || r.URL.Query().Has("access_token") {
			t.Errorf("unexpected Gitee request %s", r.URL.Path)
		}
		const repo = "/api/v5/repos/team/repo"
		var body string
		code := http.StatusOK
		switch r.URL.Path {
		case repo:
			body = fmt.Sprintf(`{"id":%d,"full_name":"team/repo","public":true,"default_branch":%q}`, f.repoID, f.defaultBranch)
		case repo + "/branches/main":
			body = fmt.Sprintf(`{"name":"main","commit":{"sha":%q}}`, f.baseSHA)
		case repo + "/branches/" + giteeReviewHead:
			body = fmt.Sprintf(`{"name":%q,"commit":{"sha":%q}}`, giteeReviewHead, f.headSHA)
			if f.headSHA == "" {
				code = http.StatusNotFound
			}
		case repo + "/contents/app/a.txt":
			if r.URL.Query().Get("ref") != giteeReviewSHA {
				t.Errorf("file check used wrong SHA")
			}
			body = fmt.Sprintf(`{"type":"file","encoding":"base64","content":%q}`, base64.StdEncoding.EncodeToString([]byte("content")))
		case repo + "/pulls/8":
			body = f.row()
			f.detailReads++
			if hook, n := f.beforeDetail, f.detailReads; hook != nil {
				f.mu.Unlock()
				hook(n)
				f.mu.Lock()
			}
		case repo + "/pulls/7":
			body = f.oldClosedRow()
		case repo + "/pulls":
			if r.Method == http.MethodPost {
				f.posts.Add(1)
				if err := r.ParseForm(); err != nil || r.Form.Get("base") != "main" || r.Form.Get("head") != giteeReviewHead ||
					r.Form.Get("close_related_issue") != "false" || r.Form.Has("issue") || r.Form.Has("access_token") || !strings.Contains(r.Form.Get("body"), f.marker) {
					t.Errorf("unexpected Gitee create form")
				}
				if f.deny || f.denyStatus != 0 {
					code, body = f.denyStatus, `{"message":"denied synthetic-test-token"}`
					if code == 0 {
						code = 403
					}
					if f.beforeDenial != nil {
						f.beforeDenial()
					}
					break
				}
				if f.postStarted != nil {
					close(f.postStarted)
					f.mu.Unlock()
					<-f.postContinue
					f.mu.Lock()
				}
				if f.loseWithoutCreate {
					return nil, io.ErrUnexpectedEOF
				}
				f.exists = true
				if f.moveOnCreate {
					f.headSHA, f.prSHA = giteeReviewMoved, giteeReviewMoved
				}
				if f.cancelPost != nil {
					f.cancelPost()
					return nil, r.Context().Err()
				}
				if f.loseResponse {
					return nil, io.ErrUnexpectedEOF
				}
				code, body = 201, `{"number":8,"state":"unverified"}`
			} else {
				body = "[]"
				if f.exists {
					body = "[" + f.row() + "]"
					if f.historicalClosed {
						body = "[" + f.oldClosedRow() + "," + f.row() + "]"
					}
				}
			}
		default:
			t.Errorf("unexpected Gitee path %s", r.URL.Path)
			code, body = 404, `{}`
		}
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	t.Cleanup(func() { scmHTTPClient = old })
	return h, f, commit
}

func (f *giteeReviewFixture) oldClosedRow() string {
	row, err := json.Marshal(map[string]any{
		"number": 7, "html_url": "https://gitee.com/team/repo/pulls/7", "body": f.marker, "state": "closed",
		"head": map[string]any{"ref": giteeReviewHead, "sha": giteeReviewMoved, "repo": map[string]any{"id": 42, "full_name": "team/repo"}},
		"base": map[string]any{"ref": "main", "repo": map[string]any{"id": 42, "full_name": "team/repo"}},
	})
	if err != nil {
		panic(err)
	}
	return string(row)
}

func TestGiteeReviewExplicitDenialCanRetryOnlyItsOwnClaim(t *testing.T) {
	for _, code := range []int{401, 403} {
		for _, lostClaim := range []bool{false, true} {
			t.Run(fmt.Sprintf("HTTP %d lost claim %t", code, lostClaim), func(t *testing.T) {
				h, f, _ := installGiteeReviewFixture(t, true, true)
				f.denyStatus = code
				if lostClaim {
					f.beforeDenial = func() {
						key := giteeReviewClaimKey(h.st.Prefix(), giteeReviewProject, giteeReviewUnit, giteeReviewTag)
						h.fake.mu.Lock()
						h.fake.data[key] = []byte(`{"owner":"another-attempt"}`)
						h.fake.etags[key]++
						h.fake.mu.Unlock()
					}
				}
				request := func() int {
					resp, _ := h.do(t, http.MethodPost, "/api/units/"+giteeReviewUnit+"/review", map[string]string{"tag": giteeReviewTag}, RoleSA)
					return resp.StatusCode
				}
				if got := request(); got != 403 {
					t.Fatalf("denial status = %d", got)
				}
				facts, err := h.st.Load(t.Context(), giteeReviewUnit)
				if err != nil || len(facts) != 3 {
					t.Fatalf("permission denial wrote facts: %v %v", facts, err)
				}
				f.mu.Lock()
				f.denyStatus = 0
				f.mu.Unlock()
				want, posts := 201, int32(2)
				if lostClaim {
					want, posts = 502, 1
				}
				if got := request(); got != want || f.posts.Load() != posts {
					t.Fatalf("after recovering permission: status %d, POSTs %d", got, f.posts.Load())
				}
			})
		}
	}
}

func TestGiteeReviewReusesExactOpenPRWhenBranchesPointToSameSHA(t *testing.T) {
	h, f, _ := installGiteeReviewFixture(t, true, true)
	f.exists, f.historicalClosed, f.baseSHA = true, true, giteeReviewSHA
	path := "/api/units/" + giteeReviewUnit + "/review"
	resp, body := h.do(t, http.MethodGet, path, nil, RoleSA)
	if prep, _ := body["preparation"].(map[string]any); resp.StatusCode != 200 || prep["state"] != "existing" {
		t.Fatalf("preparation: %d %v", resp.StatusCode, body)
	}
	resp, body = h.do(t, http.MethodPost, path, map[string]string{"tag": giteeReviewTag}, RoleSA)
	if rv, _ := body["review"].(map[string]any); resp.StatusCode != 201 || rv["number"] != "8" || rv["state"] != "open" || f.posts.Load() != 0 {
		t.Fatalf("reuse with matching source: %d %v", resp.StatusCode, body)
	}
	resp, body = h.do(t, http.MethodGet, path, nil, RoleSA)
	if rv, _ := body["review"].(map[string]any); resp.StatusCode != 200 || rv["state"] != "open" || body["checkedError"] != nil {
		t.Fatalf("refresh existing PR: %d %v", resp.StatusCode, body)
	}
}

func TestGiteeReviewConcurrentReuseReturnsPersistedObservationOnce(t *testing.T) {
	h, f, _ := installGiteeReviewFixture(t, true, true)
	f.exists = true
	seen := []chan struct{}{make(chan struct{}), make(chan struct{})}
	proceed := []chan struct{}{make(chan struct{}), make(chan struct{})}
	var firstOnce, secondOnce sync.Once
	releaseFirst := func() { firstOnce.Do(func() { close(proceed[0]) }) }
	releaseSecond := func() { secondOnce.Do(func() { close(proceed[1]) }) }
	defer releaseFirst()
	defer releaseSecond()
	f.beforeDetail = func(n int) {
		if n <= len(seen) {
			close(seen[n-1])
			<-proceed[n-1]
		}
	}
	events := make(chan string, 20)
	h.bff.mu.Lock()
	h.bff.subs[events] = struct{}{}
	h.bff.mu.Unlock()
	request := func() <-chan *httptest.ResponseRecorder {
		result := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			result <- archiveRequest(t, h.bff.Handler(), RoleSA, http.MethodPost,
				"/api/units/"+giteeReviewUnit+"/review", `{"tag":"`+giteeReviewTag+`"}`)
		}()
		return result
	}
	first := request()
	select {
	case <-seen[0]:
	case r := <-first:
		t.Fatalf("first finished before observing PR: %d", r.Code)
	}
	f.mu.Lock()
	f.state = "closed"
	f.mu.Unlock()
	second := request()
	select {
	case <-seen[1]:
	case r := <-second:
		t.Fatalf("second finished before observing PR: %d", r.Code)
	}
	releaseFirst()
	a := <-first
	releaseSecond()
	b := <-second
	for _, resp := range []*httptest.ResponseRecorder{a, b} {
		var out reviewResponse
		if err := json.Unmarshal(resp.Body.Bytes(), &out); err != nil || resp.Code != 201 || out.Review == nil || out.Review.State != "open" {
			t.Fatalf("response did not match the first append: %d %s", resp.Code, resp.Body.String())
		}
	}
	opened := 0
	for len(events) > 0 {
		if strings.Contains(<-events, store.FactReviewOpened) {
			opened++
		}
	}
	facts, err := h.st.Load(t.Context(), giteeReviewUnit)
	if err != nil || len(facts) != 4 || facts[3].Type != store.FactReviewOpened || opened != 1 || f.posts.Load() != 0 {
		t.Fatalf("reuse wrote %d facts, sent %d opened notifications and %d POSTs, err=%v", len(facts), opened, f.posts.Load(), err)
	}
}

func TestGiteeReviewCurrentReceiptAndActiveProjectGate(t *testing.T) {
	for _, change := range []string{"cleaned source", "new receipt", "archive"} {
		t.Run(change, func(t *testing.T) {
			h, f, commit := installGiteeReviewFixture(t, true, true)
			path := "/api/units/" + giteeReviewUnit + "/review"
			if resp, body := h.do(t, http.MethodPost, path, map[string]string{"tag": giteeReviewTag}, RoleSA); resp.StatusCode != 201 {
				t.Fatalf("create: %d %v", resp.StatusCode, body)
			}
			f.state, f.headSHA = "merged", ""
			if change == "archive" {
				backlogFact(t, h.st, projectsLog, store.FactProjectArchived, map[string]string{"id": giteeReviewProject})
			} else if change == "new receipt" {
				_, err := h.st.AppendOp(t.Context(), projectsLog, "gitee/repo/commit/"+strings.Repeat("c", 64), store.FactRepoCommitted, "SA", map[string]any{
					"id": giteeReviewProject, "provider": "gitee", "repo": "team/repo", "repoId": 42, "requestDigest": strings.Repeat("d", 64),
					"branch": giteeReviewHead, "base": giteeReviewHead, "baseSha": giteeReviewSHA, "repoCommit": giteeReviewMoved,
				})
				if err != nil {
					t.Fatal(err)
				}
			}
			want := "unknown"
			if change == "cleaned source" {
				want = "merged"
			}
			resp, body := h.do(t, http.MethodGet, path, nil, RoleSA)
			if rv, _ := body["review"].(map[string]any); resp.StatusCode != 200 || rv["state"] != want {
				t.Errorf("refresh: %d %v", resp.StatusCode, body)
			}
			if want == "unknown" {
				// 生产发布需先获得单独授权（#IL2RJ6），本用例测试授权之后的评审状态门禁。
				grantProdReleaseForTest(t, h.st, RoleSA, giteeReviewProject)
				resp, body = h.do(t, http.MethodPost, "/api/projects/"+giteeReviewProject+"/orch/release", map[string]any{
					"env": "生产", "units": []string{giteeReviewUnit},
				}, RoleSA)
				if gate, _ := body["gate"].(map[string]any); resp.StatusCode != 400 || gate["unknown"] != true {
					t.Fatalf("strict release: %d %v", resp.StatusCode, body)
				}
				return
			}
			facts, err := h.st.Load(t.Context(), giteeReviewUnit)
			if err != nil {
				t.Fatal(err)
			}
			units := []store.ReleaseUnit{{ID: giteeReviewUnit, Tag: giteeReviewTag, Commit: commit.No}}
			block, err := h.bff.verifyReleaseGitReviews(t.Context(), giteeReviewProject, "生产", 1, units, map[string]releaseReviewSnapshot{
				giteeReviewUnit: {commit: commit, files: map[string]string{"a.txt": "content"}, facts: facts, seq: len(facts)},
			})
			if err != nil || block != nil || units[0].GitReview == nil || units[0].GitReview.HeadSHA != giteeReviewSHA {
				t.Fatalf("merged evidence with source branch removed: %+v %v", block, err)
			}
		})
	}
}

func TestGiteeDeliveryReviewCASAndUnknownRetry(t *testing.T) {
	for _, name := range []string{"concurrent BFFs", "uncertain with no visible PR"} {
		t.Run(name, func(t *testing.T) {
			h, f, _ := installGiteeReviewFixture(t, true, true)
			peer := NewServer(h.st, h.st.Client(), h.bff.Sess, "fake")
			peer.giteeWrite = h.bff.giteeWrite
			request := func(server *Server) int {
				return archiveRequest(t, server.Handler(), RoleSA, http.MethodPost,
					"/api/units/"+giteeReviewUnit+"/review", `{"tag":"`+giteeReviewTag+`"}`).Code
			}
			if name == "concurrent BFFs" {
				f.postStarted, f.postContinue = make(chan struct{}), make(chan struct{})
				first := make(chan int, 1)
				go func() { first <- request(h.bff) }()
				select {
				case <-f.postStarted:
				case status := <-first:
					t.Fatalf("first request finished before POST: %d", status)
				}
				status := request(peer)
				close(f.postContinue)
				if firstStatus := <-first; firstStatus != 201 || status != 502 {
					t.Fatalf("concurrent results: first %d, second %d", firstStatus, status)
				}
			} else {
				f.loseWithoutCreate = true
				if first, second := request(h.bff), request(peer); first != 502 || second != 502 {
					t.Fatalf("ambiguous results: first %d, second %d", first, second)
				}
				// 平台列表可能晚于创建请求可见。回读可补录此前无法确认的 PR。
				f.exists = true
			}
			if status := request(peer); status != 201 || f.posts.Load() != 1 {
				t.Fatalf("reconciled status %d, POST count %d", status, f.posts.Load())
			}
			facts, err := h.st.Load(t.Context(), giteeReviewUnit)
			wantCount := 4
			if name == "uncertain with no visible PR" {
				wantCount = 5
			}
			if err != nil || len(facts) != wantCount || facts[len(facts)-1].Type != store.FactReviewOpened ||
				(wantCount == 5 && facts[3].Type != store.FactReviewFailed) {
				t.Fatalf("duplicate or missing PR evidence: %d facts, %v", len(facts), err)
			}
		})
	}
}

func TestGiteeDeliveryReviewLifecycleAndReleaseGate(t *testing.T) {
	h, f, commit := installGiteeReviewFixture(t, true, true)
	const path = "/api/units/" + giteeReviewUnit + "/review"
	preparation, body := h.do(t, http.MethodGet, path, nil, RoleSA)
	if preparation.StatusCode != 200 || body["preparation"].(map[string]any)["state"] != "ready" {
		t.Fatalf("review not prepared: %d %v", preparation.StatusCode, body)
	}
	if resp, body := h.do(t, http.MethodPost, path, map[string]string{"tag": giteeReviewTag}, RoleSA); resp.StatusCode != 201 {
		t.Fatalf("review not created: %d %v", resp.StatusCode, body)
	}
	var recorded []map[string]any
	for _, tc := range []struct {
		state, mergeable, sha, want string
		unknown, allowed            bool
	}{
		{"open", "null", giteeReviewSHA, "open", false, false},
		{"closed", "false", giteeReviewSHA, "closed", false, false},
		{"open", "true", giteeReviewSHA, "open", false, false},
		{"closed", "false", giteeReviewSHA, "closed", false, false},
		{"merged", "true", giteeReviewSHA, "merged", false, true},
		{"merged", "true", giteeReviewMoved, "unknown", true, false},
		{"locked", "null", giteeReviewSHA, "unknown", true, false},
	} {
		f.state, f.mergeable, f.prSHA = tc.state, tc.mergeable, tc.sha
		resp, body := h.do(t, http.MethodGet, path, nil, RoleSA)
		view, _ := body["review"].(map[string]any)
		if resp.StatusCode != 200 || view["state"] != tc.want || view["merged"] != tc.allowed || view["headSha"] != giteeReviewSHA {
			t.Fatalf("platform state %s: %d %v", tc.state, resp.StatusCode, body)
		}
		facts, err := h.st.Load(t.Context(), giteeReviewUnit)
		if err != nil {
			t.Fatal(err)
		}
		units := []store.ReleaseUnit{{ID: giteeReviewUnit, Tag: giteeReviewTag, Commit: commit.No}}
		block, err := h.bff.verifyReleaseGitReviews(t.Context(), giteeReviewProject, "生产", 1, units, map[string]releaseReviewSnapshot{
			giteeReviewUnit: {commit: commit, files: map[string]string{"a.txt": "content"}, facts: facts, seq: len(facts)},
		})
		if err != nil || (block == nil) != tc.allowed || block != nil && block.Gate.Unknown != tc.unknown {
			t.Fatalf("release gate for %s: %+v, %v", tc.state, block, err)
		}
		if tc.allowed && (units[0].GitReview == nil || units[0].GitReview.HeadSHA != giteeReviewSHA || units[0].GitReview.Number != "8") {
			t.Fatalf("release evidence: %+v", units[0].GitReview)
		}
		if tc.unknown && tc.state == "merged" && facts[len(facts)-1].Type == store.FactReviewRead {
			var read map[string]any
			if json.Unmarshal(facts[len(facts)-1].Payload, &read) != nil || read["state"] != "merged" {
				t.Fatalf("source mismatch rewrote historical evidence: %s", facts[len(facts)-1].Payload)
			}
		}
		recorded = append(recorded, map[string]any{"platformState": tc.state, "platformSHA": tc.sha, "readback": body, "releaseGate": block, "releaseEvidence": units[0].GitReview})
	}
	writeGiteeReviewEvidence(t, h, f, "gitee-review-facts.json", recorded)
}

func TestGiteeReviewSharesNoWriteAuthorityWithDefaultGitLab(t *testing.T) {
	h, f, _ := installGiteeReviewFixture(t, true, false)
	h.bff.SetDefaultGitLab(&scm.DefaultGitLab{BaseURL: "https://gitlab.invalid", Group: "i3-products", Branch: "main", Token: "local-fixture"})
	resp, body := h.do(t, http.MethodPost, "/api/units", map[string]any{
		"id": "gitee-other", "name": "Gitee 显式绑定", "kind": "pbc", "proj": giteeReviewProject,
	}, RolePA)
	if resp.StatusCode != 201 || body["repo"] != nil || body["repoError"] != nil {
		t.Fatalf("explicit Gitee binding fell back to GitLab: %d %v", resp.StatusCode, body)
	}
	resp, body = h.do(t, http.MethodPost, "/api/units/"+giteeReviewUnit+"/repo/sync", map[string]string{}, RoleSA)
	if resp.StatusCode != 400 || !strings.Contains(fmt.Sprint(body["error"]), "Gitee") {
		t.Fatalf("generic sync bypassed Gitee write scope: %d %v", resp.StatusCode, body)
	}
	// !84 的默认托管也记录 project.repo.committed，仍须区分平台、作用域和回执来源。
	backlogFact(t, h.st, projectsLog, store.FactRepoCommitted, map[string]any{
		"id": giteeReviewProject, "provider": "gitlab", "repo": "i3-products/gitee-app",
		"branch": giteeReviewHead, "managed": true, "repoCommit": giteeReviewSHA,
	})
	resp, body = h.do(t, http.MethodPost, "/api/units/"+giteeReviewUnit+"/review", map[string]string{"tag": giteeReviewTag}, RoleSA)
	if resp.StatusCode != 400 || !strings.Contains(fmt.Sprint(body["error"]), "提交回执") || f.posts.Load() != 0 {
		t.Fatalf("GitLab fact accepted as Gitee receipt: %d %v, POST %d", resp.StatusCode, body, f.posts.Load())
	}
}

func TestGiteeReviewRestoredProjectUsesItsUnchangedReceipt(t *testing.T) {
	h, f, _ := installGiteeReviewFixture(t, true, true)
	backlogFact(t, h.st, projectsLog, store.FactProjectArchived, map[string]string{"id": giteeReviewProject})
	path := "/api/units/" + giteeReviewUnit + "/review"
	tag := map[string]string{"tag": giteeReviewTag}
	if resp, body := h.do(t, http.MethodPost, path, tag, RoleSA); resp.StatusCode != 409 || f.posts.Load() != 0 {
		t.Fatalf("archived project reached Gitee: %d %v", resp.StatusCode, body)
	}
	backlogFact(t, h.st, projectsLog, store.FactProjectRestored, map[string]string{"id": giteeReviewProject})
	if resp, body := h.do(t, http.MethodPost, path, tag, RoleSA); resp.StatusCode != 201 || f.posts.Load() != 1 {
		t.Fatalf("restored project lost its unchanged receipt: %d %v", resp.StatusCode, body)
	}
}

func writeGiteeReviewEvidence(t *testing.T, h *harness, f *giteeReviewFixture, name string, checks []map[string]any) {
	t.Helper()
	dir := os.Getenv("I3_GITEE_REVIEW_EVIDENCE")
	if dir == "" {
		return
	}
	facts, err := h.st.Load(t.Context(), giteeReviewUnit)
	if err != nil {
		t.Fatal(err)
	}
	var reviews []store.Fact
	for _, fact := range facts {
		if fact.Type == store.FactReviewOpened || fact.Type == store.FactReviewRead || fact.Type == store.FactReviewFailed || fact.Type == store.FactTagCreated {
			reviews = append(reviews, fact)
		}
	}
	projectFacts, err := h.st.Load(t.Context(), projectsLog)
	if err != nil {
		t.Fatal(err)
	}
	var commits []store.Fact
	for _, fact := range projectFacts {
		if fact.Type == store.FactRepoCommitted {
			commits = append(commits, fact)
		}
	}
	raw, err := json.MarshalIndent(map[string]any{"remotePOSTs": f.posts.Load(), "facts": reviews, "sourceReceipts": commits, "checks": checks}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), append(raw, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestGiteeDeliveryReviewBrowser(t *testing.T) {
	dir := os.Getenv("I3_GITEE_REVIEW_EVIDENCE")
	if dir == "" {
		t.Skip("browser evidence is opt-in")
	}
	h, f, _ := installGiteeReviewFixture(t, true, true)
	h.bff.WebDir = filepath.Join("..", "..", "web", "dist")
	mux := http.NewServeMux()
	mux.Handle("/", h.bff.Handler())
	mux.HandleFunc("POST /__fixture/{state}", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch r.PathValue("state") {
		case "merged":
			f.state = "merged"
		case "advanced":
			f.prSHA = giteeReviewMoved
		default:
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "node", filepath.Join("..", "..", "web", "e2e", "acceptance_gitee_delivery_review.cjs"))
	cmd.Env = append(os.Environ(), "BASE="+srv.URL, "SHOTS="+dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("browser verification failed: %v\n%s", err, out)
	}
	if f.posts.Load() != 1 {
		t.Fatalf("browser made %d remote POSTs", f.posts.Load())
	}
	writeGiteeReviewEvidence(t, h, f, "browser-facts.json", nil)
}

func (f *giteeReviewFixture) row() string {
	mergedAt := "null"
	if f.state == "merged" {
		mergedAt = `"2026-12-10T09:43:02+08:00"`
	}
	return fmt.Sprintf(`{"number":8,"html_url":"https://gitee.com/team/repo/pulls/8","body":%q,"state":%q,"merged_at":%s,"mergeable":%s,"head":{"ref":%q,"sha":%q,"repo":{"id":%d,"full_name":"team/repo"}},"base":{"ref":%q,"repo":{"id":42,"full_name":"team/repo"}}}`,
		f.marker, f.state, mergedAt, f.mergeable, giteeReviewHead, f.prSHA, f.prHeadRepoID, f.prBase)
}

func TestGiteeDeliveryReviewAtSignedEndpoint(t *testing.T) {
	for _, tc := range []struct {
		name, altered                 string
		enable, receipt, exists, lose bool
		advance, race, deny, guest    bool
		cancel                        bool
		status, posts                 int
	}{
		{name: "create", enable: true, receipt: true, status: 201, posts: 1},
		{name: "existing", enable: true, receipt: true, exists: true, status: 201},
		{name: "lost response", enable: true, receipt: true, lose: true, status: 201, posts: 1},
		{name: "caller canceled after platform accepted", enable: true, receipt: true, cancel: true, status: 201, posts: 1},
		{name: "disabled by default", receipt: true, status: 403},
		{name: "missing commit receipt", enable: true, status: 400},
		{name: "unsigned", enable: true, receipt: true, guest: true, status: 403},
		{name: "advanced source", enable: true, receipt: true, advance: true, status: 409},
		{name: "advanced during POST", enable: true, receipt: true, race: true, status: 409, posts: 1},
		{name: "platform rejects write", enable: true, receipt: true, deny: true, status: 403, posts: 1},
		{name: "repository recreated", altered: "repo-id", enable: true, receipt: true, status: 403},
		{name: "source is default branch", altered: "default", enable: true, receipt: true, status: 403},
		{name: "created PR has wrong target", altered: "base", enable: true, receipt: true, status: 409, posts: 1},
		{name: "created PR came from fork", altered: "fork", enable: true, receipt: true, status: 409, posts: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, f, _ := installGiteeReviewFixture(t, tc.enable, tc.receipt)
			f.exists, f.loseResponse, f.moveOnCreate, f.deny = tc.exists, tc.lose, tc.race, tc.deny
			if tc.advance {
				f.headSHA = giteeReviewMoved
			}
			switch tc.altered {
			case "repo-id":
				f.repoID = 43
			case "default":
				f.defaultBranch = giteeReviewHead
			case "base":
				f.prBase = "release"
			case "fork":
				f.prHeadRepoID = 43
			}
			role := RoleSA
			if tc.guest {
				role = ""
			}
			path := "/api/units/" + giteeReviewUnit + "/review"
			handler := h.bff.Handler()
			first := handler
			if tc.cancel {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				f.cancelPost = cancel
				first = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { handler.ServeHTTP(w, r.WithContext(ctx)) })
			}
			response := archiveRequest(t, first, role, http.MethodPost, path, `{"tag":"`+giteeReviewTag+`"}`)
			if response.Code != tc.status || f.posts.Load() != int32(tc.posts) || strings.Contains(response.Body.String(), "synthetic-test-token") {
				t.Fatalf("POST = %d %s, remote POST count %d", response.Code, response.Body.String(), f.posts.Load())
			}
			t.Logf("BFF HTTP %d，远端 POST %d 次", response.Code, f.posts.Load())
			if tc.status != 201 {
				facts, err := h.st.Load(t.Context(), giteeReviewUnit)
				if err != nil || len(facts) != 3 {
					t.Fatalf("rejected operation changed delivery facts: %d, %v", len(facts), err)
				}
				return
			}
			var out struct {
				Review map[string]any `json:"review"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &out); err != nil || out.Review["headSha"] != giteeReviewSHA || out.Review["number"] != "8" || out.Review["state"] != "open" {
				t.Fatalf("missing pinned review evidence: %s", response.Body.String())
			}
			retry := archiveRequest(t, handler, role, http.MethodPost, path, `{"tag":"`+giteeReviewTag+`"}`)
			if retry.Code != 201 || f.posts.Load() != int32(tc.posts) {
				t.Fatalf("retry = %d %s, remote POST count %d", retry.Code, retry.Body.String(), f.posts.Load())
			}
		})
	}
}
