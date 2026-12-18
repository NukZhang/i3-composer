package bff

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 本文件补的是 Super Agent 第二条交付路径里「对话内推进 Backlog / 看阶段 / 跑评审」这一段（Gitee #IL2RJD）。
//
// 不变量（与既有工具同一套）：
//   - 所有写操作都先判 ActPbc，再由 invokeAsRole 以会话角色签发内部请求，落账仍由既有 BFF 入口完成；
//     越权时返回 superAgentWriteRefusal 的同一句话，且不追加任何事实。
//   - 对话里读到的输入快照、生成记录、阶段与评审结论全部来自既有接口（backlog-inputs /
//     backlog-generations / item-detail / state），不在这里自己拼一份投影，交付台与对话台同源。
//   - 失败一律返回接口原话（extractAPIError），调用方（工具循环）会把它落成 failed 证据并发回模型，
//     对话页面不会显示成功态。
//
// 刻意不做的事：锁定输入快照（lockBacklogInputs）是人的确认动作，工具只如实报告「尚未锁定」，
// 不替人锁；打 tag、发起执行仍走既有 L2 拍板工具。

// superAgentBacklogInput 是前置检查里的一类输入。reason 由后端给出，缺口原样带回。
type superAgentBacklogInput struct {
	Kind   string `json:"kind"`
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
}

// superAgentBacklogSnapshot 是已锁定的输入快照摘要。freshness=current 才代表它仍然与当前输入一致。
type superAgentBacklogSnapshot struct {
	Seq       int      `json:"seq"`
	Hash      string   `json:"hash"`
	Freshness string   `json:"freshness"`
	Changed   []string `json:"changed,omitempty"`
}

type superAgentBacklogPreflight struct {
	Ready     bool                        `json:"ready"`
	Token     string                      `json:"token,omitempty"`
	Inputs    []superAgentBacklogInput    `json:"inputs"`
	Snapshots []superAgentBacklogSnapshot `json:"snapshots"`
}

// superAgentBacklogConflict 是生成草稿里的一条待确认项。
type superAgentBacklogConflict struct {
	ID       string `json:"id"`
	Rule     string `json:"rule,omitempty"`
	Blocking bool   `json:"blocking"`
	Status   string `json:"status"`
}

type superAgentBacklogCheck struct {
	Eligible bool     `json:"eligible"`
	Blocking []string `json:"blocking,omitempty"`
	Issues   []struct {
		Category string `json:"category"`
		ID       string `json:"id,omitempty"`
		Reason   string `json:"reason"`
	} `json:"issues"`
}

// superAgentBacklogDraft 是生成记录里与「能不能确认」有关的那几项。
type superAgentBacklogDraft struct {
	Revision         int                          `json:"revision"`
	Confirmed        bool                         `json:"confirmed"`
	ConfirmedCurrent bool                         `json:"confirmedCurrent"`
	Rejection        *store.BacklogDraftRejection `json:"rejection,omitempty"`
	Conflicts        []superAgentBacklogConflict  `json:"conflicts"`
	Check            superAgentBacklogCheck       `json:"check"`
}

// superAgentBacklogGeneration 对应 GET …/backlog-generations/{id} 的读回投影。
type superAgentBacklogGeneration struct {
	ID                  string                  `json:"id"`
	Status              string                  `json:"status"`
	StoryCount          int                     `json:"storyCount"`
	TaskCount           int                     `json:"taskCount"`
	TestCount           int                     `json:"testCount"`
	Error               string                  `json:"error,omitempty"`
	CanExecute          bool                    `json:"canExecute"`
	NotExecutableReason string                  `json:"notExecutableReason,omitempty"`
	Draft               *superAgentBacklogDraft `json:"draft"`
}

// superAgentBacklogNav 让三个 Backlog 工具统一回到 Backlog 页（不落到单元首页）。
func superAgentBacklogNav(u store.Unit) *store.SessionNavTarget {
	return &store.SessionNavTarget{
		View: "build", ProjectID: u.Proj, UnitID: u.ID, Label: "查看单元 " + u.Name + " 的 Backlog",
	}
}

func (s *Server) superAgentBacklogPath(u store.Unit, suffix string) string {
	return "/api/projects/" + url.PathEscape(u.Proj) + "/units/" + url.PathEscape(u.ID) + "/backlog-" + suffix
}

// readSuperAgentBacklogInputs 读前置检查：就绪与否、五类输入的缺口、已锁定快照的新鲜度。
func (s *Server) readSuperAgentBacklogInputs(ctx context.Context, role Role, u store.Unit) (superAgentBacklogPreflight, error) {
	code, body, err := s.invokeAsRole(ctx, role, http.MethodGet, s.superAgentBacklogPath(u, "inputs"), nil)
	if err != nil {
		return superAgentBacklogPreflight{}, err
	}
	if code != http.StatusOK {
		return superAgentBacklogPreflight{}, extractAPIError(code, body)
	}
	var pre superAgentBacklogPreflight
	if err := json.Unmarshal(body, &pre); err != nil {
		return superAgentBacklogPreflight{}, fmt.Errorf("读取 Backlog 前置检查失败：%w", err)
	}
	return pre, nil
}

// readSuperAgentBacklogGeneration 读一条生成记录。失败时返回接口原话，不拿空草稿冒充。
func (s *Server) readSuperAgentBacklogGeneration(ctx context.Context, role Role, u store.Unit, generationID string) (superAgentBacklogGeneration, error) {
	path := s.superAgentBacklogPath(u, "generations") + "/" + url.PathEscape(generationID)
	code, body, err := s.invokeAsRole(ctx, role, http.MethodGet, path, nil)
	if err != nil {
		return superAgentBacklogGeneration{}, err
	}
	if code != http.StatusOK {
		return superAgentBacklogGeneration{}, extractAPIError(code, body)
	}
	var job superAgentBacklogGeneration
	if err := json.Unmarshal(body, &job); err != nil {
		return superAgentBacklogGeneration{}, fmt.Errorf("读取 Backlog 生成记录失败：%w", err)
	}
	return job, nil
}

// missingBacklogInputs 把后端的缺口原样摊成一句话：哪一类、什么状态、后端给的原因。
// 不在这里编「请先补齐输入」这种空话——缺口是后端算的，工具只负责转述。
func missingBacklogInputs(pre superAgentBacklogPreflight) []string {
	out := make([]string, 0, len(pre.Inputs))
	for _, in := range pre.Inputs {
		if in.Status == store.BacklogInputReady {
			continue
		}
		reason := strings.TrimSpace(in.Reason)
		if reason == "" {
			reason = "后端没有给出原因（状态 " + in.Status + "）"
		}
		out = append(out, fmt.Sprintf("%s（%s）：%s", in.Kind, in.Status, reason))
	}
	return out
}

// toolGenerateBacklog 在对话里发起 Backlog 生成。
//
// 前置判据全部取自 GET …/backlog-inputs：ready 且最新快照 freshness=current 才发起；
// 没有快照时如实说「输入尚未锁定」，绝不替人锁快照（锁定是人的确认动作）。
func (s *Server) toolGenerateBacklog(ctx context.Context, req domain.ProjectSessionRun, raw string) (superAgentToolOutcome, error) {
	var args struct {
		UnitID string `json:"unitId"`
	}
	if err := decodeToolArgs(raw, &args); err != nil {
		return superAgentToolOutcome{}, err
	}
	role := Role(strings.TrimSpace(req.Role))
	if !superAgentActPbc(role) {
		return superAgentToolOutcome{}, superAgentWriteRefusal("generate_backlog")
	}
	args.UnitID = strings.TrimSpace(args.UnitID)
	if args.UnitID == "" {
		return superAgentToolOutcome{}, errors.New("缺少 unitId")
	}
	u, found, err := s.lookupUnitProject(ctx, args.UnitID)
	if err != nil {
		return superAgentToolOutcome{}, err
	}
	if !found {
		return superAgentToolOutcome{}, fmt.Errorf("交付单元 %s 不存在", args.UnitID)
	}
	pre, err := s.readSuperAgentBacklogInputs(ctx, role, u)
	if err != nil {
		return superAgentToolOutcome{}, err
	}
	// 前置不齐时带上跳转目标一起返回：工具失败仍会落一条 failed 证据，
	// 但有 NavTarget 用户就能直接去 Backlog 页补齐，不至于「报了错、不知道去哪儿看」。
	notReady := superAgentToolOutcome{NavTarget: superAgentBacklogNav(u)}
	if !pre.Ready {
		missing := missingBacklogInputs(pre)
		if len(missing) == 0 {
			return notReady, errors.New("Backlog 输入未就绪，后端没有给出缺口明细")
		}
		return notReady, fmt.Errorf("Backlog 输入还不齐，暂不发起生成：%s", strings.Join(missing, "；"))
	}
	if len(pre.Snapshots) == 0 {
		// 就绪 ≠ 可生成：生成只认锁定快照。锁定是人的确认动作，工具不代锁。
		return notReady, errors.New("输入已就绪但尚未锁定快照：请先在 Backlog 前置检查页锁定输入（锁定是人的确认动作，工具不代锁），锁定后再试")
	}
	snapshot := pre.Snapshots[0]
	if snapshot.Freshness != store.BacklogInputsCurrent {
		changed := ""
		if len(snapshot.Changed) > 0 {
			changed = "（变化项：" + strings.Join(snapshot.Changed, "、") + "）"
		}
		return notReady, fmt.Errorf("已锁定的输入快照与当前输入不一致（freshness=%s）%s：重新核对并锁定输入后再生成", snapshot.Freshness, changed)
	}
	code, body, err := s.invokeAsRole(ctx, role, http.MethodPost, s.superAgentBacklogPath(u, "generations"),
		map[string]any{"snapshotSeq": snapshot.Seq, "snapshotHash": snapshot.Hash})
	if err != nil {
		return superAgentToolOutcome{}, err
	}
	if code != http.StatusAccepted && code != http.StatusOK {
		return superAgentToolOutcome{}, extractAPIError(code, body)
	}
	var job struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(body, &job); err != nil || strings.TrimSpace(job.ID) == "" {
		return superAgentToolOutcome{}, errors.New("发起生成后没有拿到 generationId：无法确认这次生成是否已预约")
	}
	return superAgentToolOutcome{
		Payload: map[string]any{
			"ok": true, "unitId": u.ID, "projectId": u.Proj,
			"generationId": job.ID, "status": job.Status,
			"snapshotSeq": snapshot.Seq, "snapshotHash": snapshot.Hash,
			"sessionId": req.SessionID,
		},
		Summary: fmt.Sprintf("已按锁定快照（第 %d 条，%s）发起单元 %s 的 Backlog 生成：%s",
			snapshot.Seq, shortDigest(snapshot.Hash), u.ID, job.ID),
		NotifyUnit: u.ID,
		NavTarget:  superAgentBacklogNav(u),
	}, nil
}

func shortDigest(hash string) string {
	h := strings.TrimPrefix(strings.TrimSpace(hash), "sha256:")
	if len(h) > 12 {
		h = h[:12] + "…"
	}
	return h
}

// toolConfirmBacklogGeneration 确认或拒绝一版 Backlog 草稿。
//
// confirm=pass/reject；reject 必须给 note，且 note 原样作为拒绝理由落账（后端 opinion 字段）。
// expectedRevision 取自读回的草稿版本：工具不猜版本，并发改稿时由后端 CAS 拒绝。
func (s *Server) toolConfirmBacklogGeneration(ctx context.Context, req domain.ProjectSessionRun, raw string) (superAgentToolOutcome, error) {
	var args struct {
		UnitID       string `json:"unitId"`
		GenerationID string `json:"generationId"`
		Confirm      string `json:"confirm"`
		Note         string `json:"note"`
	}
	if err := decodeToolArgs(raw, &args); err != nil {
		return superAgentToolOutcome{}, err
	}
	role := Role(strings.TrimSpace(req.Role))
	if !superAgentActPbc(role) {
		return superAgentToolOutcome{}, superAgentWriteRefusal("confirm_backlog_generation")
	}
	args.UnitID = strings.TrimSpace(args.UnitID)
	args.GenerationID = strings.TrimSpace(args.GenerationID)
	args.Note = strings.TrimSpace(args.Note)
	if args.UnitID == "" || args.GenerationID == "" {
		return superAgentToolOutcome{}, errors.New("unitId 和 generationId 均为必填")
	}
	decision := strings.ToLower(strings.TrimSpace(args.Confirm))
	reject := false
	switch decision {
	case "pass", "approve", "confirm", "确认":
	case "reject", "拒绝", "打回":
		reject = true
		if args.Note == "" {
			return superAgentToolOutcome{}, errors.New("拒绝 Backlog 草稿必须给 note：拒绝理由会原样落账")
		}
	default:
		return superAgentToolOutcome{}, fmt.Errorf("confirm 只能是 pass（确认）或 reject（拒绝），收到 %q", args.Confirm)
	}
	u, found, err := s.lookupUnitProject(ctx, args.UnitID)
	if err != nil {
		return superAgentToolOutcome{}, err
	}
	if !found {
		return superAgentToolOutcome{}, fmt.Errorf("交付单元 %s 不存在", args.UnitID)
	}
	job, err := s.readSuperAgentBacklogGeneration(ctx, role, u, args.GenerationID)
	if err != nil {
		return superAgentToolOutcome{}, err
	}
	if job.Draft == nil {
		return superAgentToolOutcome{}, fmt.Errorf("生成记录 %s 还没有可确认的草稿（状态 %s）：%s", args.GenerationID, job.Status, nonEmpty(job.Error, "后端没有给出失败原因"))
	}
	payload := map[string]any{"expectedRevision": job.Draft.Revision}
	if args.Note != "" {
		payload["opinion"] = args.Note
	}
	suffix := "confirmation"
	if reject {
		suffix = "rejection"
	}
	code, body, err := s.invokeAsRole(ctx, role, http.MethodPost,
		s.superAgentBacklogPath(u, "generations")+"/"+url.PathEscape(args.GenerationID)+"/"+suffix, payload)
	if err != nil {
		return superAgentToolOutcome{}, err
	}
	if code != http.StatusOK {
		return superAgentToolOutcome{}, extractAPIError(code, body)
	}
	// 确认接口在核对不过时同样回 200（confirmed=false / state=blocked）：这不叫成功，
	// 必须把接口给的原因原样抛回模型，页面才不会显示成功态。
	var resp struct {
		State     string `json:"state"`
		Confirmed bool   `json:"confirmed"`
		Error     string `json:"error"`
		Revision  int    `json:"revision"`
	}
	_ = json.Unmarshal(body, &resp)
	if reject {
		if resp.State != "rejected" {
			return superAgentToolOutcome{}, fmt.Errorf("拒绝没有生效（state=%s）：%s", resp.State, nonEmpty(resp.Error, "后端没有给出原因"))
		}
	} else if !resp.Confirmed {
		return superAgentToolOutcome{}, fmt.Errorf("这一版 Backlog 还不能确认：%s", nonEmpty(resp.Error, "后端没有给出原因"))
	}
	// 读回确认后的同一条记录：能否执行、当前版本与否都以服务端投影为准。
	readBack, rbErr := s.readSuperAgentBacklogGeneration(ctx, role, u, args.GenerationID)
	out := map[string]any{
		"ok": true, "unitId": u.ID, "projectId": u.Proj, "generationId": args.GenerationID,
		"confirm":  map[bool]string{true: "reject", false: "pass"}[reject],
		"revision": resp.Revision, "sessionId": req.SessionID,
	}
	summary := fmt.Sprintf("已确认单元 %s 的 Backlog %s（第 %d 版）", u.ID, args.GenerationID, resp.Revision+1)
	if reject {
		summary = fmt.Sprintf("已拒绝单元 %s 的 Backlog %s（第 %d 版），拒绝理由已落账", u.ID, args.GenerationID, resp.Revision+1)
	}
	if rbErr != nil {
		out["readBackError"] = rbErr.Error()
	} else {
		out["canExecute"] = readBack.CanExecute
		if readBack.NotExecutableReason != "" {
			out["notExecutableReason"] = readBack.NotExecutableReason
		}
		if readBack.Draft != nil {
			out["confirmedCurrent"] = readBack.Draft.ConfirmedCurrent
		}
	}
	return superAgentToolOutcome{
		Payload:    out,
		Summary:    summary,
		NotifyUnit: u.ID,
		NavTarget:  superAgentBacklogNav(u),
	}, nil
}

// toolMaterializeBacklogItems 把一版已确认草稿落成工作项（Gitee #IL46D0）。
//
// 参数只认 unitId + generationId：版本与依据由后端按已确认草稿确定，不让模型猜。
// 生成动作本身是幂等的（同源重复生成跳过），工具只负责转述逐条结论：
// created / skipped / failed 各几条、失败的是哪几条、为什么。未确认的草稿由
// 后端拒绝，工具把原话带回，不假装已经生成。
func (s *Server) toolMaterializeBacklogItems(ctx context.Context, req domain.ProjectSessionRun, raw string) (superAgentToolOutcome, error) {
	var args struct {
		UnitID       string `json:"unitId"`
		GenerationID string `json:"generationId"`
	}
	if err := decodeToolArgs(raw, &args); err != nil {
		return superAgentToolOutcome{}, err
	}
	role := Role(strings.TrimSpace(req.Role))
	if !superAgentActPbc(role) {
		return superAgentToolOutcome{}, superAgentWriteRefusal("materialize_backlog_items")
	}
	args.UnitID = strings.TrimSpace(args.UnitID)
	args.GenerationID = strings.TrimSpace(args.GenerationID)
	if args.UnitID == "" || args.GenerationID == "" {
		return superAgentToolOutcome{}, errors.New("unitId 和 generationId 均为必填")
	}
	u, found, err := s.lookupUnitProject(ctx, args.UnitID)
	if err != nil {
		return superAgentToolOutcome{}, err
	}
	if !found {
		return superAgentToolOutcome{}, fmt.Errorf("交付单元 %s 不存在", args.UnitID)
	}
	path := s.superAgentBacklogPath(u, "generations") + "/" + url.PathEscape(args.GenerationID) + "/items"
	code, body, err := s.invokeAsRole(ctx, role, http.MethodPost, path, nil)
	if err != nil {
		return superAgentToolOutcome{}, err
	}
	if code != http.StatusOK {
		return superAgentToolOutcome{NavTarget: superAgentBacklogNav(u)}, extractAPIError(code, body)
	}
	var report backlogMaterializeReport
	if err := json.Unmarshal(body, &report); err != nil {
		return superAgentToolOutcome{}, fmt.Errorf("读取生成结果失败：%w", err)
	}
	created, skipped, failed := make([]string, 0), make([]string, 0), make([]string, 0)
	for _, item := range report.Items {
		switch item.Status {
		case "created":
			created = append(created, item.ItemID)
		case "skipped":
			skipped = append(skipped, item.ItemID)
		default:
			failed = append(failed, fmt.Sprintf("%s：%s", item.StoryID, item.Reason))
		}
	}
	summary := fmt.Sprintf("按已确认草稿 %s 生成工作项：新建 %d 条，跳过 %d 条，失败 %d 条",
		args.GenerationID, report.Created, report.Skipped, report.Failed)
	if len(created) > 0 {
		summary += "；新建 " + strings.Join(created, "、")
	}
	if len(skipped) > 0 {
		summary += "；已存在跳过 " + strings.Join(skipped, "、")
	}
	if len(failed) > 0 {
		summary += "；失败 " + strings.Join(failed, "；")
	}
	out := map[string]any{
		"ok": report.Failed == 0, "unitId": u.ID, "projectId": u.Proj,
		"generationId": args.GenerationID, "edition": report.Edition,
		"confirmationSeq": report.ConfirmationSeq, "replayed": report.Replayed,
		"created": report.Created, "skipped": report.Skipped, "failed": report.Failed,
		"items": report.Items, "sessionId": req.SessionID,
	}
	return superAgentToolOutcome{
		Payload:    out,
		Summary:    summary,
		NotifyUnit: u.ID,
		NavTarget:  superAgentBacklogNav(u),
	}, nil
}

// toolAnswerBacklogConflict 集中答复一条待确认项。
//
// 答复落成独立事实，草稿按「锁定输入 + 答案」重出；工具随后读回草稿，如实说明
// 还剩几条阻塞待确认项、这一版现在能不能确认——没答完就不假装可确认。
func (s *Server) toolAnswerBacklogConflict(ctx context.Context, req domain.ProjectSessionRun, raw string) (superAgentToolOutcome, error) {
	var args struct {
		UnitID       string `json:"unitId"`
		GenerationID string `json:"generationId"`
		ConflictID   string `json:"conflictId"`
		Answer       string `json:"answer"`
	}
	if err := decodeToolArgs(raw, &args); err != nil {
		return superAgentToolOutcome{}, err
	}
	role := Role(strings.TrimSpace(req.Role))
	if !superAgentActPbc(role) {
		return superAgentToolOutcome{}, superAgentWriteRefusal("answer_backlog_conflict")
	}
	args.UnitID = strings.TrimSpace(args.UnitID)
	args.GenerationID = strings.TrimSpace(args.GenerationID)
	args.ConflictID = strings.TrimSpace(args.ConflictID)
	args.Answer = strings.TrimSpace(args.Answer)
	if args.UnitID == "" || args.GenerationID == "" || args.ConflictID == "" || args.Answer == "" {
		return superAgentToolOutcome{}, errors.New("unitId、generationId、conflictId、answer 均为必填")
	}
	u, found, err := s.lookupUnitProject(ctx, args.UnitID)
	if err != nil {
		return superAgentToolOutcome{}, err
	}
	if !found {
		return superAgentToolOutcome{}, fmt.Errorf("交付单元 %s 不存在", args.UnitID)
	}
	code, body, err := s.invokeAsRole(ctx, role, http.MethodPost,
		s.superAgentBacklogPath(u, "generations")+"/"+url.PathEscape(args.GenerationID)+
			"/conflicts/"+url.PathEscape(args.ConflictID)+"/answer",
		map[string]any{"text": args.Answer})
	if err != nil {
		return superAgentToolOutcome{}, err
	}
	if code != http.StatusOK {
		return superAgentToolOutcome{}, extractAPIError(code, body)
	}
	out := map[string]any{
		"ok": true, "unitId": u.ID, "projectId": u.Proj,
		"generationId": args.GenerationID, "conflictId": args.ConflictID,
		"sessionId": req.SessionID,
	}
	summary := fmt.Sprintf("已答复单元 %s 的 Backlog 待确认项 %s", u.ID, args.ConflictID)
	job, rbErr := s.readSuperAgentBacklogGeneration(ctx, role, u, args.GenerationID)
	if rbErr != nil {
		out["readBackError"] = rbErr.Error()
	} else if job.Draft != nil {
		pending := make([]string, 0, len(job.Draft.Conflicts))
		for _, c := range job.Draft.Conflicts {
			if c.Blocking && c.Status != domain.BacklogConflictClosed {
				pending = append(pending, c.ID)
			}
		}
		out["remainingBlocking"] = pending
		out["confirmable"] = job.Draft.Check.Eligible
		if len(job.Draft.Check.Issues) > 0 {
			reasons := make([]string, 0, len(job.Draft.Check.Issues))
			for _, issue := range job.Draft.Check.Issues {
				reasons = append(reasons, issue.Reason)
			}
			out["checkIssues"] = reasons
		}
		switch {
		case len(pending) > 0:
			summary += fmt.Sprintf("；仍有 %d 条阻塞待确认项未答复（%s），这一版还不能确认", len(pending), strings.Join(pending, "、"))
		case !job.Draft.Check.Eligible:
			summary += fmt.Sprintf("；阻塞待确认项已答完，但核对清单还有 %d 项未通过，这一版还不能确认", len(job.Draft.Check.Issues))
		default:
			summary += "；阻塞待确认项已答完，核对清单全部通过，可以确认这一版"
		}
	}
	return superAgentToolOutcome{
		Payload:    out,
		Summary:    summary,
		NotifyUnit: u.ID,
		NavTarget:  superAgentBacklogNav(u),
	}, nil
}

func nonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
