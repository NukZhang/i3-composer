package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// 交付单元级 PRD / AT 工具名（方案 B：6 个统一泛型工具 + 既有 6 个项目/BRD 工具 = 共 12 个工具；
// 未来扩展 AD 仅需扩 artifact 枚举，零新增工具）。
const (
	ToolListUnits             = "list_units"
	ToolListArtifactVersions  = "list_artifact_versions"
	ToolGetArtifactVersion    = "get_artifact_version"
	ToolSubmitArtifactDraft   = "submit_artifact_draft"
	ToolGetArtifactTemplate   = "get_artifact_template"
	ToolCheckArtifactTemplate = "check_artifact_template"
)

// 单元路由来源常量。
const (
	UnitRouteExplicit = "explicit"
	UnitRouteLastUnit = "last_unit"
)

// 单元路由引导错误码（通过 tools/call 的 isError=true 结构化 JSON 返回）。
const (
	ErrCodeUnitSelectionRequired = "UNIT_SELECTION_REQUIRED"
	ErrCodeNoUnitsAvailable      = "NO_UNITS_AVAILABLE"
	ErrCodeAmbiguousUnit         = "AMBIGUOUS_UNIT"
	ErrCodeUnitNotFound          = "UNIT_NOT_FOUND"
	ErrCodeUnitRemoved           = "UNIT_REMOVED"
	ErrCodeLastUnitUnavailable   = "LAST_UNIT_UNAVAILABLE"
)

// maxGuidanceUnits 限制单次错误引导回执中携带的交付单元候选条数。
const maxGuidanceUnits = 50

// UnitSummary 是 list_units 返回的轻量活跃交付单元摘要（不含制品正文）。
type UnitSummary struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	Code             string `json:"code,omitempty"`
	Kind             string `json:"kind"`
	KindLabel        string `json:"kindLabel,omitempty"`
	Responsibility   string `json:"responsibility,omitempty"`
	LatestPRDVersion string `json:"latestPrdVersion,omitempty"`
	PRDStatus        string `json:"prdStatus,omitempty"`
	LatestATVersion  string `json:"latestAtVersion,omitempty"`
	ATStatus         string `json:"atStatus,omitempty"`
	PRDPageURL       string `json:"prdPageUrl,omitempty"`
	ATPageURL        string `json:"atPageUrl,omitempty"`
	ADPageURL        string `json:"adPageUrl,omitempty"`
	ProtoPageURL     string `json:"protoPageUrl,omitempty"`
	IsLastUnit       bool   `json:"isLastUnit,omitempty"`
}

// UnitLookup 用于在活跃单元未命中时精准区分「单元已作废」与「单元不存在」。
type UnitLookup struct {
	Found   bool
	Removed bool
	Unit    UnitSummary
}

// ResolvedUnit 是一次单元级工具调用经单元路由解析后的目标交付单元上下文。
type ResolvedUnit struct {
	ID         string
	Name       string
	Code       string
	Kind       string
	PRDPageURL   string
	ATPageURL    string
	ADPageURL    string
	ProtoPageURL string
	RoutedFrom   string // UnitRouteExplicit | UnitRouteLastUnit
}

func (u ResolvedUnit) artifactPageURL(artifact string) string {
	switch artifact {
	case "prd":
		return u.PRDPageURL
	case "at":
		return u.ATPageURL
	default:
		return ""
	}
}

// ArtifactVersionSummary 是单元制品版本线上的单条元数据摘要（不含正文）。
type ArtifactVersionSummary struct {
	V        string       `json:"version"`
	St       string       `json:"status"`
	Source   string       `json:"source,omitempty"`
	By       string       `json:"by,omitempty"`
	At       string       `json:"at,omitempty"`
	File     string       `json:"file,omitempty"`
	Note     string       `json:"note,omitempty"`
	Words    int          `json:"words"`
	External *ExternalRef `json:"external,omitempty"`
}

// ArtifactDraftInput 是一次 submit_artifact_draft 的入参。
type ArtifactDraftInput struct {
	Project         string
	Unit            string
	Artifact        string
	Text            string
	Note            string
	File            string
	ExternalID      string
	ExternalVersion string
	Source          string
}

// ArtifactTemplateCounts 是提交 PRD/AT 草稿后随回执附带的轻量化结构统计。
type ArtifactTemplateCounts struct {
	H2Sections int `json:"h2Sections"`
	BodyRunes  int `json:"bodyRunes"`
	Checks     int `json:"checks,omitempty"`
}

// ArtifactTemplateSummary 是提交 PRD/AT 草稿回执里附带的只读体检摘要。
type ArtifactTemplateSummary struct {
	Ready              bool                   `json:"ready"`
	Complete           bool                   `json:"complete"`
	Format             string                 `json:"format,omitempty"`
	IssueCount         int                    `json:"issueCount"`
	Summary            string                 `json:"summary"`
	Counts             ArtifactTemplateCounts `json:"counts"`
	MissingRequired    []string               `json:"missingRequired,omitempty"`
	MissingRecommended []string               `json:"missingRecommended,omitempty"`
}

// ArtifactDraftResult 是 submit_artifact_draft 的结构化回执。
// 无论显式指定还是沿用上次目标，均强制显式展示项目名、单元名、制品类型、版本号与页面直达链接。
type ArtifactDraftResult struct {
	Project           string                   `json:"project"`
	ProjectID         string                   `json:"projectId"`
	ProjectName       string                   `json:"projectName"`
	ProjectRoutedFrom string                   `json:"projectRoutedFrom,omitempty"`
	UsedLastProject   bool                     `json:"usedLastProject"`
	Unit              string                   `json:"unit"`
	UnitID            string                   `json:"unitId"`
	UnitName          string                   `json:"unitName"`
	UnitCode          string                   `json:"unitCode,omitempty"`
	UnitKind          string                   `json:"unitKind,omitempty"`
	UnitRoutedFrom    string                   `json:"unitRoutedFrom,omitempty"`
	UsedLastUnit      bool                     `json:"usedLastUnit"`
	Artifact          string                   `json:"artifact"`
	ArtifactLabel     string                   `json:"artifactLabel"`
	V                 string                   `json:"version"`
	Status            string                   `json:"status"`
	Unchanged         bool                     `json:"unchanged"`
	Source            string                   `json:"source"`
	File              string                   `json:"file,omitempty"`
	External          *ExternalRef             `json:"external,omitempty"`
	TemplateCheck     *ArtifactTemplateSummary `json:"templateCheck,omitempty"`
	UpstreamHint      string                   `json:"upstreamHint,omitempty"`
	ArtifactPageURL   string                   `json:"artifactPageUrl,omitempty"`
	DetailADPageURL   string                   `json:"detailAdPageUrl,omitempty"`
	Message           string                   `json:"message"`
}

func normalizeUnitArtifact(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "prd":
		return "prd", true
	case "at":
		return "at", true
	default:
		return "", false
	}
}

func artifactDisplayLabel(artifact string) string {
	switch artifact {
	case "prd":
		return "PRD"
	case "at":
		return "AT"
	default:
		return strings.ToUpper(artifact)
	}
}

// looksLikeUnitID 识别自动生成的 PBC 十六进制 ID（^pbc-[0-9a-f]{8,}$）。
// 命中者只允许按真实 unit.ID 精确匹配，严禁退化为名称模糊匹配以防误推。
func looksLikeUnitID(norm string) bool {
	if !strings.HasPrefix(norm, "pbc-") {
		return false
	}
	rest := norm[len("pbc-"):]
	if len(rest) < 8 {
		return false
	}
	for _, r := range rest {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) {
			return false
		}
	}
	return true
}

// UnitNameMatches 暴露与协议层一致的交付单元名称防误推匹配规则，供 BFF 探测已作废单元复用。
func UnitNameMatches(input, actual string) bool {
	normIn := normalizeProjectLabel(input)
	if normIn == "" || looksLikeUnitID(normIn) {
		return false
	}
	return projectNameMatches(input, actual)
}

// orderProjectUnits 确定性排序：上次推送单元置顶，其余 pbc/hybrid 优先于 agent，组内保持登记顺序。
func orderProjectUnits(raw []UnitSummary, lastUnitID string) []UnitSummary {
	lastUnitID = strings.TrimSpace(lastUnitID)
	out := make([]UnitSummary, 0, len(raw))
	var top *UnitSummary
	var pbcGroup, agentGroup []UnitSummary
	for _, u := range raw {
		u.IsLastUnit = lastUnitID != "" && u.ID == lastUnitID
		if u.IsLastUnit {
			cp := u
			top = &cp
			continue
		}
		if strings.EqualFold(u.Kind, "agent") {
			agentGroup = append(agentGroup, u)
		} else {
			pbcGroup = append(pbcGroup, u)
		}
	}
	if top != nil {
		out = append(out, *top)
	}
	out = append(out, pbcGroup...)
	out = append(out, agentGroup...)
	return out
}

func filterUnitsByQueryAndKind(units []UnitSummary, query, kind string) []UnitSummary {
	kind = strings.ToLower(strings.TrimSpace(kind))
	q := normalizeProjectLabel(query)
	compactQ := compactProjectLabel(q)
	out := make([]UnitSummary, 0, len(units))
	for _, u := range units {
		if kind != "" && strings.ToLower(strings.TrimSpace(u.Kind)) != kind {
			continue
		}
		if q != "" {
			fields := []string{u.Name, u.Code, u.ID, u.Responsibility}
			matched := false
			for _, f := range fields {
				nf := normalizeProjectLabel(f)
				if nf == "" {
					continue
				}
				if strings.Contains(nf, q) || (compactQ != "" && strings.Contains(compactProjectLabel(nf), compactQ)) {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		out = append(out, u)
	}
	return out
}

// matchUnitInList 按 4 档确定性防误推规则在指定项目的活跃单元列表里定位目标单元：
//  1. 精确 unit.ID 匹配（若输入命中 looksLikeUnitID，严禁退化为名称模糊匹配）；
//  2. 忽略大小写的精确 unit.Code 匹配；
//  3. 归一化去标点后的精确 unit.Name 匹配；
//  4. 结构化名称简称匹配（复用 projectNameMatches 防误推口径）。
func matchUnitInList(input string, units []UnitSummary) []UnitSummary {
	input = strings.TrimSpace(input)
	if input == "" {
		return nil
	}
	for _, u := range units {
		if u.ID == input {
			return []UnitSummary{u}
		}
	}
	normIn := normalizeProjectLabel(input)
	if normIn == "" || looksLikeUnitID(normIn) {
		return nil
	}
	var byCode []UnitSummary
	for _, u := range units {
		if u.Code != "" && strings.EqualFold(strings.TrimSpace(u.Code), input) {
			byCode = append(byCode, u)
		}
	}
	if len(byCode) > 0 {
		return byCode
	}
	compactIn := compactProjectLabel(normIn)
	if compactIn != "" {
		var exact []UnitSummary
		for _, u := range units {
			if compactProjectLabel(normalizeProjectLabel(u.Name)) == compactIn {
				exact = append(exact, u)
			}
		}
		if len(exact) > 0 {
			return exact
		}
	}
	var fuzzy []UnitSummary
	for _, u := range units {
		if projectNameMatches(input, u.Name) {
			fuzzy = append(fuzzy, u)
		}
	}
	return fuzzy
}

func intersectUnits(a, b []UnitSummary) []UnitSummary {
	set := make(map[string]struct{}, len(b))
	for _, u := range b {
		set[u.ID] = struct{}{}
	}
	var out []UnitSummary
	for _, u := range a {
		if _, ok := set[u.ID]; ok {
			out = append(out, u)
		}
	}
	return out
}

func unitGuidanceError(code, message string, project ResolvedProject, units []UnitSummary, soleUnit bool) *callResult {
	type guidanceUnit struct {
		ID               string `json:"id"`
		Name             string `json:"name"`
		Code             string `json:"code,omitempty"`
		Kind             string `json:"kind"`
		KindLabel        string `json:"kindLabel,omitempty"`
		LatestPRDVersion string `json:"latestPrdVersion,omitempty"`
		LatestATVersion  string `json:"latestAtVersion,omitempty"`
		IsLastUnit       bool   `json:"isLastUnit,omitempty"`
	}
	total := len(units)
	truncated := false
	shown := units
	if len(shown) > maxGuidanceUnits {
		shown = shown[:maxGuidanceUnits]
		truncated = true
	}
	items := make([]guidanceUnit, 0, len(shown))
	for _, u := range shown {
		items = append(items, guidanceUnit{
			ID:               u.ID,
			Name:             u.Name,
			Code:             u.Code,
			Kind:             u.Kind,
			KindLabel:        u.KindLabel,
			LatestPRDVersion: u.LatestPRDVersion,
			LatestATVersion:  u.LatestATVersion,
			IsLastUnit:       u.IsLastUnit,
		})
	}
	payload := struct {
		Code        string         `json:"code"`
		Message     string         `json:"message"`
		ProjectID   string         `json:"projectId"`
		ProjectName string         `json:"projectName"`
		Total       int            `json:"total"`
		SoleUnit    bool           `json:"soleUnit,omitempty"`
		Truncated   bool           `json:"truncated,omitempty"`
		Units       []guidanceUnit `json:"units"`
	}{
		Code:        code,
		Message:     message,
		ProjectID:   project.ID,
		ProjectName: project.Name,
		Total:       total,
		SoleUnit:    soleUnit,
		Truncated:   truncated,
		Units:       items,
	}
	body, err := marshalMCPJSON(payload)
	if err != nil {
		res := textResult(message, true)
		return &res
	}
	res := textResult(body, true)
	return &res
}

// resolveUnit 在已锁定的目标项目下解析交付单元（覆盖显式、记忆沿用、首次引导含单单元 soleUnit、
// 歧义、不存在、已作废、0 单元及记忆单元失效全部边界场景）。
func (s *Server) resolveUnit(ctx context.Context, project ResolvedProject, argUnit, argUnitName string, scope Scope) (ResolvedUnit, *callResult, *failure) {
	argUnit = strings.TrimSpace(argUnit)
	argUnitName = strings.TrimSpace(argUnitName)

	rawUnits, err := s.Service.ListUnits(ctx, project.ID)
	if err != nil {
		res := toolError(err)
		return ResolvedUnit{}, &res, nil
	}
	lastUnitID := ""
	if scope.LastUnitsByProject != nil {
		lastUnitID = strings.TrimSpace(scope.LastUnitsByProject[project.ID])
	}
	units := orderProjectUnits(rawUnits, lastUnitID)
	projLabel := strings.TrimSpace(project.Name)
	if projLabel == "" {
		projLabel = project.ID
	}

	// 分支 1：未显式指定单元 → 按项目查 LastUnitsByProject 或引导选择。
	if argUnit == "" && argUnitName == "" {
		if len(units) == 0 {
			return ResolvedUnit{}, unitGuidanceError(
				ErrCodeNoUnitsAvailable,
				fmt.Sprintf("项目「%s」当前还没有任何交付单元。MCP 不支持自动新建交付单元，请先在 Ginloop 项目页创建或拆解交付单元后再推送。", projLabel),
				project, nil, false,
			), nil
		}
		if lastUnitID == "" {
			sole := len(units) == 1
			msg := fmt.Sprintf("首次向项目「%s」推送单元制品请先指定目标交付单元（推送成功后将按项目自动记住该单元，后续未指定单元时默认沿用）。MCP 不支持自动新建单元，请从以下已有交付单元中选择：", projLabel)
			if sole {
				msg = fmt.Sprintf("首次向项目「%s」推送单元制品请先确认目标交付单元（当前项目仅有 1 个交付单元「%s」，确认一次后后续将自动沿用）。MCP 不支持自动新建单元：", projLabel, units[0].Name)
			}
			return ResolvedUnit{}, unitGuidanceError(
				ErrCodeUnitSelectionRequired,
				msg, project, units, sole,
			), nil
		}
		for _, u := range units {
			if u.ID == lastUnitID {
				return ResolvedUnit{
					ID:         u.ID,
					Name:       u.Name,
					Code:       u.Code,
					Kind:       u.Kind,
					PRDPageURL:   u.PRDPageURL,
					ATPageURL:    u.ATPageURL,
					ADPageURL:    u.ADPageURL,
					ProtoPageURL: u.ProtoPageURL,
					RoutedFrom:   UnitRouteLastUnit,
				}, nil, nil
			}
		}
		// 记忆单元已作废或不再属于该项目：绝不盲推到其他单元（即便项目只剩 1 个单元也需重选）。
		lastLabel := ""
		if scope.LastUnitNamesByProject != nil {
			lastLabel = strings.TrimSpace(scope.LastUnitNamesByProject[project.ID])
		}
		if lookup, lerr := s.Service.LookupUnit(ctx, project.ID, lastUnitID); lerr == nil && lookup.Found && strings.TrimSpace(lookup.Unit.Name) != "" {
			lastLabel = strings.TrimSpace(lookup.Unit.Name)
		}
		if lastLabel == "" {
			lastLabel = lastUnitID
		}
		msg := fmt.Sprintf("项目「%s」上次推送的交付单元「%s」已移除或不可用，无法继续沿用。MCP 不支持自动新建单元，请从以下已有交付单元中重新选择：", projLabel, lastLabel)
		return ResolvedUnit{}, unitGuidanceError(ErrCodeLastUnitUnavailable, msg, project, units, len(units) == 1), nil
	}

	// 分支 2：显式指定了 unit 和/或 unitName。
	var matched []UnitSummary
	queryLabel := argUnit
	if argUnit != "" && argUnitName != "" {
		m1 := matchUnitInList(argUnit, units)
		m2 := matchUnitInList(argUnitName, units)
		if len(m1) > 0 && len(m2) > 0 {
			inter := intersectUnits(m1, m2)
			if len(inter) == 0 {
				return ResolvedUnit{}, nil, rpcFail(CodeInvalidParams,
					"unit（%s）与 unitName（%s）指向不同交付单元，请只传一个或保持一致", argUnit, argUnitName)
			}
			matched = inter
		} else if len(m1) > 0 || len(m2) > 0 {
			return ResolvedUnit{}, nil, rpcFail(CodeInvalidParams,
				"unit（%s）与 unitName（%s）不一致，请只传一个或保持一致", argUnit, argUnitName)
		} else {
			if argUnit != argUnitName && normalizeProjectLabel(argUnit) != normalizeProjectLabel(argUnitName) {
				return ResolvedUnit{}, nil, rpcFail(CodeInvalidParams,
					"unit（%s）与 unitName（%s）不一致，请只传一个或保持一致", argUnit, argUnitName)
			}
			matched = nil
		}
	} else {
		if queryLabel == "" {
			queryLabel = argUnitName
		}
		matched = matchUnitInList(queryLabel, units)
	}

	if len(matched) == 1 {
		target := matched[0]
		return ResolvedUnit{
			ID:         target.ID,
			Name:       target.Name,
			Code:       target.Code,
			Kind:       target.Kind,
			PRDPageURL:   target.PRDPageURL,
			ATPageURL:    target.ATPageURL,
			ADPageURL:    target.ADPageURL,
			ProtoPageURL: target.ProtoPageURL,
			RoutedFrom:   UnitRouteExplicit,
		}, nil, nil
	}
	if len(matched) > 1 {
		return ResolvedUnit{}, unitGuidanceError(
			ErrCodeAmbiguousUnit,
			fmt.Sprintf("「%s」在项目「%s」下同时匹配到 %d 个交付单元，为防误推已停止操作，请向用户确认具体目标单元后再重试：", queryLabel, projLabel, len(matched)),
			project, matched, false,
		), nil
	}

	// 0 命中活跃单元：区分「已作废单元」「项目无任何单元」「单元不存在」。
	if lookup, lerr := s.Service.LookupUnit(ctx, project.ID, queryLabel); lerr == nil && lookup.Found && lookup.Removed {
		name := strings.TrimSpace(lookup.Unit.Name)
		if name == "" {
			name = lookup.Unit.ID
		}
		return ResolvedUnit{}, unitGuidanceError(
			ErrCodeUnitRemoved,
			fmt.Sprintf("项目「%s」下的交付单元「%s」（%s）已作废移除，无法经 MCP 操作；请从以下活跃交付单元中选择：", projLabel, name, lookup.Unit.ID),
			project, units, len(units) == 1,
		), nil
	}
	if len(units) == 0 {
		return ResolvedUnit{}, unitGuidanceError(
			ErrCodeNoUnitsAvailable,
			fmt.Sprintf("项目「%s」当前还没有任何交付单元（未找到「%s」）。MCP 不支持自动新建交付单元，请先在 Ginloop 项目页创建交付单元后再推送。", projLabel, queryLabel),
			project, nil, false,
		), nil
	}
	return ResolvedUnit{}, unitGuidanceError(
		ErrCodeUnitNotFound,
		fmt.Sprintf("项目「%s」下未找到匹配「%s」的交付单元。MCP 不支持自动新建交付单元，请先在 Ginloop 项目页创建该单元，或从以下已有交付单元中选择：", projLabel, queryLabel),
		project, units, len(units) == 1,
	), nil
}

func formatArtifactDraftMessage(r ArtifactDraftResult) string {
	projName := strings.TrimSpace(r.ProjectName)
	if projName == "" {
		projName = r.Project
	}
	unitName := strings.TrimSpace(r.UnitName)
	if unitName == "" {
		unitName = r.Unit
	}
	artLabel := r.ArtifactLabel
	if artLabel == "" {
		artLabel = artifactDisplayLabel(r.Artifact)
	}
	var routeHint string
	switch {
	case r.UsedLastProject && r.UsedLastUnit:
		routeHint = "（自动沿用上次项目与单元）"
	case r.UsedLastProject:
		routeHint = "（自动沿用上次项目）"
	case r.UsedLastUnit:
		routeHint = "（自动沿用本项目上次单元）"
	}
	if r.Unchanged {
		extID, extVer := "", ""
		if r.External != nil {
			extID, extVer = r.External.ID, r.External.Version
		}
		adHint := ""
		if strings.TrimSpace(r.DetailADPageURL) != "" {
			adHint = "；下一步可前往生成/查看 PBC 详细 AD"
		}
		return fmt.Sprintf("已是最新：项目「%s」· 交付单元「%s」%s的外部文档 %s 版本 %s 已落为 %s %s，本次未新增%s",
			projName, unitName, routeHint, extID, extVer, artLabel, r.V, adHint)
	}
	adHint := ""
	if strings.TrimSpace(r.DetailADPageURL) != "" {
		adHint = "下一步可前往生成/查看 PBC 详细 AD。"
	}
	tail := ""
	if r.UsedLastProject || r.UsedLastUnit {
		tail = "如需推送到其他项目或单元，下次请直接指定名称。"
	}
	return fmt.Sprintf("已推送到项目「%s」· 交付单元「%s」%s：新增 %s 草稿 %s（未确认；请在 Ginloop 方案页复核）。%s%s",
		projName, unitName, routeHint, artLabel, r.V, adHint, tail)
}

func storeArtifactListPayload(project ResolvedProject, unit ResolvedUnit, artifact, acceptedVersion string, versions []ArtifactVersionSummary) (string, error) {
	if versions == nil {
		versions = []ArtifactVersionSummary{}
	}
	payload := struct {
		Project               string                   `json:"project"`
		ProjectID             string                   `json:"projectId"`
		ProjectName           string                   `json:"projectName,omitempty"`
		ProjectRoutedFrom     string                   `json:"projectRoutedFrom,omitempty"`
		UsedLastProject       bool                     `json:"usedLastProject,omitempty"`
		Unit                  string                   `json:"unit"`
		UnitID                string                   `json:"unitId"`
		UnitName              string                   `json:"unitName,omitempty"`
		UnitCode              string                   `json:"unitCode,omitempty"`
		UnitKind              string                   `json:"unitKind,omitempty"`
		UnitRoutedFrom        string                   `json:"unitRoutedFrom,omitempty"`
		UsedLastUnit          bool                     `json:"usedLastUnit,omitempty"`
		Artifact              string                   `json:"artifact"`
		ArtifactLabel         string                   `json:"artifactLabel"`
		Versions              []ArtifactVersionSummary `json:"versions"`
		Current               string                   `json:"current,omitempty"`
		LatestVersion         string                   `json:"latestVersion,omitempty"`
		AcceptedVersion       string                   `json:"acceptedVersion,omitempty"`
		LatestExternalID      string                   `json:"latestExternalId,omitempty"`
		LatestExternalVersion string                   `json:"latestExternalVersion,omitempty"`
		ArtifactPageURL       string                   `json:"artifactPageUrl,omitempty"`
	}{
		Project:           project.ID,
		ProjectID:         project.ID,
		ProjectName:       project.Name,
		ProjectRoutedFrom: project.RoutedFrom,
		UsedLastProject:   project.RoutedFrom == RouteLastProject,
		Unit:              unit.ID,
		UnitID:            unit.ID,
		UnitName:          unit.Name,
		UnitCode:          unit.Code,
		UnitKind:          unit.Kind,
		UnitRoutedFrom:    unit.RoutedFrom,
		UsedLastUnit:      unit.RoutedFrom == UnitRouteLastUnit,
		Artifact:          artifact,
		ArtifactLabel:     artifactDisplayLabel(artifact),
		Versions:          versions,
		AcceptedVersion:   acceptedVersion,
		ArtifactPageURL:   unit.artifactPageURL(artifact),
	}
	if len(versions) > 0 {
		latest := versions[len(versions)-1]
		payload.Current = latest.V
		payload.LatestVersion = latest.V
	}
	for i := len(versions) - 1; i >= 0; i-- {
		if ext := versions[i].External; ext != nil && ext.ID != "" && (ext.Source == "" || ext.Source == "mcp") {
			payload.LatestExternalID = ext.ID
			payload.LatestExternalVersion = ext.Version
			break
		}
	}
	return marshalMCPJSON(payload)
}

func (s *Server) callUnitArtifactTool(ctx context.Context, name string, rawArgs json.RawMessage, scope Scope) (any, *failure, bool) {
	switch name {
	case ToolListUnits:
		var args struct {
			Project     string `json:"project"`
			ProjectName string `json:"projectName"`
			Query       string `json:"query"`
			Kind        string `json:"kind"`
		}
		if fail := decodeArgs(rawArgs, &args); fail != nil {
			return nil, fail, true
		}
		kind := strings.ToLower(strings.TrimSpace(args.Kind))
		if kind != "" && kind != "pbc" && kind != "agent" && kind != "hybrid" {
			return nil, rpcFail(CodeInvalidParams, "list_units 的 kind 只能是 pbc / agent / hybrid"), true
		}
		resolvedProj, guidance, fail := s.resolveProject(ctx, args.Project, args.ProjectName, scope)
		if fail != nil {
			return nil, fail, true
		}
		if guidance != nil {
			return *guidance, nil, true
		}
		rawUnits, err := s.Service.ListUnits(ctx, resolvedProj.ID)
		if err != nil {
			return toolError(err), nil, true
		}
		lastUnitID := ""
		if scope.LastUnitsByProject != nil {
			lastUnitID = strings.TrimSpace(scope.LastUnitsByProject[resolvedProj.ID])
		}
		ordered := orderProjectUnits(rawUnits, lastUnitID)
		filtered := filterUnitsByQueryAndKind(ordered, args.Query, kind)

		lastValid := false
		lastName := ""
		if scope.LastUnitNamesByProject != nil {
			lastName = strings.TrimSpace(scope.LastUnitNamesByProject[resolvedProj.ID])
		}
		if lastUnitID != "" {
			for _, u := range ordered {
				if u.ID == lastUnitID {
					lastValid = true
					if strings.TrimSpace(u.Name) != "" {
						lastName = strings.TrimSpace(u.Name)
					}
					break
				}
			}
		}
		payload := struct {
			Project         string        `json:"project"`
			ProjectID       string        `json:"projectId"`
			ProjectName     string        `json:"projectName"`
			RoutedFrom      string        `json:"routedFrom,omitempty"`
			UsedLastProject bool          `json:"usedLastProject,omitempty"`
			LastUnit        string        `json:"lastUnit,omitempty"`
			LastUnitName    string        `json:"lastUnitName,omitempty"`
			LastUnitValid   *bool         `json:"lastUnitValid,omitempty"`
			Total           int           `json:"total"`
			Matched         int           `json:"matched"`
			Units           []UnitSummary `json:"units"`
			Note            string        `json:"note"`
		}{
			Project:         resolvedProj.ID,
			ProjectID:       resolvedProj.ID,
			ProjectName:     resolvedProj.Name,
			RoutedFrom:      resolvedProj.RoutedFrom,
			UsedLastProject: resolvedProj.RoutedFrom == RouteLastProject,
			Total:           len(ordered),
			Matched:         len(filtered),
			Units:           filtered,
			Note:            "仅列出该项目下已有活跃交付单元；MCP 不支持自动新建单元，如需新建请先在 Ginloop 项目页创建。",
		}
		if lastUnitID != "" {
			payload.LastUnit = lastUnitID
			payload.LastUnitName = lastName
			v := lastValid
			payload.LastUnitValid = &v
		}
		body, err := marshalMCPJSON(payload)
		if err != nil {
			return nil, rpcFail(CodeInternalError, "序列化交付单元列表失败：%v", err), true
		}
		return textResult(body, false), nil, true

	case ToolListArtifactVersions:
		var args struct {
			Project     string `json:"project"`
			ProjectName string `json:"projectName"`
			Unit        string `json:"unit"`
			UnitName    string `json:"unitName"`
			Artifact    string `json:"artifact"`
		}
		if fail := decodeArgs(rawArgs, &args); fail != nil {
			return nil, fail, true
		}
		artifact, ok := normalizeUnitArtifact(args.Artifact)
		if !ok {
			return nil, rpcFail(CodeInvalidParams, "list_artifact_versions 的 artifact 必填，且只能是 prd 或 at"), true
		}
		resolvedProj, guidance, fail := s.resolveProject(ctx, args.Project, args.ProjectName, scope)
		if fail != nil {
			return nil, fail, true
		}
		if guidance != nil {
			return *guidance, nil, true
		}
		resolvedUnit, uGuidance, uFail := s.resolveUnit(ctx, resolvedProj, args.Unit, args.UnitName, scope)
		if uFail != nil {
			return nil, uFail, true
		}
		if uGuidance != nil {
			return *uGuidance, nil, true
		}
		versions, acceptedVer, err := s.Service.ListArtifactVersions(ctx, resolvedProj.ID, resolvedUnit.ID, artifact)
		if err != nil {
			return toolError(err), nil, true
		}
		view, err := storeArtifactListPayload(resolvedProj, resolvedUnit, artifact, acceptedVer, versions)
		if err != nil {
			return nil, rpcFail(CodeInternalError, "序列化制品版本摘要失败：%v", err), true
		}
		return textResult(view, false), nil, true

	case ToolGetArtifactVersion:
		var args struct {
			Project     string `json:"project"`
			ProjectName string `json:"projectName"`
			Unit        string `json:"unit"`
			UnitName    string `json:"unitName"`
			Artifact    string `json:"artifact"`
			Version     string `json:"version"`
		}
		if fail := decodeArgs(rawArgs, &args); fail != nil {
			return nil, fail, true
		}
		if scope.IsProjectScoped() {
			if _, _, fail := s.resolveProject(ctx, args.Project, args.ProjectName, scope); fail != nil {
				return nil, fail, true
			}
		}
		artifact, ok := normalizeUnitArtifact(args.Artifact)
		if !ok {
			return nil, rpcFail(CodeInvalidParams, "get_artifact_version 的 artifact 必填，且只能是 prd 或 at"), true
		}
		version := strings.TrimSpace(args.Version)
		if version == "" {
			return nil, rpcFail(CodeInvalidParams, "get_artifact_version 缺少 version（如 1.0.1）"), true
		}
		resolvedProj, guidance, fail := s.resolveProject(ctx, args.Project, args.ProjectName, scope)
		if fail != nil {
			return nil, fail, true
		}
		if guidance != nil {
			return *guidance, nil, true
		}
		resolvedUnit, uGuidance, uFail := s.resolveUnit(ctx, resolvedProj, args.Unit, args.UnitName, scope)
		if uFail != nil {
			return nil, uFail, true
		}
		if uGuidance != nil {
			return *uGuidance, nil, true
		}
		doc, err := s.Service.GetArtifactVersion(ctx, resolvedProj.ID, resolvedUnit.ID, artifact, version)
		if err != nil {
			return toolError(err), nil, true
		}
		return textResult(doc.Text, false), nil, true

	case ToolSubmitArtifactDraft:
		var args struct {
			Project         string  `json:"project"`
			ProjectName     string  `json:"projectName"`
			Unit            string  `json:"unit"`
			UnitName        string  `json:"unitName"`
			Artifact        string  `json:"artifact"`
			Text            *string `json:"text"`
			Note            string  `json:"note"`
			File            string  `json:"file"`
			ExternalID      string  `json:"externalId"`
			ExternalVersion string  `json:"externalVersion"`
			Source          string  `json:"source"`
		}
		if fail := decodeArgs(rawArgs, &args); fail != nil {
			return nil, fail, true
		}
		var resolvedProj ResolvedProject
		if scope.IsProjectScoped() {
			var guidance *callResult
			var fail *failure
			resolvedProj, guidance, fail = s.resolveProject(ctx, args.Project, args.ProjectName, scope)
			if fail != nil {
				return nil, fail, true
			}
			if guidance != nil {
				return *guidance, nil, true
			}
		}
		artifact, ok := normalizeUnitArtifact(args.Artifact)
		if !ok {
			return nil, rpcFail(CodeInvalidParams, "submit_artifact_draft 的 artifact 必填，且只能是 prd 或 at"), true
		}
		if args.Text == nil {
			return nil, rpcFail(CodeInvalidParams, "submit_artifact_draft 缺少 text（制品正文 Markdown）"), true
		}
		externalID := strings.TrimSpace(args.ExternalID)
		externalVersion := strings.TrimSpace(args.ExternalVersion)
		if (externalID == "") != (externalVersion == "") {
			return nil, rpcFail(CodeInvalidParams, "externalId 与 externalVersion 需要同时提供，否则无法判幂等"), true
		}
		if scope.IsAllProjects() {
			var guidance *callResult
			var fail *failure
			resolvedProj, guidance, fail = s.resolveProject(ctx, args.Project, args.ProjectName, scope)
			if fail != nil {
				return nil, fail, true
			}
			if guidance != nil {
				return *guidance, nil, true
			}
		}
		resolvedUnit, uGuidance, uFail := s.resolveUnit(ctx, resolvedProj, args.Unit, args.UnitName, scope)
		if uFail != nil {
			return nil, uFail, true
		}
		if uGuidance != nil {
			return *uGuidance, nil, true
		}
		result, err := s.Service.SubmitArtifactDraft(ctx, resolvedProj.ID, resolvedUnit.ID, artifact, ArtifactDraftInput{
			Project:         resolvedProj.ID,
			Unit:            resolvedUnit.ID,
			Artifact:        artifact,
			Text:            *args.Text,
			Note:            args.Note,
			File:            strings.TrimSpace(args.File),
			ExternalID:      externalID,
			ExternalVersion: externalVersion,
			Source:          strings.TrimSpace(args.Source),
		})
		if err != nil {
			return toolError(err), nil, true
		}
		result.Project = resolvedProj.ID
		result.ProjectID = resolvedProj.ID
		if strings.TrimSpace(result.ProjectName) == "" {
			result.ProjectName = strings.TrimSpace(resolvedProj.Name)
		}
		if result.ProjectName == "" {
			result.ProjectName = resolvedProj.ID
		}
		result.ProjectRoutedFrom = resolvedProj.RoutedFrom
		result.UsedLastProject = resolvedProj.RoutedFrom == RouteLastProject
		result.Unit = resolvedUnit.ID
		result.UnitID = resolvedUnit.ID
		if strings.TrimSpace(result.UnitName) == "" {
			result.UnitName = strings.TrimSpace(resolvedUnit.Name)
		}
		if result.UnitName == "" {
			result.UnitName = resolvedUnit.ID
		}
		if result.UnitCode == "" {
			result.UnitCode = resolvedUnit.Code
		}
		if result.UnitKind == "" {
			result.UnitKind = resolvedUnit.Kind
		}
		result.UnitRoutedFrom = resolvedUnit.RoutedFrom
		result.UsedLastUnit = resolvedUnit.RoutedFrom == UnitRouteLastUnit
		result.Artifact = artifact
		result.ArtifactLabel = artifactDisplayLabel(artifact)
		if result.Status == "" {
			result.Status = "draft"
		}
		if result.ArtifactPageURL == "" {
			result.ArtifactPageURL = resolvedUnit.artifactPageURL(artifact)
		}
		if result.DetailADPageURL == "" {
			result.DetailADPageURL = resolvedUnit.ADPageURL
		}
		result.Message = formatArtifactDraftMessage(result)

		// 写入草稿成功后更新路由偏好（尽力而为，不反悔已落账草稿）。
		_ = s.Service.RecordLastUnit(ctx, resolvedProj.ID, result.ProjectName, resolvedUnit.ID, result.UnitName, artifact, scope.IsAllProjects())

		body, err := marshalMCPJSON(result)
		if err != nil {
			return nil, rpcFail(CodeInternalError, "序列化制品草稿回执失败：%v", err), true
		}
		return textResult(body, false), nil, true

	case ToolGetArtifactTemplate:
		var args struct {
			Artifact string `json:"artifact"`
			UnitName string `json:"unitName"`
		}
		if fail := decodeArgs(rawArgs, &args); fail != nil {
			return nil, fail, true
		}
		artifact, ok := normalizeUnitArtifact(args.Artifact)
		if !ok {
			return nil, rpcFail(CodeInvalidParams, "get_artifact_template 的 artifact 必填，且只能是 prd 或 at"), true
		}
		doc, err := s.Service.GetArtifactTemplate(ctx, artifact, strings.TrimSpace(args.UnitName))
		if err != nil {
			return toolError(err), nil, true
		}
		doc.Artifact = artifact
		body, err := marshalMCPJSON(doc)
		if err != nil {
			return nil, rpcFail(CodeInternalError, "序列化制品标准模板失败：%v", err), true
		}
		return textResult(body, false), nil, true

	case ToolCheckArtifactTemplate:
		var args struct {
			Artifact string  `json:"artifact"`
			Text     *string `json:"text"`
			File     string  `json:"file"`
		}
		if fail := decodeArgs(rawArgs, &args); fail != nil {
			return nil, fail, true
		}
		artifact, ok := normalizeUnitArtifact(args.Artifact)
		if !ok {
			return nil, rpcFail(CodeInvalidParams, "check_artifact_template 的 artifact 必填，且只能是 prd 或 at"), true
		}
		if args.Text == nil {
			return nil, rpcFail(CodeInvalidParams, "check_artifact_template 缺少 text（待校验的制品正文 Markdown）"), true
		}
		report, err := s.Service.CheckArtifactTemplate(ctx, artifact, *args.Text, strings.TrimSpace(args.File))
		if err != nil {
			return toolError(err), nil, true
		}
		body, err := marshalMCPJSON(report)
		if err != nil {
			return nil, rpcFail(CodeInternalError, "序列化制品模板检查报告失败：%v", err), true
		}
		return textResult(body, false), nil, true

	default:
		return nil, nil, false
	}
}

func unitArtifactToolDefinitions(project, projectName map[string]any, object func(map[string]any, ...string) map[string]any) []map[string]any {
	unit := map[string]any{
		"type": "string",
		"description": "可选：目标交付单元（PBC）名称、编码或 id。" +
			"留空时自动沿用本项目上次推送的交付单元（该项目首次无记录将返回本项目已有单元列表供选择）；不支持自动新建单元。",
	}
	unitName := map[string]any{
		"type":        "string",
		"description": "可选：目标交付单元在 Ginloop 页面可见的名称，语义同 unit；同时传入 unit 与 unitName 时须指向同一单元。",
	}
	artifact := map[string]any{
		"type":        "string",
		"enum":        []string{"prd", "at"},
		"description": "必填：单元制品类型，prd（产品需求文档）或 at（验收标准）。",
	}
	return []map[string]any{
		{
			"name": ToolListUnits,
			"description": "列出目标项目下已有的活跃交付单元（含单元名称、编码、类型、最新 PRD/AT 版本及是否为本项目上次推送单元）。" +
				"不支持自动新建交付单元，如需新建请先在 Ginloop 项目页创建；只读，不改变上次项目/单元记忆。",
			"inputSchema": object(map[string]any{
				"project":     project,
				"projectName": projectName,
				"query": map[string]any{
					"type":        "string",
					"description": "可选：按单元名称、编码、id 或职责关键字筛选（忽略大小写与全半角标点）。",
				},
				"kind": map[string]any{
					"type":        "string",
					"enum":        []string{"pbc", "agent", "hybrid"},
					"description": "可选：按单元类型筛选；留空返回全部活跃单元（pbc 优先排序）。",
				},
			}),
		},
		{
			"name": ToolListArtifactVersions,
			"description": "列出目标项目下目标交付单元的 PRD 或 AT 版本线摘要与元信息（含 latestVersion、acceptedVersion、latestExternalId/Version 与 artifactPageUrl）。" +
				"只返回摘要不返回正文，且不会改变上次项目/单元记录。",
			"inputSchema": object(map[string]any{
				"project":     project,
				"projectName": projectName,
				"unit":        unit,
				"unitName":    unitName,
				"artifact":    artifact,
			}, "artifact"),
		},
		{
			"name": ToolGetArtifactVersion,
			"description": "读取目标项目下目标交付单元某一版 PRD 或 AT 的正文 Markdown。版本不存在或正文超过 1 MiB 时明确报错，不截断；只读，不改变上次项目/单元记录。",
			"inputSchema": object(map[string]any{
				"project":     project,
				"projectName": projectName,
				"unit":        unit,
				"unitName":    unitName,
				"artifact":    artifact,
				"version":     map[string]any{"type": "string", "description": "版本号，如 1.0.1"},
			}, "artifact", "version"),
		},
		{
			"name": ToolSubmitArtifactDraft,
			"description": "把一份 PRD 或 AT 正文作为**草稿版本**写进 Ginloop 已有项目的已有交付单元（不自动新建项目/单元，不自动接受/提交）。" +
				"支持两级默认路由（Project → Unit）：首次未指定将返回已有项目或单元列表供选择，推送成功后按项目记住该单元并同步记住项目，后续未指定自动沿用。" +
				"回执必含 projectName、unitName、artifactLabel、version、usedLastProject、usedLastUnit、templateCheck、artifactPageUrl 与 detailAdPageUrl（下一步前往生成/查看 PBC 详细 AD）。同时给出 externalId 与 externalVersion 时幂等。",
			"inputSchema": object(map[string]any{
				"project":     project,
				"projectName": projectName,
				"unit":        unit,
				"unitName":    unitName,
				"artifact":    artifact,
				"text":        map[string]any{"type": "string", "description": "PRD 或 AT 正文 Markdown，合法 UTF-8（无控制字符），非空且不超过 1 MiB"},
				"note":        map[string]any{"type": "string", "description": "保存说明，可选（不超过 120 字）；缺省记为「WorkBuddy 经 MCP 提交草稿」"},
				"file":        map[string]any{"type": "string", "description": "可选：来源文件名（如 device-prd.md），仅用于版本线溯源显示"},
				"externalId": map[string]any{
					"type": "string", "description": "外部文档 id（可选，需与 externalVersion 同时提供）",
				},
				"externalVersion": map[string]any{
					"type": "string", "description": "外部文档版本号（可选，需与 externalId 同时提供）",
				},
				"source": map[string]any{
					"type": "string", "description": "外部来源标签，可选；缺省记为 WorkBuddy。",
				},
			}, "artifact", "text"),
		},
		{
			"name": ToolGetArtifactTemplate,
			"description": "只读获取 Ginloop 标准 PRD 或 AT Markdown 模板、模板版本号与章节规范（不落账）。",
			"inputSchema": object(map[string]any{
				"artifact": artifact,
				"unitName": map[string]any{
					"type":        "string",
					"description": "可选：用于填充模板标题的交付单元名称；留空使用默认示例名。",
				},
			}, "artifact"),
		},
		{
			"name": ToolCheckArtifactTemplate,
			"description": "对 PRD 或 AT 正文执行纯只读确定性规范体检（不落账）。AT 复用 Ginloop 验收台权威解析器并精准定位重复编号、缺失 Given/When/Then、孤立 AT- 行阻断表格与缺列问题，推荐在 submit_artifact_draft 前自检修复。",
			"inputSchema": object(map[string]any{
				"artifact": artifact,
				"text": map[string]any{
					"type":        "string",
					"description": "待校验的 PRD 或 AT 正文 Markdown，合法 UTF-8（无控制字符），非空且不超过 1 MiB。",
				},
				"file": map[string]any{
					"type":        "string",
					"description": "可选：来源文件名，仅用于填充检查报告定位。",
				},
			}, "artifact", "text"),
		},
	}
}
