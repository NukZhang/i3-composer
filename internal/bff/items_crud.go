package bff

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

const errItemStartedReadOnlyMsg = "该工作项已开始执行或已完成，仅支持查看，不允许修改或删除"

var validItemTypes = map[string]bool{
	"feature": true,
	"defect":  true,
	"task":    true,
	"new":     true,
	"backlog": true,
	"doc":     true,
}

var validItemModes = map[string]bool{
	"fast":   true,
	"spec":   true,
	"guided": true,
}

// itemIsUnstarted 提供纯投影层的「未开始」判定：
// 工作项自身（经父子状态同步后的有效视图）及挂在其下的全部子任务均须处于未开始状态。
func itemIsUnstarted(v *store.View, it *store.Item) bool {
	if it == nil {
		return false
	}
	if !store.ItemIsUnstarted(v, it) {
		return false
	}
	if !store.ItemSelfUnstarted(effectiveTaskItem(v, it)) {
		return false
	}
	return true
}

// itemIsUnstarted 结合实时评审/整改运行态与 AI 交付运行记录判断工作项是否仍处于「未开始」。
// 与前端 derive.js 的 isBacklogItemMutable 保持同一口径：只要自身、父 Story、任意子任务已开始，
// 或正在运行 AI 评审/整改，或已有 AI 交付运行记录，均视为已开始并严格只读。
func (s *Server) itemIsUnstarted(ctx context.Context, pbc string, v *store.View, it *store.Item) bool {
	if !itemIsUnstarted(v, it) {
		return false
	}
	targetPBC := strings.TrimSpace(pbc)
	if targetPBC == "" {
		targetPBC = it.PBC
	}
	eff := s.applyLiveReviewState(targetPBC, effectiveTaskItem(v, it))
	if !store.ItemSelfUnstarted(eff) {
		return false
	}
	if running, _ := s.getReviewState(targetPBC, it.ID); running {
		return false
	}
	if running, _ := s.getReworkState(targetPBC, it.ID); running {
		return false
	}
	if it.Parent != "" {
		if running, _ := s.getReviewState(targetPBC, it.Parent); running {
			return false
		}
		if running, _ := s.getReworkState(targetPBC, it.Parent); running {
			return false
		}
	}

	watchIDs := map[string]bool{it.ID: true}
	if it.Parent != "" {
		watchIDs[it.Parent] = true
	}
	if v != nil {
		for _, child := range v.Items {
			if child == nil || child.Parent != it.ID {
				continue
			}
			childEff := s.applyLiveReviewState(targetPBC, child)
			if !store.ItemSelfUnstarted(childEff) {
				return false
			}
			if running, _ := s.getReviewState(targetPBC, child.ID); running {
				return false
			}
			if running, _ := s.getReworkState(targetPBC, child.ID); running {
				return false
			}
			watchIDs[child.ID] = true
		}
	}

	if s.itemHasAIDeliveryRun(ctx, targetPBC, watchIDs) {
		return false
	}
	return true
}

// itemHasAIDeliveryRun 检查目标工作项集合是否已存在 AI Backlog 交付运行记录。
func (s *Server) itemHasAIDeliveryRun(ctx context.Context, pbc string, ids map[string]bool) bool {
	if s == nil || s.Log == nil || strings.TrimSpace(pbc) == "" || len(ids) == 0 {
		return false
	}
	facts, err := s.Log.Load(ctx, pbc)
	if err != nil {
		return false
	}
	for _, f := range facts {
		if f.Type != store.FactBacklogRunRequested {
			continue
		}
		var req store.BacklogRunReservation
		if json.Unmarshal(f.Payload, &req) != nil {
			continue
		}
		for _, sid := range req.IncludedStoryIDs {
			if ids[sid] {
				return true
			}
		}
	}
	return false
}

type itemUpdateRequest struct {
	ClauseIDs  *[]string `json:"clauseIds,omitempty"`
	ProtoPages *[]string `json:"protoPages,omitempty"`
	Title      *string   `json:"title"`
	T          *string   `json:"t"`
	PT         *int      `json:"pt"`
	Owner      *string   `json:"owner"`
	Type       *string   `json:"type"`
	Mode       *string   `json:"mode"`
	Accept     *[]string `json:"accept"`
	Data       *[]string `json:"data"`
	DependsOn  *[]string `json:"dependsOn"`
	AcceptBy   *string   `json:"acceptBy"`
	ComplyBy   *string   `json:"complyBy"`
}

// updateItem 处理 PATCH /api/items/{id}?pbc=<unit>：修改未开始 Backlog 工作项元信息。
// 已开始项严格返回 409 Conflict，绝不改写历史；修改通过 FactItemUpdated 追加落账并广播 SSE。
func (s *Server) updateItem(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActBacklog); err != nil {
		return err
	}
	var in itemUpdateRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in); err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	v, err := s.loadState(r, c.PBC)
	if err != nil {
		return err
	}
	it, ok := v.Items[c.ItemID]
	if !ok || it == nil {
		return fmt.Errorf("%w：%s", errNotFound, c.ItemID)
	}
	if !s.itemIsUnstarted(r.Context(), c.PBC, v, it) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": errItemStartedReadOnlyMsg})
		return nil
	}

	rawTitle := in.Title
	if rawTitle == nil {
		rawTitle = in.T
	}
	var title string
	if rawTitle == nil {
		// 更新追溯编号或前置依赖时允许省略 title，沿用工作项既有标题；其余场景仍要求显式传标题。
		if (in.DependsOn != nil || in.ClauseIDs != nil || in.ProtoPages != nil) && strings.TrimSpace(it.Title) != "" {
			title = it.Title
		} else {
			return fmt.Errorf("%w：标题必填且不能为空", errBadRequest)
		}
	} else {
		title = strings.TrimSpace(*rawTitle)
		if title == "" || len([]rune(title)) > 200 {
			return fmt.Errorf("%w：标题必填且不超过 200 字", errBadRequest)
		}
	}

	patch := store.ItemUpdated{
		ID:    c.ItemID,
		Title: title,
	}
	if patch.ClauseIDs, err = domain.NormalizeBacklogTrace(in.ClauseIDs, false); err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	if patch.ProtoPages, err = domain.NormalizeBacklogTrace(in.ProtoPages, true); err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	if in.PT != nil {
		if *in.PT < 0 || *in.PT > 99 {
			return fmt.Errorf("%w：点数需为 0~99 之间的整数", errBadRequest)
		}
		pt := *in.PT
		patch.PT = &pt
	}
	if in.Owner != nil {
		owner := strings.TrimSpace(*in.Owner)
		if len([]rune(owner)) > 64 {
			return fmt.Errorf("%w：负责人长度不能超过 64 字", errBadRequest)
		}
		patch.Owner = &owner
	}
	if in.Type != nil {
		typ := strings.ToLower(strings.TrimSpace(*in.Type))
		if !validItemTypes[typ] {
			return fmt.Errorf("%w：不支持的工作项类型 %q", errBadRequest, *in.Type)
		}
		patch.Type = &typ
	}
	if in.Mode != nil {
		mode := strings.ToLower(strings.TrimSpace(*in.Mode))
		if !validItemModes[mode] {
			return fmt.Errorf("%w：不支持的执行模式 %q", errBadRequest, *in.Mode)
		}
		patch.Mode = &mode
	}
	if in.Accept != nil {
		cleaned := cleanInputs(*in.Accept)
		if len(cleaned) == 0 {
			patch.ClearAccept = true
		} else {
			patch.Accept = cleaned
		}
	}
	if in.Data != nil {
		cleaned := cleanInputs(*in.Data)
		if len(cleaned) == 0 {
			patch.ClearData = true
		} else {
			patch.Data = cleaned
		}
	}
	if in.DependsOn != nil {
		cleanedDeps := cleanDependsOnPatchInput(v, *in.DependsOn)
		if len(cleanedDeps) == 0 {
			patch.ClearDependsOn = true
		} else {
			// 更新前置依赖前构建单元级 Story DAG 执行环检测（含自环与间接环），成环直接返回 400。
			nodes := buildStoryDAGNodesWithOverride(v, c.ItemID, cleanedDeps)
			plan := domain.BuildStoryDAG(nodes)
			if plan.HasCycle {
				writeJSON(w, http.StatusBadRequest, map[string]any{
					"error":     fmt.Sprintf("更新前置依赖失败：会引入环依赖（%s）", strings.Join(plan.CyclePath, " -> ")),
					"cyclePath": plan.CyclePath,
				})
				return nil
			}
			patch.DependsOn = cleanedDeps
		}
	}
	if in.AcceptBy != nil {
		acceptBy := strings.TrimSpace(*in.AcceptBy)
		if acceptBy == "" {
			patch.ClearAcceptBy = true
		} else {
			patch.AcceptBy = acceptBy
		}
	}
	if in.ComplyBy != nil {
		complyBy := strings.TrimSpace(*in.ComplyBy)
		if complyBy == "" {
			patch.ClearComplyBy = true
		} else {
			patch.ComplyBy = complyBy
		}
	}

	if _, err := s.Log.Append(r.Context(), c.PBC, store.FactItemUpdated, c.Role.String(), patch,
		store.AppendCondition{AfterSeq: v.Seq}); err != nil {
		return err
	}
	s.NotifyChange(c.PBC)

	updatedView, err := s.load(r, c.PBC)
	if err != nil {
		return err
	}
	updated := updatedView.Items[c.ItemID]
	if updated == nil {
		return fmt.Errorf("%w：%s", errNotFound, c.ItemID)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id":   c.ItemID,
		"item": toTaskWithSource(s.applyLiveReviewState(c.PBC, effectiveTaskItem(updatedView, updated))),
	})
	return nil
}

// deleteItem 处理 DELETE /api/items/{id}?pbc=<unit>：删除未开始 Backlog 工作项。
// 若为未开始父 Story，同时级联记录名下未开始子任务 ID 写入 FactItemDeleted 并广播 SSE；
// 已开始项（或含任意已开始子任务的 Story）严格返回 409 Conflict。
func (s *Server) deleteItem(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActBacklog); err != nil {
		return err
	}
	v, err := s.loadState(r, c.PBC)
	if err != nil {
		return err
	}
	it, ok := v.Items[c.ItemID]
	if !ok || it == nil {
		return fmt.Errorf("%w：%s", errNotFound, c.ItemID)
	}
	if !s.itemIsUnstarted(r.Context(), c.PBC, v, it) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": errItemStartedReadOnlyMsg})
		return nil
	}

	var cascadeIDs []string
	for _, child := range v.Items {
		if child != nil && child.Parent == it.ID {
			cascadeIDs = append(cascadeIDs, child.ID)
		}
	}
	sort.Strings(cascadeIDs)

	payload := store.ItemDeleted{
		ID:         it.ID,
		Title:      it.Title,
		Kind:       it.Kind,
		CascadeIDs: cascadeIDs,
		By:         c.Role.String(),
		At:         time.Now().Format("01-02 15:04"),
	}
	if _, err := s.Log.Append(r.Context(), c.PBC, store.FactItemDeleted, c.Role.String(), payload,
		store.AppendCondition{AfterSeq: v.Seq}); err != nil {
		return err
	}
	s.NotifyChange(c.PBC)

	writeJSON(w, http.StatusOK, map[string]any{
		"id":         it.ID,
		"deleted":    true,
		"cascadeIds": cascadeIDs,
	})
	return nil
}

// cleanDependsOnPatchInput 清洗 PATCH 传入的前置依赖列表：去空白、按大小写无关去重，
// 若依赖 ID 命中当前单元既有工作项则还原为账本中的规范大小写；刻意保留自引用供 BuildStoryDAG 拦截成环。
func cleanDependsOnPatchInput(v *store.View, raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	canonical := make(map[string]string)
	if v != nil {
		for id := range v.Items {
			canonical[strings.ToUpper(strings.TrimSpace(id))] = id
		}
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, s := range raw {
		dep := strings.TrimSpace(s)
		if dep == "" {
			continue
		}
		upper := strings.ToUpper(dep)
		if _, dup := seen[upper]; dup {
			continue
		}
		seen[upper] = struct{}{}
		if id, ok := canonical[upper]; ok {
			dep = id
		}
		out = append(out, dep)
	}
	return out
}

// buildStoryDAGNodesWithOverride 以当前单元的全部 Story（以及目标项自身）构造候选依赖图，
// 将 targetID 的前置依赖临时替换为 candidateDeps 用于提交前环检测。
func buildStoryDAGNodesWithOverride(v *store.View, targetID string, candidateDeps []string) []domain.StoryNode {
	if v == nil {
		return nil
	}
	nodes := make([]domain.StoryNode, 0, len(v.Items))
	for _, it := range v.Items {
		if it == nil {
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(it.Kind), "Story") && it.ID != targetID {
			continue
		}
		deps := it.DependsOn
		if it.ID == targetID {
			deps = candidateDeps
		}
		nodes = append(nodes, domain.StoryNode{
			ID:        it.ID,
			Title:     it.Title,
			DependsOn: deps,
			Data:      it.Data,
			Status:    it.St,
			Done:      storyItemIsDone(it),
			Running:   storyItemIsRunning(it),
		})
	}
	return nodes
}
