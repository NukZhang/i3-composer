package bff

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/gitcred"
	"github.com/zhangkun/i3-composer/internal/scm"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 缺陷写回仓库 Issue（Gitee #IL2RJ4）。
//
// 这条链路把「平台里提的缺陷」和「仓库里的 issue」接起来，但不改变任何一侧的语义：
//   - 缺陷事实一条不改。写回成功落 defect.issue 引用事实，重放时并回缺陷投影；
//   - 工作项交付历史一条不改。来源只由 item.source 记录，关 issue 不动 Run / Tag；
//   - 失败如实回显。未绑定仓库、Gitee 只读、凭据失效、无权限各有各的提示，
//     且写失败时账本上不多出任何「已创建」事实。
//
// 关闭 issue 是单独动作，必须由人点。交付完成只回写评论——
// 关掉外部看板上的条目等于替人表态，流程不能自己替人做。

// defectIssueKey 是「一条缺陷一条 issue」的幂等键。
//
// 缺陷号只在单元内唯一（BUG-118 在另一个单元里是另一条缺陷），
// 所以键里必须带单元；不带就会把两个单元的缺陷认成同一条 issue。
func defectIssueKey(unit, defect string) string {
	return "i3/" + unit + "/" + defect
}

func defectIssueOp(defect, provider, repo, number string) string {
	return "defects/issue/" + defect + "/" + provider + "/" + repo + "/" + number
}

type defectIssueRequest struct {
	Labels    []string `json:"labels"`
	Assignees []string `json:"assignees"`
	Title     string   `json:"title"`
	Body      string   `json:"body"`
}

type defectIssueResponse struct {
	Unit      string              `json:"unit"`
	Defect    domain.Defect       `json:"defect"`
	Issue     *domain.DefectIssue `json:"issue"`
	Created   bool                `json:"created"`
	Item      string              `json:"item,omitempty"`
	Delivered bool                `json:"delivered,omitempty"`
}

// loadDefect 读出单元投影并按编号定位缺陷；缺陷不存在时如实 404。
func (s *Server) loadDefect(ctx context.Context, unit, defectID string) (*store.View, *domain.Defect, error) {
	facts, err := s.Log.Load(ctx, unit)
	if err != nil {
		return nil, nil, err
	}
	v, err := store.Project(unit, facts)
	if err != nil {
		return nil, nil, err
	}
	for i := range v.Defects {
		if v.Defects[i].ID == defectID {
			return v, &v.Defects[i], nil
		}
	}
	return nil, nil, fmt.Errorf("%w：缺陷 %s 不在单元 %s 的账本里", errNotFound, defectID, unit)
}

// defectUnitProject 验证单元存在并返回它所属的项目。
func (s *Server) defectUnitProject(ctx context.Context, unit string) (string, error) {
	uv, err := s.loadUnits(ctx)
	if err != nil {
		return "", err
	}
	for _, u := range uv.Units {
		if u.ID == unit {
			return u.Proj, nil
		}
	}
	return "", fmt.Errorf("%w：单元 %s 不在登记里", errNotFound, unit)
}

// issueWriteRef 准备一次写回需要的仓库与凭据；各类失败分别给出可行动的提示。
func (s *Server) issueWriteRef(ctx context.Context, unit string) (scm.Ref, store.RepoBinding, error) {
	proj, err := s.defectUnitProject(ctx, unit)
	if err != nil {
		return scm.Ref{}, store.RepoBinding{}, err
	}
	binding, err := s.projectRepoBinding(ctx, proj)
	if err != nil {
		return scm.Ref{}, store.RepoBinding{}, err
	}
	if binding == nil {
		return scm.Ref{}, store.RepoBinding{}, fmt.Errorf("%w：项目 %s 还没有绑定仓库，写回 Issue 需要先绑定 GitLab 或 GitHub 仓库", errBadRequest, proj)
	}
	if binding.Provider == gitcred.GiteeProvider {
		// Gitee 只读：这一条必须单独说清楚，否则人会以为是 token 不够。
		return scm.Ref{}, store.RepoBinding{}, fmt.Errorf("%w：%v", errBadRequest, scm.ErrIssueWriteReadOnly)
	}
	_, baseURL, token, err := s.credentialFor(ctx, binding.CredentialID)
	if err != nil {
		return scm.Ref{}, store.RepoBinding{}, err
	}
	return scm.Ref{Provider: binding.Provider, BaseURL: baseURL, Repo: binding.Repo, Token: token}, *binding, nil
}

// issueWriteCapability 回答「这个单元现在能不能写回 Issue」，并给出不能时的原因。
//
// 页面据此决定按钮能不能点、鼠标悬停说什么；服务端在写入时再判一遍，
// 两边看同一份结论，不会出现页面说能写、服务端却拒的情况。
type issueWriteCapability struct {
	Writable bool   `json:"writable"`
	Provider string `json:"provider,omitempty"`
	Repo     string `json:"repo,omitempty"`
	Reason   string `json:"reason,omitempty"`
}

func (s *Server) issueWriteCapability(ctx context.Context, unit string) issueWriteCapability {
	proj, err := s.defectUnitProject(ctx, unit)
	if err != nil {
		return issueWriteCapability{Reason: err.Error()}
	}
	binding, err := s.projectRepoBinding(ctx, proj)
	if err != nil {
		return issueWriteCapability{Reason: err.Error()}
	}
	if binding == nil {
		return issueWriteCapability{Reason: "项目还没有绑定仓库"}
	}
	if binding.Provider == gitcred.GiteeProvider {
		return issueWriteCapability{Provider: binding.Provider, Repo: binding.Repo,
			Reason: scm.ErrIssueWriteReadOnly.Error()}
	}
	if _, _, _, err := s.credentialFor(ctx, binding.CredentialID); err != nil {
		return issueWriteCapability{Provider: binding.Provider, Repo: binding.Repo, Reason: err.Error()}
	}
	return issueWriteCapability{Writable: true, Provider: binding.Provider, Repo: binding.Repo}
}

// readDefectIssue 是 GET /api/units/{id}/defects/{defect}/issue。
//
// 只读：缺陷现状、已写回的引用、能不能写回，以及工作项是否已有交付结论。
// 页面靠这一份回答决定按钮的可用性与提示，不自己猜。
func (s *Server) readDefectIssue(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	unit := r.PathValue("id")
	defectID := r.PathValue("defect")
	v, defect, err := s.loadDefect(r.Context(), unit, defectID)
	if err != nil {
		return err
	}
	item := v.Items[defect.RepairItem]
	writeJSON(w, http.StatusOK, map[string]any{
		"unit":       unit,
		"defect":     defect,
		"capability": s.issueWriteCapability(r.Context(), unit),
		"delivered":  itemDelivered(item),
	})
	return nil
}

// defectIssueCapability 是 GET /api/units/{id}/defect-issue-capability。
//
// 验证页一次读清「这个单元现在能不能写回」：缺陷可能有好几条，
// 每条都单独问一遍既慢又会给出互相矛盾的答案——能力是单元级的。
func (s *Server) defectIssueCapability(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	// 仓库身份与凭据状态是平台配置，只对有会话的人说；访客读不到也不该看到。
	if err := c.requireSigned(); err != nil {
		return err
	}
	unit := r.PathValue("id")
	writeJSON(w, http.StatusOK, map[string]any{
		"unit":       unit,
		"capability": s.issueWriteCapability(r.Context(), unit),
	})
	return nil
}

// writeDefectIssue 是 POST /api/units/{id}/defects/{defect}/issue。
func (s *Server) writeDefectIssue(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.requireSigned(); err != nil {
		return err
	}
	// 写回是 backlog 的动作：把缺陷变成需求池里一条可跟踪的条目。
	// 演示期间四个工作台角色共用操作权限，鉴权仍走会话动作，不看前端传什么。
	if err := c.require(ActBacklog); err != nil {
		return err
	}
	var in defectIssueRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&in); err != nil && r.ContentLength != 0 {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	unit := r.PathValue("id")
	defectID := strings.TrimSpace(r.PathValue("defect"))
	v, defect, err := s.loadDefect(r.Context(), unit, defectID)
	if err != nil {
		return err
	}
	// 已写回过同一条 issue：直接回原引用，不再发写请求（幂等的第一道闸）。
	if defect.Issue != nil && defect.Issue.Number != "" {
		writeJSON(w, http.StatusOK, defectIssueResponse{Unit: unit, Defect: *defect, Issue: defect.Issue,
			Created: false, Item: defect.RepairItem})
		return nil
	}
	ref, _, err := s.issueWriteRef(r.Context(), unit)
	if err != nil {
		return err
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		title = fmt.Sprintf("[缺陷 %s] %s", defect.ID, strings.TrimSpace(defect.T))
	}
	body := strings.TrimSpace(in.Body)
	if body == "" {
		body = s.defectIssueBody(r.Context(), unit, v, *defect)
	}
	res, err := scm.CreateIssue(r.Context(), scmHTTPClient, scm.IssueWriteRequest{
		Ref: ref, Title: title, Body: body, Labels: in.Labels, Assignees: in.Assignees,
		// 幂等键落在正文标记里：重复点击时按它回查到已建的那条。
		Key: defectIssueKey(unit, defect.ID),
	})
	if err != nil {
		// 平台原文照搬：401 / 403 / 404 各有各的原因，人要去仓库里解决。
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return nil
	}
	issue := &domain.DefectIssue{
		Provider: ref.Provider, Repo: ref.Repo, Number: res.Number, URL: res.URL,
		State: res.State, Key: defectIssueKey(unit, defect.ID), By: c.Role.String(), At: nowStamp(),
	}
	if issue.State == "" {
		// 平台没回状态时按「开着」记：建单成功就是新建的开放条目。
		issue.State = "open"
	}
	if err := s.recordDefectIssue(r.Context(), unit, *defect, issue); err != nil {
		// Issue 已经建出来了，但引用没落账：把编号原样回给页面，重试会命中幂等标记。
		writeJSON(w, http.StatusBadGateway, map[string]string{
			"error": fmt.Sprintf("Issue #%s 已创建（%s），但引用未落账：%v；请重试，系统会按幂等标记认回同一条",
				res.Number, res.URL, err),
			"issue": res.Number,
			"url":   res.URL,
		})
		return nil
	}
	s.publish(unit, store.FactDefectIssue, map[string]any{"defect": defect.ID, "number": res.Number})
	writeJSON(w, http.StatusCreated, defectIssueResponse{Unit: unit, Defect: *defect, Issue: issue,
		Created: true, Item: defect.RepairItem})
	return nil
}

// recordDefectIssue 落引用事实，并把这批修复项的来源指向它。
//
// 来源落 item.source 而不是改缺陷事实：需求池与工作项详情按 ItemSource 显示链接与
// 「来源已关闭」，之后常规的 issue 同步读到关闭状态时更新同一条来源，交付历史不动。
func (s *Server) recordDefectIssue(ctx context.Context, unit string, defect domain.Defect, issue *domain.DefectIssue) error {
	payload := map[string]any{"defect": defect.ID, "issue": issue}
	if _, err := s.Log.AppendOp(ctx, unit, defectIssueOp(defect.ID, issue.Provider, issue.Repo, issue.Number),
		store.FactDefectIssue, issue.By, payload); err != nil {
		return err
	}
	if defect.RepairItem == "" {
		return nil
	}
	src := &store.ItemSource{
		Kind: "issue", Provider: issue.Provider, Repo: issue.Repo, Number: issue.Number,
		Title: defect.T, URL: issue.URL, State: issue.State, Type: "defect", TypeFrom: "label",
		ReadAt: issue.At,
	}
	// 来源事实带 defect 与 issue 两个字段，getItem 的事实流能把它归到修复项，
	// 同时人一眼看得出这条来源是哪个缺陷写回来的。
	_, err := s.Log.AppendOp(ctx, unit, "defects/issue/source/"+defect.ID+"/"+issue.Number, store.FactItemSource,
		issue.By, map[string]any{"id": defect.RepairItem, "defect": defect.ID, "number": issue.Number, "source": src})
	if err != nil {
		return err
	}
	// 在修复项的协作对话里留一条系统消息：详情页看到「已建 issue #42」，
	// 不必回验证页翻缺陷列表。
	_ = s.appendItemNote(ctx, unit, "system", store.ItemNote{
		ID: defect.RepairItem, Kind: "system", Action: "defect_issue_created",
		Text: fmt.Sprintf("缺陷 %s 已写回仓库 Issue #%s（%s/%s）：%s", defect.ID, issue.Number,
			issue.Provider, issue.Repo, issue.URL),
		By: "system",
	})
	return nil
}

// defectIssueBody 是默认正文：单元、工作项、阶段与证据链接都要带上，
// 仓库里看这条 issue 的人不需要再回来问「哪一条、哪个提交、什么证据」。
func (s *Server) defectIssueBody(ctx context.Context, unit string, v *store.View, defect domain.Defect) string {
	var b strings.Builder
	fmt.Fprintf(&b, "**来源**：Ginloop 工作台 · 单元 `%s` · 缺陷 `%s`（%s）\n\n", unit, defect.ID, defect.Sev)
	fmt.Fprintf(&b, "**现象**：%s\n\n", strings.TrimSpace(defect.T))
	if strings.TrimSpace(defect.Steps) != "" {
		fmt.Fprintf(&b, "**复现步骤**\n\n%s\n\n", strings.TrimSpace(defect.Steps))
	}
	fmt.Fprintf(&b, "**关联工作项**：%s（验收项 %s）\n\n", defect.RepairItem, defect.AC)
	if len(v.Commits) > 0 {
		fmt.Fprintf(&b, "**验证提交**：`%s`\n\n", v.Commits[0].No)
	}
	fmt.Fprintf(&b, "**提缺陷人**：%s · %s\n", defect.By, defect.At)
	if link := s.appPublicURL(ctx); link != "" {
		fmt.Fprintf(&b, "\n**证据链接**：%s/?view=verify&unit=%s\n", link, unit)
	}
	// 幂等标记由 scm.CreateIssue 统一追加：这里再写一遍，正文里就有两条，
	// 回查时人也会看到重复的证据。
	return strings.TrimSpace(b.String())
}

// appPublicURL 给出页面入口。没配置时正文里就不写链接——
// 编一个地址出来，点开是空的，比没有更糟。
func (s *Server) appPublicURL(ctx context.Context) string {
	if s.PublicURL != "" {
		return strings.TrimRight(s.PublicURL, "/")
	}
	return ""
}

// requireWrittenIssue 取出缺陷已写回的 issue 引用。
func requireWrittenIssue(defect *domain.Defect) (*domain.DefectIssue, error) {
	if defect.Issue == nil || strings.TrimSpace(defect.Issue.Number) == "" {
		return nil, fmt.Errorf("%w：缺陷 %s 还没有写回仓库 Issue，请先点「建 Issue」", errBadRequest, defect.ID)
	}
	return defect.Issue, nil
}

// commentDefectIssue 是 POST /api/units/{id}/defects/{defect}/issue/comment。
//
// 默认只评论，不关闭：交付完成的结论写回外部条目，关闭留给人在仓库里决定。
func (s *Server) commentDefectIssue(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActAcceptAT); err != nil {
		return err
	}
	unit := r.PathValue("id")
	defectID := r.PathValue("defect")
	v, defect, err := s.loadDefect(r.Context(), unit, defectID)
	if err != nil {
		return err
	}
	issue, err := requireWrittenIssue(defect)
	if err != nil {
		return err
	}
	item := v.Items[defect.RepairItem]
	if item == nil || !itemDelivered(item) {
		// 没有交付结论就不回写：发一条「已交付」的评论等于凭空宣称结果。
		return fmt.Errorf("%w：工作项 %s 还没有交付结论（未打 tag / 未发布），不能回写交付评论", errBadRequest, defect.RepairItem)
	}
	ref, binding, err := s.issueWriteRef(r.Context(), unit)
	if err != nil {
		return err
	}
	if binding.Provider != issue.Provider || binding.Repo != issue.Repo {
		return fmt.Errorf("%w：缺陷 %s 写回的是 %s/%s，当前项目绑定的是 %s/%s，请先核对仓库绑定",
			errBadRequest, defect.ID, issue.Provider, issue.Repo, binding.Provider, binding.Repo)
	}
	text := fmt.Sprintf("【Ginloop 交付回写】单元 %s · 工作项 %s「%s」已交付：%s。缺陷 %s（%s）请在仓库里复核。",
		unit, item.ID, item.Title, deliverySummary(item), defect.ID, defect.Sev)
	if err := scm.CommentIssue(r.Context(), scmHTTPClient, scm.IssueRef{Ref: ref, Number: issue.Number}, text); err != nil {
		s.recordDefectIssueFailure(r.Context(), unit, defect.ID, err)
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return nil
	}
	// 评论成功后读回现状：仓库那边可能同时被关掉了，账上记的状态要跟得上。
	// 读回失败不推翻评论成功的结论，只是状态沿用上一次读到的值。
	state := issue.State
	if current, err := scm.GetIssue(r.Context(), scmHTTPClient, scm.IssueRef{Ref: ref, Number: issue.Number}); err == nil && current.State != "" {
		state = current.State
	}
	if err := s.recordDefectIssueSync(r.Context(), unit, defect.ID, state, issue.URL); err != nil {
		return err
	}
	s.publish(unit, store.FactDefectIssueSynced, map[string]any{"defect": defect.ID, "number": issue.Number})
	// 回执取自重放后的投影：评论时间、读回的状态都已经在账本里，页面据同一份事实刷新。
	return s.writeDefectIssueState(w, r, unit, defect.ID)
}

// closeDefectIssue 是 POST /api/units/{id}/defects/{defect}/issue/close。
//
// 它是独立动作：页面必须先让人确认，服务端也只接受明确请求，不随交付自动发生。
func (s *Server) closeDefectIssue(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActAcceptAT); err != nil {
		return err
	}
	unit := r.PathValue("id")
	defectID := r.PathValue("defect")
	_, defect, err := s.loadDefect(r.Context(), unit, defectID)
	if err != nil {
		return err
	}
	issue, err := requireWrittenIssue(defect)
	if err != nil {
		return err
	}
	if issue.State == "closed" {
		// 已经关了：不重复发写请求，如实回读现状。
		writeJSON(w, http.StatusOK, defectIssueResponse{Unit: unit, Defect: *defect, Issue: issue, Item: defect.RepairItem})
		return nil
	}
	ref, binding, err := s.issueWriteRef(r.Context(), unit)
	if err != nil {
		return err
	}
	if binding.Provider != issue.Provider || binding.Repo != issue.Repo {
		return fmt.Errorf("%w：缺陷 %s 写回的是 %s/%s，当前项目绑定的是 %s/%s，请先核对仓库绑定",
			errBadRequest, defect.ID, issue.Provider, issue.Repo, binding.Provider, binding.Repo)
	}
	if err := scm.CloseIssue(r.Context(), scmHTTPClient, scm.IssueRef{Ref: ref, Number: issue.Number}); err != nil {
		s.recordDefectIssueFailure(r.Context(), unit, defect.ID, err)
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return nil
	}
	// 关闭要读回确认：平台回了 2xx 不等于条目真的关了（例如只改了标签）。
	state := "closed"
	if current, err := scm.GetIssue(r.Context(), scmHTTPClient, scm.IssueRef{Ref: ref, Number: issue.Number}); err == nil && current.State != "" {
		state = current.State
	}
	if state != "closed" {
		// 读回说还没关：不落「已关闭」，如实回平台现状。
		writeJSON(w, http.StatusBadGateway, map[string]string{
			"error": fmt.Sprintf("关闭请求已发出，但仓库读回的状态仍是 %s，请在仓库里核对", state),
		})
		return nil
	}
	if err := s.recordDefectIssueSync(r.Context(), unit, defect.ID, state, issue.URL); err != nil {
		return err
	}
	s.publish(unit, store.FactDefectIssueSynced, map[string]any{"defect": defect.ID, "number": issue.Number, "state": "closed"})
	return s.writeDefectIssueState(w, r, unit, defect.ID)
}

// writeDefectIssueState 重放一次账本，按已落事实回写缺陷与引用。
// 它让写接口的响应和随后的 GET 一致：页面不必再猜「刚才那次到底写成了什么」。
func (s *Server) writeDefectIssueState(w http.ResponseWriter, r *http.Request, unit, defectID string) error {
	v, defect, err := s.loadDefect(r.Context(), unit, defectID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, defectIssueResponse{Unit: unit, Defect: *defect, Issue: defect.Issue,
		Item: defect.RepairItem, Delivered: itemDelivered(v.Items[defect.RepairItem])})
	return nil
}

func (s *Server) recordDefectIssueSync(ctx context.Context, unit, defectID, state, issueURL string) error {
	_, err := s.Log.AppendOp(ctx, unit, "defects/issue/synced/"+defectID+"/"+state, store.FactDefectIssueSynced,
		"i3-pipeline", map[string]any{"defect": defectID, "state": state, "url": issueURL})
	return err
}

// recordDefectIssueFailure 如实记下回写失败的原因。它不改变缺陷本身的任何字段，
// 页面读到 CommentError 就知道「上一次没写成功」，而不是把旧状态当成新结论。
func (s *Server) recordDefectIssueFailure(ctx context.Context, unit, defectID string, cause error) {
	_, _ = s.Log.Append(ctx, unit, store.FactDefectIssueFailed, "i3-pipeline",
		map[string]any{"defect": defectID, "error": cause.Error()})
}

// itemDelivered 判断工作项是否已有交付结论：打过 tag、发布过，或已标完成。
func itemDelivered(item *store.Item) bool {
	if item == nil {
		return false
	}
	if strings.TrimSpace(item.Tag) != "" || strings.TrimSpace(item.Version) != "" {
		return true
	}
	switch strings.TrimSpace(item.Run) {
	case "tagged", "published", "verified":
		return true
	}
	return strings.TrimSpace(item.St) == "done"
}

// deliverySummary 是回写评论里那句「凭证」：tag / 版本 / 提交，有什么写什么。
func deliverySummary(item *store.Item) string {
	parts := make([]string, 0, 3)
	if tag := strings.TrimSpace(item.Tag); tag != "" {
		parts = append(parts, "tag "+tag)
	}
	if ver := strings.TrimSpace(item.Version); ver != "" {
		parts = append(parts, "版本 "+ver)
	}
	if len(parts) == 0 {
		parts = append(parts, "已标记完成")
	}
	return strings.Join(parts, " · ")
}
