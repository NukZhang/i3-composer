package seed

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 仅在内存组件上模拟供给方的原子领取和持久化完成记录。
// 这不能证明 Docker 卷身份或真实环境的在途断写。
type memoryLease struct {
	mu                        sync.Mutex
	target                    *store.Store
	claimed, complete, seeded bool
	revoked                   bool
}

var errDemoDenied = errors.New("无有效独占权")

func (m *memoryLease) Begin(_ context.Context, st *store.Store) (DemoStart, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if st != m.target || st.StateStore() != "mem" || m.revoked {
		return 0, errDemoDenied
	}
	if m.complete {
		return DemoRestart, nil
	}
	if m.claimed {
		return 0, errDemoDenied
	}
	m.claimed = true
	return DemoFresh, nil
}
func (m *memoryLease) Check(_ context.Context, st *store.Store) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if st != m.target || !m.claimed || m.revoked {
		return errDemoDenied
	}
	return nil
}
func (m *memoryLease) VerifyRestart(ledgers map[string][]store.Fact) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.complete || m.revoked {
		return errDemoDenied
	}
	for _, name := range PrivateDemoLedgers {
		facts, ok := ledgers[name]
		if !ok {
			return errDemoDenied
		}
		if !m.seeded && len(facts) > 0 {
			return errDemoDenied
		}
	}
	return nil
}
func (m *memoryLease) Complete(ctx context.Context, st *store.Store, seeded bool) error {
	if err := m.Check(ctx, st); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.revoked || m.complete {
		return errDemoDenied
	}
	m.complete, m.seeded = true, seeded
	return nil
}

func demoStore(t *testing.T) *store.Store {
	t.Helper()
	return store.New(newSeedStore(t).Client(), "mem", "private/")
}

// 查游标本身，以免漏掉零事实的 Ensure 写入。
func assertNoDemoWrites(t *testing.T, log *store.Store) {
	t.Helper()
	for _, s := range []*store.Store{log, log.Shared()} {
		for _, name := range []string{"units", "projects", "agents", "releases", "fee", "qa", "dun", "dunx"} {
			key := s.Prefix() + "log:" + name + ":head"
			data, etag, err := s.Client().GetState(t.Context(), s.StateStore(), key)
			if err != nil || len(data) > 0 || etag != "" {
				t.Fatalf("意外写入 %s: %v", key, err)
			}
		}
	}
}

func TestPrivateDemoRejectsUnboundStorage(t *testing.T) {
	log, other := demoStore(t), demoStore(t)
	lease := &memoryLease{target: log}
	for _, tc := range []struct {
		name  string
		st    *store.Store
		lease PrivateDemoLease
	}{
		{"无证", log, nil}, {"空前缀", log.Shared(), lease}, {"无尾斜线前缀", store.New(log.Client(), "mem", "private"), lease},
		{"双斜线前缀", store.New(log.Client(), "mem", "private//"), lease}, {"同名前缀换库", other, lease},
		{"前缀错配", store.New(log.Client(), "mem", "other/"), lease},
		{"失证", log, &memoryLease{target: log, revoked: true}},
		{"中断残留", log, &memoryLease{target: log, claimed: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := RunPrivateDemo(t.Context(), tc.st, Options{}, tc.lease, true); err == nil {
				t.Fatal("错误放行")
			}
			assertNoDemoWrites(t, tc.st)
		})
	}
	assertNoDemoWrites(t, log)
}

func TestPrivateDemoDisabledStaysEmpty(t *testing.T) {
	log := demoStore(t)
	lease := &memoryLease{target: log}
	for range 2 {
		if err := RunPrivateDemo(t.Context(), log, Options{}, lease, false); err != nil {
			t.Fatal(err)
		}
		assertNoDemoWrites(t, log)
	}
	if err := RunPrivateDemo(t.Context(), log, Options{}, lease, true); err == nil {
		t.Fatal("禁种首启后不得切换为启种")
	}
	assertNoDemoWrites(t, log)
	if !lease.complete || lease.seeded {
		t.Fatal("禁种首启必须封存")
	}
}

func TestPrivateDemoRejectsExistingData(t *testing.T) {
	for _, tc := range []struct {
		name, ledger, kind string
		payload            any
		root               bool
	}{
		{"跨项目同ID", "units", store.FactUnitCreated, store.Unit{ID: "fee", Proj: "p2", Kind: "agent"}, true},
		{"旧ticket", "units", store.FactUnitCreated, store.Unit{ID: "ticket", Proj: "p1"}, true},
		{"人工BRD", "units", store.FactBRDSaved, map[string]string{"proj": "p1", "text": "人工"}, true},
		{"旧前缀登记", "units", store.FactUnitCreated, store.Unit{ID: "qa", AgentID: "x-qa"}, false},
		{"单元历史", "fee", store.FactUnitCreated, store.Unit{ID: "fee"}, false},
		{"其他项目", "projects", store.FactProjectCreated, map[string]string{"id": "p2"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			log := demoStore(t)
			target := log
			if tc.root {
				target = log.Shared()
			}
			if _, err := target.Append(t.Context(), tc.ledger, tc.kind, "PA", tc.payload); err != nil {
				t.Fatal(err)
			}
			before, err := target.Load(t.Context(), tc.ledger)
			if err != nil {
				t.Fatal(err)
			}
			if err := RunPrivateDemo(t.Context(), log, Options{}, &memoryLease{target: log}, true); err == nil {
				t.Fatal("不得接管旧数据")
			}
			after, err := target.Load(t.Context(), tc.ledger)
			if err != nil || !reflect.DeepEqual(before, after) {
				t.Fatal("旧事实改变")
			}
			if f, err := log.Load(t.Context(), "dun"); err != nil || len(f) != 0 {
				t.Fatal("拒绝前已写入")
			}
		})
	}
}

func TestPrivateDemoDoubleStartAndInterruption(t *testing.T) {
	log := demoStore(t)
	lease := &memoryLease{target: log}
	entered, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	opts := Options{Test: func(_ context.Context, _, _ string, _ domain.UnitKind, _ map[string]string) (int, int, []string, error) {
		close(entered)
		<-release
		return 0, 0, nil, errors.New("首启中断")
	}}
	go func() { done <- RunPrivateDemo(t.Context(), log, opts, lease, true) }()
	select {
	case <-entered:
	case err := <-done:
		t.Fatalf("未到首启回调: %v", err)
	}
	err := RunPrivateDemo(t.Context(), log, Options{}, lease, true)
	close(release)
	if !errors.Is(err, errDemoDenied) {
		t.Errorf("第二个写者应被拒绝: %v", err)
	}
	if err := <-done; err == nil || lease.complete {
		t.Fatal("中断不能登记完成")
	}
	if err := RunPrivateDemo(t.Context(), log, Options{}, lease, true); !errors.Is(err, errDemoDenied) {
		t.Fatalf("中断后自动重播: %v", err)
	}
	if facts, err := log.Shared().Load(t.Context(), "units"); err != nil || len(facts) != 0 {
		t.Fatal("中断后不应暴露登记")
	}
}

func TestPrivateDemoRegistryCAS(t *testing.T) {
	log := demoStore(t).Shared()
	original, err := log.Append(t.Context(), "units", store.FactBRDSaved, "PA", map[string]string{"proj": "p2", "text": "人工"})
	if err != nil {
		t.Fatal(err)
	}
	if err := seedPrivateRegistry(t.Context(), log); !errors.Is(err, store.ErrSnapshotChanged) {
		t.Fatalf("过期首启应拒绝: %v", err)
	}
	if f, err := log.Load(t.Context(), "units"); err != nil || len(f) != 1 || f[0].Hash != original.Hash {
		t.Fatal("并发 BRD 被改写")
	}
}

func TestPrivateDemoLegacyRoutingUnchanged(t *testing.T) {
	for _, prefix := range []string{"", "legacy/"} {
		s := store.New(newSeedStore(t).Client(), "mem", prefix)
		if err := Run(t.Context(), s, Options{}); err != nil {
			t.Fatal(err)
		}
		local, err := s.Load(t.Context(), "units")
		if err != nil || len(local) != 7 {
			t.Fatalf("原有实例 %q: %d %v", prefix, len(local), err)
		}
		root, err := s.Shared().Load(t.Context(), "units")
		if err != nil || prefix == "" && !reflect.DeepEqual(root, local) || prefix != "" && len(root) != 0 {
			t.Fatalf("原有根账 %q: %d %v", prefix, len(root), err)
		}
	}
}

// 领取成功不代表后续仍然持有写权。模拟供给方在首个写步骤之前吊销。
type lostLease struct{ *memoryLease }

func (l lostLease) Check(context.Context, *store.Store) error { return errDemoDenied }

type uncertainLease struct{ *memoryLease }

func (l uncertainLease) Complete(context.Context, *store.Store, bool) error {
	return context.DeadlineExceeded
}

func TestPrivateDemoLostLeaseAndUncertainCompletion(t *testing.T) {
	log := demoStore(t)
	if err := RunPrivateDemo(t.Context(), log, Options{}, lostLease{&memoryLease{target: log}}, true); !errors.Is(err, errDemoDenied) {
		t.Fatalf("失证仍允许写入: %v", err)
	}
	assertNoDemoWrites(t, log)

	other := demoStore(t)
	lease := uncertainLease{&memoryLease{target: other}}
	if err := RunPrivateDemo(t.Context(), other, Options{}, lease, true); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("回执不明不得成功: %v", err)
	}
	before, err := other.Shared().Load(t.Context(), "units")
	if err != nil || len(before) != 7 {
		t.Fatal("未抵达完成回执阶段")
	}
	if err := RunPrivateDemo(t.Context(), other, Options{}, lease, true); !errors.Is(err, errDemoDenied) {
		t.Fatalf("不应自动重播: %v", err)
	}
	after, err := other.Shared().Load(t.Context(), "units")
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatal("回执不明后重复初始化")
	}
}

func TestPrivateDemoSeparateRootAndVolumeReplacement(t *testing.T) {
	private, common := demoStore(t), demoStore(t)
	lease := &memoryLease{target: private}
	if err := RunPrivateDemo(t.Context(), private, Options{}, lease, true); err != nil {
		t.Fatal(err)
	}
	// 相同前缀、名称和空读不代表同代。之前完成的凭据不可用于另一个后端。
	if err := RunPrivateDemo(t.Context(), common, Options{}, lease, true); !errors.Is(err, errDemoDenied) {
		t.Fatalf("换卷未拒绝: %v", err)
	}
	assertNoDemoWrites(t, common)
}

func TestPrivateDemoDisabledRejectsDirtyLedgers(t *testing.T) {
	for _, tc := range []struct {
		name, ledger, kind string
		payload            any
		root               bool
	}{
		{"残余Agent", "agents", store.FactAgentDefined, domain.Agent{ID: "x-fe", Name: "旧员工"}, false},
		{"残余单元", "fee", store.FactPBCCreated, map[string]string{"name": "旧收费"}, false},
		{"残余发布", "releases", store.FactReleaseBatch, map[string]string{"id": "b1"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			log := demoStore(t)
			target := log
			if tc.root {
				target = log.Shared()
			}
			if _, err := target.Append(t.Context(), tc.ledger, tc.kind, "PA", tc.payload); err != nil {
				t.Fatal(err)
			}
			lease := &memoryLease{target: log}
			if err := RunPrivateDemo(t.Context(), log, Options{}, lease, false); err == nil {
				t.Fatalf("禁种首启不应接管已有 %s 数据", tc.ledger)
			}
			if lease.complete {
				t.Fatal("拒绝后不得封存")
			}
		})
	}
}

func TestPrivateDemoTestSkippedLeavesNoFakeTestFacts(t *testing.T) {
	log := demoStore(t)
	lease := &memoryLease{target: log}
	var buildCalls, agentTestCalls int
	opts := Options{
		Build: func(_ context.Context, pbc, _ string, kind domain.UnitKind, _ map[string]string) (string, bool, error) {
			buildCalls++
			return "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", kind != domain.KindAgent, nil
		},
		Test: func(_ context.Context, _ string, _ string, kind domain.UnitKind, _ map[string]string) (int, int, []string, error) {
			if kind != domain.KindAgent {
				return 0, 0, nil, ErrTestSkipped
			}
			agentTestCalls++
			return 6, 6, nil, nil
		},
	}
	if err := RunPrivateDemo(t.Context(), log, opts, lease, true); err != nil {
		t.Fatalf("跳过 PBC 沙箱测试时首启应成功：%v", err)
	}
	if buildCalls != 4 || agentTestCalls != 2 {
		t.Fatalf("构建/Agent校验次数不符：build=%d agentTest=%d", buildCalls, agentTestCalls)
	}
	for _, pbc := range []string{"fee", "dun"} {
		facts, err := log.Load(t.Context(), pbc)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range facts {
			if f.Type == store.FactTestRun {
				t.Fatalf("%s 跳过沙箱测试时不应伪造 test.run 事实", pbc)
			}
		}
		if !store.HasOp(facts, "seed/"+pbc+"/baseline/build") {
			t.Fatalf("%s 应保留真实构建事实", pbc)
		}
	}
}
