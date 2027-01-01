package scm

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"strconv"
	"testing"
	"time"
)

func TestVerifyWebhookSignature(t *testing.T) {
	now := time.Unix(1800000000, 0)
	const secret = "test-secret"
	const raw = "{ \"hello\":true }\n"
	mac := func(v string) []byte {
		m := hmac.New(sha256.New, []byte(secret))
		m.Write([]byte(v))
		return m.Sum(nil)
	}
	check := func(provider string, h http.Header, body, key string, valid bool) {
		t.Helper()
		if (VerifyWebhookSignature(provider, h, []byte(body), key, now) == nil) != valid {
			t.Fatalf("%s valid=%t", provider, valid)
		}
	}
	h := http.Header{}
	h.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac(raw)))
	check("github", h, raw, secret, true)
	check("github", h, raw+" ", secret, false)
	check("github", h, raw, "wrong", false)
	h.Set("X-Hub-Signature-256", hex.EncodeToString(mac(raw)))
	check("github", h, raw, secret, false)
	for _, provider := range []string{"gitlab", "gitee"} {
		h.Set("X-"+provider+"-Token", secret)
		check(provider, h, raw, secret, true)
		check(provider, h, raw, "wrong", false)
	}
	h.Set("X-Gitee-Timestamp", "")
	check("gitee", h, raw, secret, false)
	for _, delta := range []int64{-3601, -3600, 0, 3600, 3601} {
		for _, scale := range []int64{1, 1000} {
			ts := strconv.FormatInt((now.Unix()+delta)*scale, 10)
			h.Set("X-Gitee-Timestamp", ts)
			h.Set("X-Gitee-Token", base64.StdEncoding.EncodeToString(mac(ts+"\n"+secret)))
			check("gitee", h, raw, secret, delta >= -3600 && delta <= 3600)
			check("gitee", h, raw, "wrong", false)
		}
	}
}

func TestParseWebhookEvents(t *testing.T) {
	const repo = `"repository":{"full_name":"g/r","id":9},`
	const project = `"project":{"path_with_namespace":"g/sub/r","id":9},`
	const push = `"ref":"refs/heads/topic/a","before":"abc","after":"def"`
	const pr = `"number":23,"pull_request":{"state":"closed","merged":true,"head":{"ref":"dev","sha":"123"},"base":{"ref":"main"}}`
	const issue = `"state":"closed","title":"fix","labels":[{"name":"bug"}],"assignees":[{"login":"bob"}]`
	for _, tc := range []struct{ provider, event, fields, kind string }{
		{"github", "push", repo + push, "push"},
		{"gitlab", "Push Hook", project + push, "push"},
		{"gitee", "Push Hook", repo + `"hook_id":13,` + push, "push"},
		{"github", "pull_request", repo + pr, "review"},
		{"gitee", "Pull Request Hook", repo + pr, "review"},
		{"gitlab", "Merge Request Hook", project + `"object_attributes":{"iid":23,"action":"merge","state":"merged","source_branch":"dev","target_branch":"main","last_commit":{"id":"123"}}`, "review"},
		{"github", "issues", repo + `"issue":{"number":1,` + issue + "}", "issue"},
		{"gitee", "Issue Hook", repo + `"issue":{"number":"IL123",` + issue + "}", "issue"},
		{"gitlab", "Issue Hook", project + `"object_attributes":{"iid":1,"state":"closed","title":"fix"},"labels":[{"title":"bug"}],"assignees":[{"username":"bob"}]`, "issue"},
		{"github", "ping", "", "ignored"}, {"gitee", "Star Hook", "", "ignored"}, {"gitlab", "Note Hook", "", "ignored"},
	} {
		t.Run(tc.provider+"/"+tc.event, func(t *testing.T) {
			h := http.Header{}
			h.Set("X-"+tc.provider+"-Event", tc.event)
			h.Set("X-GitHub-Delivery", "delivery")
			ev, err := ParseWebhookEvent(tc.provider, h, []byte("{"+tc.fields+"}"))
			if err != nil || ev.Kind != tc.kind {
				t.Fatal(ev, err)
			}
			if tc.kind == "ignored" {
				return
			}
			if ev.RepoID != 9 || ev.DeliveryID == "" || tc.provider == "gitlab" && ev.Repo != "g/sub/r" {
				t.Fatal(ev)
			}
			switch tc.kind {
			case "push":
				if ev.Branch != "topic/a" || ev.HeadSHA != "def" || ev.PrevSHA != "abc" {
					t.Fatal(ev)
				}
			case "review":
				if !ev.Merged || ev.ReviewState != "merged" || ev.ReviewNumber != "23" || ev.HeadBranch != "dev" || ev.BaseBranch != "main" || ev.HeadCommitSHA != "123" {
					t.Fatal(ev)
				}
			case "issue":
				if ev.IssueState != "closed" || ev.IssueTitle != "fix" || len(ev.IssueLabels) != 1 || ev.IssueLabels[0] != "bug" || len(ev.IssueAssignees) != 1 || ev.IssueAssignees[0] != "bob" || tc.provider == "gitee" && ev.IssueNumber != "IL123" {
					t.Fatal(ev)
				}
			}
		})
	}
}

func TestParseWebhookDelivery(t *testing.T) {
	h := http.Header{}
	h.Set("X-Gitlab-Event", "Push Hook")
	raw := []byte(`{"ref":"refs/heads/a","project":{"path_with_namespace":"/my/repo.GIT/"}}`)
	sum := sha256.Sum256(raw)
	for _, tc := range []struct{ key, value string }{
		{"", hex.EncodeToString(sum[:])}, {"X-Request-Id", "request"}, {"X-Gitlab-Event-UUID", "event"},
	} {
		if tc.key != "" {
			h.Set(tc.key, tc.value)
		}
		ev, err := ParseWebhookEvent("gitlab", h, raw)
		if err != nil || ev.DeliveryID != tc.value || ev.Repo != "my/repo" {
			t.Fatal(ev, err)
		}
	}
}
