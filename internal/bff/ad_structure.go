package bff

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// AD 结构化（Gitee #IL2RJA）：把单元 AD 的契约落成可校验的元数据。
//
// 三条边界在这一层守住：
//   - 抽取只预填：从 Markdown 抽出来的结构一律 confirmed=false，谁也不能在请求体里
//     把自己说成已确认（与蓝图登记同一条约定）；
//   - 确认写新版本：确认不是「改个标记位」，而是落一版新的 AD 草稿，正文原样带上——
//     这样「哪一版被确认过」和「确认的是哪份正文」在账本上是同一件事；
//   - 判不了就说判不了：结构化依赖对不上蓝图、结构有阻断问题、结构未确认，
//     都各自给出理由，不静默、不判绿。

// adStructureView 是 AD 页结构视图的数据。
type adStructureView struct {
	Artifact   string              `json:"artifact"`
	Version    string              `json:"version"`
	Resolution domain.ADResolution `json:"resolution"`
	Blueprint  adDependencyCheck   `json:"blueprint"`
	// CanConfirm 说明当前会话能不能确认这份结构（权限 + 处在新草稿态）；
	// ConfirmBlocked 写清不能确认的原因，避免「按钮灰着但不说为什么」。
	CanConfirm     bool   `json:"canConfirm"`
	ConfirmBlocked string `json:"confirmBlocked,omitempty"`
	// CodeContract 是当前代码版本记下的契约引用（Gitee #IL2RJB）：代码 ← 契约 ← AD。
	// nil 表示这一版代码没有按已确认契约生成（或还没有代码版本）：页面据此说「判不了 / 回退」，
	// 不冒充用过契约。
	CodeContract *codeContractView `json:"codeContract,omitempty"`
}

// codeContractView 是追溯链在页面上的形状：只给读，不参与任何判定。
type codeContractView struct {
	T    string `json:"t"`
	V    string `json:"v"`
	Unit string `json:"unit,omitempty"`
	By   string `json:"by,omitempty"`
	At   string `json:"at,omitempty"`
	// Code 是记下这条引用的代码版本号：追溯链的起点。
	Code string `json:"code,omitempty"`
}

// codeContractOf 取单元当前代码版本上的契约引用。
//
// 取「最新一版代码」而不是「提交里那一版」：方案页读的是工作区的最新结论，
// 与版本线同一口径；历史版本的追溯按版本线自己看。
func codeContractOf(v *store.View) *codeContractView {
	if v == nil {
		return nil
	}
	code, ok := domain.LatestVersion(v.Versions, domain.Code)
	if !ok || code.Contract == nil {
		return nil
	}
	c := code.Contract
	return &codeContractView{T: string(c.T), V: c.V, Unit: c.Unit, By: c.By, At: c.At, Code: code.V}
}

// adDependencyCheck 是「结构化依赖能不能在蓝图上对上」的结论。
type adDependencyCheck struct {
	// Known=false 表示没有可核对的依赖（没有依赖，或这一版没有结构）：判不了，不判绿。
	Known bool `json:"known"`
	// Issues 每条都是明确警告：对不上就写清是哪个单元的哪一条。
	Issues []domain.ADIssue `json:"issues"`
	// Checked 是参与核对的目标单元数（去重后）。
	Checked int `json:"checked"`
}

// adUnitProject 查一个单元的所属项目；单元不在册时返回空串。
func (s *Server) adUnitProject(ctx context.Context, unit string) (string, error) {
	uv, err := s.loadUnits(ctx)
	if err != nil {
		return "", err
	}
	for _, u := range uv.Units {
		if u.ID == unit {
			return u.Proj, nil
		}
	}
	return "", nil
}

// adLatestVersion 取单元最新一版 AD。
func adLatestVersion(v *store.View) (domain.Version, bool) {
	if v == nil {
		return domain.Version{}, false
	}
	vs := v.Versions[domain.AD]
	if len(vs) == 0 {
		return domain.Version{}, false
	}
	return vs[len(vs)-1], true
}

// adBlueprintCheck 把结构化依赖放到项目蓝图上核对。
//
// 每个被依赖单元的接口/事件取的是蓝图页同一份 ComposeBlueprintContract 结论
// （有登记只认登记，没登记才用 AD 预填），所以「AD 页说对不上」与
// 「蓝图页看不到这条」是同一个判断，不会出现两套解释。
// 单元不属于任何项目时判不了：没有蓝图可对，不能当成「对得上」。
func (s *Server) adBlueprintCheck(r *http.Request, unit string, deps []domain.ADDependency) (adDependencyCheck, error) {
	ctx := r.Context()
	out := adDependencyCheck{Issues: []domain.ADIssue{}, Known: false}
	if len(deps) == 0 {
		return out, nil
	}
	// 声明了依赖，这次核对就「判得了」——哪怕结论是对不上。
	out.Known = true
	proj, err := s.adUnitProject(ctx, unit)
	if err != nil {
		return out, err
	}
	if proj == "" {
		out.Issues = append(out.Issues, domain.ADIssue{Where: "依赖",
			Text: "单元不在项目登记里，读不到蓝图，依赖无法核对"})
		return out, nil
	}
	bv, err := s.loadBlueprint(ctx, proj)
	if err != nil {
		return out, err
	}
	uv, err := s.loadUnits(ctx)
	if err != nil {
		return out, err
	}
	units := map[string]bool{}
	for _, u := range uv.Units {
		if u.Proj == proj {
			units[u.ID] = true
		}
	}
	for id, u := range uv.Removed {
		if u.Proj == proj {
			units[id] = true
		}
	}
	contracts := map[string]domain.BlueprintContract{}
	for _, d := range deps {
		target := strings.TrimSpace(d.Unit)
		if target == "" || target == unit {
			continue
		}
		if _, done := contracts[target]; done {
			continue
		}
		v, err := s.load(r, target)
		if err != nil {
			// 目标单元读不到账本（还没建、或已作废）：交给 domain 报「蓝图里没有这个单元」，
			// 不用一句 IO 错误盖掉「对不上」这个更有用的结论。
			contracts[target] = domain.BlueprintContract{Unknown: true}
			continue
		}
		contracts[target] = s.blueprintContractFor(r, target, bv, v)
	}
	out.Checked = len(contracts)
	out.Issues = domain.CheckADDependencies(unit, deps, contracts, units)
	return out, nil
}

// ADStructure 是 GET /api/artifacts/ad-structure：AD 页结构视图的全部数据。
//
// 它只读：抽取、判定、依赖核对都在服务端算好，页面原样显示结论。
func (s *Server) adStructure(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := requireExplicitUnit(r); err != nil {
		return err
	}
	if _, err := s.registeredUnit(r.Context(), c.PBC); err != nil {
		return err
	}
	v, err := s.load(r, c.PBC)
	if err != nil {
		return err
	}
	ver, ok := adLatestVersion(v)
	if !ok {
		return fmt.Errorf("%w：%s 还没有 AD 版本", errNotFound, c.PBC)
	}
	res := domain.ResolveADStructure(c.PBC, ver)
	// 生效的结构（已确认）与「照着当前草稿能预填的结构」都要核对依赖：
	// 人确认前就该看到「这条依赖蓝图上对不上」，而不是确认之后才发现。
	deps := []domain.ADDependency{}
	if res.Effective() != nil {
		deps = res.Effective().Dependencies
	}
	check, err := s.adBlueprintCheck(r, c.PBC, deps)
	if err != nil {
		return err
	}
	out := adStructureView{
		Artifact: string(domain.AD), Version: ver.V, Resolution: res, Blueprint: check,
		CanConfirm: c.can(ActAcceptProto), CodeContract: codeContractOf(v),
	}
	switch {
	case !c.can(ActAcceptProto):
		out.CanConfirm = false
		out.ConfirmBlocked = "当前会话没有确认 PO / AD 的权限"
	case res.Structure != nil:
		// 已经生效的结构不用再确认一次；要改就先抽取一版新的预填。
		out.CanConfirm = false
		out.ConfirmBlocked = "AD " + ver.V + " 的结构已确认；要改先按正文重新抽取一版"
	case res.Preview == nil && res.Draft == nil:
		out.CanConfirm = false
		out.ConfirmBlocked = "AD 正文里没有可识别的契约，无从确认"
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

// adLastConfirmedStructure 取「上一份已确认快照」：版本线里不晚于 cur 的、
// 最近一版带已确认结构的。
//
// 为什么从 cur 往前找而不是扫全表：确认是对「人看到的那一版」做的，比对的也必须是
// 那一刻之前最后一次人确认的那份。只看最新一版不够（抽取会落一版未确认的结构，
// 确认时手里那一版未必已确认过）；扫全表也不对（cur 之后若有别的确认版本，
// 拿它来比对等于用后来的决定否定当时的人）。cur 自己已确认时它就是要比对的那一份
// （重确认同一批对象属于正常操作）。cur 在版本线里找不到时退回扫全表：
// 调用方给了一个账本里没有的版本号，此时判不了「之前」，只能按最近一次确认处理。
// 一份都没有（第一次确认）返回 nil：没有可比对的快照，保护判定不生效。
func adLastConfirmedStructure(v *store.View, cur string) *domain.ADContract {
	if v == nil {
		return nil
	}
	vs := v.Versions[domain.AD]
	start := len(vs) - 1
	if cur = strings.TrimSpace(cur); cur != "" {
		found := -1
		for i := len(vs) - 1; i >= 0; i-- {
			if vs[i].V == cur {
				found = i
				break
			}
		}
		if found >= 0 {
			start = found
		}
	}
	for i := start; i >= 0; i-- {
		ver := vs[i]
		if ver.Structured != nil && ver.Structured.Confirmed {
			c := domain.NormalizeADContract(*ver.Structured)
			return &c
		}
	}
	return nil
}

// saveADStructure 是 PUT /api/artifacts/ad-structure：落一版带结构化契约的 AD 草稿。
//
// 两种用法：
//   - action=extract：按当前 Markdown 抽取预填，写一版 confirmed=false 的结构（正文照抄当前版本）；
//   - action=confirm：把请求体里那份结构标成已确认，写一版新草稿（正文照抄当前版本）。
//
// 落账时 Confirmed 一律由服务端按 action 决定：请求体里的 confirmed 不被采信。
func (s *Server) saveADStructure(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActAcceptProto); err != nil {
		return err
	}
	if err := requireExplicitUnit(r); err != nil {
		return err
	}
	if _, err := s.registeredUnit(r.Context(), c.PBC); err != nil {
		return err
	}
	var in struct {
		Action    string             `json:"action"`
		Expected  string             `json:"expected"`
		Structure *domain.ADContract `json:"structure"`
		Note      string             `json:"note"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	if in.Action != "extract" && in.Action != "confirm" {
		return fmt.Errorf("%w：action 只能是 extract 或 confirm", errBadRequest)
	}
	v, err := s.load(r, c.PBC)
	if err != nil {
		return err
	}
	cur, ok := adLatestVersion(v)
	if !ok {
		return fmt.Errorf("%w：%s 还没有 AD 版本，先生成或上传一版 AD", errBadRequest, c.PBC)
	}
	// CAS：人看到的是哪一版，就针对那一版操作。迟到的请求不能把新版本的结构盖掉。
	if want := strings.TrimSpace(in.Expected); want != "" && want != cur.V {
		return fmt.Errorf("%w：AD 已更新到 %s（你看到的是 %s），请刷新后重试", errSpecConflict, cur.V, want)
	}

	var next domain.ADContract
	switch in.Action {
	case "extract":
		if strings.TrimSpace(cur.MD) == "" {
			return fmt.Errorf("%w：AD %s 只有结构没有正文，无法抽取", errBadRequest, cur.V)
		}
		next, _ = domain.ExtractADStructure(cur.MD, cur.V)
		next.Confirmed = false
		next.ConfirmedBy, next.ConfirmedAt = "", ""
		next.ExtractedFrom = cur.V
	case "confirm":
		if in.Structure == nil {
			return fmt.Errorf("%w：确认需要给出要确认的结构（structure）", errBadRequest)
		}
		next = *in.Structure
		next.Confirmed = true
		next.ConfirmedBy = s.seat(c)
		next.ConfirmedAt = nowStamp()
		if strings.TrimSpace(next.ExtractedFrom) == "" {
			next.ExtractedFrom = cur.V
		}
	}
	next = domain.NormalizeADContract(next)
	// 设计模型 v2（#IL48ZS T1）：只有真的带了 v2 各块才写 schemaVersion=2；
	// 旧五块的契约保持原值，落账字节与改动前一致。
	next = domain.StampADSchemaVersion(next)
	// 已确认对象保护（T5）：确认一版新快照时，上一份已确认快照里
	// DecisionStatus=confirmed 的对象被改动或删除，一律拦下。判定在 domain（闸=confirm），
	// 这里只负责取「上一份已确认快照」并把结论翻成 400。
	var prevConfirmed *domain.ADContract
	if in.Action == "confirm" {
		prevConfirmed = adLastConfirmedStructure(v, cur.V)
	}
	// 阻断问题不允许落成一版已确认的结构：自相矛盾的契约生效比没契约更糟。
	// T5 起确认闸走统一入口：旧五块、v2 结构、已确认对象保护是同一套规则，
	// 只是筛选范围不同（confirm 闸不把 confirm 级提示算成阻断）。
	if next.Confirmed {
		confirmedIssues := domain.ValidateADDesignForGateAgainst(
			domain.ADGateConfirm, c.PBC, prevConfirmed, next, nil, false)
		if blocking := domain.GateBlockingIssues(domain.ADGateConfirm, confirmedIssues); len(blocking) > 0 {
			return fmt.Errorf("%w：结构有 %d 处阻断问题，不能确认：%s（%s @ %s）",
				errBadRequest, len(blocking), blocking[0].Text, blocking[0].Code, blocking[0].Path)
		}
	}
	// 锁定口径（T5）：请求体自称「已确认且没变」的对象，盖章由服务端补齐；
	// 内容没变的已确认对象原样保留上一份的 Version/By/At，不重新盖章。
	if next.Confirmed && prevConfirmed != nil {
		next = domain.PreserveADConfirmedObjectStamps(*prevConfirmed, next)
	}
	if next.Confirmed {
		next = domain.StampADConfirmedObjects(next, s.seat(c), nowStamp())
	}

	nv, err := domain.NextVersion(cur.V)
	if err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	latest := func(x domain.Artifact) string { return domain.Latest(v.Versions, x) }
	note := strings.TrimSpace(in.Note)
	if note == "" {
		if in.Action == "extract" {
			note = "抽取结构化契约（未确认）"
		} else {
			note = "确认结构化契约"
		}
	}
	ver := domain.Version{
		T: domain.AD, V: nv, At: nowStamp(), By: s.seat(c),
		Source: domain.SourceManual, DF: domain.DeriveRefs(domain.AD, latest), St: domain.StDraft,
		Note: note, MD: cur.MD, Structured: &next,
	}
	if _, err := s.Log.Append(r.Context(), c.PBC, store.FactArtifactDrafted, s.seat(c), ver,
		store.AppendCondition{AfterSeq: v.Seq}); err != nil {
		if errors.Is(err, store.ErrSnapshotChanged) {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "单元账本已更新，请刷新后重试"})
			return nil
		}
		return err
	}
	s.publish(c.PBC, "artifact.drafted", map[string]any{"artifact": string(domain.AD), "version": nv})
	writeJSON(w, http.StatusCreated, map[string]any{
		"artifact": domain.AD, "version": nv, "confirmed": next.Confirmed,
		"confirmedBy": next.ConfirmedBy, "confirmedAt": next.ConfirmedAt,
	})
	return nil
}

// adVersionView 是一版 AD 的结构（给版本线点开时用）。
type adVersionView struct {
	Version string              `json:"version"`
	Text    string              `json:"text,omitempty"`
	Stored  *domain.ADContract  `json:"stored,omitempty"`
	Res     domain.ADResolution `json:"resolution"`
	// CodeContract 是当前代码版本的契约引用；看历史 AD 时也一并给出，
	// 免得读旧版时溯源条凭空消失。
	CodeContract *codeContractView `json:"codeContract,omitempty"`
}

// adVersionStructure 是 GET /api/artifacts/ad-structure/version?v=：看历史版本的结构。
func (s *Server) adVersionStructure(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := requireExplicitUnit(r); err != nil {
		return err
	}
	if _, err := s.registeredUnit(r.Context(), c.PBC); err != nil {
		return err
	}
	want := strings.TrimSpace(r.URL.Query().Get("v"))
	if want == "" {
		return fmt.Errorf("%w：需要 ?v=<AD 版本>", errBadRequest)
	}
	v, err := s.load(r, c.PBC)
	if err != nil {
		return err
	}
	ver, ok := domain.Find(v.Versions, domain.AD, want)
	if !ok {
		return fmt.Errorf("%w：AD 没有版本 %s", errNotFound, want)
	}
	writeJSON(w, http.StatusOK, adVersionView{
		Version: ver.V, Text: ver.MD, Stored: ver.Structured,
		Res: domain.ResolveADStructure(c.PBC, ver), CodeContract: codeContractOf(v),
	})
	return nil
}
