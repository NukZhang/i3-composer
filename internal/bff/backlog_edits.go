package bff

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 草稿修订与确认（US-018，issue #160）。
//
// 两条写入都要求签名会话：修订与确认都是 Backlog 视角的动作，给 BA 与 PA
// （ActAnswerBacklogConflict 就是这两个角色共用的 Backlog 业务动作，见 #159）。
// 确认之后再保存修订，得到的是同一生成记录下的新一版草稿，已确认的第一版留在账本里
// 供追溯，"只有已确认版本可进入执行" 由 runItem 侧的确认拦截保证。

type backlogEditRequest struct {
	// Edit 是一张修订表；GenerationID 由路径给出。
	Edit domain.BacklogDraftEdit `json:"edit"`
	backlogDraftActionInput
}

type backlogDraftActionInput struct {
	Opinion          *string `json:"opinion"`
	ExpectedRevision *int    `json:"expectedRevision"`
}

func (in backlogDraftActionInput) action(requireOpinion bool) (store.BacklogDraftAction, error) {
	opinion, err := normalizeBacklogOpinion(in.Opinion)
	if err != nil {
		return store.BacklogDraftAction{}, err
	}
	if requireOpinion && opinion == "" {
		return store.BacklogDraftAction{}, fmt.Errorf("%w：请填写拒绝意见", errBadRequest)
	}
	if (opinion != "" && in.ExpectedRevision == nil) || (in.ExpectedRevision != nil && *in.ExpectedRevision < 0) {
		return store.BacklogDraftAction{}, fmt.Errorf("%w：需要当前草稿修订序号", errBadRequest)
	}
	return store.BacklogDraftAction{Opinion: opinion, ExpectedRevision: in.ExpectedRevision}, nil
}

func decodeOptionalBacklogActionJSON(w http.ResponseWriter, r *http.Request, out any) error {
	return decodeBacklogDraftActionJSON(w, r, out, 16<<10, true)
}

func decodeBacklogDraftActionJSON(w http.ResponseWriter, r *http.Request, out any, limit int64, optional bool) error {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	// JSON 解码器会替换错误的 UTF-8，核对原始字节才能拒绝损坏的意见。
	if !utf8.Valid(raw) {
		return fmt.Errorf("%w：请求必须使用有效的 UTF-8", errBadRequest)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if err := decoder.Decode(out); optional && errors.Is(err, io.EOF) {
		return nil
	} else if err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	if err := decoder.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		return fmt.Errorf("%w：请求只能包含一个 JSON 值", errBadRequest)
	}
	return nil
}

func backlogDraftActionGuard(scope backlogScope) store.AppendCondition {
	return store.AppendCondition{AfterSeq: len(scope.unitFacts),
		Guard: &store.AppendGuard{Ledger: scope.registryLedger, AfterSeq: len(scope.registryFacts), ProofType: store.FactBacklogGenerationGuard}}
}

func writeBacklogDraftActionError(w http.ResponseWriter, err error) error {
	switch {
	case errors.Is(err, store.ErrSnapshotChanged):
		return backlogRunConflict(w, "输入或草稿已变化，请刷新并重新核对")
	case errors.Is(err, store.ErrDraftDecisionClosed):
		return backlogRunConflict(w, err.Error())
	case errors.Is(err, store.ErrGuardCommitUnknown):
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "暂时无法确认是否已记录，请刷新核对结果"})
		return nil
	case isEditError(err):
		writeEditError(w, err)
		return nil
	case errors.Is(err, store.ErrAppendBusy):
		return errAppendBusy
	default:
		return err
	}
}

func (s *Server) editBacklogGeneration(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	// 写动作一律要求会话与自己报的角色对得上：不签名就没法把越权写成 403，
	// 账本里还会留下一条「谁改过」说不清的事实。
	if err := s.requireSignedRole(r, c.Role, ActAnswerBacklogConflict); err != nil {
		return err
	}
	var in backlogEditRequest
	if err := decodeBacklogDraftActionJSON(w, r, &in, 256<<10, false); err != nil {
		return err
	}
	action, err := in.action(false)
	if err != nil {
		return err
	}
	edit, err := domain.NormalizeBacklogDraftEdit(in.Edit)
	if err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	if edit.Empty() {
		return fmt.Errorf("%w：修订表是空的，没有任何要保存的改动", errBadRequest)
	}
	scope, job, err := s.loadEditableBacklog(r, w)
	if err != nil || job == nil {
		return err
	}
	// 修订与确认同源：事实落在本实例的工作项账本上，登记在主账本上（见 registryFacts）。
	var condition *store.AppendCondition
	if action.ExpectedRevision != nil {
		check := backlogDraftActionGuard(scope)
		condition = &check
	}
	updated, err := s.Log.EditBacklogGeneration(r.Context(), unitsLog, job.BacklogGenerationRequest,
		edit, c.Role.String(), func(role string) bool { return Role(role).Valid() }, action, condition)
	if err != nil {
		return writeBacklogDraftActionError(w, err)
	}
	s.publish(scope.unit.ID, "backlog.generation.edited", map[string]any{"id": job.ID, "revision": updated.Revision})
	return s.writeBacklogEditView(w, r, updated)
}

func (s *Server) confirmBacklogGeneration(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := s.requireSignedRole(r, c.Role, ActAnswerBacklogConflict); err != nil {
		return err
	}
	var in backlogDraftActionInput
	if err := decodeOptionalBacklogActionJSON(w, r, &in); err != nil {
		return err
	}
	action, err := in.action(false)
	if err != nil {
		return err
	}
	scope, job, err := s.loadEditableBacklog(r, w)
	if err != nil || job == nil {
		return err
	}
	if action.ExpectedRevision != nil && *action.ExpectedRevision != job.Revision {
		return writeBacklogDraftActionError(w, store.ErrSnapshotChanged)
	}
	if job.Rejection != nil {
		return writeBacklogDraftActionError(w, store.ErrDraftDecisionClosed)
	}
	// 确认锁住的是「当前这一版 + 现在锁定的输入快照」。快照不在、或不是生成时那份，
	// 确认下来的版本就说不清依据的是哪一版输入：直接拒，不拿最新输入顶上。
	if job.SnapshotSeq < 1 || job.SnapshotHash == "" {
		return fmt.Errorf("%w：这次生成没有锁定输入快照，无法固定依据", errBadRequest)
	}
	// 核对不过就不落确认事实：返回逐项清单，草稿状态不变（#160）。
	answers, err := s.backlogAnswers(r, *job)
	if err != nil {
		return err
	}
	draft := job.Current
	draft.BacklogChecks = s.backlogChecksWithManualReasons(r, *job, draft.BacklogChecks)
	check := domain.CheckBacklogConfirmation(draft, func(role string) bool { return Role(role).Valid() }, nil, answers)
	_, inputIssue, err := s.backlogGenerationInput(scope, *job)
	if err != nil {
		return err
	}
	if inputIssue != "" {
		check.Eligible = false
		check.Issues = append(check.Issues, domain.BacklogEditIssue{Category: "inputs", ID: job.ID, Reason: inputIssue})
	}
	if !check.Eligible {
		// 核对不过也把当前草稿整份带回去：页面按同一份投影判断「还差哪几项」，
		// 不必自己再拼一遍；state 说明这次确认没有生效（#160）。
		view, err := s.backlogViewDraft(r, *job)
		if err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"id": job.ID, "revision": job.Revision, "state": "blocked",
			"confirmed": false, "confirmedCurrent": domain.ConfirmedEdition(job.Revision, job.Confirmed),
			"check": check, "draft": view,
			"error": fmt.Sprintf("核对清单还有 %d 项没有通过，这一版不能确认", len(check.Issues)),
		})
		return nil
	}
	// 同一次确认必须使用读入时的草稿和输入。并发替换制品后，让用户重新核对。
	confirmed, err := s.Log.ConfirmBacklogGeneration(r.Context(), unitsLog, job.BacklogGenerationRequest,
		domain.BacklogConfirmedSnapshot{Seq: job.SnapshotSeq, Hash: job.SnapshotHash}, c.Role.String(), backlogDraftActionGuard(scope), action)
	if err != nil {
		return writeBacklogDraftActionError(w, err)
	}
	s.publish(scope.unit.ID, "backlog.generation.confirmed", map[string]any{"id": job.ID, "snapshotSeq": job.SnapshotSeq})
	return s.writeBacklogEditView(w, r, confirmed)
}

func (s *Server) rejectBacklogGeneration(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := s.requireSignedRole(r, c.Role, ActAnswerBacklogConflict); err != nil {
		return err
	}
	var in backlogDraftActionInput
	if err := decodeOptionalBacklogActionJSON(w, r, &in); err != nil {
		return err
	}
	action, err := in.action(true)
	if err != nil {
		return err
	}
	scope, job, err := s.loadEditableBacklog(r, w)
	if err != nil || job == nil {
		return err
	}
	if *action.ExpectedRevision != job.Revision {
		return writeBacklogDraftActionError(w, store.ErrSnapshotChanged)
	}
	_, issue, err := s.backlogGenerationInput(scope, *job)
	if err != nil {
		return err
	}
	if issue != "" {
		return backlogRunConflict(w, issue)
	}
	rejected, err := s.Log.RejectBacklogGeneration(r.Context(), unitsLog, job.BacklogGenerationRequest,
		c.Role.String(), backlogDraftActionGuard(scope), action)
	if err != nil {
		return writeBacklogDraftActionError(w, err)
	}
	s.publish(scope.unit.ID, "backlog.generation.rejected", map[string]any{"id": job.ID, "revision": job.Revision})
	return s.writeBacklogEditView(w, r, rejected)
}

// loadEditableBacklog 取路径上的生成记录，并拦下历史记录：只有最新一次生成可修订、可确认。
func (s *Server) loadEditableBacklog(r *http.Request, w http.ResponseWriter) (backlogScope, *store.BacklogGeneration, error) {
	scope, err := s.loadBacklogScope(r)
	if err != nil {
		return backlogScope{}, nil, err
	}
	jobs, err := scope.generations()
	if err != nil {
		return backlogScope{}, nil, err
	}
	i := slices.IndexFunc(jobs, func(job store.BacklogGeneration) bool { return job.ID == r.PathValue("generationID") })
	if i < 0 {
		return scope, nil, fmt.Errorf("%w：此 PBC 没有该 Backlog 生成任务", errNotFound)
	}
	job := jobs[i]
	if i != 0 || job.RegistrySeq != scope.unit.RegistrySeq {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "历史草稿只读，请切换到最新生成记录"})
		return scope, nil, nil
	}
	if job.Draft == nil || job.Status != store.BacklogGenerationGenerated {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "这次生成还没有可操作的草稿"})
		return scope, nil, nil
	}
	return scope, &job, nil
}

func isEditError(err error) bool {
	return errors.Is(err, store.ErrEditNotReady) || errors.Is(err, store.ErrEditInvalid)
}

func writeEditError(w http.ResponseWriter, err error) {
	status := http.StatusBadRequest
	if errors.Is(err, store.ErrEditNotReady) {
		status = http.StatusConflict
	}
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

// writeBacklogEditView 回读一次，把保存/确认之后的样子整份还给页面：
// 页面据此刷新「已保存/未保存」「已确认」与逐项核对结果，不在本地改投影。
func (s *Server) writeBacklogEditView(w http.ResponseWriter, r *http.Request, job store.BacklogGeneration) error {
	view, err := s.backlogViewDraft(r, job)
	if err != nil {
		return err
	}
	state := "saved"
	if job.Rejection != nil {
		state = "rejected"
		w.Header().Set("Cache-Control", "no-store")
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id": job.ID, "revision": job.Revision, "state": state,
		"confirmed": job.Confirmed != 0, "confirmedCurrent": domain.ConfirmedEdition(job.Revision, job.Confirmed),
		"draft": view,
	})
	return nil
}

// backlogUnconfirmed 是「只有已确认版本可进入执行」的入口判据（#160）。
//
// 与待确认项那条拦截同一条路径：拦下时落一块准入缺口并照常记拒绝事实，
// 不落 item.run.started、不调 sidecar。返回被拦下的原因（空 = 放行）。
//
// 判据只覆盖生成记录投影里的最新一版：旧版本的修订不会被当成当前执行口径。
// 账本里没有任何 Backlog 生成记录时（历史环境）不拦——那不是「未确认」，是「没有 Backlog」。
func (s *Server) backlogUnconfirmed(r *http.Request, unitID string, it store.Item) ([]string, error) {
	unit, units, facts, err := s.backlogUnitFacts(r, unitID)
	if err != nil || unit.ID == "" {
		return nil, err
	}
	jobs, err := store.ProjectBacklogGenerations(unit.Proj, unitID, unitsLog, units, facts)
	if err != nil {
		return nil, err
	}
	// 认「发起时依据的那一版」，和需求池的判法一致（见 item_status.go 的 backlogStatusFor）：
	// 先认这一项的登记序号，再取最新一版。不认登记序号的话，确认完发起、接着又生成
	// 新一版时，发起这件事会被新一版的「未确认」拦下——依据的其实是已确认的旧版（#161）。
	//
	// 登记序号取单元当前登记（与需求池那边的 registrySeq 同一处口径）：同一单元 id 在根账本上
	// 可以重名，只按 id 认会把这一项挂到别的项目的生成记录上。
	registrySeq := 0
	if view, err := store.ProjectUnits(units); err == nil {
		for _, unit := range view.Units {
			if unit.ID == unitID {
				registrySeq = unit.RegistrySeq
			}
		}
	}
	i := -1
	if registrySeq > 0 {
		i = slices.IndexFunc(jobs, func(job store.BacklogGeneration) bool {
			return job.Draft != nil && job.RegistrySeq == registrySeq
		})
	}
	if i < 0 {
		i = slices.IndexFunc(jobs, func(job store.BacklogGeneration) bool { return job.Draft != nil })
	}
	if i < 0 {
		return nil, nil
	}
	job := jobs[i]
	scope := backlogScope{registryFacts: units, unitFacts: facts}
	if err := scope.useRegistration(unit); err != nil {
		return nil, err
	}
	if _, issue, err := s.backlogGenerationInput(scope, job); err != nil {
		return nil, err
	} else if issue != "" {
		return []string{issue}, nil
	}
	answers, err := backlogAnswersIn(facts)
	if err != nil {
		return nil, err
	}
	if domain.ConfirmedEdition(job.Revision, job.Confirmed) {
		draft := job.Current
		draft.BacklogChecks = s.backlogChecksWithManualReasons(r, job, draft.BacklogChecks)
		check := domain.CheckBacklogConfirmation(draft, func(role string) bool { return Role(role).Valid() },
			nil, answers)
		if check.Eligible {
			return nil, nil
		}
		return []string{fmt.Sprintf("已确认的 Backlog 版本 %s 现在核对不过：%s", job.ID, strings.Join(checkReasons(check), "；"))}, nil
	}
	if job.Confirmed != 0 {
		return []string{fmt.Sprintf("Backlog %s 已确认之后又保存了修订，先确认新版本再执行", job.ID)}, nil
	}
	return []string{fmt.Sprintf("Backlog %s 还没有确认：只有已确认的快照版本可以进入代码执行", job.ID)}, nil
}

func checkReasons(check domain.BacklogConfirmCheck) []string {
	out := make([]string, 0, len(check.Issues))
	for _, issue := range check.Issues {
		out = append(out, issue.Reason)
	}
	return out
}
