package gitwt

import (
	"bytes"
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// runTestGit 在测试辅助函数中执行原生 git 命令（用于搭建真实 bare 远端和验证结果）。
func runTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + t.TempDir(),
		"LC_ALL=C",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_TERMINAL_PROMPT=0",
		"GIT_AUTHOR_NAME=Test Seed",
		"GIT_AUTHOR_EMAIL=seed@example.com",
		"GIT_COMMITTER_NAME=Test Seed",
		"GIT_COMMITTER_EMAIL=seed@example.com",
	}
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("git %v (dir=%s) failed: %v\n%s", args, dir, err, out.String())
	}
	return strings.TrimSpace(out.String())
}

// initRemoteBareRepo 创建一个真实本地 bare 远端仓库，并在 main 分支写入初始文件。
func initRemoteBareRepo(t *testing.T, initialFiles map[string]string) string {
	t.Helper()
	root := t.TempDir()
	remoteBare := filepath.Join(root, "remote.git")
	if err := os.MkdirAll(remoteBare, 0o755); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, remoteBare, "init", "--bare", "--initial-branch=main")

	if len(initialFiles) == 0 {
		return remoteBare
	}

	seedDir := filepath.Join(root, "seed")
	runTestGit(t, root, "clone", remoteBare, seedDir)
	runTestGit(t, seedDir, "checkout", "-B", "main")
	for rel, content := range initialFiles {
		full := filepath.Join(seedDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	runTestGit(t, seedDir, "add", "-A")
	runTestGit(t, seedDir, "commit", "-m", "init main")
	runTestGit(t, seedDir, "push", "-u", "origin", "main")
	return remoteBare
}

// mergeBranchIntoRemoteMain 模拟 PR 合并：将远端特性分支合入 remoteBare 的 main 分支。
func mergeBranchIntoRemoteMain(t *testing.T, remoteBare, branch string) string {
	t.Helper()
	tmp := t.TempDir()
	runTestGit(t, tmp, "clone", "--branch", "main", remoteBare, tmp)
	runTestGit(t, tmp, "fetch", "origin", branch)
	runTestGit(t, tmp, "merge", "--no-ff", "FETCH_HEAD", "-m", "merge "+branch)
	runTestGit(t, tmp, "push", "origin", "main")
	return runTestGit(t, tmp, "rev-parse", "HEAD")
}

func TestConcurrentStoriesRebaseNoConflictAndPush(t *testing.T) {
	ctx := context.Background()
	remoteBare := initRemoteBareRepo(t, map[string]string{
		"README.md": "# demo unit\n",
		"main.go":   "package main\n\nfunc main() {}\n",
	})

	mgr := NewManager(t.TempDir())
	cfg := RepoConfig{
		UnitID:      "unit-order",
		RemoteURL:   remoteBare,
		BaseBranch:  "main",
		AuthorName:  "i3 Bot",
		AuthorEmail: "bot@i3.local",
	}

	type storyOutcome struct {
		info   WorktreeInfo
		commit CommitResult
		err    error
	}

	// 并发准备 2 个 Story 的隔离 worktree，同时在不同目录修改各自文件并提交。
	stories := []struct {
		id      string
		newFile string
		content string
	}{
		{id: "US-1", newFile: "feature_a.go", content: "package main\n\nfunc FeatureA() string { return \"A\" }\n"},
		{id: "US-2", newFile: "feature_b.go", content: "package main\n\nfunc FeatureB() string { return \"B\" }\n"},
	}

	outcomes := make([]storyOutcome, len(stories))
	var wg sync.WaitGroup
	for i, st := range stories {
		wg.Add(1)
		go func(idx int, storyID, filename, content string) {
			defer wg.Done()
			info, err := mgr.PrepareStoryWorktree(ctx, cfg, storyID)
			if err != nil {
				outcomes[idx] = storyOutcome{err: err}
				return
			}
			snap, err := mgr.ReadWorktreeFiles(info.WorktreePath)
			if err != nil {
				outcomes[idx] = storyOutcome{info: info, err: err}
				return
			}
			snap[filename] = content
			if err := mgr.SyncFilesToWorktree(info.WorktreePath, snap); err != nil {
				outcomes[idx] = storyOutcome{info: info, err: err}
				return
			}
			res, err := mgr.CommitStoryWorktree(ctx, cfg, info.WorktreePath, "feat("+storyID+"): add "+filename)
			outcomes[idx] = storyOutcome{info: info, commit: res, err: err}
		}(i, st.id, st.newFile, st.content)
	}
	wg.Wait()

	for i, o := range outcomes {
		if o.err != nil {
			t.Fatalf("story %s failed: %v", stories[i].id, o.err)
		}
		if !o.commit.Changed || o.commit.SHA == "" {
			t.Fatalf("story %s expected Changed=true and non-empty SHA, got %+v", stories[i].id, o.commit)
		}
		if o.info.Branch != StoryBranch(stories[i].id) {
			t.Fatalf("unexpected branch %q", o.info.Branch)
		}
	}

	// 验证活跃 worktree 清单包含两个 Story。
	active, err := mgr.ListActiveWorktrees(ctx, cfg.UnitID)
	if err != nil {
		t.Fatalf("ListActiveWorktrees failed: %v", err)
	}
	if len(active) != 2 || active[0].StoryID != "US-1" || active[1].StoryID != "US-2" {
		t.Fatalf("unexpected active worktrees: %+v", active)
	}

	// Story A 先推送并合入远端 main。
	storyA := outcomes[0]
	storyB := outcomes[1]
	if err := mgr.PushStoryBranch(ctx, cfg, storyA.info.WorktreePath, storyA.info.Branch, false); err != nil {
		t.Fatalf("push story A failed: %v", err)
	}
	newMainSHA := mergeBranchIntoRemoteMain(t, remoteBare, storyA.info.Branch)

	// Story B 先推送一版旧分支，再 Rebase 到最新 main，随后 --force-with-lease 推送。
	if err := mgr.PushStoryBranch(ctx, cfg, storyB.info.WorktreePath, storyB.info.Branch, false); err != nil {
		t.Fatalf("initial push story B failed: %v", err)
	}

	rebaseRes, err := mgr.RebaseOntoBase(ctx, cfg, storyB.info.WorktreePath)
	if err != nil {
		t.Fatalf("RebaseOntoBase failed: %v", err)
	}
	if !rebaseRes.Rebased || rebaseRes.HasConflicts {
		t.Fatalf("expected clean rebase, got %+v", rebaseRes)
	}
	if rebaseRes.BaseSHA != newMainSHA {
		t.Fatalf("expected BaseSHA=%s, got %s", newMainSHA, rebaseRes.BaseSHA)
	}
	if rebaseRes.HeadSHA == "" || rebaseRes.HeadSHA == storyB.commit.SHA {
		t.Fatalf("expected rebased HeadSHA to differ from old commit %s, got %s", storyB.commit.SHA, rebaseRes.HeadSHA)
	}

	// 验证 Rebase 后 Story B 工作树同时拥有 feature_a.go 与 feature_b.go。
	afterFiles, err := mgr.ReadWorktreeFiles(storyB.info.WorktreePath)
	if err != nil {
		t.Fatalf("ReadWorktreeFiles after rebase failed: %v", err)
	}
	if _, ok := afterFiles["feature_a.go"]; !ok {
		t.Fatalf("missing feature_a.go after rebase: %v", afterFiles)
	}
	if _, ok := afterFiles["feature_b.go"]; !ok {
		t.Fatalf("missing feature_b.go after rebase: %v", afterFiles)
	}

	// 使用 --force-with-lease 推送重演后的 Story B 分支并校验远端指向新 SHA。
	if err := mgr.PushStoryBranch(ctx, cfg, storyB.info.WorktreePath, storyB.info.Branch, true); err != nil {
		t.Fatalf("force-with-lease push story B failed: %v", err)
	}
	remoteBranchSHA := runTestGit(t, remoteBare, "rev-parse", "refs/heads/"+storyB.info.Branch)
	if remoteBranchSHA != rebaseRes.HeadSHA {
		t.Fatalf("remote branch SHA=%s, want %s", remoteBranchSHA, rebaseRes.HeadSHA)
	}
}

func TestRebaseConflictContinueAndAbort(t *testing.T) {
	ctx := context.Background()
	remoteBare := initRemoteBareRepo(t, map[string]string{
		"shared.go": "package main\n\nconst Version = \"v0\"\n",
	})

	mgr := NewManager(t.TempDir())
	cfg := RepoConfig{
		UnitID:     "unit-conflict",
		RemoteURL:  remoteBare,
		BaseBranch: "main",
	}

	wtA, err := mgr.PrepareStoryWorktree(ctx, cfg, "US-10")
	if err != nil {
		t.Fatal(err)
	}
	wtB, err := mgr.PrepareStoryWorktree(ctx, cfg, "US-11")
	if err != nil {
		t.Fatal(err)
	}

	// Story A 与 Story B 修改同一文件同一行。
	if err := mgr.SyncFilesToWorktree(wtA.WorktreePath, map[string]string{
		"shared.go": "package main\n\nconst Version = \"v1-from-A\"\n",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.CommitStoryWorktree(ctx, cfg, wtA.WorktreePath, "story A change"); err != nil {
		t.Fatal(err)
	}
	if err := mgr.PushStoryBranch(ctx, cfg, wtA.WorktreePath, wtA.Branch, false); err != nil {
		t.Fatal(err)
	}
	mergeBranchIntoRemoteMain(t, remoteBare, wtA.Branch)

	if err := mgr.SyncFilesToWorktree(wtB.WorktreePath, map[string]string{
		"shared.go": "package main\n\nconst Version = \"v1-from-B\"\n",
	}); err != nil {
		t.Fatal(err)
	}
	commitB, err := mgr.CommitStoryWorktree(ctx, cfg, wtB.WorktreePath, "story B change")
	if err != nil {
		t.Fatal(err)
	}

	// 第一次 Rebase：应精确检出 shared.go 冲突及完整冲突标记内容。
	res, err := mgr.RebaseOntoBase(ctx, cfg, wtB.WorktreePath)
	if err != nil {
		t.Fatalf("RebaseOntoBase returned unexpected error: %v", err)
	}
	if res.Rebased || !res.HasConflicts {
		t.Fatalf("expected HasConflicts=true, Rebased=false, got %+v", res)
	}
	if len(res.Conflicts) != 1 || res.Conflicts[0].Path != "shared.go" {
		t.Fatalf("unexpected conflicts list: %+v", res.Conflicts)
	}
	conflictContent := res.Conflicts[0].Content
	for _, marker := range []string{"<<<<<<<", "=======", ">>>>>>>", "v1-from-A", "v1-from-B"} {
		if !strings.Contains(conflictContent, marker) {
			t.Fatalf("conflict content missing %q:\n%s", marker, conflictContent)
		}
	}

	// 测试 AbortRebase：工作树干净回滚至 rebase 前状态，且重复 Abort 幂等。
	if err := mgr.AbortRebase(ctx, wtB.WorktreePath); err != nil {
		t.Fatalf("AbortRebase failed: %v", err)
	}
	if err := mgr.AbortRebase(ctx, wtB.WorktreePath); err != nil {
		t.Fatalf("second AbortRebase should be idempotent, got: %v", err)
	}
	abortedHead := runTestGit(t, wtB.WorktreePath, "rev-parse", "HEAD")
	if abortedHead != commitB.SHA {
		t.Fatalf("after AbortRebase HEAD=%s, want %s", abortedHead, commitB.SHA)
	}
	if status := runTestGit(t, wtB.WorktreePath, "status", "--porcelain"); status != "" {
		t.Fatalf("worktree should be clean after AbortRebase, got:\n%s", status)
	}

	// 再次触发 Rebase 冲突，然后修复冲突文件并执行 ContinueRebase。
	res2, err := mgr.RebaseOntoBase(ctx, cfg, wtB.WorktreePath)
	if err != nil || !res2.HasConflicts {
		t.Fatalf("expected conflict on second rebase, got res=%+v err=%v", res2, err)
	}
	resolved := "package main\n\nconst Version = \"v1-from-A+B\"\n"
	if err := os.WriteFile(filepath.Join(wtB.WorktreePath, "shared.go"), []byte(resolved), 0o644); err != nil {
		t.Fatal(err)
	}

	contRes, err := mgr.ContinueRebase(ctx, cfg, wtB.WorktreePath)
	if err != nil {
		t.Fatalf("ContinueRebase failed: %v", err)
	}
	if !contRes.Rebased || contRes.HasConflicts || contRes.HeadSHA == "" {
		t.Fatalf("expected ContinueRebase success, got %+v", contRes)
	}
	files, err := mgr.ReadWorktreeFiles(wtB.WorktreePath)
	if err != nil {
		t.Fatal(err)
	}
	if files["shared.go"] != resolved {
		t.Fatalf("unexpected resolved content: %q", files["shared.go"])
	}
	if err := mgr.PushStoryBranch(ctx, cfg, wtB.WorktreePath, wtB.Branch, true); err != nil {
		t.Fatalf("push after ContinueRebase failed: %v", err)
	}
}

func TestCleanupStoryWorktreeIdempotentAndNoResidue(t *testing.T) {
	ctx := context.Background()
	remoteBare := initRemoteBareRepo(t, map[string]string{
		"a.txt": "hello\n",
	})

	baseDir := t.TempDir()
	mgr := NewManager(baseDir)
	cfg := RepoConfig{
		UnitID:     "unit-clean",
		RemoteURL:  remoteBare,
		BaseBranch: "main",
	}

	wt1, err := mgr.PrepareStoryWorktree(ctx, cfg, "US-101")
	if err != nil {
		t.Fatal(err)
	}
	wt2, err := mgr.PrepareStoryWorktree(ctx, cfg, "US-102")
	if err != nil {
		t.Fatal(err)
	}

	// 在 US-101 制造未跟踪与脏文件，验证 --force 彻底移除。
	if err := os.WriteFile(filepath.Join(wt1.WorktreePath, "dirty.txt"), []byte("untracked"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := mgr.CleanupStoryWorktree(ctx, cfg, "US-101"); err != nil {
		t.Fatalf("first cleanup failed: %v", err)
	}
	// 重复清理必须幂等。
	if err := mgr.CleanupStoryWorktree(ctx, cfg, "US-101"); err != nil {
		t.Fatalf("repeat cleanup should be idempotent, got: %v", err)
	}
	// 清理从未创建过的 Story 也必须幂等。
	if err := mgr.CleanupStoryWorktree(ctx, cfg, "US-999"); err != nil {
		t.Fatalf("cleanup non-existent story should be idempotent, got: %v", err)
	}

	if _, err := os.Stat(wt1.WorktreePath); !os.IsNotExist(err) {
		t.Fatalf("expected worktree dir %s to be deleted", wt1.WorktreePath)
	}

	active, err := mgr.ListActiveWorktrees(ctx, cfg.UnitID)
	if err != nil {
		t.Fatal(err)
	}
	if len(active) != 1 || active[0].StoryID != "US-102" {
		t.Fatalf("expected only US-102 active, got %+v", active)
	}

	// 清理剩余 Story 后，git worktree list 与本地特性分支均无残留。
	if err := mgr.CleanupStoryWorktree(ctx, cfg, "US-102"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(wt2.WorktreePath); !os.IsNotExist(err) {
		t.Fatalf("expected worktree dir %s to be deleted", wt2.WorktreePath)
	}
	active, err = mgr.ListActiveWorktrees(ctx, cfg.UnitID)
	if err != nil {
		t.Fatal(err)
	}
	if len(active) != 0 {
		t.Fatalf("expected 0 active worktrees, got %+v", active)
	}

	barePath := filepath.Join(baseDir, "git-repos", cfg.UnitID+".git")
	wtList := runTestGit(t, barePath, "worktree", "list", "--porcelain")
	if strings.Contains(wtList, "US-101") || strings.Contains(wtList, "US-102") {
		t.Fatalf("git worktree list still contains residue:\n%s", wtList)
	}
	branches := runTestGit(t, barePath, "branch", "--list", "i3/story/*")
	if branches != "" {
		t.Fatalf("expected all local story branches deleted, got:\n%s", branches)
	}
}

func TestSyncReadAndNoOpCommit(t *testing.T) {
	ctx := context.Background()
	remoteBare := initRemoteBareRepo(t, map[string]string{
		"keep.txt":     "v1\n",
		"old/drop.txt": "to-be-deleted\n",
	})

	mgr := NewManager(t.TempDir())
	cfg := RepoConfig{
		UnitID:     "unit-sync",
		RemoteURL:  remoteBare,
		BaseBranch: "main",
	}

	wt, err := mgr.PrepareStoryWorktree(ctx, cfg, "US-20")
	if err != nil {
		t.Fatal(err)
	}

	// 无修改提交应返回 Changed=false 且不报错。
	noOp, err := mgr.CommitStoryWorktree(ctx, cfg, wt.WorktreePath, "should not commit")
	if err != nil {
		t.Fatalf("clean commit returned error: %v", err)
	}
	if noOp.Changed || noOp.SHA != wt.BaseSHA {
		t.Fatalf("expected Changed=false and SHA=%s, got %+v", wt.BaseSHA, noOp)
	}

	// 同步新快照：修改 keep.txt、删除 old/drop.txt、新增中文内容文件。
	if err := mgr.SyncFilesToWorktree(wt.WorktreePath, map[string]string{
		"keep.txt":     "v2\n",
		"pkg/hello.go": "package pkg\n\n// 中文注释保留\nconst Msg = \"你好\"\n",
	}); err != nil {
		t.Fatalf("SyncFilesToWorktree failed: %v", err)
	}

	// 确认 .git 工作树指针未被删除，old/ 空目录已清理。
	if _, err := os.Stat(filepath.Join(wt.WorktreePath, ".git")); err != nil {
		t.Fatalf(".git metadata must be preserved: %v", err)
	}
	if _, err := os.Stat(filepath.Join(wt.WorktreePath, "old")); !os.IsNotExist(err) {
		t.Fatalf("expected empty deleted dir old/ to be removed")
	}

	// 写入二进制文件、超大垃圾文件及 node_modules，验证 ReadWorktreeFiles 自动过滤。
	if err := os.WriteFile(filepath.Join(wt.WorktreePath, "app.bin"), []byte{0x7f, 'E', 'L', 'F', 0x00, 0x01}, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt.WorktreePath, "huge.txt"), bytes.Repeat([]byte("a"), maxReadableFileSize+10), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(wt.WorktreePath, "node_modules", "dep"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt.WorktreePath, "node_modules", "dep", "index.js"), []byte("module.exports={}"), 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := mgr.ReadWorktreeFiles(wt.WorktreePath)
	if err != nil {
		t.Fatalf("ReadWorktreeFiles failed: %v", err)
	}
	if len(got) != 2 || got["keep.txt"] != "v2\n" || !strings.Contains(got["pkg/hello.go"], "你好") {
		t.Fatalf("unexpected read files: %+v", got)
	}
}

func TestTokenAuthHeaderNotPersistedAndRedactedInErrors(t *testing.T) {
	ctx := context.Background()
	const (
		secretToken = "super-secret-pat-9f8e7d6c5b4a"
		secretUser  = "ci-bot"
	)
	expectedBasic := base64.StdEncoding.EncodeToString([]byte(secretUser + ":" + secretToken))

	var (
		mu         sync.Mutex
		seenAuth   string
		seenHeader bool
	)
	// 本地模拟 Git HTTP 端点：捕获 Authorization 头并在失败响应中故意回显敏感信息。
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seenAuth = r.Header.Get("Authorization")
		if seenAuth != "" {
			seenHeader = true
		}
		mu.Unlock()
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte("denied for token=" + secretToken + " auth=Basic " + expectedBasic + " url=https://u:" + secretToken + "@git.example.com/repo.git"))
	}))
	defer srv.Close()

	baseDir := t.TempDir()
	mgr := NewManager(baseDir)

	// 场景 1：通过 RepoConfig.Token 传入凭据，验证 HTTP 头正确发送、错误输出彻底脱敏。
	cfg := RepoConfig{
		UnitID:     "unit-auth",
		RemoteURL:  srv.URL + "/org/demo.git",
		BaseBranch: "main",
		Username:   secretUser,
		Token:      secretToken,
	}
	_, err := mgr.EnsureUnitRepo(ctx, cfg)
	if err == nil {
		t.Fatal("expected EnsureUnitRepo to fail against 401 server")
	}
	mu.Lock()
	gotAuth := seenAuth
	gotSeen := seenHeader
	mu.Unlock()
	if !gotSeen || gotAuth != "Basic "+expectedBasic {
		t.Fatalf("expected Authorization header %q, got %q", "Basic "+expectedBasic, gotAuth)
	}

	errMsg := err.Error()
	for _, leaked := range []string{secretToken, expectedBasic} {
		if strings.Contains(errMsg, leaked) {
			t.Fatalf("error message leaked secret %q:\n%s", leaked, errMsg)
		}
	}

	// 场景 2：即使 RemoteURL 中带了 userinfo，落入 .git/config 的地址也不得包含任何明文凭据。
	remoteBare := initRemoteBareRepo(t, map[string]string{"a.txt": "ok\n"})
	barePath, err := mgr.EnsureUnitRepo(ctx, RepoConfig{
		UnitID:     "unit-config-clean",
		RemoteURL:  remoteBare,
		BaseBranch: "main",
		Username:   secretUser,
		Token:      secretToken,
	})
	if err != nil {
		t.Fatalf("EnsureUnitRepo local failed: %v", err)
	}
	// 再测试用带 userinfo 的 HTTP URL 更新失败，确认报错脱敏且原 barePath config 无明文。
	_, err2 := mgr.EnsureUnitRepo(ctx, RepoConfig{
		UnitID:     "unit-config-clean",
		RemoteURL:  strings.Replace(srv.URL, "http://", "http://"+secretUser+":"+secretToken+"@", 1) + "/org/demo.git",
		BaseBranch: "main",
	})
	if err2 == nil {
		t.Fatal("expected error against 401 server")
	}
	if strings.Contains(err2.Error(), secretToken) || strings.Contains(err2.Error(), expectedBasic) {
		t.Fatalf("userinfo error leaked secret:\n%s", err2.Error())
	}

	configBytes, err := os.ReadFile(filepath.Join(barePath, "config"))
	if err != nil {
		t.Fatal(err)
	}
	configText := strings.ToLower(string(configBytes))
	for _, forbidden := range []string{strings.ToLower(secretToken), strings.ToLower(expectedBasic), "extraheader", "authorization"} {
		if strings.Contains(configText, forbidden) {
			t.Fatalf(".git/config persisted sensitive string %q:\n%s", forbidden, string(configBytes))
		}
	}
}

func TestPathTraversalAndInvalidInputsRejected(t *testing.T) {
	ctx := context.Background()
	remoteBare := initRemoteBareRepo(t, map[string]string{"ok.txt": "ok\n"})
	mgr := NewManager(t.TempDir())

	// StoryBranch 规范化与防穿越测试。
	if got := StoryBranch("US-14"); got != "i3/story/US-14" {
		t.Fatalf("StoryBranch(US-14) = %q, want i3/story/US-14", got)
	}
	for _, bad := range []string{"../etc/passwd", "../../secret", "a/b/../c", "US-14.lock"} {
		got := StoryBranch(bad)
		if strings.Contains(got, "..") || strings.Contains(got, "\\") {
			t.Fatalf("StoryBranch(%q) produced unsafe branch %q", bad, got)
		}
		if got != "" && !strings.HasPrefix(got, "i3/story/") {
			t.Fatalf("StoryBranch(%q) missing prefix: %q", bad, got)
		}
	}
	if got := StoryBranch("../../.."); got != "" {
		t.Fatalf("StoryBranch(../../..) = %q, want empty", got)
	}

	// UnitID / StoryID 路径穿越或非法输入必须被拒绝。
	badIDs := []string{"", "../evil", "..", "a/b", `a\b`, ".git", "-flag", "foo.lock", "bad id"}
	for _, bad := range badIDs {
		if _, err := mgr.EnsureUnitRepo(ctx, RepoConfig{UnitID: bad, RemoteURL: remoteBare}); err == nil {
			t.Errorf("EnsureUnitRepo should reject UnitID=%q", bad)
		}
		if _, err := mgr.PrepareStoryWorktree(ctx, RepoConfig{UnitID: "u1", RemoteURL: remoteBare}, bad); err == nil {
			t.Errorf("PrepareStoryWorktree should reject storyID=%q", bad)
		}
		if err := mgr.CleanupStoryWorktree(ctx, RepoConfig{UnitID: "u1", RemoteURL: remoteBare}, bad); err == nil {
			t.Errorf("CleanupStoryWorktree should reject storyID=%q", bad)
		}
		if _, err := mgr.ListActiveWorktrees(ctx, bad); err == nil {
			t.Errorf("ListActiveWorktrees should reject unitID=%q", bad)
		}
	}

	// SyncFilesToWorktree 拒绝路径穿越、.git 篡改和文件目录冲突，且出错时不破坏原文件。
	wt, err := mgr.PrepareStoryWorktree(ctx, RepoConfig{UnitID: "u1", RemoteURL: remoteBare}, "US-1")
	if err != nil {
		t.Fatal(err)
	}
	badFileMaps := []map[string]string{
		{"../escape.txt": "boom"},
		{"sub/../../escape.txt": "boom"},
		{"/etc/passwd": "boom"},
		{`win\path.txt`: "boom"},
		{".git/config": "boom"},
		{".GIT/HEAD": "boom"},
		{"a": "file", "a/b": "nested"},
		{"": "empty"},
	}
	for _, fm := range badFileMaps {
		if err := mgr.SyncFilesToWorktree(wt.WorktreePath, fm); err == nil {
			t.Errorf("SyncFilesToWorktree should reject %v", fm)
		}
	}
	// 验证失败后原有 ok.txt 完好无损。
	files, err := mgr.ReadWorktreeFiles(wt.WorktreePath)
	if err != nil {
		t.Fatal(err)
	}
	if files["ok.txt"] != "ok\n" {
		t.Fatalf("worktree was mutated after rejected sync: %+v", files)
	}
}

func TestEmptyRemoteEnsureUnitRepo(t *testing.T) {
	ctx := context.Background()
	emptyRemote := initRemoteBareRepo(t, nil)
	mgr := NewManager(t.TempDir())
	cfg := RepoConfig{
		UnitID:     "unit-empty",
		RemoteURL:  emptyRemote,
		BaseBranch: "main",
	}

	barePath, err := mgr.EnsureUnitRepo(ctx, cfg)
	if err != nil {
		t.Fatalf("EnsureUnitRepo on empty remote should succeed, got: %v", err)
	}
	if !isBareRepo(barePath) {
		t.Fatalf("expected bare repo at %s", barePath)
	}
	if _, err := mgr.PrepareStoryWorktree(ctx, cfg, "US-1"); err == nil {
		t.Fatal("PrepareStoryWorktree should fail when remote main branch has no commits yet")
	}
}

func TestPrepareResetsExistingWorktreeAndListsMissingUnit(t *testing.T) {
	ctx := context.Background()
	remoteBare := initRemoteBareRepo(t, map[string]string{
		"app.txt": "v1\n",
	})
	mgr := NewManager(t.TempDir())
	cfg := RepoConfig{
		UnitID:     "unit-reset",
		RemoteURL:  remoteBare,
		BaseBranch: "main",
	}

	// 未初始化的单元查询活跃 worktree 返回空切片且不报错。
	emptyList, err := mgr.ListActiveWorktrees(ctx, cfg.UnitID)
	if err != nil || len(emptyList) != 0 {
		t.Fatalf("ListActiveWorktrees on uninitialized unit = (%v, %v), want empty nil err", emptyList, err)
	}

	wt1, err := mgr.PrepareStoryWorktree(ctx, cfg, "US-30")
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.SyncFilesToWorktree(wt1.WorktreePath, map[string]string{
		"app.txt": "stale-local-change\n",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.CommitStoryWorktree(ctx, cfg, wt1.WorktreePath, "stale commit"); err != nil {
		t.Fatal(err)
	}

	// 另起一个 Story 推送并合入 main，推进远端基线。
	wtMain, err := mgr.PrepareStoryWorktree(ctx, cfg, "US-31")
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.SyncFilesToWorktree(wtMain.WorktreePath, map[string]string{
		"app.txt": "v2-on-main\n",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.CommitStoryWorktree(ctx, cfg, wtMain.WorktreePath, "advance main"); err != nil {
		t.Fatal(err)
	}
	if err := mgr.PushStoryBranch(ctx, cfg, wtMain.WorktreePath, wtMain.Branch, false); err != nil {
		t.Fatal(err)
	}
	newMainSHA := mergeBranchIntoRemoteMain(t, remoteBare, wtMain.Branch)

	// 重新 Prepare US-30：应基于最新 main 重置工作树与分支。
	wtReset, err := mgr.PrepareStoryWorktree(ctx, cfg, "US-30")
	if err != nil {
		t.Fatalf("re-PrepareStoryWorktree failed: %v", err)
	}
	if wtReset.BaseSHA != newMainSHA {
		t.Fatalf("expected reset BaseSHA=%s, got %s", newMainSHA, wtReset.BaseSHA)
	}
	files, err := mgr.ReadWorktreeFiles(wtReset.WorktreePath)
	if err != nil {
		t.Fatal(err)
	}
	if files["app.txt"] != "v2-on-main\n" {
		t.Fatalf("expected reset file content v2-on-main, got %q", files["app.txt"])
	}
}

func TestSymlinkIsolationAndMultiFileConflict(t *testing.T) {
	ctx := context.Background()
	remoteBare := initRemoteBareRepo(t, map[string]string{
		"f1.txt": "line1\n",
		"f2.txt": "line2\n",
	})
	mgr := NewManager(t.TempDir())
	cfg := RepoConfig{
		UnitID:     "unit-edge",
		RemoteURL:  remoteBare,
		BaseBranch: "main",
	}

	wtA, err := mgr.PrepareStoryWorktree(ctx, cfg, "US-40")
	if err != nil {
		t.Fatal(err)
	}
	wtB, err := mgr.PrepareStoryWorktree(ctx, cfg, "US-41")
	if err != nil {
		t.Fatal(err)
	}

	// 验证符号链接隔离：指向 worktree 外部文件的符号链接既不会被回读，也不会被同步穿透覆盖。
	outsideFile := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outsideFile, []byte("untouched-outside"), 0o644); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(wtA.WorktreePath, "escape-link.txt")
	if err := os.Symlink(outsideFile, linkPath); err != nil {
		t.Fatal(err)
	}
	readBack, err := mgr.ReadWorktreeFiles(wtA.WorktreePath)
	if err != nil {
		t.Fatal(err)
	}
	if _, leaked := readBack["escape-link.txt"]; leaked {
		t.Fatalf("ReadWorktreeFiles must skip symlinks, got %+v", readBack)
	}
	if err := mgr.SyncFilesToWorktree(wtA.WorktreePath, map[string]string{
		"f1.txt":          "from-A-1\n",
		"f2.txt":          "from-A-2\n",
		"escape-link.txt": "safe-local-file\n",
	}); err != nil {
		t.Fatal(err)
	}
	outsideAfter, err := os.ReadFile(outsideFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(outsideAfter) != "untouched-outside" {
		t.Fatalf("SyncFilesToWorktree wrote through symlink to outside file: %q", string(outsideAfter))
	}

	// 验证多文件冲突同时被准确采集并按路径排序。
	if _, err := mgr.CommitStoryWorktree(ctx, cfg, wtA.WorktreePath, "A edits f1 & f2"); err != nil {
		t.Fatal(err)
	}
	if err := mgr.PushStoryBranch(ctx, cfg, wtA.WorktreePath, wtA.Branch, false); err != nil {
		t.Fatal(err)
	}
	mergeBranchIntoRemoteMain(t, remoteBare, wtA.Branch)

	if err := mgr.SyncFilesToWorktree(wtB.WorktreePath, map[string]string{
		"f1.txt": "from-B-1\n",
		"f2.txt": "from-B-2\n",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.CommitStoryWorktree(ctx, cfg, wtB.WorktreePath, "B edits f1 & f2"); err != nil {
		t.Fatal(err)
	}
	res, err := mgr.RebaseOntoBase(ctx, cfg, wtB.WorktreePath)
	if err != nil {
		t.Fatalf("RebaseOntoBase failed: %v", err)
	}
	if !res.HasConflicts || len(res.Conflicts) != 2 {
		t.Fatalf("expected 2 conflict files, got %+v", res)
	}
	if res.Conflicts[0].Path != "f1.txt" || res.Conflicts[1].Path != "f2.txt" {
		t.Fatalf("unexpected sorted conflict paths: %+v", res.Conflicts)
	}
	if err := mgr.AbortRebase(ctx, wtB.WorktreePath); err != nil {
		t.Fatal(err)
	}
}

func TestBuildGitEnvSyncsNoProxyBothCases(t *testing.T) {
	// 1. 仅设置大写 NO_PROXY 时，自动补齐小写 no_proxy，防止 libcurl 将内网 GitLab 误送入 HTTP_PROXY。
	upperOnly := map[string]string{
		"PATH":       "/usr/bin:/bin",
		"HTTP_PROXY": "http://127.0.0.1:7890",
		"NO_PROXY":   "49.233.223.86,localhost,127.0.0.1",
	}
	env1 := buildGitEnv(gitExecOptions{}, func(k string) string { return upperOnly[k] })
	envMap1 := envSliceToMap(env1)
	if envMap1["NO_PROXY"] != "49.233.223.86,localhost,127.0.0.1" {
		t.Fatalf("expected NO_PROXY preserved, got %q", envMap1["NO_PROXY"])
	}
	if envMap1["no_proxy"] != "49.233.223.86,localhost,127.0.0.1" {
		t.Fatalf("expected lowercase no_proxy synced from NO_PROXY, got %q", envMap1["no_proxy"])
	}
	if envMap1["HTTP_PROXY"] != "http://127.0.0.1:7890" {
		t.Fatalf("expected HTTP_PROXY preserved, got %q", envMap1["HTTP_PROXY"])
	}

	// 2. 仅设置小写 no_proxy 时，同样自动补齐大写 NO_PROXY。
	lowerOnly := map[string]string{
		"PATH":     "/usr/bin:/bin",
		"no_proxy": "10.0.0.1,gitlab.internal",
	}
	env2 := buildGitEnv(gitExecOptions{}, func(k string) string { return lowerOnly[k] })
	envMap2 := envSliceToMap(env2)
	if envMap2["NO_PROXY"] != "10.0.0.1,gitlab.internal" || envMap2["no_proxy"] != "10.0.0.1,gitlab.internal" {
		t.Fatalf("expected bidirectional NO_PROXY/no_proxy sync, got NO_PROXY=%q no_proxy=%q", envMap2["NO_PROXY"], envMap2["no_proxy"])
	}
}

func envSliceToMap(env []string) map[string]string {
	out := make(map[string]string, len(env))
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok {
			out[k] = v
		}
	}
	return out
}

func TestRunGitHTTPVersionAndTransientNetworkRetry(t *testing.T) {
	tmp := t.TempDir()
	counterFile := filepath.Join(tmp, "attempts")
	argsLogFile := filepath.Join(tmp, "args.log")
	fakeGit := filepath.Join(tmp, "fake-git.sh")

	// 构造可记录命令行参数并在前 2 次模拟 "Empty reply from server"、第 3 次成功的假 git 脚本。
	script := `#!/bin/sh
count=0
if [ -f "$FAKE_COUNTER_FILE" ]; then
  count=$(cat "$FAKE_COUNTER_FILE")
fi
count=$((count + 1))
echo "$count" > "$FAKE_COUNTER_FILE"
echo "$*" >> "$FAKE_ARGS_FILE"
if [ "$FAKE_MODE" = "auth_fail" ]; then
  echo "fatal: Authentication failed for 'http://49.233.223.86:8929/org/repo.git'" >&2
  exit 128
fi
if [ "$count" -lt "$FAKE_SUCCEED_ON" ]; then
  echo "fatal: unable to access 'http://49.233.223.86:8929/org/repo.git/': Empty reply from server" >&2
  exit 128
fi
echo "ok-attempt-$count"
exit 0
`
	if err := os.WriteFile(fakeGit, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	mgr := NewManager(tmp)
	mgr.GitBin = fakeGit
	mgr.retryBackoffs = []time.Duration{5 * time.Millisecond, 10 * time.Millisecond}

	remote, err := resolveRemote(RepoConfig{RemoteURL: "http://49.233.223.86:8929/i3/demo.git", Token: "tok-123"})
	if err != nil {
		t.Fatal(err)
	}

	// 1. fetch 遇到 2 次 Empty reply from server 后第 3 次重试成功，且携带 -c http.version=HTTP/1.1。
	out, err := mgr.runGit(context.Background(), gitExecOptions{
		remote:   remote,
		withAuth: true,
		extraEnv: []string{
			"FAKE_COUNTER_FILE=" + counterFile,
			"FAKE_ARGS_FILE=" + argsLogFile,
			"FAKE_SUCCEED_ON=3",
		},
	}, "fetch", "--no-tags", "origin", "main")
	if err != nil {
		t.Fatalf("expected transient Empty reply from server to succeed on 3rd attempt, got err=%v", err)
	}
	if strings.TrimSpace(out) != "ok-attempt-3" {
		t.Fatalf("unexpected output: %q", out)
	}
	loggedArgs, err := os.ReadFile(argsLogFile)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(loggedArgs)), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 attempts logged, got %d:\n%s", len(lines), string(loggedArgs))
	}
	if !strings.Contains(lines[0], "-c http.version=HTTP/1.1") {
		t.Fatalf("expected -c http.version=HTTP/1.1 for HTTP remote, got args: %s", lines[0])
	}

	// 2. 确定性认证错误不得触发重试（只执行 1 次）。
	_ = os.Remove(counterFile)
	_ = os.Remove(argsLogFile)
	_, err = mgr.runGit(context.Background(), gitExecOptions{
		remote:   remote,
		withAuth: true,
		extraEnv: []string{
			"FAKE_COUNTER_FILE=" + counterFile,
			"FAKE_ARGS_FILE=" + argsLogFile,
			"FAKE_MODE=auth_fail",
		},
	}, "push", "origin", "main")
	if err == nil {
		t.Fatal("expected auth_fail error")
	}
	loggedAuth, _ := os.ReadFile(argsLogFile)
	if authLines := strings.Split(strings.TrimSpace(string(loggedAuth)), "\n"); len(authLines) != 1 {
		t.Fatalf("non-transient auth failure should not retry, got %d attempts", len(authLines))
	}

	// 3. ctx 取消时立即停止重试退避。
	_ = os.Remove(counterFile)
	_ = os.Remove(argsLogFile)
	mgr.retryBackoffs = []time.Duration{2 * time.Second}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = mgr.runGit(ctx, gitExecOptions{
		remote:   remote,
		withAuth: true,
		extraEnv: []string{
			"FAKE_COUNTER_FILE=" + counterFile,
			"FAKE_ARGS_FILE=" + argsLogFile,
			"FAKE_SUCCEED_ON=5",
		},
	}, "ls-remote", "--heads", "origin")
	if err == nil {
		t.Fatal("expected error when ctx cancelled during retry backoff")
	}
	if elapsed := time.Since(start); elapsed > 800*time.Millisecond {
		t.Fatalf("retry backoff did not respect ctx.Done(), took %v", elapsed)
	}
}

func TestRebaseOntoBaseReportsAheadCountZeroAndNonZero(t *testing.T) {
	ctx := context.Background()
	remoteBare := initRemoteBareRepo(t, map[string]string{
		"main.go": "package main\n\nconst V = 1\n",
	})
	mgr := NewManager(t.TempDir())
	cfg := RepoConfig{
		UnitID:      "ahead-unit",
		RemoteURL:   remoteBare,
		BaseBranch:  "main",
		AuthorName:  "i3 Composer",
		AuthorEmail: "i3-composer@localhost",
	}

	// 1. 两个并行 worktree 写入完全一致的改动：US-1 先合入 main 后，US-2 rebase 后 AheadCount 必须为 0 且 HeadSHA == BaseSHA。
	wt1, err := mgr.PrepareStoryWorktree(ctx, cfg, "US-1")
	if err != nil {
		t.Fatal(err)
	}
	wt2, err := mgr.PrepareStoryWorktree(ctx, cfg, "US-2")
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.SyncFilesToWorktree(wt1.WorktreePath, map[string]string{
		"main.go":  "package main\n\nconst V = 2\n",
		"extra.go": "package main\n",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.CommitStoryWorktree(ctx, cfg, wt1.WorktreePath, "US-1 change"); err != nil {
		t.Fatal(err)
	}
	res1, err := mgr.RebaseOntoBase(ctx, cfg, wt1.WorktreePath)
	if err != nil {
		t.Fatal(err)
	}
	if !res1.Rebased || res1.HasConflicts || res1.AheadCount != 1 || res1.HeadSHA == res1.BaseSHA {
		t.Fatalf("US-1 应有 1 个待合入提交，实际 %+v", res1)
	}
	if err := mgr.PushStoryBranch(ctx, cfg, wt1.WorktreePath, wt1.Branch, false); err != nil {
		t.Fatal(err)
	}
	mainSHA := mergeBranchIntoRemoteMain(t, remoteBare, wt1.Branch)

	if err := mgr.SyncFilesToWorktree(wt2.WorktreePath, map[string]string{
		"main.go":  "package main\n\nconst V = 2\n",
		"extra.go": "package main\n",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.CommitStoryWorktree(ctx, cfg, wt2.WorktreePath, "US-2 identical change"); err != nil {
		t.Fatal(err)
	}
	res2, err := mgr.RebaseOntoBase(ctx, cfg, wt2.WorktreePath)
	if err != nil {
		t.Fatal(err)
	}
	if !res2.Rebased || res2.HasConflicts || res2.AheadCount != 0 || res2.HeadSHA != mainSHA || res2.BaseSHA != mainSHA {
		t.Fatalf("US-2 与 main 变更完全一致，Rebase 后 AheadCount 应为 0 且 HeadSHA==BaseSHA=%s，实际 %+v", mainSHA, res2)
	}
}
