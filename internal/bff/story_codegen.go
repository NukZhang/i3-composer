package bff

import (
	"context"
	"fmt"
	"maps"
	"regexp"
	"strings"

	"github.com/zhangkun/i3-composer/internal/agentexec"
	"github.com/zhangkun/i3-composer/internal/codegen"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/pipeline"
)

// x-dev 独立调度，沿用内置研发员工的模型、启停和并发配置，不增加旧账本员工枚举。
func (s *Server) GenerateStoryIncrementalCode(ctx context.Context, in pipeline.Input, repoDir string) (out pipeline.StoryCodegenResult, err error) {
	if in.Story == nil || repoDir == "" {
		return out, fmt.Errorf("缺少冻结 Story 或隔离目录")
	}
	rt, err := s.ensureWorkerEnabled(ctx, "x-fe", "Story 增量开发")
	if err != nil {
		return out, err
	}
	if rt.Model == nil {
		return out, fmt.Errorf("x-dev 未配置研发模型")
	}
	release, err := s.AcquireWorkerSlot(ctx, "x-dev", rt.Config.MaxConcurrency)
	if err != nil {
		return out, err
	}
	defer release()
	finish := s.BeginWorkerTask("x-dev", in.Unit.ID, in.Story.ID, "Story 增量开发", in.Title, rt.EffectiveModel)
	tokens := 0
	defer func() { finish(err == nil, tokens) }()
	ws := reworkNewWorkspace(s, in.Unit.ID, in.Story.ID, domain.KindPBC, unitStackJavaVue, 1, in.Story.BaseCode, nil)
	ws.allowed = s.depAllowed(ctx, unitStackJavaVue)
	if err = s.checkStoryWorktree(in.Unit.ID, in.Story.ID, ws.baseFiles); err != nil {
		return out, err
	}
	prompt := reworkMarshalJSON(map[string]any{"story": in.Story.ID, "title": in.Title, "change": in.Change, "accept": in.Accept, "dataScope": in.Story.Data, "ad": in.ADContract, "prd": in.Story.PRD, "prototype": in.Prototype, "at": in.Story.AT})
	handler := func(ctx context.Context, call agentexec.ToolCall) (string, error) {
		if call.Name == "run_tests" {
			files := maps.Clone(ws.workingFiles)
			delete(files, codegen.V4Receipt)
			result, e := pipeline.TestStoryWorkspace(ctx, repoDir, files, s.Log)
			if e != nil {
				return "", e
			}
			return reworkMarshalJSON(result.Passed), nil
		}
		return ws.dispatchTool(ctx, call)
	}
	res, err := rt.Model.RunToolLoopDetailed(ctx, agentexec.ToolLoopConfig{
		SystemPrompt: appendWorkerPromptExtra(`你是 x-dev。使用 MyBatis-Plus、XML、PostgreSQL 16+ 与 SecurityContextHolder.current()。业务表首列 tenant_id，禁止改动历史迁移、HUMAN-CUSTOM 块及锚点。只能用工具编辑文件。构建清单仅追加已审批且已同步的精确版本依赖。按 semantic-spec.json 保留双主题、筛选和抽屉层级，监测值使用 MetricValue，遵循 G-05，断链和缺失禁止补零。`+"\n只在当前 PBC 工具工作区按冻结 Story 增量开发，补齐模块、接口、迁移与真实 JUnit 验收测试，调用 validate_migrations 和 run_tests。最终只返回新增用例完全限定名，如 pbc.StationTest.acceptance。", rt.SystemPromptExtra),
		Input:        prompt, Model: rt.EffectiveModel, Tools: reworkToolDefs(), Handler: handler, MaxSteps: reworkSteps(), MaxTokens: reworkToolMaxTokens})
	tokens = res.Tokens
	if err != nil {
		return out, err
	}
	test := strings.TrimSpace(res.Text)
	if len(ws.changedPaths()) == 0 || !regexp.MustCompile(`^([a-zA-Z_]\w*\.){2,}\w+$`).MatchString(test) {
		return out, fmt.Errorf("x-dev 未交付有效变更及验收用例")
	}
	return pipeline.StoryCodegenResult{Files: ws.snapshotWorkingFiles(), Test: test}, nil
}
