package pipeline

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/codegen"
	"github.com/zhangkun/i3-composer/internal/wf"
)

func (p *Pipeline) JavaStoryCode(ctx context.Context, in wf.GenerationInput) (map[string]string, []string, error) {
	if err := generationRefusal(in); err != nil {
		return nil, nil, err
	}
	if in.Story == nil {
		return nil, nil, fmt.Errorf("缺少所选 Story 的冻结材料")
	}
	snapshot := in.Story
	src := codegen.JavaListSources{Story: snapshot.ID, Title: in.Title, Accept: in.Accept,
		Data: snapshot.Data, PRD: snapshot.PRD, AD: in.ADText, AT: snapshot.AT, Backlog: snapshot.Backlog, Versions: snapshot.Versions}
	if in.ProtoDigest != "" && p.Store != nil {
		html, err := p.Store.Get(in.ProtoDigest)
		if err != nil {
			return nil, nil, fmt.Errorf("读取冻结的 HTML 原型失败：%w", err)
		}
		src.Prototype = string(html)
	}
	if err := codegen.ValidateJavaListSources(src); err != nil {
		return nil, nil, err
	}
	v5, err := pbcInput(src, v5Fence)
	if err != nil {
		return nil, nil, err
	}
	raw, err := pbcInput(src, v4Fence)
	if err != nil {
		return nil, nil, err
	}
	if snapshot.BaseCode["pbc.yaml"] != "" && raw == nil {
		var op struct{ Operation string }
		if v5 != nil {
			_ = json.Unmarshal(v5, &op)
		}
		switch op.Operation {
		case "edit", "date", "amount", "member":
		default:
			if p.StoryCodegen == nil {
				return nil, nil, fmt.Errorf("已有 PBC 工程需要 V5 增量契约或配置 StoryCodegen")
			}
			files, e := p.generateStoryIncrement(ctx, in, src)
			return files, nil, e
		}
	}
	if v5 != nil {
		if raw != nil {
			return nil, nil, fmt.Errorf("同一 Story 不能同时声明 V4 和 V5")
		}
		if len(snapshot.BaseCode) > 0 {
			files, err := incrementPBC(ctx, in, src, v5)
			return files, nil, err
		}
		files, err := generatePBC(ctx, in, src, v5, true)
		return files, nil, err
	}
	if raw != nil {
		files, err := generatePBC(ctx, in, src, raw, false)
		return files, nil, err
	}
	if strings.Contains(strings.ToLower(src.AD), "i3-pbc-v") || strings.Contains(src.AT, "```i3-pbc-v") {
		return nil, nil, fmt.Errorf("请补齐 %s 的 PBC 契约", src.Story)
	}
	plan, found, err := codegen.JavaListPlanFromAT(strings.ReplaceAll(src.AT, "\r\n", "\n"), src.Story)
	if err != nil {
		return nil, nil, err
	}
	if !found {
		plan, found, err = codegen.JavaListFromDocuments(src)
		if err != nil {
			return nil, nil, err
		}
	}
	if !found {
		if p.PlanJavaList == nil {
			return nil, nil, fmt.Errorf("无法从冻结材料生成业务规格：未配置清单规划器")
		}
		planCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		plan, err = p.PlanJavaList(planCtx, in.Unit.ID, src)
		if err != nil {
			return nil, nil, fmt.Errorf("根据冻结材料规划 Java/Vue Story 清单失败：%w", err)
		}
		if err := codegen.ValidateJavaListPlanEvidence(src, plan); err != nil {
			return nil, nil, err
		}
	}
	if ad := in.ADContract; ad != nil && len(ad.APIs) > 0 {
		matched := false
		for _, api := range ad.APIs {
			if strings.EqualFold(api.Method, "GET") && api.Path == plan.Route {
				matched = true
				break
			}
		}
		if !matched {
			return nil, nil, fmt.Errorf("清单 GET %s 不在已确认的 AD 接口契约内", plan.Route)
		}
	}
	files, kept, err := codegen.JavaStoryFiles(in.Unit.ID, src, plan, codegen.JavaStoryBase{
		Files: snapshot.BaseCode, LegacyOrigin: snapshot.LegacyOrigin, LegacyDeployed: snapshot.LegacyDeployed,
	})
	if err != nil {
		return nil, nil, err
	}
	for path, body := range codegen.ADContractFiles(specOf(in)) {
		if existing, ok := files[path]; ok && existing != body {
			return nil, nil, fmt.Errorf("已有文件 %s 与确认的 AD 契约冲突，请先核对", path)
		}
		files[path] = body
	}
	if err := codegen.ApplyUnitPackageManifest(specOf(in), files, snapshot.BaseCode); err != nil {
		return nil, kept, err
	}
	return files, kept, nil
}
