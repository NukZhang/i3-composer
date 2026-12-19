package store

import (
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/domain"
)

// 账本数值的可逆性（Gitee #IL48ZS 阶段 P10-b）。
//
// 事故现场：评测记录里的 weight 是「维度权重 / 有效项数」（10/3 = 3.3333333333333335）。
// 写入时 hashFact 按全精度值算哈希；Dapr 的 Redis 状态组件按十进制重编码浮点数，
// 读回变成 3.333333；loadChain 重新算哈希对不上，整本单元账报「事实被篡改」。
//
// 假的 sidecar（memDapr）原样存字节，复现不了这件事，所以这里包一层 lossyDapr：
// 写入时把浮点数按 6 位小数重新序列化，与实测的 sidecar 行为一致
// （实测与取舍见 docs/ad-evaluation.md「数值精度与账本可逆性」）。

// lossyDapr 模拟真实状态组件的数值重编码：写进去的小数读回来是 6 位小数。
//
// 实测口径（dapr 1.19.2 + state.redis）：
//   - 浮点数按十进制保留 6 位小数（3.3333333333333335 → 3.333333）；
//   - 整数原样保留，不论位数（12345678901234567 这类超过 2^53 的也是整数写法）。
//
// 这条规则正是账本哈希被读坏的原因，也是写入口自检的判据。
type lossyDapr struct{ *memDapr }

func (m *lossyDapr) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost && r.Body != nil {
		body, _ := io.ReadAll(r.Body)
		if rewritten, ok := lossyRewriteBody(body); ok {
			body = rewritten
		}
		r.Body = io.NopCloser(strings.NewReader(string(body)))
	}
	m.memDapr.ServeHTTP(w, r)
}

// lossyRewriteBody 把请求体里写入值的浮点数改成 6 位小数。
func lossyRewriteBody(body []byte) ([]byte, bool) {
	dec := json.NewDecoder(strings.NewReader(string(body)))
	dec.UseNumber()
	var items []map[string]any
	if err := dec.Decode(&items); err != nil {
		return nil, false
	}
	changed := false
	for _, item := range items {
		if v, ok := item["value"]; ok {
			item["value"] = lossyValue(v)
			changed = true
		}
		if ops, ok := item["operations"].([]any); ok {
			for _, op := range ops {
				m, _ := op.(map[string]any)
				req, _ := m["request"].(map[string]any)
				if req == nil {
					continue
				}
				if v, ok := req["value"]; ok {
					req["value"] = lossyValue(v)
					changed = true
				}
			}
		}
	}
	if !changed {
		return nil, false
	}
	out, err := json.Marshal(items)
	if err != nil {
		return nil, false
	}
	return out, true
}

// lossyValue 递归改写数值：整数保持整数写法（与真实组件一致），其余按 6 位小数重编码。
func lossyValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		for k, val := range x {
			x[k] = lossyValue(val)
		}
		return x
	case []any:
		for i, val := range x {
			x[i] = lossyValue(val)
		}
		return x
	case json.Number:
		if !strings.ContainsAny(x.String(), ".eE") {
			return x
		}
		f, err := x.Float64()
		if err != nil {
			return x
		}
		return json.Number(strconv.FormatFloat(f, 'f', 6, 64))
	default:
		return v
	}
}

// newLossyStore 是与真实 sidecar 同口径（数值会被重编码）的测试账本。
func newLossyStore(t *testing.T) *Store {
	t.Helper()
	m := &lossyDapr{newMem()}
	srv := httptest.NewServer(m)
	t.Cleanup(srv.Close)
	return New(dapr.New(srv.URL), "mem")
}

// TestAppendRejectsNumberLedgerCannotReadBack 守「写不进去的值不要写」。
//
// 修复前：这条载荷落链成功，随后任何一次 Load 都报「事实被篡改」，整本账读坏。
// 修复后：写入当场被拒，错误点名事实类型与字段路径，账本里已有的那条事实照常可读，
// 哈希校验一个字都没放宽。
func TestAppendRejectsNumberLedgerCannotReadBack(t *testing.T) {
	s := newLossyStore(t)
	ctx := t.Context()

	if _, err := s.Append(ctx, "acceptance", FactPBCCreated, "PA", map[string]any{"ok": 1}); err != nil {
		t.Fatalf("先落一条正常事实：%v", err)
	}

	rec := map[string]any{
		"unit": "acceptance",
		"items": []map[string]any{
			{"checkId": "PHY-01", "weight": 10.0 / 3.0, "score": 10.0 / 3.0},
		},
	}
	_, err := s.Append(ctx, "acceptance", FactADEvaluationRecorded, "PA", rec)
	if err == nil {
		t.Fatalf("带 1/3 精度的载荷必须被拒绝，而不是先落链再读坏整本账")
	}
	if !errors.Is(err, ErrUnsafeNumber) {
		t.Fatalf("应报数值不可逆错误，实际 %v", err)
	}
	for _, want := range []string{"ad.evaluation.recorded", "items[0].score", "3.3333333333333335", "3.333333"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("错误要点名事实、字段与读回值 %q：%v", want, err)
		}
	}

	// 被拒的写入不能留下事实，也不能把账本读坏。
	facts, loadErr := s.Load(ctx, "acceptance")
	if loadErr != nil {
		t.Fatalf("被拒的写入之后账本必须照常可读：%v", loadErr)
	}
	if len(facts) != 1 || facts[0].Type != FactPBCCreated {
		t.Fatalf("账本上只应有那条正常事实：%+v", facts)
	}
}

// TestAppendAcceptsSixDecimalWeights 守「量化到 6 位小数之后读回值可核对」。
//
// 评测侧（domain.BuildADEvaluation）现在就在构造时量化 Weight/Score/TotalRaw，
// 这条用例证明量化后的值原样落链、原样读回，与 10/3 的误差小于 1e-6。
func TestAppendAcceptsSixDecimalWeights(t *testing.T) {
	s := newLossyStore(t)
	ctx := t.Context()

	weight := math.Round(10.0/3.0*1e6) / 1e6 // 3.333333，评测构造时的同一个算法
	payload := map[string]any{
		"unit": "acceptance",
		"items": []map[string]any{
			{"checkId": "PHY-01", "weight": weight, "score": weight},
		},
	}
	if _, err := s.Append(ctx, "acceptance", FactADEvaluationRecorded, "PA", payload); err != nil {
		t.Fatalf("6 位小数的值必须能原样落链：%v", err)
	}
	facts, err := s.Load(ctx, "acceptance")
	if err != nil {
		t.Fatalf("读回失败：%v", err)
	}
	var got struct {
		Items []struct {
			Weight float64 `json:"weight"`
		} `json:"items"`
	}
	if err := json.Unmarshal(facts[0].Payload, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Items) != 1 {
		t.Fatalf("载荷应原样读回：%s", facts[0].Payload)
	}
	if diff := math.Abs(got.Items[0].Weight - 10.0/3.0); diff >= 1e-6 {
		t.Fatalf("Weight 读回值与 10/3 的误差应小于 1e-6，实际 %g（读回 %v）", diff, got.Items[0].Weight)
	}
}

// TestAppendAcceptsWholeAndSafeNumbers 守自检不误伤普通数值：
// 整数（含超过 2^53 的大整数）、6 位以内的分数、预算占用比率、KB 指标都要照常落链。
func TestAppendAcceptsWholeAndSafeNumbers(t *testing.T) {
	s := newLossyStore(t)
	ctx := t.Context()

	payload := map[string]any{
		"total": 97.5, "totalRaw": 97.5, "passed": true,
		"dims":   []map[string]any{{"weight": 20, "score": 19.999999}},
		"budget": map[string]any{"used": 1234.0 / 4000.0, "total": 1.0},
		"ratio":  0.93, "count": 12,
		"big": int64(12345678901234567),
	}
	if _, err := s.Append(ctx, "acceptance", FactADEvaluationRecorded, "PA", payload); err != nil {
		t.Fatalf("普通数值不得被自检误伤：%v", err)
	}
	if _, err := s.Load(ctx, "acceptance"); err != nil {
		t.Fatalf("读回失败：%v", err)
	}
}

// TestQuantizeLedgerNumberIsFixedPoint 守量化结果 עצמה是不动点：
// 量化一次与量化两次结果相同，自检必然放行（否则「先量化再落链」也会被拒）。
func TestQuantizeLedgerNumberIsFixedPoint(t *testing.T) {
	for _, v := range []float64{
		10.0 / 3.0, 10.0 / 6.0, 20.0 / 3.0, 1.0 / 7.0, 97.66666666666667,
		0.30000000000000004, 1e-7, -1e-7, 1234.5678901234, 0, 1, 100,
	} {
		q := QuantizeLedgerNumber(v)
		if again := QuantizeLedgerNumber(q); again != q {
			t.Fatalf("%v 量化后应是不动点：q=%v 再量化=%v", v, q, again)
		}
		if !reversibleLedgerFloat(q) {
			t.Fatalf("%v 量化成 %v 之后仍被判成不可逆，量化与自检口径不一致", v, q)
		}
	}
}

// TestLoadDoesNotRejectHistoricUnsafeNumbers 守「读路径不自检」。
//
// 自检只在写入口跑。旧账本里已经存在的事实（这次修复之前写进去的、或别的实现写的）
// 读的时候一句都不许因为新规则报错——否则等于把「修 bug」变成「换一种方式读坏账本」。
// 这里手工构造一条带 1/3 精度值、哈希自洽的事实直接塞进状态存储，Load 必须成功；
// 同时篡改仍然会被抓（哈希校验没被放宽）。
func TestLoadDoesNotRejectHistoricUnsafeNumbers(t *testing.T) {
	m := newMem()
	srv := httptest.NewServer(m)
	t.Cleanup(srv.Close)
	s := New(dapr.New(srv.URL), "mem")
	// 关掉进程内读缓存：这条用例要读的是存储里的字节，不是上一轮读到的副本。
	s.cache = nil
	ctx := t.Context()
	if err := s.Ensure(ctx, "acceptance"); err != nil {
		t.Fatal(err)
	}

	payload := json.RawMessage(`{"items":[{"weight":3.3333333333333335}]}`)
	f := Fact{Seq: 1, At: "2026-12-18T00:00:00Z", Type: FactADEvaluationRecorded,
		Actor: "PA", PBC: "acceptance", Payload: payload}
	f.Hash = hashFact(f)
	raw, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	m.data[s.factKey("acceptance", 1, f.Hash)] = raw
	m.data[s.headKey("acceptance")], _ = json.Marshal(head{Seq: 1, Hash: f.Hash})
	m.mu.Unlock()

	facts, err := s.Load(ctx, "acceptance")
	if err != nil {
		t.Fatalf("历史事实不得因写入口的新规则读不出来：%v", err)
	}
	if len(facts) != 1 || !strings.Contains(string(facts[0].Payload), "3.3333333333333335") {
		t.Fatalf("历史事实应原样读出：%+v", facts)
	}

	// 篡改仍然会被抓：把值改掉但不动哈希。
	m.mu.Lock()
	orig := string(m.data[s.factKey("acceptance", 1, f.Hash)])
	tampered := strings.Replace(orig, "3.3333333333333335", "3.4", 1)
	if tampered == orig {
		m.mu.Unlock()
		t.Fatalf("测试自身没改到载荷：%s", orig)
	}
	m.data[s.factKey("acceptance", 1, f.Hash)] = []byte(tampered)
	m.mu.Unlock()
	if _, err := s.Load(ctx, "acceptance"); err == nil {
		t.Fatal("哈希校验不得被放宽：篡改后必须仍然报错")
	}
}

// TestEvaluationFactRoundTripsThroughRealCodec 是这次事故的端到端回归（Gitee #IL48ZS P10-b）。
//
// 场景就是上报的那条：评测记录里 weight / score 是「维度权重 / 有效项数」算出来的
// （10/3 = 3.3333333333333335），落一条 ad.evaluation.recorded 之后任何一次读账都报
// 「事实被篡改：acceptance seq=4 hash 不符」，整本单元账读不出来。
//
// 用例直接拿真实产出（domain.BuildADEvaluation）做载荷，配一个会按 6 位小数重编码数值的
// 假 sidecar（与实测行为一致）：
//   - 修复前：写入成功，Load 报「事实被篡改」——红；
//   - 修复后：写入成功，Load 成功，Weight 读回与 10/3 的误差小于 1e-6——绿。
func TestEvaluationFactRoundTripsThroughRealCodec(t *testing.T) {
	s := newLossyStore(t)
	ctx := t.Context()

	judgments := make([]domain.ADEvaluationJudgment, 0, 8)
	for _, c := range domain.ADEvaluationChecks() {
		if c.Mode != domain.ADEvaluationModeReview {
			continue
		}
		judgments = append(judgments, domain.ADEvaluationJudgment{
			CheckID: c.ID, Verdict: domain.ADEvaluationPass, Reason: "评审通过",
		})
	}
	rec := domain.BuildADEvaluation("acceptance", domain.ADContract{},
		domain.ADEvaluationBinding{ADVersion: "1.0.1", ADDigest: "ad-1"},
		domain.ADEvaluationReviewer{Seat: "PA", Signed: true}, judgments,
		domain.ADEvaluationContext{RegistryKnown: true})
	rec.ID = "EV-acceptance-1"

	// 载荷里确实存在「除不尽」的权重（分数位不是 0）——否则这条用例证明不了任何事。
	division := false
	for _, it := range rec.Items {
		if math.Abs(it.Weight-math.Round(it.Weight)) > 1e-9 {
			division = true
			break
		}
	}
	if !division {
		t.Fatalf("夹具没有产生除不尽的权重，用例失效：%+v", rec.Items[0])
	}

	if _, err := s.Append(ctx, "acceptance", FactADEvaluationRecorded, "PA", rec); err != nil {
		t.Fatalf("评测记录必须能落链：%v", err)
	}
	facts, err := s.Load(ctx, "acceptance")
	if err != nil {
		t.Fatalf("落评测之后读账必须成功（修复前这里报「事实被篡改」）：%v", err)
	}
	var got domain.ADEvaluation
	if err := json.Unmarshal(facts[len(facts)-1].Payload, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Items) != len(rec.Items) {
		t.Fatalf("逐项结论应原样读回：%d != %d", len(got.Items), len(rec.Items))
	}
	for i := range got.Items {
		if diff := math.Abs(got.Items[i].Weight - rec.Items[i].Weight); diff >= 1e-6 {
			t.Fatalf("items[%d].weight 读回误差应小于 1e-6，实际 %g（写 %v 读 %v）",
				i, diff, rec.Items[i].Weight, got.Items[i].Weight)
		}
		if diff := math.Abs(got.Items[i].Score - rec.Items[i].Score); diff >= 1e-6 {
			t.Fatalf("items[%d].score 读回误差应小于 1e-6，实际 %g", i, diff)
		}
	}
	if diff := math.Abs(got.TotalRaw - rec.TotalRaw); diff >= 1e-6 {
		t.Fatalf("totalRaw 读回误差应小于 1e-6，实际 %g（写 %v 读 %v）", diff, rec.TotalRaw, got.TotalRaw)
	}
	if got.Passed != rec.Passed {
		t.Fatalf("结论应原样读回：%v != %v", got.Passed, rec.Passed)
	}
}

// TestAppendRejectsNegativeZero 守负零：`-0` 在 JSON 里合法，但状态组件把它写成 `0`，
// 读回文本不同、哈希对不上（实测：写 `-0.0` 读回 `0`，写 `-1e-9` 读回 `-0`）。
func TestAppendRejectsNegativeZero(t *testing.T) {
	s := newLossyStore(t)
	ctx := t.Context()

	if _, err := s.Append(ctx, "acceptance", FactADEvaluationRecorded, "PA",
		map[string]any{"v": math.Copysign(0, -1)}); !errors.Is(err, ErrUnsafeNumber) {
		t.Fatalf("负零必须被写入口拒绝：%v", err)
	}
	// 量化会把 -1e-9 收敛成 +0，落链读回一致。
	if q := QuantizeLedgerNumber(-1e-9); math.Signbit(q) || q != 0 {
		t.Fatalf("量化必须把负零收敛成 +0，实际 %v（signbit=%v）", q, math.Signbit(q))
	}
}

// TestDomainAndStoreQuantizeAgree 钉住领域层与 store 的量化口径一致。
//
// 领域层（domain.EvaluationPrecision / ledgerPrecision）不依赖 store，所以量化算法
// 各留一份；一旦两边比例或负零口径漂移，评测记录就会「在领域层看着是 6 位小数、
// 到了写入口仍被判成不可逆」——这是最难查的一种不一致，用例把它钉死。
func TestDomainAndStoreQuantizeAgree(t *testing.T) {
	if domain.EvaluationPrecision != ledgerNumberScale {
		t.Fatalf("领域层与 store 的量化比例不一致：%d != %d", domain.EvaluationPrecision, ledgerNumberScale)
	}
	for _, v := range []float64{
		10.0 / 3.0, 10.0 / 6.0, 1.0 / 7.0, 97.66666666666667, 0.30000000000000004,
		-1e-9, 1e-9, 0, 1, 99.9999995, 1234.5678901234,
	} {
		q := QuantizeLedgerNumber(v)
		if !reversibleLedgerFloat(q) {
			t.Fatalf("%v 量化成 %v 之后仍被判成不可逆", v, q)
		}
		if q == 0 && math.Signbit(q) {
			t.Fatalf("%v 量化出负零，写进去会被读成 0", v)
		}
	}
}
