package bff

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/gitwt"
	"github.com/zhangkun/i3-composer/internal/pipeline"
	"github.com/zhangkun/i3-composer/internal/scm"
)

func TestMergeQueueMigrationCollision(t *testing.T) {
	t.Setenv("I3_PBC_SKILL_DIR", "../../.agents/skills/i3-pbc")
	remote, seed := setupLocalBareOriginRepo(t)
	mgr := gitwt.NewManager(t.TempDir())
	cfg := gitwt.RepoConfig{UnitID: "station", RemoteURL: remote, BaseBranch: "main", AuthorName: "Test", AuthorEmail: "test@example.com"}
	const prefix = "database/migrations/common/"
	add := func(dir, p, sql string) {
		files, e := mgr.ReadWorktreeFiles(dir)
		if e != nil {
			t.Fatal(e)
		}
		if e = reworkPut(files, prefix+p, sql); e != nil {
			t.Fatal(e)
		}
		if e = mgr.SyncFilesToWorktree(dir, files); e != nil {
			t.Fatal(e)
		}
	}
	push := func() {
		runGitTestCmd(t, seed, "add", ".")
		runGitTestCmd(t, seed, "commit", "-m", "migration")
		runGitTestCmd(t, seed, "push", "origin", "main")
	}
	if e := os.MkdirAll(filepath.Join(seed, "backend"), 0755); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(seed, "backend/pom.xml"), []byte("<project/>"), 0644); e != nil {
		t.Fatal(e)
	}
	add(seed, "V004__base.sql", "SELECT 4;")
	push()
	wt, e := mgr.PrepareStoryWorktree(t.Context(), cfg, "US-02")
	if e != nil {
		t.Fatal(e)
	}
	add(wt.WorktreePath, "V005__story_b.sql", "SELECT 6;")
	if _, e = mgr.CommitStoryWorktree(t.Context(), cfg, wt.WorktreePath, "story b"); e != nil {
		t.Fatal(e)
	}
	add(seed, "V005__story_a.sql", "SELECT 5;")
	push()
	// 模拟 Maven 进程，只有工作目录收到重排后的 SQL 且离线执行 test 才生成报告。
	bin := t.TempDir()
	if e = os.WriteFile(filepath.Join(bin, "mvn"), []byte(`#!/bin/sh
set -e
test "$1" = "-o"
test "$4" = "test"
test -f ../database/migrations/common/V006__story_b.sql
mkdir -p target/surefire-reports
echo '<testsuite><testcase name="migration"/></testsuite>' > target/surefire-reports/TEST-migration.xml
`), 0755); e != nil {
		t.Fatal(e)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	mock := newFakeStorySCM()
	mock.mergeFn = func(_ context.Context, _ scm.MergeReviewRequest) (scm.MergeResult, error) {
		runGitTestCmd(t, seed, "fetch", "origin")
		runGitTestCmd(t, seed, "merge", "--ff-only", "origin/"+wt.Branch)
		runGitTestCmd(t, seed, "push", "origin", "main")
		return scm.MergeResult{Merged: true, MergeCommitSHA: runGitTestCmd(t, seed, "rev-parse", "HEAD")}, nil
	}
	q := NewStoryMergeQueue(MergeQueueDeps{Worktree: mgr, SCM: mock, ResolveRepo: func(context.Context, string) (unitGitTarget, bool, error) {
		return unitGitTarget{RepoConfig: cfg, BaseBranch: "main", SCMRef: scm.Ref{Provider: "gitlab", BaseURL: "https://gitlab.example.com", Repo: "i3/station"}}, true, nil
	}})
	entry, _, e := q.EnqueueAndProcess(t.Context(), MergeEnqueueRequest{UnitID: "station", StoryID: "US-02", Title: "新增测点", WorktreePath: wt.WorktreePath})
	if e != nil || entry.Status != MergeStatusMerged {
		t.Fatal(entry, e)
	}
	files, e := mgr.ReadWorktreeFiles(seed)
	if e != nil {
		t.Fatal(e)
	}
	if files[prefix+"V005__story_a.sql"] != "SELECT 5;" || files[prefix+"V006__story_b.sql"] != "SELECT 6;" || strings.Contains(files[migrationLock], "V005__story_b") {
		t.Fatal(files)
	}
	if e = pipeline.CheckStoryMigrations(t.Context(), files); e != nil {
		t.Fatal(e)
	}
	bad := t.TempDir()
	if e = mgr.SyncFilesToWorktree(bad, files); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(bad, prefix+"V004__base.sql"), []byte("tamper"), 0644); e != nil {
		t.Fatal(e)
	}
	if resolveMigrationVersionCollision(bad, seed) == nil {
		t.Fatal("历史脚本被覆盖")
	}
}
