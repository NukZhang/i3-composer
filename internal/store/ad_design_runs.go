package store

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
)

// 分阶段架构设计运行的事实与重放（Gitee #IL48ZS T3 / 阶段 P4）。
//
// 四条事实：
//   - ad.design.run.started      运行固定输入（BRD 版本/摘要、规范版本、schema 版本、Agent、模型）
//   - ad.design.stage.finished   某阶段完成（含该阶段结束时的累积快照与修正轮数）
//   - ad.design.stage.failed     某阶段失败的诊断（不改动已完成的快照）
//   - ad.design.run.finished     运行收口（done / blocked / failed；作废也走这条并标 voided）
//   - ad.design.run.canceled     人取消
//
// 事实只追加：阶段重试不删旧事实，重放按 seq 顺序把「最后一次」读成当前值。
// 同一 RunID 的新事实不会改写旧事实，页面按 Seq 显示时间线。
//
// 账本：设计运行写在本账的 project 名下（ledger = "projects"，pbc = 项目 ID），
// 与 BRD 版本线同一本账——「这次运行依据哪个 BRD 版本」在同一本账上才核对得上。

const (
	FactADDesignRunStarted     = "ad.design.run.started"
	FactADDesignRunResumed     = "ad.design.run.resumed"
	FactADDesignStageFinished  = "ad.design.stage.finished"
	FactADDesignStageFailed    = "ad.design.stage.failed"
	FactADDesignStageCorrected = "ad.design.stage.corrected"
	FactADDesignRunFinished    = "ad.design.run.finished"
	FactADDesignRunCanceled    = "ad.design.run.canceled"
	// FactADDesignPBCBound 记录「候选 PBC 已显式确认绑定到交付单元」（Gitee #IL4IIE）。
	// 它是人的动作，不是运行产物：重放设计运行时不改运行状态，只供总览找回绑定关系。
	FactADDesignPBCBound = "ad.design.pbc.bound"
)

// ADDesignBinding 是一条候选 PBC → 交付单元的绑定事实载荷。
type ADDesignBinding struct {
	ProjectID string `json:"projectId"`
	RunID     string `json:"runId"`
	PBCID     string `json:"pbcId"`
	PBCName   string `json:"pbcName,omitempty"`
	UnitID    string `json:"unitId"`
	UnitName  string `json:"unitName,omitempty"`
	ADVersion string `json:"adVersion,omitempty"`
	By        string `json:"by,omitempty"`
	At        string `json:"at,omitempty"`
}

// ADDesignBindingKey 是「运行 + PBC」的稳定键：同一快照的同一候选 PBC 只应绑定一次。
func ADDesignBindingKey(runID, pbcID string) string {
	return strings.TrimSpace(runID) + "\x00" + strings.TrimSpace(pbcID)
}

// ProjectADDesignBindings 读出某项目全部候选 PBC 绑定（按出现顺序，后者覆盖前者）。
// 遇到 project.deleted 清除该项目全部绑定，遇到 unit.purged 清除指向该单元的绑定，使候选恢复可重绑态。
func ProjectADDesignBindings(facts []Fact, proj string) map[string]ADDesignBinding {
	out := map[string]ADDesignBinding{}
	proj = strings.TrimSpace(proj)
	for _, f := range facts {
		switch f.Type {
		case FactADDesignPBCBound:
			var b ADDesignBinding
			if err := json.Unmarshal(f.Payload, &b); err != nil {
				continue
			}
			if proj != "" && strings.TrimSpace(b.ProjectID) != proj {
				continue
			}
			if strings.TrimSpace(b.RunID) == "" || strings.TrimSpace(b.PBCID) == "" {
				continue
			}
			out[ADDesignBindingKey(b.RunID, b.PBCID)] = b
		case FactUnitPurged:
			var p struct {
				ID   string `json:"id"`
				Proj string `json:"proj"`
			}
			if err := json.Unmarshal(f.Payload, &p); err != nil || strings.TrimSpace(p.ID) == "" {
				continue
			}
			uid := strings.TrimSpace(p.ID)
			for k, b := range out {
				if strings.TrimSpace(b.UnitID) == uid && (proj == "" || strings.TrimSpace(b.ProjectID) == proj) {
					delete(out, k)
				}
			}
		case FactProjectDeleted:
			var p struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(f.Payload, &p); err != nil || strings.TrimSpace(p.ID) == "" {
				continue
			}
			pid := strings.TrimSpace(p.ID)
			if proj != "" && pid != proj {
				continue
			}
			for k, b := range out {
				if strings.TrimSpace(b.ProjectID) == pid {
					delete(out, k)
				}
			}
		}
	}
	return out
}

// UnitADDesignBinding 按账本事实顺序查找某项目下指定交付单元最近一次有效的候选 PBC 绑定。
// 与 ProjectADDesignBindings 的 map 遍历不同，此处严格遵循事实出现顺序（后者覆盖前者），
// 避免多轮宏观运行重跑后按 runId 字典序误命中旧运行。
func UnitADDesignBinding(facts []Fact, proj, unitID string) (ADDesignBinding, bool) {
	proj = strings.TrimSpace(proj)
	unitID = strings.TrimSpace(unitID)
	if unitID == "" {
		return ADDesignBinding{}, false
	}
	var latest ADDesignBinding
	found := false
	for _, f := range facts {
		switch f.Type {
		case FactADDesignPBCBound:
			var b ADDesignBinding
			if err := json.Unmarshal(f.Payload, &b); err != nil {
				continue
			}
			if proj != "" && strings.TrimSpace(b.ProjectID) != proj {
				continue
			}
			if strings.TrimSpace(b.RunID) == "" || strings.TrimSpace(b.PBCID) == "" {
				continue
			}
			if strings.TrimSpace(b.UnitID) == unitID {
				latest = b
				found = true
			}
		case FactUnitPurged:
			var p struct {
				ID   string `json:"id"`
				Proj string `json:"proj"`
			}
			if err := json.Unmarshal(f.Payload, &p); err != nil {
				continue
			}
			if strings.TrimSpace(p.ID) == unitID && (proj == "" || strings.TrimSpace(p.Proj) == "" || strings.TrimSpace(p.Proj) == proj) {
				latest = ADDesignBinding{}
				found = false
			}
		case FactProjectDeleted:
			var p struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(f.Payload, &p); err != nil {
				continue
			}
			if found && strings.TrimSpace(p.ID) != "" && strings.TrimSpace(latest.ProjectID) == strings.TrimSpace(p.ID) {
				latest = ADDesignBinding{}
				found = false
			}
		}
	}
	return latest, found
}

// ADDesignLedger 是设计运行与项目 BRD 所在的账本名。
const ADDesignLedger = "projects"

// ADDesignStageRecord 是一次阶段事实在重放视图里的样子。
type ADDesignStageRecord struct {
	Stage         string `json:"stage"`
	State         string `json:"state"` // finished | failed | corrected
	Seq           int    `json:"seq"`
	At            string `json:"at,omitempty"`
	PromptVersion string `json:"promptVersion,omitempty"`
	SchemaID      string `json:"schemaId,omitempty"`
	// SkillVersion / SkillDigest 是这一阶段所用架构师技能的版本与摘要（Gitee #IL48ZS T9）。
	// 旧账本没有它们时为空，omitempty 保证重放字节不变。
	SkillVersion string `json:"skillVersion,omitempty"`
	SkillDigest  string `json:"skillDigest,omitempty"`
	Corrections  int    `json:"corrections,omitempty"`
	// ModelAttempts 是这一阶段模型调用总次数（首次 + 格式重问 + 定点修正），omitempty 兼容旧账本。
	ModelAttempts   int                           `json:"modelAttempts,omitempty"`
	Model           string                        `json:"model,omitempty"`
	ConfiguredModel string                        `json:"configuredModel,omitempty"`
	ActualModel     string                        `json:"actualModel,omitempty"`
	FallbackUsed    bool                          `json:"fallbackUsed,omitempty"`
	FallbackReason  string                        `json:"fallbackReason,omitempty"`
	Tokens          int                           `json:"tokens,omitempty"`
	Attempt       int                  `json:"attempt,omitempty"`
	TargetIDs     []string             `json:"targetIds,omitempty"`
	Issues        []domain.DesignIssue          `json:"issues,omitempty"`
	Detail        string                        `json:"detail,omitempty"`
	SubStages     []domain.ADDesignSubStageStat `json:"subStages,omitempty"`
}

// ADDesignRunView 是一次设计运行的重放结果。
//
// Design 只在「至少一个阶段完成」时有值：它是最后一次完成的阶段事实里的累积快照。
// 失败阶段不会把 Design 清空——失败保留已完成的产物，这正是「不落半份设计」的另一面：
// 已完成的阶段产物是真实发生过的，不能因为后一阶段失败而消失。
type ADDesignRunView struct {
	Run        domain.ADDesignRun    `json:"run"`
	State      string                `json:"state"`
	Stage      string                `json:"stage"`
	Seq        int                   `json:"seq"`
	Stages     []ADDesignStageRecord `json:"stages,omitempty"`
	Design     *domain.ADContract    `json:"design,omitempty"`
	Issues     []domain.DesignIssue  `json:"issues,omitempty"`
	Detail     string                `json:"detail,omitempty"`
	Voided     bool                            `json:"voided,omitempty"`
	Canceled   bool                            `json:"canceled,omitempty"`
	FinishedAt string                          `json:"finishedAt,omitempty"`
	GinCode    *domain.GinCodeValidationResult `json:"gincode,omitempty"`
	// StageD1Design 保存阶段 D 中已完成子步骤 D1 的检查点快照（供 resumeFrom=D 复用 D1），不序列化。
	StageD1Design *domain.ADContract `json:"-"`
}

// ADDesignRunsView 是一本账上所有设计运行（按开始顺序）。
type ADDesignRunsView struct {
	Seq  int               `json:"seq"`
	Runs []ADDesignRunView `json:"runs"`
}

// ProjectADDesignRuns 重放一本账上的设计运行。
//
// proj 为空表示不过滤（项目页与诊断用）；旧账本没有这些事实时返回空视图，
// 这不影响任何既有投影——ProjectProjects 不读它。
func ProjectADDesignRuns(facts []Fact, proj string) (*ADDesignRunsView, error) {
	v := &ADDesignRunsView{Seq: len(facts), Runs: []ADDesignRunView{}}
	idx := map[string]int{}
	get := func(runID string) *ADDesignRunView {
		if i, ok := idx[runID]; ok {
			return &v.Runs[i]
		}
		return nil
	}
	proj = strings.TrimSpace(proj)
	// keep 判这笔事实是否属于要读的项目。proj 为空表示不过滤（诊断用）；
	// 非空时与 proj 比——「和自己比」永远为真，等于过滤器从未生效（P4 遗留缺陷，P5 修）。
	keep := func(p string) bool {
		return proj == "" || strings.TrimSpace(p) == proj
	}

	for _, f := range facts {
		switch f.Type {
		case FactADDesignRunStarted:
			var r domain.ADDesignRun
			if err := json.Unmarshal(f.Payload, &r); err != nil {
				return nil, fmt.Errorf("重放 %s 失败：%w", f, err)
			}
			if r.RunID == "" || !keep(r.ProjectID) {
				continue
			}
			if _, ok := idx[r.RunID]; ok {
				// 同一 RunID 只能开始一次：Dapr 实例号唯一，重复事实视为账本异常，
				// 但重放不能因此整体不可用——保留第一条，后来的忽略。
				continue
			}
			if r.Stage == "" {
				if r.Mode == domain.ADDesignModePBCDetail {
					r.Stage = domain.ADDesignStageC
				} else {
					r.Stage = domain.ADDesignStageA
				}
			}
			if r.State == "" {
				r.State = domain.ADDesignStateRunning
			}
			idx[r.RunID] = len(v.Runs)
			v.Runs = append(v.Runs, ADDesignRunView{Run: r, State: r.State, Stage: r.Stage, Seq: f.Seq})

		case FactADDesignRunResumed:
			var p domain.ADDesignStageFact
			if err := json.Unmarshal(f.Payload, &p); err != nil {
				return nil, fmt.Errorf("重放 %s 失败：%w", f, err)
			}
			r := get(p.RunID)
			if r == nil || !keep(p.ProjectID) {
				continue
			}
			r.State = domain.ADDesignStateRunning
			if p.Stage != "" {
				r.Stage = p.Stage
			}
			r.Issues, r.Detail, r.FinishedAt = nil, "", ""

		case FactADDesignStageFinished, FactADDesignStageFailed, FactADDesignStageCorrected:
			var p domain.ADDesignStageFact
			if err := json.Unmarshal(f.Payload, &p); err != nil {
				return nil, fmt.Errorf("重放 %s 失败：%w", f, err)
			}
			r := get(p.RunID)
			if r == nil || !keep(p.ProjectID) {
				continue
			}
			rec := ADDesignStageRecord{
				Stage: p.Stage, State: p.State, Seq: f.Seq, At: orFactAt(p.At, f.At),
				PromptVersion: p.PromptVersion, SchemaID: p.SchemaID,
				SkillVersion: p.SkillVersion, SkillDigest: p.SkillDigest, Corrections: p.Corrections,
				ModelAttempts:   p.ModelAttempts,
				Model:           p.Model,
				ConfiguredModel: p.ConfiguredModel,
				ActualModel:     p.ActualModel,
				FallbackUsed:    p.FallbackUsed,
				FallbackReason:  p.FallbackReason,
				Tokens:          p.Tokens, Attempt: p.Attempt, TargetIDs: p.TargetIDs,
				Issues: p.Issues, Detail: p.Detail, SubStages: p.SubStages,
			}
			if rec.State == "" {
				switch f.Type {
				case FactADDesignStageFinished:
					rec.State = "finished"
				case FactADDesignStageFailed:
					rec.State = "failed"
				default:
					rec.State = "corrected"
				}
			}
			r.Stages = append(r.Stages, rec)
			switch f.Type {
			case FactADDesignStageFinished:
				if p.Design != nil {
					r.Design = p.Design
				}
				// 任何阶段一旦完成（尤其是新跑的 A/B/C 或已完成的 D），先前的 D1 失败检查点均立即失效，
				// 防止陈旧 D1 快照覆盖新版 Stage B/C 产物。
				r.StageD1Design = nil
				if p.Stage != "" {
					r.Stage = p.Stage
				}
				if next, ok := domain.ADDesignNextStageForMode(r.Run.Mode, p.Stage); ok {
					r.Stage = next
				}
				r.State = domain.ADDesignStateRunning
				r.Issues, r.Detail = p.Issues, ""
			case FactADDesignStageFailed:
				// 失败保留已完成阶段的快照；状态停在 blocked，不往前推。
				// 若阶段 D 的子步骤 D1 最终处于 finished 状态而 D2/收敛失败，仅投影净化后的 D1 块
				//（显式清除全部 D2 块残留）作为 StageD1Design，供 resumeFrom=D 干净复用；其余失败一律清空。
				r.StageD1Design = nil
				if p.Stage == domain.ADDesignStageD && p.Design != nil {
					d1State := ""
					for _, ss := range p.SubStages {
						if ss.SubStage == domain.ADDesignStageD1 {
							d1State = ss.State
						}
					}
					if d1State == "finished" {
						r.StageD1Design = sanitizeStageD1Checkpoint(p.Design)
					}
				}
				r.State = domain.ADDesignStateBlocked
				if p.Stage != "" {
					r.Stage = p.Stage
				}
				r.Issues, r.Detail = p.Issues, p.Detail
			}

		case FactADDesignRunFinished:
			var p domain.ADDesignRunResult
			if err := json.Unmarshal(f.Payload, &p); err != nil {
				return nil, fmt.Errorf("重放 %s 失败：%w", f, err)
			}
			r := get(p.RunID)
			if r == nil || !keep(p.ProjectID) {
				continue
			}
			if p.State != "" {
				r.State = p.State
			}
			if p.Stage != "" {
				r.Stage = p.Stage
			}
			r.Voided = p.Voided || r.Voided
			r.Issues = p.Issues
			r.Detail = p.Detail
			r.FinishedAt = orFactAt(p.At, f.At)

		case FactADDesignRunCanceled:
			var p domain.ADDesignCancel
			if err := json.Unmarshal(f.Payload, &p); err != nil {
				return nil, fmt.Errorf("重放 %s 失败：%w", f, err)
			}
			r := get(p.RunID)
			if r == nil || !keep(p.ProjectID) {
				continue
			}
			r.State = domain.ADDesignStateCanceled
			r.Canceled = true
			if p.Stage != "" && r.Stage == "" {
				r.Stage = p.Stage
			}
			r.FinishedAt = orFactAt(p.At, f.At)

		case FactProjectDeleted:
			var p struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(f.Payload, &p); err != nil {
				return nil, fmt.Errorf("重放 %s 失败：%w", f, err)
			}
			pid := strings.TrimSpace(p.ID)
			if pid == "" || !keep(pid) {
				continue
			}
			filtered := v.Runs[:0]
			idx = map[string]int{}
			for _, run := range v.Runs {
				if strings.TrimSpace(run.Run.ProjectID) == pid {
					continue
				}
				idx[run.Run.RunID] = len(filtered)
				filtered = append(filtered, run)
			}
			v.Runs = filtered
		}
	}
	sort.SliceStable(v.Runs, func(i, j int) bool { return v.Runs[i].Seq < v.Runs[j].Seq })
	return v, nil
}

func orFactAt(at, factAt string) string {
	if strings.TrimSpace(at) != "" {
		return at
	}
	return factAt
}

// ADDesignRunOf 取某个运行；不存在返回 nil。
func (v *ADDesignRunsView) ADDesignRunOf(runID string) *ADDesignRunView {
	if v == nil {
		return nil
	}
	for i := range v.Runs {
		if v.Runs[i].Run.RunID == runID {
			return &v.Runs[i]
		}
	}
	return nil
}

// ADDesignRunCurrent 取某项目最近一次设计运行；没有返回 nil。
func (v *ADDesignRunsView) ADDesignRunCurrent(proj string) *ADDesignRunView {
	if v == nil {
		return nil
	}
	for i := len(v.Runs) - 1; i >= 0; i-- {
		if strings.TrimSpace(v.Runs[i].Run.ProjectID) == strings.TrimSpace(proj) {
			return &v.Runs[i]
		}
	}
	return nil
}

// ADDesignStageSnapshot 是一个已完成阶段结束时的快照（Gitee #IL48ZS T5）。
//
// 为什么要单独给：ADDesignStageRecord 只记 Seq / Issues / Model 这类元数据，
// 差异预览需要「每阶段收尾时那份设计长什么样」。快照刻意不进 runs 列表响应——
// 一次运行最多六份全量 JSON，列表每次带上它们会让项目页的响应膨胀几十倍。
type ADDesignStageSnapshot struct {
	Stage  string               `json:"stage"`
	Seq    int                  `json:"seq"`
	At     string               `json:"at,omitempty"`
	Design *domain.ADContract   `json:"design,omitempty"`
	Issues []domain.DesignIssue `json:"issues,omitempty"`
}

// ADDesignSnapshotsView 是一次运行各已完成阶段的快照。
//
// Stages 按 A–F 的阶段顺序给出（不是账本顺序）：阶段顺序由 domain 登记，
// 这里不另排一套。同一阶段完成过多次（blocked 后按阶段续跑）时取最后一次
// finished 的那条——重放口径与 ADDesignRunView.Design 一致：以最后一次为准。
type ADDesignSnapshotsView struct {
	RunID  string                  `json:"runId"`
	Stages []ADDesignStageSnapshot `json:"stages"`
}

// StageSnapshot 取某阶段的快照；没有则返回 false（调用方必须显式处理，
// 不能拿相邻阶段顶上）。
func (v *ADDesignSnapshotsView) StageSnapshot(stage string) (ADDesignStageSnapshot, bool) {
	if v == nil {
		return ADDesignStageSnapshot{}, false
	}
	for _, s := range v.Stages {
		if s.Stage == stage {
			return s, true
		}
	}
	return ADDesignStageSnapshot{}, false
}

// ADDesignStageSnapshots 按 runID 取每个已完成阶段结束时的快照。
//
// 只认 finished 事实：failed 也带 Design（保留草案），但它是「这一阶段没通过」的
// 半成品，混进差异预览会把「没通过的草案」当成一次正式产出。运行不存在时返回
// 错误而不是空视图——空视图会被读成「运行在、但一个阶段都没完成」。
func ADDesignStageSnapshots(facts []Fact, runID string) (*ADDesignSnapshotsView, error) {
	runID = strings.TrimSpace(runID)
	out := &ADDesignSnapshotsView{RunID: runID, Stages: []ADDesignStageSnapshot{}}
	if runID == "" {
		return out, nil
	}
	seen := map[string]bool{}
	for _, f := range facts {
		switch f.Type {
		case FactADDesignRunStarted:
			var r domain.ADDesignRun
			if err := json.Unmarshal(f.Payload, &r); err != nil {
				return nil, fmt.Errorf("重放 %s 失败：%w", f, err)
			}
			if r.RunID == runID {
				seen["started"] = true
			}
		case FactADDesignStageFinished:
			var p domain.ADDesignStageFact
			if err := json.Unmarshal(f.Payload, &p); err != nil {
				return nil, fmt.Errorf("重放 %s 失败：%w", f, err)
			}
			if p.RunID != runID || strings.TrimSpace(p.Stage) == "" {
				continue
			}
			seen["started"] = true
			out.Stages = append(out.Stages, ADDesignStageSnapshot{
				Stage: p.Stage, Seq: f.Seq, At: orFactAt(p.At, f.At),
				Design: p.Design, Issues: p.Issues,
			})
		}
	}
	if !seen["started"] && len(out.Stages) == 0 {
		return nil, fmt.Errorf("设计运行 %s 不存在", runID)
	}
	// 同一阶段多次完成：保留 Seq 最大的那条（最后一次），再按阶段序排。
	last := map[string]ADDesignStageSnapshot{}
	for _, s := range out.Stages {
		if prev, ok := last[s.Stage]; !ok || s.Seq > prev.Seq {
			last[s.Stage] = s
		}
	}
	out.Stages = out.Stages[:0]
	for _, stage := range domain.ADDesignStageOrder() {
		if s, ok := last[stage]; ok {
			out.Stages = append(out.Stages, s)
		}
	}
	// 不在 A–F 之内的阶段（历史异常数据）排在后面：不丢、也不冒充正常阶段。
	extra := make([]string, 0)
	for stage := range last {
		known := false
		for _, s := range domain.ADDesignStageOrder() {
			if s == stage {
				known = true
				break
			}
		}
		if !known {
			extra = append(extra, stage)
		}
	}
	sort.Strings(extra)
	for _, stage := range extra {
		out.Stages = append(out.Stages, last[stage])
	}
	return out, nil
}

// StageDone 判某个阶段是否已经完成过（有 finished 事实）。
//
// 幂等靠它：Activity 重放时同一阶段已经有 finished 就跳过模型调用与落账，
// 只回报「这一步早就成了」。
func (v *ADDesignRunView) StageDone(stage string) bool {
	if v == nil {
		return false
	}
	for _, s := range v.Stages {
		if s.Stage == stage && s.State == "finished" {
			return true
		}
	}
	return false
}

// StageFailed 判某个阶段是否留下过失败诊断。
func (v *ADDesignRunView) StageFailed(stage string) bool {
	if v == nil {
		return false
	}
	for _, s := range v.Stages {
		if s.Stage == stage && s.State == "failed" {
			return true
		}
	}
	return false
}

// RetryAttempts 数某个运行累计失败过几次（按阶段失败事实计）。
//
// 续跑实例号按它编号（runID + 第几次重试）：N 只能由账本里已发生的 failed 事实推出，
// 不能取时钟或随机数，否则重放出来的实例号与当初不一致。
//
// 为什么按「整次运行的失败数」而不是「某阶段的失败数」：取消时手里只有运行视图，
// 当前阶段可能已经推进到下一阶段（续跑成功之后），按阶段数就会还原出首次实例号，
// 终止错实例。整次运行的重试序号在开始与取消两侧算出同一个值。返回 0 表示还没失败过。
func (v *ADDesignRunsView) RetryAttempts(runID string) int {
	if v == nil {
		return 0
	}
	n := 0
	for _, r := range v.Runs {
		if r.Run.RunID != runID {
			continue
		}
		for _, s := range r.Stages {
			if s.State == "failed" {
				n++
			}
		}
	}
	return n
}

// FindReusableADDesignRun 在整本设计运行账本中查找与给定输入指纹完全一致、
// 已完成（done）且未作废（!Voided）的最新设计运行，供跨项目确定性复用（#IL5685）。
// 历史运行若未记录 InputFingerprint，则按同一算法由 BRDDigest/Scope/SpecVersion/SkillDigest/Model 现算比对。
func FindReusableADDesignRun(facts []Fact, fingerprint string) (*ADDesignRunView, error) {
	fingerprint = strings.TrimSpace(fingerprint)
	if fingerprint == "" {
		return nil, nil
	}
	all, err := ProjectADDesignRuns(facts, "")
	if err != nil {
		return nil, err
	}
	for i := len(all.Runs) - 1; i >= 0; i-- {
		r := all.Runs[i]
		if r.State != domain.ADDesignStateDone || r.Voided || r.Design == nil {
			continue
		}
		fp := strings.TrimSpace(r.Run.InputFingerprint)
		if fp == "" {
			fp = domain.ADDesignInputFingerprintWithMode(
				r.Run.BRDDigest, r.Run.Scope, r.Run.Mode, r.Run.SpecVersion, r.Run.SkillDigest, r.Run.Model, r.Run.SourceVersions)
		}
		if fp == fingerprint {
			cp := r
			return &cp, nil
		}
	}
	return nil, nil
}

// sanitizeStageD1Checkpoint 复制一份仅含 D1 及前序块的检查点副本，清空全部 D2 块，
// 防止 D2 失败轮的脏接口/事件/时序污染下一次 resumeFrom=D。
func sanitizeStageD1Checkpoint(src *domain.ADContract) *domain.ADContract {
	if src == nil {
		return nil
	}
	cp := *src
	cp.APIs = nil
	cp.APISpecs = nil
	cp.Events = nil
	cp.EventSpecs = nil
	cp.SystemSequences = nil
	cp.PBCSequences = nil
	return &cp
}
