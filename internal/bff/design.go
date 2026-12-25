package bff

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

// 分阶段架构设计的启动、查询与取消（Gitee #IL48ZS T3 / 本单阶段 P4）。
//
// 本文件只做「受理 + 调度 + 读取 + 取消」，不做生成：生成本身在 Workflow 的
// 阶段 Activity 里，模型调用经 wf.Deps.DesignModel。本阶段不做工作台界面（P8），
// 三个接口是给后续界面与验收用的 HTTP 面。
//
// 与单次 AI 草稿（ai_draft.go）的区别写在这里，避免两条路径被误当同一条：
//   - 单次草稿：一次模型调用出一版 Markdown 草稿，历史功能，保留不动；
//   - 分阶段设计：A（确定性归一）→ B → C → D → E → F，逐阶段过确定性校验闸，
//     产出结构化 ADContract 快照；失败保留已完成阶段产物，可换版作废、可按阶段重试。

// designRunRequest 是 POST /api/projects/{id}/design/runs 的请求体。
type designRunRequest struct {
	// BRDVersion 是人选的 BRD 版本；空表示当前最新版。
	BRDVersion string `json:"brdVersion"`
	// Scope 取 system / revise / pbc:<id>；空按 system。
	Scope string `json:"scope"`
	// Mode 取 macro（项目级默认，仅跑 A+B 拆 PBC）/ full（快速全量 A–F）/ pbc_detail（单 PBC C–F 详细 AD）。
	Mode string `json:"mode,omitempty"`
	// AllowSkipPRD 仅对 pbc_detail 生效：允许在未编写 PBC PRD 时显式跳过校验快速生成。
	AllowSkipPRD bool `json:"allowSkipPrd,omitempty"`
	// MacroRunID 仅对 pbc_detail 生效：显式指定参考的项目宏观 AD 运行号；空则自动取最新完成快照。
	MacroRunID string `json:"macroRunId,omitempty"`
	// ResumeFrom 是重试的起点阶段（blocked 时给失败的那个阶段）；空从模式首阶段开始。
	ResumeFrom string `json:"resumeFrom"`
	// ForceRegenerate=true 时跳过输入指纹复用缓存，强制重新调用模型（仍固定 temperature=0 与 seed，#IL5685）。
	ForceRegenerate bool `json:"forceRegenerate,omitempty"`
}

// startDesignRun 受理一次分阶段设计运行。
//
// 受理条件逐条说清：AD 的权限、架构师启用、模型网关、BRD 存在、范围合法。
// 任何一条不满足都直接拒绝，而不是先调度再失败——调度失败在 Dapr 侧只留下
// 一个看不出原因的实例。
func (s *Server) startDesignRun(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(actFor(domain.AD)); err != nil {
		return err
	}
	proj := r.PathValue("id")
	if proj == "" {
		return fmt.Errorf("%w：缺少项目 ID", errBadRequest)
	}
	var in designRunRequest
	if r.Body != nil {
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
		if err := dec.Decode(&in); err != nil {
			return fmt.Errorf("%w：请求体应为 JSON 对象（brdVersion / scope / resumeFrom）：%v", errBadRequest, err)
		}
	}
	in.BRDVersion = strings.TrimSpace(in.BRDVersion)
	in.Scope = strings.TrimSpace(in.Scope)
	in.Mode = strings.TrimSpace(in.Mode)
	in.MacroRunID = strings.TrimSpace(in.MacroRunID)
	in.ResumeFrom = strings.TrimSpace(in.ResumeFrom)
	if in.Scope == "" {
		in.Scope = domain.ADDesignScopeSystem
	}
	if !domain.ADDesignScopeValid(in.Scope) {
		return fmt.Errorf("%w：设计范围 %q 不合法，只认 system / revise / pbc:<id>", errBadRequest, in.Scope)
	}
	if !domain.ADDesignModeValid(in.Mode) {
		return fmt.Errorf("%w：设计模式 %q 不合法，只认 macro / full / pbc_detail", errBadRequest, in.Mode)
	}
	if in.Mode == "" {
		in.Mode = domain.ADDesignModeDefaultForScope(in.Scope)
	}
	if in.Mode == domain.ADDesignModePBCDetail && !strings.HasPrefix(in.Scope, domain.ADDesignScopePBC) {
		return fmt.Errorf("%w：pbc_detail 模式必须指定 scope=pbc:<unitId>", errBadRequest)
	}
	if in.ResumeFrom != "" {
		if _, ok := domain.ADDesignStageSpecOf(in.ResumeFrom); !ok {
			return fmt.Errorf("%w：恢复阶段 %q 不在 A–F 之内", errBadRequest, in.ResumeFrom)
		}
	}
	if _, err := s.ensureWorkerEnabled(r.Context(), domain.WorkerForArtifact(domain.AD), "AD 分阶段设计"); err != nil {
		return err
	}
	if s.WorkerModel == nil {
		return fmt.Errorf("%w：未配置 AI 模型网关，无法执行分阶段设计", errBadRequest)
	}
	brd, err := s.loadBRD(r.Context(), proj)
	if err != nil {
		return err
	}
	version := in.BRDVersion
	var v *store.BRDVersion
	if version == "" {
		if in.Mode == domain.ADDesignModePBCDetail {
			// 阶段二优先取项目最新已确认 BRD，避免项目级 BRD 临时编辑草稿阻断既有 PBC 的详细设计。
			v = brd.Confirmed()
			if v == nil {
				v = brd.Latest()
			}
		} else {
			v = brd.Latest()
		}
		if v != nil {
			version = v.V
		}
	} else {
		v = brd.Version(version)
	}
	if v == nil {
		if version == "" {
			return fmt.Errorf("%w：请先在项目 BRD 页面编写并确认 BRD 后再发起项目级架构设计", errBadRequest)
		}
		return fmt.Errorf("%w：BRD 版本 %s 不存在", errNotFound, version)
	}
	if strings.TrimSpace(v.Text) == "" {
		return fmt.Errorf("%w：BRD 版本 %s 没有正文，无法设计", errBadRequest, version)
	}
	if v.St != domain.StAccepted {
		return fmt.Errorf("%w：请先在项目 BRD 页面确认 BRD（当前版本 %s 尚未确认）后再发起架构设计", errBadRequest, version)
	}

	// 阶段二（pbc_detail）：校验目标交付单元、收集 PRD/AT/原型/宏观 AD 输入并强校 PRD（除非显式 allowSkipPrd）。
	var pbcSnap *pbcUpstreamSnapshot
	var srcVers *domain.ADSourceVersions
	unitID, pbcID, macroRunID, protoSummary := "", "", "", ""
	if in.Mode == domain.ADDesignModePBCDetail {
		unitID = strings.TrimSpace(strings.TrimPrefix(in.Scope, domain.ADDesignScopePBC))
		unit, uerr := s.registeredUnit(r.Context(), unitID)
		if uerr != nil {
			return uerr
		}
		if strings.TrimSpace(unit.Proj) != proj || strings.TrimSpace(unit.Kind) == "agent" {
			return fmt.Errorf("%w：交付单元 %s 不属于本项目或不是 PBC 单元", errBadRequest, unitID)
		}
		uv, verr := s.load(r, unitID)
		if verr != nil {
			return verr
		}
		pbcSnap, err = s.collectPBCUpstreamSnapshot(r.Context(), proj, unit, uv, in.MacroRunID, true)
		if err != nil {
			return err
		}
		if pbcSnap.PRD == nil && !in.AllowSkipPRD {
			return fmt.Errorf("%w：本 PBC 尚未编写或导入 PRD，请先在「方案 · PRD」页编写或经 WorkBuddy 导入 PRD 后再生成 PBC 详细 AD（或显式勾选「跳过 PRD 快速生成」）", errBadRequest)
		}
		pbcID = pbcSnap.PBCID
		if pbcSnap.MacroRun != nil {
			macroRunID = pbcSnap.MacroRun.Run.RunID
		}
		protoSummary = pbcSnap.ProtoSummary
		sv := *pbcSnap.SourceVers
		sv.BRD = version
		sv.BRDDigest = domain.ADBRDDigest(v.Text)
		sv.SkipPRD = in.AllowSkipPRD && pbcSnap.PRD == nil
		srcVers = &sv
	}

	brdDigest := domain.ADBRDDigest(v.Text)
	modelName := s.designModelName()
	fingerprint := domain.ADDesignInputFingerprintWithMode(
		brdDigest, in.Scope, in.Mode, domain.ADDesignSpecVersion, domain.ArchitectSkillDigest, modelName, srcVers)

	runID := designRunIDForMode(proj, version, in.Scope, in.Mode, srcVers)
	// 幂等：同一项目同一 BRD 版本同一范围只跑一次。
	// Dapr 对同一实例号重复 start 返回 409，这里先读账本给出更清楚的回执。
	facts, err := s.sharedLog().Load(r.Context(), store.ADDesignLedger)
	if err != nil {
		return err
	}
	runs, err := store.ProjectADDesignRuns(facts, proj)
	if err != nil {
		return err
	}
	// 实例号：首次运行用 runID；续跑必须换号。两个原因：
	//  1. Dapr 对已存在的实例号回 AlreadyExists（这里映射成 ErrConflict），
	//     同号续跑根本起不来，只会被当成「已经跑过」；
	//  2. 阶段 Activity 的 OpID 由 ctx.ID()+"/stage/"+stage 派生，同号会让
	//     同一阶段再次失败时的诊断事实被 AppendOp 去重，第二次失败等于没记。
	instance := runID
	resume := false
	if existing := runs.ADDesignRunOf(runID); existing != nil {
		// 续跑沿用原运行的模式（兼容既有测试在默认 runID 上续跑 C 阶段）。
		if in.ResumeFrom != "" && existing.Run.Mode != "" {
			in.Mode = existing.Run.Mode
		}
		switch existing.State {
		case domain.ADDesignStateBlocked:
			// blocked 是唯一允许续跑的状态：必须点名停下的那个阶段。
			if in.ResumeFrom == "" {
				return fmt.Errorf("%w：运行停在 %s 阶段，要续跑请传 resumeFrom=%s",
					errBadRequest, existing.Stage, existing.Stage)
			}
			if in.ResumeFrom != existing.Stage {
				return fmt.Errorf("%w：运行停在 %s 阶段，resumeFrom=%s 对不上；要续跑请传 resumeFrom=%s",
					errBadRequest, existing.Stage, in.ResumeFrom, existing.Stage)
			}
			instance = designRetryInstance(runID, runs.RetryAttempts(runID))
			resume = true
		case domain.ADDesignStateRunning:
			// 首次实例可能还在跑（或已跑完但收口事实尚未落账）：不重复发起。
			// 带上 resumeFrom 说明人以为它停了——如实说清现状，别让人等一个不会动的运行。
			detail := "这次设计运行正在执行，不重复发起"
			if in.ResumeFrom != "" {
				detail = fmt.Sprintf("这次设计运行正在执行（当前阶段 %s），不重复发起；只有停在 blocked 的运行才能用 resumeFrom 续跑",
					existing.Stage)
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"runId": runID, "proj": proj, "started": false, "run": existing, "detail": detail,
			})
			return nil
		default:
			if in.ForceRegenerate && in.ResumeFrom == "" {
				// 显式要求强制重新推导：为同一项目的同一 BRD 版本分配新运行号并跳过指纹复用，
				// 不改写既有已完成运行的历史事实（#IL5685）。
				runID = designForceRunID(proj, version, in.Scope+"|"+in.Mode, len(runs.Runs)+1)
				instance = runID
			} else {
				// done / failed / canceled：已经结束，续跑没有意义。
				writeJSON(w, http.StatusOK, map[string]any{
					"runId": runID, "proj": proj, "started": false, "run": existing,
					"detail": fmt.Sprintf("这次设计运行已经结束（%s）；要改设计请换 BRD 或范围重新发起", existing.State),
				})
				return nil
			}
		}
	} else if in.ResumeFrom != "" {
		// 运行不存在却带了 resumeFrom：这是想从中间阶段起一次全新运行。
		// 阶段闸要靠前序阶段产物才判得动，从半途起跑只会落一个看起来像设计失败的 blocked，
		// 所以在受理处直接拒掉，别让它跑到半路才失败。
		return fmt.Errorf("%w：resumeFrom 只能用于续跑停在 blocked 的运行；这次运行还不存在，请去掉 resumeFrom 从头开始",
			errBadRequest)
	}

	// 跨项目确定性指纹复用（#IL5685）：同一份 BRD 正文 + 范围 + 模式 + 规范版本 + 技能摘要 + 模型，
	// 未传 forceRegenerate 时直接复用账本中已验证完成的各阶段快照并按新运行号落账；
	// pbc_detail 绑定单单元 PRD/AT/原型且需落入单元账本草稿，不走跨项目快照复用。
	if !resume && !in.ForceRegenerate && in.Mode != domain.ADDesignModePBCDetail {
		reusable, rerr := store.FindReusableADDesignRun(facts, fingerprint)
		if rerr == nil && reusable != nil && reusable.Run.RunID != runID && reusable.Design != nil {
			if snaps, serr := store.ADDesignStageSnapshots(facts, reusable.Run.RunID); serr == nil && len(snaps.Stages) > 0 {
				agentID := domain.WorkerForArtifact(domain.AD)
				stamp := nowStamp()
				if _, err := s.sharedLog().AppendOp(r.Context(), store.ADDesignLedger, runID+"/started",
					store.FactADDesignRunStarted, agentID, domain.ADDesignRun{
						RunID: runID, ProjectID: proj, Scope: in.Scope, Mode: in.Mode,
						BRDVersion: version, BRDDigest: brdDigest,
						SpecVersion: domain.ADDesignSpecVersion, SchemaVersion: domain.ADContractSchemaVersion,
						AgentID: agentID, Model: modelName,
						SkillVersion: domain.ArchitectSkillVersion, SkillDigest: domain.ArchitectSkillDigest,
						InputFingerprint: fingerprint, ReusedFromRunID: reusable.Run.RunID,
						Stage: domain.ADDesignStageA, State: domain.ADDesignStateRunning, At: stamp,
					}); err != nil {
					return fmt.Errorf("记录确定性复用设计运行失败：%w", err)
				}
				reuseDetail := fmt.Sprintf("命中输入指纹，确定性复用自 %s（0 次模型调用）", reusable.Run.RunID)
				for _, st := range snaps.Stages {
					spec, _ := domain.ADDesignStageSpecOf(st.Stage)
					if _, err := s.sharedLog().AppendOp(r.Context(), store.ADDesignLedger,
						runID+"/reuse/stage/"+st.Stage+"/finished",
						store.FactADDesignStageFinished, agentID, domain.ADDesignStageFact{
							RunID: runID, ProjectID: proj, Stage: st.Stage, State: "finished", At: stamp,
							PromptVersion: spec.PromptVersion, SchemaID: spec.OutputSchema,
							SkillVersion: domain.ArchitectSkillVersion, SkillDigest: domain.ArchitectSkillDigest,
							Model: modelName, Tokens: 0, ModelAttempts: 0,
							Issues: st.Issues, Design: st.Design, Detail: reuseDetail,
						}); err != nil {
						return fmt.Errorf("写入确定性复用阶段 %s 快照失败：%w", st.Stage, err)
					}
				}
				finalStage := domain.ADDesignFinalStage(in.Mode)
				if _, err := s.sharedLog().AppendOp(r.Context(), store.ADDesignLedger, runID+"/finished",
					store.FactADDesignRunFinished, agentID, domain.ADDesignRunResult{
						RunID: runID, ProjectID: proj, State: domain.ADDesignStateDone,
						Stage: finalStage, At: stamp, Detail: reuseDetail,
					}); err != nil {
					return fmt.Errorf("记录确定性复用收口失败：%w", err)
				}
				s.publish(store.ADDesignLedger, store.FactADDesignRunStarted, map[string]any{
					"runId": runID, "proj": proj, "brdVersion": version, "scope": in.Scope, "mode": in.Mode,
					"reusedFromRunId": reusable.Run.RunID,
				})
				s.publish(store.ADDesignLedger, store.FactADDesignRunFinished, map[string]any{
					"runId": runID, "proj": proj, "state": domain.ADDesignStateDone, "mode": in.Mode,
					"reusedFromRunId": reusable.Run.RunID,
				})
				writeJSON(w, http.StatusAccepted, map[string]any{
					"runId": runID, "proj": proj, "started": true, "reused": true,
					"reusedFromRunId": reusable.Run.RunID, "inputFingerprint": fingerprint,
					"brdVersion": version, "scope": in.Scope, "mode": in.Mode, "instance": instance,
					"skillVersion": domain.ArchitectSkillVersion, "skillDigest": domain.ArchitectSkillDigest,
					"detail": reuseDetail,
				})
				return nil
			}
		}
	}

	in2 := wf.DesignRunInput{
		RunID: runID, ProjectID: proj, Scope: in.Scope, Mode: in.Mode,
		UnitID: unitID, PBCID: pbcID, MacroRunID: macroRunID,
		AllowSkipPRD: in.AllowSkipPRD, ProtoSummary: protoSummary,
		BRDVersion: version, ResumeFrom: in.ResumeFrom, Ledger: s.Log.Prefix(),
		AgentID: domain.WorkerForArtifact(domain.AD),
	}
	if err := s.Dapr.StartWorkflow(r.Context(), s.Comp, wf.DesignWorkflowName(s.wfName()), s.instanceID(instance), in2); err != nil {
		if errors.Is(err, dapr.ErrConflict) {
			// Dapr 对同一实例号重复 start 回 409：这次运行已经在跑，
			// 直接回执「已存在」，不重复发起。
			writeJSON(w, http.StatusOK, map[string]any{
				"runId": runID, "proj": proj, "started": false,
				"detail": "同一项目、同一 BRD 版本、同一范围的设计运行已经发起过",
			})
			return nil
		}
		return fmt.Errorf("启动设计运行失败：%w", err)
	}
	if !resume {
		initStage := domain.ADDesignStageA
		if in.Mode == domain.ADDesignModePBCDetail {
			initStage = domain.ADDesignStageC
		}
		if _, err := s.sharedLog().AppendOp(r.Context(), store.ADDesignLedger, runID+"/started",
			store.FactADDesignRunStarted, in2.AgentID, domain.ADDesignRun{
				RunID: runID, ProjectID: proj, Scope: in.Scope, Mode: in.Mode,
				UnitID: unitID, PBCID: pbcID, MacroRunID: macroRunID,
				AllowSkipPRD: in.AllowSkipPRD, SourceVersions: srcVers,
				BRDVersion: version, BRDDigest: brdDigest,
				SpecVersion: domain.ADDesignSpecVersion, SchemaVersion: domain.ADContractSchemaVersion,
				AgentID: in2.AgentID, Model: modelName,
				SkillVersion: domain.ArchitectSkillVersion, SkillDigest: domain.ArchitectSkillDigest,
				InputFingerprint: fingerprint,
				Stage:            initStage, State: domain.ADDesignStateRunning, At: nowStamp(),
			}); err != nil {
			return fmt.Errorf("记录设计运行失败：%w", err)
		}
		s.publish(store.ADDesignLedger, store.FactADDesignRunStarted, map[string]any{
			"runId": runID, "proj": proj, "brdVersion": version, "scope": in.Scope, "mode": in.Mode, "unitId": unitID,
		})
	} else {
		if _, err := s.sharedLog().AppendOp(r.Context(), store.ADDesignLedger, instance+"/resumed",
			store.FactADDesignRunResumed, in2.AgentID, domain.ADDesignStageFact{
				RunID: runID, ProjectID: proj, Stage: in.ResumeFrom,
				At: nowStamp(), Detail: fmt.Sprintf("从阶段 %s 续跑", in.ResumeFrom),
			}); err != nil {
			return fmt.Errorf("记录续跑状态失败：%w", err)
		}
		s.publish(store.ADDesignLedger, store.FactADDesignRunResumed, map[string]any{
			"runId": runID, "proj": proj, "resumeFrom": in.ResumeFrom, "mode": in.Mode, "unitId": unitID,
		})
	}
	out := map[string]any{
		"runId": runID, "proj": proj, "started": true, "brdVersion": version, "scope": in.Scope, "mode": in.Mode,
		"instance": instance,
	}
	if unitID != "" {
		out["unitId"] = unitID
	}
	if pbcID != "" {
		out["pbcId"] = pbcID
	}
	if srcVers != nil {
		out["sourceVersions"] = srcVers
	}
	if resume {
		out["resumed"] = true
		out["resumeFrom"] = in.ResumeFrom
	}
	out["skillVersion"] = domain.ArchitectSkillVersion
	out["skillDigest"] = domain.ArchitectSkillDigest
	writeJSON(w, http.StatusAccepted, out)
	return nil
}

// designModelName 报告本次设计会用的模型名；未配置时返回空串（运行记录里空表示判不了）。
// 口径与阶段调用同一个适配器，避免「记的模型」和「实际调用的模型」两处各说各话。
func (s *Server) designModelName() string { return bffDesignModel{s: s}.ModelName() }

// designCurrentInstance 还原一次运行「当前应该在跑」的 Dapr 实例号。
//
// 首次运行用 runID；续跑过则用该阶段第几次尝试拼出来的号码。只能由账本推出：
// 页面取消时手里只有运行视图，没有进程内状态。
func designCurrentInstance(runs *store.ADDesignRunsView, run *store.ADDesignRunView) string {
	if run == nil {
		return ""
	}
	if n := runs.RetryAttempts(run.Run.RunID); n > 0 {
		return designRetryInstance(run.Run.RunID, n)
	}
	return run.Run.RunID
}

// designRetryInstance 给出续跑用的 Dapr 实例号：runID_retry_N。
//
// 为什么必须换号：Dapr 不允许用已存在的实例号再 start 一次（AlreadyExists 被当成
// 「已经跑过」），而阶段 Activity 的 OpID 由 ctx.ID()+"/stage/"+stage 派生，
// 同号还会让同一阶段再次失败时的诊断被去重。N 取这次运行第几次重试，
// 由账本里已有的 failed 事实数推出——重放稳定，不依赖时钟或随机数。
// 实例号只用字母数字与下划线：与 server.instanceID 对账本前缀的处理同一口径。
func designRetryInstance(runID string, attempts int) string {
	if attempts < 1 {
		attempts = 1
	}
	return fmt.Sprintf("%s_retry_%d", strings.ReplaceAll(runID, "-", "_"), attempts)
}

// designRunID 给一次运行一个稳定编号：项目 + BRD 版本 + 范围。
//
// 为什么不用随机数：同一输入重跑要复用同一次运行（不重复建、不重复落账），
// 这样「重复请求复用同一运行」才有确定的键。范围里的冒号换成连字符，
// 因为 Dapr 实例号只允许字母数字与下划线。
func designRunID(proj, brdVersion, scope string) string {
	key := fmt.Sprintf("%s|%s|%s", strings.TrimSpace(proj), strings.TrimSpace(brdVersion), strings.TrimSpace(scope))
	return "adrun-" + shortHash(key)
}

// designRunIDForMode 在保留默认项目级 runID 兼容性的前提下，区分 full 与 pbc_detail（含上游 PRD/AT/原型版本），
// 确保同一 BRD 下先跑宏观 AD 再切全量模式、或更新 PBC PRD/AT 后重新生成详细 AD 都不会撞旧运行号。
func designRunIDForMode(proj, brdVersion, scope, mode string, src *domain.ADSourceVersions) string {
	m := strings.TrimSpace(mode)
	if m == "" || m == domain.ADDesignModeMacro {
		return designRunID(proj, brdVersion, scope)
	}
	parts := []string{strings.TrimSpace(proj), strings.TrimSpace(brdVersion), strings.TrimSpace(scope), "mode=" + m}
	if src != nil {
		parts = append(parts,
			"macro="+strings.TrimSpace(src.MacroRunID),
			"prd="+strings.TrimSpace(src.PRD)+":"+strings.TrimSpace(src.PRDDigest),
			"at="+strings.TrimSpace(src.AT)+":"+strings.TrimSpace(src.ATDigest),
			"proto="+strings.TrimSpace(src.Proto)+":"+strings.TrimSpace(src.ProtoDigest),
		)
		if src.SkipPRD {
			parts = append(parts, "skipPrd=1")
		}
	}
	return "adrun-" + shortHash(strings.Join(parts, "|"))
}

// designForceRunID 在用户显式触发 forceRegenerate 时给出独立运行号，不与历史已完成运行冲突。
func designForceRunID(proj, brdVersion, scope string, seq int) string {
	key := fmt.Sprintf("%s|%s|%s|force|%d", strings.TrimSpace(proj), strings.TrimSpace(brdVersion), strings.TrimSpace(scope), seq)
	return "adrun-" + shortHash(key)
}

// shortHash 取 sha256 前 12 位十六进制（与 store 的哈希链无关，只用作稳定短号）。
func shortHash(s string) string {
	sum := domain.ADBRDDigest(s)
	sum = strings.TrimPrefix(sum, "sha256:")
	if len(sum) > 12 {
		sum = sum[:12]
	}
	return sum
}

// designRuns 读某项目的设计运行（含各阶段记录与当前快照）。
func (s *Server) designRuns(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	proj := r.PathValue("id")
	if proj == "" {
		return fmt.Errorf("%w：缺少项目 ID", errBadRequest)
	}
	if err := c.requireSigned(); err != nil {
		return err
	}
	facts, err := s.sharedLog().Load(r.Context(), store.ADDesignLedger)
	if err != nil {
		return err
	}
	view, err := store.ProjectADDesignRuns(facts, proj)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"proj": proj, "runs": view.Runs, "seq": view.Seq})
	return nil
}

// designRun 读单次设计运行。
func (s *Server) designRun(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	proj, runID := r.PathValue("id"), r.PathValue("runID")
	if proj == "" || runID == "" {
		return fmt.Errorf("%w：缺少项目 ID 或运行 ID", errBadRequest)
	}
	if err := c.requireSigned(); err != nil {
		return err
	}
	facts, err := s.sharedLog().Load(r.Context(), store.ADDesignLedger)
	if err != nil {
		return err
	}
	view, err := store.ProjectADDesignRuns(facts, proj)
	if err != nil {
		return err
	}
	run := view.ADDesignRunOf(runID)
	if run == nil {
		return fmt.Errorf("%w：设计运行 %s 不存在", errNotFound, runID)
	}
	if run.Design != nil && len(run.Design.PBCs) > 0 &&
		(run.State == domain.ADDesignStateDone || run.StageDone(domain.ADDesignStageD)) {
		res := domain.EvaluateADContractGinCode(*run.Design, domain.GinCodeEBC{ID: "EBC-001", Name: proj})
		run.GinCode = &res
	}
	writeJSON(w, http.StatusOK, run)
	return nil
}

// cancelDesignRun 取消一次设计运行。
//
// 两件事都要做：
//  1. 先落取消事实——重放时它优先于任何后续阶段，Activity 看到 canceled 就不再落账；
//  2. 再终止 Dapr 实例，让正在跑的 Activity 尽快停下。
//
// 顺序不能反：先终止的话，Activity 可能刚好写完一条阶段事实，账本里就出现
// 「取消之后还有阶段产物」的半份设计。
func (s *Server) cancelDesignRun(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(actFor(domain.AD)); err != nil {
		return err
	}
	proj, runID := r.PathValue("id"), r.PathValue("runID")
	if proj == "" || runID == "" {
		return fmt.Errorf("%w：缺少项目 ID 或运行 ID", errBadRequest)
	}
	var body struct {
		Reason string `json:"reason"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body)
	}
	facts, err := s.sharedLog().Load(r.Context(), store.ADDesignLedger)
	if err != nil {
		return err
	}
	view, err := store.ProjectADDesignRuns(facts, proj)
	if err != nil {
		return err
	}
	run := view.ADDesignRunOf(runID)
	if run == nil {
		return fmt.Errorf("%w：设计运行 %s 不存在", errNotFound, runID)
	}
	if domain.ADDesignRunTerminal(run.State) {
		return fmt.Errorf("%w：设计运行已经结束（%s），不能再取消", errBadRequest, run.State)
	}
	payload := domain.ADDesignCancel{
		RunID: runID, ProjectID: proj, Stage: run.Stage, At: nowStamp(),
		By: c.Role.String(), Reason: strings.TrimSpace(body.Reason),
	}
	if _, err := s.sharedLog().AppendOp(r.Context(), store.ADDesignLedger, runID+"/canceled",
		store.FactADDesignRunCanceled, c.Role.String(), payload); err != nil {
		return err
	}
	// 终止实例：续跑过的运行，当前实例号不是首次的 runID，按「该阶段第几次尝试」还原。
	// 失败不改变「已落取消」的结论，但如实回报。
	terminateErr := s.Dapr.TerminateWorkflow(r.Context(), s.Comp, s.instanceID(designCurrentInstance(view, run)))
	s.publish(store.ADDesignLedger, store.FactADDesignRunCanceled, map[string]any{
		"runId": runID, "proj": proj,
	})
	out := map[string]any{"runId": runID, "proj": proj, "canceled": true}
	if terminateErr != nil {
		out["terminateError"] = fmt.Sprintf("取消事实已落账，但终止工作流实例失败：%v", terminateErr)
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}
