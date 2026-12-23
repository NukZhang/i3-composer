package bff

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/pipeline"
	"github.com/zhangkun/i3-composer/internal/store"
)

func TestGiteeReleaseGateAtOriginalEndpoint(t *testing.T) {
	const project, unit, tag, commit = "gitee-gate", "gitee-api", "v1.0.0", "1.0.1"
	const digest = "sha256:synthetic-gitee-gate"
	tree := domain.Tree{domain.Code: "1.0.1"}
	treeSHA := domain.TreeSHA(tree)
	evidenceDir := os.Getenv("I3_GITEE_RELEASE_EVIDENCE")
	var records []map[string]any
	for _, tc := range []struct {
		env    string
		strict bool
	}{{"生产", false}, {"预发", false}, {"SIT", true}, {"UAT", true}} {
		t.Run(tc.env, func(t *testing.T) {
			t.Setenv("I3_RELEASE_TEST_REQUIRE_GIT_REVIEW", "0")
			if tc.strict {
				t.Setenv("I3_RELEASE_TEST_REQUIRE_GIT_REVIEW", "1")
			}
			h := newHarness(t)
			pipe, err := pipeline.New(h.st, t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			h.bff.Pipe = pipe
			t.Cleanup(pipe.StopAll)

			appendReleaseReviewFact(t, h.st, projectsLog, store.FactProjectCreated, map[string]any{
				"id": project, "name": "Gitee 发布门禁验收", "repo": store.RepoBinding{Provider: "gitee", Repo: "fixture/public"},
			})
			appendReleaseReviewFact(t, h.st, unitsLog, store.FactUnitCreated, store.Unit{ID: unit, Name: "Gitee 交付夹具", Kind: "pbc", Proj: project})
			appendReleaseReviewFact(t, h.st, unit, store.FactCommitCreated, store.CommitCreated{Commit: domain.Commit{
				No: commit, Tree: tree, TreeSHA: treeSHA, Digest: digest,
			}})
			appendReleaseReviewFact(t, h.st, unit, store.FactTagCreated, map[string]string{
				"tag": tag, "commit": commit, "treeSha": treeSHA, "digest": digest,
			})
			if tc.env == "生产" {
				// 生产发布需先获得单独授权（#IL2RJ6），本用例测试授权之后的 Gitee 评审门禁。
				grantProdReleaseForTest(t, h.st, RoleSA, project)
			}

			var platformCalls atomic.Int32
			old := scmHTTPClient
			scmHTTPClient = &http.Client{Transport: giteeFixtureTransport(func(*http.Request) (*http.Response, error) {
				platformCalls.Add(1)
				return nil, http.ErrAbortHandler
			})}
			t.Cleanup(func() { scmHTTPClient = old })
			res, body := h.do(t, http.MethodPost, "/api/projects/"+project+"/orch/release", map[string]any{
				"env": tc.env, "mode": "full", "units": []string{unit},
			}, RoleSA)
			gate, _ := body["gate"].(map[string]any)
			message, _ := body["error"].(string)
			if res.StatusCode != http.StatusBadRequest || gate["key"] != "git-review" || gate["unknown"] != true || gate["ok"] != false ||
				!strings.Contains(message, "判不了：Gitee 交付评审缺少当前项目、仓库与分支的授权") {
				t.Fatalf("Gitee 严格发布的门禁结论 = %d %v", res.StatusCode, body)
			}
			if evidenceDir != "" && tc.env == "生产" {
				checkGiteeReleaseGateBrowser(t, h, evidenceDir)
			}
			facts, err := h.st.Load(t.Context(), releasesLog)
			if err != nil || len(facts) != 0 || platformCalls.Load() != 0 {
				t.Fatalf("Gitee 门禁拒绝不得调用外部平台或落发布事实，远端请求 %d 次，事实 %d 条，错误 %v", platformCalls.Load(), len(facts), err)
			}
			unitFacts, err := h.st.Load(t.Context(), unit)
			if err != nil || len(unitFacts) != 2 || unitFacts[1].Type != store.FactTagCreated {
				t.Fatalf("门禁拒绝应保留交付 tag，事实 %v，错误 %v", unitFacts, err)
			}
			records = append(records, map[string]any{
				"env": tc.env, "strictTestRelease": tc.strict, "status": res.StatusCode, "response": body,
				"releaseFactCount": len(facts), "platformCalls": platformCalls.Load(), "tagFact": unitFacts[1],
			})
		})
	}
	if evidenceDir != "" && !t.Failed() {
		raw, err := json.MarshalIndent(records, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(evidenceDir, "release-gate-facts.json"), append(raw, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// 只有归档验收时启动浏览器，页面与 API 使用同一份隔离后的合成账本。
func checkGiteeReleaseGateBrowser(t *testing.T, h *harness, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	h.bff.WebDir = filepath.Join("..", "..", "web", "dist")
	server := httptest.NewServer(h.bff.Handler())
	defer server.Close()
	cmd := exec.CommandContext(t.Context(), "node", filepath.Join("..", "..", "web", "e2e", "acceptance_gitee_release_gate.cjs"))
	cmd.Env = append(os.Environ(), "BASE="+server.URL, "SHOTS="+dir)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Gitee 发布门禁页面验收失败：%v\n%s", err, output)
	}
}
