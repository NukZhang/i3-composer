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
	"github.com/zhangkun/i3-composer/internal/codegen"
	"github.com/zhangkun/i3-composer/internal/domain"
)

const maxWorkerTaskBytes = 48 << 10
const workerHeadDigestRef = "[[HEAD_DIGEST]]"

var workerJobs = map[string]struct {
	Act         Act
	Instruction string
}{
	"x-ba":  {ActBrd, workerBAPrompt},
	"x-ui":  {ActAcceptProto, workerUIPrompt},
	"x-fe":  {ActBuild, workerFEPrompt},
	"x-qa":  {ActTest, workerQAPrompt},
	"x-ops": {ActDeploy, workerOpsPrompt},
}

type workerStatus struct {
	Model   string `json:"model,omitempty"`
	Running bool   `json:"running"`
	CanRun  bool   `json:"canRun"`
}

func (s *Server) workerStatus(a *domain.Agent, c reqCtx) *workerStatus {
	job, ok := workerJobs[a.ID]
	if !ok || a.Product {
		return nil
	}
	status := &workerStatus{CanRun: c.can(job.Act)}
	if s.WorkerModel != nil {
		status.Model = s.WorkerModel.Name()
	}
	s.mu.Lock()
	status.Running = s.activeWorkers[a.ID]
	s.mu.Unlock()
	return status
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
	if a == nil || a.Product {
		return fmt.Errorf("%w：平台员工 %s", errNotFound, c.ItemID)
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
	s.publish("", "worker.started", map[string]any{"id": a.ID})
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
		return err
	}
	result, err := func() (agentexec.Completion, error) {
		defer func() {
			s.mu.Lock()
			delete(s.activeWorkers, a.ID)
			s.mu.Unlock()
			s.publish("", "worker.finished", map[string]any{"id": a.ID})
		}()
		instruction := "你是" + a.Name + "。\n\n" + job.Instruction + "\n" + workerCommonPrompt
		if applied.Block != "" {
			instruction += "\n" + applied.Block
		}
		return s.WorkerModel.Complete(r.Context(), instruction, task)
	}()
	if err == nil && headDigest != "" {
		// 构建摘要用于核对部署制品，按本轮账本快照逐字填充。
		result.Text = strings.ReplaceAll(result.Text, workerHeadDigestRef, headDigest)
		if !strings.Contains(result.Text, headDigest) {
			err = fmt.Errorf("运维报告未保留完整的账本构建摘要，请重试")
		}
	}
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
	if workerID != "x-qa" && workerID != "x-ops" && workerID != "x-fe" && workerID != "x-ui" {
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
		if vs := v.Versions[domain.AD]; len(vs) > 0 && strings.TrimSpace(vs[len(vs)-1].MD) != "" {
			adMD := vs[len(vs)-1].MD
			stack := "Go / 通用服务"
			if codegen.IsJavaVueStack(adMD) {
				stack = "Vue 3 + Java Spring Boot 3"
			} else if detectUnitStack(adMD, nil, nil) == unitStackTypeScript {
				stack = "TypeScript / Node.js 24"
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
