package bff

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 单元级 PRD / AD / AT 的 AI 生成草稿（Gitee #IL2RJF）。
//
// 形状照抄 BRD 评审（#IL2RJ8，brd_review.go）：
//
//  1. 先 ensureWorkerEnabled：员工停用、模型没配都在受理前回 400，说清缺什么，
//     不静默排队再失败；
//  2. 输入必须是「已确认」的：BRD 只认 brd.confirmed 落下那一版，PRD / AD 只认
//     accepted 版本；不是最新确认版就照实拒绝并点名当前是哪一版；
//  3. tryBeginAIDraft 抢占窗口：同一单元同一制品只允许一个在跑，第二个回 202；
//  4. 后台 runAIDraftAsync 调模型，成功才落一版新草稿；
//  5. 失败不落事实：账本里不出现任何「生成成功」版本，失败原因来自进程内进度
//     与真实错误原文。
//
// 与 BRD 评审不同的两点：
//   - 生成结果是制品版本（artifact.drafted），不是一条独立事实。版本带
//     Source=AI 生成、St=draft、DF=输入快照，所以「谁生成的、基于哪一版、
//     有没有确认」都在既有投影里，不需要新投影分支；
//   - AD 草稿同版本带 Structured（confirmed=false）：Markdown 与结构是同一次
//     生成的产物，分开落账会出现「正文 1.0.3、结构 1.0.1」这种对不上的组合。

const (
	aiDraftTimeout   = 3 * time.Minute
	aiDraftMaxTokens = 8192
	// 提示词预算：BRD 正文 30000 字、每份上游文档 12000 字、备注 2000 字。
	// 超出就截断，并在提示词里如实标注——不假装读完了。
	aiDraftBRDCap  = 30000
	aiDraftDocCap  = 12000
	aiDraftNoteCap = 2000
	// 备注是给人写一句补充要求的，不是正文。
	aiDraftNoteLimit = 2000
	// 生成完到落账之间的并发窗口：模型跑完后重读一次账本，上游换版就丢弃结果。
	aiDraftAppendRetry = 8
)

// aiDraftRun 是某个单元某个制品的生成进度。键是 proj/unit/artifact：
// 同一单元同一制品同一时间只跑一次。
type aiDraftRun struct {
	Running  bool   `json:"running"`
	Artifact string `json:"artifact"`
	Stage    string `json:"stage,omitempty"`
	Error    string `json:"error,omitempty"`
	At       string `json:"at,omitempty"`
	// Version 是成功落账后的版本号；失败时为空（失败不落版本）。
	Version string `json:"version,omitempty"`
}

func aiDraftKey(proj, unit string, t domain.Artifact) string {
	return proj + "/" + unit + "/" + string(t)
}

func (s *Server) getAIDraftRun(key string) *aiDraftRun {
	s.aiDraftMu.Lock()
	defer s.aiDraftMu.Unlock()
	st := s.aiDraftRuns[key]
	if st == nil {
		return nil
	}
	cp := *st
	return &cp
}

func (s *Server) updateAIDraftRun(key string, fn func(*aiDraftRun)) {
	s.aiDraftMu.Lock()
	if st := s.aiDraftRuns[key]; st != nil {
		fn(st)
		st.At = nowStamp()
	}
	s.aiDraftMu.Unlock()
}

// tryBeginAIDraft 抢占生成窗口。已在跑就返回 false，调用方回 202 说明现状。
func (s *Server) tryBeginAIDraft(key, artifact string) (aiDraftRun, bool) {
	s.aiDraftMu.Lock()
	defer s.aiDraftMu.Unlock()
	if s.aiDraftRuns == nil {
		s.aiDraftRuns = map[string]*aiDraftRun{}
	}
	if cur := s.aiDraftRuns[key]; cur != nil && cur.Running {
		return *cur, false
	}
	st := &aiDraftRun{Running: true, Artifact: artifact, Stage: "已受理，正在准备生成材料…", At: nowStamp()}
	s.aiDraftRuns[key] = st
	return *st, true
}

// 单测可注入的完成回调钩子，生产环境为 nil（与 onBRDReviewDone 同一做法）。
var onAIDraftDone func(proj, unit, artifact string, version string, err error)

// aiDraftRequest 是 POST …/artifacts/{artifact}/ai-draft 的请求体。
type aiDraftRequest struct {
	// BRDVersion 必填：必须是已确认的那一版。
	BRDVersion string `json:"brdVersion"`
	// PRDVersion 仅在 AD / AT 需要：必须存在且 St=accepted。
	PRDVersion string `json:"prdVersion"`
	// ADVersion 只在 AT 上生效：给了就按它生成，不给就用当前最新 accepted 的 AD。
	ADVersion string `json:"adVersion"`
	Note      string `json:"note"`
}

// aiDraftable 判定这个制品能不能走 AI 生成：PRD / AD / AT 三份。
//
// 原型走导入、Backlog 由 AT 生成，都不在这里——它们的输入不是「已确认 BRD + 上游文档」。
func aiDraftable(t domain.Artifact) bool {
	switch t {
	case domain.PRD, domain.AD, domain.AT:
		return true
	}
	return false
}

// parseAIDraftArtifact 把路径里的制品名归一成规范小写 domain.Artifact（prd / ad / at）。
//
// 兼容大小写（prd / PRD / Prd 等）：避免文档与调用方因大小写不一致而 400（Gitee #IL3GBO），
// 账本、响应与并发锁键仍统一使用规范小写（domain.PRD / domain.AD / domain.AT），不破坏既有调用方。
func parseAIDraftArtifact(raw string) (domain.Artifact, bool) {
	t := domain.Artifact(strings.ToLower(strings.TrimSpace(raw)))
	return t, aiDraftable(t)
}

// startAIDraft 是 POST /api/projects/{id}/units/{unitID}/artifacts/{artifact}/ai-draft。
func (s *Server) startAIDraft(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	proj, unit := r.PathValue("id"), r.PathValue("unitID")
	t, ok := parseAIDraftArtifact(r.PathValue("artifact"))
	if !ok {
		return fmt.Errorf("%w：AI 生成只支持 %s（不区分大小写）", errBadRequest, aiDraftableList())
	}
	// 权限与「保存草稿 / 上传」同一判定：生成结果是一版新草稿，写不了制品就不能生成。
	if err := c.require(actFor(t)); err != nil {
		return err
	}
	if err := s.requireProjectUnit(r.Context(), proj, unit); err != nil {
		return err
	}
	if _, err := s.ensureWorkerEnabled(r.Context(), domain.WorkerForArtifact(t), artifactAction(t)+" AI 生成"); err != nil {
		return err
	}
	if s.WorkerModel == nil {
		// 模型网关没配就不受理：回 400 说清缺什么，不要静默排队再失败。
		return fmt.Errorf("%w：未配置 AI 模型网关，无法生成", errBadRequest)
	}

	var in aiDraftRequest
	if r.Body != nil {
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10))
		if err := dec.Decode(&in); err != nil {
			return fmt.Errorf("%w：请求体应为 JSON 对象（brdVersion / prdVersion / note）：%v", errBadRequest, err)
		}
	}
	in.BRDVersion = strings.TrimSpace(in.BRDVersion)
	in.PRDVersion = strings.TrimSpace(in.PRDVersion)
	in.ADVersion = strings.TrimSpace(in.ADVersion)
	in.Note = strings.TrimSpace(in.Note)
	if in.BRDVersion == "" {
		return fmt.Errorf("%w：brdVersion 必填：请给出生成本草稿所依据的已确认 BRD 版本", errBadRequest)
	}
	if len([]rune(in.Note)) > aiDraftNoteLimit {
		return fmt.Errorf("%w：补充要求不能超过 %d 字", errBadRequest, aiDraftNoteLimit)
	}

	// 输入快照在这一刻锁定：后面模型跑多久，DF 记的都是这一次核对过的版本。
	inputs, inputsNote, err := s.aiDraftInputs(r.Context(), proj, unit, t, in)
	if err != nil {
		return err
	}

	key := aiDraftKey(proj, unit, t)
	st, started := s.tryBeginAIDraft(key, string(t))
	if !started {
		writeJSON(w, http.StatusAccepted, map[string]any{
			"proj": proj, "unit": unit, "artifact": t, "started": false, "status": st,
		})
		return nil
	}
	s.publish(unit, "artifact.aiDraft.started", map[string]any{"artifact": string(t), "proj": proj})
	go s.runAIDraftAsync(aiDraftJob{
		Key: key, Proj: proj, Unit: unit, Artifact: t, Inputs: inputs,
		Note: in.Note, Role: s.seat(c), InputsNote: inputsNote,
	})
	writeJSON(w, http.StatusAccepted, map[string]any{
		"proj": proj, "unit": unit, "artifact": t, "started": true, "status": st,
		"inputs": inputs, "inputsNote": inputsNote,
	})
	return nil
}

func aiDraftableList() string {
	return strings.Join([]string{string(domain.PRD), string(domain.AD), string(domain.AT)}, " / ")
}

// requireProjectUnit 核对「项目存在，且这个单元确实挂在它下面」。
//
// 只看单元 ID 不够：两个项目各有一个 fee 是常态，按 ID 找会把生成结果落进
// 另一个项目的单元账本。所以两件事都要判，报错分别说清是哪一件。
func (s *Server) requireProjectUnit(ctx context.Context, proj, unit string) error {
	exists, err := s.projectExists(ctx, proj)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("%w：项目 %s 不存在", errNotFound, proj)
	}
	uv, err := s.loadUnits(ctx)
	if err != nil {
		return err
	}
	for _, u := range uv.Units {
		if u.ID != unit {
			continue
		}
		if u.Proj != proj {
			return fmt.Errorf("%w：单元 %s 属于项目 %s，不属于 %s", errNotFound, unit, u.Proj, proj)
		}
		return nil
	}
	return fmt.Errorf("%w：单元 %s 不在项目 %s 的登记里", errNotFound, unit, proj)
}

// aiDraftInputs 核对并返回这一次生成锁定的输入快照（写进 DF）。
//
// 报错一律点名缺哪一份、当前是哪一版：调用方拿到的就是能直接显示的原文，
// 不需要页面再猜一遍。
func (s *Server) aiDraftInputs(ctx context.Context, proj, unit string, t domain.Artifact, in aiDraftRequest) ([]domain.Ref, string, error) {
	brd, err := s.loadBRD(ctx, proj)
	if err != nil {
		return nil, "", err
	}
	brdVersion := brd.Version(in.BRDVersion)
	if brdVersion == nil {
		return nil, "", fmt.Errorf("%w：BRD 版本 %s 不存在", errNotFound, in.BRDVersion)
	}
	confirmed := brd.Confirmed()
	if brdVersion.St != domain.StAccepted || confirmed == nil {
		return nil, "", fmt.Errorf("%w：BRD %s 还没有确认，AI 生成只能用已确认的 BRD；当前确认版是 %s",
			errBadRequest, in.BRDVersion, confirmedText(confirmed))
	}
	if confirmed.V != in.BRDVersion {
		// 不静默降级到当前确认版：人指定了哪一版，就按哪一版生成或拒绝。
		return nil, "", fmt.Errorf("%w：BRD %s 不是最新确认版，当前确认版是 %s；请按当前确认版重新生成",
			errBadRequest, in.BRDVersion, confirmed.V)
	}
	inputs := []domain.Ref{{T: domain.BRDRef, V: brdVersion.V}}
	if t == domain.PRD {
		return inputs, aiDraftInputsNote(inputs), nil
	}

	pbc, err := s.loadCurrent(ctx, unit)
	if err != nil {
		return nil, "", err
	}
	prd, ok := acceptedArtifact(pbc, domain.PRD, in.PRDVersion)
	if !ok {
		if in.PRDVersion == "" {
			return nil, "", fmt.Errorf("%w：生成 %s 需要先有已确认的 PRD（prdVersion 必填）；当前已确认 PRD 是 %s",
				errBadRequest, artifactAction(t), acceptedText(pbc, domain.PRD))
		}
		return nil, "", fmt.Errorf("%w：PRD %s 不存在或不是已确认版本，不能作为 %s 的输入；当前已确认 PRD 是 %s",
			errBadRequest, in.PRDVersion, artifactAction(t), acceptedText(pbc, domain.PRD))
	}
	inputs = append(inputs, domain.Ref{T: domain.PRD, V: prd})
	if t == domain.AD {
		return inputs, aiDraftInputsNote(inputs), nil
	}

	ad, ok := acceptedArtifact(pbc, domain.AD, in.ADVersion)
	if !ok {
		if in.ADVersion == "" {
			return nil, "", fmt.Errorf("%w：生成 AT 还需要已确认的 AD（adVersion 可选，缺省取最新已确认版）；当前已确认 AD 是 %s",
				errBadRequest, acceptedText(pbc, domain.AD))
		}
		return nil, "", fmt.Errorf("%w：AD %s 不存在或不是已确认版本，不能作为 AT 的输入；当前已确认 AD 是 %s",
			errBadRequest, in.ADVersion, acceptedText(pbc, domain.AD))
	}
	inputs = append(inputs, domain.Ref{T: domain.AD, V: ad})
	return inputs, aiDraftInputsNote(inputs), nil
}

// aiDraftInputsNote 把锁定的输入快照写成一句人话：「BRD v0.3 / PRD 1.0.2」。
//
// 它同时进两处：版本的 Note（「AI 生成 · 基于 BRD v0.3 / PRD 1.0.2」）与
// 进度回执，两处必须是同一句话，否则人对着页面和版本线会看到两种来源说明。
func aiDraftInputsNote(refs []domain.Ref) string {
	parts := make([]string, 0, len(refs))
	for _, r := range refs {
		parts = append(parts, domain.ArtifactCN(r.T)+" "+r.V)
	}
	return strings.Join(parts, " / ")
}

// acceptedArtifact 取指定制品「已确认」的那一版：want 为空时取最新 accepted 版本；
// 给了 want 时要求那一版确实存在且 St=accepted（不拿草稿顶替）。
func acceptedArtifact(v *store.View, t domain.Artifact, want string) (string, bool) {
	if v == nil {
		return "", false
	}
	if want != "" {
		ver, ok := domain.Find(v.Versions, t, want)
		return ver.V, ok && ver.St == domain.StAccepted
	}
	for i := len(v.Versions[t]) - 1; i >= 0; i-- {
		if v.Versions[t][i].St == domain.StAccepted {
			return v.Versions[t][i].V, true
		}
	}
	return "", false
}

func acceptedText(v *store.View, t domain.Artifact) string {
	if v, ok := acceptedArtifact(v, t, ""); ok {
		return v
	}
	return "（没有已确认版本）"
}

func confirmedText(v *store.BRDVersion) string {
	if v == nil {
		return "（还没有任何已确认版本）"
	}
	return v.V
}

// aiDraftJob 是一次后台生成的输入：输入快照在受理时已经锁定。
type aiDraftJob struct {
	Key        string
	Proj       string
	Unit       string
	Artifact   domain.Artifact
	Inputs     []domain.Ref
	InputsNote string
	Note       string
	Role       string
}

// runAIDraftAsync 在后台调用一次模型，成功才落一版新草稿。
//
// 失败不落事实：账本里出现一版「生成失败」的制品，会被后来的人当成一次
// 生成读过，还会污染版本线。失败原因走进程内进度与调用回执。
func (s *Server) runAIDraftAsync(job aiDraftJob) {
	ctx, cancel := context.WithTimeout(context.Background(), aiDraftTimeout)
	defer cancel()

	finish := func(version string, err error) {
		if err != nil {
			s.updateAIDraftRun(job.Key, func(st *aiDraftRun) {
				st.Running = false
				st.Error = truncateRunes(err.Error(), 400)
				st.Stage = artifactAction(job.Artifact) + " AI 生成未完成：" + truncateRunes(err.Error(), 200)
			})
			s.publish(job.Unit, "artifact.aiDraft.failed", map[string]any{
				"artifact": string(job.Artifact), "proj": job.Proj, "error": err.Error(),
			})
		}
		if hook := onAIDraftDone; hook != nil {
			hook(job.Proj, job.Unit, string(job.Artifact), version, err)
		}
	}

	detail := fmt.Sprintf("%s AI 生成 · %s · %s", artifactAction(job.Artifact), job.Proj, job.Unit)
	rt, release, err := s.prepareWorkerRun(ctx, domain.WorkerForArtifact(job.Artifact), job.Unit, "", artifactAction(job.Artifact)+" AI 生成", detail)
	if err != nil {
		finish("", err)
		return
	}
	// 成功标志与 token 数只在真正落账后才为真，不能把「开跑了」写成「跑成了」。
	ok, tokens := false, 0
	defer func() { release(ok, tokens) }()

	callModel := rt.Model
	if callModel == nil {
		callModel = s.WorkerModel
	}
	if callModel == nil {
		finish("", fmt.Errorf("未配置 AI 模型网关，无法生成"))
		return
	}

	prompt, err := s.buildAIDraftPrompt(ctx, job)
	if err != nil {
		finish("", err)
		return
	}
	s.updateAIDraftRun(job.Key, func(st *aiDraftRun) { st.Stage = "模型正在生成" + artifactAction(job.Artifact) + "…" })
	instruction := aiDraftInstruction(job.Artifact)
	sysPrompt := appendWorkerPromptExtra(instruction, rt.SystemPromptExtra)
	comp, err := callModel.CompleteWithMaxTokens(ctx, sysPrompt, prompt, aiDraftMaxTokens)
	if err != nil {
		finish("", fmt.Errorf("%s AI 生成调用模型失败：%w", artifactAction(job.Artifact), err))
		return
	}
	text := domain.UnwrapMarkdownFence(comp.Text)
	if problems := domain.AIDraftProblems(text, job.Artifact); len(problems) > 0 {
		// 质量不达标同样不落账：占位正文进版本线，比没有这一版更糟。
		finish("", fmt.Errorf("%s AI 生成结果不可用：%s", artifactAction(job.Artifact), strings.Join(problems, "；")))
		return
	}

	version, err := s.appendAIDraft(ctx, job, text)
	if err != nil {
		finish("", err)
		return
	}
	s.updateAIDraftRun(job.Key, func(st *aiDraftRun) {
		st.Running = false
		st.Error = ""
		st.Version = version
		st.Stage = fmt.Sprintf("%s %s 已生成草稿 %s（未确认）", artifactAction(job.Artifact), job.InputsNote, version)
	})
	ok, tokens = true, comp.Tokens
	s.publish(job.Unit, "artifact.aiDraft", map[string]any{
		"artifact": string(job.Artifact), "version": version, "proj": job.Proj,
	})
	finish(version, nil)
}

// appendAIDraft 把生成结果落成一版新草稿。
//
// 落账前重读一次账本：模型跑完时上游可能已经换了确认版本，这一版就代表不了
// 人选的输入，宁可按真实原因丢弃，也不要落一版一生成就过期的草稿。
func (s *Server) appendAIDraft(ctx context.Context, job aiDraftJob, text string) (string, error) {
	note := fmt.Sprintf("AI 生成 · 基于 %s", job.InputsNote)
	if job.Note != "" {
		note += " · " + truncateRunes(job.Note, 60)
	}
	for range aiDraftAppendRetry {
		if err := s.aiDraftInputsStillCurrent(ctx, job); err != nil {
			return "", err
		}
		v, err := s.loadCurrent(ctx, job.Unit)
		if err != nil {
			return "", err
		}
		next, err := domain.NextVersion(domain.Latest(v.Versions, job.Artifact))
		if err != nil {
			return "", fmt.Errorf("%w：%v", errBadRequest, err)
		}
		ver := domain.Version{
			T: job.Artifact, V: next, At: nowStamp(), By: job.Role,
			Source: domain.SourceAIDraft, DF: append([]domain.Ref(nil), job.Inputs...),
			St: domain.StDraft, Note: note, MD: text,
		}
		if job.Artifact == domain.AD {
			// 结构化只能是未确认的预填：生成时 Confirmed 一律为 false，
			// 确认仍走既有的 ad-structure 路径（服务端在那里强制置位并记人）。
			c, _ := domain.ExtractADStructure(text, next)
			c.Confirmed, c.ConfirmedBy, c.ConfirmedAt = false, "", ""
			c.ExtractedFrom = next
			norm := domain.NormalizeADContract(c)
			ver.Structured = &norm
		}
		if s.isUnitOrProjectDeleting(ctx, job.Unit, job.Proj) {
			return "", fmt.Errorf("%w：目标单元或项目正在彻底删除清理中", errDeletingConflict)
		}
		_, err = s.Log.Append(ctx, job.Unit, store.FactArtifactDrafted, job.Role, ver,
			store.AppendCondition{AfterSeq: v.Seq})
		if errors.Is(err, store.ErrSnapshotChanged) {
			continue
		}
		if err != nil {
			return "", err
		}
		return next, nil
	}
	return "", store.ErrAppendBusy
}

// loadCurrent 重放单元账本（与 load 同源，但只接 ctx，后台协程用得到）。
func (s *Server) loadCurrent(ctx context.Context, unit string) (*store.View, error) {
	facts, err := s.Log.Load(ctx, unit)
	if err != nil {
		return nil, err
	}
	return store.Project(unit, facts)
}

// aiDraftInputsStillCurrent 核对锁定的输入是否仍是「现在该用的那一版」。
func (s *Server) aiDraftInputsStillCurrent(ctx context.Context, job aiDraftJob) error {
	brd, err := s.loadBRD(ctx, job.Proj)
	if err != nil {
		return err
	}
	confirmed := brd.Confirmed()
	for _, ref := range job.Inputs {
		switch ref.T {
		case domain.BRDRef:
			if confirmed == nil || confirmed.V != ref.V {
				return fmt.Errorf("生成期间 BRD 的确认版本已变化（%s → %s），本次结果未落账，请重新生成",
					ref.V, confirmedText(confirmed))
			}
		case domain.PRD, domain.AD:
			pbc, err := s.loadCurrent(ctx, job.Unit)
			if err != nil {
				return err
			}
			cur, ok := acceptedArtifact(pbc, ref.T, "")
			if !ok || cur != ref.V {
				return fmt.Errorf("生成期间 %s 的已确认版本已变化（%s → %s），本次结果未落账，请重新生成",
					artifactAction(ref.T), ref.V, orNone(cur))
			}
		}
	}
	return nil
}

func orNone(v string) string {
	if v == "" {
		return "（没有已确认版本）"
	}
	return v
}

// buildAIDraftPrompt 拼提示词，并在超预算时如实标注截断。
func (s *Server) buildAIDraftPrompt(ctx context.Context, job aiDraftJob) (string, error) {
	var b strings.Builder
	brd, err := s.loadBRD(ctx, job.Proj)
	if err != nil {
		return "", err
	}
	brdText := ""
	for _, ref := range job.Inputs {
		if ref.T != domain.BRDRef {
			continue
		}
		if v := brd.Version(ref.V); v != nil {
			brdText = v.Text
		}
	}
	b.WriteString("【已确认 BRD " + job.Inputs[0].V + "】\n")
	body, cut := truncateForPrompt(brdText, aiDraftBRDCap)
	b.WriteString(body)
	if cut {
		b.WriteString("\n（BRD 正文超出生成预算，后面部分未纳入本次生成）\n")
	}

	pbc, err := s.loadCurrent(ctx, job.Unit)
	if err != nil {
		return "", err
	}
	for _, ref := range job.Inputs {
		if ref.T != domain.PRD && ref.T != domain.AD {
			continue
		}
		ver, ok := domain.Find(pbc.Versions, ref.T, ref.V)
		if !ok {
			return "", fmt.Errorf("读不到已确认的 %s %s", artifactAction(ref.T), ref.V)
		}
		b.WriteString("\n【已确认 " + artifactAction(ref.T) + " " + ver.V + "】\n")
		doc, cut := truncateForPrompt(ver.MD, aiDraftDocCap)
		b.WriteString(doc)
		if cut {
			b.WriteString("\n（正文超出生成预算，后面部分未纳入本次生成）\n")
		}
	}
	if job.Note != "" {
		b.WriteString("\n【人补充的要求】\n")
		note, _ := truncateForPrompt(job.Note, aiDraftNoteCap)
		b.WriteString(note + "\n")
	}
	b.WriteString("\n只输出 markdown 正文，不要前言、不要解释你的做法。")
	return b.String(), nil
}

// aiDraftInstruction 是三种制品的生成指令。
//
// 结构上必须能过 domain.AIDraftProblems 的阈值：二级标题数量、正文量、
// AT 的 AT-/AC- 编号、AD 的契约区块——写清楚是为了让模型一次就给出可用的形状，
// 而不是靠事后重试碰运气。
func aiDraftInstruction(t domain.Artifact) string {
	switch t {
	case domain.PRD:
		return `你是 i3 交付工作台的业务分析师。请只依据下面给出的【已确认 BRD】，（如有）【人补充的要求】，为当前交付单元写一份 PRD 草稿。
要求：
1. 用简体中文，输出 markdown 正文，至少 4 个二级标题（## 开头），建议为：
   ## 1. 业务目标与范围
   ## 2. 角色与主要流程
   ## 3. 业务规则与边界
   ## 4. 数据口径与权限
   ## 5. 验收要点（每条写 Given / When / Then）
2. 只写 BRD 支持得住的内容。BRD 没说的决策，在对应小节写「待确认：……」并给出建议，不要编造数字、接口或外部系统。
3. 不要输出任何解释、前言或「下面是……」之类的话，直接输出正文。`
	case domain.AD:
		return `你是 i3 交付工作台的架构师。请只依据下面给出的【已确认 BRD】与【已确认 PRD】，为当前交付单元写一份 AD（架构设计）草稿。
要求：
1. 用简体中文，输出 markdown 正文，至少 5 个二级标题，且必须包含这四个区块标题（用表格写内容）：
   ## 组件设计（表格列：名称 | 类型 | 职责 | 端口）
   ## 对外接口（表格列：方法 | 路径 | 说明 | 入参 | 出参 | 错误码）
   ## 事件（表格列：主题 | 方向 | 载荷）
   ## 数据模型（表格列：实体 | 字段 | 关系）
2. 接口必须是「方法 + / 开头的路径」的形式，事件主题必须是带点的小写标识（如 order.created）。
3. 技术栈沿用 PRD 里已经写明的内容；PRD 没写的，在对应区块写「待确认：……」，不要擅自替换语言或框架，不要编造外部系统。
4. 不要输出任何解释、前言，直接输出正文。`
	default: // AT
		return `你是 i3 交付工作台的测试分析师。请只依据下面给出的【已确认 BRD】、【已确认 PRD】与【已确认 AD】，为当前交付单元写一份 AT（验收标准）草稿。
要求：
1. 用简体中文，输出 markdown 正文，至少 3 个二级标题，建议为：
   ## 1. 验收范围
   ## 2. 验收用例
   ## 3. 非功能与边界
2. 每条验收用例必须用 ### 标题加编号开头，编号从 AT-01 起，并写清 Given（前提）、When（操作）、Then（预期），例如：
   ### AT-01 查询账单
   - Given 业主已完成登录
   - When 进入账单页
   - Then 看到本期应缴金额与到期日
3. 只覆盖 PRD 与 AD 支持得住的行为，不要编造接口或数据。缺少依据的写「待确认：……」。
4. 不要输出任何解释、前言，直接输出正文。`
	}
}

// aiDraftViews 给出单元里 PRD / AD / AT 最新一版 AI 生成草稿的读时状态。
//
// 两件事只在这里算，账本一条不改：
//   - Confirmed：同制品已有 accepted 版本，且它就是这一版（提交即接受走的是
//     artifact.accepted / 提交树，投影里 St 会变）；
//   - Stale：DF 指向的上游现在已经有更新的确认版本。上游口径：
//     BRD 取 brd.Confirmed()（最新已确认那一版），PRD / AD 取最新 accepted 版本。
//     这就是「BRD 0.3 → 0.4」这类过期的判据：DF 里的 v 与当前确认版本比。
func (s *Server) aiDraftViews(ctx context.Context, v *store.View, proj string) ([]aiDraftView, error) {
	brd, err := s.loadBRD(ctx, proj)
	if err != nil {
		return nil, err
	}
	confirmedBRD := ""
	if c := brd.Confirmed(); c != nil {
		confirmedBRD = c.V
	}
	upstream := func(t domain.Artifact) (string, bool) {
		switch t {
		case domain.BRDRef:
			return confirmedBRD, confirmedBRD != ""
		case domain.PRD, domain.AD:
			cur, ok := acceptedArtifact(v, t, "")
			return cur, ok
		}
		return "", false
	}
	var out []aiDraftView
	for _, t := range []domain.Artifact{domain.PRD, domain.AD, domain.AT} {
		cur, ok := domain.LatestVersion(v.Versions, t)
		if !ok || cur.Source != domain.SourceAIDraft {
			continue
		}
		row := aiDraftView{
			Artifact: string(t), Version: cur.V, Note: cur.Note, By: cur.By, At: cur.At,
			Confirmed: cur.St == domain.StAccepted,
		}
		row.StaleOn = domain.StaleAIInputs(cur.DF, upstream)
		row.Stale = len(row.StaleOn) > 0
		if row.Stale {
			parts := make([]string, 0, len(row.StaleOn))
			for _, on := range row.StaleOn {
				parts = append(parts, fmt.Sprintf("基于 %s %s，当前 %s", domain.ArtifactCN(on.T), on.V, orNone(on.Current)))
			}
			row.Text = strings.Join(parts, "；") + "，已过期 · 请重新生成"
		}
		out = append(out, row)
	}
	return out, nil
}

// aiDraftAvailability 装配 /api/state 上 AI 生成能力的可用状态。
//
// Configured 与接口拒绝的口径一致（s.WorkerModel != nil）：页面据此决定
// 按钮是「可点」还是「点了会说没配模型」，不是两套解释。
func (s *Server) aiDraftAvailability(proj, unit string, rows []aiDraftView) aiDraftAvailability {
	out := aiDraftAvailability{Configured: s.WorkerModel != nil}
	if s.WorkerModel != nil {
		out.Model = s.WorkerModel.Name()
	}
	for _, t := range []domain.Artifact{domain.PRD, domain.AD, domain.AT} {
		key := aiDraftKey(proj, unit, t)
		if st := s.getAIDraftRun(key); st != nil {
			if out.Running == nil {
				out.Running = map[string]aiDraftRun{}
			}
			out.Running[string(t)] = *st
		}
	}
	for _, row := range rows {
		if !row.Stale {
			continue
		}
		if out.Stale == nil {
			out.Stale = map[string]bool{}
		}
		out.Stale[row.Artifact] = true
	}
	return out
}

// aiDraftStatus 是读取生成进度的回执（GET …/artifacts/{artifact}/ai-draft）。
func (s *Server) aiDraftStatus(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	proj, unit := r.PathValue("id"), r.PathValue("unitID")
	t, ok := parseAIDraftArtifact(r.PathValue("artifact"))
	if !ok {
		return fmt.Errorf("%w：AI 生成只支持 %s（不区分大小写）", errBadRequest, aiDraftableList())
	}
	if err := s.requireProjectUnit(r.Context(), proj, unit); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"proj": proj, "unit": unit, "artifact": t,
		"status": s.getAIDraftRun(aiDraftKey(proj, unit, t)),
	})
	return nil
}
