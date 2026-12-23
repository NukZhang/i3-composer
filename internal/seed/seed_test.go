package seed

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

type memState struct {
	mu    sync.Mutex
	data  map[string][]byte
	etags map[string]int
}

func newSeedStore(t *testing.T) *store.Store {
	t.Helper()
	m := &memState{data: map[string][]byte{}, etags: map[string]int{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		defer m.mu.Unlock()
		if r.Method == http.MethodGet {
			key := strings.TrimPrefix(r.URL.Path, "/v1.0/state/mem/")
			key = strings.ReplaceAll(key, "%3A", ":")
			b, ok := m.data[key]
			if !ok {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			w.Header().Set("ETag", strconv.Itoa(m.etags[key]))
			_, _ = w.Write(b)
			return
		}
		if r.Method == http.MethodPost {
			var items []struct {
				Key   string          `json:"key"`
				Value json.RawMessage `json:"value"`
				Etag  string          `json:"etag"`
			}
			if err := json.NewDecoder(r.Body).Decode(&items); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			for _, it := range items {
				cur := m.etags[it.Key]
				if it.Etag != "" {
					if cur == 0 && it.Etag == "0" {
						// first-write-wins 创建游标
					} else if strconv.Itoa(cur) != it.Etag {
						w.WriteHeader(http.StatusConflict)
						return
					}
				}
				m.data[it.Key] = append([]byte(nil), it.Value...)
				m.etags[it.Key] = cur + 1
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.WriteHeader(http.StatusMethodNotAllowed)
	}))
	t.Cleanup(srv.Close)
	return store.New(dapr.New(srv.URL), "mem")
}

func TestAgentsIncludesSevenPlatformWorkersAndReviewer(t *testing.T) {
	as, err := Agents()
	if err != nil {
		t.Fatalf("Agents() 失败：%v", err)
	}
	if len(as) != 9 {
		t.Fatalf("期望 9 名数字员工（7 平台员工 + 2 产物），实际 %d", len(as))
	}
	byID := map[string]domain.Agent{}
	platformCount := 0
	for _, a := range as {
		byID[a.ID] = a
		if !a.Product {
			platformCount++
		}
	}
	if platformCount != 7 {
		t.Fatalf("期望 7 名平台员工，实际 %d", platformCount)
	}
	for _, id := range domain.PlatformWorkerIDs {
		a, ok := byID[id]
		if !ok {
			t.Fatalf("缺少平台员工 %s", id)
		}
		if a.Product {
			t.Fatalf("平台员工 %s 不应标记 product=true", id)
		}
		if a.Flow == nil {
			t.Fatalf("平台员工 %s 缺少编排定义", id)
		}
		if err := a.Flow.Valid(); err != nil {
			t.Fatalf("平台员工 %s 编排非法：%v", id, err)
		}
		if outside := a.Flow.ToolsOutside(a.Tools); len(outside) > 0 {
			t.Fatalf("平台员工 %s 存在白名单外工具：%v", id, outside)
		}
	}
	rev := byID["x-reviewer"]
	if rev.Name != "X-代码评审官" || rev.Spe != "独立审码、架构合规与数据持久化红线把关" {
		t.Fatalf("x-reviewer 元数据不符：name=%q spe=%q", rev.Name, rev.Spe)
	}
}

func TestSeedAgentsIdempotentBackfillOnLegacyLedger(t *testing.T) {
	ctx := t.Context()
	log := newSeedStore(t)
	if err := log.Ensure(ctx, "agents"); err != nil {
		t.Fatal(err)
	}
	as, err := Agents()
	if err != nil {
		t.Fatal(err)
	}
	// 模拟老环境（仅有旧版 5 名平台员工 + 2 个产物，缺少 x-reviewer 与 x-architect）。
	for _, a := range as {
		if _, retro := retroSeededWorkerPrefix[a.ID]; retro {
			continue
		}
		if _, err := log.AppendOp(ctx, "agents", "seed/v26/agent/"+a.ID, store.FactAgentDefined, ActorSeed, a); err != nil {
			t.Fatal(err)
		}
		if _, err := log.AppendOp(ctx, "agents", "seed/v26/agent/"+a.ID+"/built", store.FactAgentBuilt, ActorSeed,
			map[string]any{"agentId": a.ID, "ver": a.Ver, "digest": a.Digest}); err != nil {
			t.Fatal(err)
		}
	}

	// 第一次执行 seedAgents：应自动幂等补种 x-reviewer 与 x-architect。
	if err := seedAgents(ctx, log); err != nil {
		t.Fatalf("老账本补种失败：%v", err)
	}
	facts1, err := log.Load(ctx, "agents")
	if err != nil {
		t.Fatal(err)
	}
	av, err := store.ProjectAgents(facts1)
	if err != nil {
		t.Fatal(err)
	}
	rev := av.Agents["x-reviewer"]
	if rev == nil || rev.Name != "X-代码评审官" || rev.BuiltDigest == "" || rev.BuiltDigest != rev.Digest {
		t.Fatalf("x-reviewer 补种投影不完整：%+v", rev)
	}
	arch := av.Agents["x-architect"]
	if arch == nil || arch.Name != "X-系统架构师" || arch.BuiltDigest == "" || arch.BuiltDigest != arch.Digest {
		t.Fatalf("x-architect 补种投影不完整：%+v", arch)
	}
	for _, want := range []string{"seed/v27/agent/x-reviewer", "seed/v28/agent/x-architect"} {
		foundOp := false
		for _, f := range facts1 {
			if f.OpID == want && f.Type == store.FactAgentDefined {
				foundOp = true
			}
		}
		if !foundOp {
			t.Fatalf("补种事实应使用确定性 OpID %s", want)
		}
	}

	// 再次执行 seedAgents：必须严格幂等（不新增任何事实）。
	if err := seedAgents(ctx, log); err != nil {
		t.Fatalf("重复 seedAgents 失败：%v", err)
	}
	facts2, err := log.Load(ctx, "agents")
	if err != nil {
		t.Fatal(err)
	}
	if len(facts2) != len(facts1) {
		t.Fatalf("重复执行 seedAgents 不应追加事实：before=%d after=%d", len(facts1), len(facts2))
	}

	// 追加超过 findOp 64 条回溯窗口的业务事实后再次重启，仍不得重复补种。
	for i := 0; i < 70; i++ {
		if _, err := log.Append(ctx, "agents", store.FactAgentBaseline, "DA", map[string]any{
			"agentId": "x-fe", "runId": "exp-0211",
		}); err != nil {
			t.Fatal(err)
		}
	}
	beforeRestart, err := log.Load(ctx, "agents")
	if err != nil {
		t.Fatal(err)
	}
	if err := seedAgents(ctx, log); err != nil {
		t.Fatalf("长账本重启 seedAgents 失败：%v", err)
	}
	afterRestart, err := log.Load(ctx, "agents")
	if err != nil {
		t.Fatal(err)
	}
	if len(afterRestart) != len(beforeRestart) {
		t.Fatalf("长账本重启后不应重复追加 seed 事实：before=%d after=%d", len(beforeRestart), len(afterRestart))
	}
}

func TestArchitectSeedMatchesSkillConstants(t *testing.T) {
	as, err := Agents()
	if err != nil {
		t.Fatalf("Agents() 失败：%v", err)
	}
	var arch *domain.Agent
	for i := range as {
		if as[i].ID == "x-architect" {
			arch = &as[i]
			break
		}
	}
	if arch == nil {
		t.Fatal("缺少 x-architect 种子配置")
	}
	for _, want := range []string{domain.ArchitectSkillVersion, domain.ArchitectSkillDigest, domain.ADDesignSpecVersion} {
		if !strings.Contains(arch.Prompt, want) {
			t.Fatalf("x-architect prompt 缺少 %q：%s", want, arch.Prompt)
		}
	}
	foundNode := false
	for _, n := range arch.Flow.Nodes {
		if n.ID != "n4" {
			continue
		}
		foundNode = true
		if got, _ := n.Cfg["skillVersion"].(string); got != domain.ArchitectSkillVersion {
			t.Fatalf("x-architect n4 skillVersion=%q，应为 %q", got, domain.ArchitectSkillVersion)
		}
		if got, _ := n.Cfg["skillDigest"].(string); got != domain.ArchitectSkillDigest {
			t.Fatalf("x-architect n4 skillDigest=%q，应为 %q", got, domain.ArchitectSkillDigest)
		}
	}
	if !foundNode {
		t.Fatal("x-architect 编排缺少 n4 节点")
	}
}
