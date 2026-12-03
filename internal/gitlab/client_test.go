package gitlab

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

const (
	testProject = "/gitlab/api/v4/projects/17"
	testToken   = "fake-test-token"
	testRef     = "i3-sit-release-42"
	testSHA     = "0123456789012345678901234567890123456789"
	testImage   = "sha256:1234567890123456789012345678901234567890123456789012345678901234"
)

func newTestClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("PRIVATE-TOKEN") != testToken || !strings.HasPrefix(r.URL.Path, testProject+"/") {
			t.Errorf("unexpected authentication or project path %s", r.URL.Path)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		handler(w, r)
	}))
	t.Cleanup(s.Close)
	client, err := New(s.URL+"/gitlab/", 17, testToken, s.Client())
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func TestExportRecoversCommittedSnapshotAfterLostResponse(t *testing.T) {
	var commits atomic.Int32
	var changed, additionalCommit atomic.Bool
	repoFiles := map[string][]byte{}
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + strings.TrimPrefix(r.URL.Path, testProject) {
		case "GET /repository/branches/" + testRef:
			if commits.Load() == 0 {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			sha := testSHA
			if additionalCommit.Load() {
				sha = "1234567890123456789012345678901234567890"
			}
			fmt.Fprintf(w, `{"name":%q,"commit":{"id":%q}}`, testRef, sha)
		case "POST /repository/commits":
			if commits.Add(1) != 1 {
				t.Error("recovery issued a second commit")
				w.WriteHeader(http.StatusConflict)
				return
			}
			var req struct {
				Branch      string `json:"branch"`
				StartBranch string `json:"start_branch"`
				Force       bool   `json:"force"`
				Actions     []struct {
					Action   string `json:"action"`
					FilePath string `json:"file_path"`
					Content  string `json:"content"`
					Encoding string `json:"encoding"`
				} `json:"actions"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if req.Branch != testRef || req.StartBranch != "main" || req.Force || len(req.Actions) != 3 {
				t.Errorf("unexpected commit scope %+v", req)
			}
			for _, a := range req.Actions {
				if a.Action != "create" || a.Encoding != "base64" {
					t.Errorf("unexpected commit action %+v", a)
				}
				var err error
				repoFiles[a.FilePath], err = base64.StdEncoding.DecodeString(a.Content)
				if err != nil {
					t.Error(err)
				}
			}
			if string(repoFiles["src/main.go"]) != "package main\n" || !slices.Equal(repoFiles["src/data/fixture.bin"], []byte{0xff, 0x00, 0x0a}) || len(repoFiles["src/.i3-export.json"]) == 0 {
				t.Errorf("unexpected exported files %+v", repoFiles)
			}
			w.WriteHeader(http.StatusBadGateway)
		case "HEAD /repository/files/src/.i3-export.json", "HEAD /repository/files/src/main.go", "HEAD /repository/files/src/data/fixture.bin":
			sha := testSHA
			if additionalCommit.Load() {
				sha = "1234567890123456789012345678901234567890"
			}
			if r.URL.Query().Get("ref") != sha || !strings.Contains(r.URL.EscapedPath(), "src%2F") {
				t.Errorf("file lookup was not scoped to the immutable commit: %s", r.URL)
			}
			file := strings.TrimPrefix(r.URL.Path, testProject+"/repository/files/")
			body := repoFiles[file]
			if changed.Load() && file == "src/main.go" {
				body = []byte("modified on GitLab")
			}
			w.Header().Set("X-Gitlab-Content-Sha256", fmt.Sprintf("%x", sha256.Sum256(body)))
			w.Header().Set("X-Gitlab-Last-Commit-Id", testSHA)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	files := map[string]string{"main.go": "package main\n", "data/fixture.bin": "\xff\x00\x0a"}
	for range 2 {
		sha, err := client.Export(context.Background(), testRef, files)
		if err != nil || sha != testSHA {
			t.Fatalf("Export() = %q, %v", sha, err)
		}
	}
	changed.Store(true)
	if sha, err := client.Export(context.Background(), testRef, files); !IsPermanent(err) || sha != "" {
		t.Fatalf("Export() accepted changed source: %q, %v", sha, err)
	}
	changed.Store(false)
	additionalCommit.Store(true)
	if sha, err := client.Export(context.Background(), testRef, files); !IsPermanent(err) || sha != "" {
		t.Fatalf("Export() accepted a commit after the snapshot: %q, %v", sha, err)
	}
}

func TestRejectsRefAndArtifactPathsOutsideExportScope(t *testing.T) {
	var requests atomic.Int32
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusBadRequest)
	})
	for _, ref := range []string{"main", "i3-sit-../../main", "i3-sit-%2Fmain", "i3-sit-", "i3-sit-branch?ref=main"} {
		if _, err := client.Export(context.Background(), ref, map[string]string{"go.mod": "content"}); err == nil {
			t.Errorf("Export() accepted ref %q", ref)
		}
		if _, err := client.Start(context.Background(), ref, nil); err == nil {
			t.Errorf("Start() accepted ref %q", ref)
		}
	}
	for _, name := range []string{"../.gitlab-ci.yml", "nested/../../.gitlab-ci.yml", "dir//main.go", "/.gitlab-ci.yml", `..\.gitlab-ci.yml`, ".i3-export.json", ".git/config", "input\x00"} {
		if _, err := client.Export(context.Background(), testRef, map[string]string{name: "content"}); err == nil {
			t.Errorf("Export() accepted filename %q", name)
		}
	}
	if requests.Load() != 0 {
		t.Errorf("invalid input issued %d GitLab requests", requests.Load())
	}
}

func TestExportVerifiesContentOfNewCommit(t *testing.T) {
	var posted atomic.Bool
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + strings.TrimPrefix(r.URL.Path, testProject) {
		case "GET /repository/branches/" + testRef:
			if !posted.Load() {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			fmt.Fprintf(w, `{"name":%q,"commit":{"id":%q}}`, testRef, testSHA)
		case "POST /repository/commits":
			posted.Store(true)
			w.WriteHeader(http.StatusCreated)
			fmt.Fprintf(w, `{"id":%q}`, testSHA)
		case "HEAD /repository/files/src/.i3-export.json":
			w.Header().Set("X-Gitlab-Content-Sha256", fmt.Sprintf("%x", sha256.Sum256([]byte("wrong content"))))
			w.Header().Set("X-Gitlab-Last-Commit-Id", testSHA)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	if sha, err := client.Export(context.Background(), testRef, map[string]string{"go.mod": "module sit\n"}); sha != "" || !IsPermanent(err) {
		t.Fatalf("Export() accepted a new commit with different contents: %q, %v", sha, err)
	}
}

func testPipeline(w io.Writer, status string) {
	fmt.Fprintf(w, `{"id":75,"ref":%q,"source":"api","sha":%q,"status":%q,"web_url":"https://gitlab.example.com/test/-/pipelines/75"}`, testRef, testSHA, status)
}

func TestStartRecoversPipelineAndChecksSameVariables(t *testing.T) {
	var posts atomic.Int32
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + strings.TrimPrefix(r.URL.Path, testProject) {
		case "GET /pipelines":
			q := r.URL.Query()
			if q.Get("ref") != testRef || q.Get("source") != "api" {
				t.Errorf("unexpected pipeline lookup %s", r.URL)
			}
			fmt.Fprint(w, "[")
			if posts.Load() > 0 {
				testPipeline(w, "pending")
			}
			fmt.Fprint(w, "]")
		case "GET /pipelines/75/variables":
			fmt.Fprint(w, `[{"key":"I3_BATCH","value":"42","variable_type":"env_var"}]`)
		case "POST /pipeline":
			var req struct {
				Ref       string `json:"ref"`
				Variables []struct {
					Key   string `json:"key"`
					Value string `json:"value"`
				} `json:"variables"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Ref != testRef || len(req.Variables) != 1 || req.Variables[0].Key != "I3_BATCH" || req.Variables[0].Value != "42" {
				t.Errorf("unexpected launch request %+v, %v", req, err)
			}
			posts.Add(1)
			w.WriteHeader(http.StatusBadGateway)
		case "GET /pipelines/75":
			testPipeline(w, "success")
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	var attempts sync.WaitGroup
	for range 2 {
		attempts.Go(func() {
			p, err := client.Start(context.Background(), testRef, map[string]string{"I3_BATCH": "42"})
			if err != nil || p.ID != 75 || p.SHA != testSHA || p.Status != "pending" || p.WebURL != "https://gitlab.example.com/test/-/pipelines/75" {
				t.Errorf("Start() = %+v, %v", p, err)
			}
		})
	}
	attempts.Wait()
	if _, err := client.Start(context.Background(), testRef, map[string]string{"I3_BATCH": "wrong"}); err == nil {
		t.Error("Start() recovered a pipeline with different input")
	}
	if posts.Load() != 1 {
		t.Fatalf("Start() issued %d new pipeline requests", posts.Load())
	}
	if p, err := client.Get(context.Background(), 75); err != nil || p.ID != 75 || p.Status != "success" {
		t.Fatalf("Get() = %+v, %v", p, err)
	}
}

func TestStartAcceptsCreateResponseWithoutSource(t *testing.T) {
	var lookups atomic.Int32
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + strings.TrimPrefix(r.URL.Path, testProject) {
		case "GET /pipelines":
			lookups.Add(1)
			fmt.Fprint(w, `[]`)
		case "POST /pipeline":
			w.WriteHeader(http.StatusCreated)
			fmt.Fprintf(w, `{"id":75,"ref":%q,"sha":%q,"status":"pending","web_url":"https://gitlab.example.com/test/-/pipelines/75"}`, testRef, testSHA)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	p, err := client.Start(context.Background(), testRef, nil)
	if err != nil || p.ID != 75 || lookups.Load() != 1 {
		t.Fatalf("Start() = %+v, %v after %d lookups", p, err, lookups.Load())
	}
}

func TestStartLeavesDuplicatePipelinesPending(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != testProject+"/pipelines" {
			t.Errorf("ambiguous operation attempted to create another pipeline: %s %s", r.Method, r.URL)
		}
		fmt.Fprint(w, `[{"id":75},{"id":76}]`)
	})
	p, err := client.Start(t.Context(), testRef, nil)
	if p.ID != 0 || err == nil || IsPermanent(err) || !strings.Contains(err.Error(), "75、76") {
		t.Fatalf("duplicate pipelines should block the target for reconciliation: %+v, %v", p, err)
	}
}

func TestConfirmsFailureOnlyBeforeDeploymentOrWithMatchedReceipt(t *testing.T) {
	const sit = "https://sit.example.com"
	for _, tc := range []struct {
		name, status, started, receiptSHA string
		confirmed                         bool
	}{
		{"skipped before deploy", "skipped", "", "", true},
		{"receiver restored previous deployment", "failed", "2026-11-30T10:00:00Z", testSHA, true},
		{"receipt belongs to another deployment", "failed", "2026-11-30T10:00:00Z", strings.Repeat("d", 40), false},
		{"runner disconnected", "canceled", "2026-11-30T10:00:00Z", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				switch path := strings.TrimPrefix(r.URL.Path, testProject); path {
				case "/pipelines/75/jobs":
					fmt.Fprintf(w, `[{"id":81,"name":"deploy_sit","status":%q,"started_at":%q,"pipeline":{"id":75},"commit":{"id":%q}}]`, tc.status, tc.started, testSHA)
				case "/jobs/81/artifacts/deploy-result.json":
					if tc.receiptSHA == "" {
						w.WriteHeader(http.StatusNotFound)
						return
					}
					fmt.Fprintf(w, `{"commitSha":%q,"url":%q,"status":"rejected"}`, tc.receiptSHA, sit)
				default:
					t.Errorf("unexpected request %s", path)
					w.WriteHeader(http.StatusNotFound)
				}
			})
			if confirmed, err := client.ConfirmedFailure(t.Context(), 75, testSHA, sit); confirmed != tc.confirmed {
				t.Fatalf("ConfirmedFailure = %v, %v", confirmed, err)
			}
		})
	}
}

func TestResultReadsSuccessfulDeploymentArtifactByJobID(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + strings.TrimPrefix(r.URL.Path, testProject) {
		case "GET /pipelines/75/jobs":
			if r.URL.Query().Get("page") == "2" {
				fmt.Fprintf(w, `[{"id":81,"name":"deploy_sit","status":"success","pipeline":{"id":75},"commit":{"id":%q}}]`, testSHA)
				return
			}
			w.Header().Set("X-Next-Page", "2")
			fmt.Fprint(w, `[{"id":82,"name":"build","status":"success","pipeline":{"id":75}}]`)
		case "GET /jobs/81/artifacts/deploy-result.json":
			fmt.Fprintf(w, `{"commitSHA":%q,"imageDigest":%q,"url":"https://sit.example.com/app"}`, testSHA, testImage)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	result, err := client.Result(context.Background(), 75)
	if err != nil || result.CommitSHA != testSHA || result.ImageDigest != testImage || result.URL != "https://sit.example.com/app" {
		t.Fatalf("Result() = %+v, %v", result, err)
	}
}

func TestResultRejectsArtifactFromAnotherCommit(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + strings.TrimPrefix(r.URL.Path, testProject) {
		case "GET /pipelines/75/jobs":
			fmt.Fprintf(w, `[{"id":81,"name":"deploy_sit","status":"success","pipeline":{"id":75},"commit":{"id":%q}}]`, testSHA)
		case "GET /jobs/81/artifacts/deploy-result.json":
			fmt.Fprintf(w, `{"commitSHA":"1234567890123456789012345678901234567890","imageDigest":%q,"url":"https://sit.example.com/app"}`, testImage)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	if result, err := client.Result(context.Background(), 75); !IsPermanent(err) || result != (Result{}) {
		t.Fatalf("Result() accepted mismatched commit: %+v, %v", result, err)
	}
}

func TestErrorClassificationKeepsTransientAPIStateRetryable(t *testing.T) {
	var status atomic.Int32
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/pipelines/75/jobs") {
			fmt.Fprintf(w, `[{"id":81,"name":"deploy_sit","status":"success","pipeline":{"id":75},"commit":{"id":%q}}]`, testSHA)
			return
		}
		w.WriteHeader(int(status.Load()))
	})
	for _, tc := range []struct {
		status    int32
		permanent bool
	}{
		{http.StatusBadRequest, true}, {http.StatusUnauthorized, true}, {http.StatusForbidden, true},
		{http.StatusRequestTimeout, false}, {http.StatusConflict, false}, {http.StatusTooManyRequests, false}, {http.StatusBadGateway, false},
	} {
		status.Store(tc.status)
		_, err := client.Get(context.Background(), 75)
		if err == nil || IsPermanent(err) != tc.permanent {
			t.Errorf("Get() HTTP %d classified %v, error %v", tc.status, IsPermanent(err), err)
		}
	}
	status.Store(http.StatusNotFound)
	if _, err := client.Result(context.Background(), 75); err == nil || IsPermanent(err) {
		t.Errorf("artifact 404 was not retryable: %v", err)
	}
}

func TestCredentialStaysWithinConfiguredAPI(t *testing.T) {
	var redirect, received atomic.Bool
	external := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received.Store(true)
		testPipeline(w, "success")
	}))
	defer external.Close()
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if redirect.Load() {
			w.Header().Set("Location", external.URL+"?secret="+testToken)
			w.WriteHeader(http.StatusTemporaryRedirect)
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprintf(w, `{"message":%q}`, testToken)
	})
	for _, shouldRedirect := range []bool{false, true} {
		redirect.Store(shouldRedirect)
		if _, err := client.Get(context.Background(), 75); err == nil || strings.Contains(err.Error(), testToken) {
			t.Fatalf("unsafe Get() error = %v", err)
		}
	}
	if received.Load() {
		t.Fatal("GitLab client visited a different origin")
	}
	if _, err := New("https://user:"+testToken+"@example.com", 17, testToken, nil); err == nil || strings.Contains(err.Error(), testToken) {
		t.Fatalf("unsafe New() error = %v", err)
	}
}
