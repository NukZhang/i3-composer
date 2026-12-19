package bff

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// AD 设计独立评测的 HTTP 面（Gitee #IL48ZS T11 / 阶段 P10）。
//
// 两个入口，分工写死在这里：
//   - GET  读当前单元的评测视图（八维、逐项、总分、阻断、评审人、失效状态、能不能构建）；
//   - POST 落一条评审记录：请求体只带评审人的**判断**，程序项由服务端自己跑。
//
// 三条边界与工作台其它写入口同一口径：
//   - 分数、摘要、独立性、席位一律从服务端读；请求体里出现自报值也不采信；
//   - 评审人必须是已签名的人类席位（reqCtx.Signed + 角色 BA/PA/DA/SA），
//     Agent 身份（x-architect 或这次设计运行的 AgentID）不能落评测记录；
//   - 判不了就说判不了：没有可评测的结构时回 404 并说清是哪一种没有，
//     不返一份 0 分视图冒充「评过了，不及格」。
//
// 写完之后新记录与「授权、AD 版本线」在同一本账的哈希链上：重放确定、只追加。
// 重评就是再 POST 一次，旧记录仍可读（GET 的 history 里带着）。

// adEvaluationWrite 是 POST 的请求体。
//
// 只收评审人的判断：逐项 verdict/理由/证据、不适用理由、案例 ID、备注。
// 没有 total / passed / digest / reviewer 这些字段——它们的值来自服务端，
// 请求体写了也不读（与授权接口「摘要不接受自报」同一口径）。
type adEvaluationWrite struct {
	CaseID    string                        `json:"caseId"`
	Note      string                        `json:"note"`
	Judgments []domain.ADEvaluationJudgment `json:"judgments"`
	Expected  string                        `json:"expected"`

	// 以下四项是三轮评测的跨轮字段（Gitee #IL48ZS T13），全部可选：
	//   - Round 是这一评属于第几轮（1 起）；0 表示没写，轮次表按账本顺序摆并标判不了；
	//   - RegressionOf 是升级后的回归指向哪一条旧记录；写了它就不再要求环境一致；
	//   - CaseVersion 由服务端按登记次数填，请求体写了也不采信；
	//   - 案例类别与「是否用过」同理，从登记读、盖在记录上。
	Round        int    `json:"round"`
	RegressionOf string `json:"regressionOf"`
}

// adEvaluationResponse 是 GET 与 POST 共用的响应体。
type adEvaluationResponse struct {
	domain.ADEvaluationView
	// Unit / Version 是这次读的单元与 AD 版本（页面不必从查询串回填）。
	Unit    string `json:"unit"`
	Version string `json:"version"`
	// ETag 是这次读取对应的评测标识（版本号@摘要#评测写次数），POST 用它做前置条件。
	ETag string `json:"etag"`
	// CanReview 说明当前会话能不能落评测记录；ReviewBlocked 写清为什么不能。
	CanReview     bool   `json:"canReview"`
	ReviewBlocked string `json:"reviewBlocked,omitempty"`
	// DesignRunID / Model / SpecVersion / SkillVersion 是这次评测绑定的运行证据
	// （读不到时留空：判不了，不编一个默认值）。
	DesignRunID  string `json:"designRunId,omitempty"`
	Model        string `json:"model,omitempty"`
	SpecVersion  string `json:"specVersion,omitempty"`
	SkillVersion string `json:"skillVersion,omitempty"`
	// Judgments 是下一次提交要填的 review 项（未知项逐项填写用）。
	Judgments []domain.ADEvaluationJudgment `json:"judgments"`
	// Summary 是一句话结论（横幅直接显示）。
	Summary string `json:"summary"`
	// Case 是这条评测属于哪个案例、是不是盲测、是不是回归的那句话（Gitee #IL48ZS T13）。
	// 与案例视图、POST 回执共用 domain.ADEvalCaseSentence，页面不另算一遍。
	Case string `json:"case,omitempty"`
	// Trace 是这个案例的轮次表（首轮 / 修正后 / 回归 / 缺陷 / 干预 / 澄清）。
	Trace domain.ADEvalRoundTrace `json:"trace"`
}

// adEvaluationHTTP 组装 GET / POST 共用的上下文：当前结构、绑定摘要、运行证据。
//
// 返回 ok=false 表示已经把「判不了 / 不存在」写出去了（调用方直接 return nil）。
func (s *Server) adEvaluationContext(w http.ResponseWriter, r *http.Request, c reqCtx) (
	*store.View, domain.Version, *domain.ADContract, domain.ADEvaluationBinding, bool, error) {
	if err := requireExplicitUnit(r); err != nil {
		return nil, domain.Version{}, nil, domain.ADEvaluationBinding{}, false, err
	}
	if _, err := s.registeredUnit(r.Context(), c.PBC); err != nil {
		return nil, domain.Version{}, nil, domain.ADEvaluationBinding{}, false, err
	}
	v, err := s.load(r, c.PBC)
	if err != nil {
		return nil, domain.Version{}, nil, domain.ADEvaluationBinding{}, false, err
	}
	cur, ok := adLatestVersion(v)
	if !ok {
		return nil, domain.Version{}, nil, domain.ADEvaluationBinding{}, false,
			fmt.Errorf("%w：%s 还没有 AD 版本", errNotFound, c.PBC)
	}
	res := domain.ResolveADStructure(c.PBC, cur)
	var c2 *domain.ADContract
	switch {
	case res.Structure != nil:
		c2 = res.Structure
	case res.Draft != nil:
		c2 = res.Draft
	case res.Preview != nil:
		c2 = res.Preview
	}
	if c2 == nil || !domain.ADEvaluationRequired(c2) {
		// 判不了：没有结构，或这份契约是旧五块（没有可评的对象）。回 404 并说清是哪种，
		// 不返一份「0 分」——0 分是评过了不及格，与评不了是两件事。
		if c2 == nil {
			return nil, cur, nil, domain.ADEvaluationBinding{}, false,
				fmt.Errorf("%w：AD %s 没有可评测的结构（没有结构化区块，正文里也抽不出接口或事件）", errNotFound, cur.V)
		}
		return nil, cur, c2, domain.ADEvaluationBinding{}, false,
			fmt.Errorf("%w：AD %s 是旧五块契约（schemaVersion<2），评测不适用；旧单元按迁移口径不新增构建要求", errNotFound, cur.V)
	}
	binding := s.adEvaluationBinding(r.Context(), v, *c2, cur)
	return v, cur, c2, binding, true, nil
}

// adEvaluationBinding 按当前账本算出四份摘要（与 wf 的同一口径，只是读的是 BFF 这本账）。
func (s *Server) adEvaluationBinding(ctx context.Context, v *store.View, c domain.ADContract,
	cur domain.Version) domain.ADEvaluationBinding {
	brdVersion, brdDigest := "", ""
	if proj, err := s.adUnitProject(ctx, v.PBC); err == nil && proj != "" {
		if bv, err := s.loadBRD(ctx, proj); err == nil && bv != nil {
			if latest := bv.Latest(); latest != nil {
				brdVersion, brdDigest = latest.V, domain.ADBRDDigest(latest.Text)
			}
		}
	}
	av := v.ADAuthorizations()
	auth := domain.ADAuthorizationFor(v.PBC, cur, v.Versions[domain.AD], av.Grants, av.Revokes)
	return domain.NewADEvaluationBinding(c, cur.V, domain.Latest(v.Versions, domain.AT),
		brdVersion, brdDigest, &auth)
}

// adDesignRunEvidence 取最近一次「这个单元」的设计运行，作为评测的环境证据。
//
// 读不到就全空：模型、规范版本、技能版本都不编一个默认值——评测记录要回答
// 「这份设计是用什么跑出来的」，编一个值比留空更糟。归口 Agent 一并返回，
// 评审人独立性要用它（评审人不能是产出者）。
func (s *Server) adDesignRunEvidence(r *http.Request, unit string) (
	run *store.ADDesignRunView, model, specVersion, skillVersion, designAgent string) {
	ctx := r.Context()
	proj, err := s.adUnitProject(ctx, unit)
	if err != nil || proj == "" {
		return nil, "", "", "", ""
	}
	facts, err := s.sharedLog().Load(ctx, store.ADDesignLedger)
	if err != nil {
		return nil, "", "", "", ""
	}
	runs, err := store.ProjectADDesignRuns(facts, proj)
	if err != nil {
		return nil, "", "", "", ""
	}
	scope := domain.ADDesignScopePBC + unit
	for i := len(runs.Runs) - 1; i >= 0; i-- {
		if strings.TrimSpace(runs.Runs[i].Run.Scope) != scope {
			continue
		}
		x := runs.Runs[i]
		return &x, strings.TrimSpace(x.Run.Model), strings.TrimSpace(x.Run.SpecVersion),
			strings.TrimSpace(x.Run.SkillVersion), strings.TrimSpace(x.Run.AgentID)
	}
	return nil, "", "", "", ""
}

// adEvaluationView 是 GET /api/artifacts/ad-evaluation。
func (s *Server) adEvaluationView(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActAcceptProto); err != nil {
		return err
	}
	v, cur, design, binding, ok, err := s.adEvaluationContext(w, r, c)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	view := domain.BuildADEvaluationView(c.PBC, v.ADEvaluations().Records, binding, design)
	// 走到这里一定有可评测的对象：没有结构 / 旧五块契约在 adEvaluationContext 里已经 404。
	view.Available = true
	out := adEvaluationResponse{
		ADEvaluationView: view, Unit: c.PBC, Version: cur.V,
		ETag:         adEvaluationETag(cur, v.ADEvaluations().Writes(), design),
		DesignRunID:  adRecordField(view.Record, "designRunId"),
		Model:        adRecordField(view.Record, "model"),
		SpecVersion:  adRecordField(view.Record, "specVersion"),
		SkillVersion: adRecordField(view.Record, "skillVersion"),
		Judgments:    view.Judgments,
		Summary:      domain.ADEvaluationSummaryLine(view.Gate, view.Record),
	}
	// 案例口径（Gitee #IL48ZS T13）：这条评测属于哪个案例、是不是盲测、是不是回归。
	// 案例登记读得到就把登记一起交给同一句话的判定函数；读不到时按记录自己的章说。
	var reg *domain.ADEvalCase
	if view.Record != nil {
		reg = v.ADEvalCases().LatestByID(view.Record.CaseID)
	}
	out.Case = domain.ADEvalCaseSentence(view.Record, reg)
	out.Trace = domain.BuildADEvaluationRoundTrace(v.ADEvaluations().Records, caseIDOf(view.Record))
	if gate := c.requireSigned(); gate != nil {
		out.ReviewBlocked = "当前会话没有签名：评测记录必须由已签名的人类席位落下"
	} else if !c.can(ActAcceptProto) {
		out.ReviewBlocked = "当前会话没有确认 PO / AD 的权限"
	} else {
		out.CanReview = true
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

// adRecordField 读最新一条记录上的环境证据（没有记录时为空）。
//
// 为什么不在 domain 上加方法：环境证据是页面要回显的字段，不属于判定；
// 放在 BFF 里读，领域层不因为「页面要显示」多一个方法。
func adRecordField(rec *domain.ADEvaluation, field string) string {
	if rec == nil {
		return ""
	}
	switch field {
	case "designRunId":
		return rec.DesignRunID
	case "model":
		return rec.Model
	case "specVersion":
		return rec.SpecVersion
	case "skillVersion":
		return rec.SkillVersion
	}
	return ""
}

// adEvaluationETag 是评测视图的 ETag：版本号@结构摘要#评测写次数。
//
// 为什么单独加一段写次数：评测不产生新 AD 版本，只有它能区分「评测前」与「评测后」。
// 授权段不进这个 ETag——授权变化会让评测失效，而失效是**读时判定**（见失效规则），
// 不需要为它单独开一个写冲突。
func adEvaluationETag(cur domain.Version, evals int, c *domain.ADContract) string {
	base := adStructureETag(cur, 0)
	base, _, _ = strings.Cut(base, "#")
	return fmt.Sprintf("%s#%d", base, evals)
}

// adEvaluationETagMatches 判写请求的前置条件。
//
// 与结构写接口的 adETagMatches 分开：那个 ETag 的第三段是「授权写次数」，这里是
// 「评测写次数」。共用一个函数会让「授权变了」被当成「评测变了」，反之亦然——
// 两种写各管一段，冲突才不会张冠李戴。
// 接受三种写法：If-Match 头、expected 字段、纯版本号（旧客户端只认版本号）。
func adEvaluationETagMatches(r *http.Request, cur domain.Version, expected string, evals int, c *domain.ADContract) bool {
	want := strings.TrimSpace(expected)
	if h := strings.TrimSpace(r.Header.Get("If-Match")); h != "" {
		want = strings.Trim(strings.TrimSpace(h), `"`)
	}
	switch want {
	case "", "*":
		return true
	}
	if want == strings.TrimSpace(cur.V) {
		return true
	}
	return want == adEvaluationETag(cur, evals, c)
}

// adEvaluationRecord 是 POST /api/artifacts/ad-evaluation：评审人落一条记录。
//
// 服务端自己跑程序项、自己算分数与摘要、自己判独立性；请求体只提供 review 项的
// 判断与备注。任何一条请求不成立（不认识的核对项、判定值非法、不适用缺理由、
// 不通过缺证据）都不落事实，直接 400 并点名。
func (s *Server) adEvaluationRecord(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActAcceptProto); err != nil {
		return err
	}
	// 未签名会话不能落评测记录：评审人必须是已签名的人类席位。
	if err := c.requireSigned(); err != nil {
		return err
	}
	var in adEvaluationWrite
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	in.CaseID = strings.TrimSpace(in.CaseID)
	in.RegressionOf = strings.TrimSpace(in.RegressionOf)
	// 案例 ID 不再是硬门槛（Gitee #IL48ZS T13）：T11 的历史请求带着它，但 T13 要把
	// 「没有案例 ID」显式说成「不算盲测」。没有 ID 时不拦，记录上 CaseKind 留空，
	// 句子与轮次表都显示「判不了 / 不算盲测」。
	v, cur, design, binding, ok, err := s.adEvaluationContext(w, r, c)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	// 环境证据先读：案例校验要拿当前的模型 / Skill / spec 与登记比对（升级须回归）。
	run, model, specVersion, skillVersion, designAgent := s.adDesignRunEvidence(r, c.PBC)
	evals := v.ADEvaluations()
	// 案例校验（Gitee #IL48ZS T13）：只挂在评测记录写入上，不改确认 / 授权 / 构建。
	// brdDigest 传这次评测实际绑定的摘要（服务端按项目账本算）：盲测必须与案例同一份输入。
	caseRec, caseVersion, err := evalCaseGate(v, in.CaseID, evals.Records, model, skillVersion, specVersion, binding.BRDDigest, in.RegressionOf)
	if err != nil {
		return err
	}
	if !adEvaluationETagMatches(r, cur, strings.TrimSpace(in.Expected), evals.Writes(), design) {
		return adEvaluationConflict(w, cur, evals.Writes(), design, firstNonEmpty(r.Header.Get("If-Match"), in.Expected))
	}
	// 评审判断先校验：不认识的核对项、非法判定、不适用缺理由、不通过缺证据都不落事实。
	if issues := domain.ValidateADEvaluationJudgments(in.Judgments); len(issues) > 0 {
		for _, i := range issues {
			if i.Severity != domain.ADSeverityBlock {
				continue
			}
			return fmt.Errorf("%w：评审判断不成立：%s（%s @ %s）", errBadRequest, i.Text, i.Code, i.Path)
		}
	}
	// 评审人从会话读：姓名留空（会话里还没有主体名），席位是角色，签名状态是这个请求。
	designRunID := ""
	if run != nil {
		designRunID = run.Run.RunID
	}
	reviewer := domain.ADEvaluationReviewer{Seat: c.Role.String(), At: nowStamp(), Signed: c.Signed}
	if issues := domain.ValidateADEvaluationReviewer(reviewer, designAgent); len(issues) > 0 {
		return fmt.Errorf("%w：%s（%s @ %s）", errBadRequest, issues[0].Text, issues[0].Code, issues[0].Path)
	}
	ctx := domain.ADEvaluationContext{
		RegistryKnown: true, Registered: s.registeredUnitSet(r),
		DesignAgentID: designAgent, ATVersion: binding.ATVersion,
		BRDVersion: binding.BRDVersion, BRDDigest: binding.BRDDigest,
		SpecVersion: specVersion, Model: model, DesignRunID: designRunID, SkillVersion: skillVersion,
	}
	rec := domain.BuildADEvaluation(c.PBC, *design, binding, reviewer, in.Judgments, ctx)
	rec.CaseID = in.CaseID
	rec.Note = strings.TrimSpace(in.Note)
	// 跨轮字段（Gitee #IL48ZS T13）：轮次与回归由请求方给，案例版本与「当时算不算
	// 盲测」由服务端按登记盖章——事后登记改了，历史记录的口径不变。
	rec.Round = in.Round
	rec.RegressionOf = in.RegressionOf
	if caseRec != nil {
		rec.CaseVersion = caseVersion
		rec.CaseKind = caseRec.Kind
		// 「已用过」以登记时按账本核对出的结论为准，不看类别：非盲测案例被用过
		// 也不影响它作为业务案例，但记录上要能看出「这份输入参与过设计 / 评测」。
		rec.CaseTuned = caseRec.Tuned
	}
	// 重评换号：ID 取已有记录数的下一条，与 GrantID 同一口径（重放确定、不读时钟）。
	rec.ID = domain.ADEvaluationID(c.PBC, len(evals.Records))
	rec.At = nowStamp()
	if _, err := s.Log.Append(r.Context(), c.PBC, store.FactADEvaluationRecorded, s.seat(c), rec,
		store.AppendCondition{AfterSeq: v.Seq}); err != nil {
		return err
	}
	s.publish(c.PBC, store.FactADEvaluationRecorded, map[string]any{
		"id": rec.ID, "caseId": rec.CaseID, "total": rec.Total, "passed": rec.Passed,
	})
	writeJSON(w, http.StatusCreated, map[string]any{
		"id": rec.ID, "unit": rec.Unit, "caseId": rec.CaseID,
		"total": rec.Total, "totalRaw": rec.TotalRaw, "passed": rec.Passed,
		"blocking": len(rec.Blocking), "unverified": rec.Unverified, "reasons": rec.Reasons,
		"etag":  adEvaluationETag(cur, evals.Writes()+1, design),
		"case":  domain.ADEvalCaseSentence(&rec, caseRec),
		"round": rec.Round, "regressionOf": rec.RegressionOf, "caseVersion": rec.CaseVersion,
		"caseKind": rec.CaseKind, "caseTuned": rec.CaseTuned,
	})
	return nil
}

// caseIDOf 取一条记录的案例 ID（没有记录时为空串）。
func caseIDOf(rec *domain.ADEvaluation) string {
	if rec == nil {
		return ""
	}
	return strings.TrimSpace(rec.CaseID)
}

// registeredUnitSet 取单元登记集合（跨单元依赖判据用）。读不到时返回空表 + false 由调用方处理。
func (s *Server) registeredUnitSet(r *http.Request) map[string]bool {
	set := map[string]bool{}
	uv, err := s.loadUnits(r.Context())
	if err != nil {
		return set
	}
	for _, u := range uv.Units {
		set[u.ID] = true
	}
	return set
}

// adEvaluationConflict 是评测写冲突（409）：说清「你看到的是哪一版、评测到第几条」。
func adEvaluationConflict(w http.ResponseWriter, cur domain.Version, evals int, c *domain.ADContract, seen string) error {
	writeJSON(w, http.StatusConflict, map[string]any{
		"error": fmt.Sprintf("评测视图已更新（你看到的是 %s），请刷新后重试",
			nonEmptyOr(seen, "未提供前置条件")),
		"code":      "AD_EVALUATION_CONFLICT",
		"expected":  adEvaluationETag(cur, evals, c),
		"version":   cur.V,
		"retryable": true,
	})
	return nil
}
