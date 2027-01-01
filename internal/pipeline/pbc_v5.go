package pipeline

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/builder"
	"github.com/zhangkun/i3-composer/internal/codegen"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
	"go.yaml.in/yaml/v3"
)

const v5Fence = "```i3-pbc-v5"

// 基线随 Story 冻结。只给镜像内的脚本传数据，不允许从 AT 指定补丁路径、命令或 SQL。
func incrementPBC(ctx context.Context, in wf.GenerationInput, src codegen.JavaListSources, raw []byte) (map[string]string, error) {
	base := in.Story.BaseCode
	if err := codegen.ValidatePBCIncrement(base); err != nil {
		return nil, err
	}
	var op struct{ Story, Mode, Name, Title string }
	var initial struct{ Slug string }
	if len(raw) > 64<<10 || json.Unmarshal(raw, &op) != nil || op.Story != src.Story || op.Title == "" || json.Unmarshal([]byte(base["pbc.json"]), &initial) != nil {
		return nil, fmt.Errorf("V5 增量契约无效")
	}
	if !strings.Contains(src.PRD, op.Title) || !strings.Contains(src.Prototype, op.Title) {
		return nil, fmt.Errorf("请核对增量标题、PRD 和原型")
	}
	parent := "biz_" + strings.ReplaceAll(initial.Slug, "-", "_")
	tables := []string{parent, "pbc_outbox"}
	if op.Mode == "extend" {
		tables = append(tables, "biz_"+op.Name)
	}
	for _, table := range tables {
		if !slices.Contains(src.Data, table) {
			return nil, fmt.Errorf("Story 缺少数据范围 %s", table)
		}
	}
	route := "/api/" + initial.Slug + "/{id}/" + op.Name
	for _, method := range []string{"GET", "POST"} {
		declared := false
		for _, line := range strings.Split(src.AD, "\n") {
			fields := strings.Fields(strings.ReplaceAll(line, "`", ""))
			if len(fields) >= 2 && fields[0] == method && fields[1] == route {
				declared = true
			}
		}
		if !declared {
			return nil, fmt.Errorf("AD 缺少 %s %s", method, route)
		}
		if ad := in.ADContract; ad != nil && len(ad.APIs) > 0 {
			found := false
			for _, api := range ad.APIs {
				if strings.EqualFold(api.Method, method) && api.Path == route {
					found = true
				}
			}
			if !found {
				return nil, fmt.Errorf("确认的 API 未包含 %s %s", method, route)
			}
		}
	}
	root, err := v4SkillRoot()
	if err != nil {
		return nil, err
	}
	input, err := json.Marshal(map[string]any{"files": base, "contract": json.RawMessage(raw)})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "python3", "-B", "-s", "-E", "-X", "utf8", filepath.Join(root, "scripts/increment.py"))
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
	cmd.Stdin = bytes.NewReader(input)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("V5 增量被拒绝 %w %s", err, trimTail(string(output), 500))
	}
	var patch map[string]string
	if err = json.Unmarshal(output, &patch); err != nil {
		return nil, err
	}
	files := maps.Clone(base)
	for path, b := range patch {
		if !filepath.IsLocal(path) || filepath.ToSlash(filepath.Clean(path)) != path || strings.Contains(path, "\\") {
			return nil, fmt.Errorf("增量路径非法")
		}
		if _, ok := base[path]; ok && strings.HasPrefix(path, "database/migrations/") {
			return nil, fmt.Errorf("禁止覆盖历史 SQL")
		}
		if v := domain.VerifyCustomBlocksPreserved(base[path], b); len(v) > 0 {
			return nil, fmt.Errorf("%s 人工块 %v", path, v)
		}
		files[path] = b
	}
	for k, v := range codegen.ADContractFiles(specOf(in)) {
		if previous := base[k]; previous != "" {
			var old domain.ADContract
			if json.Unmarshal([]byte(previous), &old) != nil {
				return nil, fmt.Errorf("原 AD 契约不可读")
			}
			for _, prior := range old.APIs {
				if !slices.ContainsFunc(in.ADContract.APIs, func(api domain.ADAPI) bool {
					return strings.EqualFold(api.Method, prior.Method) && api.Path == prior.Path
				}) {
					return nil, fmt.Errorf("不得移除已有接口 %s %s", prior.Method, prior.Path)
				}
			}
		}
		files[k] = v
	}
	var index map[string]struct{ Test string }
	if json.Unmarshal([]byte(patch["docs/story-index.json"]), &index) != nil || index[src.Story].Test == "" {
		return nil, fmt.Errorf("缺少当前 Story 测试记录")
	}
	// 增量若新增了子模块（pbc.modules.<name>），同步更新工程级 unit → package 映射并纳入回执摘要（#IL3DV0）。
	if err := codegen.ApplyUnitPackageManifest(specOf(in), files, base); err != nil {
		return nil, err
	}
	return files, codegen.RecordPBCIncrement(files, src, index[src.Story].Test)
}

// Story 使用冻结数据范围和追溯关系缩小契约，不改原始 AD。
func storyContract(in wf.GenerationInput) *domain.ADContract {
	if in.ADContract == nil {
		return nil
	}
	ad := *in.ADContract
	linked := map[string]bool{}
	for _, l := range ad.TraceLinks {
		if l.FromID == in.Story.ID {
			linked[l.ToID] = true
		}
		if l.ToID == in.Story.ID {
			linked[l.FromID] = true
		}
	}
	owns := func(id string) bool { return id == "" || id == in.Unit.ID }
	ad.Tables = slices.DeleteFunc(slices.Clone(ad.Tables), func(t domain.ADTable) bool {
		return !owns(t.PBCID) || len(in.Story.Data) > 0 && !slices.Contains(in.Story.Data, t.Name) && !slices.Contains(in.Story.Data, t.ID) && !linked[t.ID]
	})
	scoped := false
	for _, a := range ad.APISpecs {
		scoped = scoped || linked[a.ID] || linked[a.APIID]
	}
	for _, a := range ad.APIs {
		if linked[a.ID] {
			linked[strings.ToUpper(a.Method)+" "+a.Path] = true
			scoped = true
		}
	}
	ad.APISpecs = slices.DeleteFunc(slices.Clone(ad.APISpecs), func(a domain.ADAPISpec) bool {
		return !owns(a.OwnerPBCID) || scoped && !linked[a.ID] && !linked[a.APIID]
	})
	for _, a := range ad.APISpecs {
		linked[a.APIID] = true
	}
	ad.APIs = slices.DeleteFunc(slices.Clone(ad.APIs), func(a domain.ADAPI) bool {
		return !owns(a.ProviderPBCID) || scoped && !linked[strings.ToUpper(a.Method)+" "+a.Path]
	})
	return &ad
}

var tableDDL = regexp.MustCompile(`(?i)\bcreate\s+table\s+(?:if\s+not\s+exists\s+)?(?:\w+\.)?(\w+)\s*\(\s*(\w+)`)
var mapping = regexp.MustCompile(`@(Request|Get|Post|Put|Delete|Patch)Mapping\b(?:\s*\(\s*(?:(?:path|value)\s*=\s*)?"([^"]*)")?`)
var sourceComments = regexp.MustCompile(`(?s)/\*.*?\*/|(?m)^[ \t]*(?://|--)[^\n]*`)

func verifyV5Contract(in wf.GenerationInput, files map[string]string) error {
	var m struct {
		Modules      []string
		Architecture struct{ Persistence struct{ Access string } }
	}
	if yaml.Unmarshal([]byte(files["pbc.yaml"]), &m) != nil || len(m.Modules) == 0 || m.Architecture.Persistence.Access != "mybatis-plus" {
		return fmt.Errorf("V5 模块或持久化声明无效")
	}
	tables, routes := map[string]bool{}, map[string]bool{}
	for _, p := range slices.Sorted(maps.Keys(files)) {
		if strings.HasPrefix(p, "database/migrations/") && strings.HasSuffix(p, ".sql") {
			for _, match := range tableDDL.FindAllStringSubmatch(strings.ReplaceAll(sourceComments.ReplaceAllString(files[p], " "), "\"", ""), -1) {
				name := strings.ToLower(match[1])
				tables[name] = true
				if strings.HasPrefix(name, "biz_") && !strings.EqualFold(match[2], "tenant_id") {
					return fmt.Errorf("%s 首列须为 tenant_id", name)
				}
			}
		}
		if strings.HasPrefix(p, "backend/src/main/java/") && strings.HasSuffix(p, "Controller.java") {
			if _, tail, found := strings.Cut(p, "/pbc/modules/"); found {
				module, _, _ := strings.Cut(tail, "/")
				if !slices.Contains(m.Modules, module) {
					return fmt.Errorf("pbc.yaml 缺少控制器模块 %s", module)
				}
			}
			prefix := ""
			for _, r := range mapping.FindAllStringSubmatch(sourceComments.ReplaceAllString(files[p], ""), -1) {
				if r[1] == "Request" {
					prefix = strings.TrimSuffix(r[2], "/")
					continue
				}
				route := prefix
				if r[2] != "" {
					route += "/" + strings.TrimPrefix(r[2], "/")
				}
				routes[strings.ToUpper(r[1])+" "+route] = true
			}
		}
	}
	for _, name := range in.Story.Data {
		if strings.HasPrefix(name, "biz_") && !tables[name] {
			return fmt.Errorf("缺少业务表 %s", name)
		}
	}
	if ad := in.ADContract; ad != nil {
		for _, t := range ad.Tables {
			if !tables[t.Name] {
				return fmt.Errorf("缺少 AD 表 %s", t.Name)
			}
		}
		for _, a := range ad.APISpecs {
			if !routes[a.APIID] {
				return fmt.Errorf("缺少控制器 %s", a.APIID)
			}
		}
		for _, a := range ad.APIs {
			if !routes[strings.ToUpper(a.Method)+" "+a.Path] {
				return fmt.Errorf("缺少控制器 %s %s", a.Method, a.Path)
			}
		}
	}
	return nil
}

// 只运行 Composer 分发的校验器，绝不执行工作树提供的 Python。
func CheckStoryMigrations(ctx context.Context, files map[string]string) error {
	root, err := v4SkillRoot()
	if err != nil {
		return err
	}
	script, err := os.ReadFile(filepath.Join(root, "assets/scripts/migrations.py"))
	if err != nil {
		return err
	}
	vendor := "mysql"
	if strings.Contains(files["pbc.yaml"], "provider: postgresql16") {
		vendor = "postgresql"
	}
	subset := map[string]string{"scripts/migrations.py": strings.ReplaceAll(string(script), "@@dbVendor@@", vendor)}
	for p, b := range files {
		if p == "database/migrations.lock.json" || strings.HasPrefix(p, "database/migrations/") {
			if !filepath.IsLocal(p) || filepath.Clean(p) != p {
				return fmt.Errorf("非法迁移路径")
			}
			subset[p] = b
		}
	}
	dir, err := os.MkdirTemp("", "migration-check-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	if err = builder.Materialize(dir, toFiles(subset)); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, "python3", "-I", "-B", "scripts/migrations.py", "check")
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
	if out, e := cmd.CombinedOutput(); e != nil {
		return fmt.Errorf("迁移检查失败 %w %s", e, trimTail(string(out), 600))
	}
	return nil
}

func (p *Pipeline) generateStoryIncrement(ctx context.Context, in wf.GenerationInput, src codegen.JavaListSources) (map[string]string, error) {
	base := in.Story.BaseCode
	if err := codegen.ValidatePBCIncrement(base); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(p.Work, "story-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	if err = builder.Materialize(dir, toFiles(base)); err != nil {
		return nil, err
	}
	in.ADContract = storyContract(in)
	result, err := p.StoryCodegen(ctx, Input{in, src.Prototype}, dir)
	if err != nil {
		return nil, err
	}
	files := result.Files
	for p := range files {
		if !filepath.IsLocal(p) || filepath.ToSlash(filepath.Clean(p)) != p || strings.Contains(p, "\\") || strings.HasPrefix(p, ".git/") {
			return nil, fmt.Errorf("非法 Story 文件路径 %s", p)
		}
	}
	if result.Test == "" || files[codegen.V4Receipt] != base[codegen.V4Receipt] {
		return nil, fmt.Errorf("缺少 Story 用例或原始回执")
	}
	for path, body := range base {
		if _, ok := files[path]; !ok || (strings.HasPrefix(path, "database/migrations/") || strings.HasPrefix(path, "backend/src/main/resources/db/migration/")) && files[path] != body || len(domain.VerifyCustomBlocksPreserved(body, files[path])) > 0 {
			return nil, fmt.Errorf("禁止覆盖基线 %s", path)
		}
	}
	if err = verifyV5Contract(in, files); err != nil {
		return nil, err
	}
	if err = CheckStoryMigrations(ctx, files); err != nil {
		return nil, err
	}
	if err = codegen.ApplyUnitPackageManifest(specOf(in), files, base); err != nil {
		return nil, err
	}
	if err = codegen.RecordPBCIncrement(files, src, result.Test); err != nil {
		return nil, err
	}
	if _, err = p.testJavaVue(ctx, files); err != nil {
		return nil, err
	}
	return files, nil
}

// 工具自验和合入复验在临时子目录运行，构建产物不写回交付树。
func TestStoryWorkspace(ctx context.Context, root string, files map[string]string, log *store.Store) (wf.TestOut, error) {
	if err := CheckStoryMigrations(ctx, files); err != nil {
		return wf.TestOut{}, err
	}
	return (&Pipeline{Work: root, Log: log}).testJavaVue(ctx, files)
}
