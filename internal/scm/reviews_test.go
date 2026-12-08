package scm

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGitHubReviewDeliveryEvidence(t *testing.T) {
	const marker = "<!-- i3-delivery:exact -->"
	const head = "i3/unit/1.0.1"
	const repo = "owner/repo"
	sha := strings.Repeat("a", 40)
	for _, tc := range []struct {
		name, sourceRepo string
		merged           *bool
		match            bool
	}{
		{name: "same repo", sourceRepo: repo, merged: new(true), match: true},
		{name: "fork", sourceRepo: "another/repo", merged: new(true)},
		{name: "missing merge flag", sourceRepo: repo, match: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/repos/owner/repo/pulls/7" {
					t.Errorf("意外的 GitHub 请求 %s %s", r.Method, r.URL)
				}
				body := map[string]any{"number": 7, "html_url": "https://github.com/owner/repo/pull/7",
					"body": "交付说明\r\n" + marker + "\r\n", "state": "closed",
					"head": map[string]any{"ref": head, "sha": sha, "repo": map[string]string{"full_name": tc.sourceRepo}},
					"base": map[string]any{"ref": "main", "repo": map[string]string{"full_name": repo}},
				}
				if tc.merged != nil {
					body["merged"] = *tc.merged
				}
				_ = json.NewEncoder(w).Encode(body)
			}))
			defer srv.Close()
			rv, err := GetReview(t.Context(), srv.Client(), ReviewRef{
				Ref: Ref{Provider: "github", Repo: repo, BaseURL: srv.URL}, Number: "7",
			})
			if err != nil {
				t.Fatal(err)
			}
			if rv.MatchesDelivery(head, "main", marker) != tc.match || rv.HeadSHA != sha ||
				rv.MergeKnown != (tc.merged != nil) || rv.Merged != (tc.merged != nil) {
				t.Fatalf("GitHub 评审证据不符：%+v", rv)
			}
		})
	}
}

// 评审的两条边界：
//   - 两家平台的请求形状不同，且失败必须带平台原文（不然人只能猜）；
//   - GitHub 的 closed 可能是「合并即关闭」，不能一律读成评审未通过。

func TestCreateReviewSendsEachPlatformShape(t *testing.T) {
	var githubBody, gitlabBody map[string]any
	decodeBody := func(r *http.Request, out any) error { return json.NewDecoder(r.Body).Decode(out) }
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = decodeBody(r, &body)
		switch {
		case r.URL.Path == "/repos/o/r/pulls":
			githubBody = body
			_, _ = w.Write([]byte(`{"number":7,"html_url":"https://github.com/o/r/pull/7","state":"open"}`))
		case r.URL.EscapedPath() == "/api/v4/projects/g%2Fd/merge_requests":
			gitlabBody = body
			_, _ = w.Write([]byte(`{"iid":17,"web_url":"https://gitlab.example.com/g/d/-/merge_requests/17","state":"opened"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	gh, err := CreateReview(t.Context(), srv.Client(), ReviewRequest{
		Ref:  Ref{Provider: "github", BaseURL: srv.URL, Repo: "o/r", Token: "t"},
		Head: "i3/fee/1.0.3", Base: "main", Title: "交付 fee 1.0.3", Body: "## 工作项\n- US-01",
	})
	if err != nil {
		t.Fatal(err)
	}
	if gh.Number != "7" || gh.State != "open" || gh.URL == "" {
		t.Fatalf("github review: %+v", gh)
	}
	for _, k := range []string{"title", "head", "base", "body"} {
		if _, ok := githubBody[k]; !ok {
			t.Fatalf("github body missing %q: %v", k, githubBody)
		}
	}

	gl, err := CreateReview(t.Context(), srv.Client(), ReviewRequest{
		Ref:  Ref{Provider: "gitlab", BaseURL: srv.URL, Repo: "g/d", Token: "t"},
		Head: "i3/fee/1.0.3", Base: "main", Title: "交付 fee 1.0.3", Body: "## 工作项",
	})
	if err != nil {
		t.Fatal(err)
	}
	if gl.Number != "17" || gl.State != "open" {
		t.Fatalf("gitlab review: %+v", gl)
	}
	// GitLab 用 source_branch / target_branch / description，字段名错一个平台就报 400。
	for _, k := range []string{"source_branch", "target_branch", "title", "description"} {
		if _, ok := gitlabBody[k]; !ok {
			t.Fatalf("gitlab body missing %q: %v", k, gitlabBody)
		}
	}
}

func TestCreateReviewPassesPlatformErrorTextThrough(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		// GitHub 的「No commits between main and i3/fee/1.0.3」原文要原样带回。
		_, _ = w.Write([]byte(`{"message":"Validation Failed: No commits between main and i3/fee/1.0.3"}`))
	}))
	defer srv.Close()

	_, err := CreateReview(t.Context(), srv.Client(), ReviewRequest{
		Ref:  Ref{Provider: "github", BaseURL: srv.URL, Repo: "o/r", Token: "t"},
		Head: "i3/fee/1.0.3", Base: "main", Title: "t", Body: "b",
	})
	if err == nil {
		t.Fatal("422 must be an error")
	}
	if !strings.Contains(err.Error(), "No commits between") || !strings.Contains(err.Error(), "422") {
		t.Fatalf("platform text must survive: %q", err.Error())
	}
}

func TestGetReviewNormalizesStates(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/repos/o/r/pulls/1":
			_, _ = w.Write([]byte(`{"number":1,"state":"closed","merged":true,"html_url":"u","head":{"ref":"h"},"base":{"ref":"b"}}`))
		case r.URL.Path == "/repos/o/r/pulls/2":
			_, _ = w.Write([]byte(`{"number":2,"state":"closed","merged":false,"html_url":"u","head":{"ref":"h"},"base":{"ref":"b"}}`))
		case r.URL.Path == "/repos/o/r/pulls/3":
			_, _ = w.Write([]byte(`{"number":3,"state":"open","merged":false,"html_url":"u","head":{"ref":"h"},"base":{"ref":"b"}}`))
		case r.URL.EscapedPath() == "/api/v4/projects/g%2Fd/merge_requests/9":
			_, _ = w.Write([]byte(`{"iid":9,"state":"merged","web_url":"u"}`))
		case r.URL.EscapedPath() == "/api/v4/projects/g%2Fd/merge_requests/10":
			_, _ = w.Write([]byte(`{"iid":10,"state":"closed","web_url":"u"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	gh := Ref{Provider: "github", BaseURL: srv.URL, Repo: "o/r", Token: "t"}
	gl := Ref{Provider: "gitlab", BaseURL: srv.URL, Repo: "g/d", Token: "t"}
	cases := []struct {
		ref    ReviewRef
		state  string
		merged bool
	}{
		{ReviewRef{Ref: gh, Number: "1"}, "merged", true},  // 合并即关闭
		{ReviewRef{Ref: gh, Number: "2"}, "closed", false}, // 关了但没合
		{ReviewRef{Ref: gh, Number: "3"}, "open", false},
		{ReviewRef{Ref: gl, Number: "9"}, "merged", true},
		{ReviewRef{Ref: gl, Number: "10"}, "closed", false},
	}
	for _, tc := range cases {
		got, err := GetReview(t.Context(), srv.Client(), tc.ref)
		if err != nil {
			t.Fatalf("%s/%s: %v", tc.ref.Provider, tc.ref.Number, err)
		}
		if got.State != tc.state || got.Merged != tc.merged {
			t.Fatalf("%s/%s: state=%q merged=%v, want %q %v", tc.ref.Provider, tc.ref.Number, got.State, got.Merged, tc.state, tc.merged)
		}
	}
}
