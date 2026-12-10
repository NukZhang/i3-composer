package bff

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

// 工作项执行状态与详情（US-019 / #161）：需求池一行与详情头一条对同一批事实给同一份结论。
// 判据是接口返回与账本事实，不看页面能不能打开。

type statusView struct {
	Phase       domain.ItemPhase     `json:"phase"`
	PhaseText   string               `json:"phaseText"`
	Node        string               `json:"node"`
	Responsible string               `json:"responsible"`
	UpdatedAt   string               `json:"updatedAt"`
	Reason      string               `json:"reason"`
	ReadOnly    bool                 `json:"readOnly"`
	Actions     []domain.ItemAction  `json:"actions"`
	Backlog     domain.BacklogStatus `json:"backlog"`
	Unknown     []string             `json:"unknown"`
}

// statusFixture 建一个带 Backlog 生成记录的单元，并返回可用的服务与处理器。
func statusFixture(t *testing.T) (*Server, http.Handler, store.BacklogGeneration) {
	t.Helper()
	s, _, handler, fake := prototypeReviewFixture(t)
	s, handler = signedReviewServer(t, s, fake)
	return s, handler, editableBacklog(t, s, handler)
}

func readItemStatus(t *testing.T, handler http.Handler, path string, role Role) statusView {
	t.Helper()
	got := backlogRequest(t, handler, http.MethodGet, path, role, nil, http.StatusOK)
	var out struct {
		Status statusView `json:"status"`
	}
	if err := json.Unmarshal(got.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out.Status
}

// inboxStatus 从需求池里取某一项的状态，顺带确认它在列表里。
func inboxStatus(t *testing.T, s *Server, id string) statusView {
	t.Helper()
	rec := signedRequest(t, s, http.MethodGet, "/api/inbox", RoleDA, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("需求池应读得到：%d %s", rec.Code, rec.Body)
	}
	var out struct {
		Items []struct {
			ID     string      `json:"id"`
			Status *statusView `json:"status"`
		} `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	for _, item := range out.Items {
		if item.ID != id {
			continue
		}
		if item.Status == nil {
			t.Fatalf("需求池的 %s 没有执行状态：%s", id, rec.Body)
		}
		return *item.Status
	}
	t.Fatalf("需求池里没有 %s：%s", id, rec.Body)
	return statusView{}
}

// 需求池与详情对同一项给同一份结论：阶段、节点、负责方、最近更新时间与 Backlog 版本。
func TestItemStatusMatchesBetweenInboxAndDetail(t *testing.T) {
	s, handler, job := statusFixture(t)
	seedItem(t, s.Log, store.Item{
		ID: "US-001", Title: "登记领料逾期", Kind: "Story", PBC: "fee",
		Type: "feature", Env: "test", Mode: "fast", Run: "idea", By: "BA", Owner: "x-fe",
		Accept: []string{"当领料单超期，则领料被冻结"}, Data: []string{"fee.claim.order"},
		AcceptBy: "BA 业务", ComplyBy: "SA 系统",
	})
	confirmBacklog(t, s, handler, job.ID)

	detail := readItemStatus(t, handler, "/api/items/US-001?pbc=fee", RoleDA)
	inbox := inboxStatus(t, s, "US-001")
	if detail.Phase != domain.ItemPhaseTodo || detail.PhaseText != "待领取" {
		t.Fatalf("刚建的工作项是待领取：%+v", detail)
	}
	if detail.Node != "未发起" || detail.Responsible != "x-fe" {
		t.Fatalf("节点与负责方：%+v", detail)
	}
	if detail.UpdatedAt == "" || detail.UpdatedAt == "判不了" {
		t.Fatalf("最近更新时间要从事实流取：%+v", detail)
	}
	if detail.Phase != inbox.Phase || detail.Node != inbox.Node || detail.Responsible != inbox.Responsible ||
		detail.UpdatedAt != inbox.UpdatedAt || detail.Backlog.Text != inbox.Backlog.Text {
		t.Fatalf("需求池与详情口径不一致：\n详情 %+v\n需求池 %+v", detail, inbox)
	}
	if !strings.Contains(detail.Backlog.Text, "已确认 Backlog 第") || !detail.Backlog.Confirmed {
		t.Fatalf("要点名依据的是哪一版已确认 Backlog：%+v", detail.Backlog)
	}
}

// 执行中与受阻：节点、原因、可执行动作都要点名；受阻时同时给「重新发起」与「回到 Backlog 处理」。
func TestItemStatusShowsNodeAndBlockedReason(t *testing.T) {
	s, handler, job := statusFixture(t)
	seedItem(t, s.Log, store.Item{
		ID: "US-001", Title: "登记领料逾期", Kind: "Story", PBC: "fee",
		Type: "feature", Env: "test", Mode: "fast", Run: "idea", By: "BA", Owner: "x-fe",
		Accept: []string{"当领料单超期，则领料被冻结"}, Data: []string{"fee.claim.order"},
		AcceptBy: "BA 业务", ComplyBy: "SA 系统",
	})
	confirmBacklog(t, s, handler, job.ID)

	// 真发起一次（假 sidecar），投影进入执行中。
	backlogRequest(t, handler, http.MethodPost, "/api/items/US-001/run?pbc=fee", RoleDA, nil, http.StatusAccepted)
	running := readItemStatus(t, handler, "/api/items/US-001?pbc=fee", RoleDA)
	if running.Phase != domain.ItemPhaseDoing || !strings.Contains(running.Node, "第 1/") {
		t.Fatalf("发起之后是执行中，节点在第一步：%+v", running)
	}

	// 推进一步，再标受阻。
	for _, payload := range []struct {
		typ string
		in  any
	}{
		{store.FactItemStepDone, map[string]any{"id": "US-001", "step": 0, "at": "12-01 10:00"}},
		{store.FactItemBlocked, map[string]any{"id": "US-001", "reason": "等 SA 确认数据范围", "by": "BA"}},
	} {
		if _, err := s.Log.Append(t.Context(), "fee", payload.typ, "BA", payload.in); err != nil {
			t.Fatal(err)
		}
	}
	stuck := readItemStatus(t, handler, "/api/items/US-001?pbc=fee", RoleDA)
	if stuck.Phase != domain.ItemPhaseStuck || stuck.PhaseText != "受阻" {
		t.Fatalf("标了受阻就是受阻：%+v", stuck)
	}
	if !strings.Contains(stuck.Node, "第 2/") || !strings.Contains(stuck.Reason, "等 SA 确认数据范围") {
		t.Fatalf("受阻要点名节点与原因：%+v", stuck)
	}
	// 最近更新时间就是标受阻那条事实的时间，取的是账本事实的时间，不是本地时钟。
	blockedAt := mustFacts(t, s, "fee")
	if want := blockedAt[len(blockedAt)-1].At; want == "" || stuck.UpdatedAt != want {
		t.Fatalf("最近更新时间取最后一条状态事实：%q，想要 %q", stuck.UpdatedAt, want)
	}
	var keys []string
	for _, action := range stuck.Actions {
		keys = append(keys, action.Key)
	}
	if strings.Join(keys, ",") != "run,backlog" {
		t.Fatalf("受阻要给出处理动作：%v", keys)
	}
	if stuck.Actions[1].Reason != "" {
		t.Fatalf("DA 应可回到 Backlog 处理：%+v", stuck.Actions)
	}
}

// 历史 Backlog 上的工作项只读：最新一版确认之后，还挂在被取代的那一版上的项只读，
// 需求池与详情说同一句话，不给执行动作。
//
// 采纳口径与历史口径分开：最新一版没确认、上一版确认过时，执行按已确认的那一版放行，
// 那一版不算历史（见 TestItemStatusTreatsConfirmedEditionAsCurrent 与执行拦截口径）；
// 最新一版自己确认过之后，还没被采纳的旧版本才算历史。
//
// 「被取代」要按草稿内容认，所以两版的草稿必须不一样：新一版只派生第一个 Story，
// 原先派生的另一项就只剩在旧版草稿里，正是「挂在被取代的版本上」。
func TestItemStatusHistoricalBacklogIsReadOnly(t *testing.T) {
	s, _, handler, fake := prototypeReviewFixture(t)
	seedItem(t, s.Log, store.Item{
		ID: "US-01", Title: "登记领料逾期", Kind: "Story", PBC: "fee",
		Type: "feature", Env: "test", Mode: "fast", Run: "idea", By: "BA", Owner: "x-fe",
		Accept: []string{"当领料单超期，则领料被冻结"}, Data: []string{"fee.claim.order"},
		AcceptBy: "BA 业务", ComplyBy: "SA 系统",
	})
	seedItem(t, s.Log, store.Item{
		ID: "US-02", Title: "超期领料解冻", Kind: "Story", PBC: "fee",
		Type: "feature", Env: "test", Mode: "fast", Run: "idea", By: "BA", Owner: "x-fe",
		Accept: []string{"当补缴完成，则领料解冻"}, Data: []string{"fee.claim.release"},
		AcceptBy: "BA 业务", ComplyBy: "SA 系统",
	})
	job := editableBacklog(t, s, handler)
	s, handler = signedReviewServer(t, s, fake)
	confirmBacklog(t, s, handler, job.ID)
	if got := readItemStatus(t, handler, "/api/items/US-01?pbc=fee", RoleDA); got.ReadOnly {
		t.Fatalf("最新一版 Backlog 不该只读：%+v", got)
	}

	// 再发起一轮生成，新一版只派生第一个 Story：US-02 只剩在旧版草稿里。
	nextDraft := job.Current
	nextDraft.Stories = nextDraft.Stories[:1]
	nextDraft.Tasks = slices.DeleteFunc(slices.Clone(nextDraft.Tasks), func(task domain.BacklogTask) bool {
		return task.StoryID != nextDraft.Stories[0].ID
	})
	nextDraft.Tests = slices.DeleteFunc(slices.Clone(nextDraft.Tests), func(test domain.BacklogTest) bool {
		return !slices.Contains(test.StoryIDs, nextDraft.Stories[0].ID)
	})
	registry := mustFacts(t, s, unitsLog)
	if _, err := s.Log.Append(t.Context(), "fee", store.FactBacklogGenerationRequested, "PA", store.BacklogGenerationRequest{
		ID: "backlog_fee_next", ProjectID: "p1", UnitID: "fee", RegistrySeq: job.RegistrySeq,
		SnapshotSeq: job.SnapshotSeq, SnapshotHash: job.SnapshotHash,
	}, store.AppendCondition{AfterSeq: len(mustFacts(t, s, "fee")),
		Guard: &store.AppendGuard{Ledger: unitsLog, AfterSeq: len(registry), ProofType: store.FactBacklogGenerationGuard}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Log.Append(t.Context(), "fee", store.FactBacklogGenerationFinished, "i3-backlog", store.BacklogGenerationResult{
		ID: "backlog_fee_next", Draft: &nextDraft,
	}); err != nil {
		t.Fatal(err)
	}
	// 新一版走接口确认：只剩一个 Story 的草稿核对清单全绿，快照沿用原锁定的那一份。
	confirmBacklog(t, s, handler, "backlog_fee_next")

	// US-02 是第二个 Story 派生的：新一版没有它，它挂在被取代的那一版草稿上。
	detail := readItemStatus(t, handler, "/api/items/US-02?pbc=fee", RoleDA)
	if !detail.ReadOnly || !strings.Contains(detail.Backlog.Text, "历史 Backlog") {
		t.Fatalf("历史 Backlog 上的工作项只读：%+v", detail)
	}
	if len(detail.Actions) != 1 || detail.Actions[0].Key != "readonly" {
		t.Fatalf("只读时不给执行动作：%+v", detail.Actions)
	}
	if inbox := inboxStatus(t, s, "US-02"); !inbox.ReadOnly && inbox.Phase != "" {
		t.Fatalf("需求池也要标只读：%+v", inbox)
	}
}

// 同一单元改完 PRD 再生成时，新旧两版草稿可以一模一样（都是 US-001、US-002）。
// 按序位的派生判据对两版都成立：从新往旧找第一个命中的版本会落到旧版本上，
// 这一项就被判成「历史 Backlog 第 1 版 · 只读、未确认」，而它实际挂的是已确认的新版本。
// 口径是「最新一次生成记录是当前口径」，所以新版先认（#161 验收）。
func TestItemStatusPrefersNewestGenerationWhenDraftsLookAlike(t *testing.T) {
	s, handler, job := statusFixture(t)
	seedItem(t, s.Log, store.Item{
		ID: "US-001", Title: "登记领料逾期", Kind: "Story", PBC: "fee",
		Type: "feature", Env: "test", Mode: "fast", Run: "idea", By: "BA", Owner: "x-fe",
		Accept: []string{"当领料单超期，则领料被冻结"}, Data: []string{"fee.claim.order"},
		AcceptBy: "BA 业务", ComplyBy: "SA 系统",
	})
	// 第一版生成、确认，再按同一份草稿生成第二版：两版草稿内容一致。
	confirmBacklog(t, s, handler, job.ID)
	registry := mustFacts(t, s, unitsLog)
	if _, err := s.Log.Append(t.Context(), "fee", store.FactBacklogGenerationRequested, "PA", store.BacklogGenerationRequest{
		ID: "backlog_fee_alike", ProjectID: "p1", UnitID: "fee", RegistrySeq: job.RegistrySeq,
		SnapshotSeq: job.SnapshotSeq + 1, SnapshotHash: "sha256:" + strings.Repeat("0", 64),
	}, store.AppendCondition{AfterSeq: len(mustFacts(t, s, "fee")),
		Guard: &store.AppendGuard{Ledger: unitsLog, AfterSeq: len(registry), ProofType: store.FactBacklogGenerationGuard}}); err != nil {
		t.Fatal(err)
	}
	// 第二版按第一版的草稿原样出结果：内容一模一样，分不出来的是版本。
	// 结果要落本实例自己的账本：s.Log 是隔离账本，s.sharedLog() 指生成凭据所在的主账本。
	ledger := s.Log
	if s.Log.Prefix() != "" {
		ledger = s.sharedLog()
	}
	if _, err := ledger.Append(t.Context(), "fee", store.FactBacklogGenerationFinished, "i3-backlog", store.BacklogGenerationResult{
		ID: "backlog_fee_alike", Draft: &job.Current,
	}); err != nil {
		t.Fatal(err)
	}

	got := readItemStatus(t, handler, "/api/items/US-001?pbc=fee", RoleDA)
	if got.ReadOnly || strings.Contains(got.Backlog.Text, "历史") {
		t.Fatalf("最新一版被确认过，这一项就是当前口径，不该判成历史：%+v", got.Backlog)
	}
	if !got.Backlog.Confirmed {
		t.Fatalf("当前口径是已确认的那一版：%+v", got.Backlog)
	}
}

// 草稿里的工作项不一定只挂 Story：人工项的 Task 编号也从草稿来。
// 只认 Stories 的话，从需求池建出来的 Task 会被判成「不挂在 Backlog 上」，
// 也就核不了「依据的是哪一版、确认了没有」。这条钉住这一点。
func TestItemStatusCountsBacklogTasks(t *testing.T) {
	s, handler, job := statusFixture(t)
	confirmBacklog(t, s, handler, job.ID)
	// 从已确认的草稿里挑一条 Task：草稿没有 Task 时，这条用例本身也就无从谈起。
	// 需求池的 Task 用自己的编号体系（T-0xx / US-0n-Tm），草稿的 Task 编号（US-0nn-Tm）
	// 只说明它挂在草稿第几个 Story 下，按序位换算成需求池里对应 Story 的 Task（#161 验收）。
	var taskID string
	for _, task := range job.Current.Tasks {
		if task.ID != "" && task.ResponsibleType != "" && !strings.HasPrefix(task.ID, "US-") {
			taskID = task.ID
			break
		}
	}
	if taskID == "" {
		if taskID = poolTaskID(job.Current.Tasks, job.Current.Stories); taskID == "" {
			t.Skip("这一版草稿没有 Task，跳过")
		}
	}
	seedItem(t, s.Log, store.Item{
		ID: taskID, Title: "草稿派生的人工项", Kind: "Task", PBC: "fee",
		Type: "feature", Env: "test", Mode: "fast", Run: "idea", By: "BA", Owner: "仓管员",
		Accept: []string{"当领料单超期，则领料被冻结"}, Data: []string{"fee.claim.order"},
		AcceptBy: "BA 业务", ComplyBy: "SA 系统",
	})
	got := readItemStatus(t, handler, "/api/items/"+taskID+"?pbc=fee", RoleDA)
	if !strings.Contains(got.Backlog.Text, "Backlog 第") || got.Backlog.Revision == 0 {
		t.Fatalf("草稿派生的 Task 要点名依据的 Backlog 版本：%+v（task=%s）", got.Backlog, taskID)
	}
}

// poolTaskID 把草稿里挂在第 n 个 Story 下的第 m 条 Task 换成需求池的写法 US-0n-Tm；
// 草稿编号不是序位号（内容摘要编号）时换不出来，返回空串。
func poolTaskID(tasks []domain.BacklogTask, stories []domain.BacklogStory) string {
	for _, task := range tasks {
		pos := slices.Index(storyIDs(stories), task.StoryID)
		if task.ID == "" || pos < 0 {
			continue
		}
		if id := fmt.Sprintf("US-%02d-T1", pos+1); draftHasItem(domain.BacklogDraft{BacklogPlan: domain.BacklogPlan{Stories: stories, Tasks: tasks}}, id, []string{id}) {
			return id
		}
	}
	return ""
}

// 隔离实例（LEDGER_PREFIX 非空）里单元登记仍在服务主账本上：
// 读登记必须读主账本，否则本实例刚建的项目与单元查不到，
// 「依据的是哪一版 Backlog」会被判成「不挂在生成记录上」——接口不报错，只是悄悄判错。
func TestItemStatusReadsRegistryFromSharedLedger(t *testing.T) {
	fake := newFake()
	arrived := httptest.NewServer(fake)
	t.Cleanup(arrived.Close)
	client := dapr.New(arrived.URL)
	// 隔离账本 + 主账本：登记写主账本，单元事实与审批走隔离账本。
	isolated := store.New(client, "fake", "selftest/")
	log := store.New(client, "fake")
	// 服务上挂的账本就是隔离那本；主账本只作为「登记在哪」的事实来源。
	srv := NewServer(isolated, dapr.New(arrived.URL), NewSessions([]byte("test-key")), "dapr")
	isolated.Notify = srv.NotifyChange
	log.Notify = srv.NotifyChange

	// 登记要带项目：Backlog 生成记录按「项目 + 单元」认，没有项目的登记查不到单元。
	if _, err := log.Append(t.Context(), unitsLog, store.FactUnitCreated, "PA", store.Unit{
		ID: "fee", Name: "fee", Proj: "p1", Kind: "pbc",
	}); err != nil {
		t.Fatal(err)
	}
	// 四类单元制品落在隔离账本，BRD 是项目级的、落在主账本（预检正是分别从两本读）。
	backlogReadyDrafts(t, isolated)
	backlogBRD(t, log, "", "v0.1", "accepted", "# 项目需求\n")
	seedItem(t, isolated, store.Item{
		ID: "US-001", Title: "登记领料逾期", Kind: "Story", PBC: "fee",
		Type: "feature", Env: "test", Mode: "fast", Run: "idea", By: "BA", Owner: "x-fe",
		Accept: []string{"当领料单超期，则领料被冻结"}, Data: []string{"fee.claim.order"},
		AcceptBy: "BA 业务", ComplyBy: "SA 系统",
	})
	s, handler := signedReviewServer(t, srv, fake)

	// 登记只写进主账本，隔离账本里一条单元登记也没有：读到登记才说明读的是主账本那一本。
	// （隔离账本里会有项目级的 BRD 事实，所以只数登记类事实。）
	if own, err := isolated.Load(t.Context(), unitsLog); err == nil &&
		slices.ContainsFunc(own, func(f store.Fact) bool { return f.Type == store.FactUnitCreated }) {
		t.Fatal("前提不成立：隔离账本里不该有单元登记")
	}
	// 直接调 loadBacklogScope 要先自己铺好路径变量（只有 mux 才会填），否则拿到空 id。
	scopeReq := httptest.NewRequest("GET", backlogInputsPath, nil)
	scopeReq.SetPathValue("id", "p1")
	scopeReq.SetPathValue("unitID", "fee")
	scope, err := srv.loadBacklogScope(scopeReq)
	if err != nil {
		t.Fatalf("隔离实例要从主账本读登记：%v", err)
	}
	if scope.unit.Proj != "p1" {
		t.Fatalf("登记上的项目没读到：%+v", scope.unit)
	}
	preflight := backlogPreflight(t, handler, backlogInputsPath)
	if !preflight.Ready {
		t.Fatalf("前置检查要就绪：%+v", preflight.Inputs)
	}
	// 锁输入是跨账本事务：主账本登记一侧的 CAS 与隔离账本一侧的写入要一起成功。
	// 假 sidecar 的事务分支按精确 etag 判，跨账本那一步在这里写不进去，
	// 所以直接按接口用的形状把锁定事实落进隔离账本；后面的生成、读取仍走真接口。
	_, pins, err := srv.evaluateBacklogInputs(scope)
	if err != nil {
		t.Fatal(err)
	}
	locked, err := isolated.Append(t.Context(), "fee", store.FactBacklogInputsLocked, "PA", pins)
	if err != nil {
		t.Fatal(err)
	}
	// 跨账本写入会落两处证据：单元账本上的锁定事实，和主账本上的追加凭据（带单元、序号、哈希）。
	serve(t, srv.sharedLog(), "fake", unitsLog, store.FactBacklogInputsGuard, "PA",
		store.AppendProof{Ledger: "fee", Seq: locked.Seq, Hash: locked.Hash})

	// 快照哈希按接口的算法重算：预检只回序号与新鲜度，摘要不算给客户端。
	// 重新读一次 scope：主账本上刚多了一条凭据，锁定之前那份 registryFacts 里没有它。
	reloaded, err := srv.loadBacklogScope(scopeReq)
	if err != nil {
		t.Fatal(err)
	}
	history, err := reloaded.snapshots()
	if err != nil {
		t.Fatal(err)
	}
	// 锁定之后预检应给出这一份快照（同一份输入是幂等的）。
	after := backlogPreflight(t, handler, backlogInputsPath)
	if len(after.Snapshots) == 0 {
		t.Fatalf("锁定之后应有一份快照：%+v", after)
	}
	i := slices.IndexFunc(history, func(snapshot store.BacklogSnapshot) bool { return snapshot.Seq == after.Snapshots[0].Seq })
	if i < 0 {
		t.Fatalf("锁定的那条事实不在快照历史里：%+v", after.Snapshots)
	}
	snapshot := history[i]
	if snapshot.Hash != locked.Hash {
		t.Fatalf("快照哈希要与锁定事实一致：%+v / %+v", snapshot, locked)
	}
	s.StartBacklog = func(context.Context, string, wf.BacklogGenerationInput) error { return nil }
	// 生成预约同样要跨账本写：假 sidecar 不给这条路，所以只伪造预约事实与它在主账本上的凭据，
	// 形状与 reserveBacklogGeneration 一致——生成记录重放要对着凭据逐条核，缺一条就不认这次生成。
	job := store.BacklogGenerationRequest{
		ID: "backlog_fee_fake", ProjectID: snapshot.ProjectID, UnitID: snapshot.UnitID, RegistrySeq: snapshot.RegistrySeq,
		SnapshotSeq: snapshot.Seq, SnapshotHash: snapshot.Hash, WorkflowVersion: store.BacklogGenerationTrackedWorkflow,
	}
	requested, err := isolated.Append(t.Context(), "fee", store.FactBacklogGenerationRequested, "PA", job)
	if err != nil {
		t.Fatal(err)
	}
	serve(t, srv.sharedLog(), "fake", unitsLog, store.FactBacklogGenerationGuard, "PA",
		store.AppendProof{Ledger: "fee", Seq: requested.Seq, Hash: requested.Hash})
	// 生成的终态由 workflow 写：这里按同样的结果形状补一条，草稿里带上这一步要核的工作项。
	if _, err := isolated.Append(t.Context(), "fee", store.FactBacklogGenerationFinished, "i3-backlog", store.BacklogGenerationResult{
		ID:    job.ID,
		Draft: &domain.BacklogDraft{BacklogPlan: domain.BacklogPlan{Stories: []domain.BacklogStory{{ID: "US-001"}}}},
	}); err != nil {
		t.Fatal(err)
	}

	status := readItemStatus(t, handler, "/api/items/US-001?pbc=fee", RoleDA)
	if status.Backlog.Revision == 0 {
		t.Fatalf("隔离实例要读到主账本上的单元登记，才认得出这一项挂在哪一版 Backlog 上：%+v", status.Backlog)
	}
	if !strings.Contains(status.Backlog.Text, "Backlog 第") {
		t.Fatalf("要说出依据的 Backlog 版本：%+v", status.Backlog)
	}
}

// serve 用给定账本直接写一条事实。假 sidecar 的事务分支不给跨账本写入，
// 测试里要「按接口的形状铺好两条证据」时用它，不走两边一起提交的那条路。
func serve(t *testing.T, log *store.Store, _ string, pbc, typ, actor string, payload any) store.Fact {
	t.Helper()
	fact, err := log.Append(t.Context(), pbc, typ, actor, payload)
	if err != nil {
		t.Fatal(err)
	}
	return fact
}

// 编号按数字比：需求池建单用 US-01，草稿里 Story 是 US-001，逐字比会把 US-01 判成
// 「不挂在 Backlog 上」；反过来 US-100 又不能因为前缀像草稿第 1 个 Story 被认成它。
func TestDraftHasItemMatchesByNumber(t *testing.T) {
	// 草稿给的是序位号 US-01、US-02：需求池建单用的是两位的 US-01，逐字比对不上，按序位认。
	draft := domain.BacklogDraft{BacklogPlan: domain.BacklogPlan{
		Stories: []domain.BacklogStory{{ID: "US-01"}, {ID: "US-02"}},
		Tasks: []domain.BacklogTask{
			{ID: "US-01-T1", StoryID: "US-01"}, {ID: "US-02-T1", StoryID: "US-02"},
		},
	}}
	// 这一单元在账本上从 1 起编（US-01..US-03 是种子里这一单元的号）。
	fresh := []string{"T-011", "T-012", "US-01", "US-02", "US-03", "T-021"}
	for _, id := range []string{"US-01", "US-1", "US-02", "US-001-T1", "US-02-T1"} {
		if !draftHasItem(draft, id, fresh) {
			t.Fatalf("%s 应由这一版草稿派生", id)
		}
	}
	for _, id := range []string{"US-03", "US-100", "US-01-T9", "US-02-T2", "T-01", "US-0", ""} {
		if draftHasItem(draft, id, fresh) {
			t.Fatalf("%s 不该挂在这一版草稿上", id)
		}
	}

	// PRD 没写编号时草稿给的是内容摘要编号（US-<digest>）：序位不再等于编号，
	// 序位这一套不能拿来认，否则第 4 项（US-04）会被判成挂在前两个 Story 上（#161 验收）。
	digest := domain.BacklogDraft{BacklogPlan: domain.BacklogPlan{
		Stories: []domain.BacklogStory{{ID: "US-1A2B3C4D5E6F7081"}, {ID: "US-9F8E7D6C5B4A3021"}},
	}}
	for _, id := range []string{"US-01", "US-02", "US-04"} {
		if draftHasItem(digest, id, fresh) {
			t.Fatalf("%s 不该按序位挂到摘要编号的草稿上", id)
		}
	}
	if !draftHasItem(digest, "US-1A2B3C4D5E6F7081", nil) {
		t.Fatal("逐字命中的编号仍应认")
	}
}

// 需求池编号是账本级连号的：本账里先有种子 US-01..US-03，#161 验收的这一轮从 US-04 起编。
// 草稿写 US-001、US-002（PRD 原文）。按序位比会把 US-04 判成「挂在 4 个 Story 的草稿上」，
// 于是第一屏显示「这一项不挂在 Backlog 生成记录上」。偏移按连号段算：
// 这一轮的 04、05 是 1 处断开的一段，第 1 个 Story 对应 US-04。
func TestDraftHasItemMapsPoolNumbering(t *testing.T) {
	// 种子单元（US-01..US-03，Task 是 T-0xx）与验收单元（US-04、US-05）本是两本账，
	// 这里按「这一单元在账本上的号从 1 起编」分别验：种子段偏移 0，验收段偏移 3。
	seed := []string{"US-01", "US-02", "US-03", "T-011", "T-012"}
	accept := []string{"US-04", "US-05"}
	draft := domain.BacklogDraft{BacklogPlan: domain.BacklogPlan{
		Stories: []domain.BacklogStory{{ID: "US-001"}, {ID: "US-002"}},
		Tasks: []domain.BacklogTask{
			{ID: "US-001-T1", StoryID: "US-001"}, {ID: "US-002-T1", StoryID: "US-002"},
		},
	}}
	if !draftHasItem(draft, "US-01", seed) || draftHasItem(draft, "US-04", seed) {
		t.Fatal("种子段应按序位认 US-01、US-02，不该认 US-04")
	}
	if !draftHasItem(draft, "US-04", accept) || !draftHasItem(draft, "US-05", accept) {
		t.Fatal("这一轮的 US-04、US-05 应各自对应草稿的第 1、2 个 Story")
	}
	// US-002-T1 是草稿自己的 Task 编号。需求池接着账本编到 04、05 时，
	// US-002 在这个账上是「这一轮的第 2 个 Story」的旧写法，按序位认出来的 T1 不算这一轮的工作项——
	// 它在需求池这一单元里根本不存在，逐字命中不能替它背书（#161 验收：历史判据错位）。
	if draftHasItem(draft, "US-06", accept) || draftHasItem(draft, "US-05", seed) || draftHasItem(draft, "US-002-T1", accept) {
		t.Fatal("US-06 超出两个 Story；不在这一轮需求池编号里的草稿编号不认")
	}
	// 不在任何连号段里（前一个号不在这一单元账上）：偏移算不出来，不认。
	if draftHasItem(draft, "US-09", []string{"US-04", "US-05"}) {
		t.Fatal("前后都断开的编号不该按序位认")
	}
}

// 确认了 Backlog 又被要求再确认一次时（页面上的确认是幂等的，验收会再点一下）：
// 已确认版本的序号比草稿修订序号大，修订是 0，而执行拦不拦看的是「已确认版本是否仍适用」，
// 不拦就说明这一项挂在已确认的那一版上。执行状态这边也要按同一口径认：
// 否则确认过的项在需求池上写成「第 1 版 · 未确认」，发起过的项悄悄被判成没挂 Backlog（#161）。
func TestItemStatusTreatsConfirmedEditionAsCurrent(t *testing.T) {
	s, handler, job := statusFixture(t)
	seedItem(t, s.Log, store.Item{
		ID: "US-001", Title: "登记领料逾期", Kind: "Story", PBC: "fee",
		Type: "feature", Env: "test", Mode: "fast", Run: "idea", By: "BA", Owner: "x-fe",
		Accept: []string{"当领料单超期，则领料被冻结"}, Data: []string{"fee.claim.order"},
		AcceptBy: "BA 业务", ComplyBy: "SA 系统",
	})
	confirmBacklog(t, s, handler, job.ID)
	first := readItemStatus(t, handler, "/api/items/US-001?pbc=fee", RoleDA)
	if !first.Backlog.Confirmed || first.Backlog.Revision == 0 {
		t.Fatalf("确认过的项要标已确认并点名版本：%+v", first.Backlog)
	}
	// 再确认一次：幂等，返回的还是这一版。
	again := backlogRequest(t, handler, http.MethodPost,
		"/api/projects/p1/units/fee/backlog-generations/"+job.ID+"/confirmation", RolePA, nil, http.StatusOK)
	if !strings.Contains(again.Body.String(), `"confirmed":true`) {
		t.Fatalf("重复确认应保持已确认：%s", again.Body)
	}
	second := readItemStatus(t, handler, "/api/items/US-001?pbc=fee", RoleDA)
	if second.Backlog != first.Backlog {
		t.Fatalf("重复确认不该改变需求池上的版本说法：%+v → %+v", first.Backlog, second.Backlog)
	}
	if second.ReadOnly {
		t.Fatalf("重复确认不该把这一项判成历史版本：%+v", second)
	}
}

func TestEffectiveTaskItemSyncsParentStoryStatus(t *testing.T) {
	view := &store.View{
		Items: map[string]*store.Item{
			"US-01": {ID: "US-01", Kind: "Story", St: "done", Run: "waiting", Version: "1.0.2"},
			"US-02": {ID: "US-02", Kind: "Story", St: "done", Run: "tagged", Tag: "v1.0.1", Version: "1.0.3"},
			"US-03": {ID: "US-03", Kind: "Story", St: "doing", Run: "running", Step: 2},
			"US-04": {ID: "US-04", Kind: "Story", St: "doing", Run: "blocked", Blocked: "缺少字段口径"},
			"US-05": {ID: "US-05", Kind: "Story", St: "todo", Run: "idea"},
			"T-011": {ID: "T-011", Kind: "Task", Parent: "US-01", St: "todo", Run: "idea"},
			"T-021": {ID: "T-021", Kind: "Task", Parent: "US-02", St: "todo", Run: "idea"},
			"T-031": {ID: "T-031", Kind: "Task", Parent: "US-03", St: "todo", Run: "idea"},
			"T-041": {ID: "T-041", Kind: "Task", Parent: "US-04", St: "todo", Run: "idea"},
			"T-051": {ID: "T-051", Kind: "Task", Parent: "US-05", St: "todo", Run: "idea"},
			"T-101": {ID: "T-101", Kind: "Task", Parent: "", St: "todo", Run: "idea"},
		},
	}

	if got := effectiveTaskItem(view, view.Items["T-011"]); got.Run != "verified" || got.St != "done" || got.Version != "1.0.2" {
		t.Fatalf("父 Story 待打 tag 时子 Task 应同步为已完成：%+v", got)
	}
	if got := effectiveTaskItem(view, view.Items["T-021"]); got.Run != "tagged" || got.St != "done" || got.Tag != "v1.0.1" {
		t.Fatalf("父 Story 已打 tag 时子 Task 应同步为已打 tag：%+v", got)
	}
	if got := effectiveTaskItem(view, view.Items["T-031"]); got.Run != "running" || got.St != "doing" || got.Step != 2 {
		t.Fatalf("父 Story 执行中时子 Task 应同步为执行中：%+v", got)
	}
	if got := effectiveTaskItem(view, view.Items["T-041"]); got.Run != "blocked" || got.Blocked != "缺少字段口径" {
		t.Fatalf("父 Story 受阻时子 Task 应同步为受阻：%+v", got)
	}
	if got := effectiveTaskItem(view, view.Items["T-051"]); got.Run != "idea" || got.St != "todo" {
		t.Fatalf("父 Story 未启动时子 Task 应保持待领：%+v", got)
	}
	if got := effectiveTaskItem(view, view.Items["T-101"]); got.Run != "idea" || got.St != "todo" {
		t.Fatalf("无父 Story 的独立 Task 不应被改写：%+v", got)
	}
}
