package bff

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

const (
	verifyAIBatchSize    = 10
	verifyAIConcurrency  = 3
	verifyAITimeout      = 4 * time.Minute
	verifyAIMaxTokens    = 4096
	verifyAIEvidenceCaps = 24000
)

// 单测可注入的完成回调钩子，生产环境为 nil。
var onCheckAIReviewDone func(pbc, commit string, done, total int, err error)

type checkAIReviewStatus struct {
	Running bool   `json:"running"`
	Commit  string `json:"commit,omitempty"`
	Scope   string `json:"scope,omitempty"`
	Done    int    `json:"done"`
	Total   int    `json:"total"`
	Stage   string `json:"stage,omitempty"`
	Error   string `json:"error,omitempty"`
	At      string `json:"at,omitempty"`
}

const verifyCheckAIInstruction = `你是 i3 交付工作台的「AI 验收协助审核员（QA/BA 助手）」。
请严格依据提供的【当前提交源码摘录】【真实单测执行证据】【前端原型还原摘要】，逐条核对本次待预审的 AT 验收清单，输出严格的 JSON 数组（不要输出 JSON 以外的任何文字或说明）。

每条必须严格遵守以下三条客观判定铁律：
1. "pass"（建议通过）：仅当提供的源码文件、路由/接口、SQL 表结构、原型交互或已通过的真实单测明确覆盖了该条 AT 的核心 Given/When/Then 要求时才可判 pass，且必须在 evidence 字段写明具体命中的文件名、接口路径、表名或单测方法名。
2. "fail"（建议不通过）：当源码明确缺少该条 AT 要求的接口、校验规则、持久化表或业务能力，或实现与 AT 要求明显冲突时判 fail；必须填写 concise 的 bugTitle（≤60字）和 bugSteps（说明缺失点与预期差距），方便人工一键提 Bug 进 Backlog。
3. "unknown"（判不了）：当仅凭当前代码摘录与离线测试证据无法确认（例如涉及纯视觉体验、外部真实 OIDC/DM8 物理环境、或未在摘录中看到足够证据）时，必须判 unknown，严禁在缺证据时瞎猜 pass。

返回格式必须是纯 JSON 数组，每个元素字段严格如下：
[
  {
    "id": "AT-XXX-01",
    "verdict": "pass | fail | unknown",
    "reason": "一句话说明判定依据（≤80字）",
    "evidence": "命中的具体文件/接口/单测名或缺失项（≤100字）",
    "bugTitle": "仅 fail 时填写，否则空字符串",
    "bugSteps": "仅 fail 时填写，否则空字符串"
  }
]`

var checkGroupPrefixRe = regexp.MustCompile(`^((?:AT|AC)-[A-Za-z]+)-`)

func checkGroupPrefix(id string) string {
	if m := checkGroupPrefixRe.FindStringSubmatch(strings.TrimSpace(id)); len(m) >= 2 {
		return m[1]
	}
	return "其他"
}

type checkReviewBatch struct {
	group  string
	checks []domain.Check
}

func groupChecksForAIReview(checks []domain.Check, maxBatch int) []checkReviewBatch {
	if maxBatch <= 0 {
		maxBatch = verifyAIBatchSize
	}
	var order []string
	byGroup := map[string][]domain.Check{}
	for _, c := range checks {
		g := checkGroupPrefix(c.ID)
		if _, ok := byGroup[g]; !ok {
			order = append(order, g)
		}
		byGroup[g] = append(byGroup[g], c)
	}
	var out []checkReviewBatch
	for _, g := range order {
		list := byGroup[g]
		for i := 0; i < len(list); i += maxBatch {
			end := i + maxBatch
			if end > len(list) {
				end = len(list)
			}
			out = append(out, checkReviewBatch{group: g, checks: list[i:end]})
		}
	}
	return out
}

func (s *Server) getCheckAIReviewStatus(pbc string) *checkAIReviewStatus {
	s.checkReviewMu.Lock()
	defer s.checkReviewMu.Unlock()
	st := s.checkReviewStatus[pbc]
	if st == nil {
		return nil
	}
	cp := *st
	return &cp
}

func (s *Server) tryBeginCheckAIReview(pbc, commit, scope string, total int) (checkAIReviewStatus, bool) {
	s.checkReviewMu.Lock()
	defer s.checkReviewMu.Unlock()
	if s.checkReviewStatus == nil {
		s.checkReviewStatus = map[string]*checkAIReviewStatus{}
	}
	if cur := s.checkReviewStatus[pbc]; cur != nil && cur.Running {
		return *cur, false
	}
	st := &checkAIReviewStatus{
		Running: true,
		Commit:  commit,
		Scope:   scope,
		Done:    0,
		Total:   total,
		Stage:   fmt.Sprintf("正在准备代码与测试证据，共 %d 条待预审…", total),
		At:      time.Now().Format("01-02 15:04"),
	}
	s.checkReviewStatus[pbc] = st
	return *st, true
}

func (s *Server) updateCheckAIReviewStatus(pbc string, fn func(*checkAIReviewStatus)) {
	s.checkReviewMu.Lock()
	if st := s.checkReviewStatus[pbc]; st != nil {
		fn(st)
		st.At = time.Now().Format("01-02 15:04")
	}
	s.checkReviewMu.Unlock()
}

// checkAIReview 启动验证页 AT 清单的 AI 协助预审（#IL1ZDQ）。
// 异步按模块分批并发执行，每批完成后立即追加 FactCheckAIReviewed 事实并通过 SSE 推送进度。
func (s *Server) checkAIReview(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActAcceptAT); err != nil {
		return err
	}
	if s.WorkerModel == nil {
		return fmt.Errorf("%w：未配置 AI 模型网关，无法执行 AI 协助预审", errBadRequest)
	}
	var in struct {
		Commit   string `json:"commit"`
		Group    string `json:"group"`
		OnlyTodo *bool  `json:"onlyTodo"`
	}
	if r.Body != nil {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&in); err != nil && !strings.Contains(err.Error(), "EOF") {
			return fmt.Errorf("%w：%v", errBadRequest, err)
		}
	}
	onlyTodo := true
	if in.OnlyTodo != nil {
		onlyTodo = *in.OnlyTodo
	}
	group := strings.TrimSpace(in.Group)
	if group == "" {
		group = "all"
	}

	units, err := s.loadUnits(r.Context())
	if err != nil {
		return err
	}
	if _, removed := units.Removed[c.PBC]; removed {
		return fmt.Errorf("%w：单元 %s 已作废", errNotFound, c.PBC)
	}
	facts, err := s.Log.Load(r.Context(), c.PBC)
	if err != nil {
		return err
	}
	v, err := store.Project(c.PBC, facts)
	if err != nil {
		return err
	}
	commit := ""
	kind := domain.ParseKind(v.Kind)
	for _, u := range units.Units {
		if u.ID == c.PBC {
			kind = domain.ParseKind(u.Kind)
			break
		}
	}
	if len(v.Commits) > 0 && kind != domain.KindAgent {
		commit = v.Commits[0].No
		if in.Commit != "" && in.Commit != commit {
			return fmt.Errorf("%w：验收清单不属于当前提交 %s，请刷新后重试", errBadRequest, commit)
		}
		if v.CheckCommit != commit {
			return fmt.Errorf("%w：当前提交 %s 尚未生成验收清单", errBadRequest, commit)
		}
	}
	if len(v.Checks) == 0 {
		return fmt.Errorf("%w：当前没有可预审的验收清单", errBadRequest)
	}

	pickChecks := func(filterTodo bool) []domain.Check {
		var out []domain.Check
		for _, ck := range v.Checks {
			if group != "all" && checkGroupPrefix(ck.ID) != group {
				continue
			}
			if filterTodo && ck.ST == domain.CheckPass {
				continue
			}
			out = append(out, ck)
		}
		return out
	}
	targets := pickChecks(onlyTodo)
	if len(targets) == 0 && onlyTodo {
		// 若所选范围内全部已通过，允许重审该范围全部条目供复核。
		targets = pickChecks(false)
	}
	if len(targets) == 0 {
		return fmt.Errorf("%w：所选范围内没有可预审的验收条目", errBadRequest)
	}

	scope := "all"
	if group != "all" {
		scope = "module:" + group
	}
	st, started := s.tryBeginCheckAIReview(c.PBC, commit, scope, len(targets))
	if !started {
		writeJSON(w, http.StatusAccepted, map[string]any{
			"pbc": c.PBC, "commit": commit, "started": false, "status": st,
		})
		return nil
	}

	evidencePack := buildVerifyAIEvidencePack(v, commit, targets...)
	actor := c.Role.String()
	s.publish(c.PBC, "check.ai.reviewed", map[string]any{"commit": commit, "running": true, "done": 0, "total": len(targets)})

	go s.runCheckAIReviewAsync(c.PBC, commit, scope, actor, evidencePack, targets)

	writeJSON(w, http.StatusAccepted, map[string]any{
		"pbc": c.PBC, "commit": commit, "started": true, "status": st,
	})
	return nil
}

func (s *Server) runCheckAIReviewAsync(pbc, commit, scope, actor, evidencePack string, targets []domain.Check) {
	ctx, cancel := context.WithTimeout(context.Background(), verifyAITimeout)
	defer cancel()

	batches := groupChecksForAIReview(targets, verifyAIBatchSize)
	total := len(targets)

	var (
		doneCount int
		firstErr  error
		mu        sync.Mutex
		appendMu  sync.Mutex
		wg        sync.WaitGroup
	)
	sem := make(chan struct{}, verifyAIConcurrency)

	for _, batch := range batches {
		batch := batch
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			s.updateCheckAIReviewStatus(pbc, func(st *checkAIReviewStatus) {
				st.Stage = fmt.Sprintf("AI 正在核验 %s 模块（已完成 %d/%d）…", batch.group, st.Done, st.Total)
			})
			prompt := buildVerifyAIBatchPrompt(evidencePack, batch.group, batch.checks)
			comp, err := s.WorkerModel.CompleteWithMaxTokens(ctx, verifyCheckAIInstruction, prompt, verifyAIMaxTokens)
			var reviews []domain.CheckAIReview
			modelName := ""
			if err != nil {
				mu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				mu.Unlock()
				// 模型调用失败时对该批显式落「判不了」，绝不伪造通过或让进度卡死。
				now := time.Now().Format("01-02 15:04")
				for _, ck := range batch.checks {
					reviews = append(reviews, domain.CheckAIReview{
						ID:       ck.ID,
						Verdict:  domain.CheckAIVerdictUnknown,
						Reason:   "AI 预审调用失败，判不了，请人工核对或重试",
						Evidence: truncateRunes(err.Error(), 120),
						At:       now,
					})
				}
			} else {
				modelName = comp.Model
				parsed, perr := parseCheckAIReviewsJSON(comp.Text, batch.checks, comp.Model)
				if perr != nil {
					mu.Lock()
					if firstErr == nil {
						firstErr = perr
					}
					mu.Unlock()
				}
				reviews = parsed
			}

			appendMu.Lock()
			_, appErr := s.Log.Append(ctx, pbc, store.FactCheckAIReviewed, actor, store.CheckAIReviewBatch{
				Commit:  commit,
				Model:   modelName,
				At:      time.Now().Format("01-02 15:04"),
				By:      actor,
				Scope:   scope,
				Reviews: reviews,
			})
			appendMu.Unlock()
			if appErr != nil {
				mu.Lock()
				if firstErr == nil {
					firstErr = appErr
				}
				mu.Unlock()
			}

			mu.Lock()
			doneCount += len(batch.checks)
			curDone := doneCount
			mu.Unlock()

			s.updateCheckAIReviewStatus(pbc, func(st *checkAIReviewStatus) {
				st.Done = curDone
				st.Stage = fmt.Sprintf("已完成 %s 模块预审（%d/%d）…", batch.group, curDone, total)
			})
			s.publish(pbc, "check.ai.reviewed", map[string]any{
				"commit": commit, "running": true, "done": curDone, "total": total, "group": batch.group,
			})
		}()
	}

	wg.Wait()

	s.updateCheckAIReviewStatus(pbc, func(st *checkAIReviewStatus) {
		st.Running = false
		st.Done = doneCount
		if firstErr != nil {
			st.Error = truncateRunes(firstErr.Error(), 180)
			st.Stage = fmt.Sprintf("AI 预审结束（%d/%d，部分批次存在异常已标「判不了」）", doneCount, total)
		} else {
			st.Error = ""
			st.Stage = fmt.Sprintf("AI 协助预审完成（%d/%d）", doneCount, total)
		}
	})
	s.publish(pbc, "check.ai.reviewed", map[string]any{
		"commit": commit, "running": false, "done": doneCount, "total": total,
	})
	if hook := onCheckAIReviewDone; hook != nil {
		hook(pbc, commit, doneCount, total, firstErr)
	}
}

func collectVerifyCheckKeywords(checks []domain.Check) []string {
	if len(checks) == 0 {
		return nil
	}
	var acceptLines []string
	for _, ck := range checks {
		acceptLines = append(acceptLines, ck.ID+" "+ck.N+" "+ck.G+" "+ck.W+" "+ck.T)
	}
	return collectCodeContextKeywords(&store.Item{Accept: acceptLines})
}

func buildVerifyAIEvidencePack(v *store.View, commit string, checks ...domain.Check) string {
	var b strings.Builder
	fmt.Fprintf(&b, "【单元信息】ID=%s 名称=%s 类型=%s\n", v.PBC, v.Name, v.Kind)
	var codeVer string
	if len(v.Commits) > 0 {
		h := v.Commits[0]
		codeVer = h.Tree[domain.Code]
		fmt.Fprintf(&b, "【当前 HEAD 提交】commit=%s 锁定代码版本=CODE %s 构建摘要=%s\n", h.No, codeVer, h.Digest)
	}
	if v.Test != nil {
		fmt.Fprintf(&b, "【真实自动测试证据】commit=%s 通过=%d/%d 沙箱=%s 范围=%s\n",
			v.Test.Commit, v.Test.Pass, v.Test.Total, v.Test.Sandbox, v.Test.Scope)
		if len(v.Test.Passed) > 0 {
			fmt.Fprintf(&b, "已通过单测方法：%s\n", truncateRunes(strings.Join(v.Test.Passed, "、"), 900))
		}
		if len(v.Test.Failures) > 0 {
			fmt.Fprintf(&b, "失败单测方法：%s\n", truncateRunes(strings.Join(v.Test.Failures, "、"), 400))
		}
	} else {
		b.WriteString("【真实自动测试证据】暂无\n")
	}

	var files map[string]string
	if codeVer != "" {
		if ver, ok := domain.Find(v.Versions, domain.Code, codeVer); ok && len(ver.Files) > 0 {
			files = ver.Files
		}
	}
	if len(files) == 0 {
		if vs := v.Versions[domain.Code]; len(vs) > 0 {
			files = vs[len(vs)-1].Files
		}
	}
	if len(files) == 0 {
		b.WriteString("\n【当前代码树】无源码文件\n")
		return b.String()
	}

	paths := slices.Sorted(maps.Keys(files))
	fmt.Fprintf(&b, "\n【当前代码文件清单（共 %d 个）】\n%s\n", len(paths), strings.Join(paths, "\n"))
	if outline := buildRepoSymbolOutline(files, 3500); outline != "" {
		b.WriteString("\n【代码符号大纲（按行号索引）】\n" + outline + "\n")
	}

	keywords := collectVerifyCheckKeywords(checks)
	budget := verifyAIEvidenceCaps
	included := map[string]bool{}
	writeExcerpt := func(p string, capRunes int) {
		if included[p] {
			return
		}
		content, ok := files[p]
		if !ok || strings.TrimSpace(content) == "" {
			return
		}
		included[p] = true
		if p == "frontend/index.html" && len(content) > 4000 {
			summary := summarizePrototypeHTML([]byte(content))
			hasBridge := strings.Contains(content, "api/v1/runtime/state")
			fmt.Fprintf(&b, "\n--- 前端原型还原摘要：%s（%d 字节，后端持久化桥接=%t）---\n%s\n",
				p, len(content), hasBridge, truncateRunes(summary, 1800))
			return
		}
		if budget <= 0 {
			return
		}
		if capRunes > budget {
			capRunes = budget
		}
		snip := extractRelevantCodeExcerpt(content, keywords, capRunes)
		fmt.Fprintf(&b, "\n--- 源码：%s ---\n%s\n", p, snip)
		budget -= len([]rune(snip))
	}

	// 优先纳入原型摘要、App.vue、SQL 表结构、业务 Controller/Service/Repository、Go/TS 核心业务代码与测试类（#IL254H）。
	writeExcerpt("frontend/index.html", 1800)
	writeExcerpt("frontend/src/App.vue", 1400)
	for _, p := range paths {
		if strings.HasSuffix(p, ".sql") {
			writeExcerpt(p, 2400)
		}
	}
	for _, p := range paths {
		if strings.HasSuffix(p, "Controller.java") || strings.HasSuffix(p, "Service.java") || strings.HasSuffix(p, "Repository.java") {
			writeExcerpt(p, 1400)
		}
	}
	writeExcerpt("go.mod", 600)
	writeExcerpt("main.go", 2200)
	for _, p := range paths {
		if strings.HasPrefix(p, "internal/") && strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, "_test.go") {
			writeExcerpt(p, 2600)
		}
	}
	for _, p := range paths {
		if strings.HasPrefix(p, "src/") && (strings.HasSuffix(p, ".ts") || strings.HasSuffix(p, ".js")) && !strings.HasSuffix(p, ".test.ts") {
			writeExcerpt(p, 2400)
		}
	}
	writeExcerpt("web/app.js", 2000)
	for _, p := range paths {
		if strings.HasSuffix(p, "Test.java") || strings.HasSuffix(p, "_test.go") || strings.HasSuffix(p, ".test.ts") {
			writeExcerpt(p, 1500)
		}
	}
	for _, p := range paths {
		if isReviewNoiseFile(p) {
			continue
		}
		if strings.HasSuffix(p, ".java") || strings.HasSuffix(p, ".go") || strings.HasSuffix(p, ".ts") || strings.HasSuffix(p, ".js") || strings.HasSuffix(p, ".vue") || strings.HasSuffix(p, ".yml") {
			writeExcerpt(p, 1200)
		}
	}
	return b.String()
}

func buildVerifyAIBatchPrompt(evidencePack, group string, checks []domain.Check) string {
	var b strings.Builder
	b.WriteString(evidencePack)
	fmt.Fprintf(&b, "\n【本批待预审 AT 验收条目（模块 %s，共 %d 条）】\n", group, len(checks))
	for _, ck := range checks {
		fmt.Fprintf(&b, "- ID: %s | 标题: %s\n  Given: %s\n  When: %s\n  Then: %s\n",
			ck.ID, ck.N, ck.G, ck.W, ck.T)
	}
	b.WriteString("\n请严格按系统指令返回纯 JSON 数组，必须覆盖以上全部 ID。")
	return b.String()
}

func parseCheckAIReviewsJSON(raw string, expected []domain.Check, model string) ([]domain.CheckAIReview, error) {
	cleaned := strings.TrimSpace(raw)
	cleaned = reworkFenceStart.ReplaceAllString(cleaned, "")
	cleaned = reworkFenceEnd.ReplaceAllString(cleaned, "")
	start := strings.IndexByte(cleaned, '[')
	end := strings.LastIndexByte(cleaned, ']')
	now := time.Now().Format("01-02 15:04")

	fallback := func(errMsg string) []domain.CheckAIReview {
		out := make([]domain.CheckAIReview, 0, len(expected))
		for _, ck := range expected {
			out = append(out, domain.CheckAIReview{
				ID:       ck.ID,
				Verdict:  domain.CheckAIVerdictUnknown,
				Reason:   "AI 输出未能解析，判不了，请人工核对",
				Evidence: truncateRunes(errMsg, 100),
				Model:    model,
				At:       now,
			})
		}
		return out
	}
	if start < 0 || end <= start {
		return fallback("模型未返回 JSON 数组"), fmt.Errorf("模型未返回有效 JSON 数组")
	}

	var parsed []domain.CheckAIReview
	if err := json.Unmarshal([]byte(cleaned[start:end+1]), &parsed); err != nil {
		return fallback(err.Error()), fmt.Errorf("解析 AI 预审 JSON 失败：%w", err)
	}

	byID := make(map[string]domain.CheckAIReview, len(parsed))
	for _, r := range parsed {
		id := strings.TrimSpace(r.ID)
		if id == "" {
			continue
		}
		r.ID = id
		r.Verdict = domain.NormalizeCheckAIVerdict(strings.TrimSpace(r.Verdict))
		r.Reason = truncateRunes(strings.TrimSpace(r.Reason), 160)
		r.Evidence = truncateRunes(strings.TrimSpace(r.Evidence), 200)
		r.BugTitle = truncateRunes(strings.TrimSpace(r.BugTitle), 100)
		r.BugSteps = truncateRunes(strings.TrimSpace(r.BugSteps), 400)
		if r.Verdict == domain.CheckAIVerdictPass && r.Evidence == "" {
			// 无任何具体证据不得给 pass，强制降级为 unknown（判不了）。
			r.Verdict = domain.CheckAIVerdictUnknown
			if r.Reason == "" {
				r.Reason = "缺少可追溯的代码/测试证据，判不了，请人工核对"
			}
		}
		if r.Reason == "" {
			switch r.Verdict {
			case domain.CheckAIVerdictPass:
				r.Reason = "源码与单测证据覆盖核心场景"
			case domain.CheckAIVerdictFail:
				r.Reason = "当前实现缺失或不符合验收要求"
			default:
				r.Reason = "缺少足够自动化证据，判不了，请人工核对"
			}
		}
		r.Model = model
		r.At = now
		byID[id] = r
	}

	out := make([]domain.CheckAIReview, 0, len(expected))
	for _, ck := range expected {
		if r, ok := byID[ck.ID]; ok {
			out = append(out, r)
		} else {
			out = append(out, domain.CheckAIReview{
				ID:      ck.ID,
				Verdict: domain.CheckAIVerdictUnknown,
				Reason:  "AI 未返回该条目结论，判不了，请人工核对",
				Model:   model,
				At:      now,
			})
		}
	}
	return out, nil
}

// checkBatchDecide 一次原子批量落账多条 AT 的通过判定（#IL1ZDQ）。
// 仅支持批量 pass（失败必须逐条填写 Bug 标题与复现步骤进 Backlog）；每条仍落标准 FactCheckDecided，
// 保留当前人工角色归因并附带 assistedBy 标记，完全兼容账本重放与打 tag 门禁。
func (s *Server) checkBatchDecide(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActAcceptAT); err != nil {
		return err
	}
	var in struct {
		Commit string   `json:"commit"`
		IDs    []string `json:"ids"`
		ST     string   `json:"st"`
		Source string   `json:"source"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10)).Decode(&in); err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	if in.ST == "" {
		in.ST = domain.CheckPass
	}
	if in.ST != domain.CheckPass {
		return fmt.Errorf("%w：批量采纳仅支持通过（pass），不通过项需逐条提 Bug", errBadRequest)
	}
	if len(in.IDs) == 0 {
		return fmt.Errorf("%w：请至少选择一条验收项", errBadRequest)
	}

	s.unitRegistryMu.Lock()
	defer s.unitRegistryMu.Unlock()
	units, err := s.loadUnits(r.Context())
	if err != nil {
		return err
	}
	if _, removed := units.Removed[c.PBC]; removed {
		return fmt.Errorf("%w：单元 %s 已作废", errNotFound, c.PBC)
	}
	ctx := r.Context()
	facts, err := s.Log.Load(ctx, c.PBC)
	if err != nil {
		return err
	}
	v, err := store.Project(c.PBC, facts)
	if err != nil {
		return err
	}

	commit := ""
	kind := domain.ParseKind(v.Kind)
	for _, u := range units.Units {
		if u.ID == c.PBC {
			kind = domain.ParseKind(u.Kind)
			break
		}
	}
	if len(v.Commits) > 0 && kind != domain.KindAgent {
		commit = v.Commits[0].No
		if in.Commit != commit || v.CheckCommit != commit {
			return fmt.Errorf("%w：验收项不属于当前提交 %s，请刷新验收清单", errBadRequest, commit)
		}
	}

	checkMap := make(map[string]domain.Check, len(v.Checks))
	for _, ck := range v.Checks {
		checkMap[ck.ID] = ck
	}
	seen := map[string]bool{}
	var toPass []string
	var skipped []string
	for _, rawID := range in.IDs {
		id := strings.TrimSpace(rawID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		ck, ok := checkMap[id]
		if !ok {
			return fmt.Errorf("%w：验收项 %s 不存在", errNotFound, id)
		}
		if ck.ST == domain.CheckPass || v.HasRunningRepair(id) {
			skipped = append(skipped, id)
			continue
		}
		toPass = append(toPass, id)
	}

	if len(toPass) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{
			"pbc": c.PBC, "commit": commit, "passed": []string{}, "skipped": skipped,
		})
		return nil
	}

	now := time.Now().Format("01-02 15:04")
	assistedBy := strings.TrimSpace(in.Source)
	if assistedBy == "" {
		assistedBy = "ai_assist"
	}
	makePayload := func(id string) map[string]any {
		p := map[string]any{
			"id":         id,
			"st":         domain.CheckPass,
			"commit":     commit,
			"at":         now,
			"by":         c.Role.String(),
			"assistedBy": assistedBy,
		}
		if rev, ok := v.CheckAIReviews[id]; ok && rev.Evidence != "" {
			p["evidence"] = rev.Evidence
		}
		return p
	}

	condition := store.AppendCondition{AfterSeq: v.Seq}
	if len(toPass) > 1 {
		condition.Before = make([]store.PendingFact, 0, len(toPass)-1)
		for _, id := range toPass[:len(toPass)-1] {
			condition.Before = append(condition.Before, store.PendingFact{
				Type:    store.FactCheckDecided,
				Payload: makePayload(id),
			})
		}
	}
	lastPayload := makePayload(toPass[len(toPass)-1])
	opID := fmt.Sprintf("batch-check-%s-%d", c.PBC, time.Now().UnixNano())
	if _, err := s.Log.AppendOp(ctx, c.PBC, opID, store.FactCheckDecided, c.Role.String(), lastPayload, condition); err != nil {
		if errors.Is(err, store.ErrSnapshotChanged) {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "单元账本已更新，请刷新后重试批量采纳"})
			return nil
		}
		return err
	}

	s.publish(c.PBC, "check.decided", map[string]any{
		"batch": true, "count": len(toPass), "ids": toPass, "st": domain.CheckPass,
	})
	writeJSON(w, http.StatusCreated, map[string]any{
		"pbc": c.PBC, "commit": commit, "passed": toPass, "skipped": skipped,
	})
	return nil
}
