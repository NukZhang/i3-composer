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
	// Authorization 是这一版的有效授权结论（Gitee #IL48ZS T6）：
	// 未授权时给出稳定 code 与原因，构建输入据此回退。
	Authorization domain.ADAuthorizationState `json:"authorization"`
	// Grants 是授权与撤销的完整审计历史（被撤销的也在，带标记）。
	Grants []domain.ADAuthorizationRecord `json:"grants"`
	// Active 是当前有效授权（指向哪一版），供页面说清「构建读的是哪一版」。
	Active domain.ADAuthorizationState `json:"activeAuthorization"`
	// ETag 是这次读取对应的结构标识：写接口用它做前置条件（If-Match / expected）。
	ETag string `json:"etag"`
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
	// 授权结论（#IL48ZS T6）：按「最新版这一版有没有被授权」读，而不是只看
	// 「账本里某处有没有一条授权」。授权指向的版本可能与最新版不同——构建读的是
	// 授权那一版，页面看的这一版也得照着说：最新版没被授权就是没被授权，
	// 不能借旧版本的授权给最新版背书（否则「编辑后必须重新授权」在页面上失效）。
	authView := v.ADAuthorizations()
	auth := domain.ADAuthorizationFor(c.PBC, ver, v.Versions[domain.AD], authView.Grants, authView.Revokes)
	// Active 是「当前有效授权指向哪一版」，与「这一版授权了吗」分开给：
	// 两者不同时页面要能同时说清「构建读的是 1.0.1」与「你看的 1.0.2 未授权」。
	active := domain.ADAuthorizationOf(c.PBC, v.Versions[domain.AD], authView.Grants, authView.Revokes)
	res := domain.WithADAuthorization(domain.ResolveADStructure(c.PBC, ver), auth)
	// 生效的结构（已确认且已授权）与「照着当前草稿能预填的结构」都要核对依赖：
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
		Authorization: auth, Active: active,
		Grants: authView.History, ETag: adStructureETag(ver, authView.Writes()),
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

// adStructureETag 是一版 AD 结构的 ETag：版本号 + 结构摘要。
//
// 为什么不只用版本号：历史账本里有同号条目，且同一版本号下的结构内容在确认前后
// 会变（草稿 → 确认）。把摘要拼进来，「你看到的那份内容」才是一个可核对的东西——
// 并发写的一方拿着旧摘要来，必然对不上，冲突说得出口。
// 没有结构时不带摘要段：这一版的标识就是版本号本身。
//
// 第三段是授权写次数（授权 + 撤销事实数）：授权不产生新 AD 版本，只靠版本号与
// 结构摘要无法区分「授权前」与「授权后」。带上它，并发两个授权/撤销里只有先到
// 的一方成功，另一方 409 并被告知现在是什么状态。
func adStructureETag(v domain.Version, auths int) string {
	etag := strings.TrimSpace(v.V)
	if v.Structured != nil {
		sum := strings.TrimPrefix(domain.ADStructureDigest(domain.NormalizeADContract(*v.Structured)), "sha256:")
		if len(sum) > 12 {
			sum = sum[:12]
		}
		etag += "@" + sum
	}
	return fmt.Sprintf("%s#%d", etag, auths)
}

// adETagMatches 判写请求的前置条件是否与当前 ETag 一致。
//
// 支持三种写法（用户在 PR 里问「两者关系」，这里统一说清）：
//   - If-Match 头：HTTP 语义，接受带引号的 ETag；* 表示「不校验」；
//   - expected 字段：本仓库既有写接口的写法，值为 AD 版本号或 ETag；
//   - 两者都给时以 If-Match 为准（HTTP 头是标准，字段是兼容入口）。
//
// 只给版本号也算匹配：旧客户端只认版本号，不能因为多了一段摘要就把它判成冲突。
func adETagMatches(r *http.Request, cur domain.Version, expected string, auths int) bool {
	want := strings.TrimSpace(expected)
	if h := strings.TrimSpace(r.Header.Get("If-Match")); h != "" {
		want = strings.Trim(strings.TrimSpace(h), `"`)
	}
	switch want {
	case "", "*":
		return true
	}
	if want == strings.TrimSpace(cur.V) {
		// 只按版本号做事的老客户端：授权写不改变版本线，不该被判成冲突。
		return true
	}
	if want == adStructureETag(cur, auths) {
		return true
	}
	return false
}

// adWriteConflict 是 CAS 失败时的 409 响应：说清「你看到的是 X，现在是 Y」。
func adWriteConflict(w http.ResponseWriter, cur domain.Version, auths int, seen string) error {
	now := adStructureETag(cur, auths)
	writeJSON(w, http.StatusConflict, map[string]any{
		"error": fmt.Sprintf("AD 已更新到 %s（你看到的是 %s），请刷新后重试",
			now, nonEmptyOr(seen, "未提供前置条件")),
		"code":      "AD_STRUCTURE_CONFLICT",
		"expected":  now,
		"version":   cur.V,
		"retryable": true,
	})
	return nil
}

func nonEmptyOr(s, fallback string) string {
	if strings.TrimSpace(s) == "" {
		return fallback
	}
	return s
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
	// 三个动作共用一个入口、一张表（Gitee #IL48ZS P8 追加 update）：
	//   extract 按正文抽取预填；confirm 把整份结构标成已确认；update 只改被点的那些块。
	// structure 的形态随动作不同（整份契约 / 块级补丁），所以先收原始 JSON 再按动作解。
	in, inContract, err := decodeADStructureWrite(w, r)
	if err != nil {
		return err
	}
	switch in.Action {
	case "extract", "confirm", "update":
	default:
		return fmt.Errorf("%w：action 只能是 extract / confirm / update", errBadRequest)
	}
	// update 在前置条件之前分流，并且自己负责那一次 CAS（adWriteContext）：
	// 同一个 expected 只判一处。放在这里之后判，等于同一份参数判两遍，第二次是死代码——
	// 删掉它不会有任何用例变红，留着却让人以为两道判定各有职责。
	if in.Action == "update" {
		return s.adUpdateStructure(w, r, c, in, in.Raw)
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
	// 前置条件接受 If-Match 头或 expected 字段，两者都认版本号与 ETag（见 adETagMatches）。
	auths := v.ADAuthorizations().Writes()
	if !adETagMatches(r, cur, in.Expected, auths) {
		return adWriteConflict(w, cur, auths, firstNonEmpty(r.Header.Get("If-Match"), in.Expected))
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
		if inContract == nil {
			return fmt.Errorf("%w：确认需要给出要确认的结构（structure）", errBadRequest)
		}
		next = *inContract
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
	at := nowStamp()
	by := s.seat(c)
	md := cur.MD
	if in.Action == "confirm" {
		md = s.adMarkdownForWrite(r.Context(), c.PBC, cur.MD, nv, by, at, next)
	}
	ver := domain.Version{
		T: domain.AD, V: nv, At: at, By: by,
		Source: domain.SourceManual, DF: domain.DeriveRefs(domain.AD, latest), St: domain.StDraft,
		Note: note, MD: md, Structured: &next,
	}
	// 编辑即清授权（T6）：这次落出的结构摘要与当前有效授权的摘要不同时，同时追加一条
	// 撤销事实（reason=content-changed，by=操作人）。撤销与新版结构在同一次写入里
	// 落链（Before 共用一次 head CAS）：读者要么看到旧结构 + 旧授权，要么看到新结构 +
	// 已撤销授权，不会读到「新内容还挂着旧授权」的中间态。
	revoked := adAutoRevokeOnEdit(v, c.PBC, next, by, domain.ADRevokeReasonContentChanged)
	cond := store.AppendCondition{AfterSeq: v.Seq}
	if revoked != nil {
		cond.Before = []store.PendingFact{{Type: store.FactADAuthorizationRevoked, Payload: *revoked}}
	}
	if _, err := s.Log.Append(r.Context(), c.PBC, store.FactArtifactDrafted, by, ver, cond); err != nil {
		if errors.Is(err, store.ErrSnapshotChanged) {
			return adWriteConflict(w, cur, v.ADAuthorizations().Writes(), firstNonEmpty(r.Header.Get("If-Match"), in.Expected))
		}
		return err
	}
	s.publish(c.PBC, "artifact.drafted", map[string]any{"artifact": string(domain.AD), "version": nv})
	s.TriggerDefaultGitLabDocSync(c.PBC, by, fmt.Sprintf("同步 AD %s（%s）", nv, note))
	out := map[string]any{
		"artifact": domain.AD, "version": nv, "confirmed": next.Confirmed,
		"confirmedBy": next.ConfirmedBy, "confirmedAt": next.ConfirmedAt,
		"etag": adStructureETag(ver, v.ADAuthorizations().Writes()+1),
	}
	if revoked != nil {
		out["revokedGrantId"] = revoked.GrantID
		out["revokedReason"] = revoked.Reason
	}
	writeJSON(w, http.StatusCreated, out)
	return nil
}

// adAutoRevokeOnEdit 判这次写入要不要自动撤销当前授权。
//
// 判定在 domain（ADRevocationForContentChange）：只有「当前有未撤销的授权事实，且
// 这次落出的结构摘要与授权摘要不同」才撤。没有授权事实的旧单元不撤——没有可撤的
// 东西，它们的迁移口径按最新版结构重判。
//
// 撤销只影响「当前有效授权」：旧授权事实照旧可读、可比较、可回退（账本只追加）。
func adAutoRevokeOnEdit(v *store.View, unit string, next domain.ADContract, by, reason string) *domain.ADAuthorizationRevocation {
	if v == nil {
		return nil
	}
	av := v.ADAuthorizations()
	cur := domain.ADAuthorizationOf(unit, v.Versions[domain.AD], av.Grants, av.Revokes)
	return domain.ADRevocationForContentChange(&cur, domain.ADStructureDigest(next), by, nowStamp(), reason, true)
}

// firstNonEmpty 取第一个非空字符串，用于报错里写清用户给的前置条件。
func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(strings.Trim(strings.TrimSpace(v), `"`))
		}
	}
	return ""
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
	// Authorization 是这一版的有效授权结论（Gitee #IL48ZS T6）：
	// 未授权时给出稳定 code 与原因，构建输入据此回退。
	Authorization domain.ADAuthorizationState `json:"authorization"`
	// Grants 是授权与撤销的完整审计历史（被撤销的也在，带标记）。
	Grants []domain.ADAuthorizationRecord `json:"grants"`
	// ETag 是这次读取对应的结构标识：写接口用它做前置条件（If-Match / expected）。
	ETag string `json:"etag"`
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
	av := v.ADAuthorizations()
	auth := domain.ADAuthorizationFor(c.PBC, ver, v.Versions[domain.AD], av.Grants, av.Revokes)
	writeJSON(w, http.StatusOK, adVersionView{
		Version: ver.V, Text: ver.MD, Stored: ver.Structured,
		Res:           domain.WithADAuthorization(domain.ResolveADStructure(c.PBC, ver), auth),
		CodeContract:  codeContractOf(v),
		Authorization: auth, Grants: av.History, ETag: adStructureETag(ver, av.Writes()),
	})
	return nil
}

// adAuthorize 是 POST /api/artifacts/ad-structure/authorize：给一版 AD 授权作为构建输入。
//
// 三件事在同一个请求里做完，任何一步不过都不落事实：
//   - 闸：结构必须存在、已确认、且按今天的规则过授权闸（authorize 闸）；
//   - 摘要：被授权内容的摘要由服务端按那一版的结构算出，请求体自报的摘要不采信；
//   - CAS：If-Match / expected 认版本号或 ETag，并发写只有一方成功（另一侧 409）。
//
// 授权的版本由请求体 adVersion 指定（默认当前最新版）；「不是最新」也要能授权，
// 因为回退与新编辑都会让最新版与授权版分离。
func (s *Server) adAuthorize(w http.ResponseWriter, r *http.Request, c reqCtx) error {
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
		ADVersion string   `json:"adVersion"`
		Scope     []string `json:"scope"`
		Expected  string   `json:"expected"`
		Note      string   `json:"note"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	v, err := s.load(r, c.PBC)
	if err != nil {
		return err
	}
	cur, ok := adLatestVersion(v)
	if !ok {
		return fmt.Errorf("%w：%s 还没有 AD 版本", errBadRequest, c.PBC)
	}
	if !adETagMatches(r, cur, in.Expected, v.ADAuthorizations().Writes()) {
		return adWriteConflict(w, cur, v.ADAuthorizations().Writes(), firstNonEmpty(r.Header.Get("If-Match"), in.Expected))
	}
	want := strings.TrimSpace(in.ADVersion)
	if want == "" {
		want = cur.V
	}
	target, ok := domain.ADVersionOf(v.Versions[domain.AD], want)
	if !ok {
		return fmt.Errorf("%w：AD 没有版本 %s", errNotFound, want)
	}
	if target.Structured == nil {
		return fmt.Errorf("%w：AD %s 没有结构化契约，没有可授权的对象", errBadRequest, want)
	}
	av := v.ADAuthorizations()
	modelName, specVersion := s.adDesignProvenance(r, c.PBC)
	grant, issues := domain.NewADAuthorization(c.PBC, target, in.Scope, s.seat(c), nowStamp(),
		modelName, specVersion, len(av.Grants))
	// 授权闸与严重度是两件事：一条「阻止授权」的待确认问题 severity 是 confirm，
	// 但它同样拦授权。这里用 ADAuthorizationBlocking 把两类都算进来。
	if blocking := domain.ADAuthorizationBlocking(issues); len(blocking) > 0 {
		return fmt.Errorf("%w：AD %s 有 %d 处阻断，不能授权：%s（%s @ %s）",
			errBadRequest, want, len(blocking), blocking[0].Text, blocking[0].Code, blocking[0].Path)
	}
	if _, err := s.Log.Append(r.Context(), c.PBC, store.FactADAuthorizationGranted, s.seat(c), grant,
		store.AppendCondition{AfterSeq: v.Seq}); err != nil {
		if errors.Is(err, store.ErrSnapshotChanged) {
			return adWriteConflict(w, cur, v.ADAuthorizations().Writes(), firstNonEmpty(r.Header.Get("If-Match"), in.Expected))
		}
		return err
	}
	s.publish(c.PBC, store.FactADAuthorizationGranted, map[string]any{
		"grantId": grant.GrantID, "adVersion": grant.ADVersion, "digest": grant.Digest,
	})
	s.TriggerDefaultGitLabDocSync(c.PBC, s.seat(c), fmt.Sprintf("同步已授权 AD %s（%s）", grant.ADVersion, grant.GrantID))
	out := map[string]any{
		"grantId": grant.GrantID, "unit": grant.Unit, "adVersion": grant.ADVersion,
		"digest": grant.Digest, "scope": grant.Scope, "by": grant.By, "at": grant.At,
	}
	if note := strings.TrimSpace(in.Note); note != "" {
		out["note"] = note
	}
	writeJSON(w, http.StatusCreated, out)
	return nil
}

// adRevokeAuthorization 是 POST /api/artifacts/ad-structure/authorize/revoke：
// 撤销当前（或点名的）授权。撤销只追加事实，不改写原授权。
func (s *Server) adRevokeAuthorization(w http.ResponseWriter, r *http.Request, c reqCtx) error {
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
		GrantID  string `json:"grantId"`
		Reason   string `json:"reason"`
		Expected string `json:"expected"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	v, err := s.load(r, c.PBC)
	if err != nil {
		return err
	}
	cur, ok := adLatestVersion(v)
	if !ok {
		return fmt.Errorf("%w：%s 还没有 AD 版本", errBadRequest, c.PBC)
	}
	if !adETagMatches(r, cur, in.Expected, v.ADAuthorizations().Writes()) {
		return adWriteConflict(w, cur, v.ADAuthorizations().Writes(), firstNonEmpty(r.Header.Get("If-Match"), in.Expected))
	}
	av := v.ADAuthorizations()
	grant, ok := domain.EffectiveADAuthorization(av.Grants, av.Revokes)
	if !ok {
		return fmt.Errorf("%w：%s 当前没有有效授权可撤销", errBadRequest, c.PBC)
	}
	if want := strings.TrimSpace(in.GrantID); want != "" && want != grant.GrantID {
		return fmt.Errorf("%w：当前有效授权是 %s，不是 %s", errBadRequest, grant.GrantID, want)
	}
	rev := domain.NewADAuthorizationRevocation(c.PBC, grant, s.seat(c), nowStamp(),
		nonEmptyOr(in.Reason, domain.ADRevokeReasonManual), false)
	if blocking := domain.BlockingDesignIssues(domain.ValidateADAuthorizationRevocation(rev)); len(blocking) > 0 {
		return fmt.Errorf("%w：撤销记录不完整：%s（%s @ %s）",
			errBadRequest, blocking[0].Text, blocking[0].Code, blocking[0].Path)
	}
	if _, err := s.Log.Append(r.Context(), c.PBC, store.FactADAuthorizationRevoked, s.seat(c), rev,
		store.AppendCondition{AfterSeq: v.Seq}); err != nil {
		if errors.Is(err, store.ErrSnapshotChanged) {
			return adWriteConflict(w, cur, v.ADAuthorizations().Writes(), firstNonEmpty(r.Header.Get("If-Match"), in.Expected))
		}
		return err
	}
	s.publish(c.PBC, store.FactADAuthorizationRevoked, map[string]any{
		"grantId": rev.GrantID, "reason": rev.Reason,
	})
	writeJSON(w, http.StatusCreated, map[string]any{
		"grantId": rev.GrantID, "revoked": true, "reason": rev.Reason,
		"by": rev.By, "at": rev.At, "auto": rev.Auto,
	})
	return nil
}

// adRollbackStructure 是 POST /api/artifacts/ad-structure/rollback：
// 把某一历史版本的结构复制成**一版新版本**（新的 V），不修改历史版本。
//
// 语义（与 docs/ad-authorization.md 同一份口径）：
//   - 新版本必然未授权：回退不继承被回退版本的授权；若当前还有有效授权，
//     同时追加一条撤销事实（reason=rollback）；
//   - 回退也要过闸：目标历史版本的结构按今天的规则过不了 authorize 闸就如实拒绝，
//     不因为「它当年确认过」就放行；
//   - 不改历史：只追加一条 artifact.drafted，旧版本一条不动；
//   - CAS：If-Match / expected 认版本号或 ETag，冲突回 409 并说清你看到的是哪一版。
func (s *Server) adRollbackStructure(w http.ResponseWriter, r *http.Request, c reqCtx) error {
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
		From     string `json:"from"`
		Expected string `json:"expected"`
		Note     string `json:"note"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	if strings.TrimSpace(in.From) == "" {
		return fmt.Errorf("%w：回退需要给出目标历史版本（from）", errBadRequest)
	}
	v, err := s.load(r, c.PBC)
	if err != nil {
		return err
	}
	cur, ok := adLatestVersion(v)
	if !ok {
		return fmt.Errorf("%w：%s 还没有 AD 版本", errBadRequest, c.PBC)
	}
	if !adETagMatches(r, cur, in.Expected, v.ADAuthorizations().Writes()) {
		return adWriteConflict(w, cur, v.ADAuthorizations().Writes(), firstNonEmpty(r.Header.Get("If-Match"), in.Expected))
	}
	next, issues, ok := domain.ADRollbackDraft(c.PBC, v.Versions[domain.AD], in.From)
	if !ok || len(domain.ADAuthorizationBlocking(issues)) > 0 {
		blocking := domain.ADAuthorizationBlocking(issues)
		if len(blocking) == 0 {
			blocking = issues
		}
		if len(blocking) > 0 {
			return fmt.Errorf("%w：回退目标 AD %s 按今天的规则有 %d 处阻断，不能回退：%s（%s @ %s）",
				errBadRequest, strings.TrimSpace(in.From), len(blocking),
				blocking[0].Text, blocking[0].Code, blocking[0].Path)
		}
		return fmt.Errorf("%w：回退目标 AD %s 不可用", errBadRequest, in.From)
	}
	src, _ := domain.ADVersionOf(v.Versions[domain.AD], in.From)
	// 回退出来的结构沿用目标版本的正文与确认态，但版本号是新的：
	// 「这一版从哪一版回退而来」写在 Note 里，不改历史版本的 Note。
	nv, err := domain.NextVersion(cur.V)
	if err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	note := strings.TrimSpace(in.Note)
	if note == "" {
		note = "回退自 AD " + src.V
	}
	latest := func(x domain.Artifact) string { return domain.Latest(v.Versions, x) }
	at := nowStamp()
	by := s.seat(c)
	md := s.adMarkdownForWrite(r.Context(), c.PBC, src.MD, nv, by, at, next)
	ver := domain.Version{
		T: domain.AD, V: nv, At: at, By: by,
		Source: domain.SourceManual, DF: domain.DeriveRefs(domain.AD, latest), St: domain.StDraft,
		Note: note, MD: md, Structured: &next,
	}
	// 回退不继承授权：当前若还有有效授权，同一笔写入里追加一条撤销事实。
	revoked := adAutoRevokeOnEdit(v, c.PBC, next, by, domain.ADRevokeReasonRollback)
	cond := store.AppendCondition{AfterSeq: v.Seq}
	if revoked != nil {
		cond.Before = []store.PendingFact{{Type: store.FactADAuthorizationRevoked, Payload: *revoked}}
	}
	if _, err := s.Log.Append(r.Context(), c.PBC, store.FactArtifactDrafted, by, ver, cond); err != nil {
		if errors.Is(err, store.ErrSnapshotChanged) {
			return adWriteConflict(w, cur, v.ADAuthorizations().Writes(), firstNonEmpty(r.Header.Get("If-Match"), in.Expected))
		}
		return err
	}
	s.publish(c.PBC, "artifact.drafted", map[string]any{"artifact": string(domain.AD), "version": nv})
	s.TriggerDefaultGitLabDocSync(c.PBC, by, fmt.Sprintf("同步回退 AD %s（自 %s）", nv, src.V))
	out := map[string]any{
		"artifact": domain.AD, "version": nv, "from": src.V, "note": note,
		"etag": adStructureETag(ver, v.ADAuthorizations().Writes()+1), "confirmed": next.Confirmed,
		// 回退出来的一版必然是未授权：显式回报，页面不用再猜。
		"authorized": false,
	}
	if revoked != nil {
		out["revokedGrantId"] = revoked.GrantID
		out["revokedReason"] = revoked.Reason
	}
	writeJSON(w, http.StatusCreated, out)
	return nil
}

// adDesignProvenance 取授权事实要记的模型与规范版本。
//
// 口径：用这个单元最近一次设计运行记下的模型与规范版本（那是真的产出这一版设计的
// 运行），读不到就留空——不编一个「默认模型名」，判不了就空着。
//
// 设计运行落在项目的账本上（store.ADDesignLedger），授权落在单元的账本上；
// 这里跨过去读一次是只读查询，读失败按「判不了」处理，不阻断授权但也不猜。
func (s *Server) adDesignProvenance(r *http.Request, unit string) (model, specVersion string) {
	ctx := r.Context()
	proj, err := s.adUnitProject(ctx, unit)
	if err != nil || proj == "" {
		return "", ""
	}
	facts, err := s.sharedLog().Load(ctx, store.ADDesignLedger)
	if err != nil {
		return "", ""
	}
	runs, err := store.ProjectADDesignRuns(facts, proj)
	if err != nil {
		return "", ""
	}
	for i := len(runs.Runs) - 1; i >= 0; i-- {
		run := runs.Runs[i]
		if strings.TrimSpace(run.Run.Scope) != domain.ADDesignScopePBC+unit {
			continue
		}
		return strings.TrimSpace(run.Run.Model), strings.TrimSpace(run.Run.SpecVersion)
	}
	return "", ""
}

// adPreviousADStructure 取「当前版本之前最近一版 AD 的结构」（Gitee #IL48ZS T10）。
//
// 与 adLastConfirmedStructure 的区别：后者要求「已确认」，是确认保护的比对基准；
// 决策变化要回答的是「这一版比上一版改了什么」，上一版没确认过也照样是比对对象。
// 没有上一版时返回 nil，调用方按「判不了」处理。
func adPreviousADStructure(v *store.View, cur string) *domain.ADContract {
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
			start = found - 1
		}
	}
	for i := start; i >= 0; i-- {
		if vs[i].Structured != nil {
			c := domain.NormalizeADContract(*vs[i].Structured)
			return &c
		}
	}
	return nil
}

// adMarkdownForWrite 在写入结构化 AD（编辑 / 对象确认 / 撤销确认 / 整份确认 / 回退）时决定 ver.MD：
//   - 若原 MD 为空、原 MD 本就是自动派生、或契约属于 v2 结构化模型，则同步重渲完整 Markdown，消除空正文与结构漂移；
//   - 若原 MD 是人工手写的老 v1 正文（非空、非派生且 schemaVersion < 2），则原样保留不覆写，兼容历史手写工作流。
func (s *Server) adMarkdownForWrite(ctx context.Context, unitID, curMD, version, by, at string, next domain.ADContract) string {
	if strings.TrimSpace(curMD) != "" && !domain.IsGeneratedADMarkdown(curMD) && domain.EffectiveADSchemaVersion(next) < domain.ADContractSchemaVersion {
		return curMD
	}
	meta := domain.ADMarkdownMeta{
		UnitID:      unitID,
		Version:     version,
		StageScope:  next.StageScope,
		By:          by,
		At:          at,
		Confirmed:   next.Confirmed,
		ConfirmedBy: next.ConfirmedBy,
		ConfirmedAt: next.ConfirmedAt,
	}
	if unit, err := s.registeredUnit(ctx, unitID); err == nil {
		meta.UnitName = unit.Name
		meta.ProjectID = unit.Proj
		if unit.Proj != "" {
			if pv, perr := s.loadProjects(ctx); perr == nil {
				for _, p := range pv.Projects {
					if p.ID == unit.Proj {
						meta.ProjectName = p.Name
						break
					}
				}
			}
		}
	}
	return domain.RenderADMarkdown(next, meta)
}
