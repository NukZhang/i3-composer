package bff

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// v2.3 的读写在两条独立账本线上：
//
//	units —— 交付单元构成（pbc/agent/hybrid）与项目级 BRD
//	agents —— 数字员工的定义、评测、发布、灰度
//
// 这两条线不塞进每个 PBC 的日志，因为它们是项目级/全局资产；
// 但读取仍是同一个原则：Load → Project → 输出，不持有状态。

const (
	unitsLog  = "units"
	agentsLog = "agents"
)

// loadUnits 读单元登记。登记与 BRD 版本线是项目级资产、落在服务主账本上
// （见 release.go 的 sharedLog）：隔离实例里 s.Log 是本实例账本，
// 拿它去读只能读到种子与 BRD，本实例刚登记的单元反而查不到（#161 验收第 1 条）。
func (s *Server) loadUnits(ctx context.Context) (*store.UnitsView, error) {
	return s.sharedLog().LoadUnitsView(ctx)
}

// requireRegisteredUnit 判单元是否在登记里。只看登记投影，不重放单元账本：
// 首次写入本账的入口（保存制品、建单）用得到它，而那时本账可能还只有 seed 与 BRD。
func (s *Server) requireRegisteredUnit(ctx context.Context, pbc string) error {
	return s.unitRegisteredIn(ctx, pbc)
}

// unitRegisteredIn 只查登记，不重放单元账本。建单这类会紧接着写本账的入口用它：
// 本项目账本本来可能是空的，此时单元重放只会是一条 unit.created（见 v23 的建单），
// 但要读的是登记这件事本身，从主账本的 units 投影里查就够了（#161 验收在隔离实例上遇过）。
func (s *Server) unitRegisteredIn(ctx context.Context, pbc string) error {
	facts, err := s.sharedLog().Load(ctx, unitsLog)
	if err != nil {
		return err
	}
	uv, err := store.ProjectUnits(facts)
	if err != nil {
		return err
	}
	for _, unit := range uv.Units {
		if unit.ID != pbc {
			continue
		}
		return nil
	}
	// 措辞与清单读取那条保持一致：同一个原因，别让调用方按两句话写两个分支。
	return fmt.Errorf("%w：所选项目下没有 PBC %s", errNotFound, pbc)
}

func (s *Server) registeredUnit(ctx context.Context, pbc string) (store.Unit, error) {
	uv, err := s.loadUnits(ctx)
	if err != nil {
		return store.Unit{}, err
	}
	for _, unit := range uv.Units {
		if unit.ID == pbc {
			return unit, nil
		}
	}
	return store.Unit{}, fmt.Errorf("%w：单元 %s 不存在", errNotFound, pbc)
}

func (s *Server) loadAgents(ctx context.Context) (*store.AgentsView, error) {
	facts, err := s.Log.Load(ctx, agentsLog)
	if err != nil {
		return nil, err
	}
	return store.ProjectAgents(facts)
}

// ---------- 视图 ----------

// UnitProgress 是侧栏用的单元摘要：构成 + HEAD + tag。
type UnitProgress struct {
	store.Unit
	DeleteFailed bool          `json:"deleteFailed,omitempty"`
	Head         string        `json:"head"`
	HeadTag      string        `json:"headTag,omitempty"` // HEAD 上的 tag；空 = 还没进发布编排池
	Line         string        `json:"line"`
	Tags         []string      `json:"tags"`
	Commits      int           `json:"commits"`
	Deploys      int           `json:"deploys"`
	Items        int           `json:"items"`
	Agent        *domain.Agent `json:"agent,omitempty"`
}

// gateSet 是 /api/state 额外给出的门禁结论：服务侧 4 闸 / Agent 侧 4 闸。
// 它由 domain 的纯函数算出，前端只展示，不重新判定。
type gateSet struct {
	PBC   []domain.Gate `json:"pbc,omitempty"`
	Agent []domain.Gate `json:"agent,omitempty"`
	All   []domain.Gate `json:"all"`
}

type stateView struct {
	BrowserVerifyStatus *browserVerifyStatus `json:"browserVerifyStatus,omitempty"`
	*store.View
	Agent          *domain.Agent          `json:"agent,omitempty"`
	Gates          gateSet                `json:"gates"`
	TestApp        *pbcAppView            `json:"testApp,omitempty"`
	SpecHead       *specHeadView          `json:"specHead,omitempty"`
	StructureGates map[string]domain.Gate `json:"structureGates,omitempty"`
	// Events 是经 pub/sub 收到的事件（收发闭环的证据）。
	Events []store.EventRecord `json:"events,omitempty"`
	// Invalidated 说明工作区里的未提交草稿让 HEAD 的哪些证据失效（#IL0GEU）。
	// 没有草稿时不出现：此时旧证据仍然对得上 HEAD，不该被当成失效。
	Invalidated *invalidatedEvidence `json:"invalidated,omitempty"`
	// CheckAIReviewStatus 反映验证页 AI 协助预审的后台进度（#IL1ZDQ）。
	CheckAIReviewStatus *checkAIReviewStatus `json:"checkAiReviewStatus,omitempty"`
	// ItemReviews 是各工作项在当前 HEAD 上的 AI 评审结论（Gitee #IL2RJC）。
	// 验证页的「打 tag」按钮据此在 Verify 未过时保持不可用：前端不能只看
	// 自己那份 guidance，否则换一台浏览器就能绕过。
	ItemReviews map[string]itemReviewView `json:"itemReviews,omitempty"`
	// ItemStageKeys 是五步键的顺序（后端 domain.ItemStages 的同一份）。
	// 页面用它对齐步骤条，不必自己再写一遍顺序。
	ItemStageKeys []string `json:"itemStageKeys,omitempty"`
	// AIDrafts 是单元里 AI 生成草稿的「未确认 / 过期」结论（Gitee #IL2RJF）。
	// 过期只在这里算：DF 指向的上游已经有更新的确认版本就算过期，
	// 账本里不写「过期」事实——历史不能被后来的事实改写。
	AIDrafts []aiDraftView `json:"aiDrafts,omitempty"`
	// AI 是 AI 生成能力在服务端的可用状态：model 未配置时页面直接说清，
	// 不让「点了没反应」冒充「生成失败」。
	AI aiDraftAvailability `json:"ai"`
	// PBCDesign 与 UpstreamDrift 供两段式 AD（PBC 级详细 AD）在无 AD 版本或骨架态下也能展示上游就绪与漂移提示（#IL5UIB）。
	PBCDesign     *adPBCDesignStatus      `json:"pbcDesign,omitempty"`
	UpstreamDrift *domain.ADUpstreamDrift `json:"upstreamDrift,omitempty"`
}

// aiDraftAvailability 是 /api/state 上 AI 生成能力的可用状态。
type aiDraftAvailability struct {
	// Model 是实际生效的模型名；空表示模型网关没配。
	Model string `json:"model,omitempty"`
	// Configured 即「WorkerModel != nil」，与接口拒绝的口径一致。
	Configured bool `json:"configured"`
	// Running 是各制品正在跑的生成进度（key=artifact）。
	Running map[string]aiDraftRun `json:"running,omitempty"`
	// Stale 是各制品「最新一版已经过期」的标记（key=artifact）。
	Stale map[string]bool `json:"stale,omitempty"`
}

// aiDraftView 是某一版 AI 生成草稿的读时状态。
type aiDraftView struct {
	Artifact string `json:"artifact"`
	Version  string `json:"version"`
	// Confirmed 只有在同制品已有 accepted 版本、且它就是这一版时为 true。
	Confirmed bool `json:"confirmed"`
	// Stale 为 true 时 StaleOn 说明「基于哪一版、当前是哪一版」。
	Stale   bool                  `json:"stale"`
	StaleOn []domain.StaleAIInput `json:"staleOn,omitempty"`
	// Text 是「基于 X，当前是 Y」的一句话；没有过期时为空。
	Text string `json:"text,omitempty"`
	Note string `json:"note,omitempty"`
	By   string `json:"by,omitempty"`
	At   string `json:"at,omitempty"`
}

// itemReviewView 是单个工作项在 HEAD 上的评审归因：结论、是否过期、是否正等着打 tag。
type itemReviewView struct {
	ID            string `json:"id"`
	ReviewVerdict string `json:"reviewVerdict,omitempty"`
	ReviewStale   bool   `json:"reviewStale,omitempty"`
	ReadyForTag   bool   `json:"readyForTag,omitempty"`
}

// invalidatedEvidence 是「旧证据不再代表当前工作区」的一份结论。
// 只列真的会被草稿改变的证据：测试、镜像、预览。人工验收清单与提交绑定，
// 新草稿没有提交号，谈不上「清单失效」——它只是没有新提交可验。
type invalidatedEvidence struct {
	Draft   string `json:"draft"`
	Tests   bool   `json:"tests"`
	Builds  bool   `json:"builds"`
	Preview bool   `json:"preview"`
	Reason  string `json:"reason"`
}

func (s *Server) stateWithAgent(ctx context.Context, v *store.View, proj string) (stateView, error) {
	sv := stateView{View: v, BrowserVerifyStatus: s.browserStatus(v.PBC)}
	sv.SpecHead = projectSpecHead(v)
	sv.CheckAIReviewStatus = s.getCheckAIReviewStatus(v.PBC)
	sv.ItemStageKeys = domain.ItemStageKeys()
	// AI 生成草稿的未确认 / 过期是读时判断（Gitee #IL2RJF）：只在这里算，
	// 不往账本写「过期」。算不出来（读不到 BRD）时整块不出现，页面回落到
	// 版本线自身的 source / st，而不是显示一个猜的结论。
	if drafts, err := s.aiDraftViews(ctx, v, proj); err == nil {
		sv.AIDrafts = drafts
	}
	sv.AI = s.aiDraftAvailability(proj, v.PBC, sv.AIDrafts)
	if len(v.Commits) > 0 {
		facts, err := s.Log.Load(ctx, v.PBC)
		if err != nil {
			return sv, err
		}
		for _, it := range verifyReviewItemsForHead(v, facts, v.Commits[0].No) {
			if sv.ItemReviews == nil {
				sv.ItemReviews = map[string]itemReviewView{}
			}
			sv.ItemReviews[it.ID] = itemReviewView{
				ID: it.ID, ReviewVerdict: it.ReviewVerdict, ReviewStale: it.ReviewStale, ReadyForTag: it.ReadyForTag,
			}
		}
	}
	// 新提交产生后若 AI 预审仍停在旧提交，不向页面暴露过期的预审结果。
	if len(v.Commits) > 0 && v.CheckCommit != "" && v.CheckAIReviewCommit != v.CheckCommit {
		v.CheckAIReviews = nil
		v.CheckAIReviewCommit = ""
	}
	// 经 pub/sub 收到的事件：附在视图上，页面能看见「事件真的回来了」。
	sv.Events = s.eventsFor(ctx, v.PBC)
	// 单元构成以 units 日志（注册表）为准：PBC 自己的日志可能早于 v2.3，
	// 里面没有 unit.created；这时不能把 Agent 单元当成纯 PBC 来判。
	if uv, err := s.loadUnits(ctx); err != nil {
		return sv, err
	} else {
		for _, u := range uv.Units {
			if u.ID == v.PBC {
				proj = u.Proj
				v.Kind, v.AgentID = u.Kind, u.AgentID
				if u.Name != "" {
					v.Name = u.Name
				}
				break
			}
		}
	}
	kind := domain.ParseKind(v.Kind)
	if kind == domain.KindPBC {
		sv.Gates.All = s.pbcGates(ctx, v, proj)
		sv.StructureGates = make(map[string]domain.Gate, len(v.Commits))
		for _, commit := range v.Commits {
			sv.StructureGates[commit.No] = v.StructureGate(commit.No)
		}
	}
	if v.AgentID == "" {
		if kind != domain.KindPBC {
			sv.Gates.All = serviceCommitGates(v)
		}
		return sv, nil
	}
	av, err := s.loadAgents(ctx)
	if err != nil {
		return sv, err
	}
	a := av.Agents[v.AgentID]
	sv.Agent = a
	switch kind {
	case domain.KindAgent:
		sv.Gates.Agent = domain.AgentGates(a)
		sv.Gates.All = sv.Gates.Agent
	case domain.KindHybrid:
		sv.Gates.PBC = serviceCommitGates(v)
		sv.Gates.Agent = domain.AgentGates(a)
		var svc domain.SvcVerify
		if v.SvcVerify != nil {
			svc = *v.SvcVerify
		}
		// 组合单元的服务侧用验收清单替换「原型还原」，与原型 renderVerifyHybrid 一致。
		// 按 key 过滤而不是截前三条：闸表长短会变（#95 加了「符合规格」），
		// 按下标截会把新闸悄悄丢掉。
		pbc3 := make([]domain.Gate, 0, len(sv.Gates.PBC))
		for _, g := range sv.Gates.PBC {
			if g.Key == "visual" {
				continue
			}
			pbc3 = append(pbc3, g)
		}
		sv.Gates.All = domain.HybridGates(pbc3, svc, sv.Gates.Agent)
	}
	return sv, nil
}

func (s *Server) pbcGates(ctx context.Context, v *store.View, proj string) []domain.Gate {
	var commit string
	if len(v.Commits) != 0 {
		commit = v.Commits[0].No
	}
	g := append(serviceCommitGates(v), v.StructureGate(commit))
	if commit != "" {
		g = append(g, domain.E2EGate(v.E2EEvidenceFor(commit)))
	}
	if gate, ok := migrationGate(v); ok {
		g = append(g, gate)
	}
	return append(g, s.verificationGates(ctx, v, proj, commit)...)
}

func serviceCommitGates(v *store.View) []domain.Gate {
	if len(v.Commits) == 0 {
		return nil
	}
	head := v.Commits[0]
	n := v.VisualUnhandledFor(head.No)
	gates := domain.CheckCommit(head, v.Versions, n)
	if n != nil {
		d := v.VisualDiffsByCommit[head.No]
		for i, g := range gates {
			if g.Key == "visual" {
				gates[i].Detail = domain.VisualGateDetail(*n, len(d.Pages), d.MaxDiffRatio)
			}
		}
	}
	return gates
}

// state 返回完整投影：版本线、提交线、部署、批注、工作项，外加 v2.3 的
// 交付单元构成与门禁结论。
//
// 注意：这不是另一份真相——它就是 Project(facts) 的输出，和 /overview 同源。
func (s *Server) state(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	// 不带 pbc 不许回落某个默认单元（#43）：那是「拿另一个单元的完整答案冒充这个问题的答案」。
	// 前端在 S.pbcId 为空时根本不发这个请求，套件全部显式带参——去掉默认不影响谁。
	if strings.TrimSpace(r.URL.Query().Get("pbc")) == "" {
		return fmt.Errorf("%w：/api/state 需要 ?pbc=<单元 id>", errBadRequest)
	}
	// 注册表里没有的 id 是 404，和 /api/replay 一致；只有「在注册表里、日志还空」才回 200 空投影——
	// 那才是「刚建好还没事实」，和「id 写错了」必须分得开。
	unit, err := s.registeredUnit(r.Context(), c.PBC)
	if err != nil {
		return err
	}
	// 这里才是 /api/state 真正的投影出口：v3 起 v23.state 覆盖了 v2 的 state，
	// 对账必须挂在这一层，否则前端永远看不到失败（#53）。
	// 走 loadState 而不是 load：读的时候先把 Dapr 已终态但账本仍 running 的执行项补落失败事实。
	v, err := s.loadState(r, c.PBC)
	if err != nil {
		return err
	}
	sv, err := s.stateWithAgent(r.Context(), v, unit.Proj)
	if err != nil {
		return err
	}
	if isGenericPBC(unit) && sv.SpecHead == nil {
		testApp := s.pbcTestView(r, unit, v)
		sv.TestApp = &testApp
	}
	if pending := domain.Drafts(v.Versions); len(pending) > 0 {
		if ev := invalidatedFromDrafts(pending); ev != nil {
			sv.Invalidated = ev
		}
	}
	// 读时对账（Gitee #IL3GBO B15）：应用重启后本机子进程已回收，但事实账本保持不可变仍记 deploy.succeeded。
	// 这里在浅拷贝视图上核对当前部署器托管表，把已不在运行的本机部署投影为 status="lost"（保留 ledgerStatus="success"）
	// 并附明确原因，不往账本追加合成事实，避免污染账本与多实例互相写坏。
	if len(sv.View.Deploys) > 0 {
		viewCopy := *sv.View
		viewCopy.Deploys = s.reconcileLocalDeploys(unit, sv.View.Deploys)
		sv.View = &viewCopy
	}
	if pbcDesign, drift := s.buildPBCDesignStatusAndDrift(r, c, unit, v); pbcDesign != nil {
		sv.PBCDesign = pbcDesign
		sv.UpstreamDrift = drift
	}
	writeJSON(w, http.StatusOK, sv)
	return nil
}

// isRemoteDeployEnv 判断 (unitID, env) 是否属于远端发布通道（GitLab SIT / SSH）。
// 远端进程不在本机 Deployer 托管表里，读时对账不得误判为「本机进程已不在」。
func (s *Server) isRemoteDeployEnv(unitID, env string) bool {
	if s.gitLabSIT != nil && env == "SIT" && s.gitLabSIT.unit == unitID {
		return true
	}
	if t := s.sshTarget(env); t != nil && t.matchesUnit(unitID) {
		return true
	}
	return false
}

// reconcileLocalDeploys 在读路径上把本机托管进程已不在运行的 success 部署对账为 lost + 明确原因。
//
// 纯读时计算、返回新切片：
//   - 执行侧未接入（s.Pipe == nil）时不做猜测，原样保留；
//   - 远端部署或非本机 loopback 地址不参与本机进程表对账；
//   - 仍由当前部署器托管且 URL/RuntimeID/Commit 匹配的部署维持 status="success"。
func (s *Server) reconcileLocalDeploys(unit store.Unit, deploys []store.Deploy) []store.Deploy {
	out := make([]store.Deploy, len(deploys))
	copy(out, deploys)
	if s.Pipe == nil || s.Pipe.Dep == nil {
		return out
	}
	for i := range out {
		d := &out[i]
		if d.Status != "success" || d.Env == "" || releaseHealthEndpoint(d.URL) == "" {
			continue
		}
		if s.isRemoteDeployEnv(unit.ID, d.Env) {
			continue
		}
		if inst, ok := s.Pipe.Dep.Instance(unit.ID, d.Env); ok &&
			inst.URL == d.URL &&
			(d.RuntimeID == "" || inst.RuntimeID == d.RuntimeID) &&
			(d.Commit == "" || inst.Commit == d.Commit) {
			continue
		}
		d.LedgerStatus = d.Status
		d.Status = "lost"
		d.Reason = s.localProcessMissingReason(unit.ID, d.Env, d.Commit, "", d.URL, d.RuntimeID, d.LedgerStatus)
	}
	return out
}

// invalidatedFromDrafts 把「有未提交草稿」翻译成页面能直接显示的失效结论。
// 只有代码草稿会让旧证据失效：测试、镜像与预览验的都是代码，代码没进提交，
// 这三样就代表不了当前工作区。PRD / AD / AT 之类的文档草稿不动代码树，
// 存一版需求不该把交付证据一起作废，所以它们不产生失效标注。
func invalidatedFromDrafts(drafts []domain.Version) *invalidatedEvidence {
	var code *domain.Version
	for i := range drafts {
		if drafts[i].T == domain.Code {
			code = &drafts[i]
			break
		}
	}
	if code == nil {
		return nil
	}
	return &invalidatedEvidence{
		Draft: code.V, Tests: true, Builds: true, Preview: true,
		Reason: "有未提交草稿（" + draftList(drafts) + "），测试、镜像与预览在提交前都不代表当前代码",
	}
}

// units 是侧栏的单元列表。进度来自各自的 PBC 日志，构成来自 units 日志。
func (s *Server) units(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	uv, err := s.loadUnits(r.Context())
	if err != nil {
		return err
	}
	pv, err := s.loadProjects(r.Context())
	if err != nil {
		return err
	}
	av, err := s.loadAgents(r.Context())
	if err != nil {
		return err
	}
	out := make([]UnitProgress, 0, len(uv.Units))
	for _, u := range uv.Units {
		if checkProjectAccess(pv, u.Proj, c, false) != nil {
			continue
		}
		v, err := s.Log.LoadUnitSummary(r.Context(), u.ID)
		if err != nil {
			return err
		}
		up := UnitProgress{Unit: u, Tags: v.Tags, Commits: v.CommitCount, Deploys: v.DeployCount, Items: v.ItemCount, Head: v.Head, HeadTag: v.HeadTag, Line: v.Line}
		if u.Deleting {
			if job, err := s.loadDeleteJob(r.Context(), "unit", u.ID); err == nil && job != nil && job.Status == "failed" {
				up.DeleteFailed = true
			}
		}
		if u.AgentID != "" {
			up.Agent = av.Agents[u.AgentID]
		}
		out = append(out, up)
	}
	writeJSON(w, http.StatusOK, map[string]any{"units": out})
	return nil
}

// removeUnit 作废一个交付单元：账本只追加，不物理删除——删除就是一条 unit.removed 事实。
//
// createdSeq 是 CAS：作废针对「当时看到的这一版登记」，迟到的请求不能误删同 ID 的后续登记。
// 已经作废的 id 还可以重建，重建后拿到新的 registrySeq，旧请求自然失效。
func (s *Server) removeUnit(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActPbc); err != nil {
		return err
	}
	seq, err := strconv.Atoi(r.URL.Query().Get("createdSeq"))
	if err != nil || seq < 1 {
		return fmt.Errorf("%w：作废需要当前登记序号 createdSeq（见 /api/units 的 registrySeq）", errBadRequest)
	}
	s.unitRegistryMu.Lock()
	defer s.unitRegistryMu.Unlock()
	units, err := s.loadUnits(r.Context())
	if err != nil {
		return err
	}
	id := r.PathValue("id")
	for _, unit := range units.Units {
		if unit.ID != id {
			continue
		}
		if unit.RegistrySeq != seq {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "单元登记已变化，请刷新后重新确认"})
			return nil
		}
		// 作废针对当前登记。迟到的请求不能误删同 ID 的后续登记。
		opID := fmt.Sprintf("unit/removed/%s/%d", id, unit.RegistrySeq)
		if _, err := s.sharedLog().AppendOp(r.Context(), unitsLog, opID, store.FactUnitRemoved, c.Role.String(),
			map[string]any{"id": id, "createdSeq": unit.RegistrySeq}); err != nil {
			return err
		}
		s.publish(id, store.FactUnitRemoved, map[string]any{"id": id})
		writeJSON(w, http.StatusOK, map[string]string{"id": id, "status": "removed"})
		return nil
	}
	return fmt.Errorf("%w：单元 %s 不存在", errNotFound, id)
}

var unitIDRe = regexp.MustCompile(`^[a-z][a-z0-9-]{1,23}$`)

// createUnit 建一个交付单元。构成一经确定不可改：它在账本里是三条不同的交付物。
func (s *Server) createUnit(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActPbc); err != nil {
		return err
	}
	var in struct {
		ID             string `json:"id"`
		Name           string `json:"name"`
		Code           string `json:"code"`
		Kind           string `json:"kind"`
		AgentID        string `json:"agentId"`
		Proj           string `json:"proj"`
		Profile        string `json:"profile"`
		Responsibility string `json:"responsibility"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in); err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	in.ID = strings.TrimSpace(in.ID)
	in.Name = strings.TrimSpace(in.Name)
	in.Proj = strings.TrimSpace(in.Proj)
	in.Responsibility = strings.TrimSpace(in.Responsibility)
	k := domain.ParseKind(in.Kind)
	generatedID := in.ID == "" && k == domain.KindPBC
	if generatedID {
		if in.Proj == "" {
			return fmt.Errorf("%w：请先选择项目，再创建 PBC", errBadRequest)
		}
		var random [10]byte
		rand.Read(random[:])
		in.ID = "pbc-" + hex.EncodeToString(random[:])
	}
	if !unitIDRe.MatchString(in.ID) {
		return fmt.Errorf("%w：单元 id 只能是小写字母开头的 a-z0-9-（2–24 位）", errBadRequest)
	}
	if in.Name == "" || len([]rune(in.Name)) > 40 {
		return fmt.Errorf("%w：名称必填且不超过 40 字", errBadRequest)
	}
	if len([]rune(in.Responsibility)) > 240 {
		return fmt.Errorf("%w：职责不得超过 240 字", errBadRequest)
	}
	// v3.0 起只有两种构成：pbc / agent。组合不是单元的属性——
	// 一个单元只有一个 tag，硬拆会在回滚时说不清回哪一半；
	// 「服务 + Agent 一起上」改到发布编排里勾进同一批次表达。
	if k == domain.KindHybrid {
		return fmt.Errorf("%w：不再支持 hybrid（PBC + Agent）单元：一个单元只有一个 tag，"+
			"要一起上就拆成两个单元、在发布编排里放进同一批次", errBadRequest)
	}
	if in.Kind != "" && !k.Valid() {
		return fmt.Errorf("%w：kind 只能是 pbc / agent", errBadRequest)
	}
	if in.Profile != "" && (k != domain.KindPBC || in.Profile != domain.ProfileMaterialInbound) {
		return fmt.Errorf("%w：业务实现类型无效", errBadRequest)
	}
	if k != domain.KindPBC && in.AgentID == "" {
		return fmt.Errorf("%w：agent 单元必须指定 agentId（交付的 Agent 产物）", errBadRequest)
	}
	// 交付单元挂在项目下：项目必须存在（v2.7）。
	// 老账本还没有 projects 日志：此时默认项目视为存在，升级不打断。
	if in.Proj == "" {
		in.Proj = store.DefaultProject
	}
	pv, err := s.loadProjects(r.Context())
	if err != nil {
		return err
	}
	if proj, ok := pv.ProjectByID(in.Proj); !ok {
		if !(pv.Seq == 0 && in.Proj == store.DefaultProject) {
			return fmt.Errorf("%w：项目 %s 不存在", errBadRequest, in.Proj)
		}
	} else {
		if proj.Deleting {
			return fmt.Errorf("%w：项目 %s 正在彻底删除清理中，禁止新建交付单元", errDeletingConflict, in.Proj)
		}
		if err := checkProjectAccess(pv, in.Proj, c, true); err != nil {
			// 非成员或只读成员在私有项目下新建单元必须在落账前拒绝（403 且零事实，#IL2RJE）。
			return err
		}
	}
	s.unitRegistryMu.Lock()
	defer s.unitRegistryMu.Unlock()
	uv, err := s.loadUnits(r.Context())
	if err != nil {
		return err
	}
	for _, u := range uv.Units {
		if k == domain.KindPBC && u.Kind == k.String() && u.Proj == in.Proj &&
			strings.EqualFold(strings.TrimSpace(u.Name), in.Name) {
			writeJSON(w, http.StatusConflict, map[string]string{
				"error": fmt.Sprintf("项目中已存在同名 PBC「%s」，请选择已有 PBC 或更换名称", u.Name),
			})
			return nil
		}
		if u.ID == in.ID {
			return fmt.Errorf("%w：单元 %s 已存在", errBadRequest, in.ID)
		}
	}
	if k != domain.KindPBC {
		av, err := s.loadAgents(r.Context())
		if err != nil {
			return err
		}
		if av.Agents[in.AgentID] == nil {
			return fmt.Errorf("%w：Agent %s 不存在", errBadRequest, in.AgentID)
		}
	}
	if _, removed := uv.Removed[in.ID]; generatedID && removed {
		return fmt.Errorf("%w：生成的编号与历史登记冲突", store.ErrSnapshotChanged)
	}
	// 已经有业务事实的单元复登后仍使用原账本。不能把旧项目、构成或
	// Agent 的提交和发布证明移到另一个交付物上。
	if old, removed := uv.Removed[in.ID]; removed && (old.Proj != in.Proj || old.Kind != k.String() ||
		old.AgentID != in.AgentID || old.Profile != in.Profile) {
		facts, err := s.Log.Load(r.Context(), in.ID)
		if err != nil {
			return err
		}
		for _, fact := range facts {
			if fact.Type != store.FactUnitCreated {
				return fmt.Errorf("%w：同 ID 复登会保留原账本，请沿用项目、构成及业务实现", errBadRequest)
			}
		}
	}
	code := strings.TrimSpace(in.Code)
	if code == "" {
		code = "PBC-" + strings.ToUpper(in.ID)
	}
	unit := store.Unit{
		ID: in.ID, Name: in.Name, Code: code, Kind: k.String(),
		AgentID: in.AgentID, Proj: in.Proj, Profile: in.Profile, Responsibility: in.Responsibility,
	}
	// 进程内的锁只覆盖本实例。用登记快照做 CAS，防止多实例各自通过判重后都成功。
	// 并发撞上时重读登记快照再试：登记在主账本上，别的实例（以及工作流活动）也在写它，
	// 读与写之间的空档足够让快照过期；一次不成功就放弃会让建单元偶发 409。
	var record store.Fact
	for attempt := range 4 {
		if attempt > 0 {
			time.Sleep(time.Duration(attempt) * 50 * time.Millisecond)
			if uv, err = s.loadUnits(r.Context()); err != nil {
				return err
			}
		}
		record, err = s.sharedLog().Append(r.Context(), unitsLog, store.FactUnitCreated, c.Role.String(), unit,
			store.AppendCondition{AfterSeq: uv.Seq})
		if !errors.Is(err, store.ErrSnapshotChanged) {
			break
		}
	}
	if err != nil {
		return err
	}
	// 登记表是元数据的权威。只有登记成功的请求才为单元轨迹记录这次登记，
	// 否则另一个实例被拒的请求仍可能写入同一个单元账本。
	if _, err := s.Log.Append(r.Context(), in.ID, store.FactUnitCreated, c.Role.String(), map[string]any{
		"name": in.Name, "kind": k.String(), "agentId": in.AgentID, "profile": in.Profile, "registrySeq": record.Seq,
	}); err != nil {
		slog.Warn("单元登记已落账，单元轨迹未记录登记", "unit", in.ID, "registrySeq", record.Seq, "err", err)
	}
	s.publish(in.ID, "unit.created", map[string]any{"id": in.ID})
	resp := map[string]any{"id": in.ID, "kind": k.String(), "proj": in.Proj, "profile": in.Profile, "registrySeq": record.Seq}
	if syncRes, repoErr := s.provisionUnitDefaultGitLab(r.Context(), unit, c.Role.String()); repoErr != nil {
		resp["repoError"] = repoErr.Error()
	} else if syncRes != nil {
		resp["repo"] = syncRes.Repo
		resp["repoSync"] = syncRes
	}
	writeJSON(w, http.StatusCreated, resp)
	return nil
}

// ---------- Agent ----------

type agentView struct {
	*domain.Agent
	Gates         []domain.Gate      `json:"gates"`
	Units         []string           `json:"units,omitempty"`
	Traffic       store.AgentTraffic `json:"traffic"`
	Worker        *workerStatus      `json:"worker,omitempty"`
	InvokeEnabled bool               `json:"invokeEnabled"`
}

func (s *Server) agentDTO(av *store.AgentsView, a *domain.Agent, units []string, c reqCtx) agentView {
	return agentView{Agent: a, Gates: domain.AgentGates(a), Units: units,
		Traffic: av.Traffic[a.ID], Worker: s.workerStatus(a, c), InvokeEnabled: len(s.agentInvokeDigest) != 0 && s.Exec != nil}
}

func (s *Server) agents(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	av, err := s.loadAgents(r.Context())
	if err != nil {
		return err
	}
	uv, err := s.loadUnits(r.Context())
	if err != nil {
		return err
	}
	refs := map[string][]string{}
	for _, u := range uv.Units {
		if u.AgentID != "" {
			refs[u.AgentID] = append(refs[u.AgentID], u.ID)
		}
	}
	out := make([]agentView, 0, len(av.Order))
	for _, id := range av.Order {
		a := av.Agents[id]
		if a == nil {
			continue
		}
		out = append(out, s.agentDTO(av, a, refs[id], c))
	}
	writeJSON(w, http.StatusOK, map[string]any{"agents": out})
	return nil
}

func (s *Server) agent(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	av, err := s.loadAgents(r.Context())
	if err != nil {
		return err
	}
	a := av.Agents[c.ItemID]
	if a == nil {
		return fmt.Errorf("%w：Agent %s", errNotFound, c.ItemID)
	}
	uv, err := s.loadUnits(r.Context())
	if err != nil {
		return err
	}
	var refs []string
	for _, u := range uv.Units {
		if u.AgentID == a.ID {
			refs = append(refs, u.ID)
		}
	}
	writeJSON(w, http.StatusOK, s.agentDTO(av, a, refs, c))
	return nil
}

// agentEval 接收评测执行器的一次运行结果。
// 注意：BFF 自己没有评测执行器——没有结果就明确拒绝，不编一个通过率出来。
func (s *Server) agentEval(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActBuild); err != nil {
		return err
	}
	av, err := s.loadAgents(r.Context())
	if err != nil {
		return err
	}
	a := av.Agents[c.ItemID]
	if a == nil {
		return fmt.Errorf("%w：Agent %s", errNotFound, c.ItemID)
	}
	a.EnsureDigest()
	// 评测必须跑在当前构建产物上：编排改了没构建，先构建再评测。
	if a.BuiltDigest == "" || a.BuiltDigest != a.Digest {
		return fmt.Errorf("%w：%s 有未构建改动，先「构建」再评测", errBadRequest, a.ID)
	}
	var in struct {
		Pass  int               `json:"pass"`
		Total int               `json:"total"`
		Ver   string            `json:"ver"`
		Cost  string            `json:"cost"`
		P50   string            `json:"p50"`
		P95   string            `json:"p95"`
		Tok   string            `json:"tok"`
		Cases []domain.EvalCase `json:"cases"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil {
		return fmt.Errorf("%w：缺少评测结果（本服务不代跑评测）：%v", errBadRequest, err)
	}
	if in.Total <= 0 || in.Pass < 0 || in.Pass > in.Total {
		return fmt.Errorf("%w：评测结果必须给出 total>0 且 0<=pass<=total（本服务不代跑评测）", errBadRequest)
	}
	ver := in.Ver
	if ver == "" {
		ver = a.Ver
	}
	run := domain.EvalRun{
		ID: fmt.Sprintf("exp-%04d", time.Now().Unix()%10000), At: time.Now().Format("01-02 15:04"),
		Ver: ver, Pass: in.Pass, Total: in.Total, Cost: in.Cost, P50: in.P50, P95: in.P95, Tok: in.Tok,
		Digest: a.BuiltDigest,
	}
	if _, err := s.Log.Append(r.Context(), agentsLog, store.FactAgentEvalRun, c.Role.String(), map[string]any{
		"agentId": a.ID, "run": run,
	}); err != nil {
		return err
	}
	s.publish(agentsLog, "agent.eval.run", map[string]any{"id": a.ID, "pass": in.Pass, "total": in.Total})
	writeJSON(w, http.StatusCreated, map[string]any{"id": a.ID, "run": run})
	return nil
}

// agentBaseline 把某次运行设为对比基线。纯账本操作，不需要外部执行器。
func (s *Server) agentBaseline(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActTest); err != nil {
		return err
	}
	var in struct {
		RunID string `json:"runId"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&in); err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	av, err := s.loadAgents(r.Context())
	if err != nil {
		return err
	}
	a := av.Agents[c.ItemID]
	if a == nil {
		return fmt.Errorf("%w：Agent %s", errNotFound, c.ItemID)
	}
	found := false
	for _, run := range a.Runs {
		if run.ID == in.RunID {
			found = true
		}
	}
	if !found {
		return fmt.Errorf("%w：运行 %s 不存在", errBadRequest, in.RunID)
	}
	if _, err := s.Log.Append(r.Context(), agentsLog, store.FactAgentBaseline, c.Role.String(), map[string]any{
		"agentId": a.ID, "runId": in.RunID,
	}); err != nil {
		return err
	}
	s.publish(agentsLog, "agent.baseline", map[string]any{"id": a.ID, "runId": in.RunID})
	writeJSON(w, http.StatusOK, map[string]any{"id": a.ID, "runId": in.RunID})
	return nil
}

// agentPublish 注册新版本：四闸不过就不许发布，和 PBC 打 tag 同一件事。
func (s *Server) agentPublish(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActTag); err != nil {
		return err
	}
	av, err := s.loadAgents(r.Context())
	if err != nil {
		return err
	}
	a := av.Agents[c.ItemID]
	if a == nil {
		return fmt.Errorf("%w：Agent %s", errNotFound, c.ItemID)
	}
	gs := domain.AgentGates(a)
	if !domain.GatesPass(gs) {
		var bad []string
		for _, g := range gs {
			if !g.OK {
				bad = append(bad, g.Label+"（"+g.Detail+"）")
			}
		}
		return fmt.Errorf("%w：Agent 四闸未过：%s", errBadRequest, strings.Join(bad, "、"))
	}
	a.EnsureDigest()
	traffic := av.Traffic[a.ID]
	active := traffic.Candidate
	if active == nil {
		active = traffic.Previous
	}
	if active != nil && active.Runnable && a.Digest == active.Digest {
		writeJSON(w, http.StatusAccepted, map[string]any{"id": a.ID, "ver": active.Version, "digest": active.Digest})
		return nil
	}
	if _, err := s.Log.Append(r.Context(), agentsLog, store.FactAgentPublish, c.Role.String(), map[string]any{
		"agentId": a.ID, "ver": a.Ver, "digest": a.Digest, "tag": "v" + a.Ver,
		"at": time.Now().Format("01-02 15:04"),
	}, store.AppendCondition{AfterSeq: av.Seq}); err != nil {
		return err
	}
	s.publish(agentsLog, "agent.published", map[string]any{"id": a.ID, "ver": a.Ver})
	writeJSON(w, http.StatusAccepted, map[string]any{"id": a.ID, "ver": a.Ver, "digest": a.Digest})
	return nil
}

// agentRollout 灰度放量：只许 10 → 50 → 100，不能跳档。
func (s *Server) agentRollout(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActDeploy); err != nil {
		return err
	}
	var in struct {
		Pct int `json:"pct"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&in); err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	av, err := s.loadAgents(r.Context())
	if err != nil {
		return err
	}
	a := av.Agents[c.ItemID]
	if a == nil {
		return fmt.Errorf("%w：Agent %s", errNotFound, c.ItemID)
	}
	traffic := av.Traffic[a.ID]
	if traffic.Candidate == nil || !traffic.Candidate.Runnable {
		return fmt.Errorf("%w：%s 没有可执行的候选版本", errBadRequest, a.ID)
	}
	if in.Pct != 10 && in.Pct != 50 && in.Pct != 100 {
		return fmt.Errorf("%w：放量档位只能是 10 / 50 / 100", errBadRequest)
	}
	if in.Pct <= a.Rollout {
		return fmt.Errorf("%w：当前已是 %d%%，不能回退到 %d%%（回退请用「回滚」）", errBadRequest, a.Rollout, in.Pct)
	}
	if a.Rollout == 10 && in.Pct == 100 {
		return fmt.Errorf("%w：不能跳档，先放到 50%%", errBadRequest)
	}
	if a.Rollout == 0 && in.Pct != 10 {
		return fmt.Errorf("%w：首发只能从 10%% 开始", errBadRequest)
	}
	// ISS-17 放量闸：候选版五项指标相对现行版没有改善就不许扩量。
	// 判据与对照页同源（domain.CompareShadow），没有数据时按 Unknown 拒绝。
	if err := s.shadowRolloutGate(r.Context(), a.ID, in.Pct); err != nil {
		return err
	}
	if _, err := s.Log.Append(r.Context(), agentsLog, store.FactAgentRollout, c.Role.String(), map[string]any{
		"agentId": a.ID, "pct": in.Pct, "publishSeq": traffic.Candidate.PublishSeq,
	}, store.AppendCondition{AfterSeq: av.Seq}); err != nil {
		return err
	}
	s.publish(agentsLog, "agent.rollout", map[string]any{"id": a.ID, "pct": in.Pct})
	writeJSON(w, http.StatusAccepted, map[string]any{"id": a.ID, "pct": in.Pct})
	return nil
}

// agentRollback 撤下当前候选，恢复上一个可执行发布版本。
func (s *Server) agentRollback(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActDeploy); err != nil {
		return err
	}
	av, err := s.loadAgents(r.Context())
	if err != nil {
		return err
	}
	a := av.Agents[c.ItemID]
	if a == nil {
		return fmt.Errorf("%w：Agent %s", errNotFound, c.ItemID)
	}
	traffic := av.Traffic[a.ID]
	if traffic.Candidate == nil {
		return fmt.Errorf("%w：%s 没有可回滚的发布版本", errBadRequest, a.ID)
	}
	to := ""
	if traffic.Previous != nil {
		to = traffic.Previous.Version
	}
	if _, err := s.Log.Append(r.Context(), agentsLog, store.FactAgentRollback, c.Role.String(), map[string]any{
		"agentId": a.ID, "to": to, "publishSeq": traffic.Candidate.PublishSeq,
	}, store.AppendCondition{AfterSeq: av.Seq}); err != nil {
		return err
	}
	s.publish(agentsLog, "agent.rollback", map[string]any{"id": a.ID, "to": to})
	writeJSON(w, http.StatusAccepted, map[string]any{"id": a.ID, "to": to})
	return nil
}

// ---------- 服务验收（组合单元） ----------

// svcVerify 接收服务侧验收结果。与 eval 一样：BFF 不代跑测试，
// 结果由测试执行器提交；没有结果就不伪造「全过」。
func (s *Server) svcVerify(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActTest); err != nil {
		return err
	}
	var in domain.SvcVerify
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&in); err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	if in.Total <= 0 || in.Pass < 0 || in.Pass > in.Total {
		return fmt.Errorf("%w：验收结果必须给出 total>0 且 0<=pass<=total", errBadRequest)
	}
	uv, err := s.loadUnits(r.Context())
	if err != nil {
		return err
	}
	found := false
	for _, u := range uv.Units {
		if u.ID == c.ItemID {
			found = true
		}
	}
	if !found {
		return fmt.Errorf("%w：%s", errNotFound, c.ItemID)
	}
	if _, err := s.Log.Append(r.Context(), c.ItemID, store.FactSvcVerified, c.Role.String(), in); err != nil {
		return err
	}
	s.publish(c.ItemID, "svc.verified", map[string]any{"pass": in.Pass, "total": in.Total})
	writeJSON(w, http.StatusCreated, in)
	return nil
}

// facts 是右栏「运行时」的数据源：真实的事实流，不是模拟日志。
// 只给 seq/at/type/actor，不带 payload——运行时面板要的是「谁在什么时候做了什么」。
// facts 列出某本账的事实。?limit=N 只回最近 N 条：
// 页面只要一条事实流给人看，不需要每轮 refresh 都把整本账（几百条、还在长）从 Dapr 走一遍——
// 那会占住 refresh，切角色后权限位要等它跑完才更新（#46）。
// 不带 limit 仍然回全量（验收脚本核对账本用）。
func (s *Server) facts(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if c.PBC == uploadSecurityLedger {
		if err := c.requireSigned(); err != nil {
			return err
		}
		w.Header().Set("Cache-Control", "no-store")
	}
	if c.PBC == agentInvocationsLog && !s.agentCaller(r) {
		return ErrForbidden
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	// 单元登记与发布批次落在共享账本上（隔离实例里 s.Log 是本实例账本）。
	// 读 s.Log 只会得到空表，页面看到「账本没有这条事实」，而事实明明写成功了。
	facts, err := s.factsLog(c.PBC).Load(r.Context(), c.PBC)
	if err != nil {
		return err
	}
	out := make([]map[string]any, 0, len(facts))
	for _, f := range facts {
		// payload 是这条事实的原文摘要（只留标量，大数组截断，见 factScalars）：
		// 轨迹站点「点开看原文」要能读到它，否则只剩 seq/actor，看不出这条事实说了什么（#136）。
		payload := factScalars(f.Payload)
		redactBacklogFactSummary(f.Type, payload)
		if f.Type == store.FactBRDSaved {
			// BRD 正文（包括 Base64 原件）可通过项目版本接口读取。
			delete(payload, "text")
			delete(payload, "textBase64")
		}
		m := map[string]any{"seq": f.Seq, "at": f.At, "type": f.Type, "actor": f.Actor, "payload": payload}
		// 试跑事实带上「kb 节点这轮拿到了什么 query」，0 篇时靠它分清
		// 「没读到输入」和「没召回」——只给类型名，失败详情还得去翻别处（#33）。
		if f.Type == store.FactAgentTrial {
			var p struct {
				Trial domain.Trial `json:"trial"`
			}
			if json.Unmarshal(f.Payload, &p) == nil {
				if q := trialQueries(p.Trial); len(q) > 0 {
					m["queries"] = q
				}
			}
		}
		if f.Type == store.FactAgentInvocation {
			m["decision"] = factScalars(f.Payload)
		}
		out = append(out, m)
	}
	// 新的在前：和运行时日志的阅读顺序一致。
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	writeJSON(w, http.StatusOK, map[string]any{"pbc": c.PBC, "facts": out})
	return nil
}

// trialQueries 把一轮试跑里每个 kb 节点拿到的 query 收成「节点: query」或「节点: (空)」。
// 被拦掉的节点在事实里看起来也是「什么都没载入」，得靠这个字段分开（#33）。
func trialQueries(t domain.Trial) []string {
	out := make([]string, 0, len(t.Assemblies))
	for _, a := range t.Assemblies {
		q := a.Query
		if q == "" {
			q = "(空)"
		}
		out = append(out, a.Node+": "+q)
	}
	return out
}

// ---------- 制品草稿 ----------

// 制品草稿：文档（prd/proto/ad/at/backlog）存 md，代码存文件树。
// 保存即新版本（source=手动编辑），进工作区；提交由 workflow 决定，
// 所以这里只落到 draft 态，绝不直接改 HEAD。
var artKinds = map[domain.Artifact]bool{
	domain.PRD: true, domain.Proto: true, domain.AD: true,
	domain.AT: true, domain.Backlog: true, domain.Code: true,
}

func (s *Server) saveDraft(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	var in struct {
		Artifact string            `json:"artifact"`
		Text     string            `json:"text"`
		Files    map[string]string `json:"files"`
		Note     string            `json:"note"`
		FromCode *string           `json:"fromCode,omitempty"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&in); err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	t := domain.Artifact(in.Artifact)
	if !artKinds[t] {
		return fmt.Errorf("%w：未知制品 %q", errBadRequest, in.Artifact)
	}
	// 访客沿用各制品原有的草稿编辑范围，签发会话后可编辑所有制品。
	if err := c.require(actFor(t)); err != nil {
		return err
	}
	if err := requireExplicitUnit(r); err != nil {
		return err
	}
	if err := s.requireRegisteredUnit(r.Context(), c.PBC); err != nil {
		return err
	}
	if t == domain.Code {
		if len(in.Files) == 0 {
			return fmt.Errorf("%w：代码草稿必须给出 files", errBadRequest)
		}
		if err := validateSourceFiles(in.Files); err != nil {
			return err
		}
	} else if strings.TrimSpace(in.Text) == "" {
		return fmt.Errorf("%w：内容为空，不能保存", errBadRequest)
	}

	v, err := s.load(r, c.PBC)
	if err != nil {
		return err
	}
	latest := func(x domain.Artifact) string { return domain.Latest(v.Versions, x) }
	cur := latest(t)
	if t == domain.Code {
		current, _ := domain.LatestVersion(v.Versions, t)
		if (in.FromCode == nil && current.St == domain.StDraft) || (in.FromCode != nil && *in.FromCode != cur) {
			return fmt.Errorf("%w：请提供当前代码版本，刷新后重新编辑", errSpecConflict)
		}
	}
	nv, err := domain.NextVersion(cur)
	if err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	// 同制品已有草稿时，新草稿取代它（superseded 由投影处理）。
	// 修改者记会话角色，与上传同一口径：页面把「谁改的」显示成角色，
	// 而 By 上记 X worker（x-fe / x-ba）时，人读到的是团队名而不是这次修改的人。
	ver := domain.Version{
		T: t, V: nv, At: time.Now().Format("01-02 15:04"), By: c.Role.String(),
		Source: domain.SourceManual, DF: domain.DeriveRefs(t, latest), St: domain.StDraft,
		Note: strings.TrimSpace(in.Note),
	}
	if ver.Note == "" {
		ver.Note = "人工编辑"
	}
	if t == domain.Code {
		ver.Files = in.Files
		// 基线是保存时读到的版本；差异按基线与新文件树算，只列真正变过的路径。
		// 没有基线（账本里还没有代码）时只记新树，不编一个「相对空树全新增」的差异。
		if cur != "" {
			base, ok := domain.Find(v.Versions, t, cur)
			if !ok {
				return fmt.Errorf("%w：请提供当前代码版本，刷新后重新编辑", errSpecConflict)
			}
			ver.Base, ver.Changed = cur, domain.FileChanges(base.Files, in.Files)
		}
	} else {
		ver.MD = in.Text
	}
	if _, err := s.Log.Append(r.Context(), c.PBC, store.FactArtifactDrafted, c.Role.String(), ver,
		store.AppendCondition{AfterSeq: v.Seq}); err != nil {
		if errors.Is(err, store.ErrSnapshotChanged) {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "单元账本已更新，请刷新后重新保存草稿"})
			return nil
		}
		return err
	}
	s.publish(c.PBC, "artifact.drafted", map[string]any{"artifact": string(t), "version": nv})
	writeJSON(w, http.StatusCreated, map[string]any{"artifact": t, "version": nv})
	return nil
}

func validateSourceFiles(files map[string]string) error {
	// 文件路径既是账本中的键，又会在不同平台落盘。只保留唯一、可移植的相对路径。
	for name, body := range files {
		if !fs.ValidPath(name) || name == "." || strings.ContainsAny(name, "\\:\x00\r\n\t") ||
			strings.Contains("/"+strings.ToLower(name)+"/", "/.git/") {
			return fmt.Errorf("%w：源码文件路径无效 %q", errBadRequest, name)
		}
		if strings.ContainsRune(body, 0) {
			return fmt.Errorf("%w：源码文件必须为 UTF-8 文本 %q", errBadRequest, name)
		}
		for dir := path.Dir(name); dir != "."; dir = path.Dir(dir) {
			if _, exists := files[dir]; exists {
				return fmt.Errorf("%w：路径 %q 同时作为文件和目录", errBadRequest, dir)
			}
		}
	}
	return nil
}

// actFor 是制品编辑权对应的动作名。前端只做展示，真正的判定在这里。
func actFor(t domain.Artifact) Act {
	switch t {
	case domain.PRD:
		return ActPrd
	case domain.AT, domain.Backlog:
		return ActAcceptAT
	case domain.Code:
		return ActBuild
	default: // proto / ad
		return ActAcceptProto
	}
}

// ---------- 批注 ----------

func (s *Server) addAnnotation(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActAcceptProto); err != nil {
		return err
	}
	var body struct {
		store.Anno
		ImportSeq json.RawMessage `json:"importSeq"`
		Line      json.RawMessage `json:"line"`
		Preview   json.RawMessage `json:"preview"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	if err := dec.Decode(&body); err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	if dec.Decode(new(json.RawMessage)) != io.EOF {
		return fmt.Errorf("%w：批注请求只接受一个 JSON 对象", errBadRequest)
	}
	in := body.Anno
	if strings.TrimSpace(in.Text) == "" {
		return fmt.Errorf("%w：批注内容不能为空", errBadRequest)
	}
	if body.ImportSeq != nil || body.Line != nil || body.Preview != nil {
		if err := json.Unmarshal(body.ImportSeq, &in.ImportSeq); err != nil || in.ImportSeq <= 0 {
			return fmt.Errorf("%w：批注需要正整数导入序号", errBadRequest)
		}
		imported := store.Anno{ImportSeq: in.ImportSeq, Text: in.Text}
		if body.Line != nil {
			if body.Preview != nil {
				return fmt.Errorf("%w：交互预览批注需要矩形", errBadRequest)
			}
			line, err := decodePrototypeLine(body.Line)
			if err != nil {
				return err
			}
			imported.Line = line
		} else {
			if err := setPrototypeBox(&imported, in); err != nil {
				return err
			}
			if body.Preview != nil {
				preview, err := decodePrototypeBoxScope(body.Preview)
				if err != nil {
					return err
				}
				imported.Preview = preview
			}
		}
		// 作废和落链要按同一把锁排序；普通原型框选继续走原有入口。
		s.unitRegistryMu.Lock()
		defer s.unitRegistryMu.Unlock()
		meta, err := s.scopedPrototypeImport(r, c.PBC, imported.ImportSeq)
		if err != nil {
			return err
		}
		if imported.Preview != nil && meta.MediaType != "text/html" {
			return fmt.Errorf("%w：交互页批注需要 HTML 导入", errBadRequest)
		}
		in = imported
	}
	in.By, in.At = c.Role.String(), time.Now().Format("01-02 15:04")
	if _, err := s.Log.Append(r.Context(), c.PBC, store.FactAnnotationAdded, c.Role.String(), in); err != nil {
		return err
	}
	s.publish(c.PBC, "annotation.added", nil)
	writeJSON(w, http.StatusCreated, in)
	return nil
}

// ---------- 收件箱 / 通知 ----------

// inbox 是工作台首页的数据源：跨所有交付单元的工作项。
func (s *Server) inbox(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	uv, err := s.loadUnits(r.Context())
	if err != nil {
		return err
	}
	pv, err := s.loadProjects(r.Context())
	if err != nil {
		return err
	}
	type inboxItem struct {
		taskWithSource
		Unit string `json:"unit"`
		Kind string `json:"unitKind"`
		// Status 与详情页头部同一份判据（#161）：需求池每一行直接显示阶段与下一步，
		// 不再靠点进详情才知道这一项卡在哪。
		Status *domain.ItemStatus `json:"status,omitempty"`
		// Todo 是「这条为什么在我的待办里」的归口（Gitee #IL2RJ4）：
		// 验收失败产生的修复项、仓库 issue 来源、无人认领各有各的说法。
		Todo *inboxTodo `json:"todo,omitempty"`
	}
	out := make([]inboxItem, 0, 16)
	var todos todoSummary
	// 单元 id 在根账本上可能重名（验收每轮都叫 status-<tag>、各在一本隔离账上）。
	// 每个 id 只认最新那一版登记（同 id、同项目）：先在投影里把 id 收敛成最后一次出现的单元，
	// 再按「最后登记的先读」走一遍，本实例的登记后写，先被读到。
	latest := map[string]store.Unit{}
	for _, u := range uv.Units {
		latest[u.ID] = u
	}
	for i := len(uv.Units) - 1; i >= 0; i-- {
		u := uv.Units[i]
		if last := latest[u.ID]; last.RegistrySeq > u.RegistrySeq {
			continue
		}
		if latest[u.ID].RegistrySeq != u.RegistrySeq || latest[u.ID].Proj != u.Proj {
			continue
		}
		if checkProjectAccess(pv, u.Proj, c, false) != nil {
			continue
		}
		v, err := s.load(r, u.ID)
		if err != nil {
			return err
		}
		if len(v.Items) == 0 {
			continue
		}
		// 每个单元读一次账本、重投影一次生成记录，同单元的工作项共用这份结论。
		ledger, err := s.loadItemStatusLedger(r, u.ID)
		if err != nil {
			return err
		}
		for _, it := range v.Items {
			eff := s.applyLiveReviewState(u.ID, effectiveTaskItem(v, it))
			t := toTaskWithSource(eff)
			t.PBC = u.ID
			status := itemStatus(ledger, eff, c)
			todo := inboxTodoOf(eff)
			countTodo(&todos, todo, eff, c.Role.String())
			out = append(out, inboxItem{taskWithSource: t, Unit: u.Name, Kind: u.Kind, Status: &status, Todo: &todo})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"role": c.Role, "name": roleNames[c.Role], "acts": c.acts(), "items": out,
		"signed": c.Signed,
		// 归口摘要与条目一起给出：页面不必遍历全表就能说清「几条在等我」。
		"todoSummary": todos, "todoText": todoSummaryText(c.Role.String(), todos),
	})
	return nil
}

func factSummary(f store.Fact) string {
	var p map[string]any
	_ = json.Unmarshal(f.Payload, &p)
	get := func(k string) string {
		if v, ok := p[k]; ok {
			return fmt.Sprint(v)
		}
		return ""
	}
	switch f.Type {
	case store.FactItemPublished:
		return fmt.Sprintf("%s 发布 %s（%s）", get("id"), get("tag"), get("version"))
	case store.FactItemBlocked:
		return fmt.Sprintf("%s 受阻：%s", get("id"), get("reason"))
	case store.FactTagCreated:
		return fmt.Sprintf("打了 tag %s", get("tag"))
	case store.FactDeploySucceeded:
		return fmt.Sprintf("部署 %s 成功", get("tag"))
	case store.FactSvcVerified:
		return fmt.Sprintf("服务验收 %s/%s", get("pass"), get("total"))
	case store.FactAgentPublish:
		return fmt.Sprintf("Agent %s 发布 v%s", get("agentId"), get("ver"))
	case store.FactAgentRollout:
		return fmt.Sprintf("Agent %s 放量到 %s%%", get("agentId"), get("pct"))
	case store.FactAgentRollback:
		return fmt.Sprintf("Agent %s 回滚到 v%s", get("agentId"), get("to"))
	}
	return f.Type
}
