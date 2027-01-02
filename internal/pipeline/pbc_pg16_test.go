package pipeline

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/codegen"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/wf"
)

func TestPBCPG16Generation(t *testing.T) {
	t.Setenv("I3_PBC_SKILL_DIR", "../../.agents/skills/i3-pbc")
	raw, err := os.ReadFile("../../.agents/skills/i3-pbc/examples/suppliers.json")
	if err != nil {
		t.Fatal(err)
	}
	ad := &domain.ADContract{Datastores: []domain.ADDatastore{{Kind: "PG16", OwnerPBCID: "vendor"}}, Tables: []domain.ADTable{{
		Name: "biz_suppliers", PBCID: "vendor",
		Columns:     []domain.ADColumn{{Name: "deleted_at", Type: "timestamptz"}, {Name: "start_at", Type: "timestamptz"}, {Name: "end_at", Type: "timestamptz"}},
		Indexes:     []domain.ADIndex{{Name: "uq_active", Unique: true, Columns: []string{"f_name"}, Where: "deleted_at IS NULL"}},
		Constraints: []domain.ADConstraint{{Kind: "exclude", Name: "excl_time", Columns: []string{"scope_key"}, Range: []string{"start_at", "end_at"}}, {Kind: "check", Name: "chk_rating", Expression: "f_rating >= 1"}},
	}}}
	in := wf.GenerationInput{Unit: wf.UnitInfo{ID: "vendor"}, Story: &wf.StoryGenerationInput{ID: "SUP-001"}, ADContract: ad}
	src := codegen.JavaListSources{Story: "SUP-001", Data: []string{"biz_suppliers"}, AD: "GET /api/suppliers\nPOST /api/suppliers", PRD: "供应商名称 评级", Prototype: "<main>供应商名称 评级</main>"}
	files, err := generatePBC(t.Context(), in, src, raw, true)
	if err != nil {
		t.Fatal(err)
	}
	for path, expected := range map[string][]string{
		"pbc.yaml": {"provider: postgresql16", "access: mybatis-plus", "ginloop-security-v1"},
		"database/migrations/postgresql/V004__pg_constraints.sql": {"WHERE deleted_at IS NULL", "EXCLUDE USING gist", "CHECK (f_rating >= 1)"},
		"backend/src/main/resources/application.yml":              {"GINLOOP_TRUST_GATEWAY_HEADERS:false", "PBC_JDBC_URL"},
		"backend/src/test/java/pbc/SecurityContextTest.java":      {"trustedGateway", "X-Tenant-Id", "X-User-Roles"},
		"backend/src/test/java/pbc/SupplierTest.java":             {"ignoresForgedGatewayHeaders"},
		"backend/src/test/java/pbc/PostgresMigrationTest.java":    {"PBC_PG_TEST_JDBC_URL"},
	} {
		for _, want := range expected {
			if !strings.Contains(files[path], want) {
				t.Errorf("%s 缺少 %s", path, want)
			}
		}
	}
	ad.Datastores[0].OwnerPBCID = "other"
	got, err := v4SpecFromInput(in, "biz_suppliers", raw)
	if err != nil || string(got) != string(raw) {
		t.Fatal("不应采纳其他单元的数据源", err)
	}
}

func TestPBCPG16Jar(t *testing.T) {
	p := &Pipeline{Store: artifacts.New(t.TempDir())}
	path := filepath.Join(t.TempDir(), "app.jar")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	jar := zip.NewWriter(f)
	w, err := jar.Create("BOOT-INF/classes/pbc.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = w.Write([]byte("persistence: {provider: postgresql16}")); err != nil {
		t.Fatal(err)
	}
	if err = jar.Close(); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	for _, trust := range []string{"true", "false"} {
		for _, url := range []string{"", "jdbc:postgresql://db/pbc"} {
			cmd, err := p.buildJavaJarCommand("java", path, "vendor", "verify", []string{"PBC_JDBC_URL=" + url, "GINLOOP_TRUST_GATEWAY_HEADERS=" + trust})
			if err != nil {
				t.Fatal(err)
			}
			want := url
			if want == "" {
				wantDir, dirErr := p.specDataDir("vendor", "verify")
				if dirErr != nil {
					t.Fatal(dirErr)
				}
				want = "jdbc:h2:file:" + filepath.ToSlash(filepath.Join(wantDir, "h2", "app")) + ";MODE=PostgreSQL;DATABASE_TO_LOWER=TRUE;AUTO_SERVER=FALSE"
				if envValue(cmd.Env, "SPRING_FLYWAY_LOCATIONS") != "classpath:db/migration/common" {
					t.Fatal("H2 不能加载 PG 约束")
				}
			}
			if envValue(cmd.Env, "SPRING_DATASOURCE_URL") != want || envValue(cmd.Env, "GINLOOP_TRUST_GATEWAY_HEADERS") != trust {
				t.Fatal("配置未正确透传")
			}
		}
	}
}

func TestPBCPG16Diagnostics(t *testing.T) {
	t.Setenv("PBC_PG_TEST_JDBC_URL", "jdbc:postgresql://example.invalid/private")
	t.Setenv("DM_PASSWORD", "synthetic-secret-value")
	got := javaDiagnostics("Flyway jdbc:postgresql://example.invalid/private synthetic-secret-value password=other-value")
	for _, s := range []string{"example.invalid", "synthetic-secret", "other-value"} {
		if strings.Contains(got, s) {
			t.Fatal("连接参数进入构建诊断")
		}
	}
}
