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

// Backlog 清单与「当前版本」（Gitee #IL2RJ9）。
//
// 构建页的 Backlog 从「直接展开最新一版」改成「清单 → 明细」两级：
// 清单是本单元全部生成记录的一行一版，明细是点进去的那一版。
//
// 「当前版本」只有一处来源——服务端投影（store.CurrentBacklogGeneration）。
// 页面不得按「最新」自己判：多版本场景下最新一版可能还没生成完、也不一定是
// 人要交付的那一版，两套口径一定会对不上。
//
// 账本上「设为当前版本」是一条独立事实（store.FactBacklogCurrentSelected），
// 不改写已有事实；没有这条事实的旧账本，当前版本沿用切换能力引入之前的隐含口径
// （最新一版有草稿的记录），重放结果不变。

// backlogGenerationRow 是清单里的一行：版本、时间、提交人、计数、状态与是否当前。
//
// 它比 backlogGenerationSummary 多带「第几版」「是否当前」「确认信息」与「能不能执行」：
// 清单是给人挑版本的，一眼要能看出哪一版是当前口径、哪一版还能作为执行依据。
type backlogGenerationRow struct {
	backlogGenerationSummary
	Edition          int    `json:"edition"`
	HasDraft         bool   `json:"hasDraft"`
	Current          bool   `json:"current"`
	CurrentExplicit  bool   `json:"currentExplicit"`
	Confirmed        bool   `json:"confirmed"`
	ConfirmedCurrent bool   `json:"confirmedCurrent"`
	ConfirmedBy      string `json:"confirmedBy,omitempty"`
	ConfirmedAt      string `json:"confirmedAt,omitempty"`
	// ConfirmationSeq 是确认事实的序号（0 = 没确认）。
	ConfirmationSeq int  `json:"confirmationSeq,omitempty"`
	Executable      bool `json:"executable"`
	// NotExecutableReason 与页面的禁用理由逐字一致：接口拒绝时用同一句话，
	// 不出现「按钮上这么说、接口里那么说」两套解释。
	NotExecutableReason string `json:"notExecutableReason,omitempty"`
	Historical          bool   `json:"historical"`
}

// backlogCurrentStatus 是「当前版本」在接口上的统一说法。
//
// Explicit 说明这个结论是人在账本上显式选出来的，还是按旧口径推出来的；
// 页面要如实区分，不能把「按旧口径推出来的」说成「人选的」。
type backlogCurrentStatus struct {
	GenerationID string `json:"generationId"`
	Edition      int    `json:"edition,omitempty"`
	Explicit     bool   `json:"explicit"`
	By           string `json:"by,omitempty"`
	At           string `json:"at,omitempty"`
}

// backlogCurrentStatusOf 从单元事实与生成记录投影里取当前版本结论。
// jobs 必须是最新在前（scope.generations() 的输出顺序）。
func backlogCurrentStatusOf(facts []store.Fact, jobs []store.BacklogGeneration) *backlogCurrentStatus {
	view := store.BacklogCurrentViewOf(jobs, store.ProjectBacklogCurrent(facts))
	if view == nil {
		return nil
	}
	return &backlogCurrentStatus{
		GenerationID: view.GenerationID, Edition: view.Edition,
		Explicit: view.Explicit, By: view.By, At: view.At,
	}
}

// backlogCurrentBody 是「设为当前版本」的请求体。
//
// generationId 必填；expectedSeq 是调用方读到的单元账本序号（0 表示不核对）。
// 核对不是形式主义：两个人同时切换时，后到的那个必须失败并重新读一次，
// 而不是把前一个人刚落的决定覆盖掉。
type backlogCurrentBody struct {
	GenerationID string `json:"generationId"`
	ExpectedSeq  int    `json:"expectedSeq"`
}

// setBacklogCurrent 处理 POST /api/projects/{id}/units/{unitID}/backlog-current。
//
// 权限挂 ActBacklog（BA）：这是「按哪一版交付」，属于需求口径，不是构建动作。
// 越权在落账之前返回 403，账本里不留任何事实（宪法 V）。
func (s *Server) setBacklogCurrent(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActBacklog); err != nil {
		return err
	}
	if err := c.requireSigned(); err != nil {
		return err
	}
	var in backlogCurrentBody
	if err := decodeBacklogDraftActionJSON(w, r, &in, 8<<10, false); err != nil {
		return err
	}
	id := strings.TrimSpace(in.GenerationID)
	if id == "" {
		return fmt.Errorf("%w：需要 generationId", errBadRequest)
	}
	for range 6 {
		// 每次重试都重读：CAS 失败说明账本变了，拿着上一轮读到的职位再写一遍不是重试。
		scope, err := s.loadBacklogScope(r)
		if err != nil {
			return err
		}
		jobs, err := scope.generations()
		if err != nil {
			return err
		}
		index, err := store.ValidateBacklogCurrent(jobs, id)
		if err != nil {
			if errors.Is(err, store.ErrBacklogGenerationNoDraft) {
				return backlogRunConflict(w, "这一版还没有生成出草稿，不能设为当前版本")
			}
			return fmt.Errorf("%w：此单元没有该 Backlog 生成任务", errNotFound)
		}
		if in.ExpectedSeq > 0 && len(scope.unitFacts) != in.ExpectedSeq {
			// 调用方看的是某一版账本：序号对不上就说明期间有人动过。
			// 这里不自动重试——重试等于替人接受了别人的改动。
			return backlogRunConflict(w, "账本已更新，请刷新清单后重新切换")
		}
		previous := ""
		if cur := store.BacklogCurrentViewOf(jobs, store.ProjectBacklogCurrent(scope.unitFacts)); cur != nil && cur.GenerationID != id {
			previous = cur.GenerationID
		}
		payload := store.BacklogCurrentSelection{
			GenerationID: id, Edition: store.EditionOf(jobs, index), Previous: previous,
			By: c.Role.String(), At: nowStamp(),
		}
		// 序号条件把「读出 jobs → 写事实」这段时间的并发写入挡在外面：
		// 账本在这期间多了一条事实，这次切换就作废，让人按新清单重新决定。
		_, err = s.Log.Append(r.Context(), scope.unit.ID, store.FactBacklogCurrentSelected, c.Role.String(), payload,
			store.AppendCondition{AfterSeq: len(scope.unitFacts)})
		if errors.Is(err, store.ErrSnapshotChanged) {
			if in.ExpectedSeq > 0 {
				return backlogRunConflict(w, "账本已更新，请刷新清单后重新切换")
			}
			continue
		}
		if err != nil {
			return err
		}
		s.publish(scope.unit.ID, store.FactBacklogCurrentSelected, map[string]any{
			"generationId": id, "edition": payload.Edition, "previous": previous,
		})
		writeJSON(w, http.StatusOK, map[string]any{
			"unitId": scope.unit.ID, "generationId": id, "edition": payload.Edition, "previous": previous,
			"current": &backlogCurrentStatus{
				GenerationID: id, Edition: payload.Edition, Explicit: true, By: payload.By, At: payload.At,
			},
		})
		return nil
	}
	return store.ErrAppendBusy
}

// backlogRows 把生成记录投影成清单行。
//
// current 取服务端投影的结论，这里只做展示层映射，不再重新判一次「谁是当前」——
// 两处判据迟早会分叉。
func backlogRows(jobs []store.BacklogGeneration, current *backlogCurrentStatus) []backlogGenerationRow {
	rows := make([]backlogGenerationRow, 0, len(jobs))
	for i, job := range jobs {
		edition := store.EditionOf(jobs, i)
		row := backlogGenerationRow{
			backlogGenerationSummary: summarizeBacklogGeneration(job),
			Edition:                  edition,
			HasDraft:                 job.Draft != nil,
			Confirmed:                job.Confirmed != 0,
			ConfirmedCurrent:         domain.ConfirmedEdition(job.Revision, job.Confirmed),
			ConfirmedBy:              job.ConfirmedBy,
			ConfirmedAt:              job.ConfirmedAt,
			ConfirmationSeq:          job.Confirmed,
		}
		if current != nil && current.GenerationID == job.ID {
			row.Current, row.CurrentExplicit = true, current.Explicit
		}
		row.NotExecutableReason = backlogNotExecutableReason(row)
		rows = append(rows, row)
	}
	// 「历史」只对当前版本之前的记录成立：当前之后的记录是待定的新版，
	// 把它说成「历史」会让人以为它已经过期。
	seenCurrent := false
	for i := range rows {
		if rows[i].Current {
			seenCurrent = true
			continue
		}
		rows[i].Historical = seenCurrent && rows[i].HasDraft
	}
	// 禁用理由按更新后的「当前/历史」再算一遍，两轮都写，免得第一轮把历史版说成
	// 「还没确认」而不是「不是当前版本」。
	for i := range rows {
		rows[i].NotExecutableReason = backlogNotExecutableReason(rows[i])
		rows[i].Executable = rows[i].NotExecutableReason == ""
	}
	return rows
}

// backlogNotExecutableReason 给出「这一版为什么不能作为执行依据」。
//
// 判定顺序有意义：先说「不是当前版本」（口径问题），再说「没确认」（流程问题）。
// 两者都不是权限问题，所以理由里不出现「你没有权限」。
func backlogNotExecutableReason(row backlogGenerationRow) string {
	if !row.HasDraft {
		return "这一版还没有生成出草稿，没有可执行的口径"
	}
	if !row.Current {
		if row.Historical {
			return "这一版已被取代，不是当前版本；执行按当前版本校验，先「设为当前版本」再发起"
		}
		return "这一版不是当前版本；执行按当前版本校验，先「设为当前版本」再发起"
	}
	if !row.ConfirmedCurrent {
		if row.Confirmed {
			return "这一版确认之后又保存了修订，先确认新版本再发起执行"
		}
		return "这一版还没有确认：只有已确认的快照版本可以进入代码执行"
	}
	return ""
}

// readBacklogList 是清单的读取口：一行一版，附带服务端算出的当前版本结论。
//
// 与 backlogGenerations 并存而不是替换它：既有调用方（审计、指标）读的是
// 生成记录本身，清单只给构建页挑版本用。
func (s *Server) readBacklogList(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActView); err != nil {
		return err
	}
	scope, err := s.loadBacklogScope(r)
	if err != nil {
		return err
	}
	jobs, err := scope.generations()
	if err != nil {
		return err
	}
	current := backlogCurrentStatusOf(scope.unitFacts, jobs)
	writeJSON(w, http.StatusOK, map[string]any{
		"unitId": scope.unit.ID, "projectId": scope.unit.Proj, "seq": len(scope.unitFacts),
		"current": current, "generations": backlogRows(jobs, current),
	})
	return nil
}

// backlogCurrentOf 供其它读取口复用：按单元 id 取当前版本结论与序号。
// 读不到时返回 nil（判不了），不冒充「有一版是当前」。
func (s *Server) backlogCurrentOf(ctx context.Context, unitID string) (*backlogCurrentStatus, int) {
	unit, registry, facts, err := s.backlogUnitFactsCtx(ctx, unitID)
	if err != nil || unit.ID == "" {
		return nil, 0
	}
	jobs, err := store.ProjectBacklogGenerations(unit.Proj, unitID, unitsLog, registry, facts)
	if err != nil {
		return nil, 0
	}
	return backlogCurrentStatusOf(facts, jobs), len(facts)
}

// backlogUnitFactsCtx 是 backlogUnitFacts 的 context 版本（那个要 *http.Request）。
func (s *Server) backlogUnitFactsCtx(ctx context.Context, unitID string) (store.Unit, []store.Fact, []store.Fact, error) {
	registry, err := s.sharedLog().Load(ctx, unitsLog)
	if err != nil {
		return store.Unit{}, nil, nil, err
	}
	units, err := store.ProjectUnits(registry)
	if err != nil {
		return store.Unit{}, nil, nil, err
	}
	i := slices.IndexFunc(units.Units, func(unit store.Unit) bool { return unit.ID == unitID })
	if i < 0 {
		return store.Unit{}, nil, nil, nil
	}
	facts := registry
	if unitID != unitsLog {
		if facts, err = s.Log.Load(ctx, unitID); err != nil {
			return store.Unit{}, nil, nil, err
		}
	}
	return units.Units[i], registry, facts, nil
}
