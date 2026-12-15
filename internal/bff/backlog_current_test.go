package bff

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// Backlog 清单 → 明细与显式「设为当前版本」（Gitee #IL2RJ9）。
//
// 判据分三层：
//   - 清单每行说什么（版本、时间、提交人、计数、状态、确认、当前、能不能执行）；
//   - 当前版本只有一处来源：服务端投影，接口读回的与执行拦截用的是同一句理由；
//   - 切换要落一条独立事实、要工作台签名会话，并发切换只能有一个成功。

const (
	backlogListPath    = "/api/projects/p1/units/fee/backlog-list"
	backlogCurrentPath = "/api/projects/p1/units/fee/backlog-current"
)

type backlogListView struct {
	UnitID      string                 `json:"unitId"`
	ProjectID   string                 `json:"projectId"`
	Seq         int                    `json:"seq"`
	Current     *backlogCurrentStatus  `json:"current"`
	Generations []backlogGenerationRow `json:"generations"`
}

type backlogCurrentReply struct {
	UnitID       string                `json:"unitId"`
	GenerationID string                `json:"generationId"`
	Edition      int                   `json:"edition"`
	Previous     string                `json:"previous"`
	Current      *backlogCurrentStatus `json:"current"`
}

func readBacklogList(t *testing.T, handler http.Handler) backlogListView {
	t.Helper()
	got := backlogRequest(t, handler, http.MethodGet, backlogListPath, RoleBA, nil, http.StatusOK)
	var view backlogListView
	if err := json.Unmarshal(got.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if view.UnitID != "fee" || view.ProjectID != "p1" {
		t.Fatalf("清单要点名单元与项目：%s", got.Body)
	}
	return view
}

// addBacklogGeneration 直接落一版新的生成记录：预约凭据落主账本，结果落单元账本，
// 与真实生成走的是同一条链（ProjectBacklogGenerations 只认带凭据的预约）。
func addBacklogGeneration(t *testing.T, s *Server, job store.BacklogGeneration, id string, draft domain.BacklogDraft) store.BacklogGeneration {
	t.Helper()
	registry := mustFacts(t, s, unitsLog)
	if _, err := s.Log.Append(t.Context(), job.UnitID, store.FactBacklogGenerationRequested, "PA", store.BacklogGenerationRequest{
		ID: id, ProjectID: job.ProjectID, UnitID: job.UnitID, RegistrySeq: job.RegistrySeq,
		SnapshotSeq: job.SnapshotSeq, SnapshotHash: job.SnapshotHash,
	}, store.AppendCondition{AfterSeq: len(mustFacts(t, s, job.UnitID)),
		Guard: &store.AppendGuard{Ledger: unitsLog, AfterSeq: len(registry), ProofType: store.FactBacklogGenerationGuard}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Log.Append(t.Context(), job.UnitID, store.FactBacklogGenerationFinished, "i3-backlog", store.BacklogGenerationResult{
		ID: id, Draft: &draft,
	}); err != nil {
		t.Fatal(err)
	}
	jobs, err := store.ProjectBacklogGenerations(job.ProjectID, job.UnitID, unitsLog,
		mustFacts(t, s, unitsLog), mustFacts(t, s, job.UnitID))
	if err != nil || len(jobs) < 2 || jobs[0].ID != id {
		t.Fatalf("新一版应排在清单首行：%+v，%v", jobs, err)
	}
	return jobs[0]
}

func rowByID(t *testing.T, list backlogListView, id string) backlogGenerationRow {
	t.Helper()
	for _, row := range list.Generations {
		if row.ID == id {
			return row
		}
	}
	t.Fatalf("清单里没有 %s：%+v", id, list.Generations)
	return backlogGenerationRow{}
}

// 清单默认就是清单：一版一行，带版本、时间、提交人、计数、状态、确认与「是不是当前」。
// 只有一版时那一版就是当前版本（按旧口径推出的，如实标成未显式设定）。
func TestBacklogListShowsEveryEditionAndCurrent(t *testing.T) {
	s, _, handler, fake := prototypeReviewFixture(t)
	s, handler = signedReviewServer(t, s, fake)
	job := editableBacklog(t, s, handler)

	list := readBacklogList(t, handler)
	if len(list.Generations) != 1 || list.Seq < 1 {
		t.Fatalf("单版本应只有一行，且带上账本序号：%+v", list)
	}
	row := list.Generations[0]
	if row.ID != job.ID || row.Edition != 1 || !row.HasDraft {
		t.Fatalf("第一版的版本信息不对：%+v", row)
	}
	if !row.Current || row.CurrentExplicit {
		t.Fatalf("没显式切换过时，最新一版有草稿就是当前版本（非显式）：%+v", row)
	}
	if list.Current == nil || list.Current.GenerationID != job.ID || list.Current.Edition != 1 || list.Current.Explicit {
		t.Fatalf("清单头部的当前版本要与行一致：%+v", list.Current)
	}
	if row.By == "" || row.At == "" || row.StoryCount == 0 || row.TestCount == 0 {
		t.Fatalf("一行要能看出谁在什么时候生成了什么：%+v", row)
	}
	if row.Confirmed || row.Executable || !strings.Contains(row.NotExecutableReason, "还没有确认") {
		t.Fatalf("未确认的当前版本不能执行，理由要说是没确认：%+v", row)
	}

	confirmBacklog(t, s, handler, job.ID)
	list = readBacklogList(t, handler)
	row = rowByID(t, list, job.ID)
	if !row.Confirmed || !row.ConfirmedCurrent || row.ConfirmedBy != "PA" || !row.Executable || row.NotExecutableReason != "" {
		t.Fatalf("确认之后当前版本就是可执行依据：%+v", row)
	}

	// 再来一版：清单首行是新版本，旧版变成「已被取代」，两行都还在。
	next := job.Current
	addBacklogGeneration(t, s, job, "backlog_fee_v2", next)
	list = readBacklogList(t, handler)
	if len(list.Generations) != 2 || list.Generations[0].ID != "backlog_fee_v2" ||
		list.Generations[0].Edition != 2 || list.Generations[1].Edition != 1 {
		t.Fatalf("清单按版本从新到旧一行一版：%+v", list.Generations)
	}
	fresh := rowByID(t, list, "backlog_fee_v2")
	if !fresh.Current || fresh.CurrentExplicit || fresh.Executable {
		t.Fatalf("新版本是当前版本（未显式设定），但未确认不能执行：%+v", fresh)
	}
	old := rowByID(t, list, job.ID)
	if old.Current || !old.Historical || old.Executable || !strings.Contains(old.NotExecutableReason, "已被取代") {
		t.Fatalf("被新版本取代的旧版是历史版：%+v", old)
	}
}

// 「设为当前版本」落一条独立事实、回读即生效，且需要工作台签名会话：
// 未签名时 403，账本一条事实都不多。
func TestSetBacklogCurrentLedgersAndRequiresSession(t *testing.T) {
	s, _, handler, fake := prototypeReviewFixture(t)
	s, handler = signedReviewServer(t, s, fake)
	job := editableBacklog(t, s, handler)
	addBacklogGeneration(t, s, job, "backlog_fee_v2", job.Current)

	list := readBacklogList(t, handler)
	before := len(mustFacts(t, s, "fee"))

	anonymous := backlogRequest(t, handler, http.MethodPost, backlogCurrentPath, "", map[string]any{
		"generationId": job.ID, "expectedSeq": list.Seq,
	}, http.StatusForbidden)
	if anonymous.Body.Len() == 0 {
		t.Fatal("越权也要说明原因")
	}
	if len(mustFacts(t, s, "fee")) != before {
		t.Fatal("越权不能落账")
	}

	got := signedRequest(t, s, http.MethodPost, backlogCurrentPath, RoleBA, map[string]any{
		"generationId": job.ID, "expectedSeq": list.Seq,
	})
	if got.Code != http.StatusOK {
		t.Fatalf("切换应成功：%d %s", got.Code, got.Body)
	}
	var reply backlogCurrentReply
	if err := json.Unmarshal(got.Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	if reply.GenerationID != job.ID || reply.Edition != 1 || reply.Previous != "backlog_fee_v2" ||
		reply.Current == nil || !reply.Current.Explicit || reply.Current.By != "BA" || reply.Current.At == "" {
		t.Fatalf("切换回执要说明切到哪一版、上一版是谁、谁切的：%s", got.Body)
	}

	facts := mustFacts(t, s, "fee")
	if len(facts) != before+1 || facts[len(facts)-1].Type != store.FactBacklogCurrentSelected {
		t.Fatalf("切换应只追加一条 backlog.current.selected：%+v", facts[len(facts)-1])
	}
	var saved store.BacklogCurrentSelection
	if err := json.Unmarshal(facts[len(facts)-1].Payload, &saved); err != nil ||
		saved.GenerationID != job.ID || saved.Edition != 1 || saved.By != "BA" {
		t.Fatalf("落账内容：%+v，%v", saved, err)
	}
	// 既有事实一条不改：版本线、确认事实都还在。
	if facts[len(facts)-2].Type == store.FactBacklogCurrentSelected {
		t.Fatal("切换不该改写上一条事实")
	}

	list = readBacklogList(t, handler)
	if list.Current == nil || list.Current.GenerationID != job.ID || !list.Current.Explicit || list.Current.By != "BA" {
		t.Fatalf("回读清单应看到显式的当前版本：%+v", list.Current)
	}
	old := rowByID(t, list, job.ID)
	if !old.Current || !old.CurrentExplicit || old.Executable {
		t.Fatalf("切回旧版后它是当前版本，但没确认不能执行：%+v", old)
	}
	if fresh := rowByID(t, list, "backlog_fee_v2"); fresh.Current {
		t.Fatalf("新版本不再是当前版本：%+v", fresh)
	}
}

// 切换的两种失败：指向不存在的记录（404）、那一版还没草稿（409），都不落账。
// 账本在切换期间被别人动过（序号对不上）同样拒绝，不替人接受别人的改动。
func TestSetBacklogCurrentRejectsBadTargetsAndStaleLedger(t *testing.T) {
	s, _, handler, fake := prototypeReviewFixture(t)
	s, handler = signedReviewServer(t, s, fake)
	job := editableBacklog(t, s, handler)
	// 一版只预约、还没跑出草稿的记录：不能拿来当执行依据。
	registry := mustFacts(t, s, unitsLog)
	if _, err := s.Log.Append(t.Context(), "fee", store.FactBacklogGenerationRequested, "PA", store.BacklogGenerationRequest{
		ID: "backlog_fee_queued", ProjectID: "p1", UnitID: "fee", RegistrySeq: job.RegistrySeq,
		SnapshotSeq: job.SnapshotSeq, SnapshotHash: job.SnapshotHash,
	}, store.AppendCondition{AfterSeq: len(mustFacts(t, s, "fee")),
		Guard: &store.AppendGuard{Ledger: unitsLog, AfterSeq: len(registry), ProofType: store.FactBacklogGenerationGuard}}); err != nil {
		t.Fatal(err)
	}

	before := len(mustFacts(t, s, "fee"))
	missing := signedRequest(t, s, http.MethodPost, backlogCurrentPath, RoleBA, map[string]any{"generationId": "backlog_absent"})
	if missing.Code != http.StatusNotFound {
		t.Fatalf("不存在的生成记录应 404：%d %s", missing.Code, missing.Body)
	}
	noDraft := signedRequest(t, s, http.MethodPost, backlogCurrentPath, RoleBA, map[string]any{"generationId": "backlog_fee_queued"})
	if noDraft.Code != http.StatusConflict || !strings.Contains(noDraft.Body.String(), "还没有生成出草稿") {
		t.Fatalf("没有草稿的版本不能设为当前：%d %s", noDraft.Code, noDraft.Body)
	}
	blank := signedRequest(t, s, http.MethodPost, backlogCurrentPath, RoleBA, map[string]any{"generationId": "  "})
	if blank.Code != http.StatusBadRequest {
		t.Fatalf("缺 generationId 应 400：%d %s", blank.Code, blank.Body)
	}
	if len(mustFacts(t, s, "fee")) != before {
		t.Fatal("失败的切换不能落账")
	}

	// 读清单拿到序号，之后账本又长了一条：拿旧序号切换必须被拒。
	list := readBacklogList(t, handler)
	if _, err := s.Log.Append(t.Context(), "fee", store.FactItemCreated, "BA", map[string]any{
		"id": "US-999", "title": "并发期间的改动", "pbc": "fee", "kind": "Story",
	}); err != nil {
		t.Fatal(err)
	}
	stale := signedRequest(t, s, http.MethodPost, backlogCurrentPath, RoleBA, map[string]any{
		"generationId": job.ID, "expectedSeq": list.Seq,
	})
	if stale.Code != http.StatusConflict || !strings.Contains(stale.Body.String(), "账本已更新") {
		t.Fatalf("序号过期应 409 并让人刷新：%d %s", stale.Code, stale.Body)
	}
	if len(mustFacts(t, s, "fee")) != before+1 {
		t.Fatal("被拒的切换不能落账")
	}
}

// 并发切换：两人拿同一个序号同时切不同版本，只能有一个成功，另一个 409 重新读清单。
func TestSetBacklogCurrentConcurrentOnlyOneWins(t *testing.T) {
	s, _, handler, fake := prototypeReviewFixture(t)
	s, handler = signedReviewServer(t, s, fake)
	job := editableBacklog(t, s, handler)
	addBacklogGeneration(t, s, job, "backlog_fee_v2", job.Current)
	list := readBacklogList(t, handler)
	before := len(mustFacts(t, s, "fee"))

	var wg sync.WaitGroup
	statuses := make(chan int, 2)
	for _, id := range []string{job.ID, "backlog_fee_v2"} {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			statuses <- signedRequest(t, s, http.MethodPost, backlogCurrentPath, RoleBA, map[string]any{
				"generationId": id, "expectedSeq": list.Seq,
			}).Code
		}(id)
	}
	wg.Wait()
	close(statuses)
	first, second := <-statuses, <-statuses
	if first+second != http.StatusOK+http.StatusConflict || (first != http.StatusOK && second != http.StatusOK) {
		t.Fatalf("并发切换只能有一个成功：%d / %d", first, second)
	}
	facts := mustFacts(t, s, "fee")
	if len(facts) != before+1 || facts[len(facts)-1].Type != store.FactBacklogCurrentSelected {
		t.Fatalf("只该落一条切换事实：%+v", facts[before:])
	}
}

// 切换之后，工作项执行准入按新的当前版本校验：
// 切到已确认的旧版，执行放行；切回未确认的新版，执行按它拦下。
func TestSetBacklogCurrentChangesItemAdmission(t *testing.T) {
	s, _, handler, fake := prototypeReviewFixture(t)
	s, handler = signedReviewServer(t, s, fake)
	job := editableBacklog(t, s, handler)
	// 两个工作项：第一次被拦下时不落执行事实，第二次发起要用另一个项。
	for _, id := range []string{"US-02", "US-03"} {
		seedItem(t, s.Log, store.Item{
			ID: id, Title: "打印凭条 " + id, Kind: "Story", PBC: "fee",
			Type: "feature", Env: "test", Mode: "fast", Run: "idea", By: "BA",
			Accept: []string{"当领料已完成 1 次，则打印凭条留痕"}, Data: []string{"fee.claim.print"},
			AcceptBy: "BA 业务", ComplyBy: "SA 系统",
		})
	}
	confirmBacklog(t, s, handler, job.ID)
	addBacklogGeneration(t, s, job, "backlog_fee_v2", job.Current)

	// 新版本有草稿但没确认：它是当前版本，这一项不能进执行。
	blocked := backlogRequest(t, handler, http.MethodPost, "/api/items/US-02/run?pbc=fee", RoleDA, nil, http.StatusBadRequest)
	if !strings.Contains(blocked.Body.String(), "backlog_fee_v2") {
		t.Fatalf("拦下要点名依据的是哪一版：%s", blocked.Body)
	}
	// 切到已确认的第 1 版：执行按这一版校验，放行。
	if got := signedRequest(t, s, http.MethodPost, backlogCurrentPath, RoleBA, map[string]any{
		"generationId": job.ID,
	}); got.Code != http.StatusOK {
		t.Fatalf("切换应成功：%d %s", got.Code, got.Body)
	}
	backlogRequest(t, handler, http.MethodPost, "/api/items/US-02/run?pbc=fee", RoleDA, nil, http.StatusAccepted)
	// 切回未确认的新版：执行再次被拦下，理由换成了新版本没确认。
	if got := signedRequest(t, s, http.MethodPost, backlogCurrentPath, RoleBA, map[string]any{
		"generationId": "backlog_fee_v2",
	}); got.Code != http.StatusOK {
		t.Fatalf("切回新版本应成功：%d %s", got.Code, got.Body)
	}
	again := backlogRequest(t, handler, http.MethodPost, "/api/items/US-03/run?pbc=fee", RoleDA, nil, http.StatusBadRequest)
	if !strings.Contains(again.Body.String(), "backlog_fee_v2") {
		t.Fatalf("切回之后按新版本拦下：%s", again.Body)
	}
}

// 进入非当前版本的明细：接口说清「不是当前版本」，执行入口用同一句话拒绝。
func TestBacklogDetailAndRunRejectNonCurrentVersion(t *testing.T) {
	s, _, handler, fake := prototypeReviewFixture(t)
	s, handler = signedReviewServer(t, s, fake)
	job := editableBacklog(t, s, handler)
	confirmBacklog(t, s, handler, job.ID)
	addBacklogGeneration(t, s, job, "backlog_fee_v2", job.Current)
	if got := signedRequest(t, s, http.MethodPost, backlogCurrentPath, RoleBA, map[string]any{
		"generationId": job.ID,
	}); got.Code != http.StatusOK {
		t.Fatalf("切换应成功：%d %s", got.Code, got.Body)
	}

	// 老版本（不是最新一版）的明细：点名是第 1 版、当前版本是第 1 版，可以执行。
	old := signedRequest(t, s, http.MethodGet, backlogGenerationPath+"/"+job.ID, RoleBA, nil)
	var oldView struct {
		Edition             int                   `json:"edition"`
		Current             bool                  `json:"current"`
		Historical          bool                  `json:"historical"`
		CanExecute          bool                  `json:"canExecute"`
		NotExecutableReason string                `json:"notExecutableReason"`
		CurrentVersion      *backlogCurrentStatus `json:"currentVersion"`
	}
	if old.Code != http.StatusOK || json.Unmarshal(old.Body.Bytes(), &oldView) != nil {
		t.Fatalf("读明细失败：%d %s", old.Code, old.Body)
	}
	if oldView.Edition != 1 || !oldView.Current || oldView.Historical || !oldView.CanExecute ||
		oldView.CurrentVersion == nil || oldView.CurrentVersion.GenerationID != job.ID {
		t.Fatalf("当前版本明细要说自己是当前且可执行：%+v", oldView)
	}

	// 新版本明细：不是当前版本，不能执行，理由与清单、执行拦截同一句。
	fresh := signedRequest(t, s, http.MethodGet, backlogGenerationPath+"/backlog_fee_v2", RoleBA, nil)
	var freshView struct {
		Edition             int                   `json:"edition"`
		Current             bool                  `json:"current"`
		Historical          bool                  `json:"historical"`
		CanExecute          bool                  `json:"canExecute"`
		NotExecutableReason string                `json:"notExecutableReason"`
		CurrentVersion      *backlogCurrentStatus `json:"currentVersion"`
	}
	if fresh.Code != http.StatusOK || json.Unmarshal(fresh.Body.Bytes(), &freshView) != nil {
		t.Fatalf("读明细失败：%d %s", fresh.Code, fresh.Body)
	}
	if freshView.Edition != 2 || freshView.Current || freshView.Historical || freshView.CanExecute ||
		!strings.Contains(freshView.NotExecutableReason, "不是当前版本") ||
		freshView.CurrentVersion == nil || freshView.CurrentVersion.GenerationID != job.ID {
		t.Fatalf("非当前版本明细要说明原因与当前版本：%+v", freshView)
	}

	// 最新一版能走到执行准备（它不是历史记录），但已经被当前版本挡下：
	// 拦下的理由先说「不是当前版本」，不先说「还没确认」。
	planPath := backlogGenerationPath + "/backlog_fee_v2/run-plan"
	before := len(mustFacts(t, s, "fee"))
	plan := signedRequest(t, s, http.MethodPost, planPath, RoleDA, map[string]any{
		"environment": "test", "excludedStoryIds": []string{},
	})
	if plan.Code != http.StatusConflict || !strings.Contains(plan.Body.String(), "不是当前版本") ||
		strings.Contains(plan.Body.String(), "还没有确认") {
		t.Fatalf("非当前版本发起执行要被拒，且理由先说是版本口径：%d %s", plan.Code, plan.Body)
	}
	if len(mustFacts(t, s, "fee")) != before {
		t.Fatal("预览执行范围不能写账本")
	}

	// 切成当前版本之后，同一个请求换了结论：不再因为「版本」被拦。
	if got := signedRequest(t, s, http.MethodPost, backlogCurrentPath, RoleBA, map[string]any{
		"generationId": "backlog_fee_v2",
	}); got.Code != http.StatusOK {
		t.Fatalf("切换应成功：%d %s", got.Code, got.Body)
	}
	plan = signedRequest(t, s, http.MethodPost, planPath, RoleDA, map[string]any{
		"environment": "test", "excludedStoryIds": []string{},
	})
	if plan.Code == http.StatusConflict && strings.Contains(plan.Body.String(), "不是当前版本") {
		t.Fatalf("切成当前版本后不该再按版本拦：%s", plan.Body)
	}
}

// 清单的单版本结论：只有一版时它就是当前版本，页面据此直接进明细。
func TestBacklogListSingleVersionIsCurrent(t *testing.T) {
	s, _, handler, fake := prototypeReviewFixture(t)
	s, handler = signedReviewServer(t, s, fake)
	job := editableBacklog(t, s, handler)
	confirmBacklog(t, s, handler, job.ID)
	list := readBacklogList(t, handler)
	if len(list.Generations) != 1 || !list.Generations[0].Current || list.Generations[0].Historical {
		t.Fatalf("单版本清单：%+v", list.Generations)
	}
	if list.Current == nil || list.Current.GenerationID != job.ID || list.Current.Edition != 1 {
		t.Fatalf("当前版本要指向唯一那一版：%+v", list.Current)
	}
}
