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
	"slices"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/codegen"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/wf"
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
		if _, ok := base[path]; ok && strings.HasPrefix(path, "database/migrations/common/") {
			return nil, fmt.Errorf("禁止覆盖历史 SQL")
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
