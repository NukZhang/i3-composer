package bff

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// BRD 评审 Agent（Gitee #IL2RJ8）。
//
// 这一段只做一件事：对**当前最新 Draft 版本**产出结构化意见并落一条 brd.reviewed。
// 它不改 BRD 正文，不替人确认，也不把「没做的比对」说成做过：
//
//   - 跨系统知识库比对依赖 WorkBuddy 知识库检索（依赖 issue 跟踪），本版**没有接**。
//     brdReviewKnowledgeBaseIntegrated 是能力开关，恒为 false；评审事实里 knowledgeBase
//     因此恒为 false，页面照这个字段写「未接知识库，未做跨系统比对」。
//     绝不允许在这里写一个「调用成功」的空壳——那会让页面显示做过一次根本没做的比对。
//   - 本版真正做的两件事：文档内完备性（缺角色/缺流程/缺边界/缺验收），
//     以及与仓库内已有 AD / Backlog 的口径比对（这些文档本来就落在单元制品里，可读）。
//   - 评审结论只按版本落账。BRD 出新版后旧结论按「需重评」显示，这是读时判断，
//     不往账本写「作废」——历史不能被后来的事实改写。

const (
	brdReviewTimeout   = 3 * time.Minute
	brdReviewMaxTokens = 4096
	// 提示词预算：BRD 正文 40000 字、每份仓库文档 4000 字、仓库文档总量 24000 字。
	// 超出就截断，并在提示词与落账事实里如实标注（Truncated / 说明），不假装读完了。
	brdReviewBRDCap    = 40000
	brdReviewDocCap    = 4000
	brdReviewDocsTotal = 24000
	brdReviewUnitLimit = 10
	// 确认理由的长度上限：「有阻断项」时人要写明为什么仍然确认，不能是一句「ok」。
	brdConfirmReasonLimit = 1000
	brdReviewScopeDocs    = "document+repo"
	brdReviewScopeFull    = "document+repo+kb"
	brdReviewKBNote       = "WorkBuddy 知识库检索尚未接入，本轮只做文档内完备性检查与仓库内已有 AD/Backlog 的口径比对；未做跨系统比对。"
)

// brdReviewKnowledgeBaseIntegrated 是「跨系统知识库比对」能力的接入标志。
//
// 依赖 issue 把 WorkBuddy 知识库检索接进来之后，把它改成为 true，并让评审真的
// 带知识库结果进提示词；在那之前必须保持 false。它不是「模型能不能跑」的开关，
// 而是「这一轮有没有做跨系统比对」的开关：页面与落账事实都直接读它。
const brdReviewKnowledgeBaseIntegrated = false

// 单测可注入的完成回调钩子，生产环境为 nil；加锁保护以消除 -race 下测试读写竞态。
var (
	onBRDReviewDoneMu sync.RWMutex
	onBRDReviewDone   func(proj, version string, err error)
)

func setBRDReviewDoneHook(fn func(proj, version string, err error)) func(proj, version string, err error) {
	onBRDReviewDoneMu.Lock()
	prev := onBRDReviewDone
	onBRDReviewDone = fn
	onBRDReviewDoneMu.Unlock()
	return prev
}

func getBRDReviewDoneHook() func(proj, version string, err error) {
	onBRDReviewDoneMu.RLock()
	hook := onBRDReviewDone
	onBRDReviewDoneMu.RUnlock()
	return hook
}

const brdReviewInstruction = `你是 i3 交付工作台的「BRD 评审助手（BA/架构助理）」。
请只依据下面提供的材料评审这份 BRD，输出严格的 JSON 对象（不要输出 JSON 以外的任何文字）。

可用材料与边界（必须遵守）：
1. 【BRD 正文】是本次评审对象；
2. 【仓库内已有文档】只包含已登记交付单元里的 AD 架构设计 / Backlog 拆分片段；
3. 本轮**没有接入任何外部知识库**。不得声称核对过现有业务系统、其他系统的接口或组织级口径；凡是材料里没有的事实，不许编造。说不清就写进依据里说明「材料未覆盖」，并给出去哪儿核实的建议。

评审条目只允许三类 category：
- "completeness"：完备性缺项（缺角色/缺流程/缺边界/缺验收口径等）；
- "conflict"：与现有系统的事实冲突（仅限仓库内已有 AD/Backlog 与 BRD 明确矛盾时）；
- "terminology"：术语与口径不一致（同一概念两种叫法、指标口径前后不一）。

每条必须有：
- "locator"：BRD 里的章节标题或原文片段（≤80字），必须能在正文里找到；
- "basis"：判断依据（引原文或引仓库文档，≤120字）；没有依据的条目不写；
- "advice"：具体修改建议（≤120字）。

整体结论 verdict 三档，必须与条目一致：
- "pass"：通过（没有需要改的地方；items 可为空数组）；
- "suggest"：有建议（有可改进项但都不影响后续流程）；
- "block"：有阻断项（存在会导致后续 PRD/Backlog 做不下去的缺项或事实冲突）。

返回格式必须是纯 JSON 对象：
{"verdict":"pass|suggest|block","items":[{"category":"completeness|conflict|terminology","locator":"…","basis":"…","advice":"…"}]}`

// brdReviewRun 是某个项目 BRD 评审的后台进度。键是项目号：同一项目同一时间只跑一次。
type brdReviewRun struct {
	Running bool   `json:"running"`
	V       string `json:"v"`
	Stage   string `json:"stage,omitempty"`
	Error   string `json:"error,omitempty"`
	At      string `json:"at,omitempty"`
}

func (s *Server) getBRDReviewRun(proj string) *brdReviewRun {
	s.brdReviewMu.Lock()
	defer s.brdReviewMu.Unlock()
	st := s.brdReviewRuns[proj]
	if st == nil {
		return nil
	}
	cp := *st
	return &cp
}

func (s *Server) updateBRDReviewRun(proj string, fn func(*brdReviewRun)) {
	s.brdReviewMu.Lock()
	if st := s.brdReviewRuns[proj]; st != nil {
		fn(st)
		st.At = nowStamp()
	}
	s.brdReviewMu.Unlock()
}

// tryBeginBRDReview 抢占这个项目的评审窗口。已在跑就返回 false，调用方回 202 说明现状。
func (s *Server) tryBeginBRDReview(proj, version string) (brdReviewRun, bool) {
	s.brdReviewMu.Lock()
	defer s.brdReviewMu.Unlock()
	if s.brdReviewRuns == nil {
		s.brdReviewRuns = map[string]*brdReviewRun{}
	}
	if cur := s.brdReviewRuns[proj]; cur != nil && cur.Running {
		return *cur, false
	}
	st := &brdReviewRun{Running: true, V: version, Stage: "已受理，正在准备评审材料…", At: nowStamp()}
	s.brdReviewRuns[proj] = st
	return *st, true
}

// brdReviewPayload 是落账形状。Proj 与版本号放在顶层，方便按项目重放；
// 其余字段沿用 store.BRDReview，避免两处各定义一套口径。
type brdReviewPayload struct {
	Proj string `json:"proj"`
	store.BRDReview
}

// brdReviewStatus 是 GET /brd/versions/{version}/review 的回执。
//
// ReviewStale 是「这一版的评审已经不适用于当前最新版」的读时结论：
// 只看 review.v 与当前 BRD 最新版本号是否相等，账本一条不改。
type brdReviewStatus struct {
	Proj          string           `json:"proj"`
	V             string           `json:"v"`
	Current       string           `json:"current"`
	Review        *store.BRDReview `json:"review"`
	Stale         bool             `json:"stale"`
	LastReview    *store.BRDReview `json:"lastReview"`
	KnowledgeBase bool             `json:"knowledgeBase"`
	KnowledgeNote string           `json:"knowledgeNote"`
	Scope         string           `json:"scope"`
	Status        *brdReviewRun    `json:"status,omitempty"`
}

func (s *Server) brdReviewStatus(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	project, version := r.PathValue("id"), r.PathValue("version")
	if project != store.DefaultProject {
		if err := s.requireBRDProject(r.Context(), project); err != nil {
			return err
		}
	}
	brd, err := s.loadBRD(r.Context(), project)
	if err != nil {
		return err
	}
	if brd.Version(version) == nil {
		return fmt.Errorf("%w：BRD 版本 %s 不存在", errNotFound, version)
	}
	resp := brdReviewStatus{
		Proj: project, V: version, Current: brd.V, Status: s.getBRDReviewRun(project),
		KnowledgeBase: brdReviewKnowledgeBaseIntegrated,
		KnowledgeNote: brdReviewKBNote,
		Scope:         brdReviewScope(),
	}
	if review := brd.ReviewOf(version); review != nil {
		resp.Review = review
		// 读时判定：评审的版本不是当前最新版本，就是「需重评」。
		resp.Stale = review.V != brd.V
	}
	resp.LastReview = brd.LatestReview()
	writeJSON(w, http.StatusOK, resp)
	return nil
}

func brdReviewScope() string {
	if brdReviewKnowledgeBaseIntegrated {
		return brdReviewScopeFull
	}
	return brdReviewScopeDocs
}

// startBRDReview 对某个 Draft 版本发起一次评审（Gitee #IL2RJ8）。
//
// 只接受当前最新版本：评审的对象是「现在要拿去确认的那一版」，
// 对历史版本重跑只会得到一份没人会用的意见，还可能被误当成当前结论。
func (s *Server) startBRDReview(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.requireSigned(); err != nil {
		return err
	}
	project, version := r.PathValue("id"), r.PathValue("version")
	if queryProject := r.URL.Query().Get("proj"); queryProject != "" && queryProject != project {
		return fmt.Errorf("%w：BRD 评审的项目必须与路径一致", errBadRequest)
	}
	if project != store.DefaultProject {
		if err := s.requireBRDProject(r.Context(), project); err != nil {
			return err
		}
	}
	if _, err := s.ensureWorkerEnabled(r.Context(), "x-ba", "BRD 评审"); err != nil {
		return err
	}
	if s.WorkerModel == nil {
		// 模型网关没配就不受理：回 400 说清缺什么，不要静默排队再失败。
		return fmt.Errorf("%w：未配置 AI 模型网关，无法执行 BRD 评审", errBadRequest)
	}
	brd, err := s.loadBRD(r.Context(), project)
	if err != nil {
		return err
	}
	draft := brd.Version(version)
	if draft == nil {
		return fmt.Errorf("%w：BRD 版本 %s 不存在", errNotFound, version)
	}
	if brd.V != version {
		return fmt.Errorf("%w：只能评审当前最新版本 %s，%s 已不是最新版本，请刷新后重试", errBadRequest, brd.V, version)
	}
	if !validBacklogMarkdown(draft.Text) {
		return fmt.Errorf("%w：当前版本没有可评审的正文，请先保存有效内容", errBadRequest)
	}

	st, started := s.tryBeginBRDReview(project, version)
	if !started {
		writeJSON(w, http.StatusAccepted, map[string]any{
			"proj": project, "v": version, "started": false, "status": st,
		})
		return nil
	}
	s.publish(unitsLog, "brd.review.started", map[string]any{"proj": project, "v": version})
	go s.runBRDReviewAsync(project, version, draft.Text, c.Role.String())
	writeJSON(w, http.StatusAccepted, map[string]any{
		"proj": project, "v": version, "started": true, "status": st,
		"knowledgeBase": brdReviewKnowledgeBaseIntegrated, "scope": brdReviewScope(),
	})
	return nil
}

// runBRDReviewAsync 在后台调用一次模型，成功才落 brd.reviewed。
//
// 失败不落事实：一条「评审失败」的事实会被后来的人当成一次评审读过，
// 页面上的失败原因来自进程内进度 + 真实错误原文，而不是账本里的假结论。
func (s *Server) runBRDReviewAsync(proj, version, text, actor string) {
	ctx, cancel := context.WithTimeout(context.Background(), brdReviewTimeout)
	defer cancel()

	finish := func(err error) {
		if err != nil {
			s.updateBRDReviewRun(proj, func(st *brdReviewRun) {
				st.Running = false
				st.Error = truncateRunes(err.Error(), 200)
				st.Stage = "BRD 评审未完成：" + truncateRunes(err.Error(), 120)
			})
			s.publish(unitsLog, "brd.review.failed", map[string]any{"proj": proj, "v": version, "error": err.Error()})
		}
		if hook := getBRDReviewDoneHook(); hook != nil {
			hook(proj, version, err)
		}
	}

	detail := fmt.Sprintf("BRD 评审 · %s · %s", proj, version)
	rt, release, err := s.prepareWorkerRun(ctx, "x-ba", "", "", "BRD 评审", detail)
	if err != nil {
		finish(err)
		return
	}
	// 成功标志与 token 数只在真正落账后才为真：release 在函数返回时统一收尾，
	// 不能把「开跑了」当成「跑成了」写进平台员工统计。
	ok, tokens := false, 0
	defer func() { release(ok, tokens) }()

	callModel := rt.Model
	if callModel == nil {
		callModel = s.WorkerModel
	}
	if callModel == nil {
		err = fmt.Errorf("未配置 AI 模型网关，无法执行 BRD 评审")
		finish(err)
		return
	}

	s.updateBRDReviewRun(proj, func(st *brdReviewRun) { st.Stage = "正在读取仓库内已有的 AD / Backlog…" })
	repoDocs, repoNote := s.brdReviewRepoDocs(ctx, proj)

	body, truncated := buildBRDReviewPrompt(text, repoDocs, repoNote)
	s.updateBRDReviewRun(proj, func(st *brdReviewRun) { st.Stage = "模型正在评审 BRD…" })
	sysPrompt := appendWorkerPromptExtra(brdReviewInstruction, rt.SystemPromptExtra)
	comp, err := callModel.CompleteWithMaxTokens(ctx, sysPrompt, body, brdReviewMaxTokens)
	if err != nil {
		finish(fmt.Errorf("BRD 评审模型调用失败：%w", err))
		return
	}
	review, err := parseBRDReviewJSON(comp.Text, comp.Model)
	if err != nil {
		finish(fmt.Errorf("BRD 评审输出无法解析：%w", err))
		return
	}

	// 模型跑完再核对一次：评审期间若 BRD 出了新版本，这条结论已不对应当前版本，
	// 落账只会让页面显示一条「需重评」的旧意见，还可能被人当成对新版的评审。
	// 所以宁可丢这次结果并回真实原因，让人对新版重跑。
	fresh, err := s.loadBRD(ctx, proj)
	if err != nil {
		finish(err)
		return
	}
	if fresh.V != version {
		finish(fmt.Errorf("评审期间 BRD 已产生新版本 %s，本次结论未落账，请对新版本重新评审", fresh.V))
		return
	}

	// 空条目也落成 []：页面按长度分组展示，字段缺失会被当成「读不到结果」。
	if review.Items == nil {
		review.Items = []store.BRDReviewItem{}
	}
	review.V = version
	review.Model = comp.Model
	review.By = actor
	review.At = nowStamp()
	review.Scope = brdReviewScope()
	review.KnowledgeBase = brdReviewKnowledgeBaseIntegrated
	review.KnowledgeNote = brdReviewKBNote
	review.Truncated = truncated
	review.RepoDocs = repoDocLabels(repoDocs)
	review.Tokens = comp.Tokens
	if s.isProjectDeleting(ctx, proj) {
		finish(fmt.Errorf("%w：项目正在彻底删除清理中，取消 BRD 评审落账", errDeletingConflict))
		return
	}
	if _, err := s.sharedLog().Append(ctx, unitsLog, store.FactBRDReviewed, actor,
		brdReviewPayload{Proj: proj, BRDReview: *review}); err != nil {
		finish(fmt.Errorf("BRD 评审结论落账失败：%w", err))
		return
	}
	s.updateBRDReviewRun(proj, func(st *brdReviewRun) {
		st.Running = false
		st.Error = ""
		st.Stage = fmt.Sprintf("评审完成：%s（%d 条意见）", brdVerdictText(review.Verdict), len(review.Items))
	})
	ok, tokens = true, comp.Tokens
	s.publish(unitsLog, "brd.reviewed", map[string]any{"proj": proj, "v": version, "verdict": review.Verdict})
	finish(nil)
}

// brdReviewRepoDoc 是拼进提示词的一份仓库内文档。
type brdReviewRepoDoc struct {
	Label string
	MD    string
}

func repoDocLabels(docs []brdReviewRepoDoc) []string {
	out := make([]string, 0, len(docs))
	for _, d := range docs {
		out = append(out, d.Label)
	}
	return out
}

// brdReviewRepoDocs 取项目下已登记单元的最新 AD / Backlog 正文，用作口径比对材料。
//
// 只读本实例账本里有制品的那几版：没有文档就如实返回空，并在提示词里说明
// 「本轮没有可比对材料」——不拿 BRD 自己的内容冒充「现有系统」。
func (s *Server) brdReviewRepoDocs(ctx context.Context, proj string) ([]brdReviewRepoDoc, string) {
	units, err := s.loadUnits(ctx)
	if err != nil {
		// 读不到登记不影响文档内检查；说明清楚「仓库部分没读到」即可。
		return nil, "仓库内文档读取失败，本轮只做文档内检查：" + truncateRunes(err.Error(), 100)
	}
	var out []brdReviewRepoDoc
	seen := map[string]bool{}
	for _, u := range units.Units {
		if u.Proj != proj || seen[u.ID] {
			continue
		}
		seen[u.ID] = true
		if len(out) >= brdReviewUnitLimit*2 {
			break
		}
		facts, err := s.Log.Load(ctx, u.ID)
		if err != nil {
			return out, "仓库内文档读取失败，本轮只做文档内检查：" + truncateRunes(err.Error(), 100)
		}
		v, err := store.Project(u.ID, facts)
		if err != nil {
			continue
		}
		for _, art := range []struct {
			t    domain.Artifact
			name string
		}{{domain.AD, "AD 架构设计"}, {domain.Backlog, "Backlog 拆分"}} {
			vs := v.Versions[art.t]
			if len(vs) == 0 || strings.TrimSpace(vs[len(vs)-1].MD) == "" {
				continue
			}
			last := vs[len(vs)-1]
			out = append(out, brdReviewRepoDoc{
				Label: fmt.Sprintf("%s · %s %s", u.ID, art.name, last.V),
				MD:    last.MD,
			})
		}
	}
	if len(out) == 0 {
		return nil, "项目下已登记单元里没有可读的 AD / Backlog 版本，本轮只做文档内检查"
	}
	return out, ""
}

// buildBRDReviewPrompt 拼提示词，并在超预算时如实标注截断。
func buildBRDReviewPrompt(text string, docs []brdReviewRepoDoc, repoNote string) (string, bool) {
	var b strings.Builder
	b.WriteString("【BRD 正文】\n")
	body, cut := truncateForPrompt(text, brdReviewBRDCap)
	b.WriteString(body)
	truncated := cut
	if cut {
		b.WriteString("\n（正文超出评审预算，后面部分未纳入本轮评审）\n")
	}
	b.WriteString("\n【仓库内已有文档】\n")
	if len(docs) == 0 {
		b.WriteString("（无）")
		if repoNote != "" {
			b.WriteString("\n" + repoNote)
		}
		b.WriteString("\n")
	} else {
		budget := brdReviewDocsTotal
		for _, d := range docs {
			if budget <= 0 {
				truncated = true
				b.WriteString("\n（仓库文档总量超出评审预算，后面的文档未纳入）\n")
				break
			}
			limit := min(brdReviewDocCap, budget)
			md, docCut := truncateForPrompt(d.MD, limit)
			if docCut {
				truncated = true
			}
			b.WriteString("\n### " + d.Label + "\n" + md + "\n")
			budget -= min(len([]rune(d.MD)), limit)
		}
	}
	b.WriteString("\n【比对能力说明】\n本轮未接知识库，未做跨系统比对；仓库内文档只来自上面列出的版本。\n")
	b.WriteString("\n请只输出 JSON 对象。")
	return b.String(), truncated
}

// truncateForPrompt 按 rune 截断；返回是否真的截掉了内容。
func truncateForPrompt(s string, limit int) (string, bool) {
	if limit <= 0 {
		return "", s != ""
	}
	rs := []rune(s)
	if len(rs) <= limit {
		return s, false
	}
	return string(rs[:limit]), true
}

// parseBRDReviewJSON 解析模型输出，落到严格三档。
//
// 口径与验证页 AI 预审一致：看不懂的输出不猜，直接报错让调用方回真实原因；
// 单条条目缺位置/缺建议就丢弃——没有条款位置的结论没法被人复核，留着只会制造噪音。
// 「有阻断项」必须至少有一条具体条目支撑；模型说 block 却一条都没给时，
// 降级为「有建议」并补一条说明条目，而不是凭一句空结论卡住确认。
func parseBRDReviewJSON(raw, model string) (*store.BRDReview, error) {
	cleaned := strings.TrimSpace(raw)
	cleaned = reworkFenceStart.ReplaceAllString(cleaned, "")
	cleaned = reworkFenceEnd.ReplaceAllString(cleaned, "")
	start := strings.IndexByte(cleaned, '{')
	end := strings.LastIndexByte(cleaned, '}')
	if start < 0 || end <= start {
		return nil, fmt.Errorf("模型未返回 JSON 对象")
	}
	var parsed struct {
		Verdict string `json:"verdict"`
		Items   []struct {
			Category string `json:"category"`
			Locator  string `json:"locator"`
			Basis    string `json:"basis"`
			Advice   string `json:"advice"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(cleaned[start:end+1]), &parsed); err != nil {
		return nil, fmt.Errorf("解析 BRD 评审 JSON 失败：%w", err)
	}
	review := &store.BRDReview{Verdict: normalizeBRDVerdict(parsed.Verdict), Model: model}
	for _, it := range parsed.Items {
		category := normalizeBRDReviewCategory(it.Category)
		locator := truncateRunes(strings.TrimSpace(it.Locator), 80)
		basis := truncateRunes(strings.TrimSpace(it.Basis), 120)
		advice := truncateRunes(strings.TrimSpace(it.Advice), 120)
		if category == "" || locator == "" || advice == "" {
			continue
		}
		review.Items = append(review.Items, store.BRDReviewItem{
			Category: category, Locator: locator, Basis: basis, Advice: advice,
		})
	}
	if review.Verdict == store.BRDVerdictBlock && !hasBRDBlockingItem(review.Items) {
		// 阻断项必须有具体条目支撑。模型只给了一句 block 时保留意见、去掉阻断：
		// 确认流程不能被一条没有依据的结论卡住，同时把这次不一致写进条目让人看见。
		review.Verdict = store.BRDVerdictSuggest
		review.Items = append(review.Items, store.BRDReviewItem{
			Category: store.BRDReviewCatCompleteness,
			Locator:  "（模型结论）",
			Basis:    "模型判定为有阻断项，但没有给出可复核的条款位置与依据",
			Advice:   "请人工复核这一版是否真的存在阻断项",
		})
	}
	return review, nil
}

func hasBRDBlockingItem(items []store.BRDReviewItem) bool {
	for _, it := range items {
		if it.Category == store.BRDReviewCatCompleteness || it.Category == store.BRDReviewCatConflict {
			return true
		}
	}
	return false
}

// normalizeBRDVerdict 把模型输出归一化到严格三档。看不懂的按「有建议」处理：
// 宁可按「还得看一眼」走，不把未知结论说成通过。
func normalizeBRDVerdict(raw string) string {
	text := strings.TrimSpace(raw)
	switch strings.ToLower(text) {
	case store.BRDVerdictPass, "approved", "approve":
		return store.BRDVerdictPass
	case store.BRDVerdictBlock, "blocked", "reject":
		return store.BRDVerdictBlock
	}
	// 中文不能先小写再比：ToLower 会改写汉字，永远匹配不上。
	switch text {
	case "通过", "无问题", "明确通过":
		return store.BRDVerdictPass
	case "阻断", "有阻断项", "阻断项":
		return store.BRDVerdictBlock
	default:
		return store.BRDVerdictSuggest
	}
}

// normalizeBRDReviewCategory 只认三类；认不出来的类别丢弃（无法分组就无法复核）。
func normalizeBRDReviewCategory(raw string) string {
	text := strings.TrimSpace(raw)
	switch strings.ToLower(text) {
	case store.BRDReviewCatCompleteness, store.BRDReviewCatConflict, store.BRDReviewCatTerminology:
		return strings.ToLower(text)
	}
	switch text {
	case "缺项", "完备性", "完整", "完整性":
		return store.BRDReviewCatCompleteness
	case "冲突", "事实冲突":
		return store.BRDReviewCatConflict
	case "术语", "口径", "术语口径":
		return store.BRDReviewCatTerminology
	default:
		return ""
	}
}

func brdVerdictText(verdict string) string {
	switch verdict {
	case store.BRDVerdictPass:
		return "通过"
	case store.BRDVerdictBlock:
		return "有阻断项"
	default:
		return "有建议"
	}
}

// normalizeBRDConfirmReason 校验确认理由。nil / 空串都表示「这次没有带理由」，
// 是否允许空由评审结论决定，这里只管格式：1 至 1000 字、UTF-8、不含控制字符。
func normalizeBRDConfirmReason(raw string) (string, error) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return "", nil
	}
	if !utf8.ValidString(text) || utf8.RuneCountInString(text) > brdConfirmReasonLimit ||
		strings.ContainsFunc(text, func(r rune) bool {
			return r < 0x20 && r != '\t' && r != '\n' && r != '\r'
		}) {
		return "", fmt.Errorf("%w：确认理由需为 1 至 1000 字的文本", errBadRequest)
	}
	return text, nil
}
