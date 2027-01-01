package pipeline

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

func sampleMigration(dialect, delta string) MigrationRequest {
	base := "CREATE TABLE biz(id INT PRIMARY KEY, amount INT NOT NULL CHECK(amount>0));"
	if dialect == "postgres" {
		base += "CREATE EXTENSION btree_gist; CREATE UNIQUE INDEX partial ON biz(amount) WHERE amount>0; ALTER TABLE biz ADD CONSTRAINT ex EXCLUDE USING gist(id WITH =);"
	}
	name := migrationRoot + "common/V001__business.sql"
	return MigrationRequest{Commit: "2", BaselineTag: "v1", BaselineCommit: "1", Dialect: dialect, Baseline: map[string]string{name: base}, Files: map[string]string{name: base, migrationRoot + "common/V002__delta.sql": delta}}
}
func TestMigrationSandboxReal(t *testing.T) {
	if os.Getenv("I3_TEST_MIGRATION") != "1" {
		t.Skip("需本地隔离容器")
	}
	for _, tc := range []struct{ dialect, sql, status string }{
		{"postgres", "ALTER TABLE biz ADD COLUMN memo VARCHAR(80);", "passed"},
		{"mysql", "ALTER TABLE biz ADD COLUMN memo VARCHAR(80);", "passed"},
		{"postgres", "DELETE FROM biz;", "failed"},
		{"mysql", "INSERT INTO biz VALUES(9,9);", "failed"},
	} {
		t.Run(tc.dialect+tc.status, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), 480*time.Second)
			defer cancel()
			req := sampleMigration(tc.dialect, tc.sql)
			if tc.dialect == "mysql" {
				req.Files["database/fixtures/upgrade_baseline.sql"] = "INSERT INTO biz VALUES(2,3);"
			}
			r := VerifyMigration(ctx, req)
			t.Logf("%+v pg=%+v", r, r.PGConstraints)
			if r.Status != tc.status {
				t.Fatal(r)
			}
			if tc.status == "passed" {
				if r.BaselineDB.PreservedRows != 1 || len(r.EmptyDB.History) != 2 || len(r.BaselineDB.AppliedVersions) != 1 || !r.SeedIsolation.Passed {
					t.Fatal(r)
				}
				if tc.dialect == "postgres" && (r.PGConstraints.PartialIndexes != 1 || r.PGConstraints.CheckConstraints != 1 || r.PGConstraints.ExclusionCount != 1) {
					t.Fatal(r.PGConstraints)
				}
			} else if tc.dialect == "postgres" && !strings.Contains(r.BaselineDB.Error, "丢失") || tc.dialect == "mysql" && len(r.SeedIsolation.LeakedTables) != 1 {
				t.Fatal(r)
			}
		})
	}
}

func TestMigrationSandbox(t *testing.T) {
	t.Setenv(backlogDockerSocket, "")
	for name, body := range map[string]string{"backend/pom.xml": "org.postgresql:postgresql", "pbc.yaml": "dialect: postgres", resourceRoot + "V1__a.sql": "create extension btree_gist"} {
		if MigrationDialect(map[string]string{name: body}) != "postgres" {
			t.Fatal(name)
		}
	}
	if MigrationDialect(map[string]string{"pbc.yaml": "persistence: {provider: postgresql16, access: mybatis-plus}", "backend/pom.xml": "flyway-mysql"}) != "postgres" {
		t.Fatal("V5 清单方言应优先于依赖")
	}
	if MigrationDialect(map[string]string{"pbc.yaml": "database: mysql", "backend/pom.xml": "flyway-database-postgresql"}) != "mysql" {
		t.Fatal("配置优先")
	}
	req := sampleMigration("mysql", "SELECT 1;")
	if r := VerifyMigration(t.Context(), req); r.Status != "unknown" {
		t.Fatal(r)
	}
	req.BaselineTag = ""
	if r := VerifyMigration(t.Context(), req); r.BaselineDB.Status != "initial_no_prior_tag" {
		t.Fatal(r)
	}
	for _, sql := range []string{"SELECT 'demo_user'", "DROP TABLE biz", "TRUNCATE TABLE biz", "SELECT 1"} {
		req = sampleMigration("mysql", sql)
		if sql == "SELECT 1" {
			req.Files[migrationRoot+"common/V001__business.sql"] += " "
		}
		if r := VerifyMigration(t.Context(), req); r.Status != "failed" {
			t.Fatal(r)
		}
	}
}
