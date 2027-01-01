package gitwt

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// RepoConfig 描述单个交付单元的远端仓库、基线分支、认证凭据与提交者身份。
// Token 仅在网络操作期间通过临时环境变量传入，绝不写入 .git/config 或错误日志。
type RepoConfig struct {
	UnitID      string
	RemoteURL   string
	BaseBranch  string
	Token       string
	Username    string
	AuthorName  string
	AuthorEmail string
}

// WorktreeInfo 描述一个 Story 隔离工作树的状态信息。
type WorktreeInfo struct {
	UnitID       string
	StoryID      string
	WorktreePath string
	Branch       string
	BaseSHA      string
	HeadSHA      string
}

// CommitResult 描述一次工作树提交的结果。
type CommitResult struct {
	SHA     string
	Changed bool
}

// ConflictFile 描述 Rebase 冲突时单个未合并文件的相对路径及带冲突标记的完整内容。
type ConflictFile struct {
	Path    string
	Content string
}

// RebaseResult 描述 RebaseOntoBase 或 ContinueRebase 的执行结果。
type RebaseResult struct {
	Rebased      bool
	HasConflicts bool
	BaseSHA      string
	HeadSHA      string
	AheadCount   int // Rebase 完成后当前 HEAD 领先 origin/<base> 的提交数（0 表示与基线完全一致）
	Conflicts    []ConflictFile
}

// Manager 管理基于持久 Bare 仓的多 Story 隔离 Git Worktree。
// 内部按 unit 维护互斥锁，仅串行保护 bare 仓的 fetch / worktree add / remove / prune，
// 不阻塞同一单元下多个 Story 在各自 worktree 内并发读写文件、编译测试或提交。
type Manager struct {
	BaseDir string
	GitBin  string

	retryBackoffs []time.Duration // 瞬态网络故障重试退避间隔；nil 时使用 defaultGitRetryBackoffs

	mu        sync.Mutex
	unitLocks map[string]*sync.Mutex
}

// NewManager 创建一个以 baseDir 为根目录的 Worktree 管理器。
func NewManager(baseDir string) *Manager {
	return &Manager{
		BaseDir:   baseDir,
		unitLocks: make(map[string]*sync.Mutex),
	}
}

func (m *Manager) resolveBaseDir() (string, error) {
	if strings.TrimSpace(m.BaseDir) == "" {
		return "", errors.New("Manager.BaseDir 不能为空")
	}
	return evalPathBestEffort(m.BaseDir), nil
}

func (m *Manager) bareRepoPath(baseDir, unitID string) string {
	return filepath.Join(baseDir, "git-repos", unitID+".git")
}

func (m *Manager) worktreePath(baseDir, unitID, storyID string) string {
	return filepath.Join(baseDir, "worktrees", unitID, storyID)
}

func (m *Manager) lockByKey(key string) func() {
	m.mu.Lock()
	if m.unitLocks == nil {
		m.unitLocks = make(map[string]*sync.Mutex)
	}
	lock, ok := m.unitLocks[key]
	if !ok {
		lock = &sync.Mutex{}
		m.unitLocks[key] = lock
	}
	m.mu.Unlock()

	lock.Lock()
	return lock.Unlock
}

func resolveBaseBranch(cfg RepoConfig) (string, error) {
	base := strings.TrimSpace(cfg.BaseBranch)
	if base == "" {
		base = defaultBaseBranch
	}
	return validateBranchName(base)
}

func isBareRepo(dir string) bool {
	info, err := os.Stat(filepath.Join(dir, "HEAD"))
	return err == nil && !info.IsDir()
}

// EnsureUnitRepo 确保单元级持久 Bare 仓库已初始化并同步最新基线分支。
// 首次创建使用临时目录初始化 bare 仓、配置远端与 refspec 后原子落位；已存在则刷新远端地址并 fetch 基线分支。
func (m *Manager) EnsureUnitRepo(ctx context.Context, cfg RepoConfig) (string, error) {
	baseDir, err := m.resolveBaseDir()
	if err != nil {
		return "", err
	}
	unitID, err := validateSafeID("UnitID", cfg.UnitID)
	if err != nil {
		return "", err
	}
	barePath := m.bareRepoPath(baseDir, unitID)
	unlock := m.lockByKey(evalPathBestEffort(barePath))
	defer unlock()

	return m.ensureUnitRepoLocked(ctx, baseDir, unitID, barePath, cfg)
}

func (m *Manager) ensureUnitRepoLocked(ctx context.Context, baseDir, unitID, barePath string, cfg RepoConfig) (string, error) {
	_ = unitID
	baseBranch, err := resolveBaseBranch(cfg)
	if err != nil {
		return "", err
	}
	remote, err := resolveRemote(cfg)
	if err != nil {
		return "", err
	}
	if remote.cleanURL == "" {
		return "", errors.New("RemoteURL 不能为空")
	}

	reposRoot := filepath.Join(baseDir, "git-repos")
	if err := os.MkdirAll(reposRoot, 0o755); err != nil {
		return "", fmt.Errorf("创建 git-repos 目录失败: %w", err)
	}

	if !isBareRepo(barePath) {
		// 清理历史残缺目录（例如进程异常中断留下的空目录）。
		_ = os.RemoveAll(barePath)

		tmpBare, err := os.MkdirTemp(reposRoot, ".init-"+filepath.Base(barePath)+"-")
		if err != nil {
			return "", fmt.Errorf("创建临时 bare 仓目录失败: %w", err)
		}
		committed := false
		defer func() {
			if !committed {
				_ = os.RemoveAll(tmpBare)
			}
		}()

		if _, err := m.runGit(ctx, gitExecOptions{dir: tmpBare, remote: remote}, "init", "--bare", "--template="); err != nil {
			return "", err
		}
		if _, err := m.runGit(ctx, gitExecOptions{dir: tmpBare, remote: remote}, "remote", "add", "origin", remote.cleanURL); err != nil {
			return "", err
		}
		if _, err := m.runGit(ctx, gitExecOptions{dir: tmpBare, remote: remote}, "config", "remote.origin.fetch", "+refs/heads/*:refs/remotes/origin/*"); err != nil {
			return "", err
		}
		if err := m.fetchBaseBranch(ctx, tmpBare, remote, baseBranch, true); err != nil {
			return "", err
		}
		if err := os.Rename(tmpBare, barePath); err != nil {
			return "", fmt.Errorf("落位单元 bare 仓失败: %w", err)
		}
		committed = true
		return evalPathBestEffort(barePath), nil
	}

	// 已存在 bare 仓：同步干净的远端地址（不含明文凭据）并拉取最新基线。
	if _, err := m.runGit(ctx, gitExecOptions{dir: barePath, remote: remote}, "remote", "set-url", "origin", remote.cleanURL); err != nil {
		if _, addErr := m.runGit(ctx, gitExecOptions{dir: barePath, remote: remote}, "remote", "add", "origin", remote.cleanURL); addErr != nil {
			return "", err
		}
	}
	if _, err := m.runGit(ctx, gitExecOptions{dir: barePath, remote: remote}, "config", "remote.origin.fetch", "+refs/heads/*:refs/remotes/origin/*"); err != nil {
		return "", err
	}
	if err := m.fetchBaseBranch(ctx, barePath, remote, baseBranch, true); err != nil {
		return "", err
	}
	return evalPathBestEffort(barePath), nil
}

// fetchBaseBranch 将远端 baseBranch 精准同步到 refs/remotes/origin/<baseBranch>。
// 当 allowEmptyRemote 为 true 且远端是尚未有任何分支的空仓库时允许平滑返回。
func (m *Manager) fetchBaseBranch(ctx context.Context, repoDir string, remote resolvedRemote, baseBranch string, allowEmptyRemote bool) error {
	refspec := fmt.Sprintf("+refs/heads/%s:refs/remotes/origin/%s", baseBranch, baseBranch)
	_, err := m.runGit(ctx, gitExecOptions{
		dir:      repoDir,
		remote:   remote,
		withAuth: true,
	}, "fetch", "--no-tags", "origin", refspec)
	if err == nil {
		return nil
	}
	if allowEmptyRemote {
		// 仅在远端可连通且确实没有任何 heads（空仓库）时放行；认证/网络错误或基线名拼错仍原样报错。
		heads, lsErr := m.runGit(ctx, gitExecOptions{
			dir:      repoDir,
			remote:   remote,
			withAuth: true,
		}, "ls-remote", "--heads", "origin")
		if lsErr == nil && strings.TrimSpace(heads) == "" {
			return nil
		}
	}
	return err
}

// PrepareStoryWorktree 基于最新 origin/<BaseBranch> 为指定 Story 创建或重置独立 worktree
// 与特性分支 i3/story/<storyID>，返回隔离目录、分支名及基线提交 SHA。
func (m *Manager) PrepareStoryWorktree(ctx context.Context, cfg RepoConfig, storyID string) (WorktreeInfo, error) {
	baseDir, err := m.resolveBaseDir()
	if err != nil {
		return WorktreeInfo{}, err
	}
	unitID, err := validateSafeID("UnitID", cfg.UnitID)
	if err != nil {
		return WorktreeInfo{}, err
	}
	safeStoryID, err := validateSafeID("storyID", storyID)
	if err != nil {
		return WorktreeInfo{}, err
	}
	baseBranch, err := resolveBaseBranch(cfg)
	if err != nil {
		return WorktreeInfo{}, err
	}
	branch := StoryBranch(safeStoryID)
	if branch == "" {
		return WorktreeInfo{}, fmt.Errorf("无法为 storyID %q 生成合法特性分支", storyID)
	}

	barePath := m.bareRepoPath(baseDir, unitID)
	unlock := m.lockByKey(evalPathBestEffort(barePath))
	defer unlock()

	barePath, err = m.ensureUnitRepoLocked(ctx, baseDir, unitID, barePath, cfg)
	if err != nil {
		return WorktreeInfo{}, err
	}

	remote, err := resolveRemote(cfg)
	if err != nil {
		return WorktreeInfo{}, err
	}

	baseRef := "refs/remotes/origin/" + baseBranch
	baseSHAOut, err := m.runGit(ctx, gitExecOptions{dir: barePath, remote: remote}, "rev-parse", "--verify", baseRef+"^{commit}")
	if err != nil {
		return WorktreeInfo{}, fmt.Errorf("远端基线分支 origin/%s 不存在或尚未初始化: %w", baseBranch, err)
	}
	baseSHA := strings.TrimSpace(baseSHAOut)

	wtPath := m.worktreePath(baseDir, unitID, safeStoryID)
	if err := os.MkdirAll(filepath.Dir(wtPath), 0o755); err != nil {
		return WorktreeInfo{}, fmt.Errorf("创建 worktree 父目录失败: %w", err)
	}

	// 若同 Story 已有旧 worktree，先安全移除并 prune，再重新基于最新基线检出。
	_, _ = m.runGit(ctx, gitExecOptions{dir: barePath, remote: remote}, "worktree", "remove", "--force", "--force", wtPath)
	_ = os.RemoveAll(wtPath)
	_, _ = m.runGit(ctx, gitExecOptions{dir: barePath, remote: remote}, "worktree", "prune")

	if _, err := m.runGit(ctx, gitExecOptions{dir: barePath, remote: remote}, "worktree", "add", "--force", "-B", branch, wtPath, baseSHA); err != nil {
		return WorktreeInfo{}, err
	}

	return WorktreeInfo{
		UnitID:       unitID,
		StoryID:      safeStoryID,
		WorktreePath: evalPathBestEffort(wtPath),
		Branch:       branch,
		BaseSHA:      baseSHA,
		HeadSHA:      baseSHA,
	}, nil
}

// CommitStoryWorktree 将 worktree 内的所有变更暂存并提交；若无变更返回 Changed=false 且不报错。
func (m *Manager) CommitStoryWorktree(ctx context.Context, cfg RepoConfig, worktreePath, message string) (CommitResult, error) {
	evalRoot, err := validateWorktreeRoot(worktreePath)
	if err != nil {
		return CommitResult{}, err
	}
	remote, err := resolveRemote(cfg)
	if err != nil {
		return CommitResult{}, err
	}

	statusOut, err := m.runGit(ctx, gitExecOptions{dir: evalRoot, remote: remote}, "status", "--porcelain")
	if err != nil {
		return CommitResult{}, err
	}
	if strings.TrimSpace(statusOut) == "" {
		headSHA := m.currentHeadSHA(ctx, evalRoot, remote)
		return CommitResult{SHA: headSHA, Changed: false}, nil
	}

	if _, err := m.runGit(ctx, gitExecOptions{dir: evalRoot, remote: remote}, "add", "-A"); err != nil {
		return CommitResult{}, err
	}

	// 二次确认暂存区确实有差异（避免空目录或纯忽略文件导致空提交失败）。
	if _, diffErr := m.runGit(ctx, gitExecOptions{dir: evalRoot, remote: remote}, "diff", "--cached", "--quiet"); diffErr == nil {
		headSHA := m.currentHeadSHA(ctx, evalRoot, remote)
		return CommitResult{SHA: headSHA, Changed: false}, nil
	}

	msg := strings.TrimSpace(message)
	if msg == "" {
		msg = "i3: update story worktree"
	}
	if _, err := m.runGit(ctx, gitExecOptions{
		dir:         evalRoot,
		remote:      remote,
		withAuthor:  true,
		authorName:  cfg.AuthorName,
		authorEmail: cfg.AuthorEmail,
	}, "commit", "-m", msg); err != nil {
		return CommitResult{}, err
	}

	shaOut, err := m.runGit(ctx, gitExecOptions{dir: evalRoot, remote: remote}, "rev-parse", "HEAD")
	if err != nil {
		return CommitResult{}, err
	}
	return CommitResult{
		SHA:     strings.TrimSpace(shaOut),
		Changed: true,
	}, nil
}

// PushStoryBranch 将 worktree 当前 HEAD 推送到远端特性分支，可选启用 --force-with-lease。
func (m *Manager) PushStoryBranch(ctx context.Context, cfg RepoConfig, worktreePath, branch string, forceWithLease bool) error {
	evalRoot, err := validateWorktreeRoot(worktreePath)
	if err != nil {
		return err
	}
	remote, err := m.resolveWorktreeRemote(ctx, evalRoot, cfg)
	if err != nil {
		return err
	}

	targetBranch := strings.TrimSpace(branch)
	if targetBranch == "" {
		cur, err := m.runGit(ctx, gitExecOptions{dir: evalRoot, remote: remote}, "rev-parse", "--abbrev-ref", "HEAD")
		if err != nil {
			return err
		}
		targetBranch = strings.TrimSpace(cur)
		if targetBranch == "" || targetBranch == "HEAD" {
			return errors.New("当前处于游离 HEAD 状态，必须显式指定推送分支名")
		}
	}
	targetBranch, err = validateBranchName(targetBranch)
	if err != nil {
		return err
	}

	args := []string{"push"}
	if forceWithLease {
		args = append(args, "--force-with-lease")
	}
	args = append(args, "origin", "HEAD:refs/heads/"+targetBranch)

	_, err = m.runGit(ctx, gitExecOptions{
		dir:      evalRoot,
		remote:   remote,
		withAuth: true,
	}, args...)
	return err
}

// RebaseOntoBase 先串行加锁从远端拉取最新 BaseBranch，再在当前 Story 独立 worktree 内执行 rebase。
// 无冲突时返回 Rebased=true 与最新 HeadSHA；存在冲突时保留 rebase 现场并返回 HasConflicts=true 与全部冲突文件内容。
func (m *Manager) RebaseOntoBase(ctx context.Context, cfg RepoConfig, worktreePath string) (RebaseResult, error) {
	evalRoot, err := validateWorktreeRoot(worktreePath)
	if err != nil {
		return RebaseResult{}, err
	}
	baseBranch, err := resolveBaseBranch(cfg)
	if err != nil {
		return RebaseResult{}, err
	}
	remote, err := m.resolveWorktreeRemote(ctx, evalRoot, cfg)
	if err != nil {
		return RebaseResult{}, err
	}

	// 定位共享 bare 仓目录，仅在 fetch 阶段持有该单元的互斥锁。
	commonDir, err := m.gitCommonDir(ctx, evalRoot, remote)
	if err != nil {
		return RebaseResult{}, err
	}

	unlock := m.lockByKey(evalPathBestEffort(commonDir))
	fetchErr := m.fetchBaseBranch(ctx, commonDir, remote, baseBranch, false)
	var baseSHA string
	if fetchErr == nil {
		baseRef := "refs/remotes/origin/" + baseBranch
		var revErr error
		baseSHA, revErr = m.runGit(ctx, gitExecOptions{dir: commonDir, remote: remote}, "rev-parse", "--verify", baseRef+"^{commit}")
		if revErr != nil {
			fetchErr = revErr
		} else {
			baseSHA = strings.TrimSpace(baseSHA)
		}
	}
	unlock()

	if fetchErr != nil {
		return RebaseResult{}, fetchErr
	}

	// Rebase 在独立 worktree 内执行，无需占用 bare 仓锁。
	baseRef := "refs/remotes/origin/" + baseBranch
	_, rebaseErr := m.runGit(ctx, gitExecOptions{
		dir:         evalRoot,
		remote:      remote,
		withAuthor:  true,
		authorName:  cfg.AuthorName,
		authorEmail: cfg.AuthorEmail,
		extraEnv:    []string{"GIT_EDITOR=true"},
	}, "-c", "core.editor=true", "rebase", baseRef)
	if rebaseErr == nil {
		headSHA := m.currentHeadSHA(ctx, evalRoot, remote)
		return RebaseResult{
			Rebased:      true,
			HasConflicts: false,
			BaseSHA:      baseSHA,
			HeadSHA:      headSHA,
			AheadCount:   m.countAheadCommits(ctx, evalRoot, remote, baseRef, baseSHA, headSHA),
		}, nil
	}

	return m.inspectRebaseFailure(ctx, evalRoot, remote, baseSHA, rebaseErr)
}

// ContinueRebase 在冲突文件修复后自动暂存变更并继续完成 rebase。
// 若多提交 rebase 中后续提交再次触发冲突，会继续返回 HasConflicts=true 与新的冲突文件列表。
func (m *Manager) ContinueRebase(ctx context.Context, cfg RepoConfig, worktreePath string) (RebaseResult, error) {
	evalRoot, err := validateWorktreeRoot(worktreePath)
	if err != nil {
		return RebaseResult{}, err
	}
	remote, err := resolveRemote(cfg)
	if err != nil {
		return RebaseResult{}, err
	}
	inProgress, err := m.isRebaseInProgress(ctx, evalRoot, remote)
	if err != nil {
		return RebaseResult{}, err
	}
	if !inProgress {
		return RebaseResult{}, errors.New("当前 worktree 不存在进行中的 rebase")
	}

	if _, err := m.runGit(ctx, gitExecOptions{dir: evalRoot, remote: remote}, "add", "-A"); err != nil {
		return RebaseResult{}, err
	}

	baseSHA := ""
	baseRef := ""
	if baseBranch, bErr := resolveBaseBranch(cfg); bErr == nil {
		baseRef = "refs/remotes/origin/" + baseBranch
		if out, rErr := m.runGit(ctx, gitExecOptions{dir: evalRoot, remote: remote}, "rev-parse", "--verify", baseRef+"^{commit}"); rErr == nil {
			baseSHA = strings.TrimSpace(out)
		}
	}

	_, contErr := m.runGit(ctx, gitExecOptions{
		dir:         evalRoot,
		remote:      remote,
		withAuthor:  true,
		authorName:  cfg.AuthorName,
		authorEmail: cfg.AuthorEmail,
		extraEnv:    []string{"GIT_EDITOR=true"},
	}, "-c", "core.editor=true", "rebase", "--continue")
	if contErr == nil {
		headSHA := m.currentHeadSHA(ctx, evalRoot, remote)
		return RebaseResult{
			Rebased:      true,
			HasConflicts: false,
			BaseSHA:      baseSHA,
			HeadSHA:      headSHA,
			AheadCount:   m.countAheadCommits(ctx, evalRoot, remote, baseRef, baseSHA, headSHA),
		}, nil
	}

	return m.inspectRebaseFailure(ctx, evalRoot, remote, baseSHA, contErr)
}

// AbortRebase 中止当前进行中的 rebase 并干净回滚工作树；若未处于 rebase 状态则幂等返回 nil。
func (m *Manager) AbortRebase(ctx context.Context, worktreePath string) error {
	evalRoot, err := validateWorktreeRoot(worktreePath)
	if err != nil {
		return err
	}
	inProgress, err := m.isRebaseInProgress(ctx, evalRoot, resolvedRemote{})
	if err != nil {
		return err
	}
	if !inProgress {
		return nil
	}
	_, err = m.runGit(ctx, gitExecOptions{dir: evalRoot}, "rebase", "--abort")
	return err
}

// CleanupStoryWorktree 幂等移除指定 Story 的 worktree、执行 prune 并清理本地特性分支引用。
func (m *Manager) CleanupStoryWorktree(ctx context.Context, cfg RepoConfig, storyID string) error {
	baseDir, err := m.resolveBaseDir()
	if err != nil {
		return err
	}
	unitID, err := validateSafeID("UnitID", cfg.UnitID)
	if err != nil {
		return err
	}
	safeStoryID, err := validateSafeID("storyID", storyID)
	if err != nil {
		return err
	}
	branch := StoryBranch(safeStoryID)

	barePath := m.bareRepoPath(baseDir, unitID)
	wtPath := m.worktreePath(baseDir, unitID, safeStoryID)

	unlock := m.lockByKey(evalPathBestEffort(barePath))
	defer unlock()

	remote, err := resolveRemote(cfg)
	if err != nil {
		return err
	}

	if isBareRepo(barePath) {
		_, _ = m.runGit(ctx, gitExecOptions{dir: barePath, remote: remote}, "worktree", "remove", "--force", "--force", wtPath)
		if err := os.RemoveAll(wtPath); err != nil {
			return fmt.Errorf("删除 worktree 残留目录失败: %w", err)
		}
		if _, err := m.runGit(ctx, gitExecOptions{dir: barePath, remote: remote}, "worktree", "prune"); err != nil {
			return err
		}
		if branch != "" {
			if _, refErr := m.runGit(ctx, gitExecOptions{dir: barePath, remote: remote}, "show-ref", "--verify", "--quiet", "refs/heads/"+branch); refErr == nil {
				if _, delErr := m.runGit(ctx, gitExecOptions{dir: barePath, remote: remote}, "branch", "-D", branch); delErr != nil {
					return delErr
				}
			}
		}
		return nil
	}

	// bare 仓尚未创建时，也确保工作树目录被幂等清理干净。
	if err := os.RemoveAll(wtPath); err != nil {
		return fmt.Errorf("删除 worktree 目录失败: %w", err)
	}
	return nil
}

// RemoveUnit 持单元级互斥锁彻底删除指定交付单元的全部 Story worktree 目录与本地 bare 仓，
// 并释放对应的 unitLocks 条目（#IL7NK9）。幂等安全：目录不存在时静默成功。
func (m *Manager) RemoveUnit(unitID string) error {
	if m == nil {
		return nil
	}
	baseDir, err := m.resolveBaseDir()
	if err != nil {
		return err
	}
	safeUnitID, err := validateSafeID("UnitID", unitID)
	if err != nil {
		return err
	}
	barePath := m.bareRepoPath(baseDir, safeUnitID)
	wtRoot := filepath.Join(baseDir, "worktrees", safeUnitID)
	lockKey := evalPathBestEffort(barePath)

	unlock := m.lockByKey(lockKey)
	var removeErr error
	if err := os.RemoveAll(wtRoot); err != nil {
		removeErr = fmt.Errorf("删除单元 worktrees 目录失败: %w", err)
	}
	if err := os.RemoveAll(barePath); err != nil && removeErr == nil {
		removeErr = fmt.Errorf("删除单元 bare 仓目录失败: %w", err)
	}
	unlock()

	m.mu.Lock()
	delete(m.unitLocks, lockKey)
	m.mu.Unlock()
	return removeErr
}

// ListActiveWorktrees 查询指定单元当前活跃的 Story worktree 清单。
func (m *Manager) ListActiveWorktrees(ctx context.Context, unitID string) ([]WorktreeInfo, error) {
	baseDir, err := m.resolveBaseDir()
	if err != nil {
		return nil, err
	}
	safeUnitID, err := validateSafeID("unitID", unitID)
	if err != nil {
		return nil, err
	}
	barePath := m.bareRepoPath(baseDir, safeUnitID)

	unlock := m.lockByKey(evalPathBestEffort(barePath))
	defer unlock()

	if !isBareRepo(barePath) {
		return nil, nil
	}

	out, err := m.runGit(ctx, gitExecOptions{dir: barePath}, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}

	result := parseWorktreeListPorcelain(out, safeUnitID)
	sort.Slice(result, func(i, j int) bool {
		if result[i].StoryID != result[j].StoryID {
			return result[i].StoryID < result[j].StoryID
		}
		return result[i].WorktreePath < result[j].WorktreePath
	})
	return result, nil
}

func parseWorktreeListPorcelain(raw, unitID string) []WorktreeInfo {
	var list []WorktreeInfo
	blocks := strings.Split(strings.TrimSpace(raw), "\n\n")
	for _, block := range blocks {
		block = strings.TrimSpace(block)
		if block == "" {
			continue
		}
		var (
			wtPath   string
			headSHA  string
			branch   string
			isBare   bool
			prunable bool
		)
		for _, line := range strings.Split(block, "\n") {
			line = strings.TrimSpace(line)
			switch {
			case strings.HasPrefix(line, "worktree "):
				wtPath = strings.TrimPrefix(line, "worktree ")
			case strings.HasPrefix(line, "HEAD "):
				headSHA = strings.TrimPrefix(line, "HEAD ")
			case strings.HasPrefix(line, "branch "):
				branch = strings.TrimPrefix(strings.TrimPrefix(line, "branch "), "refs/heads/")
			case line == "bare":
				isBare = true
			case strings.HasPrefix(line, "prunable"):
				prunable = true
			}
		}
		if isBare || prunable || wtPath == "" {
			continue
		}
		storyID := ""
		if strings.HasPrefix(branch, "i3/story/") {
			storyID = strings.TrimPrefix(branch, "i3/story/")
		} else {
			// Rebase 冲突导致游离 HEAD 时，回退从目录名还原 storyID。
			storyID = filepath.Base(wtPath)
		}
		list = append(list, WorktreeInfo{
			UnitID:       unitID,
			StoryID:      storyID,
			WorktreePath: evalPathBestEffort(wtPath),
			Branch:       branch,
			HeadSHA:      headSHA,
		})
	}
	return list
}

func (m *Manager) inspectRebaseFailure(ctx context.Context, evalRoot string, remote resolvedRemote, baseSHA string, rebaseErr error) (RebaseResult, error) {
	inProgress, checkErr := m.isRebaseInProgress(ctx, evalRoot, remote)
	if checkErr != nil || !inProgress {
		return RebaseResult{}, rebaseErr
	}
	conflicts, err := m.collectConflicts(ctx, evalRoot, remote)
	if err != nil {
		return RebaseResult{}, err
	}
	if len(conflicts) == 0 {
		// Rebase 因非冲突原因中断（例如脚本/空提交错误），透传脱敏错误。
		return RebaseResult{}, rebaseErr
	}
	return RebaseResult{
		Rebased:      false,
		HasConflicts: true,
		BaseSHA:      baseSHA,
		HeadSHA:      m.currentHeadSHA(ctx, evalRoot, remote),
		Conflicts:    conflicts,
	}, nil
}

func (m *Manager) collectConflicts(ctx context.Context, evalRoot string, remote resolvedRemote) ([]ConflictFile, error) {
	out, err := m.runGit(ctx, gitExecOptions{dir: evalRoot, remote: remote}, "diff", "--name-only", "--diff-filter=U", "-z")
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, entry := range strings.Split(out, "\x00") {
		if entry == "" {
			continue
		}
		paths = append(paths, entry)
	}
	sort.Strings(paths)

	conflicts := make([]ConflictFile, 0, len(paths))
	for _, rel := range paths {
		cleanRel, err := validateWorktreeRelPath(rel)
		if err != nil {
			continue
		}
		fullPath := filepath.Join(evalRoot, filepath.FromSlash(cleanRel))
		if !isWithinRoot(evalRoot, fullPath) {
			continue
		}
		data, readErr := os.ReadFile(fullPath)
		content := ""
		if readErr == nil {
			content = string(data)
		} else if !os.IsNotExist(readErr) {
			return nil, fmt.Errorf("读取冲突文件 %q 失败: %w", cleanRel, readErr)
		}
		conflicts = append(conflicts, ConflictFile{
			Path:    cleanRel,
			Content: content,
		})
	}
	return conflicts, nil
}

func (m *Manager) isRebaseInProgress(ctx context.Context, evalRoot string, remote resolvedRemote) (bool, error) {
	for _, marker := range []string{"rebase-merge", "rebase-apply"} {
		out, err := m.runGit(ctx, gitExecOptions{dir: evalRoot, remote: remote}, "rev-parse", "--git-path", marker)
		if err != nil {
			return false, err
		}
		p := strings.TrimSpace(out)
		if p == "" {
			continue
		}
		if !filepath.IsAbs(p) {
			p = filepath.Join(evalRoot, p)
		}
		if _, statErr := os.Stat(p); statErr == nil {
			return true, nil
		}
	}
	return false, nil
}

func (m *Manager) gitCommonDir(ctx context.Context, evalRoot string, remote resolvedRemote) (string, error) {
	out, err := m.runGit(ctx, gitExecOptions{dir: evalRoot, remote: remote}, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", err
	}
	p := strings.TrimSpace(out)
	if p == "" {
		return "", errors.New("无法定位工作树关联的共享仓库目录")
	}
	return evalPathBestEffort(p), nil
}

func (m *Manager) currentHeadSHA(ctx context.Context, evalRoot string, remote resolvedRemote) string {
	out, err := m.runGit(ctx, gitExecOptions{dir: evalRoot, remote: remote}, "rev-parse", "HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// countAheadCommits 计算当前 worktree HEAD 领先基线分支的提交数量（git rev-list --count <base>..HEAD）。
// 返回 0 表示特性分支与基线分支完全一致（无待合入差异）。
func (m *Manager) countAheadCommits(ctx context.Context, evalRoot string, remote resolvedRemote, baseRef, baseSHA, headSHA string) int {
	ref := strings.TrimSpace(baseRef)
	if ref == "" {
		ref = strings.TrimSpace(baseSHA)
	}
	if ref != "" {
		out, err := m.runGit(ctx, gitExecOptions{dir: evalRoot, remote: remote}, "rev-list", "--count", ref+"..HEAD")
		if err == nil {
			if n, convErr := strconv.Atoi(strings.TrimSpace(out)); convErr == nil && n >= 0 {
				return n
			}
		}
	}
	if strings.TrimSpace(baseSHA) != "" && strings.TrimSpace(headSHA) != "" {
		if strings.EqualFold(strings.TrimSpace(baseSHA), strings.TrimSpace(headSHA)) {
			return 0
		}
		return 1
	}
	return 0
}

// resolveWorktreeRemote 当调用方未显式传 cfg.RemoteURL 但传了 Token 时，
// 从工作树的 origin 地址推导出认证作用域，保证 push / fetch 均能正确注入临时认证头。
func (m *Manager) resolveWorktreeRemote(ctx context.Context, evalRoot string, cfg RepoConfig) (resolvedRemote, error) {
	if strings.TrimSpace(cfg.RemoteURL) != "" {
		return resolveRemote(cfg)
	}
	originURL, err := m.runGit(ctx, gitExecOptions{dir: evalRoot}, "remote", "get-url", "origin")
	if err != nil {
		return resolveRemote(cfg)
	}
	merged := cfg
	merged.RemoteURL = strings.TrimSpace(originURL)
	return resolveRemote(merged)
}
