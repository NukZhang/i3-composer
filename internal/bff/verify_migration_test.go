package bff

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

func TestMigrationVerifyGateAndTagBlock(t *testing.T) {
	for _, tc := range []struct{ name, sql, status string }{
		{"seed", "SELECT 'demo_user';", "failed"},
		{"destructive", "TRUNCATE TABLE biz;", "failed"},
		{"strict", "SELECT 1;", "unknown"},
		{"upgrade", "ALTER TABLE biz ADD COLUMN memo TEXT;", "passed"},
		{"loss", "DELETE FROM biz;", "failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "strict" {
				t.Setenv("BACKLOG_RUN_DOCKER_SOCKET", "")
				t.Setenv("I3_GATE_MIGRATION_STRICT", "1")
			}
			if (tc.name == "upgrade" || tc.name == "loss") && os.Getenv("I3_TEST_MIGRATION") != "1" {
				t.Skip("需本地 Docker")
			}
			h := newHarness(t)
			registerUnit(t, h.st, "fee")
			appendFact := func(kind string, payload any) {
				t.Helper()
				if _, err := h.st.Append(t.Context(), "fee", kind, "x-qa", payload); err != nil {
					t.Fatal(err)
				}
			}
			for _, no := range []string{"1.0.1", "1.0.2"} {
				tree := domain.Tree{}
				for _, kind := range domain.Order {
					tree[kind] = no
					ver := domain.Version{T: kind, V: no, St: domain.StAccepted}
					if kind == domain.Code {
						ver.Files = map[string]string{"database/migrations/common/V001__business.sql": "CREATE TABLE biz(id INT PRIMARY KEY);"}
						if no == "1.0.2" {
							ver.Files["database/migrations/common/V002__delta.sql"] = tc.sql
						}
					}
					appendFact(store.FactArtifactDrafted, ver)
				}
				head := domain.Commit{No: no, Tree: tree, TreeSHA: domain.TreeSHA(tree), Digest: "sha256:seed"}
				if no == "1.0.1" {
					head.Tag = "v1"
				}
				appendFact(store.FactCommitCreated, store.CommitCreated{Commit: head, Checks: []domain.Check{{ID: "AC-1", N: "可查询", ST: domain.CheckPass}}})
			}
			appendFact(store.FactTestRun, store.TestResult{Commit: "1.0.2", Pass: 1, Total: 1})
			const url = "/api/units/fee/verify/migration"
			resp, out := h.do(t, "POST", url, map[string]string{"dialect": "postgres", "baselineTag": "v1"}, RoleSA)
			if resp.StatusCode != 202 {
				t.Fatal(resp.StatusCode, out)
			}
			deadline := time.Now().Add(310 * time.Second)
			for {
				resp, out = h.do(t, "GET", url, nil, RoleSA)
				if resp.StatusCode != 200 || time.Now().After(deadline) {
					t.Fatal(resp.StatusCode, out)
				}
				if out["running"] == false {
					break
				}
				time.Sleep(100 * time.Millisecond)
			}
			result, ok := out["result"].(map[string]any)
			if !ok || result["status"] != tc.status {
				t.Fatal(out)
			}
			v, err := store.Project("fee", mustLoad(t, h.st))
			if err != nil {
				t.Fatal(err)
			}
			gate, ok := migrationGate(v)
			if !ok || gate.OK != (tc.status == "passed") || gate.Unknown != (tc.status == "unknown") || !strings.Contains(buildVerifyAIEvidencePack(v, "1.0.2"), "verify_baseline") {
				t.Fatal(gate)
			}
			resp, out = h.do(t, "POST", "/api/units/fee/tag", nil, RoleSA)
			if tc.status == "passed" {
				if resp.StatusCode != 201 {
					t.Fatal(out)
				}
			} else if resp.StatusCode != 400 || !strings.Contains(fmt.Sprint(out), "双库迁移") {
				t.Fatal(resp.StatusCode, out)
			}
		})
	}
}
