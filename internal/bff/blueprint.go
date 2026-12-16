package bff

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// jsonDecode 按统一上限解请求体：蓝图请求很小，超限直接拒绝。
func jsonDecode(r *http.Request, out any) error {
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(out); err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	return nil
}

// 蓝图（Gitee #IL2RJ5）：交付单元清单、接口/事件元数据与单元之间的依赖边。
//
// 这一层只做三件事：
//  1. 把登记（units 账本）、上线状态（各单元账本的部署事实）和蓝图事实拼成页面要的形状；
//  2. 写类动作先查权限再落账——越权在落账前 403，账本上不留事实；
//  3. 环检测通过后写全量快照。判断本身在 domain（纯函数），这里不另写一套。
//
// 为什么依赖边存「全量快照」而不是逐条增删：一张图增删一条边都要重判环，
// 快照让重放只需取最后一次登记，也不会出现「删掉的边还在」这种合并错误。

// blueprintEdge 是页面与接口共用的依赖边形状。
type blueprintEdge struct {
	From string `json:"from"`
	To   string `json:"to"`
	Via  string `json:"via,omitempty"`
}

// blueprintUnitView 是蓝图页上的一个交付单元。
//
// 三态要分清：
//   - 有数据：接口/事件有登记或从 AD 抽到了；
//   - 空：登记过但确实是空表；
//   - 判不了：既没登记、也没 AD 可抽，Unknown=true + Missing 说明缺什么。
type blueprintUnitView struct {
	ID             string                   `json:"id"`
	Name           string                   `json:"name"`
	Kind           string                   `json:"kind"`
	Responsibility string                   `json:"responsibility,omitempty"`
	Tag            string                   `json:"tag,omitempty"`
	Head           string                   `json:"head,omitempty"`
	Status         string                   `json:"status"` // planned | online | archived
	StatusText     string                   `json:"statusText"`
	Proj           string                   `json:"proj"`
	Contract       domain.BlueprintContract `json:"contract"`
	// ADVersion 是这次抽取用的 AD 版本；空 = 还没有 AD。
	ADVersion string `json:"adVersion,omitempty"`
	// Registered 说明人工登记过（哪怕是空表），页面据此不再用 AD 顶填。
	Registered bool `json:"registered"`
}

// blueprintView 是蓝图页的一次读取结果。
//
// Plan 是整张图的排序结论（含环）；Release 是「按当前勾选发这一批」的判定，
// 勾选为空时不给发布结论（页面只在编排页展示它）。
type blueprintView struct {
	Proj  string               `json:"proj"`
	Units []blueprintUnitView  `json:"units"`
	Edges []blueprintEdge      `json:"edges"`
	Plan  domain.BlueprintPlan `json:"plan"`
	// EdgeSet 记录这份依赖图是谁、什么时候登记的：空 = 还没有人登记过。
	EdgeSet *blueprintEdgeSetView `json:"edgeSet,omitempty"`
}

type blueprintEdgeSetView struct {
	By  string `json:"by,omitempty"`
	At  string `json:"at,omitempty"`
	Seq int    `json:"seq,omitempty"`
}

// loadBlueprint 读一个项目的蓝图投影。
func (s *Server) loadBlueprint(ctx context.Context, proj string) (*store.BlueprintView, error) {
	facts, err := s.sharedLog().Load(ctx, store.UnitsLog)
	if err != nil {
		return nil, err
	}
	return store.ProjectBlueprint(facts, proj)
}

// blueprintUnits 收集本项目在册单元的状态：tag、在线与否、归档与否。
//
// 「上线」只认部署事实（deploy.succeeded 且没有被 deploy.rolledback 撤销）：
// 打 tag 只是进了发布池，线上有没有这个单元是另一件事。
// 归档从两处来：单元被作废（不在 uv.Units 里、出现在 Removed），
// 或所属项目已归档——两种都不该继续排进发布顺序。
func (s *Server) blueprintUnits(r *http.Request, proj string) ([]blueprintUnitView, map[string]domain.BlueprintNode, error) {
	uv, err := s.loadUnits(r.Context())
	if err != nil {
		return nil, nil, err
	}
	pv, err := s.loadProjects(r.Context())
	if err != nil {
		return nil, nil, err
	}
	projectArchived := false
	for _, p := range pv.Projects {
		if p.ID == proj {
			projectArchived = p.Archived
		}
	}
	out := make([]blueprintUnitView, 0, len(uv.Units))
	nodes := map[string]domain.BlueprintNode{}
	seen := map[string]bool{}
	for _, u := range uv.Units {
		if u.Proj != proj {
			continue
		}
		seen[u.ID] = true
		view := blueprintUnitView{
			ID: u.ID, Name: u.Name, Kind: u.Kind, Responsibility: u.Responsibility,
			Proj: u.Proj, Status: "planned", StatusText: "规划中",
		}
		v, err := s.load(r, u.ID)
		if err != nil {
			return nil, nil, err
		}
		if len(v.Commits) > 0 {
			view.Head, view.Tag = v.Commits[0].No, v.Commits[0].Tag
		}
		online := false
		for _, d := range v.Deploys {
			if d.Status == "success" {
				online = true
			}
		}
		switch {
		case online:
			view.Status, view.StatusText = "online", "已上线"
		case view.Tag != "":
			// 打了 tag 但还没有部署成功的证据：它交付了，但线上有没有判不了，
			// 不把「已打 tag」写成「已上线」。
			view.Status, view.StatusText = "tagged", "已打 tag · 未上线"
		}
		// 项目归档之后，它下面的单元不再参与发布顺序：列表里照实说「已归档」。
		if projectArchived {
			view.Status, view.StatusText = "archived", "已归档"
			view.Contract = domain.BlueprintContract{
				APIs: []domain.BlueprintAPI{}, Events: []domain.BlueprintEvent{}, Unknown: true,
				Missing: "项目已归档，不再读取这个单元的接口/事件",
			}
		}
		out = append(out, view)
		nodes[u.ID] = domain.BlueprintNode{ID: u.ID, Name: u.Name, Online: online, Archived: projectArchived}
	}
	// 已作废的单元也要在图里出现：别人还依赖它时，发布提示必须能点名它。
	for id, u := range uv.Removed {
		if u.Proj != proj || seen[id] {
			continue
		}
		nodes[id] = domain.BlueprintNode{ID: id, Name: u.Name, Online: false, Archived: true}
		out = append(out, blueprintUnitView{
			ID: id, Name: u.Name, Kind: u.Kind, Proj: u.Proj,
			Status: "archived", StatusText: "已归档",
			Contract: domain.BlueprintContract{APIs: []domain.BlueprintAPI{}, Events: []domain.BlueprintEvent{}, Unknown: true,
				Missing: "单元已作废，不再读取它的接口/事件"},
		})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nodes, nil
}

// blueprintContractFor 组装一个单元的接口/事件：有登记只认登记，没有才用 AD 预填。
func (s *Server) blueprintContractFor(r *http.Request, unitID string, bv *store.BlueprintView, v *store.View) domain.BlueprintContract {
	in := domain.BlueprintContractInput{}
	if meta, ok := bv.BlueprintUnitMeta(unitID); ok {
		in.HasManual, in.ManualAPIs, in.ManualEvents = true, meta.APIs, meta.Events
	}
	if ver, ok := latestAD(v); ok {
		in.ADText, in.ADVersion = ver.MD, ver.V
		// 已确认的结构化 AD 优先（Gitee #IL2RJA）：人确认过的契约比正文抽出来的摘要更准确。
		if c, ok := domain.ConfirmedADContract(unitID, ver); ok {
			in.ADStructure = c
		}
	}
	return domain.ComposeBlueprintContract(in)
}

// latestAD 取单元最新一版 AD（含草稿）：抽取只是预填，草稿也能给出线索，
// 但条目标「未确认」并且带版本号，页面上能回查到原文。
func latestAD(v *store.View) (domain.Version, bool) {
	if v == nil {
		return domain.Version{}, false
	}
	vs := v.Versions[domain.AD]
	if len(vs) == 0 {
		return domain.Version{}, false
	}
	return vs[len(vs)-1], true
}

// blueprint 是 GET /api/projects/{id}/blueprint：蓝图页的全部数据。
func (s *Server) blueprint(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	proj := r.PathValue("id")
	ok, err := s.projectExists(r.Context(), proj)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%w：项目 %s 不存在", errNotFound, proj)
	}
	units, nodes, err := s.blueprintUnits(r, proj)
	if err != nil {
		return err
	}
	bv, err := s.loadBlueprint(r.Context(), proj)
	if err != nil {
		return err
	}
	edges := make([]domain.BlueprintEdge, 0, len(bv.Edges))
	viewEdges := make([]blueprintEdge, 0, len(bv.Edges))
	for _, e := range bv.Edges {
		edges = append(edges, domain.BlueprintEdge{From: e.From, To: e.To, Via: e.Via})
		viewEdges = append(viewEdges, blueprintEdge{From: e.From, To: e.To, Via: e.Via})
	}
	nodeList := make([]domain.BlueprintNode, 0, len(nodes))
	for _, n := range nodes {
		nodeList = append(nodeList, n)
	}
	for i := range units {
		if units[i].Status == "archived" {
			// 归档单元的契约不重读：它已经不再是可依赖的对象。
			continue
		}
		v, err := s.load(r, units[i].ID)
		if err != nil {
			return err
		}
		if _, ok := bv.BlueprintUnitMeta(units[i].ID); ok {
			units[i].Registered = true
		}
		if ver, ok := latestAD(v); ok {
			units[i].ADVersion = ver.V
		}
		units[i].Contract = s.blueprintContractFor(r, units[i].ID, bv, v)
	}
	out := blueprintView{
		Proj: proj, Units: units, Edges: viewEdges,
		Plan: domain.BuildBlueprintPlan(nodeList, edges),
	}
	if bv.EdgeSet != nil {
		out.EdgeSet = &blueprintEdgeSetView{By: bv.EdgeSet.By, At: bv.EdgeSet.At, Seq: bv.EdgeSet.Seq}
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

// blueprintEdgesBody 是依赖边全量登记的请求体。
//
// 传全量而不是单条增量：图是一张整体，逐条增删会让「同时有两个人各加一条」
// 变成互相覆盖。全量 + expectedSeq（CAS）只允许一个赢家。
type blueprintEdgesBody struct {
	Proj        string          `json:"proj"`
	Edges       []blueprintEdge `json:"edges"`
	ExpectedSeq int             `json:"expectedSeq,omitempty"`
}

// unitIDPattern 与建单元时的约束一致：小写字母开头的 a-z0-9-（2–24 位）。
var unitIDPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{1,23}$`)

// saveBlueprintEdges 是 PUT /api/projects/{id}/blueprint/edges。
//
// 写前做三件事：权限（ActPbc）、引用合法性（两端单元都在本项目登记里）、
// 环检测（domain 纯函数）。任何一步不过都直接拒绝，账本不留事实。
func (s *Server) saveBlueprintEdges(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActPbc); err != nil {
		return err
	}
	proj := r.PathValue("id")
	ok, err := s.projectExists(r.Context(), proj)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%w：项目 %s 不存在", errNotFound, proj)
	}
	var in blueprintEdgesBody
	if err := jsonDecode(r, &in); err != nil {
		return err
	}
	uv, err := s.loadUnits(r.Context())
	if err != nil {
		return err
	}
	known := map[string]store.Unit{}
	for _, u := range uv.Units {
		if u.Proj == proj {
			known[u.ID] = u
		}
	}
	clean := make([]store.BlueprintEdgeFact, 0, len(in.Edges))
	seen := map[string]bool{}
	for _, e := range in.Edges {
		from, to := strings.TrimSpace(e.From), strings.TrimSpace(e.To)
		via := strings.TrimSpace(e.Via)
		if from == "" || to == "" {
			return fmt.Errorf("%w：依赖边要有调用方和被调用方", errBadRequest)
		}
		if _, ok := known[from]; !ok {
			return fmt.Errorf("%w：调用方 %s 不是本项目登记里的交付单元", errBadRequest, from)
		}
		if _, ok := known[to]; !ok {
			return fmt.Errorf("%w：被调用方 %s 不是本项目登记里的交付单元", errBadRequest, to)
		}
		if from == to {
			return fmt.Errorf("%w：单元 %s 不能依赖自己", errBadRequest, from)
		}
		key := from + "\x00" + to + "\x00" + via
		if seen[key] {
			continue
		}
		seen[key] = true
		clean = append(clean, store.BlueprintEdgeFact{From: from, To: to, Via: via, Proj: proj})
	}
	// 环检测：用「新边集合」的图判，不拿旧图判——要拦的是这次写入之后的样子。
	nodes := make([]domain.BlueprintNode, 0, len(known))
	for id, u := range known {
		nodes = append(nodes, domain.BlueprintNode{ID: id, Name: u.Name})
	}
	edges := make([]domain.BlueprintEdge, 0, len(clean))
	for _, e := range clean {
		edges = append(edges, domain.BlueprintEdge{From: e.From, To: e.To, Via: e.Via})
	}
	plan := domain.BuildBlueprintPlan(nodes, edges)
	if plan.HasCycle {
		chain := plan.Cycles[0]
		names := make([]string, 0, len(chain))
		for _, id := range chain {
			if u, ok := known[id]; ok && u.Name != "" {
				names = append(names, u.Name+"（"+id+"）")
			} else {
				names = append(names, id)
			}
		}
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error":     fmt.Sprintf("保存失败：依赖会形成环（%s）；环上的单元先后关系不存在，先拆掉一条再保存", strings.Join(names, " → ")),
			"cyclePath": chain,
			"cycles":    plan.Cycles,
		})
		return nil
	}
	s.unitRegistryMu.Lock()
	defer s.unitRegistryMu.Unlock()
	bv, err := s.loadBlueprint(r.Context(), proj)
	if err != nil {
		return err
	}
	// CAS：调用方读到的是哪一版图，就该在那一版上写。并发登记只允许一个赢家。
	if in.ExpectedSeq > 0 && bv.EdgeSet != nil && in.ExpectedSeq != bv.EdgeSet.Seq {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "蓝图已更新，请刷新后重新登记"})
		return nil
	}
	if _, err := s.sharedLog().Append(r.Context(), store.UnitsLog, store.FactBlueprintEdge,
		string(c.Role), store.BlueprintEdgeSet{Proj: proj, Edges: clean, By: string(c.Role), At: stampNow()}); err != nil {
		return err
	}
	s.publish(store.UnitsLog, store.FactBlueprintEdge, map[string]any{"proj": proj, "edges": len(clean)})
	writeJSON(w, http.StatusOK, map[string]any{"proj": proj, "edges": clean, "plan": plan})
	return nil
}

// updateBlueprintUnitMeta 是 PUT /api/projects/{id}/units/{unit}/blueprint。
//
// 只写人工登记，不改单元本身：接口/事件是单元的对外契约，签了字就该能回查是谁签的。
// 空表是合法登记（人明确说这里没有），此时不再用 AD 预填。
func (s *Server) updateBlueprintUnitMeta(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActPbc); err != nil {
		return err
	}
	proj := r.PathValue("id")
	unitID := r.PathValue("unit")
	ok, err := s.projectExists(r.Context(), proj)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%w：项目 %s 不存在", errNotFound, proj)
	}
	if !unitIDPattern.MatchString(unitID) {
		return fmt.Errorf("%w：单元 id 不合法", errBadRequest)
	}
	uv, err := s.loadUnits(r.Context())
	if err != nil {
		return err
	}
	found := false
	for _, u := range uv.Units {
		if u.ID == unitID && u.Proj == proj {
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("%w：项目 %s 下没有单元 %s", errNotFound, proj, unitID)
	}
	var in struct {
		APIs   []domain.BlueprintAPI   `json:"apis"`
		Events []domain.BlueprintEvent `json:"events"`
	}
	if err := jsonDecode(r, &in); err != nil {
		return err
	}
	if len(in.APIs) > 40 || len(in.Events) > 40 {
		return fmt.Errorf("%w：一个单元最多登记 40 个接口与 40 个事件", errBadRequest)
	}
	// 写类动作先做同一套校验：和页面上看到的那份契约同一口径，避免「页面能填、接口拒收」。
	composed := domain.ComposeBlueprintContract(domain.BlueprintContractInput{
		ManualAPIs: in.APIs, ManualEvents: in.Events, HasManual: true,
	})
	if composed.Unknown && (len(in.APIs) > 0 || len(in.Events) > 0) {
		return fmt.Errorf("%w：%s", errBadRequest, composed.Missing)
	}
	s.unitRegistryMu.Lock()
	defer s.unitRegistryMu.Unlock()
	if _, err := s.sharedLog().Append(r.Context(), store.UnitsLog, store.FactBlueprintUnitMeta,
		string(c.Role), store.BlueprintMetaFact{
			Unit: unitID, Proj: proj, APIs: composed.APIs, Events: composed.Events,
			By: string(c.Role), At: stampNow(),
		}); err != nil {
		return err
	}
	s.publish(store.UnitsLog, store.FactBlueprintUnitMeta, map[string]any{"proj": proj, "unit": unitID})
	writeJSON(w, http.StatusOK, map[string]any{"unit": unitID, "contract": composed})
	return nil
}

// blueprintReleaseHint 把蓝图结论折成编排页的一句提示。
//
// 语义（与 domain.PlanBlueprintRelease 同一口径）：
//   - 有环或依赖的单元没上线 → blockers 非空，页面据此阻止这一批；
//   - 没登记任何依赖 → known=false，页面写「判不了」，但不拦发布。
//
// 这里只拼展示用的顺序，判定本身不在这层做。
func blueprintReleaseHint(nodes []domain.BlueprintNode, edges []domain.BlueprintEdge, selected []string) domain.BlueprintRelease {
	return domain.PlanBlueprintRelease(nodes, edges, selected)
}

// blueprintRelease 是 GET /api/projects/{id}/blueprint/release?units=a,b。
//
// 编排页勾选一变就要重算「这一批按依赖能不能发」，但它不该为此重读整页编排
// （编排读接口会现场探批次进程是否在线，很贵）。这个入口只做一件事：
// 拿当前勾选跑一遍 domain.PlanBlueprintRelease，把结论原样返回。
func (s *Server) blueprintRelease(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	proj := r.PathValue("id")
	ok, err := s.projectExists(r.Context(), proj)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%w：项目 %s 不存在", errNotFound, proj)
	}
	selected := splitUnitQuery(r.URL.Query().Get("units"))
	hint, edges, err := s.orchBlueprint(r, proj, selected)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"proj": proj, "selected": selected, "blueprint": hint, "edges": edges})
	return nil
}

// splitUnitQuery 解析 ?units=a,b 这类勾选清单，去空去重。
func splitUnitQuery(raw string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, part := range strings.Split(raw, ",") {
		id := strings.TrimSpace(part)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

// orchBlueprint 是编排页读取蓝图结论的内部入口：给一组勾选单元，
// 回答「按依赖先发谁、能不能这样发」。
func (s *Server) orchBlueprint(r *http.Request, proj string, selected []string) (domain.BlueprintRelease, []blueprintEdge, error) {
	_, nodes, err := s.blueprintUnits(r, proj)
	if err != nil {
		return domain.BlueprintRelease{}, nil, err
	}
	bv, err := s.loadBlueprint(r.Context(), proj)
	if err != nil {
		return domain.BlueprintRelease{}, nil, err
	}
	nodeList := make([]domain.BlueprintNode, 0, len(nodes))
	for _, n := range nodes {
		nodeList = append(nodeList, n)
	}
	edges := make([]domain.BlueprintEdge, 0, len(bv.Edges))
	out := make([]blueprintEdge, 0, len(bv.Edges))
	for _, e := range bv.Edges {
		edges = append(edges, domain.BlueprintEdge{From: e.From, To: e.To, Via: e.Via})
		out = append(out, blueprintEdge{From: e.From, To: e.To, Via: e.Via})
	}
	return blueprintReleaseHint(nodeList, edges, selected), out, nil
}
