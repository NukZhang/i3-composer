package bff

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 本文件是 v3.2 的「打 tag + 项目级发布编排」。
//
// 单元只做到「可以交付」：机器跑完五步，停在第 6 步（打 tag）。
// 打 tag 是人在验证页按下的动作——这里重新校验闸门，过了才落 tag.created。
// 上哪个环境、和谁一起上，由项目级批次决定：批次锁住 tag 与 digest，
// 只能整批回滚，没打 tag 的单元进不来。

const releasesLog = "releases"

// ReleaseEnvs 是发布批次可选的环境。四个环境不是四套系统，
// 是同一份编排的四个规格档；生产只允许通过批次变更。
var ReleaseEnvs = []string{"SIT", "UAT", "预发", "生产"}

// factsLog 选「这本账读给谁看」：单元登记、发布编排写在共享账本上，
// 其余账本（单元的制品、事实）写在实例账本上。放在这里，是因为 sharedLog 也在这里，
// 两个口挨着写，读哪本账这件事只有一处口径。
func (s *Server) factsLog(pbc string) *store.Store {
	if pbc == unitsLog || pbc == releasesLog {
		return s.sharedLog()
	}
	return s.Log
}

// sharedLog 是服务主账本（空前缀）。发布批次是项目级资产、落在主账本上；
// 隔离实例（LEDGER_PREFIX 非空）里 s.Log 是隔离账本，读批次也必须读主账本，
// 否则「刚发的批次查不到」——接口回 201，回滚却 404（#41 自测遇过）。
func (s *Server) sharedLog() *store.Store {
	return s.Log.Shared()
}

func (s *Server) loadReleases(ctx context.Context) (*store.ReleasesView, error) {
	return s.sharedLog().LoadReleasesView(ctx)
}

// unitGates 按单元构成给出闸门。PBC 看四闸（含「判不了」的原型还原），
// Agent 看四闸；hybrid 只作为历史数据保留，新数据不再产生。
// verifyReviewItemsForHead 收集 HEAD 提交上「等着打 tag」的工作项的评审结论。
//
// 只看这一版提交上的项：别的提交的评审结论代表不了当前这一版。
func verifyReviewItemsForHead(v *store.View, facts []store.Fact, head string) []domain.VerifyReviewItem {
	if v == nil || head == "" {
		return nil
	}
	out := make([]domain.VerifyReviewItem, 0, len(v.Items))
	for _, it := range v.Items {
		if it == nil || it.Kind != "Story" || it.Tag != "" || strings.TrimSpace(it.Version) != head {
			continue
		}
		verdict, _, stale, _, _ := reviewLoopStateFromFacts(it.ID, facts, it.Notes)
		out = append(out, domain.VerifyReviewItem{
			ID: it.ID, ReviewVerdict: verdict, ReviewStale: stale,
			ReadyForTag: it.Run == "waiting" || it.Run == "verified",
		})
	}
	return out
}

func (s *Server) unitGates(ctx context.Context, v *store.View, u store.Unit) []domain.Gate {
	switch domain.ParseKind(u.Kind) {
	case domain.KindAgent:
		av, err := s.loadAgents(ctx)
		if err != nil {
			return []domain.Gate{{Key: "agent", Label: "Agent 闸", OK: false, Detail: err.Error()}}
		}
		return domain.AgentGates(av.Agents[u.AgentID])
	case domain.KindHybrid:
		pbc := serviceCommitGates(v)
		sv := domain.SvcVerify{}
		if v.SvcVerify != nil {
			sv = *v.SvcVerify
		}
		av, _ := s.loadAgents(ctx)
		var a *domain.Agent
		if av != nil {
			a = av.Agents[u.AgentID]
		}
		return domain.HybridGates(pbc, sv, domain.AgentGates(a))
	default:
		return s.pbcGates(ctx, v, u.Proj)
	}
}

// checkSummary 统计验收清单在打 tag 那一刻的分布。
// 只存计数：提交事实（或历史 check.defined）记录清单，check.decided 记录判定。
func checkSummary(cs []domain.Check) store.CheckSummary {
	s := store.CheckSummary{Total: len(cs)}
	for _, c := range cs {
		switch c.ST {
		case domain.CheckPass:
			s.Pass++
		case domain.CheckFail:
			s.Fail++
		default:
			s.Todo++
		}
	}
	return s
}

// ---------- 打 tag ----------

// tagUnit 是人在验证页按下的「打 tag 固化交付物」。
//
// 打 tag 前核对构建、测试、人工验收与交付闸门，缺一不可：
//  1. HEAD 有真构建的 digest；
//  2. 最近一次测试针对 HEAD 且全过；
//  3. 验收清单出自 HEAD 且全验过（没有清单也算没过）；
//  4. 闸门全过（判不了的不挡，但也不当成通过）。
func (s *Server) tagUnit(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActTag); err != nil {
		return err
	}
	id := r.PathValue("id")
	uv, err := s.loadUnits(r.Context())
	if err != nil {
		return err
	}
	var u store.Unit
	found := false
	for _, x := range uv.Units {
		if x.ID == id {
			u, found = x, true
		}
	}
	if !found {
		return fmt.Errorf("%w：单元 %s 不存在", errNotFound, id)
	}
	v, err := s.load(r, id)
	if err != nil {
		return err
	}
	if len(v.Commits) == 0 {
		return fmt.Errorf("%w：还没有提交，无法打 tag", errBadRequest)
	}
	head := v.Commits[0]
	if head.Tag != "" {
		return fmt.Errorf("%w：HEAD %s 已经打过 tag %s", errBadRequest, head.No, head.Tag)
	}
	if domain.ParseKind(u.Kind) == domain.KindPBC {
		if gate := v.StructureGate(head.No); !gate.OK {
			return fmt.Errorf("%w：%s：%s，不能打 tag", errBadRequest, gate.Label, gate.Detail)
		}
	}
	if block := v.SpecTagBlock(head.No); block != "" {
		return fmt.Errorf("%w：%s，不能打 tag", errBadRequest, block)
	}
	if head.Digest == "" {
		return fmt.Errorf("%w：HEAD %s 没有构建 digest，先构建", errBadRequest, head.No)
	}
	if v.Test == nil || v.Test.Commit != head.No {
		return fmt.Errorf("%w：HEAD %s 没有对应的测试结果", errBadRequest, head.No)
	}
	if v.Test.Pass != v.Test.Total {
		return fmt.Errorf("%w：测试未全过（%d/%d），不能打 tag", errBadRequest, v.Test.Pass, v.Test.Total)
	}
	// #77：还有修复在跑的验收项不能打 tag——它的结论还没回来，现在固化会把
	// 「修完了但没验」当成「验过了」。这条与下面的清单口径互补，不能被 CheckBlock 取代。
	for _, c := range v.Checks {
		if v.HasRunningRepair(c.ID) {
			return fmt.Errorf("%w：验收项 %s 的修复正在执行，完成后再重验和打 tag", errBadRequest, c.ID)
		}
	}
	// 3.5 构建后反查（Gitee #IL48ZS T12）：v2 单元的交付证据必须覆盖「已授权契约 vs
	// 这一版代码」的逐条比对。判定在 domain.ADTracebackGate，这里只把结论翻成 400。
	// 放在「已构建、测试全过」之后：反查比对的是这一版已构建的代码，不是草稿。
	if domain.ParseKind(u.Kind) == domain.KindPBC {
		if block := s.adTracebackTagBlock(r, v); block != nil {
			return fmt.Errorf("%w：%s：%s，不能打 tag", errBadRequest, block.Code, block.Text)
		}
	}
	// 4. 验收清单是 HEAD 这一版的，并且全验过。
	//
	// 模板占位或缺少验收条目的提交也可能通过机器测试，仍需检查真人验收。
	if block := domain.CheckBlock(v.Checks, head.No); block != "" {
		return fmt.Errorf("%w：%s，不能打 tag", errBadRequest, block)
	}
	gates := s.unitGates(r.Context(), v, u)
	if !domain.GatesPass(gates) {
		bad := ""
		for _, g := range gates {
			if !g.OK {
				bad = g.Label + "：" + g.Detail
				break
			}
		}
		return fmt.Errorf("%w：闸门未过：%s", errBadRequest, bad)
	}
	// Verify 没过不许打 tag（Gitee #IL2RJC）：HEAD 上还有工作项的 AI 代码评审为「需修改」
	// 或报告已过期时，这一版的验收不算通过。历史无评审记录的正常项不拦——
	// 那时的链路本来不跑评审，拦下会让旧工作项永远打不了 tag。
	facts, factsErr := s.Log.Load(r.Context(), id)
	if factsErr != nil {
		return factsErr
	}
	if block := domain.VerifyReviewBlock(verifyReviewItemsForHead(v, facts, head.No)); block != "" {
		return fmt.Errorf("%w：%s", errBadRequest, block)
	}
	tag := domain.NextTag(v.Tags)
	// 证据和 tag 绑定同一次账本 CAS，避免检查过后又写入草稿或新判定。
	ev := store.GateEvaluation{Tag: tag, Commit: head.No, Gates: gates,
		Checks: checkSummary(v.Checks), By: string(c.Role)}
	if v.Test != nil {
		t := *v.Test
		ev.Test = &t
	}
	p := map[string]any{
		"tag": tag, "commit": head.No, "treeSha": head.TreeSHA, "digest": head.Digest, "by": string(c.Role),
	}
	if _, err := s.Log.Append(r.Context(), id, store.FactTagCreated, string(c.Role), p, store.AppendCondition{
		AfterSeq: v.Seq,
		Before:   []store.PendingFact{{Type: store.FactGateEvaluated, Payload: ev}},
	}); err != nil {
		if errors.Is(err, store.ErrSnapshotChanged) {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "单元账本已更新，请刷新后重新确认打 tag"})
			return nil
		}
		return err
	}
	s.publish(id, "tag.created", map[string]any{"pbc": id, "tag": tag, "commit": head.No})
	resp := map[string]any{
		"unit": id, "tag": tag, "commit": head.No, "digest": head.Digest, "pooled": true,
	}
	// 自动提交评审：tag 落账后顺手推成 PR/MR。
	//
	// 失败不回滚 tag、也不让打 tag 失败——tag 是已经发生的事实，评审只是它的后续动作；
	// 失败原因写进响应 reviewError；实际尝试开评审失败时另落 project.review.failed。
	// 只对 PBC 生效：Agent 单元没有代码评审。
	if binding, err := s.projectRepoForUnit(r.Context(), id); err == nil && binding != nil && binding.AutoPR &&
		domain.ParseKind(u.Kind) == domain.KindPBC {
		if rv, err := s.openReviewForUnit(r, c, id, tag, false); err != nil {
			resp["reviewError"] = err.Error()
		} else if rv != nil {
			resp["review"] = rv
		}
	} else if err == nil && binding == nil && s.defaultGitLab != nil && domain.ParseKind(u.Kind) == domain.KindPBC {
		// 未绑定外部项目仓库时，打 tag 同步把最新工程文件与源码落到单元默认 GitLab 仓库（失败不回滚 tag）。
		if syncRes, syncErr := s.syncUnitRepoInternal(r.Context(), id, c.Role.String(), fmt.Sprintf("交付打 tag %s（%s）", tag, head.No)); syncErr != nil {
			resp["repoSyncError"] = syncErr.Error()
		} else {
			resp["repoSync"] = syncRes
		}
	}
	writeJSON(w, http.StatusCreated, resp)
	return nil
}

// ---------- 发布编排 ----------

type orchUnit struct {
	store.Unit
	Head       string        `json:"head"`
	Tag        string        `json:"tag"` // HEAD 上的 tag；空 = 未进池
	Digest     string        `json:"digest"`
	Binary     bool          `json:"binary"`
	SITBackend string        `json:"sitBackend,omitempty"`
	Ready      bool          `json:"ready"`
	Reason     string        `json:"reason,omitempty"`
	Gates      []domain.Gate `json:"gates"`
}

type orchView struct {
	Proj    string             `json:"proj"`
	Units   []orchUnit         `json:"units"`
	Batches []releaseBatchView `json:"batches"`
	Envs    []string           `json:"envs"`
	// Live 与 Batches 一一对应：这个批次现在是否还全部在线（#29）。
	Live []bool `json:"live"`
	// Blueprint 是蓝图给出的发布顺序与阻断结论（#IL2RJ5）。
	//
	// 判定在 domain.PlanBlueprintRelease 里做，页面只展示；带 ?units= 时按那一组
	// 勾选算，不带时按「本项目的全部单元一起发」算——编排页的默认勾选就是全选。
	Blueprint *domain.BlueprintRelease `json:"blueprint,omitempty"`
	// ProdReleaseAuth 是当前角色对本项目「生产发布」的单独授权判定（Gitee #IL2RJ6）。
	// 前端据此禁用生产发布按钮并给出服务端原文原因，绝不在本地猜测。
	ProdReleaseAuth *opsProdReleaseDecision `json:"prodReleaseAuth,omitempty"`
}

// orch 是项目级发布编排的读接口：编排链上的单元 + 就绪判断 + 历史批次。
func (s *Server) orch(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	proj := r.PathValue("id")
	pv, err := s.loadProjects(r.Context())
	if err != nil {
		return err
	}
	exists := false
	for _, p := range pv.Projects {
		if p.ID == proj {
			exists = true
		}
	}
	if !exists {
		return fmt.Errorf("%w：项目 %s 不存在", errNotFound, proj)
	}
	uv, err := s.loadUnits(r.Context())
	if err != nil {
		return err
	}
	// 空项目也返回数组，调用方可以直接遍历编排集合。
	targets, err := s.resolveProjectReleaseEnvs(r.Context(), proj)
	if err != nil {
		return err
	}
	out := orchView{Proj: proj, Units: []orchUnit{}, Batches: []releaseBatchView{}, Envs: targets.names}
	byID := map[string]store.Unit{}
	for _, u := range uv.Units {
		if u.Proj != proj {
			continue
		}
		byID[u.ID] = u
		v, err := s.load(r, u.ID)
		if err != nil {
			return err
		}
		ou := orchUnit{Unit: u}
		if len(targets.Envs) > 0 {
			if cfg, ok := targets.lookup("SIT"); ok {
				ou.SITBackend = cfg.DeployMode
			}
		} else if s.gitLabSIT != nil && s.gitLabSIT.unit == u.ID {
			ou.SITBackend = "gitlab"
		} else if t := s.sshTarget("SIT"); t != nil && u.Kind == "pbc" && t.matchesUnit(u.ID) {
			// SITBackend 只描述「SIT 这一档走哪个远端」，页面据此提示。别的环境的远端目标
			// 由发布目标表统一说明，不在这里再摊一份。
			ou.SITBackend = "ssh"
		}
		if len(v.Commits) > 0 {
			h := v.Commits[0]
			ou.Head, ou.Tag, ou.Digest = h.No, h.Tag, h.Digest
			ou.Binary = v.Binaries[h.No]
		}
		ou.Gates = s.unitGates(r.Context(), v, u)
		// 就绪 = HEAD 上已经打了 tag。tag 本身就是「当时闸门与验收都过了」的凭据，
		// 不要求现在再跑一遍测试——否则一个已交付的单元会因为别的流程改过账本而「不就绪」。
		switch {
		case ou.Head == "":
			ou.Reason = "还没有提交"
		case ou.Digest == "":
			ou.Reason = "未构建"
		case ou.Tag == "":
			ou.Reason = "还没打 tag"
		default:
			ou.Ready = true
		}
		out.Units = append(out.Units, ou)
	}
	// 蓝图的发布顺序与阻断结论（#IL2RJ5）：勾选为空时按「本项目全部单元」算，
	// 与编排页默认全选一致；带 ?units=a,b 时按具体那一组算。
	//
	// 空项目不返回这一项：没有单元就谈不上先后，多一个恒为空的字段只会让
	// 「空编排」的契约变复杂（既有验收与调用方都按原样比这份结构）。
	if len(out.Units) > 0 {
		selected := splitUnitQuery(r.URL.Query().Get("units"))
		if len(selected) == 0 {
			for _, u := range out.Units {
				selected = append(selected, u.ID)
			}
		}
		hint, _, err := s.orchBlueprint(r, proj, selected)
		if err != nil {
			return err
		}
		out.Blueprint = &hint
	}
	rv, err := s.loadReleases(r.Context())
	if err != nil {
		return err
	}
	for _, b := range rv.Batches {
		if b.Proj == proj {
			out.Batches = append(out.Batches, s.releaseBatchView(r, b, byID))
		}
	}
	// 读时标注每个环境当前正在生效的批次（Gitee #IL3GBO B14）：账本历史 active 不可变，
	// 仅同一环境最新且仍为 active 的那一批标 CurrentForEnv=true，更早的 active 批次给出替代批次号。
	markCurrentEnvBatches(out.Batches)
	// 每个批次带一句「进程还在不在」：#29 的现象是旧批次仍显示「已上线」而地址已经死了。
	// 探测并行走。一个批次里只要有一条可执行单元地址不通，就算「不全在线」：多环境并存时
	// 只看碰巧活着的那个，会把「SIT 已经死了」说成「批次还活着」（#19）。
	lives := make([][]bool, len(out.Batches))
	var wg sync.WaitGroup
	for i := range out.Batches {
		b := &out.Batches[i]
		// failed 也要探：分批放量中途失败会停在已放量比例，那些进程确实还在跑，
		// 「进程在线」是执行侧的事实，不该因为账本上批次失败了就给它画成不在线（#IL2RJ2）。
		// rolledback / superseded 才是不再探的那几种：它们本来就该没有进程了。
		if b.Status != "active" && b.Status != "failed" {
			continue
		}
		lives[i] = make([]bool, len(b.Units))
		if b.Remote != nil {
			for j, u := range b.Units {
				lives[i][j] = b.Status == "active" && u.BrowserURL != ""
			}
			continue
		}
		for j := range b.Units {
			u := &b.Units[j]
			if !u.Binary || u.URL == "" || u.Status == "rolledback" {
				continue
			}
			wg.Add(1)
			go func(i, j int, url string) {
				defer wg.Done()
				lives[i][j] = liveURL(r.Context(), url)
			}(i, j, u.URL)
		}
	}
	wg.Wait()
	out.Live = make([]bool, len(out.Batches))
	for i := range out.Batches {
		b := &out.Batches[i]
		if b.Status != "active" && b.Status != "failed" {
			continue
		}
		all, any := true, false
		for j, ok := range lives[i] {
			// 纯定义制品（如 Agent）没有独立进程，不把混合批次（如种子 qa+dun）的在线结论拉成 false。
			if b.Remote == nil && !b.Units[j].Binary {
				continue
			}
			if ok {
				any = true
			} else {
				all = false
			}
		}
		out.Live[i] = any && all
	}
	// 与 blueprint 同口径：空项目没有单元，保持空编排契约不变；有单元时附带服务端生产发布授权结论。
	if len(out.Units) > 0 {
		prodAuth, err := s.evalProdReleaseAuth(r.Context(), c, proj)
		if err != nil {
			return err
		}
		out.ProdReleaseAuth = &prodAuth
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

// release 发一个批次。
//
// 这不是「把单元发出去」，而是「锁住这一批 tag 与 digest，按顺序上环境」：
// 生成后不可改；失败就整批不落地（已起的进程全部收回）。
func (s *Server) release(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActTag); err != nil {
		return err
	}
	proj := r.PathValue("id")
	var in struct {
		Env        string   `json:"env"`
		Mode       string   `json:"mode"`
		Units      []string `json:"units"`
		DeployMode string   `json:"deployMode"`
		Note       string   `json:"note"`
		// Canary 是分批放量参数（mode=gray 时必填）：每批放哪些单元或累计占比、
		// 批间间隔、失败策略。mode=full 时忽略——全量的行为与以前一字不差。
		Canary canaryInput `json:"canary"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&in); err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	targets, err := s.resolveProjectReleaseEnvs(r.Context(), proj)
	if err != nil {
		return err
	}
	cfg, envOK := targets.lookup(in.Env)
	if !envOK {
		return fmt.Errorf("%w：环境只能是 %s", errBadRequest, strings.Join(targets.names, " / "))
	}
	r = withReleaseTarget(r, cfg)
	// 高风险动作单独授权门禁（Gitee #IL2RJ6）：生产发布必须在一切读/写与部署副作用前校验，
	// 未授权直接返回 403 且严禁产生任何账本事实。
	if cfg.Production() {
		if err := s.requireProdRelease(r.Context(), c, proj); err != nil {
			return err
		}
	}
	if in.Mode == "" {
		in.Mode = "full"
	}
	// 灰度现在是真分批放量（#IL2RJ2）：入口放开，但参数要在写批次之前校验完——
	// 校验失败就回到「账本里不多一个批次」，不能先落一个收下再失败的空壳。
	// 具体解析放在蓝图排序之后：按占比切批时要跟着依赖顺序走。
	if in.Mode != "full" && in.Mode != "gray" {
		return fmt.Errorf("%w：方式只能是 full（全量）或 gray（分批放量）", errBadRequest)
	}
	if len(in.Units) == 0 {
		return fmt.Errorf("%w：至少勾选一个单元", errBadRequest)
	}

	uv, err := s.loadUnits(r.Context())
	if err != nil {
		return err
	}
	byID := map[string]store.Unit{}
	for _, u := range uv.Units {
		if u.Proj == proj {
			byID[u.ID] = u
		}
	}

	// 蓝图先行（#IL2RJ5）：批次是按序真起进程的，先起调用方就会打到还没上线的接口。
	//
	// 这里选「阻止」而不是「警告」：警告允许人点过去，但账本只会记下「这一批发过」，
	// 事后分不清是明知依赖未上线仍发、还是没人看见那句提示；而环上的先后关系
	// 根本不存在，放过去等于让发布顺序变成掷骰子。缺证据（一条依赖都没登记）
	// 不拦——那不是违规，页面写「判不了」，与门禁的 Unknown 同一口径。
	bp, _, err := s.orchBlueprint(r, proj, in.Units)
	if err != nil {
		return err
	}
	if len(bp.Blockers) > 0 {
		texts := make([]string, 0, len(bp.Blockers))
		for _, b := range bp.Blockers {
			texts = append(texts, b.Text)
		}
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error":     "蓝图依赖不满足，这一批不发：\n" + strings.Join(texts, "\n"),
			"blockers":  bp.Blockers,
			"blueprint": bp,
		})
		return nil
	}
	// 同批里既有被调用方也有调用方时按依赖顺序发：被调用方先进池。
	if bp.Known && len(bp.Order) > 0 {
		rank := map[string]int{}
		for i, id := range bp.Order {
			rank[id] = i
		}
		sort.SliceStable(in.Units, func(i, j int) bool {
			ri, iok := rank[in.Units[i]]
			rj, jok := rank[in.Units[j]]
			if !iok || !jok {
				return iok && !jok // 蓝图里没有的（例如依赖记录缺失）保持原相对位置
			}
			return ri < rj
		})
	}

	// 分批参数在蓝图排序之后解析：按占比切批要沿着依赖顺序切，
	// 否则「前 50%」可能切到调用方那一半（#IL2RJ5 的顺序 + #IL2RJ2 的分批）。
	var canaryPlan *store.CanaryPlan
	var canaryOrder []string
	if in.Mode == "gray" {
		plan, order, err := parseCanary(in.Canary, in.Units)
		if err != nil {
			return err
		}
		canaryPlan, canaryOrder = plan, order
	}

	// 先把整批锁定清单算出来：任何一个没就绪就整批不发，不落地半批。
	var locked []store.ReleaseUnit
	reviewSnapshots := make(map[string]releaseReviewSnapshot)
	requireGitReview := cfg.Production() || cfg.Tier == "staging" || in.Env == "预发" || s.strictTestReleases
	builtBy := map[string]string{}
	for _, id := range in.Units {
		u, ok := byID[id]
		if !ok {
			return fmt.Errorf("%w：单元 %s 不属于项目 %s", errBadRequest, id, proj)
		}
		facts, err := s.Log.Load(r.Context(), id)
		if err != nil {
			return err
		}
		v, err := store.Project(id, facts)
		if err != nil {
			return err
		}
		if len(v.Commits) == 0 {
			return fmt.Errorf("%w：%s 还没有提交", errBadRequest, id)
		}
		h := v.Commits[0]
		if h.Isolated {
			return fmt.Errorf("%w：%s 需要独立应用运行环境", errBadRequest, u.Name)
		}
		if h.Tag == "" {
			return fmt.Errorf("%w：%s 还没打 tag，不能进批次", errBadRequest, u.Name)
		}
		if h.Digest == "" {
			return fmt.Errorf("%w：%s 的 HEAD 没有 digest", errBadRequest, u.Name)
		}
		locked = append(locked, store.ReleaseUnit{
			ID: u.ID, Name: u.Name, Kind: u.Kind, AgentID: u.AgentID,
			Tag: h.Tag, Commit: h.No, Digest: h.Digest, Binary: v.Binaries[h.No], Execution: h.Execution,
		})
		s.lockObservability(&locked[len(locked)-1], v)
		// 只有纯定义交付沿用 Agent 的闸；旧记录若包含可执行产物仍须有 Git 证据。
		if requireGitReview && (domain.ParseKind(u.Kind) != domain.KindAgent || v.Binaries[h.No] || h.Execution != nil) {
			code, _ := domain.Find(v.Versions, domain.Code, h.Tree[domain.Code])
			boundary, err := store.BacklogSourceBoundary(u, facts)
			if err != nil {
				return err
			}
			currentFacts := facts[boundary:]
			if u.ScopeStartSeq > 0 && boundary == 0 {
				// 历史记录缺少新归属的账本边界，原项目的评审无法为当前项目作证。
				currentFacts = nil
			}
			reviewSnapshots[id] = releaseReviewSnapshot{commit: h, files: code.Files, facts: currentFacts, seq: len(facts)}
		}
		// 记下 digest 是哪次构建落账的：产物找不到时要能回答「谁算出这个 digest」，
		// 否则「不在仓库里」只是一句把排查推给人的话（#52）。
		// 取最后一条产出同一 digest 的构建：账本上多次构建同一个字节是正常的。
		for _, f := range facts {
			if f.Type != store.FactBuildSucceeded {
				continue
			}
			var p struct {
				Commit string `json:"commit"`
				Digest string `json:"digest"`
			}
			if json.Unmarshal(f.Payload, &p) == nil && p.Digest == h.Digest {
				builtBy[id] = fmt.Sprintf("build.succeeded seq=%d · actor=%s · %s", f.Seq, f.Actor, f.At)
			}
		}
	}

	if len(reviewSnapshots) > 0 {
		block, err := s.verifyReleaseGitReviews(r.Context(), proj, in.Env, uv.Seq, locked, reviewSnapshots)
		if err != nil {
			return err
		}
		if block != nil {
			writeJSON(w, http.StatusBadRequest, block)
			return nil
		}
	}

	// 分批的放量顺序由分批参数定：它按批次展开，锁定清单也按它排。
	// 全量不动这个顺序——全量的行为与以前逐字节一致。
	if canaryPlan != nil {
		locked = canaryOrderLocked(locked, canaryOrder)
	}

	// 分批只在本机进程部署上成立：那里 (单元, 环境) 本来就是隔离的，一批一批起是安全的。
	// 远端目标（GitLab SIT / SSH）一次换整份，没有按比例切流量的能力，
	// 明确拒绝并说明原因——不允许静默降级成全量（#23 的教训）。
	gitLabTarget := s.gitLabSIT.includes(in.Env, locked)
	sshTarget, err := s.projectSSH(r.Context(), in.Env, false)
	if err != nil {
		return err
	}
	sshMatched := sshTarget != nil && sshTarget.includes(in.Env, locked)
	in.DeployMode = jointMode(in.Env, in.DeployMode)
	if cfg.ID != "" {
		gitLabTarget = false
		in.DeployMode = cfg.DeployMode
		if in.DeployMode == "local" {
			in.DeployMode = ""
		}
	}
	switch in.DeployMode {
	case "compose", "helm":
		if canaryPlan != nil {
			return canaryRejectReason(in.Env, in.DeployMode)
		}
		if err := s.lockReleaseImages(r, proj, in.Env, locked); err != nil {
			return err
		}
		return s.executeJoint(w, r, store.ReleaseBatch{Proj: proj, Env: in.Env, Mode: in.Mode, By: string(c.Role), Units: locked}, in.DeployMode, byID)
	case "ssh":
		if !sshMatched {
			return fmt.Errorf("%w：未匹配 SSH 目标", errBadRequest)
		}
		gitLabTarget = false
	case "":
	default:
		return fmt.Errorf("%w：未知远端部署模式", errBadRequest)
	}
	if canaryPlan != nil {
		switch {
		case gitLabTarget:
			return canaryRejectReason(in.Env, "GitLab SIT")
		case sshMatched:
			return canaryRejectReason(in.Env, " 远端 SSH ")
		}
	}

	if gitLabTarget {
		if len(locked) != 1 || locked[0].Kind != "pbc" || !locked[0].Binary || locked[0].Execution != nil {
			return fmt.Errorf("%w：远端 SIT 当前每批仅支持一个 Go PBC", errBadRequest)
		}
		_, finishOps, opsErr := s.prepareWorkerRun(r.Context(), "x-ops", locked[0].ID, "", "SIT 发布",
			fmt.Sprintf("GitLab SIT 发布 %s（%s）", locked[0].Name, locked[0].Commit))
		if opsErr != nil {
			return opsErr
		}
		opsOK := false
		defer func() { finishOps(opsOK, 0) }()
		batch := store.ReleaseBatch{Proj: proj, Env: in.Env, Mode: in.Mode, Units: locked, By: string(c.Role), At: stampNow()}
		if err := s.recordGitLabRelease(r, c, &batch, ""); err != nil {
			return err
		}
		opsOK = true
		writeJSON(w, http.StatusAccepted, s.releaseBatchView(r, batch, byID))
		return nil
	}
	if sshMatched {
		view, err := s.executeSSHSITRelease(r, c, proj, in.Env, in.Mode, locked, builtBy, byID, "")
		if err != nil {
			return err
		}
		writeJSON(w, http.StatusCreated, view)
		return nil
	}
	view, err := s.executeLocalRelease(r, c, proj, in.Env, in.Mode, canaryPlan, locked, builtBy, byID, "")
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, view)
	return nil
}

// executeLocalRelease 用本机进程部署一个批次。
//
// release 与 advance 都走这里：「把这一批发出去」的落地逻辑只有一份，
// 晋级的特殊性全在「锁定清单从哪来」，不在怎么部署（#IL2RJ0）。
//
// canary 非空时按分批放量执行（#IL2RJ2）：每一批单独起进程、各自过健康门禁、
// 各自追加进度事实，然后才进入下一批。canary 为 nil 的全量路径与以前逐字节一致。
func (s *Server) executeLocalRelease(r *http.Request, c reqCtx, proj, env, mode string, canary *store.CanaryPlan, locked []store.ReleaseUnit, builtBy map[string]string, byID map[string]store.Unit, sourceBatch string) (releaseBatchView, error) {
	releaseUnitID := ""
	if len(locked) > 0 {
		releaseUnitID = locked[0].ID
	}
	releaseStage := env + " 发布"
	_, finishOps, opsErr := s.prepareWorkerRun(r.Context(), "x-ops", releaseUnitID, "", releaseStage,
		fmt.Sprintf("项目 %s 发布至 %s（%d 个单元）", proj, env, len(locked)))
	if opsErr != nil {
		return releaseBatchView{}, opsErr
	}
	opsOK := false
	defer func() { finishOps(opsOK, 0) }()

	if s.Pipe == nil {
		return releaseBatchView{}, fmt.Errorf("执行侧未接入，无法发布")
	}
	// 真部署：PBC 产物起进程并等 /healthz；Agent 产物没有进程，如实标 activated。
	// 单元账本要先存在，后面的部署事实与撤销事实才落得进去。
	for i := range locked {
		if err := s.Log.Ensure(r.Context(), locked[i].ID); err != nil {
			return releaseBatchView{}, err
		}
	}
	// 真部署：PBC 产物起进程并等 /healthz；Agent 产物没有进程，如实标 activated。
	//
	// 落账顺序（#41）：**先写批次，再部署，成功一个补一条 progress**。
	// 以前是先部署、全部成功后才写批次：中途失败时前面几条 deploy.succeeded 已经落进单元账本，
	// 却没有任何批次引用它们，进程又被收回——账本上留下一串「success 的死地址」，而且只会累加。
	// 现在失败也有记录：已起的进程逐个收回，每个都补一条 deploy.rolledback，再补一条 release.batch.failed。
	b := store.ReleaseBatch{
		Proj: proj, Env: env, Mode: mode, Units: locked,
		By: string(c.Role), At: stampNow(), Status: "active",
		SourceBatch: sourceBatch, Canary: canary,
	}
	// 批次在公共账本里：单元自己的账本也要先存在（失败的单元同样要有撤销事实可落）。
	rel := s.sharedLog()
	if err := s.recordReleaseBatch(r.Context(), &b); err != nil {
		return releaseBatchView{}, err
	}
	id := b.ID
	// fail 收尾一次失败：停进程、逐条撤销已落的部署事实、把批次标成 failed，然后把原因报给调用方。
	//
	// batchIndex 指出分批放量里没过的是哪一批（全量传 -1，失败事实里就没有这个字段）。
	// stop 策略下它就是「停在哪」；continue 策略下它是第一个没过的批次，整批仍标 failed。
	fail := func(reason string, batchIndex int) (releaseBatchView, error) {
		for i := range b.Units {
			l := &b.Units[i]
			if l.URL == "" || !l.Binary {
				continue
			}
			s.Pipe.Stop(l.ID, env)
			// 撤销事实落在单元自己的账本里（部署事实就在那儿）；落不进去就如实报，不吞。
			rb := map[string]any{"url": l.URL, "batch": id, "reason": reason, "at": stampNow()}
			if _, err := s.Log.Append(r.Context(), l.ID, store.FactDeployRolledback, string(c.Role), rb); err != nil {
				slog.Warn("发布失败后撤销部署事实没落账", "unit", l.ID, "url", l.URL, "err", err)
			}
			// 头号嫌疑自查：fail 之前同 pbc 的旧 env 进程有没有被收掉。
			// 没收掉的话，新进程可能根本没起在自己的键上（#41 自测遇过：进程还在应答，账本却说是回滚了）。
			if s.Pipe != nil {
				slog.Info("发布失败收尾后核对进程是否还在", "unit", l.ID, "env", env, "alive", s.Pipe.Alive(l.ID, env))
			}
			l.Status = "rolledback"
		}
		payload := map[string]any{"id": id, "proj": proj, "reason": reason, "at": stampNow()}
		if batchIndex >= 0 {
			payload["batchIndex"] = batchIndex
		}
		if _, err := rel.Append(r.Context(), releasesLog, store.FactReleaseFailed, string(c.Role), payload); err != nil {
			slog.Warn("批次失败事实没落账", "batch", id, "err", err)
		}
		s.publish("releases", "release.batch.failed", map[string]any{"id": id, "proj": proj})
		return releaseBatchView{}, fmt.Errorf("%w：批次 %s 没有上线：%s", errBadRequest, id, reason)
	}
	// groups 是执行分组：全量只有一个组（就是全部单元，行为与以前一致），分批按计划切。
	//
	// 每一组独立走完「起进程 → 过健康门禁 → 追加进度事实」才开始下一组；
	// 批间间隔是「上一批过完门禁之后等」，不是并发起进程——并发就退回「一次性全上」了。
	groups := canaryGroups(b.Units, canary)
	var failedBatches []int
	for gi, group := range groups {
		if gi > 0 && canary != nil {
			// 批间等待失败只可能是请求被取消：此时前面几批已经上线，
			// 按「停在第几批」收尾，不装作后面几批也发了。
			if err := s.canaryWait(r.Context(), time.Duration(canary.IntervalSeconds)*time.Second); err != nil {
				reason := fmt.Sprintf("第 %d 批已上线，批间等待时请求被取消（%v），停在这个比例；已上线的单元仍可整批回滚", gi, err)
				if _, ferr := rel.Append(r.Context(), releasesLog, store.FactReleaseFailed, string(c.Role),
					map[string]any{"id": id, "proj": proj, "reason": reason, "at": stampNow(), "batchIndex": gi - 1}); ferr != nil {
					slog.Warn("批次失败事实没落账", "batch", id, "err", ferr)
				}
				s.publish("releases", "release.batch.failed", map[string]any{"id": id, "proj": proj})
				return releaseBatchView{}, fmt.Errorf("%w：批次 %s 停在第 %d 批：%s", errBadRequest, id, gi, reason)
			}
		}
		if err := s.deployCanaryGroup(r, c, &b, group, gi, env, proj, id, canary != nil, builtBy, byID); err != nil {
			if canary == nil {
				// 全量：与以前完全一样，整批收回。
				return fail(err.Error(), -1)
			}
			failedBatches = append(failedBatches, gi)
			if canary.OnFailure != store.CanaryContinue {
				// stop：停在已放量比例。已上线的不动（它们正是已放量的部分），
				// 批次在账本上标 failed，随时可以整批回滚。
				reason := fmt.Sprintf("第 %d 批（%s）没有通过：%s；停在已放量比例，已上线的单元仍可整批回滚",
					gi+1, canaryBatchNames(b.Units, group), err.Error())
				if _, ferr := rel.Append(r.Context(), releasesLog, store.FactReleaseFailed, string(c.Role),
					map[string]any{"id": id, "proj": proj, "reason": reason, "at": stampNow(), "batchIndex": gi}); ferr != nil {
					slog.Warn("批次失败事实没落账", "batch", id, "err", ferr)
				}
				s.publish("releases", "release.batch.failed", map[string]any{"id": id, "proj": proj})
				return releaseBatchView{}, fmt.Errorf("%w：批次 %s 停在第 %d 批：%s", errBadRequest, id, gi+1, reason)
			}
			// continue：后批继续跑，但整批最终仍是 failed，Reason 点名失败的那一批。
			// 这一批失败的原因不逐个落失败事实（那会让批次状态被反复改写），
			// 统一在上面的循环结束后落一条，点名每一批没过的批次。
			slog.Warn("分批放量：这一批没成，按 continue 继续后批", "batch", id, "batchIndex", gi, "err", err)
		}
	}
	if len(failedBatches) > 0 {
		// continue 策略跑完了全部批次，但有批次没过：整批 failed，Reason 点名这些批次。
		names := make([]string, 0, len(failedBatches))
		for _, gi := range failedBatches {
			names = append(names, fmt.Sprintf("第 %d 批（%s）", gi+1, canaryBatchNames(b.Units, groups[gi])))
		}
		reason := strings.Join(names, "、") + " 没有通过，按 continue 继续跑完了后批；这一批整体仍算失败，已上线的单元可整批回滚"
		if _, err := rel.Append(r.Context(), releasesLog, store.FactReleaseFailed, string(c.Role),
			map[string]any{"id": id, "proj": proj, "reason": reason, "at": stampNow(), "batchIndex": failedBatches[0]}); err != nil {
			slog.Warn("批次失败事实没落账", "batch", id, "err", err)
		}
		s.publish("releases", "release.batch.failed", map[string]any{"id": id, "proj": proj})
		// 响应与账本同一个结论：整批 failed。不把「有批次没成」写成 active——
		// 调用方拿这份响应去刷新页面，两个地方说的必须是一件事。
		b.Status, b.Reason = "failed", reason
		// 内存里也记上没过的批次，响应里的 canaryStatus 才不会把失败批画成「未开始」；
		// 账本那一份由上面的失败事实带着 batchIndex 重放得出。
		b.FailedBatches = append([]int{}, failedBatches...)
		return s.releaseBatchView(r, b, byID), nil
	}
	// 上线之后复核一遍：同一单元别的环境还可能也在跑（#19），前一次部署在新进程起来之后
	// 死掉了，这里才看得见。死了的落 deploy.lost——账本不能明明记着 success、
	// 现实里进程已经没了，还一声不吭（宪法 I：事实日志是唯一权威；判不了就说判不了）。
	// 部署器自己看得到的（登记表里那份）不算「lost」：那是正常换版本留下的。
	s.reviewReleasedUnits(r, c, &b, env, id)
	s.triggerObservabilitySync(r.Context(), proj, env, id, string(c.Role))
	s.publish("releases", "release.batch.created", map[string]any{"id": id, "proj": proj})
	opsOK = true
	return s.releaseBatchView(r, b, byID), nil
}

// deployCanaryGroup 执行一组单元（全量时就是整批）：
// 逐个起进程 → 部署器内部等 /healthz → 落部署事实 → 追加带 batchIndex 的进度事实。
//
// group 是 b.Units 的下标；canary 为真时进度事实带 batchIndex（分批放量的证据），
// 全量时不带——全量的进度事实与以前逐字节一致，老账本重放结果不变。
func (s *Server) deployCanaryGroup(r *http.Request, c reqCtx, b *store.ReleaseBatch, group []int, gi int, env, proj, id string, canary bool, builtBy map[string]string, byID map[string]store.Unit) error {
	rel := s.sharedLog()
	for _, i := range group {
		l := &b.Units[i]
		if !l.Binary {
			l.Status = "activated"
			continue
		}
		out, err := s.Pipe.Deploy(r.Context(), l.ID, env, l.Commit, l.Digest, true, l.Execution)
		if err != nil {
			// 产物找不到时把「谁算出这个 digest、仓库在哪」一起报出来：
			// 换 ARTIFACT_DIR 或清掉目录后重启，账本还在、字节没了——
			// 这句话要能让人一眼看出是哪一头没对上（#52）。
			where := fmt.Sprintf("仓库根 %s", s.Pipe.Root())
			if src := builtBy[l.ID]; src != "" {
				where += " · digest 出自 " + src
			} else {
				where += " · 账本里没有产出该 digest 的 build.succeeded"
			}
			return fmt.Errorf("部署 %s（%s）失败：%s；%s", l.Name, l.Commit, err.Error(), where)
		}
		l.URL, l.RuntimeID, l.Status = out.URL, out.RuntimeID, "deployed"
		if env == "SIT" && byID[l.ID].Profile == domain.ProfileMaterialInbound {
			l.BrowserURL = materialURL(l.ID, env) + "?commit=" + l.Commit
		}
		// 部署事实落在单元自己的账本里：这条线的「谁在哪个环境、部署了哪个字节」可查。
		// batch 让每条部署都能被某个批次认领——这是 #41 里那些「无批次引用的 success」不再出现的原因。
		d := store.Deploy{ID: "release", Tag: l.Tag, Commit: l.Commit, URL: out.URL, Env: env,
			At: stampNow(), By: string(c.Role), Status: "success", Batch: id}
		if _, err := s.Log.Append(r.Context(), l.ID, store.FactDeploySucceeded, string(c.Role), d); err != nil {
			return fmt.Errorf("部署 %s 已起进程，但部署事实没落进账本：%s", l.Name, err.Error())
		}
		progress := map[string]any{"id": id, "proj": proj, "unit": l.ID, "url": out.URL, "runtimeId": out.RuntimeID, "at": stampNow()}
		if canary {
			// 分批才写 batchIndex：重放时据此算出「已放量 N/M」与每批状态。
			// 内存里的这一份也记上，响应里的 canaryStatus 才和重放出来的结论一致。
			progress["batchIndex"] = gi
			idx := gi
			l.BatchIndex = &idx
		}
		if _, err := rel.Append(r.Context(), releasesLog, store.FactReleaseProgress, string(c.Role), progress); err != nil {
			// progress 只是「这一批已经上到第几个」，丢了不影响真相（部署事实 + 批次都在）；
			// 但账本不全会让人以为没上，宁可让发布失败、由人决定重发。
			return fmt.Errorf("部署事实已落账，但批次进度没记上：%s", err.Error())
		}
	}
	return nil
}

// reviewReleasedUnits 在整批上线之后复核一遍进程还在不在，死了的落 deploy.lost。
//
// 按单元而不是按批复核：一批过完门禁、后面几批再起进程时，前面那批可能已经被同
// (单元, 环境) 的新进程换掉——只在最后看一眼，才看得见这件事。
func (s *Server) reviewReleasedUnits(r *http.Request, c reqCtx, b *store.ReleaseBatch, env, id string) {
	for i := range b.Units {
		l := &b.Units[i]
		if l.URL == "" || !l.Binary || liveURL(r.Context(), l.URL) {
			continue
		}
		if s.Pipe != nil && s.Pipe.Alive(l.ID, env) {
			continue
		}
		reason := "批次上线复核：地址不再应答"
		rb := map[string]any{"url": l.URL, "batch": id, "reason": reason, "at": stampNow()}
		if _, err := s.Log.Append(r.Context(), l.ID, store.FactDeployLost, string(c.Role), rb); err != nil {
			slog.Warn("部署进程不见了，deploy.lost 没落账", "unit", l.ID, "url", l.URL, "err", err)
		}
		l.Status = "lost"
	}
}

// rollback 整批回滚。批次是发布单位：只回一半会留下说不清的组合。
func (s *Server) rollback(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActTag); err != nil {
		return err
	}
	proj := r.PathValue("id")
	var in struct {
		RestoreSnapshot bool              `json:"restoreSnapshot"`
		SnapshotRefs    map[string]string `json:"snapshotRefs"`
		SnapshotRef     string            `json:"snapshotRef"`
		ID              string            `json:"id"`
		Note            string            `json:"note"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in); err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	rv, err := s.loadReleases(r.Context())
	if err != nil {
		return err
	}
	var b *store.ReleaseBatch
	for i := range rv.Batches {
		if rv.Batches[i].ID == in.ID && rv.Batches[i].Proj == proj {
			b = &rv.Batches[i]
		}
	}
	if b == nil {
		return fmt.Errorf("%w：批次 %s 不存在", errNotFound, in.ID)
	}
	targets, err := s.resolveProjectReleaseEnvs(r.Context(), proj)
	if err != nil {
		return err
	}
	cfg, enabled := targets.lookup(b.Env)
	if !enabled && len(targets.Envs) > 0 {
		return errBadRequest
	}
	r = withReleaseTarget(r, cfg)
	if cfg.Production() || b.Env == "生产" {
		if err := s.requireProdRelease(r.Context(), c, proj); err != nil {
			return err
		}
	}
	if b.Remote.Joint() {
		return s.rollbackJoint(w, r, string(c.Role), *b, in.RestoreSnapshot, in.SnapshotRefs, in.SnapshotRef)
	}
	if b.Remote != nil {
		if b.Remote.Provider == "ssh" {
			uv, err := s.loadUnits(r.Context())
			if err != nil {
				return err
			}
			byID := map[string]store.Unit{}
			for _, u := range uv.Units {
				if u.Proj == proj {
					byID[u.ID] = u
				}
			}
			res, err := s.executeSSHSITRollback(r, c, proj, *b, in.Note, byID)
			if err != nil {
				return err
			}
			writeJSON(w, http.StatusOK, res)
			return nil
		}
		if !s.gitLabSIT.matches(*b) || b.Status != "active" {
			return fmt.Errorf("%w：此远端批次当前无法回滚", errBadRequest)
		}
		rbUnitID := ""
		if len(b.Units) > 0 {
			rbUnitID = b.Units[0].ID
		}
		_, finishOps, opsErr := s.prepareWorkerRun(r.Context(), "x-ops", rbUnitID, "", "SIT 回滚",
			fmt.Sprintf("GitLab SIT 回滚批次 %s", b.ID))
		if opsErr != nil {
			return opsErr
		}
		opsOK := false
		defer func() { finishOps(opsOK, 0) }()
		batch := store.ReleaseBatch{Proj: proj, Env: b.Env, Mode: b.Mode, By: string(c.Role), At: stampNow()}
		if err := s.recordGitLabRelease(r, c, &batch, b.ID); err != nil {
			return err
		}
		opsOK = true
		writeJSON(w, http.StatusAccepted, batch)
		return nil
	}
	if b.Status == "rolledback" {
		return fmt.Errorf("%w：批次 %s 已经回滚过", errBadRequest, in.ID)
	}
	rbUnitID := ""
	if len(b.Units) > 0 {
		rbUnitID = b.Units[0].ID
	}
	_, finishOps, opsErr := s.prepareWorkerRun(r.Context(), "x-ops", rbUnitID, "", b.Env+" 回滚",
		fmt.Sprintf("项目 %s 回滚批次 %s", b.Proj, b.ID))
	if opsErr != nil {
		return opsErr
	}
	opsOK := false
	defer func() { finishOps(opsOK, 0) }()
	if s.Pipe != nil {
		for _, u := range b.Units {
			// 停进程只认这条批次冻结的实例：同单元后来换的版本不会被顺手收掉。
			// 不能退回按 (pbc, env) 停——批次账本的写入顺序不代表进程身份，
			// 回滚旧批次会误杀新批次刚起的进程（#41 自测遇过）。
			//
			// 这里用 live 版认人：分批放量中途失败时批次已是 failed，但已放量那几批的进程
			// 特意留着（「停在已放量比例」），整批回滚必须收得掉它们（#IL2RJ2）。
			if instance, ok := s.releaseUnitLiveInstance(*b, u); ok {
				s.Pipe.Dep.StopRuntime(u.ID, b.Env, instance.RuntimeID)
			}
			if u.URL == "" || !u.Binary {
				continue
			}
			// 回滚同样要撤销单元账本里的那条部署事实：否则单元账本永远停在「成功上线」（#41）。
			rb := map[string]any{"url": u.URL, "batch": b.ID, "reason": "整批回滚：" + in.Note, "at": stampNow()}
			if _, err := s.Log.Append(r.Context(), u.ID, store.FactDeployRolledback, string(c.Role), rb); err != nil {
				slog.Error("回滚：撤销事实没落账", "unit", u.ID, "err", err)
				return err
			}
			slog.Info("回滚：撤销事实已落账", "unit", u.ID, "batch", b.ID)
			// 进程账要留痕：回滚之后登记表里还认不认得这个 (pbc, env)，日志里说清楚。
			// 「接口回 200 但进程还在应答」只有靠这一行才能区分是「没收」还是「别的进程在应答」。
			slog.Info("回滚：部署事实已撤销", "unit", u.ID, "env", b.Env, "url", u.URL, "alive", s.Pipe.Alive(u.ID, b.Env))
		}
	}
	// 回滚写两份账：单元账本上的撤销事实（上面）与公共账本上的批次回滚。
	// 公共账本同样要从前缀里找出来——以前拿主账本写，隔离实例上接口回 200 却没落账（#41 自测遇过）。
	rel := s.sharedLog()
	if err := rel.Ensure(r.Context(), releasesLog); err != nil {
		return err
	}
	if _, err := rel.Append(r.Context(), releasesLog, store.FactReleaseRollback, string(c.Role),
		map[string]any{"id": b.ID, "proj": b.Proj, "by": string(c.Role), "at": stampNow(), "note": in.Note}); err != nil {
		return err
	}
	s.publish("releases", "release.batch.rolledback", map[string]any{"id": b.ID})
	s.triggerObservabilitySync(r.Context(), b.Proj, b.Env, b.ID, string(c.Role))
	opsOK = true
	writeJSON(w, http.StatusOK, map[string]any{"id": b.ID, "status": "rolledback"})
	return nil
}

// recordReleaseBatch 落一条发布批次并分配批次号。
//
// 号码在锁里分配（#并发）：两个请求同时发布，读到的「已有最大号」可能一样，
// 于是发出同一个号——回滚时捞到哪个批次就说不清。取「已有最大号 + 1」而不是
// 「个数 + 1」：失败批次也留在账上（#41），按个数数会把同一个号发两次。
func (s *Server) recordReleaseBatch(ctx context.Context, batch *store.ReleaseBatch) error {
	s.releaseMu.Lock()
	defer s.releaseMu.Unlock()
	rel := s.sharedLog()
	if err := rel.Ensure(ctx, releasesLog); err != nil {
		return err
	}
	view, err := s.loadReleases(ctx)
	if err != nil {
		return err
	}
	if batch.Remote.Joint() {
		for _, prior := range view.Batches {
			if prior.Proj != batch.Proj || prior.Env != batch.Env || !prior.Remote.Joint() {
				continue
			}
			if prior.Status == "pending" {
				return fmt.Errorf("%w：已有待处理联合发布批次", errBadRequest)
			}
			if prior.Status == "active" {
				if prior.Remote.DeployMode != batch.Remote.DeployMode {
					return fmt.Errorf("%w：目标环境已有不同部署模式", errBadRequest)
				}
				batch.Remote.PreviousBatch = prior.ID
			}
		}
	}
	batch.ID = s.nextBatchID(ctx, batch.Proj)
	_, err = rel.Append(ctx, releasesLog, store.FactReleaseBatch, batch.By, *batch, store.AppendCondition{AfterSeq: view.Seq})
	return err
}

// nextBatchID 生成 REL-YYYYMMDD-NN：同一项目当天按顺序编号。调用方必须已持有 releaseMu。
func (s *Server) nextBatchID(ctx context.Context, proj string) string {
	day := time.Now().Format("20060102")
	view, err := s.loadReleases(ctx)
	max := 0
	if err == nil {
		for _, b := range view.Batches {
			if b.Proj != proj {
				continue
			}
			if n, err := strconv.Atoi(b.ID[strings.LastIndex(b.ID, "-")+1:]); err == nil && strings.Contains(b.ID, day) && n > max {
				max = n
			}
		}
	}
	return fmt.Sprintf("REL-%s-%02d", day, max+1)
}

// liveURL 探一次部署地址是否还活着：账本说「部署过这个字节」，进程还在不在是执行侧的事实，
// 两边都要说清楚（宪法 I）。编排页据此区分「在线」与「进程不在」，而不是拿账本当进程真相（#29）。
func liveURL(ctx context.Context, u string) bool {
	if u == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(u, "/")+"/healthz", nil)
	if err != nil {
		return false
	}
	resp, err := (&http.Client{Timeout: 800 * time.Millisecond}).Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<12))
	return resp.StatusCode == http.StatusOK
}

func stampNow() string { return time.Now().Format("01-02 15:04") }
