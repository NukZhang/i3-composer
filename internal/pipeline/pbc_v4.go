package pipeline

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/zhangkun/i3-composer/internal/codegen"
	"github.com/zhangkun/i3-composer/internal/wf"
)

const v4Fence = "```i3-pbc-v4"

// 契约随 AT 冻结。多故事共享一份 AT 时只选当前 Story，缺项不得改用其他模板。
func pbcInput(src codegen.JavaListSources, fence string) ([]byte, error) {
	var selected []byte
	blocks := strings.Split(strings.ReplaceAll(src.AT, "\r\n", "\n"), fence)
	for _, block := range blocks[1:] {
		raw, _, ok := strings.Cut(block, "\n```")
		var header struct{ Story string }
		if !ok || json.Unmarshal([]byte(raw), &header) != nil || header.Story == "" {
			return nil, fmt.Errorf("AT 的 PBC 块缺少 story 或 JSON 无效")
		}
		if header.Story != src.Story {
			continue
		}
		if selected != nil {
			return nil, fmt.Errorf("Story %s 存在重复的 PBC 契约", src.Story)
		}
		selected = []byte(raw)
	}
	return selected, nil
}

// 只采纳当前单元及当前业务表的声明，表达式由生成器按列名白名单解析。
func v4SpecFromInput(in wf.GenerationInput, table string, raw []byte) ([]byte, error) {
	var spec map[string]any
	if err := json.Unmarshal(raw, &spec); err != nil || spec == nil {
		return nil, fmt.Errorf("PBC 契约必须是对象")
	}
	isPG := func(kind string) bool {
		switch strings.ToLower(strings.TrimSpace(kind)) {
		case "postgres", "postgresql", "pg16", "postgresql16", "postgresql 16":
			return true
		}
		return false
	}
	pg := isPG(in.Unit.Profile)
	ad := in.ADContract
	if ad != nil {
		for _, ds := range ad.Datastores {
			if (ds.OwnerPBCID == "" || ds.OwnerPBCID == in.Unit.ID) && (isPG(ds.Kind) || isPG(ds.Name)) {
				pg = true
			}
		}
	}
	vendor, _ := spec["database"].(string)
	if !pg && !isPG(vendor) {
		return raw, nil
	}
	if vendor != "" && !isPG(vendor) {
		return nil, fmt.Errorf("PBC 数据库与已确认的 PostgreSQL 设计冲突")
	}
	spec["database"] = "postgresql"
	if ad == nil {
		return json.Marshal(spec)
	}
	add := func(key string, item map[string]any) error {
		items, ok := spec[key].([]any)
		if !ok && spec[key] != nil {
			return fmt.Errorf("PBC %s 需要数组", key)
		}
		for _, v := range items {
			old, _ := v.(map[string]any)
			if old["name"] == item["name"] {
				a, _ := json.Marshal(old)
				b, _ := json.Marshal(item)
				if string(a) != string(b) {
					return fmt.Errorf("PBC %s 与 AD 约束冲突", key)
				}
				return nil
			}
		}
		spec[key] = append(items, item)
		return nil
	}
	for _, t := range ad.Tables {
		if t.Name != table || (t.PBCID != "" && t.PBCID != in.Unit.ID) {
			continue
		}
		// 仅补齐约束需要的存储列，不改变 API 字段和现有列类型。
		extra, _ := spec["pgColumns"].(map[string]any)
		if extra == nil {
			extra = map[string]any{}
		}
		for _, col := range t.Columns {
			if col.Name == "tenant_id" || col.Name == "id" || col.Name == "scope_key" || col.Name == "created_at" || strings.HasPrefix(col.Name, "f_") {
				continue
			}
			typ := strings.ToLower(col.Type)
			switch typ {
			case "timestamp with time zone":
				typ = "timestamptz"
			case "timestamptz", "varchar(64)", "integer":
			default:
				continue
			}
			if old, ok := extra[col.Name]; ok && old != typ {
				return nil, fmt.Errorf("PBC 列 %s 与 AD 类型冲突", col.Name)
			}
			extra[col.Name] = typ
		}
		if len(extra) > 0 {
			spec["pgColumns"] = extra
		}
		for _, idx := range t.Indexes {
			if idx.Unique && idx.Where != "" {
				if err := add("partialUniqueIndexes", map[string]any{"name": idx.Name, "columns": idx.Columns, "where": idx.Where}); err != nil {
					return nil, err
				}
			}
		}
		for _, c := range t.Constraints {
			switch strings.ToLower(c.Kind) {
			case "check":
				if c.Expression != "" {
					if err := add("checkConstraints", map[string]any{"name": c.Name, "expression": c.Expression}); err != nil {
						return nil, err
					}
				}
			case "exclude", "exclusion":
				item := map[string]any{"name": c.Name, "columns": c.Columns, "range": c.Range}
				if c.Where != "" {
					item["where"] = c.Where
				}
				if err := add("exclusionConstraints", item); err != nil {
					return nil, err
				}
			}
		}
	}
	return json.Marshal(spec)
}

func generatePBC(ctx context.Context, in wf.GenerationInput, src codegen.JavaListSources, raw []byte, v5 bool) (map[string]string, error) {
	var spec struct {
		Story, Entity, Slug, Title string
		Fields                     [][]string
		Writers                    []string
		Cases                      []json.RawMessage
	}
	if len(raw) > 256<<10 || json.Unmarshal(raw, &spec) != nil || len(spec.Cases) == 0 || len(spec.Cases) > 100 {
		return nil, fmt.Errorf("PBC 契约字段或用例无效")
	}
	route := "/api/" + spec.Slug
	table := "biz_" + strings.ReplaceAll(spec.Slug, "-", "_")
	if !slices.ContainsFunc(src.Data, func(d string) bool { return d == table || strings.HasPrefix(d, table+".") }) {
		return nil, fmt.Errorf("PBC 表 %s 不在当前 Story 数据范围内", table)
	}
	for _, method := range []string{"GET", "POST"} {
		if method == "POST" && len(spec.Writers) == 0 {
			continue
		}
		found := false
		for _, line := range strings.Split(src.AD, "\n") {
			fields := strings.Fields(strings.ReplaceAll(line, "`", ""))
			for i, f := range fields {
				if i > 0 && f == route && fields[i-1] == method {
					found = true
				}
			}
		}
		if !found {
			return nil, fmt.Errorf("PBC 缺少 AD 声明 %s %s", method, route)
		}
		if ad := in.ADContract; ad != nil && len(ad.APIs) > 0 {
			found = false
			for _, api := range ad.APIs {
				if strings.EqualFold(api.Method, method) && api.Path == route {
					found = true
				}
			}
			if !found {
				return nil, fmt.Errorf("已确认的 AD 未包含 %s %s", method, route)
			}
		}
	}
	for _, field := range spec.Fields {
		if len(field) != 3 || !strings.Contains(src.PRD, field[1]) || !strings.Contains(src.Prototype, field[1]) {
			return nil, fmt.Errorf("PBC 列名与冻结 PRD 或原型不符，请核对 %v", field)
		}
	}
	var err error
	raw, err = v4SpecFromInput(in, table, raw)
	if err != nil {
		return nil, err
	}
	base := in.Story.BaseCode
	if len(base) > 0 {
		if v5 || strings.Contains(base["pbc.yaml"], "access: mybatis-plus") || base["docs/story-index.json"] != "" {
			return nil, fmt.Errorf("已有工程请指定 V5 增量操作，禁止全量覆盖")
		}
		if err := codegen.ValidateV4Base(base, src.Story); err != nil {
			return nil, err
		}
		// 只接受相同契约或给已有字段追加唯一性。结构变更必须先设计增量迁移。
		var old, next map[string]any
		if json.Unmarshal([]byte(base["pbc.json"]), &old) != nil || json.Unmarshal(raw, &next) != nil {
			return nil, fmt.Errorf("缺失 V4 基线契约")
		}
		if _, present := old["unique"]; !present {
			delete(next, "unique")
		}
		if !reflect.DeepEqual(old, next) {
			return nil, fmt.Errorf("V4 契约变更需要增量设计，请保留既有 API 和历史迁移")
		}
	}
	dir, err := os.MkdirTemp("", "i3-pbc-v4-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	proto := filepath.Join(dir, "prototype")
	if err := os.Mkdir(proto, 0700); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(proto, "index.html"), []byte(src.Prototype), 0600); err != nil {
		return nil, err
	}
	input, out := filepath.Join(dir, "input.json"), filepath.Join(dir, "out")
	if err := os.WriteFile(input, raw, 0600); err != nil {
		return nil, err
	}
	root, err := v4SkillRoot()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	// 仅执行镜像内的生成器及其固定检查，原型、契约和用户仓库都只能作为数据。
	generate := []string{filepath.Join(root, "scripts/generate.py"), input, out, "--prototype", proto}
	if v5 {
		generate = append(generate, "--v5")
	}
	for _, args := range [][]string{
		generate,
		{filepath.Join(out, "scripts/validate-integrations.py")},
		{filepath.Join(out, "scripts/migrations.py"), "check"},
	} {
		cmd := exec.CommandContext(ctx, "python3", append([]string{"-B", "-s", "-E", "-X", "utf8"}, args...)...)
		cmd.Dir = dir
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir}
		if b, err := cmd.CombinedOutput(); err != nil {
			return nil, fmt.Errorf("PBC %s 失败 %w %s", filepath.Base(args[0]), err, trimTail(string(b), 800))
		}
	}
	files := map[string]string{}
	err = filepath.WalkDir(out, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("V4 不支持链接文件")
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !utf8.Valid(b) {
			return fmt.Errorf("V4 仅支持 UTF-8 文件 %s", d.Name())
		}
		rel, err := filepath.Rel(out, path)
		if err != nil {
			return err
		}
		files[filepath.ToSlash(rel)] = string(b)
		return nil
	})
	if err != nil {
		return nil, err
	}
	for name, body := range codegen.ADContractFiles(specOf(in)) {
		files[name] = body
	}
	// 在落 V4Receipt 前写入工程级 unit → package 映射，让回执摘要覆盖它并与跨单元校验同口径（#IL3DV0）。
	if err := codegen.ApplyUnitPackageManifest(specOf(in), files, base); err != nil {
		return nil, err
	}
	for name, old := range base {
		if name == codegen.V4Receipt {
			continue
		}
		body, ok := files[name]
		if !ok || strings.HasPrefix(name, "database/migrations/") && old != body {
			return nil, fmt.Errorf("V4 拒绝删除旧文件或修改历史迁移 %s", name)
		}
	}
	return files, codegen.RecordV4Story(files, src, spec.Entity, len(spec.Cases))
}

func v4SkillRoot() (string, error) {
	root := os.Getenv("I3_PBC_SKILL_DIR")
	if root == "" {
		root = ".agents/skills/i3-pbc"
	}
	return filepath.Abs(root)
}

// 使用随 Composer 分发的检查脚本。工作树中的同名脚本可由用户编辑，不能取来执行。
// 脚本用父目录的上一级定位工程，所以在构建目录下创建独立的临时脚本目录。
func verifyV4Jar(ctx context.Context, dir, jar string) error {
	_, err := verifyMigrationArtifact(ctx, dir, jar, "auto")
	return err
}

type migrationArtifact struct {
	Dialect string
	Files   map[string]string
}

func verifyMigrationArtifact(ctx context.Context, dir, jar, dialect string) (migrationArtifact, error) {
	var summary migrationArtifact
	root, err := v4SkillRoot()
	if err != nil {
		return summary, err
	}
	script, err := os.ReadFile(filepath.Join(root, "assets/scripts/migrations.py"))
	if err != nil {
		return summary, err
	}
	vendor := "mysql"
	if pgManifest(filepath.Join(dir, "pbc.yaml")) {
		vendor = "postgresql"
	}
	script = []byte(strings.ReplaceAll(string(script), "@@dbVendor@@", vendor))
	check, err := os.MkdirTemp(dir, ".verify-")
	if err != nil {
		return summary, err
	}
	defer os.RemoveAll(check)
	path := filepath.Join(check, "migrations.py")
	if err := os.WriteFile(path, script, 0600); err != nil {
		return summary, err
	}
	cmd := exec.CommandContext(ctx, "python3", "-I", "-B", path, "check", "--jar", jar, "--dialect", dialect, "--json")
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
	output, err := cmd.CombinedOutput()
	if err != nil {
		return summary, fmt.Errorf("V4 JAR 迁移与测试数据隔离检查失败 %w %s", err, trimTail(string(output), 600))
	}
	err = json.Unmarshal(output, &summary)
	return summary, err
}
