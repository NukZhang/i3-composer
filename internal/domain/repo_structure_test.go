package domain

import (
	"reflect"
	"slices"
	"testing"
)

func TestValidateDeliverableRepo(t *testing.T) {
	good := []string{"Dockerfile", "compose.yaml", "README.md", "docs/help.md", "capability-manifest.yaml", ".env.example"}
	if v := ValidateDeliverableRepo(KindPBC, good); !v.OK || len(v.Warnings) != 0 || v.Checked != len(good) {
		t.Fatal(v)
	}
	for _, p := range []string{".i3-state/tmp", ".i3-runtime/log", "pkg/.i3-artifacts/x", "specs/US-1/audit.md", "a/node_modules/file", "backend/target/main", "a\\.env", "cert.pem", "tls.key", ".env"} {
		code := "FORBIDDEN_INTERNAL_FILE"
		if slices.Contains([]string{"a\\.env", "cert.pem", "tls.key", ".env"}, p) {
			code = "FORBIDDEN_SECRET_FILE"
		}
		v := ValidateDeliverableRepo(KindAgent, []string{p})
		if v.OK || len(v.Errors) != 1 || v.Errors[0].Code != code || v.Errors[0].Path != p {
			t.Fatalf("%s: %+v", p, v)
		}
	}
	for i, code := range []string{"MISSING_DOCKERFILE", "MISSING_DEPLOY_SPEC", "MISSING_README", "MISSING_DOCS", "MISSING_MANIFEST"} {
		v := ValidateDeliverableRepo(KindPBC, slices.Delete(slices.Clone(good), i, i+1))
		if v.OK || len(v.Errors) != 1 || v.Errors[0].Code != code {
			t.Fatal(v)
		}
	}
	for _, p := range []string{"backend/app", "database.yaml", "database/schema.sql"} {
		v := ValidateDeliverableRepo(KindPBC, append(good, p))
		if v.OK || len(v.Errors) != 1 || v.Errors[0].Code != "MISSING_MIGRATIONS" {
			t.Fatal(v)
		}
	}
	for _, deploy := range []string{"docker-compose.yml", "deploy/kubernetes/service.yaml", "helm/Chart.yaml"} {
		for _, migration := range []string{"database/migrations/001.sql", "backend/src/main/resources/db/migration/V1.sql"} {
			paths := []string{"deploy/docker/Dockerfile", deploy, "pbc.yaml", "backend/app", migration, "README.md", "docs/guide.md"}
			v := ValidateDeliverableRepo(KindPBC, paths)
			if !v.OK || len(v.Warnings) != 1 || v.Warnings[0].Code != "LEGACY_PBC_YAML" {
				t.Fatal(v)
			}
		}
	}
	paths := []string{"secret.key", ".env", "node_modules/foo"}
	v := ValidateDeliverableRepo(KindPBC, paths)
	slices.Reverse(paths)
	if !reflect.DeepEqual(v, ValidateDeliverableRepo(KindPBC, paths)) {
		t.Fatal("重放不一致")
	}
}
