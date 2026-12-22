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
		if !ok || strings.HasPrefix(name, "database/migrations/common/") && old != body {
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
	root, err := v4SkillRoot()
	if err != nil {
		return err
	}
	script, err := os.ReadFile(filepath.Join(root, "assets/scripts/migrations.py"))
	if err != nil {
		return err
	}
	check, err := os.MkdirTemp(dir, ".verify-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(check)
	path := filepath.Join(check, "migrations.py")
	if err := os.WriteFile(path, script, 0600); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, "python3", "-I", "-B", path, "check", "--jar", jar)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("V4 JAR 迁移与测试数据隔离检查失败 %w %s", err, trimTail(string(output), 600))
	}
	return nil
}
