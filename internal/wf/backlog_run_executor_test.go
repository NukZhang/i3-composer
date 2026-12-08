package wf

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// executorState 是只用事实日志读写的内存版 Dapr state store。
// 与 delivery_chain_test.go 的 fakeState 同构，但不依赖它所在的 wf_test 包：
// 这里要断言的是「写进账本的正文」，用本包内的最小假件更方便。
type executorState struct {
	mu    sync.Mutex
	data  map[string][]byte
	etags map[string]int
}

func newExecutorState() *executorState {
	return &executorState{data: map[string][]byte{}, etags: map[string]int{}}
}

func (f *executorState) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := strings.ReplaceAll(strings.TrimPrefix(r.URL.Path, "/v1.0/state/fake/"), "%3A", ":")
	switch {
	case r.Method == http.MethodGet:
		b, ok := f.data[key]
		if !ok {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.Header().Set("ETag", fmt.Sprintf("e%d", f.etags[key]))
		_, _ = w.Write(b)
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/transaction"):
		var tx struct {
			Operations []struct {
				Request struct {
					Key   string          `json:"key"`
					Value json.RawMessage `json:"value"`
					ETag  string          `json:"etag"`
				} `json:"request"`
			} `json:"operations"`
		}
		if err := json.NewDecoder(r.Body).Decode(&tx); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		for _, op := range tx.Operations {
			item := op.Request
			if item.ETag != "" && item.ETag != fmt.Sprintf("e%d", f.etags[item.Key]) {
				w.WriteHeader(http.StatusConflict)
				return
			}
			f.data[item.Key] = item.Value
			f.etags[item.Key]++
		}
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodPost:
		var items []struct {
			Key   string          `json:"key"`
			Value json.RawMessage `json:"value"`
			Etag  string          `json:"etag"`
		}
		if err := json.NewDecoder(r.Body).Decode(&items); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		for _, item := range items {
			f.data[item.Key] = item.Value
			f.etags[item.Key]++
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// TestBacklogExecutorFlowsThroughStageFacts 断言写入侧把执行者填进账本：
// 节点事实的 executor 与 actor（发起角色 DA）分开，读端重放后能回答「谁在干」。
func TestBacklogExecutorFlowsThroughStageFacts(t *testing.T) {
	sidecar := httptest.NewServer(newExecutorState())
	t.Cleanup(sidecar.Close)
	ctx := t.Context()
	log := store.New(dapr.New(sidecar.URL), "fake")
	const unit, project = "fee", "p-project"
	if _, err := log.Shared().Append(ctx, store.UnitsLog, store.FactUnitCreated, "PA",
		store.Unit{ID: unit, Proj: project, Kind: domain.KindPBC.String()}); err != nil {
		t.Fatal(err)
	}
	reserved, err := log.Append(ctx, unit, store.FactBacklogRunRequested, "PA", store.BacklogRunReservation{
		BacklogRunRequest: store.BacklogRunRequest{
			ID: "run-executor", UnitID: unit, ProjectID: project,
		},
		Contract: &domain.BacklogRunContract{},
	})
	if err != nil {
		t.Fatal(err)
	}
	// 活动只按「账本已凭过的预约」判这一轮，凭据落在登记那本账上。
	if _, err := log.Shared().Append(ctx, store.UnitsLog, store.FactBacklogRunGuard, "PA",
		store.AppendProof{Ledger: log.Ledger(unit), Seq: reserved.Seq, Hash: reserved.Hash}); err != nil {
		t.Fatal(err)
	}
	in := BacklogRunInput{ID: "run-executor", UnitID: unit, ProjectID: project}

	// 生成器与工作区存储只写这一份文件，检查器直接判失败：这样链路停在检查节点，
	// 刚好覆盖 backlog.run.started（推到 generate）与第一条 stage 事实（check）两处写入。
	files := map[string]string{"go.mod": "module i3/specservice"}
	activities := &Activities{D: Deps{
		Log:                  log,
		GenBacklogCode:       func(domain.BacklogRunContract) (map[string]string, error) { return files, nil },
		SaveBacklogWorkspace: func(map[string]string) (string, error) { return "workspace-digest", nil },
		LoadBacklogWorkspace: func(string) (map[string]string, error) { return files, nil },
		BacklogCodeVersion:   "generator-version",
		CheckBacklogSource: func(context.Context, string, map[string]string) []store.BacklogSourceCheck {
			return []store.BacklogSourceCheck{{Command: "list", Error: "源码检查未通过"}}
		},
	}}
	result, err := activities.executeBacklogRun(ctx, in)
	if err != nil {
		t.Fatalf("活动应停在检查节点而不是报错：%+v %v", result, err)
	}
	if result.Stage != "check" || result.Error == "" {
		t.Fatalf("链条没有停在检查节点：%+v", result)
	}

	facts, err := log.Load(ctx, unit)
	if err != nil {
		t.Fatal(err)
	}
	registryFacts, _, err := log.RegistryFacts(ctx, store.UnitsLog)
	if err != nil {
		t.Fatal(err)
	}
	runs, err := store.ProjectBacklogRuns(project, unit, store.UnitsLog, registryFacts, facts)
	if err != nil || len(runs) != 1 {
		t.Fatalf("执行投影失败：%+v %v", runs, err)
	}
	timeline := runs[0].Timeline()
	generate, check := timeline.Steps[1], timeline.Steps[2]
	// 谁在干：generate 的执行者只能来自 backlog.run.started，check 的来自 stage 事实。
	if generate.Executor != backlogExecutor || check.Executor != backlogExecutor {
		t.Fatalf("节点应带平台执行者 %s：%+v", backlogExecutor, timeline)
	}
	// 谁发起：actor 仍是 DA，两者不能混成一个字段。
	if generate.Actor != "DA" || check.Actor != "DA" {
		t.Fatalf("发起角色必须与执行者分开：%+v", timeline)
	}

	// 落账正文也要能直接查到 executor，旧读端只解 id/stage/state 时不受影响。
	for _, fact := range facts {
		if fact.Type != store.FactBacklogRunStarted && fact.Type != store.FactBacklogRunStage {
			continue
		}
		var record struct {
			ID       string `json:"id"`
			Executor string `json:"executor"`
		}
		if err := json.Unmarshal(fact.Payload, &record); err != nil {
			t.Fatalf("事实正文不可解析：%s %v", fact, err)
		}
		if record.ID != in.ID || record.Executor != backlogExecutor {
			t.Fatalf("%s 事实缺少执行者：%s", fact.Type, fact.Payload)
		}
	}
}
