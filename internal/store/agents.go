package store

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
)

// 本文件是 v2.3 新增的两条账本线：
//
//   - units 日志：交付单元的构成（pbc / agent / hybrid）与项目级 BRD。
//     单元属于「项目」而不是某次交付，所以单独一条日志。
//   - agents 日志：数字员工的定义、评测运行、发布与灰度。
//     Agent 是可复用资产，不属于某个 PBC；某个交付单元只是引用它的 id。
//
// 两条线都遵守同一套规则：只追加、可重放、投影是纯函数。

// UnitRepoBinding 是交付单元级的 Git 仓库绑定（一个交付单元一个仓库）。
// 当项目未绑定外部 Git 仓库时，默认托管在服务端配置的 GitLab 群组下（Managed=true）。
type UnitRepoBinding struct {
	Subdir       string `json:"subdir,omitempty"`
	AutoPR       bool   `json:"autoPr,omitempty"`
	Role         string `json:"role,omitempty"`
	WebhookID    string `json:"webhookId,omitempty"`
	Provider     string `json:"provider"`
	BaseURL      string `json:"baseUrl,omitempty"`
	Repo         string `json:"repo"`
	WebURL       string `json:"webUrl,omitempty"`
	Branch       string `json:"branch,omitempty"`
	Managed      bool   `json:"managed,omitempty"`
	CredentialID string `json:"credentialId,omitempty"`
}

// Unit 是一个交付单元的登记信息。进度（head/tags）由各自的 PBC 日志给出。
type Unit struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Code           string `json:"code"`
	Kind           string `json:"kind"`
	AgentID        string `json:"agentId,omitempty"`
	Profile        string `json:"profile,omitempty"`
	Responsibility string `json:"responsibility,omitempty"`
	// Proj 是所属项目（v2.7 起交付单元挂在项目下，不再是全局列表）。
	// 老账本里没有这个字段的单元归入 DefaultProject。
	Proj string `json:"proj,omitempty"`
	// Repo 是该交付单元独立绑定的 Git 仓库（例如默认托管在 GitLab i3-products 群组下）。
	Repo *UnitRepoBinding `json:"repo,omitempty"`
	// RegistrySeq 绑定作废请求与这一版登记，避免延迟写入误伤重登后的单元。
	RegistrySeq   int  `json:"registrySeq,omitempty"`
	Deleting      bool `json:"deleting,omitempty"`
	Reregistered  bool `json:"-"`
	ScopeStartSeq int  `json:"-"`
}

// UnitsView 是 units 日志的投影。
type UnitsView struct {
	Seq     int             `json:"seq"`
	Units   []Unit          `json:"units"`
	Removed map[string]Unit `json:"-"`
}

// BRDVersion 是项目级 BRD 的一次保存。
type BRDVersion struct {
	V    string `json:"v"`
	At   string `json:"at"`
	By   string `json:"by"`
	St   string `json:"st"`
	Note string `json:"note"`
	Text string `json:"text,omitempty"`
	File string `json:"file,omitempty"`
	// ConfirmedBy / ConfirmedAt 只在 brd.confirmed 重放时填。
	ConfirmedBy string `json:"confirmedBy,omitempty"`
	ConfirmedAt string `json:"confirmedAt,omitempty"`
	// ConfirmReason 是「评审结论为有阻断项」时确认人写下的理由。
	// 老账本的确认事实没有 reason 字段：缺省即空串，重放行为不变。
	ConfirmReason string `json:"confirmReason,omitempty"`
	// Source 是这一版正文的来源（手动编辑 / 手动上传 / WorkBuddy / 连接器拉取）。
	// 老账本没有这个字段：缺省空串，重放行为不变，页面按有无 file 回落成人工来源。
	Source string `json:"source,omitempty"`
	// External 是这一版来自外部文档的出处（Gitee #IL2RJ7）：外部文档 id、版本号、
	// 更新时间与读取时间。幂等判断只认 id + version，改了正文的上一版与它无关。
	External     *BRDExternal `json:"external,omitempty"`
	Original     string       `json:"-"`
	Seq          int          `json:"-"`
	ConfirmedSeq int          `json:"-"`
}

// BRDExternal 是 BRD 某一版对应的外部文档出处。
type BRDExternal struct {
	ConnectorID string `json:"connectorId,omitempty"`
	ID          string `json:"id"`
	Version     string `json:"version"`
	UpdatedAt   string `json:"updatedAt,omitempty"`
	ReadAt      string `json:"readAt,omitempty"`
}

// BRD 评审结论三档（Gitee #IL2RJ8）：通过 / 有建议 / 有阻断项。
//
// 没有第四档，也没有「无法判定」：评审本身跑不通时就不落 brd.reviewed 事实，
// 页面显示的是「未评审」或失败原因——而不是给一个看着像结论的灰档。
const (
	BRDVerdictPass    = "pass"
	BRDVerdictSuggest = "suggest"
	BRDVerdictBlock   = "block"
)

// BRD 评审条目的三个类别：完备性缺项 / 与现有系统的事实冲突 / 术语与口径不一致。
const (
	BRDReviewCatCompleteness = "completeness"
	BRDReviewCatConflict     = "conflict"
	BRDReviewCatTerminology  = "terminology"
)

// BRDReviewItem 是一条评审意见：类别 + 条款位置 + 依据 + 建议。
//
// Locator 指向 BRD 里的章节或原文片段，是评审能被人复核的前提；
// 只有结论没有位置的条目没有复核价值，解析时会丢弃。
type BRDReviewItem struct {
	Category string `json:"category"`
	Locator  string `json:"locator"`
	Basis    string `json:"basis"`
	Advice   string `json:"advice"`
}

// BRDReview 是某个 BRD 版本的一次结构化评审结论。
//
// V 是评审针对的 BRD 版本号。它和 BRDView.V（当前最新版）不一致时，
// 这条评审按「需重评」处理——失效是读时判断，不是往账本写一条「作废」。
// KnowledgeBase 说明这一轮到底做了什么比对：没接知识库时恒为 false，
// 页面据此写明「未接知识库，未做跨系统比对」，而不是假装比过。
type BRDReview struct {
	V       string `json:"v"`
	Verdict string `json:"verdict"`
	// Items 是评审条目。空结果也必须是空数组（[]），不能落成字段缺失：
	// 页面按长度分组展示，缺字段会被当成「读不到结果」而不是「没有意见」。
	Items []BRDReviewItem `json:"items"`
	Model string          `json:"model,omitempty"`
	By    string          `json:"by,omitempty"`
	At    string          `json:"at"`
	// Scope 是这一轮评审覆盖的范围：本版只做文档内完备性检查与仓库内已有 AD/Backlog 的口径比对。
	Scope string `json:"scope"`
	// KnowledgeBase 是「跨系统知识库比对」这个能力有没有真的跑过。
	// 依赖的 WorkBuddy 知识库检索还没接入，所以这一版恒为 false，
	// 等依赖 issue 接好之后再按真实调用结果落账——绝不先写 true 占位。
	KnowledgeBase bool   `json:"knowledgeBase"`
	KnowledgeNote string `json:"knowledgeNote"`
	// RepoDocs 是这一轮实际拿到并参与比对的仓库内文档版本（没有绑定或没有文档时为空）。
	RepoDocs []string `json:"repoDocs,omitempty"`
	// Truncated 表示提示词材料超出预算、部分正文/文档未纳入本轮评审。
	Truncated bool `json:"truncated,omitempty"`
	Tokens    int  `json:"tokens,omitempty"`
	Seq       int  `json:"-"`
}

// BRDView 是 BRD 的版本线。Text 只在最新一版上返回，避免每次全量。
type BRDView struct {
	V                string       `json:"v"`
	St               string       `json:"st"`
	At               string       `json:"at"`
	By               string       `json:"by"`
	Text             string       `json:"text"`
	Vers             []BRDVersion `json:"versions"`
	Words            int          `json:"words"`
	ConfirmedVersion string       `json:"confirmedVersion,omitempty"`
	// Reviews 按 BRD 版本号索引，同一版本只保留最近一次评审（后一条覆盖前一条）。
	Reviews map[string]*BRDReview `json:"reviews,omitempty"`
}

// ReviewOf 取某个版本的最近一次评审；没有返回 nil。
func (v *BRDView) ReviewOf(number string) *BRDReview {
	if v == nil || v.Reviews == nil {
		return nil
	}
	return v.Reviews[number]
}

// LatestReview 取版本线上按落账顺序最后一条评审（可能属于旧版本）。
func (v *BRDView) LatestReview() *BRDReview {
	if v == nil || len(v.Reviews) == 0 {
		return nil
	}
	var out *BRDReview
	for _, r := range v.Reviews {
		if r != nil && (out == nil || r.Seq > out.Seq) {
			out = r
		}
	}
	return out
}

// ReviewState 是页面要显示的「这一版评审过没有、结论是什么」（Gitee #IL2RJ8）。
//
// 优先给当前最新版自己的评审；没有就退回最近一次评审并标 Stale。
// 失效判定只看「评审的 v 是不是当前最新版」：BRD 出一条新 brd.saved 之后旧评审
// 立刻变「需重评」，但账本里那条事实一个字都不改——读时判断，不写「作废」。
// 一条评审都没有时返回 nil, false，页面显示「未评审」而不是猜一个「通过」。
func (v *BRDView) ReviewState() (review *BRDReview, stale bool) {
	latest := v.Latest()
	if latest == nil {
		return nil, false
	}
	if r := v.ReviewOf(latest.V); r != nil {
		return r, false
	}
	if r := v.LatestReview(); r != nil {
		return r, true
	}
	return nil, false
}

// BRDConfirmation 引用写入的草稿事实，提交确认只记录决定，不重复保存正文。
type BRDConfirmation struct {
	Proj     string `json:"proj"`
	V        string `json:"v"`
	DraftSeq int    `json:"draftSeq"`
	// Reason 只在「评审结论为有阻断项」时要求非空，随确认事实一起落账。
	// 老账本没有该字段：缺省即空串，重放不需要补写历史。
	Reason string `json:"reason,omitempty"`
}

func (v *BRDView) Latest() *BRDVersion {
	if len(v.Vers) == 0 {
		return nil
	}
	return &v.Vers[len(v.Vers)-1]
}

func (v *BRDView) Version(number string) *BRDVersion {
	for i := len(v.Vers) - 1; i >= 0; i-- {
		if v.Vers[i].V == number {
			return &v.Vers[i]
		}
	}
	return nil
}

func (v *BRDView) Confirmed() *BRDVersion {
	for i := len(v.Vers) - 1; i >= 0; i-- {
		if v.Vers[i].St == domain.StAccepted {
			return &v.Vers[i]
		}
	}
	return nil
}

// WorkerRunHistoryLimit 是单个平台员工在 AgentsView.WorkerHistory 中保留的最新记录条数上限。
// 超出上限的早期流水会被截断以防内存膨胀，但全量累计统计保留在 WorkerPersistedStats 中不丢失。
const WorkerRunHistoryLimit = 200

// WorkerHistoryStats 汇总单名平台员工在 agents 账本中的全量累计执行统计。
type WorkerHistoryStats struct {
	TotalRuns   int    `json:"totalRuns"`
	SuccessRuns int    `json:"successRuns"`
	FailedRuns  int    `json:"failedRuns"`
	TotalTokens int    `json:"totalTokens"`
	LastRunAt   string `json:"lastRunAt,omitempty"`
}

// WorkerRunKey 记录已落盘的平台员工执行指纹，供历史聚合按 runId 与 15 秒窗口严格去重，
// 即使 WorkerHistory 因 200 条上限截断也不会把更早期的 ledger 记录与单元回溯重复计数。
type WorkerRunKey struct {
	RunID      string
	Unit       string
	StoryID    string
	Stage      string
	FinishedAt string
}

// AgentsView 是 agents 日志的投影。
type AgentsView struct {
	Seq                  int                                 `json:"seq"`
	Agents               map[string]*domain.Agent            `json:"agents"`
	Order                []string                            `json:"order"` // 首次定义的顺序，前端名片按此排列
	Traffic              map[string]AgentTraffic             `json:"-"`
	WorkerConfigs        map[string]domain.WorkerConfig      `json:"workerConfigs,omitempty"`
	WorkerHistory        map[string][]domain.WorkerRunRecord `json:"workerHistory,omitempty"`
	WorkerPersistedStats map[string]WorkerHistoryStats       `json:"workerPersistedStats,omitempty"`
	WorkerRunIndex       map[string][]WorkerRunKey           `json:"-"`
}

// WorkerConfigOf 返回指定平台员工的生效配置：账本已有配置事实时返回最新投影，否则回落默认值。
func (v *AgentsView) WorkerConfigOf(agentID string) domain.WorkerConfig {
	if v != nil && v.WorkerConfigs != nil {
		if cfg, ok := v.WorkerConfigs[agentID]; ok {
			return cfg
		}
	}
	return domain.DefaultWorkerConfig(agentID)
}

func ProjectUnits(facts []Fact) (*UnitsView, error) {
	return projectUnits(facts, nil)
}

// ProjectUnitRegistrations 提取每次已接受的登记，供历史读取按原登记核对归属。
func ProjectUnitRegistrations(facts []Fact) (*UnitsView, map[int]Unit, error) {
	registrations := make(map[int]Unit)
	view, err := projectUnits(facts, func(unit Unit) { registrations[unit.RegistrySeq] = unit })
	return view, registrations, err
}

func projectUnits(facts []Fact, recordRegistration func(Unit)) (*UnitsView, error) {
	v := &UnitsView{Seq: len(facts), Removed: map[string]Unit{}}
	seen := map[string]bool{}
	for _, f := range facts {
		if err := applyUnitsFact(v, f, seen, recordRegistration); err != nil {
			return nil, err
		}
	}
	return v, nil
}

func applyUnitsFact(v *UnitsView, f Fact, seen map[string]bool, recordRegistration func(Unit)) error {
	switch f.Type {
	case FactUnitCreated:
		var u Unit
		if err := json.Unmarshal(f.Payload, &u); err != nil {
			return fmt.Errorf("重放 %s 失败：%w", f, err)
		}
		if u.ID == "" {
			return fmt.Errorf("unit 事缺少 id")
		}
		if u.Proj == "" {
			u.Proj = DefaultProject
		}
		u.Kind = domain.ParseKind(u.Kind).String()
		u.RegistrySeq = f.Seq
		if seen[u.ID] {
			for i := range v.Units {
				if v.Units[i].ID == u.ID {
					u.Deleting = v.Units[i].Deleting
					u.Reregistered = v.Units[i].Reregistered
					u.withPriorScope(v.Units[i])
					if u.Repo == nil && v.Units[i].Repo != nil {
						repoCopy := *v.Units[i].Repo
						u.Repo = &repoCopy
					}
					v.Units[i] = u
					if recordRegistration != nil {
						recordRegistration(u)
					}
				}
			}
			return nil
		}
		seen[u.ID] = true
		previous, removed := v.Removed[u.ID]
		u.Reregistered = removed
		if removed {
			u.withPriorScope(previous)
		}
		delete(v.Removed, u.ID)
		v.Units = append(v.Units, u)
		if recordRegistration != nil {
			recordRegistration(u)
		}

	case FactUnitRemoved:
		var p struct {
			ID         string `json:"id"`
			CreatedSeq int    `json:"createdSeq"`
		}
		if err := json.Unmarshal(f.Payload, &p); err != nil {
			return fmt.Errorf("重放 %s 失败：%w", f, err)
		}
		for i := range v.Units {
			// 旧账本的作废事实没有登记序号，仍按 ID 重放。
			if v.Units[i].ID == p.ID && (p.CreatedSeq == 0 || v.Units[i].RegistrySeq == p.CreatedSeq) {
				v.Removed[p.ID] = v.Units[i]
				v.Units = append(v.Units[:i], v.Units[i+1:]...)
				delete(seen, p.ID)
				break
			}
		}

	case FactUnitPurgeStarted:
		var p struct {
			ID         string `json:"id"`
			CreatedSeq int    `json:"createdSeq"`
		}
		if err := json.Unmarshal(f.Payload, &p); err != nil {
			return fmt.Errorf("重放 %s 失败：%w", f, err)
		}
		for i := range v.Units {
			if v.Units[i].ID == p.ID && (p.CreatedSeq == 0 || v.Units[i].RegistrySeq == p.CreatedSeq) {
				v.Units[i].Deleting = true
				break
			}
		}

	case FactUnitPurged:
		// 彻底删除同时从 Units 与 Removed 剔除，释放原 UnitID（未来新建不再触发 Reregistered）。
		var p struct {
			ID         string `json:"id"`
			CreatedSeq int    `json:"createdSeq"`
		}
		if err := json.Unmarshal(f.Payload, &p); err != nil {
			return fmt.Errorf("重放 %s 失败：%w", f, err)
		}
		for i := range v.Units {
			if v.Units[i].ID == p.ID && (p.CreatedSeq == 0 || v.Units[i].RegistrySeq == p.CreatedSeq) {
				v.Units = append(v.Units[:i], v.Units[i+1:]...)
				delete(seen, p.ID)
				break
			}
		}
		if prev, ok := v.Removed[p.ID]; ok && (p.CreatedSeq == 0 || prev.RegistrySeq == p.CreatedSeq) {
			delete(v.Removed, p.ID)
		}

	case FactUnitRepoBound, FactUnitRepoUnbound:
		var p struct {
			ID   string           `json:"id"`
			Repo *UnitRepoBinding `json:"repo"`
		}
		if err := json.Unmarshal(f.Payload, &p); err != nil {
			return fmt.Errorf("重放 %s 失败：%w", f, err)
		}
		if p.ID == "" || (f.Type == FactUnitRepoBound && p.Repo == nil) {
			return nil
		}
		for i := range v.Units {
			if v.Units[i].ID == p.ID {
				if f.Type == FactUnitRepoUnbound {
					v.Units[i].Repo = nil
					break
				}
				repoCopy := *p.Repo
				v.Units[i].Repo = &repoCopy
				break
			}
		}
	}
	return nil
}

// 同一项目复登会保留原账本。只有归属改变才需要划定新旧制品的范围。
func (u *Unit) withPriorScope(previous Unit) {
	u.ScopeStartSeq = previous.ScopeStartSeq
	if u.Proj != previous.Proj || u.Kind != previous.Kind {
		u.ScopeStartSeq = u.RegistrySeq
	}
}

// ProjectBRD 重放某个项目的 BRD 版本线。
//
// v2.7 起 BRD 挂在项目上：同一条 units 日志里按 payload 的 proj 过滤。
// 老账本里的 BRD 事实没有 proj 字段，归入 DefaultProject。
func ProjectBRD(facts []Fact, proj string) (*BRDView, error) {
	if proj == "" {
		proj = DefaultProject
	}
	v := &BRDView{}
	for _, f := range facts {
		if f.Type == FactProjectDeleted {
			var p struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(f.Payload, &p); err != nil {
				return nil, fmt.Errorf("重放 %s 失败：%w", f, err)
			}
			if strings.TrimSpace(p.ID) == proj {
				v = &BRDView{}
			}
			continue
		}
		// brd.reviewed 只挂评审结论，不改变版本线（Gitee #IL2RJ8）。
		// 放在 brd.confirmed / brd.saved 之前分支：它俩和评审事实互不影响。
		if f.Type == FactBRDReviewed {
			var p struct {
				Proj string `json:"proj"`
				BRDReview
			}
			if err := json.Unmarshal(f.Payload, &p); err != nil {
				return nil, fmt.Errorf("重放 %s 失败：%w", f, err)
			}
			// 没写 proj 的评审归 DefaultProject，与 brd.saved 的兼容口径一致。
			if p.Proj == "" {
				p.Proj = DefaultProject
			}
			if p.Proj != proj || p.V == "" {
				continue
			}
			if v.Reviews == nil {
				v.Reviews = map[string]*BRDReview{}
			}
			r := p.BRDReview
			r.Seq = f.Seq
			if r.At == "" {
				r.At = f.At
			}
			if r.By == "" {
				r.By = f.Actor
			}
			v.Reviews[r.V] = &r
			continue
		}
		if f.Type == FactBRDConfirmed {
			var p BRDConfirmation
			if err := json.Unmarshal(f.Payload, &p); err != nil {
				return nil, fmt.Errorf("重放 %s 失败：%w", f, err)
			}
			// 老账本的确认事实没有 proj：归 DefaultProject，与 brd.saved 一样，
			// 否则升级后这些历史确认会被当成别的项目的事实直接跳过。
			if p.Proj == "" {
				p.Proj = DefaultProject
			}
			if p.Proj != proj {
				continue
			}
			draft := v.Latest()
			if draft == nil || draft.V != p.V || draft.Seq != p.DraftSeq || draft.St != domain.StDraft {
				return nil, fmt.Errorf("重放 %s 失败：确认必须指向当时的最新 BRD 草稿", f)
			}
			draft.St, draft.ConfirmedBy, draft.ConfirmedAt, draft.ConfirmedSeq = domain.StAccepted, f.Actor, f.At, f.Seq
			draft.ConfirmReason = p.Reason
			v.St, v.ConfirmedVersion = domain.StAccepted, draft.V
			continue
		}
		if f.Type != FactBRDSaved {
			continue
		}
		var p struct {
			Proj       string `json:"proj"`
			TextBase64 []byte `json:"textBase64"`
			BRDVersion
		}
		if err := json.Unmarshal(f.Payload, &p); err != nil {
			return nil, fmt.Errorf("重放 %s 失败：%w", f, err)
		}
		// 没写 proj 的老事实归 DefaultProject：升级不丢历史。
		if p.Proj == "" {
			p.Proj = DefaultProject
		}
		if p.Proj != proj {
			continue
		}
		// 新一版草稿落账时，上一版草稿变为 superseded：和制品版本线同一规则。
		if p.St == "" {
			p.St = domain.StDraft
		}
		if p.St == domain.StDraft {
			for i := range v.Vers {
				if v.Vers[i].St == domain.StDraft {
					v.Vers[i].St = domain.StSuperseded
				}
			}
		}
		if p.TextBase64 != nil {
			p.Text = string(p.TextBase64)
			if p.File != "" {
				// BOM 只从编辑正文移除，下载的原件仍逐字节等于上传内容。
				p.Original = p.Text
				p.Text = strings.TrimPrefix(p.Text, "\ufeff")
			}
		}
		p.Seq = f.Seq
		v.Vers = append(v.Vers, p.BRDVersion)
		if p.Text != "" {
			v.Text = p.Text
			v.Words = len([]rune(p.Text))
		}
		v.V, v.St, v.At, v.By = p.V, p.St, p.At, p.By
		if p.St == domain.StAccepted {
			// 旧账本在保存事实里直接记录 accepted，沿用原来已经接受的版本。
			v.ConfirmedVersion = p.V
		}
	}
	return v, nil
}

func ProjectAgents(facts []Fact) (*AgentsView, error) {
	v := &AgentsView{
		Seq:                  len(facts),
		Agents:               map[string]*domain.Agent{},
		Traffic:              map[string]AgentTraffic{},
		WorkerConfigs:        map[string]domain.WorkerConfig{},
		WorkerHistory:        map[string][]domain.WorkerRunRecord{},
		WorkerPersistedStats: map[string]WorkerHistoryStats{},
		WorkerRunIndex:       map[string][]WorkerRunKey{},
	}
	type indexedWorkerRun struct {
		seq int
		rec domain.WorkerRunRecord
	}
	rawWorkerHistory := map[string][]indexedWorkerRun{}
	seenWorkerRuns := map[string]bool{}
	for _, f := range facts {
		switch f.Type {
		case FactAgentDefined:
			var a domain.Agent
			if err := json.Unmarshal(f.Payload, &a); err != nil {
				return nil, fmt.Errorf("重放 %s 失败：%w", f, err)
			}
			if a.ID == "" {
				return nil, fmt.Errorf("agent 事缺少 id")
			}
			// 定义升级（例如原型 v2.6 换了编排）只覆盖定义本身，
			// 不抹掉已经发生的发布/灰度/构建：那些是事件，不是配置。
			if old := v.Agents[a.ID]; old != nil {
				a.Published, a.Rollout, a.RollbackTo = old.Published, old.Rollout, old.RollbackTo
				if a.BuiltDigest == "" {
					a.BuiltDigest = old.BuiltDigest
				}
			}
			a.EnsureDigest()
			if _, ok := v.Agents[a.ID]; !ok {
				v.Order = append(v.Order, a.ID)
			}
			v.Agents[a.ID] = &a

		case FactAgentEvalRun:
			var p struct {
				AgentID string         `json:"agentId"`
				Run     domain.EvalRun `json:"run"`
			}
			if err := json.Unmarshal(f.Payload, &p); err != nil {
				return nil, fmt.Errorf("重放 %s 失败：%w", f, err)
			}
			a := v.Agents[p.AgentID]
			if a == nil {
				continue
			}
			// 新的在前：评测台默认拿 runs[0] 作为本轮。
			a.Runs = append([]domain.EvalRun{p.Run}, a.Runs...)
			if p.Run.Total > 0 {
				a.Eval = [2]int{p.Run.Pass, p.Run.Total}
			}
			// 版本只前进不后退：构建定版本，评测只报告「评的是哪一版」。
			// 拿旧版本的评测结果回来，不该把刚构建出来的版本号退回去。
			if p.Run.Ver != "" && verNewer(p.Run.Ver, a.Ver) {
				a.Ver = p.Run.Ver
			}
			a.EnsureDigest()

		case FactAgentPublish:
			var p struct {
				AgentID string `json:"agentId"`
				Ver     string `json:"ver"`
				Digest  string `json:"digest"`
			}
			if err := json.Unmarshal(f.Payload, &p); err != nil {
				return nil, fmt.Errorf("重放 %s 失败：%w", f, err)
			}
			if a := v.Agents[p.AgentID]; a != nil {
				v.publishAgent(a, p.Ver, p.Digest, f.Seq)
				if p.Ver != "" {
					a.Ver = p.Ver
				}
				if p.Digest != "" {
					a.Digest = p.Digest
				}
				a.Published = true
				a.Rollout = 10 // 发布即第一档，不许直接全量
				a.RollbackTo = ""
			}

		case FactAgentRollout:
			var p struct {
				AgentID    string `json:"agentId"`
				Pct        int    `json:"pct"`
				PublishSeq int    `json:"publishSeq"`
			}
			if err := json.Unmarshal(f.Payload, &p); err != nil {
				return nil, fmt.Errorf("重放 %s 失败：%w", f, err)
			}
			if a := v.Agents[p.AgentID]; a != nil && validRollout(p.Pct) {
				traffic := v.Traffic[p.AgentID]
				if p.PublishSeq != 0 && (traffic.Candidate == nil || traffic.Candidate.PublishSeq != p.PublishSeq) {
					continue
				}
				a.Rollout = p.Pct
				if traffic.Candidate != nil {
					traffic.Percent, traffic.PolicySeq = p.Pct, f.Seq
					v.Traffic[p.AgentID] = traffic
				}
			}

		case FactAgentRollback:
			var p struct {
				AgentID    string `json:"agentId"`
				To         string `json:"to"`
				PublishSeq int    `json:"publishSeq"`
			}
			if err := json.Unmarshal(f.Payload, &p); err != nil {
				return nil, fmt.Errorf("重放 %s 失败：%w", f, err)
			}
			if a := v.Agents[p.AgentID]; a != nil {
				v.rollbackAgent(a, p.To, p.PublishSeq, f.Seq)
			}

		case FactAgentBaseline:
			var p struct {
				AgentID string `json:"agentId"`
				RunID   string `json:"runId"`
			}
			if err := json.Unmarshal(f.Payload, &p); err != nil {
				return nil, fmt.Errorf("重放 %s 失败：%w", f, err)
			}
			// 基线只允许一条：设新的就是换掉旧的，不做「多个基线」。
			if a := v.Agents[p.AgentID]; a != nil {
				for i := range a.Runs {
					a.Runs[i].Base = a.Runs[i].ID == p.RunID
				}
			}

		case FactAgentFlowSaved:
			var p struct {
				AgentID string       `json:"agentId"`
				Flow    *domain.Flow `json:"flow"`
			}
			if err := json.Unmarshal(f.Payload, &p); err != nil {
				return nil, fmt.Errorf("重放 %s 失败：%w", f, err)
			}
			if a := v.Agents[p.AgentID]; a != nil && p.Flow != nil {
				// 编排进定义，digest 立即变；BuiltDigest 留在上一次构建上，
				// 于是「改了没构建」这件事在闸门里是可见的。
				a.Flow = p.Flow
				a.EnsureDigest()
			}

		case FactAgentBuilt:
			var p struct {
				AgentID string `json:"agentId"`
				Ver     string `json:"ver"`
				Digest  string `json:"digest"`
			}
			if err := json.Unmarshal(f.Payload, &p); err != nil {
				return nil, fmt.Errorf("重放 %s 失败：%w", f, err)
			}
			if a := v.Agents[p.AgentID]; a != nil {
				if p.Ver != "" {
					a.Ver = p.Ver
				}
				a.BuiltDigest = p.Digest
				a.EnsureDigest()
			}

		case FactAgentTrial:
			var p struct {
				AgentID string        `json:"agentId"`
				Trial   *domain.Trial `json:"trial"`
				At      string        `json:"at"`
				By      string        `json:"by"`
				RunID   string        `json:"runId"`
			}
			if err := json.Unmarshal(f.Payload, &p); err != nil {
				return nil, fmt.Errorf("重放 %s 失败：%w", f, err)
			}
			if a := v.Agents[p.AgentID]; a != nil && p.Trial != nil {
				a.TrialRun = p.Trial
				a.TrialAt, a.TrialBy = trialStamp(p.At, p.Trial.AtExact), p.By
				a.TrialRunAt = p.Trial.AtExact
				a.TrialRuns = append([]domain.TrialRunRef{{
					RunID: p.RunID, At: trialStamp(p.At, p.Trial.AtExact), AtExact: p.Trial.AtExact,
					By: p.By, Trial: p.Trial,
				}}, a.TrialRuns...)
				if len(a.TrialRuns) > trialRunHistory {
					a.TrialRuns = a.TrialRuns[:trialRunHistory]
				}
				// 只有真载入了知识的那一轮才更新 lastLoadedTrial：被工具白名单拦掉的一轮
				// kb 拿到的 query 是空的、loaded=0，它不是「最近一次检索的结果」（#33）。
				if trialRetrieved(p.Trial) {
					a.LastLoadedTrial = p.Trial
					a.LastLoadedAt = trialStamp(p.At, p.Trial.AtExact)
				}
			}

		case FactAgentCase:
			var p struct {
				AgentID string          `json:"agentId"`
				Case    domain.EvalCase `json:"case"`
			}
			if err := json.Unmarshal(f.Payload, &p); err != nil {
				return nil, fmt.Errorf("重放 %s 失败：%w", f, err)
			}
			if a := v.Agents[p.AgentID]; a != nil {
				a.Cases = append(a.Cases, p.Case)
				// 评测集变了，digest 也变：新用例必须先被评测过才算数。
				a.EnsureDigest()
			}

		case FactKBIssue:
			var p struct {
				AgentID string `json:"agentId"`
				Idx     int    `json:"idx"`
			}
			if err := json.Unmarshal(f.Payload, &p); err != nil {
				return nil, fmt.Errorf("重放 %s 失败：%w", f, err)
			}
			if a := v.Agents[p.AgentID]; a != nil && a.KB != nil && p.Idx >= 0 && p.Idx < len(a.KB.Issues) {
				a.KB.Issues[p.Idx].Dispatched = true
			}

		case FactAgentRetired:
			// 撤下某个已发布的版本：流量归零、不再作为在跑版本。
			var p struct {
				AgentID string `json:"agentId"`
			}
			if err := json.Unmarshal(f.Payload, &p); err != nil {
				return nil, fmt.Errorf("重放 %s 失败：%w", f, err)
			}
			if a := v.Agents[p.AgentID]; a != nil {
				traffic := v.Traffic[p.AgentID]
				traffic.Candidate, traffic.Previous, traffic.Percent, traffic.PolicySeq = nil, nil, 0, f.Seq
				v.Traffic[p.AgentID] = traffic
				a.Published = false
				a.Rollout = 0
				a.RollbackTo = ""
			}

		case FactWorkerConfigUpdated:
			var cfg domain.WorkerConfig
			if err := json.Unmarshal(f.Payload, &cfg); err != nil {
				return nil, fmt.Errorf("重放 %s 失败：%w", f, err)
			}
			norm, err := domain.ValidateAndNormalizeWorkerConfig(cfg)
			if err != nil {
				// 忽略历史账本中可能残留的非法配置事实，避免单条坏记录导致整本 agents 账本不可重放。
				continue
			}
			if norm.UpdatedBy == "" {
				norm.UpdatedBy = f.Actor
			}
			if norm.UpdatedAt == "" {
				norm.UpdatedAt = f.At
			}
			v.WorkerConfigs[norm.AgentID] = norm

		case FactWorkerRunRecorded:
			var rec domain.WorkerRunRecord
			if err := json.Unmarshal(f.Payload, &rec); err != nil {
				return nil, fmt.Errorf("重放 %s 失败：%w", f, err)
			}
			rec.AgentID = strings.TrimSpace(rec.AgentID)
			if !domain.IsPlatformWorker(rec.AgentID) {
				// 忽略未知员工的历史记录，避免异常事实阻断整本 agents 账本重放。
				continue
			}
			rec.RunID = strings.TrimSpace(rec.RunID)
			if rec.RunID == "" {
				rec.RunID = fmt.Sprintf("ledger-%d", f.Seq)
			}
			dedupKey := rec.AgentID + "\x00" + rec.RunID
			if seenWorkerRuns[dedupKey] {
				continue
			}
			seenWorkerRuns[dedupKey] = true

			rec.Unit = strings.TrimSpace(rec.Unit)
			rec.UnitName = strings.TrimSpace(rec.UnitName)
			rec.StoryID = strings.TrimSpace(rec.StoryID)
			rec.Stage = strings.TrimSpace(rec.Stage)
			rec.Detail = strings.TrimSpace(rec.Detail)
			rec.Model = strings.TrimSpace(rec.Model)
			rec.StartedAt = strings.TrimSpace(rec.StartedAt)
			rec.FinishedAt = strings.TrimSpace(rec.FinishedAt)
			if rec.FinishedAt == "" {
				rec.FinishedAt = strings.TrimSpace(f.At)
			}
			rec.Source = strings.TrimSpace(rec.Source)
			if rec.Source == "" {
				rec.Source = domain.WorkerRunSourceLedger
			}
			if rec.Tokens < 0 {
				rec.Tokens = 0
			}
			if rec.DurationMs < 0 {
				rec.DurationMs = 0
			}

			st := v.WorkerPersistedStats[rec.AgentID]
			st.TotalRuns++
			if rec.Success {
				st.SuccessRuns++
			} else {
				st.FailedRuns++
			}
			st.TotalTokens += rec.Tokens
			if rec.FinishedAt != "" && (st.LastRunAt == "" || compareWorkerAt(rec.FinishedAt, st.LastRunAt) > 0) {
				st.LastRunAt = rec.FinishedAt
			}
			v.WorkerPersistedStats[rec.AgentID] = st
			v.WorkerRunIndex[rec.AgentID] = append(v.WorkerRunIndex[rec.AgentID], WorkerRunKey{
				RunID:      rec.RunID,
				Unit:       rec.Unit,
				StoryID:    rec.StoryID,
				Stage:      rec.Stage,
				FinishedAt: rec.FinishedAt,
			})
			rawWorkerHistory[rec.AgentID] = append(rawWorkerHistory[rec.AgentID], indexedWorkerRun{
				seq: f.Seq,
				rec: rec,
			})
		}
	}
	for agentID, entries := range rawWorkerHistory {
		sort.SliceStable(entries, func(i, j int) bool {
			if cmp := compareWorkerAt(entries[i].rec.FinishedAt, entries[j].rec.FinishedAt); cmp != 0 {
				return cmp > 0
			}
			return entries[i].seq > entries[j].seq
		})
		limit := len(entries)
		if limit > WorkerRunHistoryLimit {
			limit = WorkerRunHistoryLimit
		}
		list := make([]domain.WorkerRunRecord, limit)
		for i := 0; i < limit; i++ {
			list[i] = entries[i].rec
		}
		v.WorkerHistory[agentID] = list
	}
	return v, nil
}

// compareWorkerAt 比较两条平台员工记录的时间戳：优先按 RFC3339 精确时刻比较，
// 遇到非 RFC3339 的旧格式时间戳时退回字典序，保证投影重放完全确定。
func compareWorkerAt(a, b string) int {
	a = strings.TrimSpace(a)
	b = strings.TrimSpace(b)
	if a == b {
		return 0
	}
	ta, errA := time.Parse(time.RFC3339Nano, a)
	tb, errB := time.Parse(time.RFC3339Nano, b)
	if errA == nil && errB == nil {
		if ta.Before(tb) {
			return -1
		}
		if ta.After(tb) {
			return 1
		}
		return 0
	}
	return strings.Compare(a, b)
}

// trialRetrieved 判定这一轮试跑是否真的检索过并载入了知识：
// 至少一条装配有 query、且载入数 > 0。被工具白名单拦掉的一轮，kb 的输入没进来，
// query 空、loaded 0——它是证据，但不是「最近一次检索的结果」。
// LoadedSinceTrial 回答：「这一轮（按它落地时的 atExact / at）之后，有没有再真召回一轮？」
//
// 为什么需要精确时间：同一分钟内连跑两轮（4b 的试跑接着 10 的被拦一轮）时按分钟比较
// 永远相等，调用方就分不出「最近一次检索」是这一轮之前的还是之后的（#47）。
// 老账本里的事实没有 atExact：那时退回分钟粒度比较，相等就按 true 处理——
// 宁可说「之后已重召回」，也不把真召回误报成没载入。
func (v *AgentsView) LoadedSinceTrial(a *domain.Agent, atExact, at string) bool {
	if a == nil || a.LastLoadedTrial == nil {
		return false
	}
	if atExact != "" && a.TrialRunAt != "" {
		return atExact < a.TrialRunAt
	}
	return at == "" || at <= a.LastLoadedAt
}

// trialRunHistory 是 TrialRuns 保留的轮数。浏览器套件每套要来回试跑几十次，
// 全留会让 /api/agents/{id} 越拉越大；留最近 20 轮足够「找回自己那一轮」（#61）。
const trialRunHistory = 20

// trialStamp 是给人看的试跑时间戳：事实里的 at 只有分钟，同一分钟内连跑两轮时
// 「最近一次检索」与「本轮」会显示成同一时刻，分不出先后（#47）。有精确时间就带上
// 秒（「11-27 08:48:12」），老账本没有就保持原样（「11-27 08:48」）。
//
// 精确到秒而不是全部精度：用户看的是「哪一轮更新」，纳秒没有意义；同一秒内的两轮
// 仍会相等，但 e2e 的试跑每轮要跑几秒，实际不会撞上。
func trialStamp(at, exact string) string {
	if at == "" || exact == "" {
		return at
	}
	t, err := time.Parse(time.RFC3339Nano, exact)
	if err != nil {
		return at
	}
	return t.Local().Format("01-02 15:04:05")
}

func trialRetrieved(t *domain.Trial) bool {
	for _, a := range t.Assemblies {
		if retrieved(a) {
			return true
		}
	}
	return false
}

// retrieved 判断一条装配是不是「真检索了」：有 query、确实进了文档、而且不是因为没用的
// 原因被全部挡掉。只看 query 非空不够——被工具白名单拦掉的那一轮，kb 节点照样带着
// 非空 query 去查，但载入全被挡掉，它既不是「最近一次检索的结果」，也不该把
// lastLoadedTrial 钉到自己身上（#47：4b 之后的这一轮把 10 的断言弄挂）。
//
// 注意不能用 omitted.count 判：省略计数在载入之后才省，它 > 0 恰恰说明真检索过。
// 「被挡掉」的标志只有 note 以「没读到输入」开头（服务端算出来的归因，见 #32）。
// 不能用「note 非空」判：读到 query 但一片没命中时 note 是「没召回」，那是真查过了。
func retrieved(a domain.ContextAssembly) bool {
	if a.Query == "" || strings.HasPrefix(a.Note, "没读到输入") {
		return false
	}
	// 读到 query 却没命中（note「没召回」）也是真检索过：它回答的就是「该不该补文档」。
	return true
}

func validRollout(p int) bool { return p == 10 || p == 50 || p == 100 }

// verNewer 判断版本 a 是否比 b 新（major.minor.patch 逐段比）。
// 无法解析时一律返回 false：宁可不动版本，也不要把版本号写坏。
func verNewer(a, b string) bool {
	var am, an, ap, bm, bn, bp int
	if _, err := fmt.Sscanf(a, "%d.%d.%d", &am, &an, &ap); err != nil {
		return false
	}
	if _, err := fmt.Sscanf(b, "%d.%d.%d", &bm, &bn, &bp); err != nil {
		return false
	}
	if am != bm {
		return am > bm
	}
	if an != bn {
		return an > bn
	}
	return ap > bp
}
