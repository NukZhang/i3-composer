package scm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

const fixtureTaskRef = "refs/heads/i3/task/1"

func TestGiteeGitCommitReadBackAndRetry(t *testing.T) {
	f := newGiteeGitFixture(t)
	var attempted string
	f.req.ClaimPush = func(_ context.Context, candidate string) error {
		attempted = candidate
		return nil
	}
	f.loseAck.Store(true)
	f.failRead.Store(true)
	if sha, err := f.commit(); sha != "" || !errors.Is(err, ErrGiteeCommitUnknown) {
		t.Fatalf("远端已写入，回读失败 = %q, %v", sha, err)
	}
	head := f.repoGit("rev-parse", fixtureTaskRef)
	if got := f.repoGit("rev-parse", head+"^"); got != f.req.BaseSHA {
		t.Fatalf("远端父提交 = %q", got)
	}
	if got := f.repoGit("show", head+":new.txt"); got != "新增内容" {
		t.Fatalf("远端文件 = %q", got)
	}
	if got := f.repoGit("ls-tree", head, "script.sh"); !strings.HasPrefix(got, "100755 blob ") {
		t.Fatalf("既有执行位未保留 = %s", got)
	}
	f.failRead.Store(false)
	firstPushes := f.pushes.Load()
	f.req.AttemptSHA = attempted
	if sha, err := f.commit(); sha != head || err != nil {
		t.Fatalf("重试回读 SHA = %q, %v", sha, err)
	}
	if firstPushes == 0 || f.pushes.Load() != firstPushes || f.repoGit("rev-parse", "refs/heads/master") != f.req.BaseSHA {
		t.Fatalf("重试产生重复写入或默认分支发生变化，Git 写入请求 %d -> %d", firstPushes, f.pushes.Load())
	}

	// 将同一任务分支作为已记录基线，下一次请求才能复用该分支。
	initial := f.req.BaseSHA
	f.req.ForkFrom, f.req.BaseSHA, f.req.Message = f.req.Branch, head, "后续更新"
	f.req.AttemptSHA = ""
	if sha, err := f.commit(); err != nil || sha == head || f.repoGit("rev-parse", sha+"^") != head {
		t.Fatalf("复用任务分支 = %q, %v", sha, err)
	}
	if f.pushes.Load() != firstPushes+1 || f.repoGit("rev-parse", "refs/heads/master") != initial {
		t.Fatal("复用应只推进任务分支一次")
	}
	verified := f.repoGit("rev-parse", fixtureTaskRef)
	f.req.VerifiedSHA = verified
	f.repoGit("update-ref", "-d", fixtureTaskRef, verified)
	if sha, err := f.commit(); sha != "" || !errors.Is(err, ErrGiteeCommitConflict) || f.pushes.Load() != firstPushes+1 {
		t.Fatalf("已成功的重试不应恢复被删除的分支 = %q, %v", sha, err)
	}
}

func TestGiteeGitCommitRejectsConcurrentRefUpdate(t *testing.T) {
	f := newGiteeGitFixture(t)
	f.repoGit("update-ref", fixtureTaskRef, f.req.BaseSHA)
	f.req.ForkFrom = f.req.Branch
	f.advance.Store(true)
	if sha, err := f.commit(); sha != "" || !errors.Is(err, ErrGiteeCommitConflict) {
		t.Fatalf("原子条件更新没有拒绝冲突 = %q, %v", sha, err)
	}
	head := f.repoGit("rev-parse", fixtureTaskRef)
	if f.pushes.Load() != 1 || f.repoGit("show", head+":other.txt") != "其他作者" ||
		f.repoGit("rev-parse", "refs/heads/master") != f.req.BaseSHA {
		t.Fatal("并发提交或默认分支发生变化")
	}
}

func TestGiteeGitNewOperationDoesNotClaimSameCandidate(t *testing.T) {
	f := newGiteeGitFixture(t)
	var first string
	f.req.ClaimPush = func(_ context.Context, candidate string) error {
		first = candidate
		return nil
	}
	if sha, err := f.commit(); err != nil || sha != first {
		t.Fatalf("首次操作 = %q, %v", sha, err)
	}
	f.req.ClaimPush = func(context.Context, string) error {
		t.Error("新操作没有资格推进已经超过基线的引用")
		return nil
	}
	if sha, err := f.commit(); sha != "" || !errors.Is(err, ErrGiteeCommitConflict) || f.pushes.Load() != 1 {
		t.Fatalf("新操作不能把他人的同一个候选当作成功 = %q, %v", sha, err)
	}
}

func TestGiteeGitCommitRejectsPermissionAndDefaultBranch(t *testing.T) {
	f := newGiteeGitFixture(t)
	f.deny.Store(true)
	if sha, err := f.commit(); sha != "" || !errors.Is(err, ErrGiteeCommitPermission) {
		t.Fatalf("拒绝权限应有明确结果 = %q, %v", sha, err)
	}
	f.deny.Store(false)
	f.repoGit("update-ref", fixtureTaskRef, f.req.BaseSHA)
	f.repoGit("symbolic-ref", "HEAD", fixtureTaskRef)
	if sha, err := f.commit(); sha != "" || !errors.Is(err, ErrGiteeCommitPermission) {
		t.Fatalf("Git 默认分支不符 = %q, %v", sha, err)
	}
	if f.pushes.Load() != 0 || f.repoGit("rev-parse", fixtureTaskRef) != f.req.BaseSHA {
		t.Fatal("拒绝后仍尝试写入")
	}
}

func TestGiteeGitCommitPreservesPathsOutsideRequest(t *testing.T) {
	f := newGiteeGitFixture(t)
	f.req.Files = map[string]string{"script.sh/nested.txt": "不应覆盖父路径"}
	if sha, err := f.commit(); sha != "" || err == nil || !strings.Contains(err.Error(), "路径") || f.pushes.Load() != 0 {
		t.Fatalf("父路径覆盖 = %q, %v", sha, err)
	}
}

func TestGiteeGitSentRetryDoesNotRestoreChangedRef(t *testing.T) {
	for _, tc := range []string{"deleted", "reset"} {
		t.Run(tc, func(t *testing.T) {
			f := newGiteeGitFixture(t)
			if tc == "reset" {
				f.req.ForkFrom = f.req.Branch
				f.repoGit("update-ref", fixtureTaskRef, f.req.BaseSHA)
			}
			var attempted string
			f.req.ClaimPush = func(_ context.Context, candidate string) error {
				attempted = candidate
				return nil
			}
			f.failRead.Store(true)
			if sha, err := f.commit(); sha != "" || !errors.Is(err, ErrGiteeCommitUnknown) || attempted == "" {
				t.Fatalf("写入后丢失回读 = %q, %v", sha, err)
			}
			if f.repoGit("rev-parse", fixtureTaskRef) != attempted {
				t.Fatal("远端未收到之前的写入")
			}
			if tc == "deleted" {
				f.repoGit("update-ref", "-d", fixtureTaskRef, attempted)
			} else {
				f.repoGit("update-ref", fixtureTaskRef, f.req.BaseSHA, attempted)
			}
			f.failRead.Store(false)
			f.req.AttemptSHA = attempted
			sent := f.pushes.Load()
			if sha, err := f.commit(); sha != "" || !errors.Is(err, ErrGiteeCommitUnknown) || f.pushes.Load() != sent {
				t.Fatalf("变更后的重试必须保持只读 = %q, %v", sha, err)
			}
		})
	}
}

type giteeGitFixture struct {
	t        *testing.T
	req      CommitRequest
	client   *http.Client
	open     giteeGitOpener
	repoDir  string
	otherSHA string
	pushes   atomic.Int32
	advance  atomic.Bool
	deny     atomic.Bool
	loseAck  atomic.Bool
	failRead atomic.Bool
}

func (f *giteeGitFixture) commit() (string, error) {
	return commitGiteeWithGit(f.t.Context(), f.client, f.req, f.open)
}

func (f *giteeGitFixture) repoGit(args ...string) string {
	f.t.Helper()
	return f.git(f.repoDir, args...)
}

func (f *giteeGitFixture) git(dir string, args ...string) string {
	f.t.Helper()
	cmd := exec.CommandContext(f.t.Context(), "git", args...)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_AUTHOR_NAME=Fixture", "GIT_AUTHOR_EMAIL=fixture@example.invalid",
		"GIT_COMMITTER_NAME=Fixture", "GIT_COMMITTER_EMAIL=fixture@example.invalid"}
	raw, err := cmd.CombinedOutput()
	if err != nil {
		f.t.Fatalf("夹具 git %v: %v: %s", args, err, raw)
	}
	return strings.TrimSpace(string(raw))
}

func newGiteeGitFixture(t *testing.T) *giteeGitFixture {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("本地 Git HTTPS 夹具需要 git")
	}
	root := t.TempDir()
	f := &giteeGitFixture{t: t, repoDir: filepath.Join(root, "fixture.git")}
	f.git(root, "init", "--bare", "--initial-branch=master", f.repoDir)
	work := filepath.Join(root, "seed")
	f.git(root, "init", "--initial-branch=master", work)
	if err := os.WriteFile(filepath.Join(work, "script.sh"), []byte("fixture\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	f.git(work, "add", "script.sh")
	f.git(work, "commit", "-m", "基线")
	base := f.git(work, "rev-parse", "HEAD")
	f.git(work, "push", f.repoDir, "HEAD:refs/heads/master")
	if err := os.WriteFile(filepath.Join(work, "other.txt"), []byte("其他作者\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.git(work, "add", "other.txt")
	f.git(work, "commit", "-m", "同时更新其他文件")
	f.otherSHA = f.git(work, "rev-parse", "HEAD")
	f.git(work, "push", f.repoDir, "HEAD:refs/heads/other")
	const token = "synthetic-gitee-basic"
	f.req = CommitRequest{Ref: Ref{Provider: "gitee", Repo: "team/repo", Token: token}, Branch: "i3/task/1",
		Files: map[string]string{"new.txt": "新增内容\n", "script.sh": "更新内容\n"}, Message: "新提交",
		ForkFrom: "master", GiteeRepoID: 73, BaseSHA: base, CommitDate: "2026-12-10T01:00:00Z"}
	f.client = &http.Client{Transport: giteeRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "gitee.com" || r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer "+token {
			t.Error("Gitee API 身份、方法或凭据不符")
		}
		status, body := 200, ""
		switch r.URL.Path {
		case "/api/v5/user":
			body = `{"login":"fixture","id":7}`
		case "/api/v5/repos/team/repo":
			body = `{"id":73,"full_name":"team/repo","public":true,"default_branch":"master"}`
		default:
			if !strings.HasPrefix(r.URL.Path, "/api/v5/repos/team/repo/commits/") || f.failRead.Load() {
				status = 503
				break
			}
			sha := strings.TrimPrefix(r.URL.Path, "/api/v5/repos/team/repo/commits/")
			parent := f.repoGit("rev-parse", sha+"^")
			payload, _ := json.Marshal(map[string]any{"sha": sha, "parents": []map[string]string{{"sha": parent}}})
			body = string(payload)
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		login, secret, ok := r.BasicAuth()
		if !ok || login != "fixture" || secret != token {
			http.Error(w, "fixture authentication failed", 401)
			return
		}
		receiving := r.URL.Query().Get("service") == "git-receive-pack" || strings.HasSuffix(r.URL.Path, "/git-receive-pack")
		if receiving && f.deny.Load() {
			http.Error(w, "fixture write denied", 403)
			return
		}
		request, err := io.ReadAll(r.Body)
		if err != nil {
			w.WriteHeader(400)
			return
		}
		// Git 探测用空 pkt-line POST。只有传了引用命令的 POST 能更新分支。
		writing := receiving && r.Method == http.MethodPost && len(request) > 4
		if writing {
			f.pushes.Add(1)
			if f.advance.Swap(false) {
				f.repoGit("update-ref", fixtureTaskRef, f.otherSHA, f.req.BaseSHA)
			}
		}
		cmd := exec.CommandContext(r.Context(), "git", "http-backend")
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_PROJECT_ROOT=" + root, "GIT_HTTP_EXPORT_ALL=1",
			"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull,
			"REQUEST_METHOD=" + r.Method, "PATH_INFO=" + r.URL.Path, "QUERY_STRING=" + r.URL.RawQuery,
			"CONTENT_TYPE=" + r.Header.Get("Content-Type"), "REMOTE_USER=fixture", "REMOTE_ADDR=127.0.0.1"}
		cmd.Stdin = bytes.NewReader(request)
		raw, err := cmd.Output()
		if err != nil {
			t.Errorf("git http-backend: %v", err)
			w.WriteHeader(500)
			return
		}
		if writing && f.loseAck.Swap(false) {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
			} else {
				_ = conn.Close()
			}
			return
		}
		read := bufio.NewReader(bytes.NewReader(raw))
		headers, err := textproto.NewReader(read).ReadMIMEHeader()
		if err != nil {
			t.Errorf("git http-backend response: %v", err)
			w.WriteHeader(500)
			return
		}
		for name, values := range headers {
			w.Header()[name] = values
		}
		_, _ = io.Copy(w, read)
	}))
	t.Cleanup(srv.Close)
	cert := filepath.Join(root, "ca.pem")
	if err := os.WriteFile(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	f.open = func(ctx context.Context, fixed, login, secret string) (giteeGit, func(), error) {
		if fixed != "https://gitee.com/team/repo.git" {
			t.Errorf("Git HTTPS 目标不匹配: %s", fixed)
		}
		remote := srv.URL + "/fixture.git"
		return initGiteeGit(ctx, remote, []string{
			"GIT_CONFIG_COUNT=2", "GIT_CONFIG_KEY_0=http." + remote + ".extraHeader",
			"GIT_CONFIG_VALUE_0=Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte(login+":"+secret)),
			"GIT_CONFIG_KEY_1=http." + remote + ".sslCAInfo", "GIT_CONFIG_VALUE_1=" + cert,
		})
	}
	return f
}
