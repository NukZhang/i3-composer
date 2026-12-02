package store

import (
	"testing"
)

// 隔离实例里单元登记落在主账本上（服务侧 seed、项目创建、单元创建都经 Shared 写 units），
// 本账里的种子与 BRD 只是交付事实。读登记必须读主账本那一本：
// 以前先读本账、本账非空就停，种子那几条 brd 被当成登记，本实例刚登记的单元反而漏掉
// （#161 验收第 1 条）。名字要报 units（不带前缀）：凭据按这个名字落在主账本上。
func TestRegistryFactsReadsSharedLedger(t *testing.T) {
	base := newStore(t)
	root := base.Shared()
	if _, err := root.Append(t.Context(), UnitsLog, FactPBCCreated, "PA", map[string]string{"id": "own-unit"}); err != nil {
		t.Fatalf("写主账本登记：%v", err)
	}
	isolated := New(base.c, base.state, "selftest/")
	// 本账里只有种子与 BRD：它们不是登记。
	if _, err := isolated.Append(t.Context(), UnitsLog, FactBRDSaved, "seed", map[string]string{"proj": ""}); err != nil {
		t.Fatal(err)
	}
	facts, ledger, err := isolated.RegistryFacts(t.Context(), UnitsLog)
	if err != nil {
		t.Fatal(err)
	}
	if ledger != UnitsLog {
		t.Fatalf("凭据账本名应为主账本上的 %q，实际 %q", UnitsLog, ledger)
	}
	if len(facts) != 1 || string(facts[0].Payload) != `{"id":"own-unit"}` {
		t.Fatalf("应读主账本的登记，实际 %d 条：%+v", len(facts), facts)
	}
}

// 两本账都没有登记时，名字仍要落在主账本上：凭据按这个名字写，之后登记写进主账本才对得上。
func TestRegistryFactsEmptyRegistryUsesRootName(t *testing.T) {
	base := newStore(t)
	isolated := New(base.c, base.state, "selftest/")
	facts, ledger, err := isolated.RegistryFacts(t.Context(), UnitsLog)
	if err != nil || len(facts) != 0 {
		t.Fatalf("两本账都没有登记时应为空：%v %d", err, len(facts))
	}
	if ledger != UnitsLog {
		t.Fatalf("空登记时凭据账本名应为 %q，实际 %q", UnitsLog, ledger)
	}
}

// 不带前缀的账本（生产、工作流活动拿到的服务账本）读的就是它自己。
func TestRegistryFactsUnprefixedReadsItself(t *testing.T) {
	base := newStore(t)
	if _, err := base.Append(t.Context(), UnitsLog, FactPBCCreated, "PA", map[string]string{"id": "u1"}); err != nil {
		t.Fatal(err)
	}
	facts, ledger, err := base.RegistryFacts(t.Context(), UnitsLog)
	if err != nil || ledger != UnitsLog || len(facts) != 1 {
		t.Fatalf("不带前缀的账本应读自己：%v ledger=%q facts=%d", err, ledger, len(facts))
	}
}
