package bff

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// AD 构建后反查的 HTTP 面（Gitee #IL48ZS T12）。
//
// 两个入口，分工写死在这里：
//   - GET  读当前矩阵：按已授权契约 + 这一版代码 + 这一版提交上的测试与验收清单现算；
//   - POST 落一条记录：请求体只带案例 ID 与备注——行、计数、结论一律服务端重算。
//
// 三条边界与评测接口同一口径：
//   - 权限沿用评测：读 BA 及以上（ActAcceptProto），写要求已签名会话；
//   - 请求体自报的 passed / 计数不采信：反查结论只能来自 domain.BuildADTraceback；
//   - 判不了就说判不了：没有 v2 契约时回 404 并说清是哪种，不返一份「全部 ok」的矩阵。

// adTracebackWrite 是 POST 的请求体。
//
// 只有留痕字段：案例 ID、备注与前置条件。没有 passed / counts / rows——那些是结论，
// 请求体写了也不读。
type adTracebackWrite struct {
	CaseID   string `json:"caseId"`
	Note     string `json:"note"`
	Expected string `json:"expected"`
}

// adTracebackResponse 是 GET 与 POST 共用的响应体。
type adTracebackResponse struct {
	domain.ADTraceback
	Unit    string `json:"unit"`
	Version string `json:"version"`
	// ETag 是这次读取对应的反查标识（版本号@结构摘要#评测写次数#反查写次数）。
	ETag string `json:"etag"`
	// CanRecord 说明当前会话能不能落反查记录；RecordBlocked 写清为什么不能。
	CanRecord     bool   `json:"canRecord"`
	RecordBlocked string `json:"recordBlocked,omitempty"`
	// Dimensions 是维度清单（页面按它分组，不用内置一份文案）。
	Dimensions []domain.ADTracebackDimensionSpec `json:"dimensionSpecs"`
	// Summary 是一句话结论（横幅直接显示）。
	Summary string `json:"summary"`
	// Gate 是「现在能不能打 tag」的反查结论（不适用时 applicable=false）。
	Gate ADTracebackGateView `json:"gate"`
}

// ADTracebackGateView 是交付闸的页面视图。
type ADTracebackGateView struct {
	Applicable bool                `json:"applicable"`
	Passed     bool                `json:"passed"`
	Code       string              `json:"code,omitempty"`
	Detail     string              `json:"detail"`
	Block      *domain.DesignIssue `json:"block,omitempty"`
}

// adTracebackContext 组装 GET / POST 共用的上下文：当前结构、绑定、代码树与测试。
func (s *Server) adTracebackContext(r *http.Request) (*store.View, domain.Version, *domain.ADContract,
	domain.ADEvaluationBinding, map[string]string, *store.TestResult, bool, error) {
	if err := requireExplicitUnit(r); err != nil {
		return nil, domain.Version{}, nil, domain.ADEvaluationBinding{}, nil, nil, false, err
	}
	c := reqCtx{PBC: r.URL.Query().Get("pbc")}
	if _, err := s.registeredUnit(r.Context(), c.PBC); err != nil {
		return nil, domain.Version{}, nil, domain.ADEvaluationBinding{}, nil, nil, false, err
	}
	v, err := s.load(r, c.PBC)
	if err != nil {
		return nil, domain.Version{}, nil, domain.ADEvaluationBinding{}, nil, nil, false, err
	}
	cur, ok := adLatestVersion(v)
	if !ok {
		return nil, domain.Version{}, nil, domain.ADEvaluationBinding{}, nil, nil, false,
			fmt.Errorf("%w：%s 还没有 AD 版本", errNotFound, c.PBC)
	}
	res := domain.ResolveADStructure(c.PBC, cur)
	var design *domain.ADContract
	switch {
	case res.Structure != nil:
		design = res.Structure
	case res.Draft != nil:
		design = res.Draft
	case res.Preview != nil:
		design = res.Preview
	}
	if design == nil || !domain.ADTracebackRequired(design) {
		// 判不了：没有结构，或这份契约是旧五块（没有可逐条比对的稳定 ID）。
		if design == nil {
			return nil, cur, nil, domain.ADEvaluationBinding{}, nil, nil, false,
				fmt.Errorf("%w：AD %s 没有可反查的结构（没有结构化区块，正文里也抽不出接口或事件）", errNotFound, cur.V)
		}
		return nil, cur, design, domain.ADEvaluationBinding{}, nil, nil, false,
			fmt.Errorf("%w：AD %s 是旧五块契约（schemaVersion<2），反查不适用；旧单元不新增交付要求", errNotFound, cur.V)
	}
	binding := s.adEvaluationBinding(r.Context(), v, *design, cur)
	code, _ := s.adTracebackCode(v)
	test := s.adTracebackTest(v)
	return v, cur, design, binding, code, test, true, nil
}

// adTracebackCode 取这一版代码：HEAD 提交树里的代码制品版本与文件树。
//
// 读不到时返回空表 + 空版本号：反查会把它写成 unknown 并说清原因，
// 不拿上一版顶——「哪一版代码」错了，整张矩阵都失去意义。
func (s *Server) adTracebackCode(v *store.View) (map[string]string, string) {
	if v == nil || len(v.Commits) == 0 {
		return nil, ""
	}
	ver := strings.TrimSpace(v.Commits[0].Tree[domain.Code])
	if ver == "" {
		return nil, ""
	}
	x, ok := domain.Find(v.Versions, domain.Code, ver)
	if !ok || len(x.Files) == 0 {
		return nil, ver
	}
	return x.Files, ver
}

// adTracebackTest 取「这一版提交」上的测试结果。
//
// 与打 tag 同一口径：只认 TestsByCommit[HEAD]；别的提交的结果不能顶，
// 读不到就返回 nil 让反查记 unknown。
func (s *Server) adTracebackTest(v *store.View) *store.TestResult {
	if v == nil || len(v.Commits) == 0 {
		return nil
	}
	head := v.Commits[0].No
	if tr := v.TestsByCommit[head]; tr != nil {
		return tr
	}
	if v.Test != nil && v.Test.Commit == head {
		return v.Test
	}
	return nil
}

// adTracebackOf 用同一份口径算一张矩阵（GET 现算、POST 落账前也算一次，判定只有一处）。
func (s *Server) adTracebackOf(r *http.Request, v *store.View, design *domain.ADContract,
	binding domain.ADEvaluationBinding, code map[string]string, test *store.TestResult) domain.ADTraceback {
	head := ""
	if v != nil && len(v.Commits) > 0 {
		head = v.Commits[0].No
	}
	_, codeVersion := s.adTracebackCode(v)
	in := domain.ADTracebackInput{
		Unit: v.PBC, Contract: design, Code: code, CodeVersion: codeVersion, CommitNo: head,
		Commits: v.Commits, Checks: v.Checks, Binding: binding,
	}
	if test != nil {
		in.Test = &domain.ADTracebackTest{
			Commit: test.Commit, Pass: test.Pass, Total: test.Total,
			Failures: test.Failures, Passed: test.Passed,
		}
	}
	t := domain.BuildADTraceback(in)
	t.CaseID = ""
	t.Note = ""
	return t
}

// adTracebackView 是 GET /api/artifacts/ad-traceback。
func (s *Server) adTracebackView(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActAcceptProto); err != nil {
		return err
	}
	v, cur, design, binding, code, test, ok, err := s.adTracebackContext(r)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	tr := s.adTracebackOf(r, v, design, binding, code, test)
	out := s.adTracebackResponseOf(v, cur, design, tr, v.ADTracebacks().Writes())
	if gate := c.requireSigned(); gate != nil {
		out.RecordBlocked = "当前会话没有签名：反查记录必须由已签名的人类席位落下"
	} else if !c.can(ActAcceptProto) {
		out.RecordBlocked = "当前会话没有确认 PO / AD 的权限"
	} else {
		out.CanRecord = true
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

// adTracebackResponseOf 组装响应（GET 与 POST 共用）。
func (s *Server) adTracebackResponseOf(v *store.View, cur domain.Version, design *domain.ADContract,
	tr domain.ADTraceback, writes int) adTracebackResponse {
	out := adTracebackResponse{
		ADTraceback: tr, Unit: v.PBC, Version: cur.V,
		ETag:       adTracebackETag(cur, v.ADEvaluations().Writes(), writes, design),
		Dimensions: domain.ADTracebackDimensions(),
		Summary:    domain.ADTracebackSummary(&tr),
	}
	// 闸比的是**落账的那条记录**与「现在」：拿刚现算出来的矩阵跟它自己的摘要比，
	// 永远相等，失效就永远判不出来。没有记录时按「要求反查」给结论。
	traceCur := domain.ADTracebackCurrent{Binding: tr.Binding, CodeVersion: tr.CodeVersion, CommitNo: tr.CommitNo}
	var rec *domain.ADTraceback
	if v != nil {
		rec = v.ADTracebacks().Latest
	}
	block := domain.ADTracebackGate(rec, design, traceCur)
	if !domain.ADTracebackRequired(design) {
		out.Gate = ADTracebackGateView{Applicable: false, Passed: true, Detail: "不适用：旧五块契约不要求反查"}
		return out
	}
	out.Gate = ADTracebackGateView{Applicable: true, Passed: block == nil, Detail: "可打 tag：反查通过"}
	if block != nil {
		out.Gate.Code, out.Gate.Block, out.Gate.Detail = block.Code, block, block.Text
	}
	return out
}

// adTracebackETag 是反查视图的 ETag：版本号@结构摘要#评测写次数#反查写次数。
//
// 为什么带评测写次数：反查的 PASS 建立在「设计已通过独立评测」之上（T11），
// 评测变了就说明「拿什么设计在比」变了；反查段单独一段，冲突不会被授权或评测的
// 写动作误判。
func adTracebackETag(cur domain.Version, evals, writes int, c *domain.ADContract) string {
	base := adStructureETag(cur, 0)
	base, _, _ = strings.Cut(base, "#")
	return fmt.Sprintf("%s#%d#%d", base, evals, writes)
}

// adTracebackETagMatches 判写请求的前置条件（If-Match 头、expected 字段、纯版本号）。
func adTracebackETagMatches(r *http.Request, cur domain.Version, expected string, evals, writes int, c *domain.ADContract) bool {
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
	return want == adTracebackETag(cur, evals, writes, c)
}

// adTracebackRecord 是 POST /api/artifacts/ad-traceback：落一条反查记录。
func (s *Server) adTracebackRecord(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActAcceptProto); err != nil {
		return err
	}
	// 未签名会话不能落反查记录：它是交付证据，必须归到一个真人席位。
	if err := c.requireSigned(); err != nil {
		return err
	}
	var in adTracebackWrite
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	in.CaseID = strings.TrimSpace(in.CaseID)
	if in.CaseID == "" {
		return fmt.Errorf("%w：反查记录要写清案例 ID（这一轮查的是哪个案例）", errBadRequest)
	}
	v, cur, design, binding, code, test, ok, err := s.adTracebackContext(r)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	traces := v.ADTracebacks()
	if !adTracebackETagMatches(r, cur, strings.TrimSpace(in.Expected), v.ADEvaluations().Writes(), traces.Writes(), design) {
		return adTracebackConflict(w, cur, v.ADEvaluations().Writes(), traces.Writes(), design,
			firstNonEmpty(r.Header.Get("If-Match"), in.Expected))
	}
	t := s.adTracebackOf(r, v, design, binding, code, test)
	t.CaseID, t.Note = in.CaseID, strings.TrimSpace(in.Note)
	// 重查换号：ID 取已有记录数的下一条，与评测、授权的号规则同一口径（重放确定、不读时钟）。
	t.ID = domain.ADTracebackID(v.PBC, len(traces.Records))
	t.At = nowStamp()
	if _, err := s.Log.Append(r.Context(), v.PBC, store.FactADTracebackRecorded, s.seat(c), t,
		store.AppendCondition{AfterSeq: v.Seq}); err != nil {
		return err
	}
	s.publish(v.PBC, store.FactADTracebackRecorded, map[string]any{
		"id": t.ID, "caseId": t.CaseID, "passed": t.Passed, "counts": t.Counts,
	})
	writeJSON(w, http.StatusCreated, map[string]any{
		"id": t.ID, "unit": t.Unit, "caseId": t.CaseID, "passed": t.Passed,
		"counts": t.Counts, "reasons": t.Reasons,
		"etag": adTracebackETag(cur, v.ADEvaluations().Writes(), traces.Writes()+1, design),
	})
	return nil
}

// adTracebackTagBlock 是打 tag 入口的反查闸（Gitee #IL48ZS T12）。
//
// 与评测前置同一口径：只有 schemaVersion ≥ 2 的 PBC 单元要求反查；旧单元不受影响。
// 调用方在「HEAD 已构建、测试已全过」之后调用它——反查比对的必须是这一版已构建的代码，
// 而不是一个还没构建的草稿。读不到契约时按不适用放行，由结构闸与授权闸说原因。
func (s *Server) adTracebackTagBlock(r *http.Request, v *store.View) *domain.DesignIssue {
	if v == nil || len(v.Commits) == 0 {
		return nil
	}
	cur, ok := adLatestVersion(v)
	if !ok {
		return nil
	}
	res := domain.ResolveADStructure(v.PBC, cur)
	design := res.Structure
	if design == nil && res.Draft != nil {
		design = res.Draft
	}
	if design == nil || !domain.ADTracebackRequired(design) {
		return nil
	}
	binding := s.adEvaluationBinding(r.Context(), v, *design, cur)
	_, codeVersion := s.adTracebackCode(v)
	traceCur := domain.ADTracebackCurrent{Binding: binding, CodeVersion: codeVersion, CommitNo: v.Commits[0].No}
	return domain.ADTracebackGate(v.ADTracebacks().Latest, design, traceCur)
}

// adTracebackConflict 是反查写冲突（409）：说清「你看到的是哪一版、查到第几条」。
func adTracebackConflict(w http.ResponseWriter, cur domain.Version, evals, writes int, c *domain.ADContract, seen string) error {
	writeJSON(w, http.StatusConflict, map[string]any{
		"error": fmt.Sprintf("反查视图已更新（你看到的是 %s），请刷新后重试",
			nonEmptyOr(seen, "未提供前置条件")),
		"code":      "AD_TRACEBACK_CONFLICT",
		"expected":  adTracebackETag(cur, evals, writes, c),
		"version":   cur.V,
		"retryable": true,
	})
	return nil
}
