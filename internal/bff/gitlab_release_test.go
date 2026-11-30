package bff

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/gitlab"
	"github.com/zhangkun/i3-composer/internal/store"
)

type testGitLabSIT struct {
	sha, origin, runStatus string
	exported               map[string]string
	started                map[string]string
}

func (g *testGitLabSIT) Export(_ context.Context, _ string, files map[string]string) (string, error) {
	g.exported = files
	return g.sha, nil
}

func (g *testGitLabSIT) Start(_ context.Context, _ string, vars map[string]string) (gitlab.Pipeline, error) {
	g.started = vars
	return gitlab.Pipeline{ID: 8, SHA: g.sha, Status: "pending", WebURL: "http://gitlab.internal/group/project/-/pipelines/8"}, nil
}

func (g *testGitLabSIT) Get(_ context.Context, _ int64) (gitlab.Pipeline, error) {
	return gitlab.Pipeline{ID: 8, SHA: g.sha, Status: g.runStatus}, nil
}

func (g *testGitLabSIT) Result(_ context.Context, _ int64) (gitlab.Result, error) {
	return gitlab.Result{CommitSHA: g.sha, ImageDigest: "sha256:" + strings.Repeat("b", 64), URL: g.origin}, nil
}

func (g *testGitLabSIT) ConfirmedFailure(_ context.Context, _ int64, _, _ string) (bool, error) {
	return true, nil
}

func TestGitLabReleaseResumesLockedSourceAndRequiresPublicHealth(t *testing.T) {
	h := newHarness(t)
	const unitID, proj, commit = "material-master", "p1", "1.2.3"
	registerUnit(t, h.st, unitID)
	add := func(fact string, payload any) {
		t.Helper()
		if _, err := h.st.Append(t.Context(), unitID, fact, "test", payload); err != nil {
			t.Fatal(err)
		}
	}
	digest := "sha256:" + strings.Repeat("1", 64)
	add(store.FactArtifactDrafted, domain.Version{T: domain.Code, V: "1.0.0", Files: map[string]string{"go.mod": "module test", "main.go": "package main"}})
	add(store.FactCommitCreated, domain.Commit{No: commit, Tree: domain.Tree{domain.Code: "1.0.0"}})
	add(store.FactBuildSucceeded, map[string]any{"commit": commit, "digest": digest, "binary": true})
	add(store.FactArtifactDrafted, domain.Version{T: domain.Code, V: "1.0.1", Files: map[string]string{"go.mod": "never export this draft"}})

	var correctUnit atomic.Bool
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			t.Errorf("unexpected public probe path: %s", r.URL.Path)
		}
		unit := "other-unit"
		if correctUnit.Load() {
			unit = unitID
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "unit": unit, "commit": commit})
	}))
	t.Cleanup(target.Close)

	client := &testGitLabSIT{sha: strings.Repeat("a", 40), origin: target.URL, runStatus: "success"}
	settings := &gitLabSITTarget{unit: unitID, projectID: 3, publicURL: target.URL, origin: &url.URL{Scheme: "https", Host: "gitlab.example.test"}, client: client}
	newServer := func() *Server {
		b := NewServer(h.st, dapr.New(h.ds.URL), NewSessions([]byte("test-key")), "dapr")
		b.gitLabSIT = settings
		return b
	}
	server := newServer()
	api := httptest.NewServer(server.Handler())
	t.Cleanup(api.Close)
	releasePath := "/api/projects/" + proj + "/orch/release"
	input := map[string]any{"env": "SIT", "units": []string{unitID}}
	if resp, body := h.doOn(t, api, http.MethodPost, releasePath, input, RoleBA); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("BA 发布返回 %d %v", resp.StatusCode, body)
	}
	if resp, body := h.doOn(t, api, http.MethodPost, releasePath, input, RoleSA); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("未打 tag 的发布返回 %d %v", resp.StatusCode, body)
	}
	add(store.FactTagCreated, map[string]any{"commit": commit, "tag": "v1.0.0"})
	if resp, body := h.doOn(t, api, http.MethodPost, releasePath, input, RoleSA); resp.StatusCode != http.StatusAccepted || body["status"] != "pending" {
		t.Fatalf("SA 发布返回 %d %v", resp.StatusCode, body)
	}
	if resp, body := h.doOn(t, api, http.MethodPost, releasePath, input, RoleSA); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("同一目标重复发布返回 %d %v", resp.StatusCode, body)
	}
	if err := server.syncGitLabSIT(t.Context()); err != nil {
		t.Fatal(err)
	}
	if client.exported["go.mod"] != "module test" {
		t.Fatalf("导出的源码不属于已锁定提交：%v", client.exported)
	}
	server = newServer()
	if err := server.syncGitLabSIT(t.Context()); err != nil {
		t.Fatal(err)
	}
	if client.started["I3_RELEASE_SHA"] != client.sha || client.started["I3_COMMIT"] != commit {
		t.Fatalf("重启后启动了错误版本：%v", client.started)
	}
	if err := server.syncGitLabSIT(t.Context()); err != nil {
		t.Fatal(err)
	}
	awaiting, err := server.loadReleases(t.Context())
	if err != nil || len(awaiting.Batches) != 1 || !awaiting.Batches[0].Remote.VerificationPending || awaiting.Batches[0].Status != "pending" {
		t.Fatalf("未通过公网探活的批次应等待核对：%+v，%v", awaiting, err)
	}
	correctUnit.Store(true)
	if err := server.syncGitLabSIT(t.Context()); err != nil {
		t.Fatal(err)
	}
	view, err := server.loadReleases(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Batches) != 1 || view.Batches[0].Status != "active" ||
		view.Batches[0].Remote.PipelineID != 8 || view.Batches[0].Units[0].URL != target.URL {
		t.Fatalf("未投影线上证据：%+v", view.Batches)
	}

	// 真实 CI 失败只改变自己的批次，之前已通过公网核对的批次继续生效。
	batch := view.Batches[0]
	batch.ID, batch.Status = "failing-batch", "pending"
	remote := *batch.Remote
	remote.Ref, remote.PipelineID, remote.ImageDigest = "i3-sit-other", 9, ""
	batch.Remote = &remote
	if _, err := server.sharedLog().Append(t.Context(), releasesLog, store.FactReleaseBatch, "SA", batch); err != nil {
		t.Fatal(err)
	}
	client.runStatus = "failed"
	if err := server.syncGitLabSIT(t.Context()); err != nil {
		t.Fatal(err)
	}
	view, err = server.loadReleases(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Batches) != 2 || view.Batches[0].Status != "failed" ||
		view.Batches[0].Reason == "" || view.Batches[1].Status != "active" {
		t.Fatalf("失败的 GitLab 流水线破坏了原发布：%+v", view.Batches)
	}
}
