package pipeline

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/zhangkun/i3-composer/internal/codegen"
	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

// 结构化 AT 落账后的清单派生（Gitee #IL48ZS T7）。
//
// 这条用例盯的是「文档说一套、账本里没有」的反面：AT 正文里是什么编号，
// 清单就必须是什么编号；设计渲染出的条目只能是待验（todo），执行结论只由
// pipeline 的测试结果写入。

// atLedgerState 是够事实日志读写的内存版 Dapr 状态存储（与 wf 包测试里那份同形状）。
type atLedgerState struct {
	mu    sync.Mutex
	data  map[string][]byte
	etags map[string]int
}

func newATLedgerState() *atLedgerState {
	return &atLedgerState{data: map[string][]byte{}, etags: map[string]int{}}
}

func (f *atLedgerState) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := strings.ReplaceAll(strings.TrimPrefix(r.URL.Path, "/v1.0/state/fake/"), "%3A", ":")
	switch r.Method {
	case http.MethodGet:
		b, ok := f.data[key]
		if !ok {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.Header().Set("ETag", fmt.Sprintf("e%d", f.etags[key]))
		_, _ = w.Write(b)
	case http.MethodPost:
		var items []struct {
			Key   string          `json:"key"`
			Value json.RawMessage `json:"value"`
			Etag  string          `json:"etag"`
		}
		_ = json.NewDecoder(r.Body).Decode(&items)
		for _, it := range items {
			if it.Etag != "" && it.Etag != fmt.Sprintf("e%d", f.etags[it.Key]) && !(it.Etag == "0" && f.etags[it.Key] == 0) {
				w.WriteHeader(http.StatusConflict)
				return
			}
			f.data[it.Key] = it.Value
			f.etags[it.Key]++
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// TestAcceptancesFollowStructuredATLedger 把设计渲染出的 AT 落账，
// Acceptances 必须解析出与契约场景数一致的条目，且全为 todo。
func TestAcceptancesFollowStructuredATLedger(t *testing.T) {
	sidecar := httptest.NewServer(newATLedgerState())
	defer sidecar.Close()
	ctx := context.Background()

	log := store.New(dapr.New(sidecar.URL), "fake")
	const unit = "acceptance-unit"
	if err := log.Ensure(ctx, unit); err != nil {
		t.Fatal(err)
	}
	c := domain.ADContract{
		SchemaVersion: domain.ADContractSchemaVersion,
		ExtractedFrom: "1.0.3",
		Requirements:  []domain.ADRequirement{{ID: "REQ-001", Title: "承包商提交完工申请"}},
		Actors:        []domain.ADActor{{ID: "ACT-001", Name: "承包商"}},
		UseCases: []domain.ADUseCase{
			{ID: "UC-001", Name: "提交并验收", ActorIDs: []string{"ACT-001"}, RequirementIDs: []string{"REQ-001"}},
		},
		AcceptanceScenarios: []domain.ADAcceptanceScenario{
			{ID: "AT-001", Name: "提交成功", Given: "已完工", When: "提交", Then: "生成验收单",
				UseCaseID: "UC-001", RequirementIDs: []string{"REQ-001"}},
			{ID: "AT-002", Name: "重复提交", Given: "已提交一次", When: "再次提交", Then: "只入账一次",
				UseCaseID: "UC-001", RequirementIDs: []string{"REQ-001"}},
			{ID: "AT-003", Name: "驳回后重提", Given: "已被驳回", When: "再次提交", Then: "回到待验收",
				UseCaseID: "UC-001", RequirementIDs: []string{"REQ-001"}},
		},
	}
	md, issues := domain.RenderATFromDesign(c)
	if len(issues) != 0 {
		t.Fatalf("这份设计按确定性判据不该有缺口：%+v", issues)
	}
	if _, err := log.Append(ctx, unit, store.FactArtifactDrafted, "x-qa", domain.Version{
		T: domain.AT, V: "1.0.1", At: "12-18 10:00", By: "x-qa", Source: "生成", St: domain.StDraft, MD: md,
	}); err != nil {
		t.Fatal(err)
	}

	pipe := newTestPipeline(t)
	pipe.Log = log
	// DeliveryChecksFromAT 是交付侧真正用的入口（要求正文不是脚手架占位）：
	// 设计渲染出的正文必须能被它整份读出，条数与场景数一致。
	if got := domain.DeliveryChecksFromAT(md); len(got) != len(c.AcceptanceScenarios) {
		t.Fatalf("DeliveryChecksFromAT 应读出 %d 条，实际 %d 条", len(c.AcceptanceScenarios), len(got))
	}
	items := pipe.Acceptances(ctx, wf.UnitInfo{ID: unit, Name: "验收", Kind: "pbc"}, "提交完工申请", "new")
	if len(items) != len(c.AcceptanceScenarios) {
		t.Fatalf("清单条数应等于验收场景数 %d，实际 %d：%+v", len(c.AcceptanceScenarios), len(items), items)
	}
	for i, it := range items {
		if it.ID != c.AcceptanceScenarios[i].ID {
			t.Fatalf("清单编号必须来自 AT 正文：%s vs %s", it.ID, c.AcceptanceScenarios[i].ID)
		}
		if it.ST != domain.CheckTodo {
			t.Fatalf("设计渲染出的条目只能是待验：%+v", it)
		}
	}
}

// TestAcceptancesFallBackWithoutLedger：账本里读不到 AT 时回退到生成侧口径，
// 旧行为（材料入库模板的 5 条）逐条不变——没有结构化设计的单元不能一刀切死。
func TestAcceptancesFallBackWithoutLedger(t *testing.T) {
	pipe := newTestPipeline(t)
	items := pipe.Acceptances(context.Background(),
		wf.UnitInfo{ID: "inbound", Name: "材料入库", Kind: "pbc", Profile: domain.ProfileMaterialInbound},
		"入库", "new")
	spec := codegen.Spec{UnitID: "inbound", UnitName: "材料入库", Kind: "pbc",
		Profile: domain.ProfileMaterialInbound, Title: "入库", Change: "new"}
	want := spec.Acceptance()
	if len(items) != len(want) {
		t.Fatalf("应回退到生成侧口径（%d 条），实际 %d 条：%+v", len(want), len(items), items)
	}
	for i := range want {
		if items[i].ID != want[i].ID || items[i].T != want[i].Then || items[i].ST != domain.CheckTodo {
			t.Fatalf("回退清单与生成侧不一致：%+v vs %+v", items[i], want[i])
		}
	}
}

// TestAcceptancesFollowCommittedATNotLatest 是 PR !234 复核那条判断的落点：
// 清单跟着**提交树**走，不跟「最新版」走。
//
// 账本里 1.0.1（2 条）与 1.0.2（3 条）都在，而 HEAD 提交钉的是 1.0.1：
// Acceptances 必须给 2 条。否则 Check.Commit（「这条 AC 出自哪个提交的 AT」）
// 与清单说的就不是同一版，审计之后落的那版 AT 草稿会偷偷改变提交的清单。
func TestAcceptancesFollowCommittedATNotLatest(t *testing.T) {
	ctx := context.Background()
	sidecar := httptest.NewServer(newATLedgerState())
	defer sidecar.Close()
	log := store.New(dapr.New(sidecar.URL), "fake")
	const unit = "committed-at"
	if err := log.Ensure(ctx, unit); err != nil {
		t.Fatal(err)
	}
	contract := func(ids ...string) domain.ADContract {
		c := domain.ADContract{
			SchemaVersion: domain.ADContractSchemaVersion,
			ExtractedFrom: "1.0.2",
			Requirements:  []domain.ADRequirement{{ID: "REQ-001", Title: "承包商提交完工申请"}},
			Actors:        []domain.ADActor{{ID: "ACT-001", Name: "承包商"}},
			UseCases: []domain.ADUseCase{
				{ID: "UC-001", Name: "提交并验收", ActorIDs: []string{"ACT-001"}, RequirementIDs: []string{"REQ-001"}},
			},
		}
		for _, id := range ids {
			c.AcceptanceScenarios = append(c.AcceptanceScenarios, domain.ADAcceptanceScenario{
				ID: id, Name: "场景 " + id, Given: "已完工", When: "提交", Then: "生成验收单",
				UseCaseID: "UC-001", RequirementIDs: []string{"REQ-001"},
			})
		}
		return c
	}
	md1, _ := domain.RenderATFromDesign(contract("AT-001", "AT-002"))
	md2, _ := domain.RenderATFromDesign(contract("AT-001", "AT-002", "AT-003"))
	for _, v := range []struct{ v, md string }{{"1.0.1", md1}, {"1.0.2", md2}} {
		if _, err := log.Append(ctx, unit, store.FactArtifactDrafted, "x-qa", domain.Version{
			T: domain.AT, V: v.v, At: "12-18 10:00", By: "x-qa", Source: "生成", St: domain.StDraft, MD: v.md,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := log.Append(ctx, unit, store.FactCommitCreated, "i3-pipeline", store.CommitCreated{
		Commit: domain.Commit{No: "1.0.3", Tree: domain.Tree{domain.AT: "1.0.1"}},
	}); err != nil {
		t.Fatal(err)
	}

	pipe := newTestPipeline(t)
	pipe.Log = log
	items := pipe.Acceptances(ctx, wf.UnitInfo{ID: unit, Name: "验收", Kind: "pbc"}, "提交完工申请", "new")
	if len(items) != 2 {
		t.Fatalf("清单必须跟提交树里的 AT 走（2 条），实际 %d 条：%+v", len(items), items)
	}
	for i, want := range []string{"AT-001", "AT-002"} {
		if items[i].ID != want {
			t.Fatalf("第 %d 条应是 %s，实际 %s", i, want, items[i].ID)
		}
	}
}
