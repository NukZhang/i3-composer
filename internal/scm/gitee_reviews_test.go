package scm

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestGiteeReviewLookupChecksDetailBeforeDeclaringAmbiguity(t *testing.T) {
	const (
		sha        = "1111111111111111111111111111111111111111"
		old        = "2222222222222222222222222222222222222222"
		head, base = "i3/unit/1.0.1", "main"
		marker     = "delivery-marker"
		repository = "/api/v5/repos/team/repo"
	)
	row := func(number int, state, headSHA string) string {
		return fmt.Sprintf(`{"number":%d,"html_url":"https://gitee.com/team/repo/pulls/%d","body":%q,"state":%q,"head":{"ref":%q,"sha":%q,"repo":{"id":42,"full_name":"team/repo"}},"base":{"ref":%q,"repo":{"id":42,"full_name":"team/repo"}}}`,
			number, number, marker, state, head, headSHA, base)
	}
	for _, tc := range []struct {
		name, listSHA, detailSHA, want string
		includeSecond                  bool
	}{
		{"old PR stale in list", sha, old, "8", true},
		{"two exact reviews", sha, sha, "", true},
		{"only exact PR has stale summary SHA", old, sha, "7", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &http.Client{Transport: giteeRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				var body string
				switch r.URL.Path {
				case repository:
					body = `{"id":42,"full_name":"team/repo","public":true,"default_branch":"main"}`
				case repository + "/pulls":
					body = "[" + row(7, "closed", tc.listSHA)
					if tc.includeSecond {
						body += "," + row(8, "open", sha)
					}
					body += "]"
				case repository + "/pulls/7":
					body = row(7, "closed", tc.detailSHA)
				case repository + "/pulls/8":
					body = row(8, "open", sha)
				default:
					t.Fatalf("unrecognized endpoint: %s", r.URL.Path)
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
			})}
			got, err := FindDeliveryReview(t.Context(), client, ReviewRequest{
				Ref:  Ref{Provider: "gitee", Repo: "team/repo", Token: "fixture"},
				Head: head, Base: base, HeadSHA: sha, GiteeRepoID: 42,
			}, marker)
			if tc.want == "" {
				if got != nil || !errors.Is(err, ErrGiteeReviewConflict) {
					t.Fatalf("ambiguous exact match: %+v %v", got, err)
				}
			} else if err != nil || got == nil || got.Number != tc.want {
				t.Fatalf("the only exact match should be reused: %+v %v", got, err)
			}
		})
	}
}

func TestGiteeReviewReadsLifecycleFromExactRepository(t *testing.T) {
	const sha = "1111111111111111111111111111111111111111"
	for _, tc := range []struct {
		name, state, mergeTime, mergeable, want string
	}{
		{"open with unknown mergeability", "open", "null", "null", "open"},
		{"closed", "closed", "null", "true", "closed"},
		{"merged", "merged", `"2026-12-10T09:43:02+08:00"`, "true", "merged"},
		{"missing merge evidence", "merged", "null", "true", "unknown"},
		{"contradictory merge evidence", "open", `"2026-12-10T09:43:02+08:00"`, "true", "unknown"},
		{"unrecognized state", "testing", "null", "true", "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &http.Client{Transport: giteeRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				var body string
				switch r.URL.Path {
				case "/api/v5/repos/team/repo":
					body = `{"id":42,"full_name":"team/repo","public":true,"default_branch":"main"}`
				case "/api/v5/repos/team/repo/pulls/3":
					body = fmt.Sprintf(`{"number":3,"html_url":"https://gitee.com/team/repo/pulls/3","body":"marker","state":%q,"merged_at":%s,"mergeable":%s,"head":{"ref":"i3/unit/1.0.1","sha":%q,"repo":{"id":42,"full_name":"team/repo"}},"base":{"ref":"main","repo":{"id":42,"full_name":"team/repo"}}}`, tc.state, tc.mergeTime, tc.mergeable, sha)
				default:
					t.Fatalf("unexpected endpoint %s", r.URL.Path)
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
			})}
			got, err := GetReview(t.Context(), client, ReviewRef{Ref: Ref{Provider: "gitee", Repo: "team/repo", Token: "fixture"}, Number: "3", GiteeRepoID: 42})
			if err != nil || got.State != tc.want || got.Merged != (tc.want == "merged") || got.HeadSHA != sha || !got.MatchesDelivery("i3/unit/1.0.1", "main", "marker") {
				t.Fatalf("read = %+v, %v", got, err)
			}
		})
	}
}
