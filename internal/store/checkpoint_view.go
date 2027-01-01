package store

import (
	"context"
	"fmt"
	"slices"

	"github.com/zhangkun/i3-composer/internal/domain"
)

// 展示用的 Checks 和工作项步骤会在收尾阶段改写。持久化的是收尾前的状态，
// 否则下一段重放会把上一次推断的状态误当成事实。
type viewCheckpointSnapshot struct {
	View                       *View
	RegistrySeq                int
	ArtifactSeq                map[domain.Artifact]int
	TagsByCommit               map[string]checkpointTag
	SpecCommits                map[string]SpecCommit
	SpecBases                  map[string]domain.SpecDelivery
	TestsByCommit, TestsByItem map[string]*TestResult
	CommitChecks               []domain.Check
	CheckDecisions             map[string]checkpointDecision
	LegacySixStep              map[string]bool
	ItemReview                 map[string]checkpointReview
	Items                      map[string]checkpointItem
	ADAuth                     *ADAuthorizationView
	ADEvals                    *ADEvaluationView
	ADTraces                   *ADTracebackView
	ADCases                    *ADEvalCaseView
}
type checkpointTag struct{ Name, At string }
type checkpointDecision struct{ Seq, LastFailure int }
type checkpointReview struct {
	LastRunSeq, ReviewSeq int
	ReviewText, ReviewAt  string
	SkippedSeq            int
	SkippedAt             string
	ExplicitReviewSeq     int
}
type checkpointItem struct {
	SpecDelivery *domain.SpecDelivery
	Conversation *ItemConversation
	SpecNotes    map[string]ItemNote
	SpecBases    map[string]*ItemSpecSyncState
}

func snapshotView(v *View) *viewCheckpointSnapshot {
	s := &viewCheckpointSnapshot{View: v, RegistrySeq: v.registrySeq, ArtifactSeq: v.artifactSeq, SpecCommits: v.SpecCommits, SpecBases: v.specBases,
		TestsByCommit: v.TestsByCommit, TestsByItem: v.TestsByItem, CommitChecks: v.commitChecks, LegacySixStep: v.legacySixStep,
		ADAuth: v.adAuth, ADEvals: v.adEvals, ADTraces: v.adTraces, ADCases: v.adCases,
		CheckDecisions: map[string]checkpointDecision{}, ItemReview: map[string]checkpointReview{}, Items: map[string]checkpointItem{}}
	if v.tagsByCommit != nil {
		s.TagsByCommit = map[string]checkpointTag{}
	}
	for k, t := range v.tagsByCommit {
		s.TagsByCommit[k] = checkpointTag{t.name, t.at}
	}
	for k, d := range v.checkDecisions {
		s.CheckDecisions[k] = checkpointDecision{d.seq, d.lastFailure}
	}
	for k, t := range v.itemReview {
		s.ItemReview[k] = checkpointReview{t.lastRunSeq, t.reviewSeq, t.reviewText, t.reviewAt, t.skippedSeq, t.skippedAt, t.explicitReviewSeq}
	}
	for k, i := range v.Items {
		if i.SpecDelivery != nil || i.Conversation != nil || i.specNotes != nil || i.specBases != nil {
			s.Items[k] = checkpointItem{SpecDelivery: i.SpecDelivery, Conversation: i.Conversation, SpecNotes: i.specNotes, SpecBases: i.specBases}
		}
	}
	return s
}

func (s *viewCheckpointSnapshot) restore() *View {
	v := s.View
	// JSON 解码会拆开同一结果的两处引用。恢复共享对象，保证尾段豁免也更新最新结果。
	if v.ContractDapr != nil {
		v.ContractDapr = v.ContractDaprByCommit[v.ContractDapr.Commit]
	}
	if v.SecurityScan != nil {
		v.SecurityScan = v.SecurityScansByCommit[v.SecurityScan.Commit]
	}
	if v.VisualDiff != nil {
		v.VisualDiff = v.VisualDiffsByCommit[v.VisualDiff.Commit]
	}
	if v.E2E != nil {
		v.E2E = v.E2EByCommit[v.E2E.Commit]
	}
	if v.MigrationVerify != nil {
		v.MigrationVerify = v.MigrationVerifyByCommit[v.MigrationVerify.Commit]
	}
	v.registrySeq, v.artifactSeq = s.RegistrySeq, s.ArtifactSeq
	v.SpecCommits, v.specBases = s.SpecCommits, s.SpecBases
	v.TestsByCommit, v.TestsByItem = s.TestsByCommit, s.TestsByItem
	v.commitChecks, v.legacySixStep = s.CommitChecks, s.LegacySixStep
	v.adAuth, v.adEvals, v.adTraces, v.adCases = s.ADAuth, s.ADEvals, s.ADTraces, s.ADCases
	if s.TagsByCommit != nil {
		v.tagsByCommit = map[string]commitTag{}
	}
	for k, t := range s.TagsByCommit {
		v.tagsByCommit[k] = commitTag{t.Name, t.At}
	}
	v.checkDecisions = map[string]checkDecision{}
	for k, d := range s.CheckDecisions {
		v.checkDecisions[k] = checkDecision{d.Seq, d.LastFailure}
	}
	v.itemReview = map[string]*itemReviewTrack{}
	for k, t := range s.ItemReview {
		v.itemReview[k] = &itemReviewTrack{t.LastRunSeq, t.ReviewSeq, t.ReviewText, t.ReviewAt, t.SkippedSeq, t.SkippedAt, t.ExplicitReviewSeq}
	}
	for k, i := range s.Items {
		v.Items[k].SpecDelivery = i.SpecDelivery
		v.Items[k].Conversation = i.Conversation
		v.Items[k].specNotes, v.Items[k].specBases = i.SpecNotes, i.SpecBases
	}
	return v
}

func projectViewIncremental(base *viewCheckpointSnapshot, pbc string, tail []Fact) (*View, *viewCheckpointSnapshot, error) {
	var v *View
	if base == nil {
		v = newViewState(pbc)
	} else {
		v = base.restore()
	}
	for _, f := range tail {
		if err := applyFact(v, f); err != nil {
			return nil, nil, err
		}
	}
	v.Seq += len(tail)
	raw := *v
	raw.Items = make(map[string]*Item, len(v.Items))
	for id, it := range v.Items {
		item := *it
		item.Steps = slices.Clone(it.Steps)
		raw.Items[id] = &item
	}
	finalizeView(v)
	return v, snapshotView(&raw), nil
}

func (s *Store) LoadView(ctx context.Context, pbc string) (*View, error) {
	return loadProjection(ctx, s, "view", pbc, projectViewIncremental)
}

type unitScope struct {
	Reregistered  bool
	ScopeStartSeq int
}
type unitsCheckpointSnapshot struct {
	View    *UnitsView
	Removed map[string]Unit
	Scopes  map[string]unitScope
}

func projectUnitsIncremental(base *unitsCheckpointSnapshot, _ string, tail []Fact) (*UnitsView, *unitsCheckpointSnapshot, error) {
	v := &UnitsView{Removed: map[string]Unit{}}
	seen := map[string]bool{}
	if base != nil {
		v = base.View
		v.Removed = base.Removed
		for i := range v.Units {
			u := &v.Units[i]
			seen[u.ID] = true
			scope := base.Scopes[u.ID]
			u.Reregistered, u.ScopeStartSeq = scope.Reregistered, scope.ScopeStartSeq
		}
		for id, u := range v.Removed {
			scope := base.Scopes[id]
			u.Reregistered, u.ScopeStartSeq = scope.Reregistered, scope.ScopeStartSeq
			v.Removed[id] = u
		}
	}
	for _, f := range tail {
		if err := applyUnitsFact(v, f, seen, nil); err != nil {
			return nil, nil, err
		}
	}
	v.Seq += len(tail)
	scopes := map[string]unitScope{}
	for _, u := range v.Units {
		scopes[u.ID] = unitScope{u.Reregistered, u.ScopeStartSeq}
	}
	for id, u := range v.Removed {
		scopes[id] = unitScope{u.Reregistered, u.ScopeStartSeq}
	}
	return v, &unitsCheckpointSnapshot{v, v.Removed, scopes}, nil
}

func (s *Store) LoadUnitsView(ctx context.Context) (*UnitsView, error) {
	return loadProjection(ctx, s, "units", "units", projectUnitsIncremental)
}

type projectsCheckpointSnapshot struct {
	View    *ProjectsView
	History map[string][]WorkspaceMemberEvent
	// 现状事实可能早于项目登记，需要跨切分点保留尚未挂到项目行上的结论。
	Baselines map[string]*RepoBaseline
}

func projectProjectsIncremental(base *projectsCheckpointSnapshot, _ string, tail []Fact) (*ProjectsView, *projectsCheckpointSnapshot, error) {
	if base == nil {
		base = &projectsCheckpointSnapshot{&ProjectsView{}, map[string][]WorkspaceMemberEvent{}, map[string]*RepoBaseline{}}
	}
	v := base.View
	ws, pj := map[string]int{}, map[string]int{}
	for i, w := range v.Workspaces {
		ws[w.ID] = i
		v.Workspaces[i].MemberHistory = base.History[w.ID]
	}
	for i, p := range v.Projects {
		pj[p.ID] = i
	}
	for _, f := range tail {
		if err := applyProjectsFact(v, f, ws, pj); err != nil {
			return nil, nil, err
		}
	}
	v.Seq += len(tail)
	baselines, err := RepoBaselines(tail)
	if err != nil {
		return nil, nil, err
	}
	for id, b := range baselines {
		base.Baselines[id] = b
	}
	for i, p := range v.Projects {
		if b := base.Baselines[p.ID]; b != nil {
			v.Projects[i].Baseline = b
		}
	}
	finalizeRepoModes(v)
	for _, w := range v.Workspaces {
		base.History[w.ID] = w.MemberHistory
	}
	return v, base, nil
}

func (s *Store) LoadProjectsView(ctx context.Context) (*ProjectsView, error) {
	return loadProjection(ctx, s, "projects", "projects", projectProjectsIncremental)
}

type releasesCheckpointSnapshot struct {
	View         *ReleasesView
	BatchIndices [][]*int
}

func projectReleasesIncremental(base *releasesCheckpointSnapshot, _ string, tail []Fact) (*ReleasesView, *releasesCheckpointSnapshot, error) {
	v := &ReleasesView{Batches: []ReleaseBatch{}}
	if base != nil {
		v = base.View
		for i, b := range v.Batches {
			for j := range b.Units {
				b.Units[j].BatchIndex = base.BatchIndices[i][j]
			}
		}
	}
	for _, f := range tail {
		if err := applyReleasesFact(v, f); err != nil {
			return nil, nil, err
		}
	}
	v.Seq += len(tail)
	indices := make([][]*int, len(v.Batches))
	for i, b := range v.Batches {
		for _, u := range b.Units {
			indices[i] = append(indices[i], u.BatchIndex)
		}
	}
	return v, &releasesCheckpointSnapshot{v, indices}, nil
}

func (s *Store) LoadReleasesView(ctx context.Context) (*ReleasesView, error) {
	return loadProjection(ctx, s, "releases", "releases", projectReleasesIncremental)
}

// 摘要验证字节，结构检查防止旧写入器遗漏必要字段导致尾链推进时写入 nil map。
func (s *viewCheckpointSnapshot) valid(e checkpointEnvelope) bool {
	v := s.View
	if v == nil || v.PBC != e.Ledger || v.Seq != e.Seq || v.Items == nil || v.Versions == nil || v.Builds == nil || v.Binaries == nil ||
		s.ArtifactSeq == nil || s.LegacySixStep == nil || s.CheckDecisions == nil || s.ItemReview == nil ||
		s.ADAuth == nil || s.ADEvals == nil || s.ADTraces == nil || s.ADCases == nil || (len(s.CommitChecks) > 0 && len(v.Commits) == 0) {
		return false
	}
	for id, item := range v.Items {
		if item == nil || item.ID != id {
			return false
		}
	}
	for id := range s.Items {
		if v.Items[id] == nil {
			return false
		}
	}
	return true
}

func (s *unitsCheckpointSnapshot) valid(e checkpointEnvelope) bool {
	return s.View != nil && s.View.Seq == e.Seq && s.Removed != nil && len(s.Scopes) == len(s.View.Units)+len(s.Removed)
}

func (s *projectsCheckpointSnapshot) valid(e checkpointEnvelope) bool {
	return s.View != nil && s.View.Seq == e.Seq && s.History != nil && s.Baselines != nil
}

func (s *releasesCheckpointSnapshot) valid(e checkpointEnvelope) bool {
	if s.View == nil || s.View.Seq != e.Seq || len(s.BatchIndices) != len(s.View.Batches) {
		return false
	}
	for i, b := range s.View.Batches {
		if len(s.BatchIndices[i]) != len(b.Units) {
			return false
		}
	}
	return true
}

// 回放响应还需要从第一条开始的时间线，索引只保留其标量表头。
// 仅当快照能沿尾链连到目标 tag 时，才允许从它继续投影。
func (s *Store) LoadTaggedView(ctx context.Context, id string, entry BuildEntry, history *BuildHistoryIndex) (*View, []FactHeader, error) {
	h := head{entry.TagSeq, entry.TagHash}
	if history == nil || h.Seq <= 0 || len(history.Timeline) < h.Seq || h.Hash == "" {
		return nil, nil, fmt.Errorf("tag 游标无效")
	}
	if s.config().Enabled {
		b, _, err := s.c.GetState(ctx, s.state, s.checkpointKey("view", id))
		var snap viewCheckpointSnapshot
		if err == nil {
			if e, ok := s.decodeCheckpoint(ctx, b, "view", id, h, &snap); ok {
				tail, linked, err := s.loadChainSince(ctx, id, h, e.Seq, e.Hash)
				if err != nil {
					return nil, nil, err
				}
				if linked {
					v, _, err := projectViewIncremental(&snap, id, tail)
					return v, history.Timeline[:h.Seq], err
				}
			}
		}
	}
	fs, err := s.loadChain(ctx, id, h, 0)
	if err != nil {
		return nil, nil, err
	}
	v, err := Project(id, fs)
	return v, history.Timeline[:len(fs)], err
}
