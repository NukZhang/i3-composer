package bff

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"

	"github.com/zhangkun/i3-composer/internal/agentexec"
	"github.com/zhangkun/i3-composer/internal/domain"
)

const maxWorkerTaskBytes = 48 << 10
const workerHeadDigestRef = "[[HEAD_DIGEST]]"

const workerReviewerPrompt = `负责作为独立代码评审官对提交源码、变更 diff 与架构方案执行只读代码评审，聚焦架构分层合规、跨版本数据持久化红线、并发与事务安全、原型 100% 还原度及 AT 验收覆盖，产出结构化评审结论与阻塞项清单，供交付团队整改复审。

## 输入

- 变更目标、提交源码或 diff、单元 AD 架构设计、已上传原型基线、AT 验收条目及历史缺陷或测试上下文。
- 只读审阅输入材料；不直接修改业务源码，不虚构未在材料中观察到的代码行或执行结果。

## 输出格式

- ` + "`## 评审结论`" + `：给出总体结论（通过 / 需整改）与风险摘要。
- ` + "`## 阻塞项清单`" + `：按严重程度（P0 / P1 / P2）逐条列出「文件位置｜问题描述｜触碰红线｜整改建议」；重点核查：
  1. 架构分层合规（如 Controller → Service → Repository，禁止跨层直连或引入离线不可达依赖）；
  2. 数据持久化红线（严禁使用内存 List/Map 或 /tmp/*.json 伪持久化替代真实数据库与幂等 SQL 迁移）；
  3. 事务原子性、乐观锁（opt_version 冲突 409）与十进制金额精度；
  4. 原型 100% 还原度与 AT 验收条目覆盖情况。
- ` + "`## 证据缺口`" + `：列出因缺少上下文或测试执行记录而标为「判不了」的项目。

## 验收标准

- 每条阻塞项均有明确的文件或规则依据，整改建议可直接交给全栈工程师落地修复。
- 严格遵守只读边界，不声称已修改代码、运行测试或合并分支。`

var workerJobs = map[string]struct {
	Act         Act
	Instruction string
}{
	"x-ba":        {ActBrd, workerBAPrompt},
	"x-ui":        {ActAcceptProto, workerUIPrompt},
	"x-architect": {ActAcceptProto, workerArchitectPrompt},
	"x-fe":        {ActBuild, workerFEPrompt},
	"x-reviewer":  {ActTest, workerReviewerPrompt},
	"x-qa":        {ActTest, workerQAPrompt},
	"x-ops":       {ActDeploy, workerOpsPrompt},
}

type workerStatus struct {
	Model             string             `json:"model,omitempty"`
	DefaultModel      string             `json:"defaultModel,omitempty"`
	ModelOverride     string             `json:"modelOverride,omitempty"`
	SystemPromptExtra string             `json:"systemPromptExtra,omitempty"`
	MaxConcurrency    int                `json:"maxConcurrency"`
	Enabled           bool               `json:"enabled"`
	MaxReworkRounds   int                `json:"maxReworkRounds,omitempty"`
	ReviewStrictness  string             `json:"reviewStrictness,omitempty"`
	Running           bool               `json:"running"`
	ActiveCount       int                `json:"activeCount"`
	ActiveTasks       []WorkerActiveTask `json:"activeTasks"`
	Stats             WorkerStats        `json:"stats"`
	CanRun            bool               `json:"canRun"`
}

func (s *Server) workerStatus(a *domain.Agent, c reqCtx) *workerStatus {
	job, ok := workerJobs[a.ID]
	if !ok || a.Product {
		return nil
	}
	cfg := domain.DefaultWorkerConfig(a.ID)
	if s.Log != nil {
		if av, err := s.loadAgents(context.Background()); err == nil && av != nil {
			cfg = av.WorkerConfigOf(a.ID)
		}
	}
	defaultModel := s.defaultWorkerModelName()
	effectiveModel := ""
	if s.WorkerModel != nil {
		effectiveModel = defaultModel
		if cfg.ModelOverride != "" {
			effectiveModel = cfg.ModelOverride
		}
	}
	tasks, stats := s.workerTrackerInit().Snapshot(a.ID)
	s.mu.Lock()
	legacyRunning := s.activeWorkers[a.ID]
	s.mu.Unlock()

	return &workerStatus{
		Model:             effectiveModel,
		DefaultModel:      defaultModel,
		ModelOverride:     cfg.ModelOverride,
		SystemPromptExtra: cfg.SystemPromptExtra,
		MaxConcurrency:    cfg.MaxConcurrency,
		Enabled:           cfg.Enabled,
		MaxReworkRounds:   cfg.MaxReworkRounds,
		ReviewStrictness:  cfg.ReviewStrictness,
		Running:           len(tasks) > 0 || legacyRunning,
		ActiveCount:       len(tasks),
		ActiveTasks:       tasks,
		Stats:             stats,
		CanRun:            c.can(job.Act),
	}
}

// workerRun 给岗位派发一项草稿任务。结果交还给发起人，复用已有的人审保存入口。
// 模型生成的代码与命令只是文本，不进入测试、部署或发布流程。
func (s *Server) workerRun(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	// 这个入口会消耗模型额度，只允许同源页面和直接 API 调用。
	if origin := r.Header.Get("Origin"); origin != "" {
		u, err := url.Parse(origin)
		if err != nil || !strings.EqualFold(u.Host, r.Host) || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			return ErrForbidden
		}
	}
	job, ok := workerJobs[c.ItemID]
	if !ok {
		return fmt.Errorf("%w：平台员工 %s", errNotFound, c.ItemID)
	}
	if err := c.require(job.Act); err != nil {
		return err
	}
	if s.WorkerModel == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "平台员工尚未配置模型"})
		return nil
	}
	var in struct {
		Task string `json:"task"`
		Unit string `json:"unit"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&in); err != nil {
		return fmt.Errorf("%w：无法读取任务", errBadRequest)
	}
	in.Task = strings.TrimSpace(in.Task)
	if in.Task == "" || len(in.Task) > maxWorkerTaskBytes {
		return fmt.Errorf("%w：任务内容不能为空，且最多 48 KiB", errBadRequest)
	}
	av, err := s.loadAgents(r.Context())
	if err != nil {
		return err
	}
	a := av.Agents[c.ItemID]
	if a != nil && a.Product {
		return fmt.Errorf("%w：平台员工 %s", errNotFound, c.ItemID)
	}
	if a == nil {
		// 洁净环境（未灌入演示种子）下内置 7 名平台员工尚未登记在 agents 账本，
		// 仅针对平台员工白名单按内置名称与职责回退，保持非内置未知员工 ID 返回 404。
		if !domain.IsPlatformWorker(c.ItemID) {
			return fmt.Errorf("%w：平台员工 %s", errNotFound, c.ItemID)
		}
		def := defaultPlatformWorkerOf(c.ItemID)
		a = &domain.Agent{
			ID:     c.ItemID,
			Name:   def.Name,
			Spe:    def.Spe,
			Role:   def.Role,
			Prompt: def.Prompt,
		}
	}
	workerName := strings.TrimSpace(a.Name)
	if workerName == "" {
		workerName = defaultPlatformWorkerOf(a.ID).Name
	}
	rt, err := s.ResolveWorkerRuntime(r.Context(), a.ID)
	if err != nil {
		return err
	}
	if !rt.Enabled {
		writeJSON(w, http.StatusConflict, map[string]string{"error": workerDisabledError(a.ID, "岗位任务").Error()})
		return nil
	}
	task := in.Task
	var headDigest string
	if in.Unit != "" {
		evidence, err := s.workerEvidence(r, c.ItemID, in.Unit)
		if err != nil {
			return err
		}
		if head, ok := evidence["head"].(map[string]string); ok && c.ItemID == "x-ops" {
			headDigest = head["digest"]
		}
		body, err := json.Marshal(map[string]any{"task": task, "ledgerEvidence": evidence})
		if err != nil {
			return err
		}
		task = string(body)
	}
	s.mu.Lock()
	if s.activeWorkers[a.ID] {
		s.mu.Unlock()
		writeJSON(w, http.StatusConflict, map[string]string{"error": "这个岗位正在执行另一项任务"})
		return nil
	}
	s.activeWorkers[a.ID] = true
	s.mu.Unlock()
	releaseSlot, slotErr := s.AcquireWorkerSlot(r.Context(), a.ID, rt.Config.MaxConcurrency)
	if slotErr != nil {
		s.mu.Lock()
		delete(s.activeWorkers, a.ID)
		s.mu.Unlock()
		return slotErr
	}
	s.publish("", "worker.started", map[string]any{"id": a.ID})
	finishTask := s.BeginWorkerTask(a.ID, in.Unit, "", "manual", truncateWorkerDetail(in.Task), rt.EffectiveModel)
	// 平台员工也按项目注入生效规则（ISS-16）：它们的产出同样受企业规则约束，
	// 「当时用的是哪版规则」也必须在账本上回答得出来。项目取任务附带的单元所属项目。
	projectID := ""
	if in.Unit != "" {
		projectID = s.projectOfUnit(r.Context(), in.Unit)
	}
	applied, err := s.projectRulePrompt(r.Context(), projectID)
	if err != nil {
		s.mu.Lock()
		delete(s.activeWorkers, a.ID)
		s.mu.Unlock()
		finishTask(false, 0)
		releaseSlot()
		s.publish("", "worker.finished", map[string]any{"id": a.ID})
		return err
	}
	var (
		result agentexec.Completion
		runErr error
	)
	func() {
		defer func() {
			s.mu.Lock()
			delete(s.activeWorkers, a.ID)
			s.mu.Unlock()
			finishTask(runErr == nil, result.Tokens)
			releaseSlot()
			s.publish("", "worker.finished", map[string]any{"id": a.ID})
		}()
		instruction := "你是" + workerName + "。\n\n" + job.Instruction + "\n" + workerCommonPrompt
		if a.ID == "x-reviewer" {
			instruction = buildReviewerSystemPrompt(instruction, rt)
		} else {
			instruction = appendWorkerPromptExtra(instruction, rt.SystemPromptExtra)
		}
		if applied.Block != "" {
			instruction += "\n" + applied.Block
		}
		result, runErr = rt.Model.Complete(r.Context(), instruction, task)
		if runErr == nil && headDigest != "" {
			// 构建摘要用于核对部署制品，按本轮账本快照逐字填充。
			result.Text = strings.ReplaceAll(result.Text, workerHeadDigestRef, headDigest)
			if !strings.Contains(result.Text, headDigest) {
				runErr = fmt.Errorf("运维报告未保留完整的账本构建摘要，请重试")
			}
		}
	}()
	err = runErr
	if err != nil {
		slog.Warn("平台员工任务失败", "worker", a.ID, "err", err)
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return nil
	}
	s.recordRuleApplied(r.Context(), a.ID, "worker/"+a.ID+"/"+taskDigest(task), projectID, applied)
	slog.Info("平台员工任务完成", "worker", a.ID, "model", result.Model, "requestId", result.RequestID, "tokens", result.Tokens, "ms", result.Ms)
	writeJSON(w, http.StatusOK, result)
	return nil
}

// taskDigest 是规则印记的幂等键：同一岗位、同一份任务重发时只落一条印记。
// 用摘要而不是轮次号：平台员工没有轮次，任务的正文就是它的身份。
func taskDigest(task string) string {
	sum := sha256.Sum256([]byte(task))
	return hex.EncodeToString(sum[:16])
}

// projectOfUnit 取单元所属项目。读不到就返回空串（不注入规则），
// 不让一次规则读取失败挡住员工干活。
func (s *Server) projectOfUnit(ctx context.Context, unitID string) string {
	units, err := s.loadUnits(ctx)
	if err != nil {
		return ""
	}
	for _, u := range units.Units {
		if u.ID == unitID {
			return u.Proj
		}
	}
	return ""
}

func (s *Server) workerEvidence(r *http.Request, workerID, unitID string) (map[string]any, error) {
	// x-architect 也用单元账本证据：AD 设计要吃已确认的 AD / 原型基线，
	// 少了这份上下文，架构师只能凭空写。
	if workerID != "x-qa" && workerID != "x-ops" && workerID != "x-fe" && workerID != "x-ui" &&
		workerID != "x-reviewer" && workerID != "x-architect" {
		return nil, fmt.Errorf("%w：该岗位不使用单元账本证据", errBadRequest)
	}
	units, err := s.loadUnits(r.Context())
	if err != nil {
		return nil, err
	}
	for _, unit := range units.Units {
		if unit.ID != unitID {
			continue
		}
		v, err := s.load(r, unit.ID)
		if err != nil {
			return nil, err
		}
		evidence := map[string]any{"unit": unit.ID, "unitName": unit.Name, "test": v.Test}
		if len(v.Commits) > 0 {
			head := v.Commits[0]
			evidence["head"] = map[string]string{"commit": head.No, "digest": head.Digest, "tag": head.Tag}
		}
		codeVer, _ := domain.LatestVersion(v.Versions, domain.Code)
		if vs := v.Versions[domain.AD]; len(vs) > 0 && strings.TrimSpace(vs[len(vs)-1].MD) != "" {
			adMD := vs[len(vs)-1].MD
			decision := domain.ResolveUnitStack(domain.StackResolveInput{
				Profile:       unit.Profile,
				ADText:        adMD,
				ExistingFiles: codeVer.Files,
			})
			stack := "Java 21 + Spring Boot 3 (V5) + Vue 3"
			switch decision.Stack {
			case domain.UnitStackGo:
				stack = "Go / 通用服务"
			case domain.UnitStackTypeScript:
				stack = "TypeScript / Node.js 24"
			case domain.UnitStackPython:
				stack = "Python（未内置构建沙箱）"
			}
			evidence["adStack"] = map[string]string{"version": vs[len(vs)-1].V, "stack": stack}
		}
		if protoMeta, protoVer := latestUploadedHTMLProto(v); protoMeta != nil {
			evidence["prototype"] = map[string]any{
				"version":   protoVer,
				"fileName":  protoMeta.FileName,
				"mediaType": protoMeta.MediaType,
				"size":      protoMeta.Size,
				"restored":  true,
			}
		}
		if workerID == "x-ops" && len(v.Deploys) > 0 {
			d := v.Deploys[len(v.Deploys)-1]
			evidence["lastDeployment"] = map[string]string{"commit": d.Commit, "tag": d.Tag, "status": d.Status, "at": d.At}
		}
		return evidence, nil
	}
	return nil, fmt.Errorf("%w：交付单元 %s", errNotFound, unitID)
}
