package domain

import (
	"path"
	"slices"
	"strings"
)

type RepoStructureFinding struct {
	Code     string `json:"code"`
	Severity string `json:"severity"`
	Path     string `json:"path,omitempty"`
	Message  string `json:"message"`
}
type RepoDeliveryValidation struct {
	OK       bool                   `json:"ok"`
	Kind     string                 `json:"kind"`
	Checked  int                    `json:"checkedFiles"`
	Errors   []RepoStructureFinding `json:"errors"`
	Warnings []RepoStructureFinding `json:"warnings"`
}

func deliveryPath(p string) string { return path.Clean(strings.ReplaceAll(p, "\\", "/")) }

// ForbiddenDeliveryPath 同时用于校验和干净导出，防止两套规则漂移。
func ForbiddenDeliveryPath(raw string) *RepoStructureFinding {
	p := strings.ToLower(deliveryPath(raw))
	base := path.Base(p)
	f := RepoStructureFinding{"FORBIDDEN_INTERNAL_FILE", "error", raw, "交付仓不得包含内部状态、审计记录或构建产物"}
	switch {
	case base == ".env" || strings.HasSuffix(base, ".pem") || strings.HasSuffix(base, ".key"):
		f.Code = "FORBIDDEN_SECRET_FILE"
		f.Message = "交付仓不得包含密钥或环境配置"
	case strings.HasPrefix(p, "/") || p == ".." || strings.HasPrefix(p, "../"):
		f.Message = "文件路径超出仓库范围"
	case strings.Contains("/"+p, "/.i3-") || strings.Contains("/"+p+"/", "/node_modules/") || strings.Contains("/"+p+"/", "/backend/target/") || (strings.Contains("/"+p, "/specs/") && base == "audit.md"):
	default:
		return nil
	}
	return &f
}

func ValidateDeliverableRepo(kind UnitKind, files []string) RepoDeliveryValidation {
	v := RepoDeliveryValidation{Kind: string(kind), Checked: len(files), Errors: []RepoStructureFinding{}, Warnings: []RepoStructureFinding{}}
	seen := map[string]bool{}
	paths := slices.Clone(files)
	slices.Sort(paths)
	for _, raw := range paths {
		if f := ForbiddenDeliveryPath(raw); f != nil {
			v.Errors = append(v.Errors, *f)
			continue
		}
		p := deliveryPath(raw)
		seen[p] = true
		for d := path.Dir(p); d != "."; d = path.Dir(d) {
			seen[d+"/"] = true
		}
		if strings.HasSuffix(raw, "/") {
			seen[p+"/"] = true
		}
	}
	if kind == KindPBC {
		require := func(ok bool, code, msg string) {
			if !ok {
				v.Errors = append(v.Errors, RepoStructureFinding{Code: code, Severity: "error", Message: msg})
			}
		}
		require(seen["Dockerfile"] || seen["deploy/docker/Dockerfile"], "MISSING_DOCKERFILE", "缺少 Dockerfile")
		require(seen["compose.yaml"] || seen["docker-compose.yml"] || seen["deploy/kubernetes/"] || seen["helm/"], "MISSING_DEPLOY_SPEC", "缺少独立部署编排")
		// 仅凭路径识别后端与数据库声明，不推断清单正文。
		if seen["backend/"] || seen["database/"] || seen["db/"] || seen["database.yaml"] || seen["db.yaml"] || seen["schema.sql"] {
			require(seen["database/migrations/"] || seen["backend/src/main/resources/db/migration/"], "MISSING_MIGRATIONS", "缺少数据库迁移目录")
		}
		if !seen["capability-manifest.yaml"] {
			if seen["pbc.yaml"] {
				v.Warnings = append(v.Warnings, RepoStructureFinding{"LEGACY_PBC_YAML", "warning", "pbc.yaml", "建议升级到 capability-manifest.yaml"})
			} else {
				require(false, "MISSING_MANIFEST", "缺少能力契约 capability-manifest.yaml")
			}
		}
		require(seen["README.md"], "MISSING_README", "缺少 README.md")
		require(seen["docs/"], "MISSING_DOCS", "缺少 docs/ 文档")
	}
	v.OK = len(v.Errors) == 0
	return v
}
