package deployer

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"
)

func TestMigrationPreflight(t *testing.T) {
	for _, mode := range []string{"helm", "compose"} {
		t.Run(mode, func(t *testing.T) {
			s := jointFixture(t)
			sql := "ALTER TABLE a DROP COLUMN b;"
			for i := 0; i < 2; i++ {
				s.Units[i].Files = map[string]string{"database/migrations.lock.json": fmt.Sprintf(`{"V001__drop.sql":"%x"}`, sha256.Sum256([]byte(sql))), "database/migrations/common/V001__drop.sql": sql}
			}
			s.Units[1].MySQL = true
			f := &jointFake{fail: "validate"}
			m := MigrationPreflightRunner{Runner: f, Volume: t.TempDir()}
			record := func(ev MigrationEvidence) error { f.calls = append(f.calls, "record"); return nil }
			if _, e := m.Run(t.Context(), s, mode, record); e == nil || len(f.calls) != 1 {
				t.Fatal(e, f.calls)
			}
			ev, e := m.Run(t.Context(), s, mode, record)
			if e != nil || len(ev.Destructive) != 2 || ev.Snapshots["pbc-01"] != fmt.Sprintf("REL-01-%x", sha256.Sum256([]byte("snapshot"))) {
				t.Fatal(ev, e)
			}
			all := strings.Join(f.calls, "\n")
			start := "docker run"
			if mode == "helm" {
				start = "helm upgrade"
			}
			if !strings.Contains(all, "pg_dump --format=custom --schema=pbc_01") || !strings.Contains(all, "mysqldump --single-transaction") || strings.Index(all, start) < strings.LastIndex(all, "record") {
				t.Fatal(all)
			}
			if e = m.Restore(t.Context(), s, ev.Snapshots); e != nil {
				t.Fatal(e)
			}
			s.Units[0].Files["database/migrations/common/V001__drop.sql"] = "drift"
			if _, e = m.Run(t.Context(), s, mode, record); e == nil {
				t.Fatal("未拒绝漂移")
			}
		})
	}
}
