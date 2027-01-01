package bff

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 按已确认草稿生成工作项（Gitee #IL46D0）。
//
// 背景：确认 Backlog（backlog.generation.confirmed）只记「哪一版是当前口径」，
// 与「工作项存在」之间原来没有任何机制连接。对话里的模型只能另行逐条建单、
// 再补准入输入；系统提示词里的链路也跳过了这一步，读起来像「确认完就能启动」。
//
// 这里把这段接上，并且刻意复用既有落账路径：
//   - 工作项仍落 store.FactItemCreated，验收口径 / 数据范围 / 责任人随同一条
//     创建事实一起落账——与 POST /api/tasks 建单、backlog.md 导入的口径一致。
//     因此不新增事实类型，也不需要另补 item.admit.inputs：建单那一刻输入就是齐的。
//     这与「建单只记需求、准入在发起时判」不冲突，只是这次把输入一次给全。
//   - 准入判据一条都不放宽：能不能进流水线仍由 domain.Admit 在发起执行时判；
//     这里只是在生成前按同一份判据自检，缺必需输入的条目失败并说清缺什么。
//
// 幂等键：backlog-materialize/<unitId>/<generationId>/<storyId>。
// 它由「哪个单元的哪一版生成记录的哪条 Story」唯一确定，不含时间戳与随机数。
// 去重不靠账本 OpID 的短期窗口，而是每次写入前重读投影，按工作项出处
// （ItemSource.Backlog）与标题判「这条 Story 已经落过没有」，再在单元账本 CAS
// 下追加。并发冲突后重读重判，因此同一版草稿生成两次、两个人同时点，
// 都只会得到同一组工作项。

// backlogMaterializeRequest 是「按已确认草稿生成工作项」的请求体。
//
// 三个字段都是可选默认值，语义与 backlog.md 导入表单同源：草稿里没写数据范围
// 的 Story 用这里给的数据范围；责任人同理。都不传时用与导入表单一致的默认值。
type backlogMaterializeRequest struct {
	AcceptBy string   `json:"acceptBy"`
	ComplyBy string   `json:"complyBy"`
	Data     []string `json:"data"`
}

// backlogMaterializeOutcome 是一条 Story 的落账结论。
//
// Status 只有 created / skipped / failed 三种：
//   - created：这次真的落了 item.created；
//   - skipped：已经落过（同源重复生成，或已有人工建的同名工作项）；
//   - failed：这一条缺必需输入，没有落账，Reason 说清缺什么。
//
// 三种都逐条给出，不静默跳过。
type backlogMaterializeOutcome struct {
	ClauseIDs  []string `json:"clauseIds,omitempty"`
	ProtoPages []string `json:"protoPages,omitempty"`
	StoryID    string   `json:"storyId"`
	Title      string   `json:"title,omitempty"`
	ItemID     string   `json:"itemId,omitempty"`
	Status     string   `json:"status"`
	Reason     string   `json:"reason,omitempty"`
	Accept     []string `json:"accept,omitempty"`
	Data       []string `json:"data,omitempty"`
	AcceptBy   string   `json:"acceptBy,omitempty"`
	ComplyBy   string   `json:"complyBy,omitempty"`
	// AdmitPass 是按同一份准入判据自检的结论；AdmitMissing 是硬项里仍缺的标签。
	AdmitPass    bool     `json:"admitPass"`
	AdmitMissing []string `json:"admitMissing,omitempty"`
}

// backlogMaterializeReport 是一次生成动作的完整结果。
type backlogMaterializeReport struct {
	UnitID          string                      `json:"unitId"`
	ProjectID       string                      `json:"projectId"`
	GenerationID    string                      `json:"generationId"`
	Edition         int                         `json:"edition"`
	ConfirmationSeq int                         `json:"confirmationSeq"`
	Items           []backlogMaterializeOutcome `json:"items"`
	Created         int                         `json:"created"`
	Skipped         int                         `json:"skipped"`
	Failed          int                         `json:"failed"`
	// Replayed 说明这次没有新增任何工作项（全部已存在）：重跑得到同一组结果。
	Replayed bool `json:"replayed"`
}

const (
	backlogMaterializeDefaultAcceptBy = "BA 业务"
	backlogMaterializeDefaultComplyBy = "SA 系统"
	backlogMaterializeAttempts        = 6
	backlogMaterializeTitleLimit      = 80
	// backlogMaterializeAction 是工作项编号幂等键的动作段，也是出处里记的来源名。
	backlogMaterializeAction = "backlog-materialize"
)

// materializeBacklogItems 是 POST …/backlog-generations/{generationID}/items。
//
// 前置只有一条：这一版草稿已经确认（确认是生成工作项的前置，不是可选项）。
// 未确认、没有草稿、生成记录不属于当前登记，都如实拒绝且不落任何事实。
// 权限挂 ActBacklog（需求内容）并要求签名会话，与确认、锁定同一条规矩。
func (s *Server) materializeBacklogItems(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActBacklog); err != nil {
		return err
	}
	if err := c.requireSigned(); err != nil {
		return err
	}
	var in backlogMaterializeRequest
	if err := decodeOptionalBacklogActionJSON(w, r, &in); err != nil {
		return err
	}
	scope, job, err := s.loadRunnableBacklog(r, w)
	if err != nil || job == nil {
		return err
	}
	if !domain.ConfirmedEdition(job.Revision, job.Confirmed) || job.ConfirmedDraft == nil {
		// 确认前不生成：没确认的版本没有固定口径，生成出来的工作项说不清依据哪一版。
		return backlogRunConflict(w, "这一版 Backlog 还没有确认：确认是生成工作项的前置")
	}
	report, err := s.materializeBacklogDraft(r.Context(), scope, *job, c.Role.String(), in)
	if err != nil {
		return writeBacklogDraftActionError(w, err)
	}
	writeJSON(w, http.StatusOK, report)
	return nil
}

// materializeBacklogDraft 把一版已确认草稿落成工作项，并按 Story 顺序逐条给出结论。
//
// 只有「读不到锁定输入」这类判不了的情况才返回错误：那时连数据范围都无从核对，
// 不该编一个出来。单条 Story 的输入缺口不算整体错误，记进该条目的 failed。
func (s *Server) materializeBacklogDraft(ctx context.Context, scope backlogScope, job store.BacklogGeneration,
	actor string, in backlogMaterializeRequest) (backlogMaterializeReport, error) {
	draft := *job.ConfirmedDraft

	// 数据范围只在锁定的输入里找：用例自己的「数据」字段，或锁定 AD 正文里真实
	// 出现过的库表标识。绝不按标题猜表名——那是编造。
	sources, err := s.BacklogGenerationSources(ctx, s.Log, job.BacklogGenerationRequest)
	if err != nil {
		return backlogMaterializeReport{}, err
	}
	// 人工用例的「为什么只能人工」来自原文：读回锁定输入才能补齐，与页面投影同源。
	if draft.BacklogChecks.HasMissingManualReasons() {
		draft.BacklogChecks = draft.BacklogChecks.RecoverBacklogManualReasons(sources)
	}
	adText := ""
	for _, source := range sources {
		if source.Kind == string(domain.AD) {
			adText = source.Text
		}
	}

	acceptBy := strings.TrimSpace(in.AcceptBy)
	if acceptBy == "" {
		acceptBy = backlogMaterializeDefaultAcceptBy
	}
	complyBy := strings.TrimSpace(in.ComplyBy)
	if complyBy == "" {
		complyBy = backlogMaterializeDefaultComplyBy
	}
	defaultData := cleanInputs(in.Data)

	units, err := s.loadUnits(ctx)
	if err != nil {
		return backlogMaterializeReport{}, err
	}
	floor, err := s.historicalItemNumber(ctx, scope.unit.ID, units)
	if err != nil {
		return backlogMaterializeReport{}, err
	}

	outcomes := make([]backlogMaterializeOutcome, len(draft.Stories))
	decided := make([]bool, len(draft.Stories))
	// createdByStory 记录本次调用真正落过账的 Story：并发冲突后重读时这些条目
	// 会被投影当成「已存在」，报告仍应按 created 记，不能把自家写入说成早就存在。
	createdByStory := map[string]string{}

	for range backlogMaterializeAttempts {
		facts, err := s.Log.Load(ctx, scope.unit.ID)
		if err != nil {
			return backlogMaterializeReport{}, err
		}
		view, err := store.Project(scope.unit.ID, facts)
		if err != nil {
			return backlogMaterializeReport{}, err
		}
		var pending []int
		for i, story := range draft.Stories {
			if decided[i] {
				continue
			}
			if exists, itemID, reason := existingBacklogItem(view, job.ID, story); exists {
				outcome := s.measuredBacklogOutcome(view, backlogMaterializeOutcome{
					StoryID: story.ID, Title: story.Title, ItemID: itemID, Status: "skipped", Reason: reason,
				})
				if mine, ok := createdByStory[story.ID]; ok {
					outcome.ItemID, outcome.Status, outcome.Reason = mine, "created", ""
				}
				outcomes[i], decided[i] = outcome, true
				continue
			}
			pending = append(pending, i)
		}
		if len(pending) == 0 {
			break
		}

		retry := false
		for _, i := range pending {
			story := draft.Stories[i]
			if !domain.ValidBacklogDataScope(sources, story.DataScope) {
				story.DataScope = nil
			}
			item, outcome, ok := s.buildBacklogItem(view, scope.unit.ID, job, story, acceptBy, complyBy, defaultData, adText, actor)
			if !ok {
				outcomes[i], decided[i] = outcome, true
				continue
			}
			op, err := scopedItemOperation(backlogMaterializeAction, Role(actor),
				[]string{scope.unit.ID, job.ID, story.ID}, store.ItemCreated{Item: item})
			if err != nil {
				return backlogMaterializeReport{}, err
			}
			item.ID, err = s.reserveItemNumber(ctx, op, floor, manualItemNumberLimit)
			if err != nil {
				return backlogMaterializeReport{}, err
			}
			floor++
			item.At = nowStamp()
			// 输入齐了才落账：一条 item.created 同时固化验收口径、数据范围与责任人，
			// 不会出现「工作项有了、准入输入没跟上」的半条链。
			fact, err := s.Log.Append(ctx, scope.unit.ID, store.FactItemCreated, actor,
				store.ItemCreated{Item: item}, store.AppendCondition{AfterSeq: len(facts)})
			if errors.Is(err, store.ErrSnapshotChanged) {
				// 账本被别的事实推了一把：整轮重读重判，已落过的条目下一轮按出处识别出来。
				retry = true
				break
			}
			if err != nil {
				return backlogMaterializeReport{}, err
			}
			// 同一轮里后续条目要接着新游标写：把刚落的这条挂上去，下一轮重读会重新对齐。
			facts = append(facts, fact)
			createdByStory[story.ID] = item.ID
			outcome.ItemID, outcome.Status, outcome.Reason = item.ID, "created", ""
			outcomes[i], decided[i] = outcome, true
			s.publish(scope.unit.ID, "item.created", map[string]any{
				"id": item.ID, "title": item.Title, "source": "backlog.materialize", "generationId": job.ID,
			})
		}
		if !retry {
			break
		}
	}

	report := backlogMaterializeReport{
		UnitID: scope.unit.ID, ProjectID: scope.unit.Proj, GenerationID: job.ID,
		ConfirmationSeq: job.Confirmed, Items: outcomes,
	}
	if jobs, err := scope.generations(); err == nil {
		if i := slices.IndexFunc(jobs, func(j store.BacklogGeneration) bool { return j.ID == job.ID }); i >= 0 {
			report.Edition = store.EditionOf(jobs, i)
		}
	}
	for i := range report.Items {
		switch report.Items[i].Status {
		case "created":
			report.Created++
		case "skipped":
			report.Skipped++
		default:
			// 重试耗尽后仍没有结论的条目按失败说清，不把「没生成」静默算成成功。
			if report.Items[i].Status != "failed" {
				report.Items[i].Status = "failed"
			}
			if report.Items[i].Reason == "" {
				report.Items[i].Reason = "账本并发冲突过多，这一条没有生成，请重试"
			}
			report.Failed++
		}
	}
	report.Replayed = report.Created == 0
	return report, nil
}

// existingBacklogItem 判一条 Story 是不是已经有对应工作项。
//
// 两条判据，顺序有意义：
//  1. 同源：出处记着「这版生成记录的这条 Story」——重复生成直接跳过，重跑得到同一组结果；
//  2. 同名：单元里已有一条同名 Story——人手工建过的那条既不覆盖也不重复建。
func existingBacklogItem(view *store.View, generationID string, story domain.BacklogStory) (bool, string, string) {
	if view == nil {
		return false, "", ""
	}
	// Items 是 map：同一处可能有多条匹配，取字典序最小的编号，结论才不受遍历顺序影响。
	pick := func(match func(*store.Item) bool) (string, bool) {
		found := ""
		for id, it := range view.Items {
			if it == nil || !match(it) {
				continue
			}
			if found == "" || id < found {
				found = id
			}
		}
		return found, found != ""
	}
	if id, ok := pick(func(it *store.Item) bool {
		return it.Source != nil && it.Source.Backlog != nil &&
			it.Source.Backlog.Generation == generationID && it.Source.Backlog.Story == story.ID
	}); ok {
		return true, id, fmt.Sprintf("这条 Story 已按本版草稿生成过工作项 %s", id)
	}
	title := strings.TrimSpace(story.Title)
	if title == "" {
		return false, "", ""
	}
	if id, ok := pick(func(it *store.Item) bool {
		return it.Kind == "Story" && strings.EqualFold(strings.TrimSpace(it.Title), title)
	}); ok {
		return true, id, fmt.Sprintf("单元里已有同名工作项 %s（不是本次生成创建的），跳过以免重复", id)
	}
	return false, "", ""
}

// buildBacklogItem 把一条 Story 变成待落账的工作项与报告条目。
//
// 必需输入两项，缺一项就失败并说清缺口：
//   - 可断言的验收口径：来自该 Story 已关联、Given/When/Then 齐全的用例；
//   - 数据范围：优先用例自己的「数据」字段，其次锁定 AD 正文里真实出现的库表标识，
//     再退到调用方给的默认范围。三处都没有就是缺，绝不按标题猜。
//
// 责任人不在草稿里（Story 的 role 是业务角色，不是工作台角色），因此按与导入表单
// 同一组默认值落账，并原样写进事实供人再用 update_item_inputs 改。
func (s *Server) buildBacklogItem(view *store.View, unitID string, job store.BacklogGeneration,
	story domain.BacklogStory, acceptBy, complyBy string, defaultData []string, adText, actor string) (store.Item, backlogMaterializeOutcome, bool) {
	outcome := backlogMaterializeOutcome{
		ClauseIDs: story.ClauseIDs, ProtoPages: story.ProtoPages, StoryID: story.ID, Title: story.Title, Status: "failed",
		AcceptBy: acceptBy, ComplyBy: complyBy,
	}
	if strings.TrimSpace(actor) == "" {
		outcome.Reason = "判不了：这次生成没有记录操作人，无法确定由谁落账"
		return store.Item{}, outcome, false
	}
	accept := backlogAcceptLines(*job.ConfirmedDraft, story)
	if len(accept) == 0 {
		outcome.Reason = fmt.Sprintf("%s 没有完整且已关联的验收用例，推不出可断言的验收口径；请先补齐 AT 用例再生成", story.ID)
		return store.Item{}, outcome, false
	}
	data := backlogStoryData(*job.ConfirmedDraft, story, adText, defaultData)
	if len(data) == 0 {
		outcome.Reason = fmt.Sprintf("%s 在锁定的 AT 用例与 AD 里都没有可核对的库表 / 字段，也没有给默认数据范围；推不出来就不生成", story.ID)
		return store.Item{}, outcome, false
	}
	title := truncateRunes(strings.TrimSpace(story.Title), backlogMaterializeTitleLimit)
	if title == "" {
		title = story.ID
	}
	item := store.Item{
		ClauseIDs: story.ClauseIDs, ProtoPages: story.ProtoPages, Title: title, PT: 3, St: "todo", Owner: "—", Kind: "Story",
		PBC: unitID, Type: "feature", Mode: "fast", Env: "test", Run: "idea",
		Accept: accept, Data: data, AcceptBy: acceptBy, ComplyBy: complyBy,
		By: actor,
		Source: &store.ItemSource{
			Kind: "backlog",
			Backlog: &store.ItemBacklogRef{
				ClauseIDs: story.ClauseIDs, ProtoPages: story.ProtoPages, Generation: job.ID, Edition: job.Revision + 1,
				Story: story.ID, ConfirmationSeq: job.Confirmed,
			},
		},
	}
	outcome.Accept, outcome.Data = accept, data
	// 按同一份准入判据自检：输入是这里推的，缺什么要在报告里点名，
	// 别让一条注定过不了准入的工作项「建出来但发起不了」。发起执行时仍会再判一次。
	admission := domain.Admit(s.admitInput(view, &item))
	if !admission.Pass {
		outcome.AdmitMissing = admitMissingLabels(admission)
		outcome.Reason = "按准入判据还过不了，先补齐：" + strings.Join(admissionReasons(admission), "；")
		return store.Item{}, outcome, false
	}
	outcome.AdmitPass = true
	item.Accept, item.Data = accept, data
	return item, outcome, true
}

// measuredBacklogOutcome 给跳过（已存在）的条目补上准入自检结论：已存在的工作项
// 可能由人手工建、输入还不全，报告要如实说，不拿「跳过」冒充可执行。
func (s *Server) measuredBacklogOutcome(view *store.View, outcome backlogMaterializeOutcome) backlogMaterializeOutcome {
	if view == nil || outcome.ItemID == "" {
		return outcome
	}
	it := view.Items[outcome.ItemID]
	if it == nil {
		return outcome
	}
	admission := domain.Admit(s.admitInput(view, it))
	outcome.AdmitPass = admission.Pass
	outcome.ClauseIDs, outcome.ProtoPages = it.ClauseIDs, it.ProtoPages
	outcome.Accept, outcome.Data = it.Accept, it.Data
	outcome.AcceptBy, outcome.ComplyBy = it.AcceptBy, it.ComplyBy
	outcome.AdmitMissing = admitMissingLabels(admission)
	return outcome
}

// backlogAcceptLines 把 Story 已关联的完整用例折成可断言的验收口径。
//
// 写法固定为「当<When>（<Given>），则应<Then>」：入口准入的 assertable 要求
// 同时有前置与可观察结论，这里不另造一套判据，只把用例原话拼成那个形状。
func backlogAcceptLines(draft domain.BacklogDraft, story domain.BacklogStory) []string {
	linked := map[string]bool{}
	for _, id := range story.AcceptanceIDs {
		linked[id] = true
	}
	lines := make([]string, 0, len(story.AcceptanceIDs))
	for _, test := range draft.Tests {
		if !linked[test.ID] || test.Given == "" || test.When == "" || test.Then == "" {
			continue
		}
		// 人工用例必须写明只能人工的原因，缺原因的不能充当可跑一遍的验收口径。
		if test.Manual && strings.TrimSpace(test.ManualReason) == "" {
			continue
		}
		lines = append(lines, fmt.Sprintf("当%s（%s），则应%s", strings.TrimSpace(test.When), strings.TrimSpace(test.Given), strings.TrimSpace(test.Then)))
	}
	return cleanInputs(lines)
}

// backlogStoryData 推一条 Story 的数据范围：合并已核对的表清单与用例自带的「数据」字段，
// 其次是锁定 AD 正文里真实出现的库表标识，最后才用调用方给的默认范围。
func backlogStoryData(draft domain.BacklogDraft, story domain.BacklogStory, adText string, defaultData []string) []string {
	linked := map[string]bool{}
	for _, id := range story.AcceptanceIDs {
		linked[id] = true
	}
	own := append([]string(nil), story.DataScope...)
	for _, test := range draft.Tests {
		if !linked[test.ID] {
			continue
		}
		own = append(own, splitDataItems(test.Data)...)
	}
	own = cleanInputs(own)
	if len(own) > 0 {
		return own
	}
	if fromAD := domain.ExtractDataScopeSuggestions(story.Title, nil, adText, "", nil); len(fromAD) > 0 {
		return fromAD
	}
	return cleanInputs(defaultData)
}
