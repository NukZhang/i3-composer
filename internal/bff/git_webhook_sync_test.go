package bff

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

func syncHook(t *testing.T, h *harness, provider, project, unit, repo string, auto bool) webhookResponse {
	t.Helper()
	rec := archiveRequest(t, h.bff.Handler(), RoleSA, "POST", hooksPath, fmt.Sprintf(`{"provider":%q,"projectId":%q,"unitId":%q,"repo":%q,"autoCreateItems":%t}`, provider, project, unit, repo, auto))
	var c webhookResponse
	if rec.Code != 201 || json.Unmarshal(rec.Body.Bytes(), &c) != nil || c.AutoCreateItems != auto {
		t.Fatal("创建钩子失败", rec.Code)
	}
	return c
}

func deliverSyncHook(t *testing.T, h *harness, c webhookResponse, event, id, body string) webhookDeliveryRow {
	t.Helper()
	headers := http.Header{}
	headers.Set("X-"+c.Provider+"-Event", event)
	mac := hmac.New(sha256.New, []byte(c.Secret))
	switch c.Provider {
	case "gitlab":
		headers.Set("X-Gitlab-Token", c.Secret)
		headers.Set("X-Gitlab-Event-UUID", id)
	case "github":
		mac.Write([]byte(body))
		headers.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
		headers.Set("X-GitHub-Delivery", id)
	case "gitee":
		ts := strconv.FormatInt(time.Now().UnixMilli(), 10)
		mac.Write([]byte(ts + "\n" + c.Secret))
		headers.Set("X-Gitee-Timestamp", ts)
		headers.Set("X-Gitee-Token", base64.StdEncoding.EncodeToString(mac.Sum(nil)))
	}
	start := time.Now()
	rec := sendTestHook(h.bff.Handler(), c.CallbackPath, body, headers)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "accepted") {
		t.Fatal(rec.Code, rec.Body)
	}
	for time.Since(start) < 500*time.Millisecond {
		rec = archiveRequest(t, h.bff.Handler(), RoleSA, "GET", "/api/projects/"+c.ProjectID+"/repo/webhook-deliveries?limit=1", "")
		var out struct{ Deliveries []webhookDeliveryRow }
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
			t.Fatal(rec.Code, rec.Body)
		}
		if len(out.Deliveries) == 1 {
			row := out.Deliveries[0]
			if row.HookID == c.ID && (row.DeliveryID == id || c.Provider == "gitee") {
				if row.Seq == 0 || row.At == "" || strings.Contains(rec.Body.String(), c.Secret) || strings.Contains(rec.Body.String(), "private-body") {
					t.Fatal("投递摘要异常")
				}
				return row
			}
		}
		time.Sleep(3 * time.Millisecond)
	}
	t.Fatal("500ms 内未获得投递结果", rec.Body)
	return webhookDeliveryRow{}
}

func webhookFixture(t *testing.T, provider string, svc http.Handler, own bool) *harness {
	t.Helper()
	h := newHarness(t)
	server := httptest.NewServer(svc)
	t.Cleanup(server.Close)
	cred := h.addCredential(t, provider, server.URL, "mock-token")
	b := store.RepoBinding{Provider: provider, CredentialID: cred, Repo: "group/proj", Branch: "main"}
	appendReleaseReviewFact(t, h.st, projectsLog, store.FactProjectCreated, store.ProjectRow{ID: "proj", Name: "proj", Repo: &b})
	u := store.Unit{ID: "u1", Kind: "pbc", Proj: "proj"}
	appendReleaseReviewFact(t, h.st, unitsLog, store.FactUnitCreated, u)
	if own {
		appendReleaseReviewFact(t, h.st, unitsLog, store.FactUnitRepoBound, map[string]any{"id": u.ID, "repo": store.UnitRepoBinding{Provider: provider, CredentialID: cred, Repo: b.Repo, Branch: b.Branch, Role: "pbc"}})
	}
	return h
}

func externalQueue(status string) *StoryMergeQueue {
	q := NewStoryMergeQueue(MergeQueueDeps{})
	u := q.unitQueue("u1")
	u.order = []string{"story"}
	u.entries["story"] = &MergeQueueEntry{StoryID: "story", PRNumber: 4, Status: status, Error: "old"}
	return q
}

func TestMergeQueueExternalMerge(t *testing.T) {
	for _, status := range []string{MergeStatusQueued, MergeStatusConflict, MergeStatusAwaitingApproval, MergeStatusRunning, MergeStatusMerging, MergeStatusFailed, MergeStatusMerged} {
		q := externalQueue(status)
		callbacks := 0
		q.deps.OnMerged = func(_ context.Context, unit, story string, e MergeQueueEntry) ([]string, error) {
			if !q.IsCompleting(unit, story) || e.Status != MergeStatusMerged {
				t.Fatal("未按队列合入顺序唤醒")
			}
			callbacks++
			return nil, nil
		}
		want := status == MergeStatusQueued || status == MergeStatusConflict || status == MergeStatusAwaitingApproval
		if q.MarkExternallyMerged("u1", 5, "other") || q.MarkExternallyMerged("u1", 4, "sha") != want || q.MarkExternallyMerged("u1", 4, "other") {
			t.Fatal(status)
		}
		if (callbacks == 1) != want || q.IsCompleting("u1", "story") {
			t.Fatal(status, callbacks)
		}
		e, _ := q.GetEntry("u1", "story")
		if want && (e.MergeCommitSHA != "sha" || e.Status != MergeStatusMerged || e.Error != "") || !want && e.Status != status {
			t.Fatal(e)
		}
	}
}

func TestGitWebhookSyncGitLabReview(t *testing.T) {
	var fail atomic.Bool
	tree := domain.Tree{domain.Code: "1.0.1"}
	commit := domain.Commit{No: "1.0.1", Tag: "v1", Tree: tree, TreeSHA: domain.TreeSHA(tree), Digest: "sha256:fixture"}
	sha := strings.Repeat("a", 40)
	const head = "i3/u1/1.0.1"
	const path = "/group/proj/-/merge_requests/4"
	h := webhookFixture(t, "gitlab", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("PRIVATE-TOKEN") != "mock-token" {
			w.WriteHeader(401)
			return
		}
		if fail.Load() {
			http.Error(w, "private-body", 500)
			return
		}
		switch r.URL.Path {
		case "/api/v4/projects/group/proj/merge_requests/4":
			fmt.Fprintf(w, `{"iid":4,"web_url":%q,"state":"merged","sha":%q,"merge_commit_sha":"merge-sha","source_branch":%q,"target_branch":"main","project_id":37,"source_project_id":37,"target_project_id":37,"description":%q}`, "http://"+r.Host+path, sha, head, deliveryReviewMarker("", "u1", "v1", commit))
		case "/api/v4/projects/group/proj/repository/files/a.txt/raw":
			fmt.Fprint(w, "content")
		default:
			http.NotFound(w, r)
		}
	}), false)
	b, err := h.bff.resolveEffectiveUnitRepo(t.Context(), "u1")
	if err != nil || b == nil {
		t.Fatal(err)
	}
	ref, err := h.bff.unitRepoRef(t.Context(), b)
	if err != nil {
		t.Fatal(err)
	}
	appendReleaseReviewFact(t, h.st, "u1", store.FactCommitCreated, commit)
	appendReleaseReviewFact(t, h.st, "u1", store.FactTagCreated, map[string]string{"tag": "v1", "commit": commit.No, "treeSha": commit.TreeSHA, "digest": commit.Digest})
	appendReleaseReviewFact(t, h.st, "u1", store.FactReviewOpened, store.ReviewRef{Number: "4", Unit: "u1", Tag: "v1", Commit: commit.No, Provider: "gitlab", Repo: "group/proj", URL: ref.BaseURL + path, State: "open", Head: head, Base: "main"})
	h.bff.mergeQueue = externalQueue(MergeStatusConflict)
	c := syncHook(t, h, "gitlab", "proj", "", "group/proj", false)
	const body = `{"project":{"path_with_namespace":"group/proj"},"object_attributes":{"iid":4,"state":"merged","merge_commit_sha":"forged"}}`
	fail.Store(true)
	row := deliverSyncHook(t, h, c, "Merge Request Hook", "failure", body)
	if row.Status != "failed" || row.FactsAppended != 0 || len(mustRepoFacts(t, h.st, "u1")) != 3 {
		t.Fatal(row)
	}
	fail.Store(false)
	row = deliverSyncHook(t, h, c, "Merge Request Hook", "success", body)
	facts := mustRepoFacts(t, h.st, "u1")
	last := facts[len(facts)-1]
	if row.Status != "synced" || row.FactsAppended != 1 || last.Actor != "git-webhook:gitlab" || last.OpID != "review/read/4/merged" || !strings.Contains(string(last.Payload), `"merged":true`) || !strings.Contains(string(last.Payload), sha) {
		t.Fatal(row, string(last.Payload))
	}
	if e, _ := h.bff.mergeQueue.GetEntry("u1", "story"); e.Status != MergeStatusMerged || e.MergeCommitSHA != "merge-sha" {
		t.Fatal(e)
	}
	units := []store.ReleaseUnit{{ID: "u1", Commit: commit.No, Tag: "v1"}}
	block, err := h.bff.verifyReleaseGitReviews(t.Context(), "proj", "生产", 1, units, map[string]releaseReviewSnapshot{"u1": {commit: commit, files: map[string]string{"a.txt": "content"}, facts: facts, seq: len(facts)}})
	if err != nil || block != nil {
		t.Fatal(err, block)
	}
	resp, data := h.do(t, "GET", "/api/units/u1/review", nil, RoleSA)
	if resp.StatusCode != 200 || data["review"].(map[string]any)["merged"] != true || len(mustRepoFacts(t, h.st, "u1")) != 4 {
		t.Fatal(data)
	}
}

func TestGitWebhookSyncPush(t *testing.T) {
	svc := &fakeGitLab{defaultBr: "main", commits: []string{"newsha"}, treePages: [][]map[string]string{{{"path": "a.txt", "type": "blob"}}}}
	h := webhookFixture(t, "gitlab", svc, true)
	c := syncHook(t, h, "gitlab", "proj", "", "group/proj", false)
	const body = `{"project":{"path_with_namespace":"group/proj"},"ref":"refs/heads/main","after":"newsha"}`
	if row := deliverSyncHook(t, h, c, "Push Hook", "other", strings.Replace(body, "main", "other", 1)); row.Status != "ignored" || row.Detail != "non-tracked branch" {
		t.Fatal(row)
	}
	if row := deliverSyncHook(t, h, c, "Push Hook", "first", body); row.Status != "synced" || row.FactsAppended != 2 {
		t.Fatal(row)
	}
	if row := deliverSyncHook(t, h, c, "Push Hook", "echo", body); row.Status != "ignored" || row.FactsAppended != 0 {
		t.Fatal(row)
	}
	for _, stream := range []string{projectsLog, "u1"} {
		facts := mustRepoFacts(t, h.st, stream)
		var base store.RepoBaseline
		if json.Unmarshal(facts[len(facts)-1].Payload, &base) != nil || base.Commit != "newsha" || base.Head != base.Commit || base.Tree == nil {
			t.Fatal(base)
		}
	}
}

func TestGitWebhookSyncGitHubIssue(t *testing.T) {
	var closed atomic.Bool
	closed.Store(true)
	h := webhookFixture(t, "github", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		state := "open"
		if closed.Load() {
			state = "closed"
		}
		fmt.Fprintf(w, `{"number":%s,"state":%q,"title":"new","body":"private-body","updated_at":"rev","assignees":[{"login":"dev"}]}`, r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:], state)
	}), true)
	c := syncHook(t, h, "github", "proj", "u1", "group/proj", true)
	src := &store.ItemSource{Kind: "issue", Provider: "github", Repo: "group/proj", Number: "7", State: "open"}
	appendReleaseReviewFact(t, h.st, "u1", store.FactItemCreated, store.Item{ID: "US-07", PBC: "u1", Run: "tagged", St: "done", Version: "1", Tag: "v1", Source: src})
	appendReleaseReviewFact(t, h.st, "u1", store.FactDefect, domain.Defect{ID: "BUG-1", PBC: "u1", RepairItem: "US-07"})
	appendReleaseReviewFact(t, h.st, "u1", store.FactDefectIssue, map[string]any{"defect": "BUG-1", "issue": domain.DefectIssue{Provider: "github", Repo: "group/proj", Number: "7", State: "open", URL: "https://github.com/group/proj/issues/7"}})
	const body = `{"repository":{"full_name":"group/proj"},"issue":{"number":7,"state":"closed"}}`
	for i, state := range []string{"closed", "open", "closed"} {
		closed.Store(state == "closed")
		row := deliverSyncHook(t, h, c, "issues", fmt.Sprint(i), body)
		facts := mustRepoFacts(t, h.st, "u1")
		if row.FactsAppended != 2 || facts[len(facts)-2].Type != store.FactItemSource || facts[len(facts)-1].Type != store.FactDefectIssue {
			t.Fatal(row)
		}
		v, err := store.Project("u1", facts)
		if err != nil {
			t.Fatal(err)
		}
		item := v.Items["US-07"]
		if item.Run != "tagged" || item.St != "done" || item.Version != "1" || item.Tag != "v1" || item.Source.State != state || item.Source.Title != "new" || len(item.Source.Assignees) != 1 || v.Defects[0].Issue.State != state {
			t.Fatal(item, v.Defects)
		}
	}
	closed.Store(false)
	for i := range 2 {
		row := deliverSyncHook(t, h, c, "issues", fmt.Sprint(i+3), strings.Replace(body, "7", "8", 1))
		if row.FactsAppended != 1-i {
			t.Fatal(row)
		}
	}
}

func TestGitWebhookSyncGiteeReview(t *testing.T) {
	h, f, _ := installGiteeReviewFixture(t, true, true)
	if resp, body := h.do(t, "POST", "/api/units/"+giteeReviewUnit+"/review", map[string]string{"tag": giteeReviewTag}, RoleSA); resp.StatusCode != 201 {
		t.Fatal(body)
	}
	f.mu.Lock()
	f.state, f.mergeable = "merged", "true"
	f.mu.Unlock()
	c := syncHook(t, h, "gitee", giteeReviewProject, giteeReviewUnit, "team/repo", false)
	row := deliverSyncHook(t, h, c, "Pull Request Hook", "", `{"hook_id":42,"repository":{"full_name":"team/repo"},"pull_request":{"number":8,"state":"open"}}`)
	if row.Status != "synced" || row.FactsAppended != 1 {
		t.Fatal(row)
	}
	reviews, err := h.bff.loadReviews(t.Context(), giteeReviewUnit)
	if err != nil || !reviews.CurrentReview().Merged {
		t.Fatal(err, reviews)
	}
}
