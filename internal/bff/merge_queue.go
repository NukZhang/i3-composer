package bff

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zhangkun/i3-composer/internal/codegen"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/gitcred"
	"github.com/zhangkun/i3-composer/internal/gitwt"
	"github.com/zhangkun/i3-composer/internal/pipeline"
	"github.com/zhangkun/i3-composer/internal/scm"
	"github.com/zhangkun/i3-composer/internal/store"
)

const (
	// MergeModeAuto 表示测试/评审通过且 Rebase 无冲突后自动 Squash 合入主干并清理分支与 worktree。
	MergeModeAuto = "auto"
	// MergeModeManual 表示 PR/MR 就绪后停在 awaiting_approval，等待人工触发合入。
	MergeModeManual = "manual"

	MergeStatusRunning          = "running"
	MergeStatusReworking        = "reworking"
	MergeStatusQueued           = "queued"
	MergeStatusRebasing         = "rebasing"
	MergeStatusTesting          = "testing"
	MergeStatusAwaitingApproval = "awaiting_approval"
	MergeStatusMerging          = "merging"
	MergeStatusMerged           = "merged"
	MergeStatusConflict         = "conflict"
	MergeStatusFailed           = "failed"

	defaultMaxConflictAttempts = 2
)

// ErrMergeQueueConflict 表示合入队列在 Rebase 或 PR 合入阶段遇到未能自动消解的冲突，
// 队列条目已标记为 conflict 并保留冲突文件清单与 PR 链接等待人工介入。
var ErrMergeQueueConflict = errors.New("merge queue conflict")

// MergeQueueEntry 是对外暴露的单个 Story 串行合入队列状态（与前端契约严格对齐）。
type MergeQueueEntry struct {
	StoryID        string   `json:"storyId"`
	Branch         string   `json:"branch"`
	WorktreePath   string   `json:"worktreePath"`
	PRNumber       int      `json:"prNumber"`
	PRURL          string   `json:"prUrl"`
	Status         string   `json:"status"`
	MergeMode      string   `json:"mergeMode"`
	Conflicts      []string `json:"conflicts"`
	Attempts       int      `json:"attempts"`
	Error          string   `json:"error"`
	Detail         string   `json:"detail,omitempty"`
	MergeCommitSHA string   `json:"mergeCommitSha"`
	UpdatedAt      string   `json:"updatedAt"`
}

func cloneMergeQueueEntry(e MergeQueueEntry) MergeQueueEntry {
	cp := e
	if len(e.Conflicts) == 0 {
		cp.Conflicts = []string{}
	} else {
		cp.Conflicts = append([]string(nil), e.Conflicts...)
	}
	return cp
}

// normalizeMergeMode 校验并归一化合入模式（仅允许 auto / manual）。
func normalizeMergeMode(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case MergeModeAuto:
		return MergeModeAuto, true
	case MergeModeManual:
		return MergeModeManual, true
	default:
		return "", false
	}
}

// unitGitTarget 描述一个交付单元执行 worktree 与 PR 合入所需的完整 Git 与 SCM 凭据上下文。
type unitGitTarget struct {
	RepoConfig  gitwt.RepoConfig
	SCMRef      scm.Ref
	BaseBranch  string
	GiteeRepoID int64
	Managed     bool
}

// storyWorktreeOps 抽象 gitwt.Manager 能力，方便单测注入假实现或真实本地 bare 仓管理器。
type storyWorktreeOps interface {
	EnsureUnitRepo(ctx context.Context, cfg gitwt.RepoConfig) (string, error)
	PrepareStoryWorktree(ctx context.Context, cfg gitwt.RepoConfig, storyID string) (gitwt.WorktreeInfo, error)
	SyncFilesToWorktree(worktreePath string, files map[string]string) error
	ReadWorktreeFiles(worktreePath string) (map[string]string, error)
	CommitStoryWorktree(ctx context.Context, cfg gitwt.RepoConfig, worktreePath, message string) (gitwt.CommitResult, error)
	PushStoryBranch(ctx context.Context, cfg gitwt.RepoConfig, worktreePath, branch string, forceWithLease bool) error
	RebaseOntoBase(ctx context.Context, cfg gitwt.RepoConfig, worktreePath string) (gitwt.RebaseResult, error)
	ContinueRebase(ctx context.Context, cfg gitwt.RepoConfig, worktreePath string) (gitwt.RebaseResult, error)
	AbortRebase(ctx context.Context, worktreePath string) error
	CleanupStoryWorktree(ctx context.Context, cfg gitwt.RepoConfig, storyID string) error
}

// storySCMClient 抽象三平台 PR/MR 发起、查重、合并、关闭与分支删除原语。
type storySCMClient interface {
	CreateReview(ctx context.Context, req scm.ReviewRequest) (scm.Review, error)
	FindDeliveryReview(ctx context.Context, req scm.ReviewRequest, marker string) (*scm.Review, error)
	MergeReview(ctx context.Context, req scm.MergeReviewRequest) (scm.MergeResult, error)
	CloseReview(ctx context.Context, ref scm.ReviewRef) error
	DeleteBranch(ctx context.Context, ref scm.Ref, branch string) error
}

type defaultStorySCMClient struct {
	httpClient *http.Client
}

func (c defaultStorySCMClient) client() *http.Client {
	if c.httpClient != nil {
		return c.httpClient
	}
	return scmHTTPClient
}

func (c defaultStorySCMClient) CreateReview(ctx context.Context, req scm.ReviewRequest) (scm.Review, error) {
	return scm.CreateReview(ctx, c.client(), req)
}

func (c defaultStorySCMClient) FindDeliveryReview(ctx context.Context, req scm.ReviewRequest, marker string) (*scm.Review, error) {
	return scm.FindDeliveryReview(ctx, c.client(), req, marker)
}

func (c defaultStorySCMClient) MergeReview(ctx context.Context, req scm.MergeReviewRequest) (scm.MergeResult, error) {
	return scm.MergeReview(ctx, c.client(), req)
}

func (c defaultStorySCMClient) CloseReview(ctx context.Context, ref scm.ReviewRef) error {
	return scm.CloseReview(ctx, c.client(), ref)
}

func (c defaultStorySCMClient) DeleteBranch(ctx context.Context, ref scm.Ref, branch string) error {
	return scm.DeleteBranch(ctx, c.client(), ref, branch)
}

// ConflictResolveRequest 传递给冲突自动恢复回调的完整现场。
type ConflictResolveRequest struct {
	UnitID       string
	StoryID      string
	WorktreePath string
	Branch       string
	BaseBranch   string
	Conflicts    []gitwt.ConflictFile
	Attempt      int
}

// MainLedgerSyncRequest 描述 PR 合入主干后需要同步回单元账本的上下文。
type MainLedgerSyncRequest struct {
	UnitID         string
	StoryID        string
	Branch         string
	BaseBranch     string
	MergeCommitSHA string
	PRNumber       int
	PRURL          string
	Target         unitGitTarget
}

// MergeEnqueueRequest 描述将一个已完成开发的 Story 推入单元串行合入队列的输入。
type MergeEnqueueRequest struct {
	UnitID        string
	StoryID       string
	Title         string
	Branch        string
	WorktreePath  string
	CommitMessage string
	PRNumber      int
	PRURL         string
	MergeMode     string // 可选；为空时沿用单元当前合入模式
}

// MergeQueueDeps 聚合 Merge Queue 的全部可替换依赖，便于生产接线与确定性单测。
type MergeQueueDeps struct {
	DependencyLog    *store.Store
	Worktree         storyWorktreeOps
	SCM              storySCMClient
	ResolveRepo      func(ctx context.Context, unitID string) (unitGitTarget, bool, error)
	ConflictResolver func(ctx context.Context, req ConflictResolveRequest) error
	TestRunner       func(ctx context.Context, entry MergeQueueEntry) error
	SyncMainToLedger func(ctx context.Context, req MainLedgerSyncRequest) error
	OnMerged         func(ctx context.Context, unitID, storyID string, entry MergeQueueEntry) ([]string, error)
	OnStateChanged   func(unitID, eventType string, payload map[string]any)
	// BeginOpsRun 在 Merge Queue 执行合入操作（提交/Rebase/推送/创建或合入 PR/清理）期间
	// 归口 x-ops 申请并发槽位与登记活跃任务；若 x-ops 已停用则返回受控错误（#IL2BZ4）。
	BeginOpsRun         func(ctx context.Context, unitID, storyID, stage, detail string) (func(success bool, tokens int), error)
	MaxConflictAttempts int
	Now                 func() time.Time
}

type mergeEntryMeta struct {
	Title         string
	CommitMessage string
	HeadSHA       string
}

type unitMergeQueue struct {
	mu              sync.Mutex
	execMu          sync.Mutex // 每个交付单元唯一串行合入锁，确保同一单元同时仅有一个 Story 执行 Rebase/Merge
	mode            string
	order           []string
	entries         map[string]*MergeQueueEntry
	meta            map[string]*mergeEntryMeta
	completingStory string // 正在执行 MergeStatusMerged -> OnMerged 回调的 StoryID，防止并发对账抢先唤醒下游
}

func newUnitMergeQueue() *unitMergeQueue {
	return &unitMergeQueue{
		mode:    MergeModeAuto,
		order:   []string{},
		entries: map[string]*MergeQueueEntry{},
		meta:    map[string]*mergeEntryMeta{},
	}
}

// StoryMergeQueue 管理全部交付单元的串行 PR/MR 合入队列。
type StoryMergeQueue struct {
	mu    sync.Mutex
	units map[string]*unitMergeQueue
	deps  MergeQueueDeps
}

// NewStoryMergeQueue 构造一个可依赖注入的单元级串行 Merge Queue 引擎。
func NewStoryMergeQueue(deps MergeQueueDeps) *StoryMergeQueue {
	if deps.SCM == nil {
		deps.SCM = defaultStorySCMClient{}
	}
	if deps.MaxConflictAttempts <= 0 {
		deps.MaxConflictAttempts = defaultMaxConflictAttempts
	}
	if deps.Now == nil {
		deps.Now = func() time.Time { return time.Now().UTC() }
	}
	return &StoryMergeQueue{
		units: map[string]*unitMergeQueue{},
		deps:  deps,
	}
}

func (q *StoryMergeQueue) unitQueue(unitID string) *unitMergeQueue {
	q.mu.Lock()
	defer q.mu.Unlock()
	uq, ok := q.units[unitID]
	if !ok {
		uq = newUnitMergeQueue()
		q.units[unitID] = uq
	}
	return uq
}

func (q *StoryMergeQueue) nowStamp() string {
	return q.deps.Now().UTC().Format(time.RFC3339)
}

func (q *StoryMergeQueue) emitChange(unitID, eventType string, payload map[string]any) {
	if q.deps.OnStateChanged != nil {
		q.deps.OnStateChanged(unitID, eventType, payload)
	}
}

// CancelUnit 清空指定单元在内存中的串行合入队列状态，返回清理前的条目数（#IL7NK9）。
func (q *StoryMergeQueue) CancelUnit(unitID string) int {
	if q == nil || strings.TrimSpace(unitID) == "" {
		return 0
	}
	q.mu.Lock()
	uq, ok := q.units[unitID]
	delete(q.units, unitID)
	q.mu.Unlock()
	if !ok || uq == nil {
		return 0
	}
	uq.mu.Lock()
	n := len(uq.entries)
	uq.order = nil
	uq.entries = map[string]*MergeQueueEntry{}
	uq.meta = map[string]*mergeEntryMeta{}
	uq.completingStory = ""
	uq.mu.Unlock()
	return n
}

// WorktreeManager 返回底层本地 gitwt.Manager（若已配置），供单元彻底删除时持同一套互斥锁回收 bare 仓与 worktrees。
func (q *StoryMergeQueue) WorktreeManager() *gitwt.Manager {
	if q == nil {
		return nil
	}
	if mgr, ok := q.deps.Worktree.(*gitwt.Manager); ok {
		return mgr
	}
	return nil
}

// GetMergeMode 返回单元当前合入模式（默认 auto）。
func (q *StoryMergeQueue) GetMergeMode(unitID string) string {
	uq := q.unitQueue(unitID)
	uq.mu.Lock()
	defer uq.mu.Unlock()
	if uq.mode == "" {
		return MergeModeAuto
	}
	return uq.mode
}

// SetMergeMode 切换单元合入模式（auto / manual）。
func (q *StoryMergeQueue) SetMergeMode(unitID, mode string) (string, error) {
	norm, ok := normalizeMergeMode(mode)
	if !ok {
		return "", fmt.Errorf("%w：mergeMode 仅支持 auto 或 manual，收到 %q", errBadRequest, mode)
	}
	uq := q.unitQueue(unitID)
	uq.mu.Lock()
	uq.mode = norm
	uq.mu.Unlock()
	q.emitChange(unitID, "story.dag.updated", map[string]any{"unit": unitID, "mergeMode": norm})
	return norm, nil
}

// ListEntries 按入队顺序返回单元合入队列的只读快照。
func (q *StoryMergeQueue) ListEntries(unitID string) []MergeQueueEntry {
	uq := q.unitQueue(unitID)
	uq.mu.Lock()
	defer uq.mu.Unlock()
	out := make([]MergeQueueEntry, 0, len(uq.order))
	for _, id := range uq.order {
		if e := uq.entries[id]; e != nil {
			out = append(out, cloneMergeQueueEntry(*e))
		}
	}
	return out
}

// GetEntry 读取单个 Story 的合入队列快照。
func (q *StoryMergeQueue) GetEntry(unitID, storyID string) (MergeQueueEntry, bool) {
	uq := q.unitQueue(unitID)
	uq.mu.Lock()
	defer uq.mu.Unlock()
	e, ok := uq.entries[storyID]
	if !ok || e == nil {
		return MergeQueueEntry{}, false
	}
	return cloneMergeQueueEntry(*e), true
}

// IsCompleting 判断指定 Story 是否正处于已合入主干、正在同步执行 OnMerged 下游唤醒的临界窗口。
func (q *StoryMergeQueue) IsCompleting(unitID, storyID string) bool {
	uq := q.unitQueue(unitID)
	uq.mu.Lock()
	defer uq.mu.Unlock()
	return uq.completingStory != "" && uq.completingStory == storyID
}

// MergeTrackRequest 描述 Story 刚启动交付流水线时的实时追踪条目信息。
type MergeTrackRequest struct {
	UnitID       string
	StoryID      string
	Title        string
	Branch       string
	WorktreePath string
	Error        string
}

// TrackRunning 在 Story 启动交付工作流后立即登记或更新一条 running 追踪条目，
// 让前端实时可见独立 Worktree 分支或降级原因，避免「批次在跑却 0 条追踪记录」的黑盒体验。
func (q *StoryMergeQueue) TrackRunning(req MergeTrackRequest) MergeQueueEntry {
	unitID := strings.TrimSpace(req.UnitID)
	storyID := strings.TrimSpace(req.StoryID)
	if unitID == "" || storyID == "" {
		return MergeQueueEntry{}
	}
	uq := q.unitQueue(unitID)
	uq.mu.Lock()
	mode := uq.mode
	if mode == "" {
		mode = MergeModeAuto
	}
	existing, exists := uq.entries[storyID]
	if exists && existing != nil && existing.Status == MergeStatusMerged {
		cp := cloneMergeQueueEntry(*existing)
		uq.mu.Unlock()
		return cp
	}
	if !exists || existing == nil {
		existing = &MergeQueueEntry{
			StoryID:   storyID,
			Conflicts: []string{},
		}
		uq.entries[storyID] = existing
		uq.order = append(uq.order, storyID)
	}
	existing.Branch = strings.TrimSpace(req.Branch)
	existing.WorktreePath = strings.TrimSpace(req.WorktreePath)
	existing.Status = MergeStatusRunning
	existing.MergeMode = mode
	existing.Conflicts = []string{}
	existing.Error = strings.TrimSpace(req.Error)
	existing.UpdatedAt = q.nowStamp()

	meta := uq.meta[storyID]
	if meta == nil {
		meta = &mergeEntryMeta{}
		uq.meta[storyID] = meta
	}
	if strings.TrimSpace(req.Title) != "" {
		meta.Title = strings.TrimSpace(req.Title)
	}
	cp := cloneMergeQueueEntry(*existing)
	uq.mu.Unlock()

	q.emitChange(unitID, "story.dag.updated", map[string]any{
		"unit": unitID, "storyId": storyID, "status": cp.Status,
	})
	return cp
}

// MarkReworking 当 Story 因 AI 代码评审未通过进入无人干预自动修复闭环时，
// 将合入队列追踪条目更新为 reworking 并展示当前自动修复轮次提示，保留其槽位与 worktree（#IL2AG0）。
func (q *StoryMergeQueue) MarkReworking(unitID, storyID, note string) (MergeQueueEntry, bool) {
	unitID = strings.TrimSpace(unitID)
	storyID = strings.TrimSpace(storyID)
	note = strings.TrimSpace(note)
	if unitID == "" || storyID == "" {
		return MergeQueueEntry{}, false
	}
	uq := q.unitQueue(unitID)
	uq.mu.Lock()
	e := uq.entries[storyID]
	if e == nil || (e.Status != MergeStatusRunning && e.Status != MergeStatusReworking) {
		uq.mu.Unlock()
		return MergeQueueEntry{}, false
	}
	if e.Status == MergeStatusReworking && e.Error == note {
		cp := cloneMergeQueueEntry(*e)
		uq.mu.Unlock()
		return cp, false
	}
	e.Status = MergeStatusReworking
	e.Error = note
	e.UpdatedAt = q.nowStamp()
	cp := cloneMergeQueueEntry(*e)
	uq.mu.Unlock()

	q.emitChange(unitID, "story.dag.updated", map[string]any{
		"unit": unitID, "storyId": storyID, "status": cp.Status,
	})
	return cp, true
}

// MarkRunningFailed 当运行中或自动修复中的 Story 最终受阻或失败时，将追踪条目更新为 failed 并附摘要。
func (q *StoryMergeQueue) MarkRunningFailed(unitID, storyID, reason string) (MergeQueueEntry, bool) {
	unitID = strings.TrimSpace(unitID)
	storyID = strings.TrimSpace(storyID)
	if unitID == "" || storyID == "" {
		return MergeQueueEntry{}, false
	}
	uq := q.unitQueue(unitID)
	uq.mu.Lock()
	e := uq.entries[storyID]
	if e == nil || (e.Status != MergeStatusRunning && e.Status != MergeStatusReworking) {
		uq.mu.Unlock()
		return MergeQueueEntry{}, false
	}
	e.Status = MergeStatusFailed
	e.Error = strings.TrimSpace(reason)
	e.UpdatedAt = q.nowStamp()
	cp := cloneMergeQueueEntry(*e)
	uq.mu.Unlock()

	q.emitChange(unitID, "story.dag.updated", map[string]any{
		"unit": unitID, "storyId": storyID, "status": cp.Status,
	})
	return cp, true
}

// isStaleNonPRFailedEntry 判断合入队列条目是否为无有效 PR/冲突的旧 failed 追踪记录
// （例如非 GitLab 降级直跑或交付阶段阻断产生的失败记录），单条重跑发起或重跑通过后可安全清理。
func isStaleNonPRFailedEntry(e MergeQueueEntry) bool {
	return e.Status == MergeStatusFailed &&
		e.PRNumber <= 0 &&
		strings.TrimSpace(e.PRURL) == "" &&
		len(e.Conflicts) == 0
}

// hasPendingMergePR 判断 Merge Queue 中是否存在尚未合入的有效 PR、待人工审批或冲突现场。
func hasPendingMergePR(e MergeQueueEntry, exists bool) bool {
	if !exists {
		return false
	}
	switch e.Status {
	case MergeStatusQueued, MergeStatusRebasing, MergeStatusTesting,
		MergeStatusAwaitingApproval, MergeStatusMerging, MergeStatusConflict:
		return true
	case MergeStatusFailed:
		return e.PRNumber > 0 || strings.TrimSpace(e.PRURL) != "" || len(e.Conflicts) > 0
	default:
		return false
	}
}

// RemoveRunning 移除未绑定仓库且已完成交付的临时 running/reworking 追踪条目，避免完成后长期显示为进行中。
func (q *StoryMergeQueue) RemoveRunning(unitID, storyID string) bool {
	unitID = strings.TrimSpace(unitID)
	storyID = strings.TrimSpace(storyID)
	if unitID == "" || storyID == "" {
		return false
	}
	uq := q.unitQueue(unitID)
	uq.mu.Lock()
	e := uq.entries[storyID]
	if e == nil || (e.Status != MergeStatusRunning && e.Status != MergeStatusReworking) {
		uq.mu.Unlock()
		return false
	}
	delete(uq.entries, storyID)
	outOrder := make([]string, 0, len(uq.order))
	for _, id := range uq.order {
		if id != storyID {
			outOrder = append(outOrder, id)
		}
	}
	uq.order = outOrder
	uq.mu.Unlock()
	return true
}

// RemoveStaleFailed 清理无有效 PR/冲突的过期 failed 追踪条目（例如阻断后单条重跑发起或重跑通过），
// 避免页面继续残留红色「合入失败」徽标；携带有效 PR 或冲突现场的条目绝不误删。
func (q *StoryMergeQueue) RemoveStaleFailed(unitID, storyID string) bool {
	unitID = strings.TrimSpace(unitID)
	storyID = strings.TrimSpace(storyID)
	if unitID == "" || storyID == "" {
		return false
	}
	uq := q.unitQueue(unitID)
	uq.mu.Lock()
	e := uq.entries[storyID]
	if e == nil || !isStaleNonPRFailedEntry(*e) {
		uq.mu.Unlock()
		return false
	}
	delete(uq.entries, storyID)
	outOrder := make([]string, 0, len(uq.order))
	for _, id := range uq.order {
		if id != storyID {
			outOrder = append(outOrder, id)
		}
	}
	uq.order = outOrder
	uq.mu.Unlock()

	q.emitChange(unitID, "story.dag.updated", map[string]any{
		"unit": unitID, "storyId": storyID, "clearedStaleFailed": true,
	})
	return true
}

// TryClaimAutoEnqueue 原子检查并认领一次自动合入入队：
// 仅当条目不存在或处于 running / reworking 状态时转为 queued 并返回 claimed=true；
// 若已处于 queued/rebasing/testing/awaiting_approval/merging/merged/conflict/failed 则直接返回 claimed=false，
// 防止并发事件或页面刷新重复发起 PR 合入。
func (q *StoryMergeQueue) TryClaimAutoEnqueue(req MergeEnqueueRequest) (MergeQueueEntry, bool, error) {
	unitID := strings.TrimSpace(req.UnitID)
	storyID := strings.TrimSpace(req.StoryID)
	if unitID == "" || storyID == "" {
		return MergeQueueEntry{}, false, fmt.Errorf("%w：unitId 和 storyId 不能为空", errBadRequest)
	}
	branch := strings.TrimSpace(req.Branch)
	if branch == "" {
		branch = gitwt.StoryBranch(storyID)
	}

	uq := q.unitQueue(unitID)
	uq.mu.Lock()
	mode := uq.mode
	if mode == "" {
		mode = MergeModeAuto
	}
	if strings.TrimSpace(req.MergeMode) != "" {
		norm, ok := normalizeMergeMode(req.MergeMode)
		if !ok {
			uq.mu.Unlock()
			return MergeQueueEntry{}, false, fmt.Errorf("%w：mergeMode 仅支持 auto 或 manual", errBadRequest)
		}
		mode = norm
	}

	existing, exists := uq.entries[storyID]
	if exists && existing != nil && existing.Status != MergeStatusRunning && existing.Status != MergeStatusReworking {
		cp := cloneMergeQueueEntry(*existing)
		uq.mu.Unlock()
		return cp, false, nil
	}

	if !exists || existing == nil {
		existing = &MergeQueueEntry{
			StoryID:   storyID,
			Branch:    branch,
			Conflicts: []string{},
		}
		uq.entries[storyID] = existing
		uq.order = append(uq.order, storyID)
	}
	if branch != "" {
		existing.Branch = branch
	}
	if strings.TrimSpace(req.WorktreePath) != "" {
		existing.WorktreePath = strings.TrimSpace(req.WorktreePath)
	}
	if req.PRNumber > 0 {
		existing.PRNumber = req.PRNumber
	}
	if strings.TrimSpace(req.PRURL) != "" {
		existing.PRURL = strings.TrimSpace(req.PRURL)
	}
	existing.Status = MergeStatusQueued
	existing.MergeMode = mode
	existing.Conflicts = []string{}
	existing.Error = ""
	existing.UpdatedAt = q.nowStamp()

	meta := uq.meta[storyID]
	if meta == nil {
		meta = &mergeEntryMeta{}
		uq.meta[storyID] = meta
	}
	if strings.TrimSpace(req.Title) != "" {
		meta.Title = strings.TrimSpace(req.Title)
	}
	if strings.TrimSpace(req.CommitMessage) != "" {
		meta.CommitMessage = strings.TrimSpace(req.CommitMessage)
	}
	cp := cloneMergeQueueEntry(*existing)
	uq.mu.Unlock()

	q.emitChange(unitID, "story.dag.updated", map[string]any{
		"unit": unitID, "storyId": storyID, "status": cp.Status,
	})
	return cp, true, nil
}

// ProcessStory 在单元串行合入锁保护下执行单个已入队 Story 的完整合入流程。
func (q *StoryMergeQueue) ProcessStory(ctx context.Context, unitID, storyID string) (MergeQueueEntry, []string, error) {
	unitID = strings.TrimSpace(unitID)
	storyID = strings.TrimSpace(storyID)
	uq := q.unitQueue(unitID)
	uq.execMu.Lock()
	defer uq.execMu.Unlock()
	return q.processStoryLocked(ctx, unitID, storyID, false)
}

// Enqueue 将一个 Story 推入指定单元的串行合入队列（状态置为 queued）。
func (q *StoryMergeQueue) Enqueue(req MergeEnqueueRequest) (MergeQueueEntry, error) {
	unitID := strings.TrimSpace(req.UnitID)
	storyID := strings.TrimSpace(req.StoryID)
	if unitID == "" || storyID == "" {
		return MergeQueueEntry{}, fmt.Errorf("%w：unitId 和 storyId 不能为空", errBadRequest)
	}
	branch := strings.TrimSpace(req.Branch)
	if branch == "" {
		branch = gitwt.StoryBranch(storyID)
	}

	uq := q.unitQueue(unitID)
	uq.mu.Lock()
	mode := uq.mode
	if mode == "" {
		mode = MergeModeAuto
	}
	if strings.TrimSpace(req.MergeMode) != "" {
		norm, ok := normalizeMergeMode(req.MergeMode)
		if !ok {
			uq.mu.Unlock()
			return MergeQueueEntry{}, fmt.Errorf("%w：mergeMode 仅支持 auto 或 manual", errBadRequest)
		}
		mode = norm
	}

	existing, exists := uq.entries[storyID]
	if exists && existing != nil && existing.Status == MergeStatusMerged {
		cp := cloneMergeQueueEntry(*existing)
		uq.mu.Unlock()
		return cp, nil
	}

	now := q.nowStamp()
	if !exists || existing == nil {
		existing = &MergeQueueEntry{
			StoryID:   storyID,
			Branch:    branch,
			Conflicts: []string{},
		}
		uq.entries[storyID] = existing
		uq.order = append(uq.order, storyID)
	}
	existing.Branch = branch
	if strings.TrimSpace(req.WorktreePath) != "" {
		existing.WorktreePath = strings.TrimSpace(req.WorktreePath)
	}
	if req.PRNumber > 0 {
		existing.PRNumber = req.PRNumber
	}
	if strings.TrimSpace(req.PRURL) != "" {
		existing.PRURL = strings.TrimSpace(req.PRURL)
	}
	existing.Status = MergeStatusQueued
	existing.MergeMode = mode
	existing.Conflicts = []string{}
	existing.Error = ""
	existing.UpdatedAt = now

	meta := uq.meta[storyID]
	if meta == nil {
		meta = &mergeEntryMeta{}
		uq.meta[storyID] = meta
	}
	if strings.TrimSpace(req.Title) != "" {
		meta.Title = strings.TrimSpace(req.Title)
	}
	if strings.TrimSpace(req.CommitMessage) != "" {
		meta.CommitMessage = strings.TrimSpace(req.CommitMessage)
	}
	cp := cloneMergeQueueEntry(*existing)
	uq.mu.Unlock()

	q.emitChange(unitID, "story.dag.updated", map[string]any{
		"unit": unitID, "storyId": storyID, "status": cp.Status,
	})
	return cp, nil
}

// EnqueueAndProcess 将 Story 入队并按单元串行顺序处理合入队列。
func (q *StoryMergeQueue) EnqueueAndProcess(ctx context.Context, req MergeEnqueueRequest) (MergeQueueEntry, []string, error) {
	if _, err := q.Enqueue(req); err != nil {
		return MergeQueueEntry{}, []string{}, err
	}
	uq := q.unitQueue(strings.TrimSpace(req.UnitID))
	uq.execMu.Lock()
	defer uq.execMu.Unlock()
	return q.processStoryLocked(ctx, strings.TrimSpace(req.UnitID), strings.TrimSpace(req.StoryID), false)
}

// ProcessQueue 串行消费指定单元全部处于 queued 状态的队列条目（严格按 FIFO 顺序，同一时刻仅合入一个 Story）。
func (q *StoryMergeQueue) ProcessQueue(ctx context.Context, unitID string) ([]MergeQueueEntry, []string, error) {
	unitID = strings.TrimSpace(unitID)
	uq := q.unitQueue(unitID)
	uq.execMu.Lock()
	defer uq.execMu.Unlock()

	uq.mu.Lock()
	var queued []string
	for _, id := range uq.order {
		if e := uq.entries[id]; e != nil && e.Status == MergeStatusQueued {
			queued = append(queued, id)
		}
	}
	uq.mu.Unlock()

	processed := make([]MergeQueueEntry, 0, len(queued))
	unblocked := make([]string, 0)
	seenUnblocked := make(map[string]struct{})
	var firstErr error
	for _, storyID := range queued {
		entry, woke, err := q.processStoryLocked(ctx, unitID, storyID, false)
		processed = append(processed, entry)
		for _, uid := range woke {
			if _, dup := seenUnblocked[uid]; !dup {
				seenUnblocked[uid] = struct{}{}
				unblocked = append(unblocked, uid)
			}
		}
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return processed, unblocked, firstErr
}

// ManualMerge 响应人工点击合入（awaiting_approval）或冲突修复后重试：
// 严格执行 RebaseOntoBase -> Push -> Test -> MergeReview(squash) -> DeleteBranch -> CleanupStoryWorktree -> SyncMainToLedger -> 唤醒下游 Story。
func (q *StoryMergeQueue) ManualMerge(ctx context.Context, unitID, storyID string) (MergeQueueEntry, []string, error) {
	unitID = strings.TrimSpace(unitID)
	storyID = strings.TrimSpace(storyID)
	uq := q.unitQueue(unitID)
	uq.execMu.Lock()
	defer uq.execMu.Unlock()

	uq.mu.Lock()
	e, ok := uq.entries[storyID]
	if !ok || e == nil {
		uq.mu.Unlock()
		return MergeQueueEntry{}, []string{}, fmt.Errorf("%w：单元 %s 合入队列中不存在工作项 %s", errNotFound, unitID, storyID)
	}
	if e.Status == MergeStatusMerged {
		cp := cloneMergeQueueEntry(*e)
		uq.mu.Unlock()
		return cp, []string{}, nil
	}
	// 人工重新触发时重置冲突尝试计数与旧错误，以便重新完整执行 Rebase 与合入。
	e.Attempts = 0
	e.Error = ""
	e.Conflicts = []string{}
	e.UpdatedAt = q.nowStamp()
	uq.mu.Unlock()

	return q.processStoryLocked(ctx, unitID, storyID, true)
}

func (q *StoryMergeQueue) updateEntry(unitID, storyID string, fn func(e *MergeQueueEntry)) MergeQueueEntry {
	uq := q.unitQueue(unitID)
	uq.mu.Lock()
	e := uq.entries[storyID]
	if e != nil {
		fn(e)
		if e.Conflicts == nil {
			e.Conflicts = []string{}
		}
		e.UpdatedAt = q.nowStamp()
	}
	var cp MergeQueueEntry
	if e != nil {
		cp = cloneMergeQueueEntry(*e)
	}
	uq.mu.Unlock()

	q.emitChange(unitID, "story.dag.updated", map[string]any{
		"unit": unitID, "storyId": storyID, "status": cp.Status,
	})
	return cp
}

func (q *StoryMergeQueue) processStoryLocked(ctx context.Context, unitID, storyID string, forceMerge bool) (MergeQueueEntry, []string, error) {
	uq := q.unitQueue(unitID)
	uq.mu.Lock()
	e := uq.entries[storyID]
	if e == nil {
		uq.mu.Unlock()
		return MergeQueueEntry{}, []string{}, fmt.Errorf("%w：合入队列条目 %s 不存在", errNotFound, storyID)
	}
	entry := cloneMergeQueueEntry(*e)
	metaCopy := mergeEntryMeta{}
	if m := uq.meta[storyID]; m != nil {
		metaCopy = *m
	}
	unitMode := uq.mode
	if unitMode == "" {
		unitMode = MergeModeAuto
	}
	uq.mu.Unlock()

	effectiveMode := entry.MergeMode
	if effectiveMode == "" {
		effectiveMode = unitMode
	}

	fail := func(err error) (MergeQueueEntry, []string, error) {
		updated := q.updateEntry(unitID, storyID, func(cur *MergeQueueEntry) {
			cur.Status = MergeStatusFailed
			cur.Error = err.Error()
		})
		return updated, []string{}, err
	}

	branch := strings.TrimSpace(entry.Branch)
	if branch == "" {
		branch = gitwt.StoryBranch(storyID)
	}

	// Merge Queue 合入动作归口 x-ops；若内部触发 AI 冲突修复则独立申请 x-fe 槽位，二者互不嵌套无死锁（#IL2BZ4）。
	finishOps := func(bool, int) {}
	opsOK := false
	if q.deps.BeginOpsRun != nil {
		detail := fmt.Sprintf("合入 %s（%s）", storyID, branch)
		if strings.TrimSpace(metaCopy.Title) != "" {
			detail = fmt.Sprintf("合入 %s：%s", storyID, metaCopy.Title)
		}
		fn, opsErr := q.deps.BeginOpsRun(ctx, unitID, storyID, "Merge Queue 合入", detail)
		if opsErr != nil {
			return fail(opsErr)
		}
		if fn != nil {
			finishOps = fn
		}
		defer func() { finishOps(opsOK, 0) }()
	}

	if q.deps.ResolveRepo == nil {
		return fail(errors.New("未配置仓库解析器，无法执行合入"))
	}
	target, bound, err := q.deps.ResolveRepo(ctx, unitID)
	if err != nil {
		return fail(fmt.Errorf("解析单元仓库配置失败：%w", err))
	}
	if !bound {
		return fail(errors.New("单元尚未绑定 Git 仓库，无法执行 PR 合入"))
	}
	baseBranch := strings.TrimSpace(target.BaseBranch)
	if baseBranch == "" {
		baseBranch = strings.TrimSpace(target.RepoConfig.BaseBranch)
	}
	if baseBranch == "" {
		baseBranch = "main"
	}
	target.BaseBranch = baseBranch
	target.RepoConfig.BaseBranch = baseBranch

	worktreePath := strings.TrimSpace(entry.WorktreePath)
	headSHA := metaCopy.HeadSHA

	// 若历史条目中残留了内网假域名 PRURL（如 gitlab.test），借当前仓库 BaseURL 顺手修正。
	if entry.PRURL != "" && strings.EqualFold(target.SCMRef.Provider, "gitlab") {
		if normalized := scm.NormalizeReviewURL(entry.PRURL, target.SCMRef.BaseURL); normalized != entry.PRURL {
			entry = q.updateEntry(unitID, storyID, func(cur *MergeQueueEntry) {
				cur.PRURL = normalized
			})
		}
	}

	// 1. Worktree 本地提交未暂存变更（允许手动修复冲突后无新提交也幂等继续）。
	// 不再在 Rebase 之前无条件推分支和开 PR，避免分支与 main 0-diff 时开出空 PR 触发 GitLab 405（#IL2BP8）。
	if worktreePath != "" && q.deps.Worktree != nil {
		commitMsg := metaCopy.CommitMessage
		if commitMsg == "" {
			if metaCopy.Title != "" {
				commitMsg = fmt.Sprintf("feat(%s): %s (%s)", unitID, metaCopy.Title, storyID)
			} else {
				commitMsg = fmt.Sprintf("feat(%s): deliver %s", unitID, storyID)
			}
		}
		commitRes, err := q.deps.Worktree.CommitStoryWorktree(ctx, target.RepoConfig, worktreePath, commitMsg)
		if err != nil {
			return fail(fmt.Errorf("提交 Story worktree 失败：%w", err))
		}
		if strings.TrimSpace(commitRes.SHA) != "" {
			headSHA = strings.TrimSpace(commitRes.SHA)
		}
	}

	// 2. RebaseOntoBase（含 0-diff 提前幂等收敛与最多 2 次冲突自动恢复）-> 推送分支 -> 创建/复用 PR -> 测试门禁 -> 按模式合入。
	maxAttempts := q.deps.MaxConflictAttempts
	if maxAttempts <= 0 {
		maxAttempts = defaultMaxConflictAttempts
	}

	var mergeRes scm.MergeResult
	for mergeRound := 0; mergeRound <= maxAttempts; mergeRound++ {
		if worktreePath != "" && q.deps.Worktree != nil {
			rebaseRes, conflictErr := q.rebaseWithAutoRecovery(ctx, unitID, storyID, branch, baseBranch, worktreePath, target.RepoConfig, maxAttempts)
			if conflictErr != nil {
				// Rebase 发生真实冲突（必然存在差异）且尚未建 PR 时，推送当前分支并补建 PR 链接，便于人工在远端查看与处理。
				if errors.Is(conflictErr, ErrMergeQueueConflict) && (entry.PRNumber == 0 || entry.PRURL == "") {
					if pushErr := q.pushStoryBranchWithFallback(ctx, target.RepoConfig, worktreePath, branch, false); pushErr != nil {
						slog.Warn("merge-queue 冲突阻断时补推分支失败", "unit", unitID, "story", storyID, "branch", branch, "err", pushErr)
					} else if prNum, prURL, prErr := q.ensureStoryReview(ctx, unitID, storyID, metaCopy.Title, branch, baseBranch, headSHA, target); prErr != nil {
						slog.Warn("merge-queue 冲突阻断时补建 PR 失败", "unit", unitID, "story", storyID, "branch", branch, "err", prErr)
					} else {
						entry = q.updateEntry(unitID, storyID, func(cur *MergeQueueEntry) {
							cur.Branch = branch
							cur.PRNumber = prNum
							cur.PRURL = prURL
						})
					}
				}
				latest, _ := q.GetEntry(unitID, storyID)
				return latest, []string{}, conflictErr
			}
			if sha := strings.TrimSpace(rebaseRes.HeadSHA); sha != "" {
				headSHA = sha
			}

			// Rebase 无冲突且 AheadCount == 0（HEAD 与 origin/<base> 完全一致）：
			// 变更已全部同步在目标分支中，跳过开空 PR 与合入，关闭遗留空 PR 并直接幂等收敛为 merged（#IL2BP8）。
			if isZeroDiffRebase(rebaseRes) {
				if entry.PRNumber > 0 {
					if closeErr := q.deps.SCM.CloseReview(ctx, scm.ReviewRef{
						Ref:         target.SCMRef,
						Number:      strconv.Itoa(entry.PRNumber),
						GiteeRepoID: target.GiteeRepoID,
					}); closeErr != nil {
						slog.Warn("merge-queue 0-diff 收敛关闭遗留空 PR 失败（继续收口）",
							"unit", unitID, "story", storyID, "pr", entry.PRNumber, "err", closeErr)
					}
				}
				convergeSHA := strings.TrimSpace(rebaseRes.HeadSHA)
				if convergeSHA == "" {
					convergeSHA = strings.TrimSpace(rebaseRes.BaseSHA)
				}
				if convergeSHA == "" {
					convergeSHA = headSHA
				}
				slog.Info("merge-queue 检测到 Rebase 后 0-diff，变更已与目标分支同步一致，跳过开 PR 并直接幂等收敛",
					"unit", unitID, "story", storyID, "branch", branch, "base", baseBranch, "sha", convergeSHA)
				mergeRes = scm.MergeResult{
					Merged:         true,
					AlreadyMerged:  true,
					MergeCommitSHA: convergeSHA,
					Detail:         "变更已与 main 同步一致",
				}
				break
			}

			// 无文本冲突也可能出现相同版本号。校验完成前禁止推送。
			if _, e := os.Stat(filepath.Join(worktreePath, migrationLock)); e == nil && rebaseRes.BaseSHA != "" {
				if e = reconcileStoryMigrations(ctx, worktreePath, rebaseRes.BaseSHA, nil); e != nil {
					return fail(e)
				}
				files, e := q.deps.Worktree.ReadWorktreeFiles(worktreePath)
				if e != nil {
					return fail(e)
				}
				if _, e = pipeline.TestStoryWorkspace(ctx, "", files, q.deps.DependencyLog); e != nil {
					return fail(fmt.Errorf("迁移合入复验失败：%w", e))
				}
				commit, e := q.deps.Worktree.CommitStoryWorktree(ctx, target.RepoConfig, worktreePath, "同步 Flyway 版本与生成回执")
				if e != nil {
					return fail(e)
				}
				if commit.SHA != "" {
					headSHA = commit.SHA
				}
			}
			if err := q.pushStoryBranchWithFallback(ctx, target.RepoConfig, worktreePath, branch, true); err != nil {
				return fail(fmt.Errorf("Rebase 后推送特性分支 %s 失败：%w", branch, err))
			}
		}

		// 3. 创建或复用 PR/MR（仅在确认存在非空差异或无 worktree 直接操作远端 PR 时执行）。
		if entry.PRNumber == 0 || entry.PRURL == "" {
			prNum, prURL, err := q.ensureStoryReview(ctx, unitID, storyID, metaCopy.Title, branch, baseBranch, headSHA, target)
			if err != nil {
				return fail(fmt.Errorf("创建或查重 PR/MR 失败：%w", err))
			}
			entry = q.updateEntry(unitID, storyID, func(cur *MergeQueueEntry) {
				cur.Branch = branch
				cur.PRNumber = prNum
				cur.PRURL = prURL
			})
		}

		// 4. 测试验证阶段。
		entry = q.updateEntry(unitID, storyID, func(cur *MergeQueueEntry) {
			cur.Status = MergeStatusTesting
			cur.Conflicts = []string{}
			cur.Error = ""
		})
		if q.deps.TestRunner != nil {
			if err := q.deps.TestRunner(ctx, entry); err != nil {
				return fail(fmt.Errorf("合入前验证未通过：%w", err))
			}
		}

		// 5. manual 模式且非人工触发时停在 awaiting_approval 等待人工点击合入。
		if !forceMerge && effectiveMode == MergeModeManual {
			updated := q.updateEntry(unitID, storyID, func(cur *MergeQueueEntry) {
				cur.Status = MergeStatusAwaitingApproval
				cur.MergeMode = MergeModeManual
				cur.Conflicts = []string{}
				cur.Error = ""
			})
			opsOK = true
			return updated, []string{}, nil
		}

		// 6. 执行 PR/MR Squash 合入 main。
		entry = q.updateEntry(unitID, storyID, func(cur *MergeQueueEntry) {
			cur.Status = MergeStatusMerging
			cur.Error = ""
		})
		commitTitle := fmt.Sprintf("%s: %s", storyID, metaCopy.Title)
		if strings.TrimSpace(metaCopy.Title) == "" {
			commitTitle = fmt.Sprintf("deliver %s (%s)", storyID, unitID)
		}
		res, mErr := q.deps.SCM.MergeReview(ctx, scm.MergeReviewRequest{
			Ref: scm.ReviewRef{
				Ref:         target.SCMRef,
				Number:      strconv.Itoa(entry.PRNumber),
				GiteeRepoID: target.GiteeRepoID,
			},
			Method:             "squash",
			CommitTitle:        commitTitle,
			ExpectedHeadSHA:    headSHA,
			RemoveSourceBranch: true,
			AutoApproveGitee:   target.SCMRef.Provider == gitcred.GiteeProvider,
		})
		if mErr == nil {
			mergeRes = res
			break
		}
		if errors.Is(mErr, scm.ErrMergeConflict) {
			if worktreePath != "" && q.deps.Worktree != nil && mergeRound < maxAttempts {
				continue
			}
			updated := q.updateEntry(unitID, storyID, func(cur *MergeQueueEntry) {
				cur.Status = MergeStatusConflict
				cur.Error = fmt.Sprintf("PR #%d 存在合入冲突，请修复后重试：%v", cur.PRNumber, mErr)
			})
			return updated, []string{}, fmt.Errorf("%w: %v", ErrMergeQueueConflict, mErr)
		}
		return fail(fmt.Errorf("合并 PR #%d 失败：%w", entry.PRNumber, mErr))
	}

	// 7. 清理远端特性分支与本地 Story worktree（幂等、尽力而为不阻断已发生的合入事实）。
	if err := q.deps.SCM.DeleteBranch(ctx, target.SCMRef, branch); err != nil {
		slog.Warn("merge-queue 删除远端特性分支失败（已合入主干）", "unit", unitID, "story", storyID, "branch", branch, "err", err)
	}
	if q.deps.Worktree != nil {
		if err := q.deps.Worktree.CleanupStoryWorktree(ctx, target.RepoConfig, storyID); err != nil {
			slog.Warn("merge-queue 清理本地 worktree 失败（已合入主干）", "unit", unitID, "story", storyID, "err", err)
		}
	}

	// 8. 回流最新 main 到单元账本。
	if q.deps.SyncMainToLedger != nil {
		if err := q.deps.SyncMainToLedger(ctx, MainLedgerSyncRequest{
			UnitID:         unitID,
			StoryID:        storyID,
			Branch:         branch,
			BaseBranch:     baseBranch,
			MergeCommitSHA: mergeRes.MergeCommitSHA,
			PRNumber:       entry.PRNumber,
			PRURL:          entry.PRURL,
			Target:         target,
		}); err != nil {
			slog.Warn("merge-queue 同步 main 回账本失败", "unit", unitID, "story", storyID, "err", err)
		}
	}

	// 9. 标记队列条目 merged 并唤醒下游依赖已满足的 Story。
	// 在置为 merged 到 OnMerged 完成之间标记 completingStory，避免异步对账抢先唤醒下游导致 unblocked 丢失。
	uq.mu.Lock()
	uq.completingStory = storyID
	uq.mu.Unlock()
	defer func() {
		uq.mu.Lock()
		if uq.completingStory == storyID {
			uq.completingStory = ""
		}
		uq.mu.Unlock()
	}()

	mergedEntry := q.updateEntry(unitID, storyID, func(cur *MergeQueueEntry) {
		cur.Status = MergeStatusMerged
		cur.Conflicts = []string{}
		cur.Error = ""
		cur.Detail = strings.TrimSpace(mergeRes.Detail)
		cur.MergeCommitSHA = mergeRes.MergeCommitSHA
	})

	// 合入主干、清理与账本同步已完成：立即释放 x-ops 槽位再唤醒下游 Story。
	opsOK = true
	finishOps(true, 0)

	unblocked := []string{}
	if q.deps.OnMerged != nil {
		woke, err := q.deps.OnMerged(ctx, unitID, storyID, mergedEntry)
		if err != nil {
			slog.Warn("merge-queue 唤醒下游 Story 失败", "unit", unitID, "story", storyID, "err", err)
		} else if len(woke) > 0 {
			unblocked = woke
		}
	}
	return mergedEntry, unblocked, nil
}

func (q *StoryMergeQueue) ensureStoryReview(
	ctx context.Context,
	unitID, storyID, title, branch, baseBranch, headSHA string,
	target unitGitTarget,
) (int, string, error) {
	marker := fmt.Sprintf("i3-story-dag: %s/%s", unitID, storyID)
	prTitle := fmt.Sprintf("[%s] %s", storyID, strings.TrimSpace(title))
	if strings.TrimSpace(title) == "" {
		prTitle = fmt.Sprintf("[%s] 单元 %s 交付合入", storyID, unitID)
	}
	req := scm.ReviewRequest{
		Ref:         target.SCMRef,
		Head:        branch,
		Base:        baseBranch,
		Title:       prTitle,
		Body:        fmt.Sprintf("由 Ginloop Story DAG 调度器自动发起合入。\n\n- 交付单元：%s\n- 工作项：%s\n- 分支：%s -> %s\n\n%s\n", unitID, storyID, branch, baseBranch, marker),
		GiteeRepoID: target.GiteeRepoID,
		HeadSHA:     headSHA,
	}

	// 先查重复用已有未关闭 PR/MR，避免重试或人工重入时重复建单。
	if existing, err := q.deps.SCM.FindDeliveryReview(ctx, req, marker); err == nil && existing != nil && existing.State != "closed" {
		num, _ := strconv.Atoi(strings.TrimSpace(existing.Number))
		return num, strings.TrimSpace(existing.URL), nil
	}

	rv, err := q.deps.SCM.CreateReview(ctx, req)
	if err != nil {
		return 0, "", err
	}
	num, _ := strconv.Atoi(strings.TrimSpace(rv.Number))
	return num, strings.TrimSpace(rv.URL), nil
}

func (q *StoryMergeQueue) rebaseWithAutoRecovery(
	ctx context.Context,
	unitID, storyID, branch, baseBranch, worktreePath string,
	repoCfg gitwt.RepoConfig,
	maxAttempts int,
) (gitwt.RebaseResult, error) {
	q.updateEntry(unitID, storyID, func(cur *MergeQueueEntry) {
		cur.Status = MergeStatusRebasing
		cur.Error = ""
	})

	res, err := q.deps.Worktree.RebaseOntoBase(ctx, repoCfg, worktreePath)
	if err != nil {
		q.updateEntry(unitID, storyID, func(cur *MergeQueueEntry) {
			cur.Status = MergeStatusFailed
			cur.Error = fmt.Sprintf("Rebase 失败：%v", err)
		})
		return gitwt.RebaseResult{}, err
	}

	attempts := 0
	var lastErr error
	for res.HasConflicts {
		paths := conflictFilePaths(res.Conflicts)
		// 派给模型前隔离派生文件。含人工锚点或历史 SQL 的冲突只能人工复核。
		business := make([]gitwt.ConflictFile, 0, len(res.Conflicts))
		derived := false
		for _, cf := range res.Conflicts {
			if cf.Path == migrationLock || cf.Path == codegen.V4Receipt {
				derived = true
				continue
			}
			content := cf.Content
			if clean, e := reworkCleanPath(cf.Path); e == nil && clean == cf.Path {
				if root, e := os.OpenRoot(worktreePath); e == nil {
					if raw, e := root.ReadFile(clean); e == nil {
						content = string(raw)
					}
					root.Close()
				}
			}
			if migrationDir.MatchString(cf.Path) || strings.Contains(content, "HUMAN-CUSTOM-") {
				lastErr = fmt.Errorf("冲突涉及历史迁移或人工块 %s", cf.Path)
				attempts = maxAttempts
				break
			}
			business = append(business, cf)
		}
		if len(business) > 0 && q.deps.ConflictResolver == nil || attempts >= maxAttempts {
			// 自动恢复不可用或达到重试上限时清理半程 rebase 现场，标记 conflict 并保留冲突文件列表与 PR 链接。
			_ = q.deps.Worktree.AbortRebase(ctx, worktreePath)
			errMsg := fmt.Sprintf("Rebase 存在冲突文件（%s），请人工解决后重试合入", strings.Join(paths, ", "))
			if lastErr != nil {
				errMsg = fmt.Sprintf("自动冲突恢复失败（已尝试 %d 次）：%v", attempts, lastErr)
			}
			q.updateEntry(unitID, storyID, func(cur *MergeQueueEntry) {
				cur.Status = MergeStatusConflict
				cur.Conflicts = paths
				cur.Attempts = attempts
				cur.Error = errMsg
			})
			return gitwt.RebaseResult{}, fmt.Errorf("%w: %s", ErrMergeQueueConflict, errMsg)
		}

		attempts++
		q.updateEntry(unitID, storyID, func(cur *MergeQueueEntry) {
			cur.Status = MergeStatusRebasing
			cur.Conflicts = paths
			cur.Attempts = attempts
		})

		if len(business) > 0 {
			if resolveErr := q.deps.ConflictResolver(ctx, ConflictResolveRequest{
				UnitID:       unitID,
				StoryID:      storyID,
				WorktreePath: worktreePath,
				Branch:       branch,
				BaseBranch:   baseBranch,
				Conflicts:    business,
				Attempt:      attempts,
			}); resolveErr != nil {
				lastErr = resolveErr
				continue
			}
		}
		if derived {
			if e := reconcileStoryMigrations(ctx, worktreePath, "HEAD", paths); e != nil {
				lastErr = e
				attempts = maxAttempts
				continue
			}
		}
		contRes, contErr := q.deps.Worktree.ContinueRebase(ctx, repoCfg, worktreePath)
		if contErr != nil {
			lastErr = contErr
			continue
		}
		res = contRes
		lastErr = nil
	}

	return res, nil
}

// isZeroDiffRebase 判断 Rebase 无冲突完成后特性分支是否与基线分支完全一致（0 commits ahead）。
// 仅在 Rebased=true、无冲突、AheadCount==0 且 BaseSHA 与 HeadSHA 非空且相等时返回 true，
// 避免未显式填充 AheadCount 的历史测试替身被误判为 0-diff。
func isZeroDiffRebase(res gitwt.RebaseResult) bool {
	if !res.Rebased || res.HasConflicts || res.AheadCount > 0 {
		return false
	}
	base := strings.TrimSpace(res.BaseSHA)
	head := strings.TrimSpace(res.HeadSHA)
	if base != "" && head != "" {
		return strings.EqualFold(base, head)
	}
	return false
}

func (q *StoryMergeQueue) pushStoryBranchWithFallback(ctx context.Context, cfg gitwt.RepoConfig, worktreePath, branch string, preferForce bool) error {
	if preferForce {
		if err := q.deps.Worktree.PushStoryBranch(ctx, cfg, worktreePath, branch, true); err != nil {
			if fallbackErr := q.deps.Worktree.PushStoryBranch(ctx, cfg, worktreePath, branch, false); fallbackErr != nil {
				return err
			}
		}
		return nil
	}
	if err := q.deps.Worktree.PushStoryBranch(ctx, cfg, worktreePath, branch, false); err != nil {
		if forceErr := q.deps.Worktree.PushStoryBranch(ctx, cfg, worktreePath, branch, true); forceErr != nil {
			return forceErr
		}
	}
	return nil
}

func conflictFilePaths(files []gitwt.ConflictFile) []string {
	out := make([]string, 0, len(files))
	for _, f := range files {
		if p := strings.TrimSpace(f.Path); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// ---------- Server 生产默认接线 ----------

func defaultGitWTBaseDir() string {
	for _, key := range []string{"I3_GITWT_DIR", "I3_DATA_DIR", "ARTIFACT_DIR"} {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			return filepath.Join(v, "gitwt")
		}
	}
	return filepath.Join(os.TempDir(), "i3-composer-gitwt")
}

// resolveUnitGitTarget 优先使用单元绑定，兼容旧项目仓，
// 返回统一供 gitwt 与 scm 使用的仓库访问上下文；未绑定仓库时返回 bound=false。
func (s *Server) resolveUnitGitTarget(ctx context.Context, unitID string) (unitGitTarget, bool, error) {
	b, err := s.resolveEffectiveUnitRepo(ctx, unitID)
	if err != nil || b == nil {
		return unitGitTarget{}, false, err
	}
	ref, err := s.unitRepoRef(ctx, b)
	if err != nil {
		return unitGitTarget{}, false, err
	}
	branch := strings.TrimSpace(b.Branch)
	if branch == "" {
		branch, err = scm.DefaultBranch(ctx, scmHTTPClient, ref)
		if err != nil {
			return unitGitTarget{}, false, err
		}
		if branch == "" {
			return unitGitTarget{}, false, fmt.Errorf("仓库没有默认分支")
		}
	}
	remoteURL := remoteCloneURL(b.Provider, ref.BaseURL, b.Repo)
	return unitGitTarget{
		RepoConfig: gitwt.RepoConfig{
			UnitID:      unitID,
			RemoteURL:   remoteURL,
			BaseBranch:  branch,
			Token:       ref.Token,
			AuthorName:  "Ginloop",
			AuthorEmail: "i3-composer@localhost",
		},
		SCMRef:     ref,
		BaseBranch: branch,
		Managed:    b.managed,
	}, true, nil
}

func remoteCloneURL(provider, baseURL, repo string) string {
	repo = strings.Trim(strings.TrimSpace(repo), "/")
	if repo == "" {
		return ""
	}
	if strings.HasSuffix(repo, ".git") {
		repo = strings.TrimSuffix(repo, ".git")
	}
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "github":
		return "https://github.com/" + repo + ".git"
	case gitcred.GiteeProvider:
		return "https://gitee.com/" + repo + ".git"
	case "gitlab":
		base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
		if base == "" {
			base = "https://gitlab.com"
		}
		return base + "/" + repo + ".git"
	default:
		if strings.HasPrefix(baseURL, "http://") || strings.HasPrefix(baseURL, "https://") || strings.HasPrefix(baseURL, "/") {
			return strings.TrimRight(baseURL, "/") + "/" + repo + ".git"
		}
		return repo
	}
}

// syncMergedMainToLedger 将合入 main 后的提交回执与工作项完成事实同步回单元账本，
// 确保账本重放与后续 Story 的代码基线均与远端 main 保持一致。
func (s *Server) syncMergedMainToLedger(ctx context.Context, req MainLedgerSyncRequest) error {
	if s == nil || s.Log == nil {
		return nil
	}
	facts, err := s.Log.Load(ctx, req.UnitID)
	if err != nil {
		return err
	}
	v, err := store.Project(req.UnitID, facts)
	if err != nil {
		return err
	}

	// 1. 记录远端 main 合并提交回执（按 PR 编号 + Story 幂等去重）。
	commitNo := ""
	if len(v.Commits) > 0 {
		commitNo = v.Commits[0].No
	}
	webURL := repoWebURL(req.Target.SCMRef.Provider, req.Target.SCMRef.BaseURL, req.Target.SCMRef.Repo)
	repoPayload := map[string]any{
		"unit":       req.UnitID,
		"storyId":    req.StoryID,
		"commit":     commitNo,
		"repoCommit": req.MergeCommitSHA,
		"branch":     req.BaseBranch,
		"provider":   req.Target.SCMRef.Provider,
		"repo":       req.Target.SCMRef.Repo,
		"webUrl":     webURL,
		"prNumber":   req.PRNumber,
		"prUrl":      req.PRURL,
		"managed":    req.Target.Managed,
		"by":         "merge-queue",
		"at":         nowStamp(),
	}
	opID := fmt.Sprintf("merge-queue/synced/%s/%s/%s", req.UnitID, req.StoryID, req.MergeCommitSHA)
	if _, err := s.Log.AppendOp(ctx, req.UnitID, opID, store.FactRepoCommitted, "merge-queue", repoPayload); err != nil {
		return err
	}

	// 2. 若工作项在账本中尚未进入完成态，补落 item.verified 以便账本重放立即感知前置依赖已满足。
	if it := v.Items[req.StoryID]; it != nil && !storyItemIsDone(it) {
		ver := commitNo
		if ver == "" {
			ver = req.MergeCommitSHA
		}
		if _, err := s.Log.AppendOp(ctx, req.UnitID,
			fmt.Sprintf("merge-queue/verified/%s/%s", req.UnitID, req.StoryID),
			store.FactItemVerified, "merge-queue", map[string]any{
				"id": req.StoryID, "version": ver,
			}); err != nil {
			return err
		}
	}

	// 3. 若配置了本地 worktree 管理器，刷新 unit bare 仓的 origin/<baseBranch>，让后续唤醒的 Story 基于最新 main 开出。
	if s.ensureMergeQueue().deps.Worktree != nil && strings.TrimSpace(req.Target.RepoConfig.RemoteURL) != "" {
		_, _ = s.ensureMergeQueue().deps.Worktree.EnsureUnitRepo(ctx, req.Target.RepoConfig)
	}
	if len(v.Versions[domain.Code]) > 0 {
		s.NotifyChange(req.UnitID)
	}
	return nil
}

// 主干是共享 bare 仓中的提交，不能把另一个 Story 的工作树当成主干。
// 仅导出已抓取的不可变迁移快照，绝不执行仓库里的脚本。
func migrationBase(ctx context.Context, dir, ref string) (string, error) {
	run := func(args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = dir
		return cmd.Output()
	}
	names, err := run("ls-tree", "-rz", "--name-only", ref, "--", "database/migrations", "backend/src/main/resources/db/migration", migrationLock, codegen.V4Receipt)
	if err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp("", "story-main-*")
	if err != nil {
		return "", err
	}
	for _, p := range strings.Split(string(names), "\x00") {
		if p == "" || !filepath.IsLocal(p) {
			continue
		}
		b, e := run("show", ref+":"+p)
		if e == nil {
			e = os.MkdirAll(filepath.Dir(filepath.Join(tmp, p)), 0700)
		}
		if e == nil {
			e = os.WriteFile(filepath.Join(tmp, p), b, 0600)
		}
		if e != nil {
			os.RemoveAll(tmp)
			return "", e
		}
	}
	return tmp, nil
}

func resolveMigrationVersionCollision(worktreeDir, mainDir string) error {
	reader := &gitwt.Manager{}
	work, err := reader.ReadWorktreeFiles(worktreeDir)
	if err != nil {
		return err
	}
	main, err := reader.ReadWorktreeFiles(mainDir)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(worktreeDir)
	if err != nil {
		return err
	}
	defer root.Close()
	// 只移动主干没有的增量，多个同批脚本保持原有先后顺序。
	for p, b := range main {
		if current, exists := work[p]; migrationDir.MatchString(p) && (!exists || current != b) {
			return fmt.Errorf("主干迁移被修改或删除 %s", p)
		}
	}
	if raw, ok := main[migrationLock]; ok {
		var lock map[string]string
		if json.Unmarshal([]byte(raw), &lock) != nil || !maps.Equal(lock, migrationHashes(main)) {
			return fmt.Errorf("主干迁移清单不匹配")
		}
	}
	high := maxMigrationVersion(main)
	moved := map[string]string{}
	for _, p := range sortedPatchPaths(work) {
		n, ok := parseJavaMigrationVersion(p)
		if !ok {
			continue
		}
		if _, exists := main[p]; exists {
			continue
		}
		if n <= high {
			_, slug, _ := strings.Cut(filepath.Base(p), "__")
			target := filepath.Join(filepath.Dir(p), fmt.Sprintf("V%03d__%s", high+1, slug))
			if _, e := root.Lstat(target); !os.IsNotExist(e) {
				return fmt.Errorf("重排目标已存在 %s", target)
			}
			moved[p] = target
			high++
		} else {
			high = n
		}
	}
	for _, p := range slices.Sorted(maps.Keys(moved)) {
		if err = root.Rename(p, moved[p]); err != nil {
			return err
		}
		work[moved[p]] = work[p]
		delete(work, p)
	}
	if len(migrationHashes(work)) == 0 {
		return nil
	}
	if _, ok := work[migrationLock]; !ok {
		if _, e := root.Lstat(migrationLock); !os.IsNotExist(e) {
			return fmt.Errorf("迁移清单必须为普通文件")
		}
	}
	refreshMigrationLock(work)
	if err = root.WriteFile(migrationLock, []byte(work[migrationLock]), 0644); err != nil {
		return err
	}
	if work[codegen.V4Receipt] == "" {
		return nil
	}
	// 并行提交的活动回执覆盖不同文件集合，归并累计用例并重新绑定重排后的文件字节。
	var receipt, prior map[string]json.RawMessage
	if err = json.Unmarshal([]byte(work[codegen.V4Receipt]), &receipt); err != nil {
		return err
	}
	if raw := main[codegen.V4Receipt]; raw != "" {
		if err = json.Unmarshal([]byte(raw), &prior); err != nil {
			return err
		}
	}
	hashes := map[string]string{}
	verified := map[string]bool{}
	var cases []string
	for _, r := range []map[string]json.RawMessage{prior, receipt} {
		if r == nil {
			continue
		}
		var paths map[string]string
		var tests []string
		if json.Unmarshal(r["files"], &paths) != nil || json.Unmarshal(r["cases"], &tests) != nil {
			return fmt.Errorf("迁移回执无效")
		}
		for _, test := range tests {
			if !slices.Contains(cases, test) {
				cases = append(cases, test)
			}
		}
		for p, digest := range paths {
			if moved[p] != "" {
				p = moved[p]
			}
			body, ok := work[p]
			if !ok {
				return fmt.Errorf("回执文件丢失 %s", p)
			}
			hashes[p] = fmt.Sprintf("%x", sha256.Sum256([]byte(body)))
			verified[p] = verified[p] || p == migrationLock || digest == hashes[p]
		}
	}
	for p, ok := range verified {
		if !ok && !strings.HasPrefix(p, "backend/src/main/java/pbc/modules/") && !strings.HasPrefix(p, "frontend/src/modules/") {
			return fmt.Errorf("合入回执校验失败 %s", p)
		}
	}
	receipt["files"], _ = json.Marshal(hashes)
	receipt["cases"], _ = json.Marshal(cases)
	b, err := json.MarshalIndent(receipt, "", "  ")
	if err != nil {
		return err
	}
	return root.WriteFile(codegen.V4Receipt, append(b, '\n'), 0644)
}

func reconcileStoryMigrations(ctx context.Context, dir, ref string, conflicts []string) error {
	base, err := migrationBase(ctx, dir, ref)
	if err != nil {
		return err
	}
	defer os.RemoveAll(base)
	if slices.Contains(conflicts, codegen.V4Receipt) {
		cmd := exec.CommandContext(ctx, "git", "checkout", "--theirs", "--", codegen.V4Receipt)
		cmd.Dir = dir
		if err = cmd.Run(); err != nil {
			return err
		}
	}
	return resolveMigrationVersionCollision(dir, base)
}

// MarkExternallyMerged 只接受 SCM 回读确认的合入，不覆盖正在执行或已终结的条目。
func (q *StoryMergeQueue) MarkExternallyMerged(unitID string, prNumber int, mergeSHA string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return q.markExternallyMerged(ctx, unitID, prNumber, mergeSHA)
}

func (q *StoryMergeQueue) markExternallyMerged(ctx context.Context, unitID string, prNumber int, mergeSHA string) bool {
	if prNumber <= 0 {
		return false
	}
	uq := q.unitQueue(unitID)
	// 与主动合入串行，避免已取出的 queued 快照在回调后覆写终态。
	uq.execMu.Lock()
	defer uq.execMu.Unlock()
	uq.mu.Lock()
	for id, e := range uq.entries {
		if e.PRNumber != prNumber {
			continue
		}
		switch e.Status {
		case MergeStatusAwaitingApproval, MergeStatusConflict, MergeStatusQueued:
			e.Status, e.MergeCommitSHA, e.UpdatedAt = MergeStatusMerged, mergeSHA, q.nowStamp()
			e.Error, e.Detail, e.Conflicts = "", "", []string{}
			uq.completingStory = id
			merged := cloneMergeQueueEntry(*e)
			uq.mu.Unlock()
			defer func() {
				uq.mu.Lock()
				uq.completingStory = ""
				uq.mu.Unlock()
			}()
			q.emitChange(unitID, "story.dag.updated", map[string]any{"unit": unitID, "storyId": id, "status": MergeStatusMerged})
			// 沿用主动合入的回调释放 DAG 槽位，不重复执行合入或删除分支。
			if q.deps.OnMerged != nil {
				if _, err := q.deps.OnMerged(ctx, unitID, id, merged); err != nil {
					slog.Warn("外部合入后唤醒下游 Story 失败", "unit", unitID, "story", id)
				}
			}
			return true
		}
	}
	uq.mu.Unlock()
	return false
}
