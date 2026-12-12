package bff

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/gitwt"
	"github.com/zhangkun/i3-composer/internal/scm"
)

type fakeStoryWorktree struct {
	mu              sync.Mutex
	commitCalls     []string
	pushCalls       []string
	rebaseCalls     []string
	continueCalls   []string
	abortCalls      []string
	cleanupCalls    []string
	rebaseFn        func(ctx context.Context, cfg gitwt.RepoConfig, worktreePath string) (gitwt.RebaseResult, error)
	continueFn      func(ctx context.Context, cfg gitwt.RepoConfig, worktreePath string) (gitwt.RebaseResult, error)
	activeExec      atomic.Int32
	maxConcurrentOp atomic.Int32
}

func (f *fakeStoryWorktree) trackConcurrency(delay time.Duration) {
	cur := f.activeExec.Add(1)
	for {
		prev := f.maxConcurrentOp.Load()
		if cur <= prev || f.maxConcurrentOp.CompareAndSwap(prev, cur) {
			break
		}
	}
	if delay > 0 {
		time.Sleep(delay)
	}
	f.activeExec.Add(-1)
}

func (f *fakeStoryWorktree) EnsureUnitRepo(_ context.Context, cfg gitwt.RepoConfig) (string, error) {
	return "/fake/bare/" + cfg.UnitID + ".git", nil
}

func (f *fakeStoryWorktree) PrepareStoryWorktree(_ context.Context, cfg gitwt.RepoConfig, storyID string) (gitwt.WorktreeInfo, error) {
	return gitwt.WorktreeInfo{
		UnitID:       cfg.UnitID,
		StoryID:      storyID,
		WorktreePath: "/fake/wt/" + cfg.UnitID + "/" + storyID,
		Branch:       gitwt.StoryBranch(storyID),
		BaseSHA:      "base-sha-000",
		HeadSHA:      "base-sha-000",
	}, nil
}

func (f *fakeStoryWorktree) SyncFilesToWorktree(_ string, _ map[string]string) error { return nil }
func (f *fakeStoryWorktree) ReadWorktreeFiles(_ string) (map[string]string, error) {
	return map[string]string{}, nil
}

func (f *fakeStoryWorktree) CommitStoryWorktree(_ context.Context, _ gitwt.RepoConfig, worktreePath, message string) (gitwt.CommitResult, error) {
	f.mu.Lock()
	f.commitCalls = append(f.commitCalls, worktreePath+"|"+message)
	f.mu.Unlock()
	return gitwt.CommitResult{SHA: "commit-sha-" + filepath.Base(worktreePath), Changed: true}, nil
}

func (f *fakeStoryWorktree) PushStoryBranch(_ context.Context, _ gitwt.RepoConfig, worktreePath, branch string, forceWithLease bool) error {
	f.mu.Lock()
	f.pushCalls = append(f.pushCalls, fmt.Sprintf("%s|force=%v", branch, forceWithLease))
	f.mu.Unlock()
	return nil
}

func (f *fakeStoryWorktree) RebaseOntoBase(ctx context.Context, cfg gitwt.RepoConfig, worktreePath string) (gitwt.RebaseResult, error) {
	f.trackConcurrency(15 * time.Millisecond)
	f.mu.Lock()
	f.rebaseCalls = append(f.rebaseCalls, worktreePath)
	fn := f.rebaseFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, cfg, worktreePath)
	}
	return gitwt.RebaseResult{
		Rebased: true,
		BaseSHA: "main-sha-latest",
		HeadSHA: "rebased-sha-" + filepath.Base(worktreePath),
	}, nil
}

func (f *fakeStoryWorktree) ContinueRebase(ctx context.Context, cfg gitwt.RepoConfig, worktreePath string) (gitwt.RebaseResult, error) {
	f.mu.Lock()
	f.continueCalls = append(f.continueCalls, worktreePath)
	fn := f.continueFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, cfg, worktreePath)
	}
	return gitwt.RebaseResult{
		Rebased: true,
		BaseSHA: "main-sha-latest",
		HeadSHA: "continued-sha-" + filepath.Base(worktreePath),
	}, nil
}

func (f *fakeStoryWorktree) AbortRebase(_ context.Context, worktreePath string) error {
	f.mu.Lock()
	f.abortCalls = append(f.abortCalls, worktreePath)
	f.mu.Unlock()
	return nil
}

func (f *fakeStoryWorktree) CleanupStoryWorktree(_ context.Context, _ gitwt.RepoConfig, storyID string) error {
	f.mu.Lock()
	f.cleanupCalls = append(f.cleanupCalls, storyID)
	f.mu.Unlock()
	return nil
}

type fakeStorySCM struct {
	mu           sync.Mutex
	nextPR       int
	created      []scm.ReviewRequest
	merged       []scm.MergeReviewRequest
	closed       []scm.ReviewRef
	deleted      []string
	mergeFn      func(ctx context.Context, req scm.MergeReviewRequest) (scm.MergeResult, error)
	closeFn      func(ctx context.Context, ref scm.ReviewRef) error
	reviewsByKey map[string]scm.Review
}

func newFakeStorySCM() *fakeStorySCM {
	return &fakeStorySCM{
		nextPR:       10,
		reviewsByKey: map[string]scm.Review{},
	}
}

func (f *fakeStorySCM) FindDeliveryReview(_ context.Context, req scm.ReviewRequest, _ string) (*scm.Review, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if rv, ok := f.reviewsByKey[req.Head]; ok {
		cp := rv
		return &cp, nil
	}
	return nil, nil
}

func (f *fakeStorySCM) CreateReview(_ context.Context, req scm.ReviewRequest) (scm.Review, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextPR++
	rv := scm.Review{
		Number: strconv.Itoa(f.nextPR),
		URL:    fmt.Sprintf("https://gitlab.example.com/%s/-/merge_requests/%d", req.Repo, f.nextPR),
		State:  "open",
		Head:   req.Head,
		Base:   req.Base,
	}
	f.created = append(f.created, req)
	f.reviewsByKey[req.Head] = rv
	return rv, nil
}

func (f *fakeStorySCM) MergeReview(ctx context.Context, req scm.MergeReviewRequest) (scm.MergeResult, error) {
	f.mu.Lock()
	f.merged = append(f.merged, req)
	fn := f.mergeFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, req)
	}
	return scm.MergeResult{
		Merged:         true,
		MergeCommitSHA: "squash-sha-pr-" + req.Ref.Number,
	}, nil
}

func (f *fakeStorySCM) CloseReview(ctx context.Context, ref scm.ReviewRef) error {
	f.mu.Lock()
	f.closed = append(f.closed, ref)
	fn := f.closeFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, ref)
	}
	return nil
}

func (f *fakeStorySCM) DeleteBranch(_ context.Context, _ scm.Ref, branch string) error {
	f.mu.Lock()
	f.deleted = append(f.deleted, branch)
	f.mu.Unlock()
	return nil
}

func testUnitGitTarget(unitID string) unitGitTarget {
	return unitGitTarget{
		RepoConfig: gitwt.RepoConfig{
			UnitID:      unitID,
			RemoteURL:   "https://gitlab.example.com/i3/" + unitID + ".git",
			BaseBranch:  "main",
			Token:       "tok-secret",
			AuthorName:  "i3 Composer",
			AuthorEmail: "i3-composer@localhost",
		},
		SCMRef: scm.Ref{
			Provider: "gitlab",
			BaseURL:  "https://gitlab.example.com",
			Repo:     "i3/" + unitID,
			Token:    "tok-secret",
		},
		BaseBranch: "main",
	}
}

func TestMergeQueueSerialAutoMergeAndDownstreamWakeup(t *testing.T) {
	wt := &fakeStoryWorktree{}
	mockSCM := newFakeStorySCM()

	var (
		mu          sync.Mutex
		syncedOrder []string
		mergedOrder []string
		events      []string
	)
	mq := NewStoryMergeQueue(MergeQueueDeps{
		Worktree: wt,
		SCM:      mockSCM,
		ResolveRepo: func(_ context.Context, unitID string) (unitGitTarget, bool, error) {
			return testUnitGitTarget(unitID), true, nil
		},
		SyncMainToLedger: func(_ context.Context, req MainLedgerSyncRequest) error {
			mu.Lock()
			syncedOrder = append(syncedOrder, req.StoryID+"@"+req.MergeCommitSHA)
			mu.Unlock()
			return nil
		},
		OnMerged: func(_ context.Context, _, storyID string, _ MergeQueueEntry) ([]string, error) {
			mu.Lock()
			mergedOrder = append(mergedOrder, storyID)
			mu.Unlock()
			if storyID == "US-14" {
				return []string{"US-16"}, nil
			}
			return []string{}, nil
		},
		OnStateChanged: func(_, eventType string, payload map[string]any) {
			mu.Lock()
			events = append(events, fmt.Sprintf("%s:%v", eventType, payload["status"]))
			mu.Unlock()
		},
	})

	// 并发提交两个 Story 到同一单元的串行合入队列，验证单单元内严格串行执行（并发度始终为 1）。
	var wg sync.WaitGroup
	errs := make([]error, 2)
	entries := make([]MergeQueueEntry, 2)
	unblocked := make([][]string, 2)
	stories := []string{"US-14", "US-15"}
	for i, sid := range stories {
		wg.Add(1)
		go func(idx int, storyID string) {
			defer wg.Done()
			entry, woke, err := mq.EnqueueAndProcess(context.Background(), MergeEnqueueRequest{
				UnitID:       "fee",
				StoryID:      storyID,
				Title:        "功能 " + storyID,
				WorktreePath: "/fake/wt/fee/" + storyID,
			})
			entries[idx] = entry
			unblocked[idx] = woke
			errs[idx] = err
		}(i, sid)
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("Story %s 自动合入失败：%v", stories[i], err)
		}
		if entries[i].Status != MergeStatusMerged {
			t.Fatalf("Story %s 状态=%s，期望 merged", stories[i], entries[i].Status)
		}
		if entries[i].PRNumber == 0 || entries[i].PRURL == "" || entries[i].MergeCommitSHA == "" {
			t.Fatalf("Story %s 缺少 PR 或合入 SHA：%+v", stories[i], entries[i])
		}
		if entries[i].Conflicts == nil || len(entries[i].Conflicts) != 0 {
			t.Fatalf("Story %s Conflicts 应为空切片：%+v", stories[i], entries[i].Conflicts)
		}
	}
	if wt.maxConcurrentOp.Load() > 1 {
		t.Fatalf("同一单元 Merge Queue 必须串行，实测最大并发=%d", wt.maxConcurrentOp.Load())
	}
	if !slices.Equal(unblocked[0], []string{"US-16"}) {
		t.Fatalf("US-14 合入后应唤醒 US-16，实际 %v", unblocked[0])
	}
	if len(mockSCM.merged) != 2 || mockSCM.merged[0].Method != "squash" || mockSCM.merged[1].Method != "squash" {
		t.Fatalf("应通过 squash 合入 2 个 PR：%+v", mockSCM.merged)
	}
	if len(mockSCM.deleted) != 2 || len(wt.cleanupCalls) != 2 {
		t.Fatalf("合入后应清理远端分支与本地 worktree：deleted=%v cleanup=%v", mockSCM.deleted, wt.cleanupCalls)
	}
	if len(syncedOrder) != 2 || len(mergedOrder) != 2 {
		t.Fatalf("应回流账本并触发 OnMerged 回调：synced=%v merged=%v", syncedOrder, mergedOrder)
	}
	if len(events) == 0 {
		t.Fatal("应发出状态变更 SSE 通知")
	}
}

func TestMergeQueueManualModeAwaitingApprovalAndManualMerge(t *testing.T) {
	wt := &fakeStoryWorktree{}
	mockSCM := newFakeStorySCM()
	var synced bool

	mq := NewStoryMergeQueue(MergeQueueDeps{
		Worktree: wt,
		SCM:      mockSCM,
		ResolveRepo: func(_ context.Context, unitID string) (unitGitTarget, bool, error) {
			return testUnitGitTarget(unitID), true, nil
		},
		SyncMainToLedger: func(_ context.Context, _ MainLedgerSyncRequest) error {
			synced = true
			return nil
		},
		OnMerged: func(_ context.Context, _, storyID string, _ MergeQueueEntry) ([]string, error) {
			return []string{"US-20"}, nil
		},
	})

	if _, err := mq.SetMergeMode("fee", "invalid"); err == nil {
		t.Fatal("非法 mergeMode 应返回错误")
	}
	mode, err := mq.SetMergeMode("fee", MergeModeManual)
	if err != nil || mode != MergeModeManual {
		t.Fatalf("切换 manual 模式失败：mode=%q err=%v", mode, err)
	}

	// manual 模式下自动走到 awaiting_approval 即停住，不调用 MergeReview。
	entry, woke, err := mq.EnqueueAndProcess(context.Background(), MergeEnqueueRequest{
		UnitID:       "fee",
		StoryID:      "US-14",
		Title:        "人工审批特性",
		WorktreePath: "/fake/wt/fee/US-14",
	})
	if err != nil {
		t.Fatalf("manual 模式入队处理失败：%v", err)
	}
	if entry.Status != MergeStatusAwaitingApproval {
		t.Fatalf("manual 模式应停在 awaiting_approval，实际 %s", entry.Status)
	}
	if entry.PRNumber == 0 || entry.PRURL == "" {
		t.Fatalf("awaiting_approval 时应保留 PR 链接：%+v", entry)
	}
	if len(woke) != 0 || len(mockSCM.merged) != 0 || synced {
		t.Fatalf("awaiting_approval 不应提前合入或唤醒下游：woke=%v merged=%d synced=%v", woke, len(mockSCM.merged), synced)
	}

	// 人工点击触发 ManualMerge：完成 Rebase -> MergeReview -> DeleteBranch -> Cleanup -> SyncMain -> 唤醒下游。
	mergedEntry, unblocked, err := mq.ManualMerge(context.Background(), "fee", "US-14")
	if err != nil {
		t.Fatalf("ManualMerge 失败：%v", err)
	}
	if mergedEntry.Status != MergeStatusMerged || mergedEntry.MergeCommitSHA == "" {
		t.Fatalf("ManualMerge 后应为 merged 并含 SHA：%+v", mergedEntry)
	}
	if !slices.Equal(unblocked, []string{"US-20"}) {
		t.Fatalf("ManualMerge 应唤醒下游 US-20，实际 %v", unblocked)
	}
	if !synced || len(mockSCM.merged) != 1 || len(mockSCM.deleted) != 1 || len(wt.cleanupCalls) != 1 {
		t.Fatalf("ManualMerge 闭环不完整：synced=%v merged=%d deleted=%d cleanup=%d",
			synced, len(mockSCM.merged), len(mockSCM.deleted), len(wt.cleanupCalls))
	}
}

func TestMergeQueueConflictAutoRecoveryAndExhaustion(t *testing.T) {
	t.Run("auto_recovery_succeeds_on_second_attempt", func(t *testing.T) {
		wt := &fakeStoryWorktree{}
		mockSCM := newFakeStorySCM()
		wt.rebaseFn = func(_ context.Context, _ gitwt.RepoConfig, _ string) (gitwt.RebaseResult, error) {
			return gitwt.RebaseResult{
				HasConflicts: true,
				Conflicts:    []gitwt.ConflictFile{{Path: "internal/service.go", Content: "<<<<<<< HEAD"}},
			}, nil
		}
		var resolverCalls int
		mq := NewStoryMergeQueue(MergeQueueDeps{
			Worktree: wt,
			SCM:      mockSCM,
			ResolveRepo: func(_ context.Context, unitID string) (unitGitTarget, bool, error) {
				return testUnitGitTarget(unitID), true, nil
			},
			ConflictResolver: func(_ context.Context, req ConflictResolveRequest) error {
				resolverCalls++
				if req.Attempt == 1 {
					return errors.New("首轮尝试未收敛")
				}
				return nil
			},
		})

		entry, _, err := mq.EnqueueAndProcess(context.Background(), MergeEnqueueRequest{
			UnitID:       "fee",
			StoryID:      "US-30",
			WorktreePath: "/fake/wt/fee/US-30",
		})
		if err != nil {
			t.Fatalf("第 2 次自动冲突恢复应成功合入，实际 err=%v", err)
		}
		if entry.Status != MergeStatusMerged || resolverCalls != 2 || entry.Attempts != 2 {
			t.Fatalf("期望第 2 次恢复后 merged，实际 status=%s resolverCalls=%d attempts=%d", entry.Status, resolverCalls, entry.Attempts)
		}
	})

	t.Run("exhausted_after_two_attempts_marks_conflict_and_manual_retry_recovers", func(t *testing.T) {
		wt := &fakeStoryWorktree{}
		mockSCM := newFakeStorySCM()
		conflictFixed := false
		wt.rebaseFn = func(_ context.Context, _ gitwt.RepoConfig, _ string) (gitwt.RebaseResult, error) {
			if !conflictFixed {
				return gitwt.RebaseResult{
					HasConflicts: true,
					Conflicts: []gitwt.ConflictFile{
						{Path: "backend/bill.go", Content: "<<<<<<< HEAD"},
						{Path: "web/bill.vue", Content: "<<<<<<< HEAD"},
					},
				}, nil
			}
			return gitwt.RebaseResult{Rebased: true, BaseSHA: "main-2", HeadSHA: "head-fixed"}, nil
		}

		var resolverCalls int
		mq := NewStoryMergeQueue(MergeQueueDeps{
			Worktree: wt,
			SCM:      mockSCM,
			ResolveRepo: func(_ context.Context, unitID string) (unitGitTarget, bool, error) {
				return testUnitGitTarget(unitID), true, nil
			},
			ConflictResolver: func(_ context.Context, _ ConflictResolveRequest) error {
				resolverCalls++
				return errors.New("仍存在语义冲突")
			},
		})

		entry, _, err := mq.EnqueueAndProcess(context.Background(), MergeEnqueueRequest{
			UnitID:       "fee",
			StoryID:      "US-31",
			WorktreePath: "/fake/wt/fee/US-31",
		})
		if !errors.Is(err, ErrMergeQueueConflict) {
			t.Fatalf("达到 2 次冲突上限应返回 ErrMergeQueueConflict，实际 err=%v", err)
		}
		if resolverCalls != 2 || entry.Status != MergeStatusConflict || entry.Attempts != 2 {
			t.Fatalf("期望尝试 2 次后标记 conflict，实际 resolverCalls=%d status=%s attempts=%d", resolverCalls, entry.Status, entry.Attempts)
		}
		if !slices.Equal(entry.Conflicts, []string{"backend/bill.go", "web/bill.vue"}) {
			t.Fatalf("conflict 应保留冲突文件清单，实际 %v", entry.Conflicts)
		}
		if entry.PRNumber == 0 || entry.PRURL == "" {
			t.Fatalf("conflict 必须保留已创建的 PR 链接：%+v", entry)
		}
		if len(wt.abortCalls) != 1 {
			t.Fatalf("自动恢复耗尽后应安全 AbortRebase 清理现场，实际 abortCalls=%d", len(wt.abortCalls))
		}

		// 模拟人工修复冲突后调用 ManualMerge 重新触发合入。
		conflictFixed = true
		retried, _, retryErr := mq.ManualMerge(context.Background(), "fee", "US-31")
		if retryErr != nil {
			t.Fatalf("人工修复后重试合入失败：%v", retryErr)
		}
		if retried.Status != MergeStatusMerged || retried.PRNumber != entry.PRNumber {
			t.Fatalf("重试合入应复用原 PR 并变为 merged：%+v", retried)
		}
	})
}

func TestMergeQueueSCMConflictTriggersRebaseRetry(t *testing.T) {
	wt := &fakeStoryWorktree{}
	mockSCM := newFakeStorySCM()
	var mergeAttempts int
	mockSCM.mergeFn = func(_ context.Context, req scm.MergeReviewRequest) (scm.MergeResult, error) {
		mergeAttempts++
		if mergeAttempts == 1 {
			return scm.MergeResult{}, fmt.Errorf("%w: base branch advanced", scm.ErrMergeConflict)
		}
		return scm.MergeResult{Merged: true, MergeCommitSHA: "sha-round-2"}, nil
	}

	mq := NewStoryMergeQueue(MergeQueueDeps{
		Worktree: wt,
		SCM:      mockSCM,
		ResolveRepo: func(_ context.Context, unitID string) (unitGitTarget, bool, error) {
			return testUnitGitTarget(unitID), true, nil
		},
	})
	entry, _, err := mq.EnqueueAndProcess(context.Background(), MergeEnqueueRequest{
		UnitID:       "fee",
		StoryID:      "US-35",
		WorktreePath: "/fake/wt/fee/US-35",
	})
	if err != nil {
		t.Fatalf("SCM ErrMergeConflict 自动重试 rebase 后应成功，实际 err=%v", err)
	}
	if entry.Status != MergeStatusMerged || mergeAttempts != 2 || len(wt.rebaseCalls) != 2 {
		t.Fatalf("应自动二次 rebase 并合入：status=%s mergeAttempts=%d rebaseCalls=%d", entry.Status, mergeAttempts, len(wt.rebaseCalls))
	}
}

// runGitTestCmd 在临时仓库中执行真实 git 命令构造本地远端仓与提交历史。
func runGitTestCmd(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Test",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func setupLocalBareOriginRepo(t *testing.T) (remoteBarePath string, seedWorkdir string) {
	t.Helper()
	root := t.TempDir()
	remoteBarePath = filepath.Join(root, "origin.git")
	seedWorkdir = filepath.Join(root, "seed")
	if err := os.MkdirAll(remoteBarePath, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(seedWorkdir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGitTestCmd(t, remoteBarePath, "init", "--bare")
	runGitTestCmd(t, seedWorkdir, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(seedWorkdir, "shared.txt"), []byte("line1=base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitTestCmd(t, seedWorkdir, "add", ".")
	runGitTestCmd(t, seedWorkdir, "commit", "-m", "init main")
	runGitTestCmd(t, seedWorkdir, "remote", "add", "origin", remoteBarePath)
	runGitTestCmd(t, seedWorkdir, "push", "-u", "origin", "main")
	return remoteBarePath, seedWorkdir
}

func TestMergeQueueRealGitWorktreeRebaseConflictAndMerge(t *testing.T) {
	remoteBare, seedDir := setupLocalBareOriginRepo(t)
	wtMgr := gitwt.NewManager(t.TempDir())
	mockSCM := newFakeStorySCM()

	repoCfg := gitwt.RepoConfig{
		UnitID:      "fee",
		RemoteURL:   remoteBare,
		BaseBranch:  "main",
		AuthorName:  "i3 Composer",
		AuthorEmail: "i3-composer@localhost",
	}

	// 并行准备 US-14 与 US-15 两个真实隔离 worktree。
	wt14, err := wtMgr.PrepareStoryWorktree(context.Background(), repoCfg, "US-14")
	if err != nil {
		t.Fatalf("PrepareStoryWorktree US-14 失败：%v", err)
	}
	wt15, err := wtMgr.PrepareStoryWorktree(context.Background(), repoCfg, "US-15")
	if err != nil {
		t.Fatalf("PrepareStoryWorktree US-15 失败：%v", err)
	}

	// 两个 Story 同时改写同一文件的同一行，制造真实 Git Rebase 冲突。
	if err := os.WriteFile(filepath.Join(wt14.WorktreePath, "shared.txt"), []byte("line1=from-US-14\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt15.WorktreePath, "shared.txt"), []byte("line1=from-US-15\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 当 SCM MergeReview 被调用时，将对应特性分支真实合入 origin/main，模拟远端平台合并效果。
	mockSCM.mergeFn = func(_ context.Context, req scm.MergeReviewRequest) (scm.MergeResult, error) {
		runGitTestCmd(t, seedDir, "fetch", "origin")
		// 找到对应的特性分支并 fast-forward / squash 到 main。
		var headBranch string
		for _, rv := range mockSCM.reviewsByKey {
			if rv.Number == req.Ref.Number {
				headBranch = rv.Head
				break
			}
		}
		runGitTestCmd(t, seedDir, "checkout", "main")
		runGitTestCmd(t, seedDir, "reset", "--hard", "origin/main")
		runGitTestCmd(t, seedDir, "merge", "--squash", "origin/"+headBranch)
		runGitTestCmd(t, seedDir, "commit", "-m", req.CommitTitle)
		sha := runGitTestCmd(t, seedDir, "rev-parse", "HEAD")
		runGitTestCmd(t, seedDir, "push", "origin", "main")
		return scm.MergeResult{Merged: true, MergeCommitSHA: sha}, nil
	}

	var resolveConflicts bool
	mq := NewStoryMergeQueue(MergeQueueDeps{
		Worktree: wtMgr,
		SCM:      mockSCM,
		ResolveRepo: func(_ context.Context, _ string) (unitGitTarget, bool, error) {
			return unitGitTarget{
				RepoConfig: repoCfg,
				SCMRef:     scm.Ref{Provider: "gitlab", BaseURL: "https://gitlab.example.com", Repo: "i3/fee"},
				BaseBranch: "main",
			}, true, nil
		},
		ConflictResolver: func(_ context.Context, req ConflictResolveRequest) error {
			if !resolveConflicts {
				return errors.New("等待人工确认冲突方案")
			}
			// 将冲突文件合并为同时包含 US-14 与 US-15 的结果。
			return os.WriteFile(filepath.Join(req.WorktreePath, "shared.txt"), []byte("line1=from-US-14+US-15\n"), 0o644)
		},
	})

	// 1. 先合入 US-14：无冲突，真实 Squash 合入 origin/main 并自动清理 worktree。
	e14, _, err := mq.EnqueueAndProcess(context.Background(), MergeEnqueueRequest{
		UnitID:       "fee",
		StoryID:      "US-14",
		Title:        "首个 Story",
		WorktreePath: wt14.WorktreePath,
	})
	if err != nil {
		t.Fatalf("US-14 真实 worktree 合入失败：%v", err)
	}
	if e14.Status != MergeStatusMerged {
		t.Fatalf("US-14 期望 merged，实际 %+v", e14)
	}
	if _, statErr := os.Stat(wt14.WorktreePath); !os.IsNotExist(statErr) {
		t.Fatalf("US-14 合入后应清理本地 worktree 目录：%s", wt14.WorktreePath)
	}

	// 2. 再合入 US-15（未开启自动解决）：真实 git rebase 命中 shared.txt 冲突，尝试 2 次后标记 conflict 且保留 PR。
	e15Conflict, _, err := mq.EnqueueAndProcess(context.Background(), MergeEnqueueRequest{
		UnitID:       "fee",
		StoryID:      "US-15",
		Title:        "冲突 Story",
		WorktreePath: wt15.WorktreePath,
	})
	if !errors.Is(err, ErrMergeQueueConflict) {
		t.Fatalf("US-15 期望 ErrMergeQueueConflict，实际 err=%v entry=%+v", err, e15Conflict)
	}
	if e15Conflict.Status != MergeStatusConflict || !slices.Equal(e15Conflict.Conflicts, []string{"shared.txt"}) || e15Conflict.PRURL == "" {
		t.Fatalf("US-15 冲突状态不符：%+v", e15Conflict)
	}

	// 3. 开启冲突解决回调并调用 ManualMerge：真实 ContinueRebase + 强制推送 + Squash 合入 origin/main！
	resolveConflicts = true
	e15Merged, _, err := mq.ManualMerge(context.Background(), "fee", "US-15")
	if err != nil {
		t.Fatalf("US-15 解决冲突后 ManualMerge 失败：%v", err)
	}
	if e15Merged.Status != MergeStatusMerged {
		t.Fatalf("US-15 期望 merged，实际 %+v", e15Merged)
	}
	content, err := os.ReadFile(filepath.Join(seedDir, "shared.txt"))
	if err != nil || strings.TrimSpace(string(content)) != "line1=from-US-14+US-15" {
		t.Fatalf("origin/main 最终内容不符：content=%q err=%v", string(content), err)
	}
}

func TestMergeQueueZeroDiffConvergesWithoutOpeningEmptyPR(t *testing.T) {
	t.Run("mock_worktree_ahead_zero_converges_and_cleans_up", func(t *testing.T) {
		wt := &fakeStoryWorktree{}
		mockSCM := newFakeStorySCM()
		wt.rebaseFn = func(_ context.Context, _ gitwt.RepoConfig, _ string) (gitwt.RebaseResult, error) {
			return gitwt.RebaseResult{
				Rebased:      true,
				HasConflicts: false,
				BaseSHA:      "main-sha-same",
				HeadSHA:      "main-sha-same",
				AheadCount:   0,
			}, nil
		}
		var syncedReq *MainLedgerSyncRequest
		mq := NewStoryMergeQueue(MergeQueueDeps{
			Worktree: wt,
			SCM:      mockSCM,
			ResolveRepo: func(_ context.Context, unitID string) (unitGitTarget, bool, error) {
				return testUnitGitTarget(unitID), true, nil
			},
			SyncMainToLedger: func(_ context.Context, req MainLedgerSyncRequest) error {
				cp := req
				syncedReq = &cp
				return nil
			},
			OnMerged: func(_ context.Context, _, storyID string, _ MergeQueueEntry) ([]string, error) {
				if storyID == "US-15" {
					return []string{"US-16"}, nil
				}
				return []string{}, nil
			},
		})

		entry, woke, err := mq.EnqueueAndProcess(context.Background(), MergeEnqueueRequest{
			UnitID:       "fee",
			StoryID:      "US-15",
			Title:        "0-diff 幂等收敛",
			WorktreePath: "/fake/wt/fee/US-15",
		})
		if err != nil {
			t.Fatalf("0-diff 不应报错：%v", err)
		}
		if entry.Status != MergeStatusMerged || entry.Error != "" || entry.MergeCommitSHA != "main-sha-same" {
			t.Fatalf("0-diff 应直接收敛为 merged：%+v", entry)
		}
		if !strings.Contains(entry.Detail, "变更已与 main 同步一致") {
			t.Fatalf("0-diff 收敛应附带说明，实际 Detail=%q", entry.Detail)
		}
		if len(mockSCM.created) != 0 || len(mockSCM.merged) != 0 {
			t.Fatalf("0-diff 不得创建或合并空 PR：created=%d merged=%d", len(mockSCM.created), len(mockSCM.merged))
		}
		if len(wt.pushCalls) != 0 {
			t.Fatalf("0-diff 不必推送空差异分支：pushCalls=%v", wt.pushCalls)
		}
		if len(mockSCM.deleted) != 1 || len(wt.cleanupCalls) != 1 {
			t.Fatalf("0-diff 收敛后应清理远端分支与本地 worktree：deleted=%v cleanup=%v", mockSCM.deleted, wt.cleanupCalls)
		}
		if syncedReq == nil || syncedReq.MergeCommitSHA != "main-sha-same" {
			t.Fatalf("0-diff 收敛应触发账本同步：%+v", syncedReq)
		}
		if !slices.Equal(woke, []string{"US-16"}) {
			t.Fatalf("0-diff 收敛应唤醒下游 US-16，实际 %v", woke)
		}
	})

	t.Run("real_git_zero_diff_and_legacy_conflict_empty_pr_manual_retry", func(t *testing.T) {
		remoteBare, seedDir := setupLocalBareOriginRepo(t)
		wtMgr := gitwt.NewManager(t.TempDir())
		mockSCM := newFakeStorySCM()

		repoCfg := gitwt.RepoConfig{
			UnitID:      "pbc02",
			RemoteURL:   remoteBare,
			BaseBranch:  "main",
			AuthorName:  "i3 Composer",
			AuthorEmail: "i3-composer@localhost",
		}

		// 准备 US-15 worktree，但将同一改动预先落到 origin/main 模拟历史遗留的 0-diff 场景。
		wt15, err := wtMgr.PrepareStoryWorktree(context.Background(), repoCfg, "US-15")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(seedDir, "feature.txt"), []byte("already-on-main\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runGitTestCmd(t, seedDir, "add", "feature.txt")
		runGitTestCmd(t, seedDir, "commit", "-m", "main already has feature")
		mainSHA := runGitTestCmd(t, seedDir, "rev-parse", "HEAD")
		runGitTestCmd(t, seedDir, "push", "origin", "main")

		if err := os.WriteFile(filepath.Join(wt15.WorktreePath, "feature.txt"), []byte("already-on-main\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		mq := NewStoryMergeQueue(MergeQueueDeps{
			Worktree: wtMgr,
			SCM:      mockSCM,
			ResolveRepo: func(_ context.Context, _ string) (unitGitTarget, bool, error) {
				return unitGitTarget{
					RepoConfig: repoCfg,
					SCMRef:     scm.Ref{Provider: "gitlab", BaseURL: "http://49.233.223.86:8929", Repo: "i3-products/pbc02"},
					BaseBranch: "main",
				}, true, nil
			},
			OnMerged: func(_ context.Context, _, _ string, _ MergeQueueEntry) ([]string, error) {
				return []string{"US-18"}, nil
			},
		})

		// 模拟历史处于 conflict 状态的遗留空 PR #1（还带内网假域名 gitlab.test）。
		if _, err := mq.Enqueue(MergeEnqueueRequest{
			UnitID:       "pbc02",
			StoryID:      "US-15",
			Title:        "遗留空 PR 场景",
			Branch:       wt15.Branch,
			WorktreePath: wt15.WorktreePath,
			PRNumber:     1,
			PRURL:        "http://gitlab.test:8929/i3-products/pbc02/-/merge_requests/1",
		}); err != nil {
			t.Fatal(err)
		}
		mq.updateEntry("pbc02", "US-15", func(cur *MergeQueueEntry) {
			cur.Status = MergeStatusConflict
			cur.Error = "PR #1 存在合入冲突：HTTP 405"
		})

		// 用户点击「重试合并」：真实 git rebase 检出 AheadCount==0 -> 关闭空 PR #1 -> 清理 worktree -> 收敛为 merged + 唤醒下游！
		retried, woke, err := mq.ManualMerge(context.Background(), "pbc02", "US-15")
		if err != nil {
			t.Fatalf("遗留空 PR 重试合并应自动优雅收敛，实际 err=%v", err)
		}
		if retried.Status != MergeStatusMerged || retried.Error != "" || retried.MergeCommitSHA != mainSHA {
			t.Fatalf("期望收敛为 merged 且 SHA=%s，实际 %+v", mainSHA, retried)
		}
		if retried.PRURL != "http://49.233.223.86:8929/i3-products/pbc02/-/merge_requests/1" {
			t.Fatalf("重试时应顺手重写历史内网假域名 prUrl，实际 %q", retried.PRURL)
		}
		if len(mockSCM.closed) != 1 || mockSCM.closed[0].Number != "1" {
			t.Fatalf("应关闭遗留空 PR #1，实际 closed=%+v", mockSCM.closed)
		}
		if len(mockSCM.created) != 0 || len(mockSCM.merged) != 0 {
			t.Fatalf("0-diff 重试不应新开或合入 PR：created=%d merged=%d", len(mockSCM.created), len(mockSCM.merged))
		}
		if _, statErr := os.Stat(wt15.WorktreePath); !os.IsNotExist(statErr) {
			t.Fatalf("0-diff 收敛后应清理本地 worktree 目录：%s", wt15.WorktreePath)
		}
		if !slices.Equal(woke, []string{"US-18"}) {
			t.Fatalf("应唤醒下游 US-18，实际 %v", woke)
		}
	})
}

func TestMergeQueueRemoveStaleFailedPreservesPRAndConflicts(t *testing.T) {
	mq := NewStoryMergeQueue(MergeQueueDeps{})

	// 1. 无 PR 的旧 failed 条目应被安全移除。
	mq.TrackRunning(MergeTrackRequest{UnitID: "u1", StoryID: "US-01", Title: "无 PR 阻断"})
	mq.MarkRunningFailed("u1", "US-01", "单测失败")
	if !mq.RemoveStaleFailed("u1", "US-01") {
		t.Fatal("无 PR 的旧 failed 条目应允许被 RemoveStaleFailed 清理")
	}
	if _, exists := mq.GetEntry("u1", "US-01"); exists {
		t.Fatal("清理后 US-01 不应继续存在于 Merge Queue 中")
	}

	// 2. 携带 PR 链接/编号的 failed 条目不得被移除。
	if _, err := mq.Enqueue(MergeEnqueueRequest{
		UnitID: "u1", StoryID: "US-02", PRNumber: 19, PRURL: "https://gitlab.example.com/i3/u1/-/merge_requests/19",
	}); err != nil {
		t.Fatal(err)
	}
	mq.updateEntry("u1", "US-02", func(cur *MergeQueueEntry) {
		cur.Status = MergeStatusFailed
		cur.Error = "远端合并失败"
	})
	if mq.RemoveStaleFailed("u1", "US-02") {
		t.Fatal("携带有效 PR 的 failed 条目不得被 RemoveStaleFailed 移除")
	}

	// 3. awaiting_approval 与 conflict 条目不得被移除。
	if _, err := mq.Enqueue(MergeEnqueueRequest{
		UnitID: "u1", StoryID: "US-03", PRNumber: 20, PRURL: "https://gitlab.example.com/i3/u1/-/merge_requests/20",
	}); err != nil {
		t.Fatal(err)
	}
	mq.updateEntry("u1", "US-03", func(cur *MergeQueueEntry) {
		cur.Status = MergeStatusAwaitingApproval
	})
	if mq.RemoveStaleFailed("u1", "US-03") {
		t.Fatal("awaiting_approval 条目不得被 RemoveStaleFailed 移除")
	}
}
