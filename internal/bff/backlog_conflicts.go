package bff

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 集中处理待确认项（US-017，issue #159）。
//
// 答复落成一条事实 backlog.conflict.answered：谁、什么时候、答了什么。
// 原上传文件不改写——答案是账本里的另一条事实，输入版本线保持上传时的原样；
// 草稿按「锁定输入 + 答案」重新给出，两边的先后关系仍然可审计。

// backlogAnswerLimit 是单条事实的读取窗口。答复很多时也只取最近的一段：
// 同一待确认项以最后一次答复为准。
const backlogAnswerLimit = 2000

type backlogAnswerFact struct {
	ID         string `json:"id"`
	Generation string `json:"generation"`
	Text       string `json:"text"`
	By         string `json:"by"`
	At         string `json:"at"`
}

// backlogAnswers 读这个单元账本里所有已答复的待确认项，按编号取最后一次。
func (s *Server) backlogAnswers(r *http.Request, job store.BacklogGeneration) (map[string]domain.BacklogAnswer, error) {
	scope, err := s.loadBacklogScope(r)
	if err != nil {
		return nil, err
	}
	if scope.unit.ID != job.UnitID {
		return nil, fmt.Errorf("%w：待确认项不属于所选单元", errNotFound)
	}
	return backlogAnswersIn(scope.unitFacts)
}

func backlogAnswersIn(facts []store.Fact) (map[string]domain.BacklogAnswer, error) {
	out := map[string]domain.BacklogAnswer{}
	start := max(len(facts)-backlogAnswerLimit, 0)
	for _, fact := range facts[start:] {
		if fact.Type != store.FactBacklogConflictAnswered {
			continue
		}
		var answer backlogAnswerFact
		if err := json.Unmarshal(fact.Payload, &answer); err != nil {
			return nil, fmt.Errorf("重放 %s 失败：%w", fact, err)
		}
		if answer.ID == "" || strings.TrimSpace(answer.Text) == "" {
			continue
		}
		// 账本顺序即时间顺序：后一条覆盖前一条，重答不用删旧事实。
		out[answer.ID] = domain.BacklogAnswer{By: answer.By, At: answer.At, Text: answer.Text}
	}
	return out, nil
}

// answerBacklogConflict 记下一条答复。
//
// 只认这次生成里真实存在的待确认项：编号对不上回 404，而不是在账本里
// 留一条指向不存在问题的答复——那会让「已答复」在页面上凭空出现。
func (s *Server) answerBacklogConflict(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	// 答复是 Backlog 视角的业务动作：给 BA 与 PA，不给只有 build/tag 的角色。
	// 不借用 ActBacklog 本身：它挂在建单等路径上，放宽它会把那些路径一并放开（#143 的教训）。
	if err := s.requireSignedRole(r, c.Role, ActAnswerBacklogConflict); err != nil {
		return err
	}
	var in struct {
		Text string `json:"text"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in); err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	text, err := domain.NormalizeBacklogAnswer(in.Text)
	if err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	scope, err := s.loadBacklogScope(r)
	if err != nil {
		return err
	}
	jobs, err := scope.generations()
	if err != nil {
		return err
	}
	i := slices.IndexFunc(jobs, func(job store.BacklogGeneration) bool { return job.ID == r.PathValue("generationID") })
	if i < 0 {
		return fmt.Errorf("%w：此 PBC 没有该 Backlog 生成任务", errNotFound)
	}
	job := jobs[i]
	if job.Draft == nil {
		return fmt.Errorf("%w：这次生成还没有可答复的草稿", errBadRequest)
	}
	id := r.PathValue("conflictID")
	if !slices.ContainsFunc(job.Draft.Conflicts, func(conflict domain.BacklogConflict) bool { return conflict.ID == id }) {
		return fmt.Errorf("%w：这次生成里没有待确认项 %s", errNotFound, id)
	}
	payload := backlogAnswerFact{ID: id, Generation: job.ID, Text: text, By: c.Role.String(), At: nowStamp()}
	fact, err := s.Log.Append(r.Context(), scope.unit.ID, store.FactBacklogConflictAnswered, c.Role.String(), payload)
	if err != nil {
		return err
	}
	s.publish(scope.unit.ID, "backlog.conflict.answered", map[string]any{"id": id, "generation": job.ID})
	writeJSON(w, http.StatusOK, map[string]any{
		"id": id, "generation": job.ID, "by": payload.By, "at": payload.At, "text": text, "seq": fact.Seq,
	})
	return nil
}

// backlogBlockingConflicts 是发起执行前的拦截：还没答复的阻塞待确认项。
//
// 判据挂在工作项的验收口径上（Accept / Data），也就是建单时写下的「这条要满足什么」：
// 它们与某条待确认项点名的事对得上时才算这次执行受影响。不相干的工作项不该被
// 另一个 Story 的口径卡住——那会把集中处理变成「全项目一起等」。
func (s *Server) backlogBlockingConflicts(r *http.Request, unitID string, it store.Item) ([]domain.BacklogConflict, error) {
	// 不属于任何注册单元的账本（历史环境）没有 Backlog 记录可查，按「没有待确认项」处理：
	// 拦执行是附加条件，不能因为查不到记录就把执行整个挡成 404。
	unit, units, facts, err := s.backlogUnitFacts(r, unitID)
	if err != nil || unit.ID == "" {
		return nil, err
	}
	jobs, err := store.ProjectBacklogGenerations(unit.Proj, unitID, unitsLog, units, facts)
	if err != nil {
		return nil, err
	}
	answers, err := backlogAnswersIn(facts)
	if err != nil {
		return nil, err
	}
	declared := strings.Join(append(slices.Clone(it.Accept), it.Data...), "\n")
	out := []domain.BacklogConflict{}
	seen := map[string]bool{}
	// 最近一次生成的待确认项为准：旧草稿里的问题已经被后来那次取代。
	for _, job := range slices.Backward(jobs) {
		if job.Draft == nil || job.Status != store.BacklogGenerationGenerated {
			continue
		}
		for _, conflict := range domain.ApplyBacklogAnswers(job.Draft.Conflicts, answers) {
			if seen[conflict.ID] || !conflict.Blocking || conflict.Status == domain.BacklogConflictClosed {
				continue
			}
			seen[conflict.ID] = true
			if !conflictTouches(conflict, it, declared) {
				continue
			}
			if !slices.ContainsFunc(out, func(x domain.BacklogConflict) bool { return x.ID == conflict.ID }) {
				out = append(out, conflict)
			}
		}
	}
	return out, nil
}

// backlogUnitFacts 直接按单元 id 取账本事实：发起执行只看这一路的输入，
// 不必再走「项目/单元」路径参数（run 的路径里本来就没有 project）。
func (s *Server) backlogUnitFacts(r *http.Request, unitID string) (store.Unit, []store.Fact, []store.Fact, error) {
	// 单元登记在服务主账本上（隔离实例里与 s.Log 不是同一本），必须用 sharedLog 读，
	// 否则查不到单元就当「没有待确认项」，冲突会被静默放行（见 item_status.go 同一口径）。
	registry, err := s.sharedLog().Load(r.Context(), unitsLog)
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
		if facts, err = s.Log.Load(r.Context(), unitID); err != nil {
			return store.Unit{}, nil, nil, err
		}
	}
	return units.Units[i], registry, facts, nil
}

// conflictTouches 判断这条待确认项是否落在工作项声明的验收口径上：
// 口径行原文或规则名被引用到，或工作项就是那条 Story。
func conflictTouches(conflict domain.BacklogConflict, it store.Item, declared string) bool {
	if slices.Contains(conflict.StoryIDs, it.ID) {
		return true
	}
	// 规则名（「冻结期限」）最宽松：人写验收口径时通常只说清规则、不复述整行原文。
	// 整行原文只在两边都写了同一句话时才算，避免过短的口径片段误匹配。
	for _, needle := range []string{conflict.Rule, conflict.PRD.Text, conflict.AT.Text} {
		if needle != "" && strings.Contains(declared, needle) {
			return true
		}
	}
	return false
}
