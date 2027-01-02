package bff

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/pipeline"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

func TestReleaseGitReviewRequiredBeforeBatch(t *testing.T) {
	h := newHarness(t)
	pipe, err := pipeline.New(h.st, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h.bff.Pipe = pipe
	t.Cleanup(pipe.StopAll)
	appendReleaseReviewFact(t, h.st, unitsLog, store.FactUnitCreated, store.Unit{ID: "svc", Kind: "pbc", Proj: "p1"})
	appendReleaseReviewFact(t, h.st, "svc", store.FactCommitCreated, domain.Commit{No: "1.0.1", Digest: "sha256:fixture"})
	appendReleaseReviewFact(t, h.st, "svc", store.FactTagCreated, map[string]string{
		"tag": "v1.0.0", "commit": "1.0.1", "digest": "sha256:fixture",
	})
	// 生产发布需先获得单独授权（#IL2RJ6），本用例测试授权之后的 Git 评审前置门禁。
	grantProdReleaseForTest(t, h.st, RoleSA, "p1")

	resp, body := h.do(t, http.MethodPost, "/api/projects/p1/orch/release", map[string]any{
		"env": "生产", "units": []string{"svc"},
	}, RoleSA)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("未审发布返回 %d %v，期望拒绝", resp.StatusCode, body)
	}
	facts, err := h.st.Load(t.Context(), releasesLog)
	if err != nil || len(facts) != 0 {
		t.Fatalf("准入拒绝应无批次事实：%v %v", facts, err)
	}
}

func TestReleaseGitReviewChecksLiveEvidence(t *testing.T) {
	const unit, tag, commit, repoID = "release-review", "v1.0.0", "1.0.1", "group/demo"
	const project, base, number = "p1", "main", "17"
	const treeVersion = "1.0.1"
	const gitPrefix = "/api/v4/projects/group%2Fdemo/"
	const readPath = gitPrefix + "merge_requests/" + number
	const reviewPath = "/group/demo/-/merge_requests/" + number
	head := "i3/" + unit + "/" + commit
	headSHA := strings.Repeat("a", 40)
	tree := domain.Tree{domain.Code: treeVersion}
	treeSHA := domain.TreeSHA(tree)
	t.Setenv("I3_SECRET_KEY", base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef")))
	buildPipe, err := pipeline.New(nil, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	buildPipe.Store = artifacts.New(t.TempDir())
	files, err := buildPipe.Code(t.Context(), wf.GenerationInput{Unit: wf.UnitInfo{ID: unit, Kind: "pbc"}, Title: "Git 评审准入", Change: "new", ADText: "# AD\n后端采用 Go 1.24 服务。"})
	if err != nil {
		t.Fatal(err)
	}
	build, err := buildPipe.Build(t.Context(), unit, commit, domain.KindPBC, files)
	if err != nil {
		t.Fatal(err)
	}
	locked := domain.Commit{No: commit, Tag: tag, Tree: tree, TreeSHA: treeSHA, Digest: build.Digest}

	for _, tc := range []struct {
		name, env, kind, state, invalid string
		strict, unsigned                bool
		status                          int
		unknown, gitRead                bool
	}{
		{name: "merged current review with old opening schema", status: 201, gitRead: true},
		{name: "staging also checks", env: "预发", state: "opened", status: 400, gitRead: true},
		{name: "closed unmerged", state: "closed", status: 400, gitRead: true},
		{name: "unknown state", state: "locked", status: 400, unknown: true, gitRead: true},
		{name: "read unavailable even with cached merged", invalid: "unavailable", status: 400, unknown: true, gitRead: true},
		{name: "failed opening", invalid: "failed", status: 400, unknown: true},
		{name: "previous tag", invalid: "old-tag", status: 400, unknown: true},
		{name: "rebuilt after tag", invalid: "rebuilt", status: 400, unknown: true},
		{name: "legacy tag without tree proof", invalid: "old-tag-schema", status: 400, unknown: true},
		{name: "moved to a project sharing the repo", invalid: "moved", status: 400, unknown: true},
		{name: "rebound repo", invalid: "repo", status: 400, unknown: true},
		{name: "rebound target branch", invalid: "base", status: 400, unknown: true},
		{name: "different GitLab instance", invalid: "url", status: 400, unknown: true, gitRead: true},
		{name: "fork with copied marker", invalid: "fork", status: 400, unknown: true, gitRead: true},
		{name: "legacy review without delivery marker", invalid: "marker", status: 400, unknown: true, gitRead: true},
		{name: "branch name is not a Git SHA", invalid: "sha", status: 400, unknown: true, gitRead: true},
		{name: "merged source differs from tag", invalid: "files", status: 400, gitRead: true},
		{name: "source no longer available", invalid: "missing-file", status: 400, unknown: true, gitRead: true},
		{name: "unit changed during the Git read", invalid: "changed", status: 409, gitRead: true},
		{name: "unsigned cannot read Git or write facts", unsigned: true, status: http.StatusForbidden},
		{name: "SIT defaults relaxed", env: "SIT", invalid: "failed", status: 201},
		{name: "UAT defaults relaxed", env: "UAT", invalid: "failed", status: 201},
		{name: "SIT configured strict", env: "SIT", strict: true, invalid: "failed", status: 400, unknown: true},
		{name: "UAT configured strict", env: "UAT", strict: true, state: "opened", status: 400, gitRead: true},
		{name: "definition only Agent", kind: "agent", invalid: "failed", status: 201},
		{name: "historical code bearing hybrid", kind: "hybrid", invalid: "failed", status: 400, unknown: true},
		{name: "mixed batch stops before any release fact", invalid: "mixed", status: 400, unknown: true, gitRead: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("I3_RELEASE_TEST_REQUIRE_GIT_REVIEW", "0")
			if tc.strict {
				t.Setenv("I3_RELEASE_TEST_REQUIRE_GIT_REVIEW", "1")
			}
			h := newHarness(t)
			pipe, err := pipeline.New(h.st, t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			pipe.Store = buildPipe.Store
			h.bff.Pipe = pipe
			t.Cleanup(pipe.StopAll)
			appendFact := func(stream, kind string, payload any) {
				t.Helper()
				appendReleaseReviewFact(t, h.st, stream, kind, payload)
			}
			// 生产发布需先获得单独授权（#IL2RJ6）；仅给已签名的 SA 预置授权，unsigned 用例仍走未签名 403。
			grantProdReleaseForTest(t, h.st, RoleSA, "")

			var requests, reads atomic.Int32
			repo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				switch r.Method + " " + r.URL.EscapedPath() {
				case "GET " + readPath:
					reads.Add(1)
					if tc.invalid == "unavailable" {
						w.WriteHeader(http.StatusServiceUnavailable)
						return
					}
					if tc.invalid == "changed" {
						_, err := h.st.Append(r.Context(), unit, store.FactReviewFailed, "fixture", map[string]string{
							"tag": tag, "commit": commit, "error": "concurrent update",
						})
						if err != nil {
							t.Error(err)
						}
					}
					state, sourceID, sha := tc.state, 37, headSHA
					if state == "" {
						state = "merged"
					}
					if tc.invalid == "fork" {
						sourceID = 38
					}
					if tc.invalid == "sha" {
						sha = head
					}
					marker := deliveryReviewMarker("", unit, tag, locked)
					if tc.invalid == "marker" {
						marker = "legacy description"
					}
					_ = json.NewEncoder(w).Encode(map[string]any{
						"iid": 17, "web_url": "http://" + r.Host + reviewPath, "description": marker, "state": state,
						"source_branch": head, "target_branch": base, "sha": sha,
						"project_id": 37, "source_project_id": sourceID, "target_project_id": 37,
					})
				default:
					const prefix = "/api/v4/projects/group/demo/repository/files/app/"
					file, ok := strings.CutPrefix(r.URL.Path, prefix)
					file, raw := strings.CutSuffix(file, "/raw")
					content, exists := files[file]
					if r.Method != http.MethodGet || !ok || !raw || !exists || r.URL.Query().Get("ref") != headSHA {
						t.Errorf("意外的 Git 请求 %s %s", r.Method, r.URL)
						w.WriteHeader(http.StatusNotFound)
						return
					}
					switch tc.invalid {
					case "missing-file":
						w.WriteHeader(http.StatusNotFound)
					case "files":
						fmt.Fprint(w, content+"\n源提交已变")
					default:
						fmt.Fprint(w, content)
					}
				}
			}))
			t.Cleanup(repo.Close)
			reviewURL := repo.URL + reviewPath

			binding := store.RepoBinding{Provider: "gitlab", Repo: repoID, Branch: base, Subdir: "app", CredentialID: "gc1"}
			proj := project
			if tc.invalid == "moved" {
				proj = "p2"
			}
			if tc.invalid == "repo" {
				binding.Repo = "group/another"
			}
			if tc.invalid == "base" {
				binding.Branch = "next"
			}
			appendFact(projectsLog, store.FactProjectCreated, map[string]any{"id": proj, "name": proj, "repo": binding})
			appendFact(integrationsLog, store.FactGitCredentialAdded, map[string]string{"id": "gc1", "provider": "gitlab"})
			creds, err := h.bff.gitCredentialStore()
			if err != nil {
				t.Fatal(err)
			}
			if err := creds.Save(t.Context(), "gc1", "gitlab", repo.URL, "sample-token"); err != nil {
				t.Fatal(err)
			}
			kind := tc.kind
			if kind == "" {
				kind = "pbc"
			}
			current := store.Unit{ID: unit, Kind: kind, Proj: project}
			appendFact(unitsLog, store.FactUnitCreated, current)
			appendFact(unit, store.FactArtifactDrafted, domain.Version{T: domain.Code, V: treeVersion, St: domain.StAccepted, Files: files})
			appendFact(unit, store.FactCommitCreated, locked)
			// 只在通过路径起真实进程，其余路径只核对写入和读回。
			if tc.gitRead && tc.status == 201 {
				appendFact(unit, store.FactBuildSucceeded, map[string]any{"commit": commit, "digest": build.Digest, "binary": true})
			}
			tagFact := map[string]string{"tag": tag, "commit": commit, "treeSha": treeSHA, "digest": build.Digest}
			if tc.invalid == "old-tag-schema" {
				delete(tagFact, "treeSha")
			}
			appendFact(unit, store.FactTagCreated, tagFact)
			if tc.invalid == "rebuilt" {
				appendFact(unit, store.FactBuildSucceeded, map[string]string{"commit": commit, "digest": "sha256:rebuilt"})
			}
			opened := store.ReviewRef{Unit: unit, Tag: tag, Commit: commit, Provider: "gitlab", Repo: repoID,
				Number: number, URL: reviewURL, Head: head, Base: base}
			if tc.invalid == "old-tag" {
				opened.Tag = "v0.9.0"
			}
			if tc.invalid == "url" {
				opened.URL = "https://other.example.test" + reviewPath
			}
			if tc.invalid == "failed" {
				appendFact(unit, store.FactReviewFailed, map[string]string{"tag": tag, "commit": commit, "error": "Git declined"})
			} else {
				appendFact(unit, store.FactReviewOpened, opened)
				appendFact(unit, store.FactReviewRead, map[string]any{"number": number, "state": "merged", "merged": true})
			}
			if tc.invalid == "moved" {
				appendFact(unitsLog, store.FactUnitRemoved, map[string]string{"id": unit})
				current.Proj = proj
				appendFact(unitsLog, store.FactUnitCreated, current)
				appendFact(unit, store.FactUnitCreated, map[string]int{"registrySeq": 3})
			}
			env, role := tc.env, RoleSA
			if env == "" {
				env = "生产"
			}
			var unitFactCount int
			if tc.unsigned {
				role = ""
				before, err := h.st.Load(t.Context(), unit)
				if err != nil {
					t.Fatal(err)
				}
				unitFactCount = len(before)
			}
			units := []string{unit}
			if tc.invalid == "mixed" {
				const unreviewed = "other"
				appendFact(unitsLog, store.FactUnitCreated, store.Unit{ID: unreviewed, Kind: "pbc", Proj: proj})
				appendFact(unreviewed, store.FactCommitCreated, locked)
				appendFact(unreviewed, store.FactTagCreated, tagFact)
				units = append(units, unreviewed)
			}
			resp, body := h.do(t, http.MethodPost, "/api/projects/"+proj+"/orch/release", map[string]any{
				"env": env, "units": units, "role": "SA",
			}, role)
			t.Logf("%s HTTP %d %v", env, resp.StatusCode, body)
			if resp.StatusCode != tc.status {
				t.Fatalf("release HTTP %d, want %d", resp.StatusCode, tc.status)
			}
			var wantReads int32
			if tc.gitRead {
				wantReads = 1
			}
			if reads.Load() != wantReads {
				t.Fatalf("Git read count = %d, want %d", reads.Load(), wantReads)
			}
			if tc.unsigned && requests.Load() != 0 {
				t.Fatalf("无签名请求访问了 Git：%d 次", requests.Load())
			}
			facts, err := h.st.Load(t.Context(), releasesLog)
			if err != nil {
				t.Fatal(err)
			}
			if tc.status != http.StatusCreated {
				if len(facts) != 0 {
					t.Fatalf("准入拒绝留下发布事实：%v", facts)
				}
				if tc.status == http.StatusBadRequest {
					gate, _ := body["gate"].(map[string]any)
					if gate["ok"] != false || (gate["unknown"] == true) != tc.unknown {
						t.Fatalf("准入表达错误：%v", gate)
					}
				}
				unitFacts, err := h.st.Load(t.Context(), unit)
				if err != nil {
					t.Fatal(err)
				}
				if tc.unsigned && len(unitFacts) != unitFactCount {
					t.Fatalf("无签名请求新增了单元事实：原有 %d 条，现有 %d 条", unitFactCount, len(unitFacts))
				}
				for _, fact := range unitFacts {
					if fact.Type == store.FactDeploySucceeded {
						t.Fatalf("准入拒绝留下部署事实：%v", fact)
					}
				}
				return
			}
			if len(facts) == 0 || facts[0].Type != store.FactReleaseBatch {
				t.Fatalf("准入通过但没有批次事实：%v", facts)
			}
			var batch store.ReleaseBatch
			if err := json.Unmarshal(facts[0].Payload, &batch); err != nil {
				t.Fatal(err)
			}
			got := batch.Units[0]
			if !tc.gitRead {
				if got.GitReview != nil {
					t.Fatalf("未查 Git 的批次得到了评审证据：%+v", got)
				}
				return
			}
			proof := got.GitReview
			if got.Tag != tag || got.Commit != commit || got.Digest != build.Digest ||
				proof == nil || proof.Repo != repoID || proof.HeadSHA != headSHA || proof.State != "merged" {
				t.Fatalf("批次没有锁定当前版本的 Git 证据：%+v", got)
			}
			if _, err := time.Parse(time.RFC3339, proof.CheckedAt); err != nil {
				t.Fatal(err)
			}
			if !pipe.Alive(unit, env) || len(facts) != 2 || facts[1].Type != store.FactReleaseProgress {
				t.Fatalf("通过后未完成真实部署与批次进度：%v", facts)
			}
		})
	}
}

func appendReleaseReviewFact(t *testing.T, log *store.Store, stream, kind string, payload any) {
	t.Helper()
	if _, err := log.Append(t.Context(), stream, kind, "fixture", payload); err != nil {
		t.Fatal(err)
	}
}
