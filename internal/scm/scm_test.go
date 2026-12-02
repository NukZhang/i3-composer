package scm

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestGitLabCommitSendsSingleCommitWithActions(t *testing.T) {
	var paths []string
	var branch, message string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.EscapedPath() != "/api/v4/projects/group%2Fdemo/repository/commits" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Header.Get("PRIVATE-TOKEN") != "glpat" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var body struct {
			Branch  string `json:"branch"`
			Message string `json:"commit_message"`
			Actions []struct {
				Path string `json:"file_path"`
			} `json:"actions"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		branch, message = body.Branch, body.Message
		for _, a := range body.Actions {
			paths = append(paths, a.Path)
		}
		_, _ = w.Write([]byte(`{"id":"abcdef123456"}`))
	}))
	defer srv.Close()

	sha, err := Commit(t.Context(), srv.Client(), CommitRequest{
		Ref:     Ref{Provider: "gitlab", BaseURL: srv.URL, Repo: "group/demo", Token: "glpat"},
		Branch:  "feature/x",
		Message: "提交生成代码",
		Files:   map[string]string{"b.go": "package b", "a.go": "package a"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if sha != "abcdef123456" || branch != "feature/x" || message != "提交生成代码" {
		t.Fatalf("sha=%q branch=%q msg=%q", sha, branch, message)
	}
	if strings.Join(paths, ",") != "a.go,b.go" {
		t.Fatalf("actions should be sorted: %v", paths)
	}
}

func TestGitHubCommitCreatesBlobsTreeCommitAndMovesBranch(t *testing.T) {
	var mu sync.Mutex
	var moved string
	var blobCount int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer ghp" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		path := r.URL.Path
		switch {
		case r.Method == http.MethodGet && path == "/repos/o/r/git/ref/heads/main":
			_, _ = w.Write([]byte(`{"object":{"sha":"commit0"}}`))
		case r.Method == http.MethodGet && path == "/repos/o/r/git/commits/commit0":
			_, _ = w.Write([]byte(`{"tree":{"sha":"tree0"}}`))
		case r.Method == http.MethodPost && path == "/repos/o/r/git/blobs":
			blobCount++
			_, _ = w.Write([]byte(`{"sha":"blob` + string(rune('0'+blobCount)) + `"}`))
		case r.Method == http.MethodPost && path == "/repos/o/r/git/trees":
			_, _ = w.Write([]byte(`{"sha":"tree1"}`))
		case r.Method == http.MethodPost && path == "/repos/o/r/git/commits":
			_, _ = w.Write([]byte(`{"sha":"commit1"}`))
		case r.Method == http.MethodPatch && path == "/repos/o/r/git/refs/heads/main":
			var body struct {
				SHA string `json:"sha"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			moved = body.SHA
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	sha, err := Commit(t.Context(), srv.Client(), CommitRequest{
		Ref:     Ref{Provider: "github", BaseURL: srv.URL, Repo: "o/r", Token: "ghp"},
		Branch:  "main",
		Message: "提交生成代码",
		Files:   map[string]string{"main.go": "package main"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if sha != "commit1" || moved != "commit1" || blobCount != 1 {
		t.Fatalf("sha=%q moved=%q blobs=%d", sha, moved, blobCount)
	}
}

func TestTestRepoReportsAccessErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/o/r" && r.Header.Get("Authorization") == "Bearer ok" {
			_, _ = w.Write([]byte(`{"full_name":"o/r"}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	if err := TestRepo(t.Context(), srv.Client(), Ref{Provider: "github", BaseURL: srv.URL, Repo: "o/r", Token: "ok"}); err != nil {
		t.Fatalf("ok repo: %v", err)
	}
	if err := TestRepo(t.Context(), srv.Client(), Ref{Provider: "github", BaseURL: srv.URL, Repo: "o/r", Token: "bad"}); err == nil {
		t.Fatal("bad token should fail")
	}
}

func TestCommitValidatesInput(t *testing.T) {
	if _, err := Commit(t.Context(), nil, CommitRequest{Branch: "main", Message: "m"}); err == nil {
		t.Fatal("empty files must fail")
	}
	if _, err := Commit(t.Context(), nil, CommitRequest{Files: map[string]string{"a": "b"}, Message: "m"}); err == nil {
		t.Fatal("empty branch must fail")
	}
}
