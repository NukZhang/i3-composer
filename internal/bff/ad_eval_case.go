package bff

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// AD 评测案例登记与跨轮比较的 HTTP 面（Gitee #IL48ZS T13）。
//
// 两个入口：
//   - GET  读案例登记与每个案例的轮次表（首轮 / 修正后 / 回归 / 缺陷 / 干预 / 澄清）；
//   - POST 登记一个案例。请求体只提供「这份案例是什么」，其余一律服务端算：
//     摘要按 BRD 正文算、案例是否已用过（Tuned）按账本内容核、封存摘要按断言内容算。
//
// 三条边界与评测、反查接口同一口径：
//   - 权限：读 BA 及以上（ActAcceptProto），写要求已签名会话；
//   - 请求体自报的 tuned / brdDigest / sealed.digest / 环境证据一律不采信；
//   - 判不了就说判不了：读不到项目或 BRD 时登记仍然可以落，但「是不是已经用过」
//     写 unknown 并说明原因——不默认成 false（默认 false 等于替人担保「这份没练过」）。

// adEvalCaseWrite 是 POST 的请求体。
//
// 没有 tuned / brdDigest / sealed.digest / model：那些是结论或按内容算的摘要，
// 请求体写了也不读。
type adEvalCaseWrite struct {
	ID         string                     `json:"id"`
	Name       string                     `json:"name"`
	Kind       string                     `json:"kind"`
	Source     string                     `json:"source"`
	BRDVersion string                     `json:"brdVersion"`
	BRDText    string                     `json:"brdText"`
	Assertions []domain.ADSealedAssertion `json:"assertions"`
	SealedBy   string                     `json:"sealedBy"`
	SealedAt   string                     `json:"sealedAt"`
	Note       string                     `json:"note"`
	Expected   string                     `json:"expected"`
}

// ADEvalCaseResponse 是 GET 与 POST 共用的响应体。
type ADEvalCaseResponse struct {
	Unit string `json:"unit"`
	// ETag 是这次读取对应的案例登记标识（登记写次数）。
	ETag string `json:"etag"`
	// Cases 是每个案例的当前登记 + 轮次表（按登记顺序，同一 ID 只出现一次，给最新一版）。
	Cases []ADEvalCaseItem `json:"cases"`
	// Records 是全部登记（账本顺序），审计用。
	Records []domain.ADEvalCase `json:"records"`
	// Rounds 是「评测记录里出现过、但案例还没登记」的 CaseID 的轮次表。
	//
	// 为什么单独给：T11/T12 的历史评测可能带着自由文本的 CaseID 落过账，
	// 那些案例没有登记。它们的轮次表照样能算（分数、缺陷、返工都在记录里），
	// 但不该被当成已登记的案例——页面要能一眼看到「这个案例没登记」。
	Rounds []domain.ADEvalRoundTrace `json:"rounds"`
	// Unregistered 是上面那些未登记 CaseID。
	Unregistered []string `json:"unregistered"`
	// CanRegister 说明当前会话能不能登记案例；RegisterBlocked 写清为什么不能。
	CanRegister     bool   `json:"canRegister"`
	RegisterBlocked string `json:"registerBlocked,omitempty"`
	// Guidelines 是本轮评测的口径（页面直接显示，不内置一份文案）。
	Guidelines []string `json:"guidelines"`
}

// ADEvalCaseItem 是一个已登记案例的展示行。
type ADEvalCaseItem struct {
	Case domain.ADEvalCase `json:"case"`
	// Version 是这个 ID 的第几次登记（从 1 起）。
	Version int `json:"version"`
	// Validate 是登记校验的诊断（block 级会让登记被拒，这里只在读时回放当前状态）。
	Validate []domain.DesignIssue `json:"validate"`
	// Blind 是「这条登记现在算不算盲测」（domain.ADEvalBlindCountsAsBlind 的唯一判定）。
	Blind bool `json:"blind"`
	// TunedKnown=false 表示读不到账本、判不了「是否已用过」。
	TunedKnown bool   `json:"tunedKnown"`
	TunedNote  string `json:"tunedNote,omitempty"`
	// Trace 是这个案例的轮次表。
	Trace domain.ADEvalRoundTrace `json:"trace"`
	// Sentence 是「属于哪个案例、是不是盲测、是不是回归」的那句话（与评测分区同一句）。
	Sentence string `json:"sentence"`
}

// adEvalCaseGuidelines 是三轮评测的口径（页面与报告共用一份）。
//
// 这些不是「建议」而是判据：盲测不能用已用过的案例、断言要在设计之前封存、
// 升级后必须回归。它们以服务端字段下发，页面不内置文案，改口径只改这里。
func adEvalCaseGuidelines() []string {
	return []string{
		"盲测只能用没参与过调教的新案例：已用过的案例不能记成 blind（引擎按 BRD 摘要与设计运行 / 评测记录核对）。",
		"盲测记录必须绑定与案例同一份 BRD：绑定读不到或对不上时不放行（EVAL_CASE_BRD_MISMATCH）。",
		"盲测案例必须在设计之前封存关键路径与拒绝或异常断言；封存后改断言会让封存摘要变化。",
		"模型、Skill 或规则（spec）升级后，旧案例必须按回归重跑：RegressionOf 指向被重跑的那条记录。",
		"澄清次数没有账本事实，判不了；页面与报告写 unknown，不补零。",
		"没有案例 ID 的评测照旧可以落（T11 兼容），但不算盲测、不参与跨轮比较。",
	}
}

// adEvalCaseContext 组装 GET / POST 共用的上下文：当前单元视图与所属项目。
//
// 项目读不到时返回空串：调用方据此把「是不是已经用过」记成判不了，不默认成没用过。
func (s *Server) adEvalCaseContext(r *http.Request) (*store.View, string, error) {
	if err := requireExplicitUnit(r); err != nil {
		return nil, "", err
	}
	unit := strings.TrimSpace(r.URL.Query().Get("pbc"))
	if _, err := s.registeredUnit(r.Context(), unit); err != nil {
		return nil, "", err
	}
	v, err := s.load(r, unit)
	if err != nil {
		return nil, "", err
	}
	proj, err := s.adUnitProject(r.Context(), unit)
	if err != nil {
		return nil, "", err
	}
	return v, proj, nil
}

// adEvalCaseBRD 读项目当前 BRD 的版本与正文；读不到时返回空串（判不了）。
func (s *Server) adEvalCaseBRD(r *http.Request, proj string) (version, text string) {
	if strings.TrimSpace(proj) == "" {
		return "", ""
	}
	bv, err := s.loadBRD(r.Context(), proj)
	if err != nil || bv == nil {
		return "", ""
	}
	latest := bv.Latest()
	if latest == nil {
		return "", ""
	}
	return latest.V, latest.Text
}

// adEvalCaseTuned 判「这份案例已经被用过」：BRD 摘要出现在设计运行或评测绑定里。
//
// 口径写死在这里（请求体自报不采信）：
//   - 评测视图读成功，就逐条比绑定 BRD 摘要；设计运行读成功，就逐条比输入 BRD 摘要；
//   - known 的语义是「比对跑过了」，不是「有匹配摘要」。封存要求先于设计与评测，
//     盲测案例第一次登记时账本里必然没有任何匹配摘要——那是「还没用过」这件事实，
//     不是判不了；把这种情况判成 unknown 会让所有盲测案例都无法登记，机制直接关死。
//   - 只有账本读失败（Load 报错）才是 known=false：判不了，按「已用过」拒绝盲测登记。
func (s *Server) adEvalCaseTuned(r *http.Request, v *store.View, proj, digest string) (tuned bool, reason string, known bool) {
	digest = strings.TrimSpace(digest)
	if digest == "" {
		// 正常登记走不到这里：登记要求有 BRD 正文，ValidateADEvalCase 也拦空摘要。
		// 仍留一道防线：没有摘要就证明不了「没用过」。
		return false, "案例没有 BRD 摘要，判不了是否用过", false
	}
	// 当前单元视图已经在调用方加载成功；能走到这里就说明评测记录这批比对能跑。
	if v != nil {
		known = true
		for _, rec := range v.ADEvaluations().Records {
			if strings.TrimSpace(rec.Binding.BRDDigest) == digest {
				return true, fmt.Sprintf("评测记录 %s 用的就是这份 BRD", rec.ID), true
			}
		}
	}
	if strings.TrimSpace(proj) != "" {
		facts, err := s.sharedLog().Load(r.Context(), store.ADDesignLedger)
		if err == nil {
			if runs, rerr := store.ProjectADDesignRuns(facts, proj); rerr == nil {
				known = true
				for _, run := range runs.Runs {
					if strings.TrimSpace(run.Run.BRDDigest) == digest {
						return true, fmt.Sprintf("设计运行 %s 的输入就是这份 BRD", run.Run.RunID), true
					}
				}
			}
		}
	}
	if !known {
		return false, "读不到设计运行与评测记录，判不了这份案例是否用过", false
	}
	return false, "", true
}

// adEvalCaseView 是 GET /api/artifacts/ad-eval-cases。
func (s *Server) adEvalCaseView(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActAcceptProto); err != nil {
		return err
	}
	v, proj, err := s.adEvalCaseContext(r)
	if err != nil {
		return err
	}
	out := adEvalCaseResponse(c.PBC, v, proj)
	if err := c.requireSigned(); err != nil {
		out.RegisterBlocked = "当前会话没有签名：案例登记必须由已签名的人类席位落下"
	} else {
		out.CanRegister = true
	}
	if !c.can(ActAcceptProto) {
		out.CanRegister = false
		out.RegisterBlocked = "当前会话没有确认 PO / AD 的权限"
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

// adEvalCaseResponse 组装案例视图（GET 与 POST 共用）。
func adEvalCaseResponse(unit string, v *store.View, proj string) ADEvalCaseResponse {
	cases := v.ADEvalCases()
	evals := v.ADEvaluations()
	out := ADEvalCaseResponse{
		Unit: unit, ETag: adEvalCaseETag(cases.Writes()), Records: cases.Records,
		Cases: []ADEvalCaseItem{}, Rounds: []domain.ADEvalRoundTrace{}, Unregistered: []string{},
		Guidelines: adEvalCaseGuidelines(),
	}
	// 同一 ID 只给最新一版：历史登记在 Records 里看得到。
	latest := map[string]domain.ADEvalCase{}
	order := []string{}
	for _, c := range cases.Records {
		id := strings.TrimSpace(c.ID)
		if id == "" {
			continue
		}
		if _, seen := latest[id]; !seen {
			order = append(order, id)
		}
		latest[id] = c
	}
	for _, id := range order {
		c := latest[id]
		issues := domain.ValidateADEvalCase(c)
		trace := domain.BuildADEvaluationRoundTrace(evals.Records, id)
		var rec *domain.ADEvaluation
		for i := len(evals.Records) - 1; i >= 0; i-- {
			if strings.TrimSpace(evals.Records[i].CaseID) == id {
				x := evals.Records[i]
				rec = &x
				break
			}
		}
		item := ADEvalCaseItem{
			Case: c, Version: cases.Version(id), Validate: issues,
			Blind: domain.ADEvalBlindCountsAsBlind(c), Trace: trace,
			TunedKnown: true, Sentence: domain.ADEvalCaseSentence(rec, &c),
		}
		out.Cases = append(out.Cases, item)
	}
	// 未登记的案例 ID：评测记录里出现过，但登记表里没有。
	seen := map[string]bool{}
	for _, id := range order {
		seen[id] = true
	}
	for _, rec := range evals.Records {
		id := strings.TrimSpace(rec.CaseID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out.Unregistered = append(out.Unregistered, id)
		out.Rounds = append(out.Rounds, domain.BuildADEvaluationRoundTrace(evals.Records, id))
	}
	return out
}

// adEvalCaseETag 是案例视图的 ETag：登记写次数（登记不产生 AD 版本）。
func adEvalCaseETag(writes int) string {
	return fmt.Sprintf("cases#%d", writes)
}

// adEvalCaseRecord 是 POST /api/artifacts/ad-eval-cases：登记一个案例。
//
// 服务端按内容算：BRD 摘要（正文）、封存摘要（断言）、是否已用过（账本核对）、
// 环境证据（最近一次设计运行）。任何一条阻断级校验不成立都不落事实，直接 400 并点名。
func (s *Server) adEvalCaseRecord(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActAcceptProto); err != nil {
		return err
	}
	if err := c.requireSigned(); err != nil {
		return err
	}
	var in adEvalCaseWrite
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	in.ID = strings.TrimSpace(in.ID)
	if in.ID == "" {
		return fmt.Errorf("%w：案例 ID 必填（%s）", errBadRequest, domain.CodeEvalCaseIDMissing)
	}
	v, proj, err := s.adEvalCaseContext(r)
	if err != nil {
		return err
	}
	cases := v.ADEvalCases()
	if want := strings.TrimSpace(in.Expected); want != "" && want != "*" {
		if want != adEvalCaseETag(cases.Writes()) {
			return adEvalCaseConflict(w, cases.Writes())
		}
	}

	// BRD 正文：请求体带正文就用它（例如盲测案例在仓库外提供，登记时随请求带上来）；
	// 不带就取项目当前最新 BRD——两种都必须真的有一份正文，不能只报版本号。
	brdText := in.BRDText
	brdVersion := strings.TrimSpace(in.BRDVersion)
	if strings.TrimSpace(brdText) == "" {
		version, text := s.adEvalCaseBRD(r, proj)
		brdText, brdVersion = text, nonEmpty(brdVersion, version)
	}
	if strings.TrimSpace(brdText) == "" {
		return fmt.Errorf("%w：案例没有 BRD 正文，也读不到项目当前 BRD（%s）", errBadRequest, domain.CodeEvalCaseBRDMissing)
	}

	// 环境证据与「用过没有」都从账本读：请求体写了也不采信。
	_, model, specVersion, skillVersion, _ := s.adDesignRunEvidence(r, c.PBC)
	digest := domain.ADBRDDigest(brdText)
	tuned, tunedReason, tunedKnown := s.adEvalCaseTuned(r, v, proj, digest)
	if !tunedKnown {
		// 判不了时按「已用过」处理并写明原因：盲测的门槛是「能证明没用过」，
		// 证明不了就不能放行。非盲测案例不受影响（Tuned 只在 blind 上拦）。
		tuned, tunedReason = true, "判不了是否用过："+tunedReason
	}
	caseIn := domain.ADEvalCaseInput{
		Unit: c.PBC, ID: in.ID, Name: in.Name, Kind: in.Kind, Source: in.Source,
		BRDVersion: brdVersion, BRDText: brdText, Assertions: in.Assertions,
		SealedAt: nonEmpty(strings.TrimSpace(in.SealedAt), nowStamp()), SealedBy: nonEmpty(strings.TrimSpace(in.SealedBy), c.Role.String()),
		Tuned: tuned, TunedReason: tunedReason,
		Model: model, SkillVersion: skillVersion, SpecVersion: specVersion,
		At: nowStamp(), By: c.Role.String(),
	}
	rec := domain.NewADEvalCase(caseIn)
	for _, issue := range domain.ValidateADEvalCase(rec) {
		if issue.Severity != domain.ADSeverityBlock {
			continue
		}
		return fmt.Errorf("%w：%s（%s @ %s）", errBadRequest, issue.Text, issue.Code, issue.Path)
	}
	if _, err := s.Log.Append(r.Context(), c.PBC, store.FactADEvalCaseRegistered, s.seat(c), rec,
		store.AppendCondition{AfterSeq: v.Seq}); err != nil {
		return err
	}
	s.publish(c.PBC, store.FactADEvalCaseRegistered, map[string]any{
		"id": rec.ID, "kind": rec.Kind, "tuned": rec.Tuned, "blind": domain.ADEvalBlindCountsAsBlind(rec),
	})
	writeJSON(w, http.StatusCreated, map[string]any{
		"id": rec.ID, "unit": rec.Unit, "kind": rec.Kind, "version": cases.Version(rec.ID) + 1,
		"tuned": rec.Tuned, "blind": domain.ADEvalBlindCountsAsBlind(rec),
		"brdDigest": rec.BRDDigest,
		"etag":      adEvalCaseETag(cases.Writes() + 1),
	})
	return nil
}

// adEvalCaseConflict 是案例登记的写冲突（409）。
func adEvalCaseConflict(w http.ResponseWriter, writes int) error {
	writeJSON(w, http.StatusConflict, map[string]any{
		"error":     "案例登记已更新，请刷新后重试",
		"code":      "AD_EVAL_CASE_CONFLICT",
		"expected":  adEvalCaseETag(writes),
		"retryable": true,
	})
	return nil
}

// evalCaseGate 是评测写入前的案例校验（Gitee #IL48ZS T13）。
//
// 判据本身在 domain.ADEvalCaseUseIssues（页面、BFF 与报告共用一处），这里只做两件事：
// 把登记事实取出来、把第一条阻断级诊断翻成 400 响应。
//
// 只挂在评测记录写入上（不改确认 / 授权 / 构建的判定）。没有 caseId 的旧请求
// （T11 兼容）不在这里拦——它们照旧可以落，只是不算盲测。
func evalCaseGate(v *store.View, caseID string, records []domain.ADEvaluation,
	model, skillVersion, specVersion, brdDigest, regressionOf string) (*domain.ADEvalCase, int, error) {
	caseID = strings.TrimSpace(caseID)
	if caseID == "" {
		return nil, 0, nil
	}
	cases := v.ADEvalCases()
	cur := cases.LatestByID(caseID)
	version := cases.Version(caseID)
	for _, issue := range domain.ADEvalCaseUseIssues(cur, records, model, skillVersion, specVersion, brdDigest, regressionOf) {
		if issue.Severity != domain.ADSeverityBlock {
			continue
		}
		return cur, version, fmt.Errorf("%w：%s（%s @ %s）", errBadRequest, issue.Text, issue.Code, issue.Path)
	}
	return cur, version, nil
}
