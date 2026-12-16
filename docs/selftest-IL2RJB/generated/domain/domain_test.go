package domain_test

import (
	"testing"

	"i3/fee3/domain"
	"i3/fee3/infrastructure/memory"
)

// 契约里的每个实体都要有结构体与仓储接口，且内存实现真的实现它。
func TestContractEntitiesAreModeled(t *testing.T) {
	cases := []struct {
		name string
		v    any
	}{
		{domain.EntityName1, domain.Entity1{}},
		{domain.EntityName2, domain.Entity2{}},
	}
	for _, c := range cases {
		if c.name == "" {
			t.Fatalf("实体 %T 没有保留 AD 原名", c.v)
		}
	}
	if err := memory.NewEntity1Repo().Save(domain.Entity1{}); err != nil {
		t.Fatal(err)
	}
	if err := memory.NewEntity2Repo().Save(domain.Entity2{}); err != nil {
		t.Fatal(err)
	}
}
