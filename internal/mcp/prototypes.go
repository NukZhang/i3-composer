package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// 交付单元原型发现与导入工具名（与既有 12 个工具组成共 14 个工具）。
const (
	ToolListPrototypes  = "list_prototypes"
	ToolSubmitPrototype = "submit_prototype"
)

// PrototypeItemSummary 描述目标交付单元下已导入或已交付的单条原型记录摘要（不含原件字节）。
type PrototypeItemSummary struct {
	Seq            int          `json:"seq"`
	FileName       string       `json:"fileName"`
	Title          string       `json:"title,omitempty"`
	MediaType      string       `json:"mediaType"`
	Size           int64        `json:"size"`
	Width          int          `json:"width,omitempty"`
	Height         int          `json:"height,omitempty"`
	Digest         string       `json:"digest"`
	Delivered      bool         `json:"delivered"`
	Version        string       `json:"version,omitempty"`
	Status         string       `json:"status,omitempty"`
	Source         string       `json:"source,omitempty"`
	By             string       `json:"by,omitempty"`
	At             string       `json:"at,omitempty"`
	Summary        string       `json:"summary,omitempty"`
	IdempotencyKey string       `json:"idempotencyKey,omitempty"`
	External       *ExternalRef `json:"external,omitempty"`
}

// PrototypeVersionSummary 描述目标交付单元原型版本线（Versions[proto]）的单条摘要。
type PrototypeVersionSummary struct {
	V         string       `json:"version"`
	St        string       `json:"status"`
	Source    string       `json:"source,omitempty"`
	By        string       `json:"by,omitempty"`
	At        string       `json:"at,omitempty"`
	FileName  string       `json:"fileName,omitempty"`
	Note      string       `json:"note,omitempty"`
	ImportSeq int          `json:"importSeq,omitempty"`
	External  *ExternalRef `json:"external,omitempty"`
}

// PrototypeListResult 是 list_prototypes 的结构化回执。
type PrototypeListResult struct {
	Project               string                    `json:"project"`
	ProjectID             string                    `json:"projectId"`
	ProjectName           string                    `json:"projectName"`
	ProjectRoutedFrom     string                    `json:"projectRoutedFrom,omitempty"`
	UsedLastProject       bool                      `json:"usedLastProject,omitempty"`
	ProjectAutoResolved   bool                      `json:"projectAutoResolved,omitempty"`
	Unit                  string                    `json:"unit"`
	UnitID                string                    `json:"unitId"`
	UnitName              string                    `json:"unitName"`
	UnitCode              string                    `json:"unitCode,omitempty"`
	UnitKind              string                    `json:"unitKind,omitempty"`
	UnitRoutedFrom        string                    `json:"unitRoutedFrom,omitempty"`
	UsedLastUnit          bool                      `json:"usedLastUnit,omitempty"`
	UnitAutoResolved      bool                      `json:"unitAutoResolved,omitempty"`
	Total                 int                       `json:"total"`
	LatestDeliveryVersion string                    `json:"latestDeliveryVersion,omitempty"`
	LatestSeq             int                       `json:"latestSeq,omitempty"`
	Prototypes            []PrototypeItemSummary    `json:"prototypes"`
	Versions              []PrototypeVersionSummary `json:"versions"`
	ProtoPageURL          string                    `json:"protoPageUrl,omitempty"`
	DetailADPageURL       string                    `json:"detailAdPageUrl,omitempty"`
	Note                  string                    `json:"note,omitempty"`
}

// PrototypeSubmitInput 是一次 submit_prototype 的服务层入参。
type PrototypeSubmitInput struct {
	Project         string
	Unit            string
	FileName        string
	Title           string
	ContentText     *string
	ContentBase64   *string
	MimeType        string
	Deliver         bool
	Summary         string
	ExternalID      string
	ExternalVersion string
	IdempotencyKey  string
	Source          string
}

// PrototypeSubmitResult 是 submit_prototype 的结构化回执。
type PrototypeSubmitResult struct {
	Project             string       `json:"project"`
	ProjectID           string       `json:"projectId"`
	ProjectName         string       `json:"projectName"`
	ProjectRoutedFrom   string       `json:"projectRoutedFrom,omitempty"`
	UsedLastProject     bool         `json:"usedLastProject"`
	ProjectAutoResolved bool         `json:"projectAutoResolved"`
	Unit                string       `json:"unit"`
	UnitID              string       `json:"unitId"`
	UnitName            string       `json:"unitName"`
	UnitCode            string       `json:"unitCode,omitempty"`
	UnitKind            string       `json:"unitKind,omitempty"`
	UnitRoutedFrom      string       `json:"unitRoutedFrom,omitempty"`
	UsedLastUnit        bool         `json:"usedLastUnit"`
	UnitAutoResolved    bool         `json:"unitAutoResolved"`
	Seq                 int          `json:"seq"`
	FileName            string       `json:"fileName"`
	Title               string       `json:"title,omitempty"`
	MediaType           string       `json:"mediaType"`
	Size                int64        `json:"size"`
	Width               int          `json:"width,omitempty"`
	Height              int          `json:"height,omitempty"`
	Digest              string       `json:"digest"`
	Version             string       `json:"version,omitempty"`
	Status              string       `json:"status"`
	Delivered           bool         `json:"delivered"`
	Idempotent          bool         `json:"idempotent"`
	Unchanged           bool         `json:"unchanged"`
	Source              string       `json:"source"`
	Summary             string       `json:"summary,omitempty"`
	IdempotencyKey      string       `json:"idempotencyKey,omitempty"`
	External            *ExternalRef `json:"external,omitempty"`
	ProtoPageURL        string       `json:"protoPageUrl,omitempty"`
	DetailADPageURL     string       `json:"detailAdPageUrl,omitempty"`
	NextStep            string       `json:"nextStep"`
	Message             string       `json:"message"`
}

func formatPrototypeSubmitMessage(r PrototypeSubmitResult) string {
	projName := strings.TrimSpace(r.ProjectName)
	if projName == "" {
		projName = r.Project
	}
	unitName := strings.TrimSpace(r.UnitName)
	if unitName == "" {
		unitName = r.Unit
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
	if r.Idempotent {
		if r.Delivered && r.Version != "" {
			return fmt.Sprintf("已是最新：项目「%s」· 交付单元「%s」%s的原型「%s」已落为交付草稿 %s（seq=%d），本次幂等命中未重复写入。",
				projName, unitName, routeHint, r.FileName, r.Version, r.Seq)
		}
		return fmt.Sprintf("已是最新：项目「%s」· 交付单元「%s」%s的原型「%s」已导入（seq=%d），本次幂等命中未重复写入。",
			projName, unitName, routeHint, r.FileName, r.Seq)
	}
	tail := ""
	if r.UsedLastProject || r.UsedLastUnit {
		tail = "如需推送到其他项目或单元，下次请直接指定名称。"
	}
	if r.Delivered && r.Version != "" {
		return fmt.Sprintf("已推送原型到项目「%s」· 交付单元「%s」%s：文件「%s」已生成交付原型草稿 %s（原型页可立即交互预览，PBC 详细 AD 已自动识别该原型语义）。%s",
			projName, unitName, routeHint, r.FileName, r.Version, tail)
	}
	return fmt.Sprintf("已导入原型到项目「%s」· 交付单元「%s」%s：文件「%s」（seq=%d，已纳入原型页与 PBC 详细 AD 参考）。%s",
		projName, unitName, routeHint, r.FileName, r.Seq, tail)
}

func defaultPrototypeNextStep(r PrototypeSubmitResult) string {
	if r.Delivered {
		return "可在原型页直接查看交互效果或继续上传本交付单元的其他原型页面；也可直达 PBC 详细 AD 页面生成或刷新详细架构设计（系统将自动提取本原型界面语义作为参考）。"
	}
	return "可在原型页查看已导入的原型原件或继续上传本交付单元的其他原型；也可前往 PBC 详细 AD 页面生成或刷新详细架构设计。"
}

func (s *Server) callPrototypeTool(ctx context.Context, name string, rawArgs json.RawMessage, scope Scope) (any, *failure, bool) {
	switch name {
	case ToolListPrototypes:
		var args struct {
			Project     string `json:"project"`
			ProjectName string `json:"projectName"`
			Unit        string `json:"unit"`
			UnitName    string `json:"unitName"`
		}
		if fail := decodeArgs(rawArgs, &args); fail != nil {
			return nil, fail, true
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
		result, err := s.Service.ListPrototypes(ctx, resolvedProj.ID, resolvedUnit.ID)
		if err != nil {
			return toolError(err), nil, true
		}
		result.Project = resolvedProj.ID
		result.ProjectID = resolvedProj.ID
		if strings.TrimSpace(result.ProjectName) == "" {
			result.ProjectName = resolvedProj.Name
		}
		if result.ProjectName == "" {
			result.ProjectName = resolvedProj.ID
		}
		result.ProjectRoutedFrom = resolvedProj.RoutedFrom
		result.UsedLastProject = resolvedProj.RoutedFrom == RouteLastProject
		result.ProjectAutoResolved = resolvedProj.RoutedFrom != RouteExplicit
		result.Unit = resolvedUnit.ID
		result.UnitID = resolvedUnit.ID
		if strings.TrimSpace(result.UnitName) == "" {
			result.UnitName = resolvedUnit.Name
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
		result.UnitAutoResolved = resolvedUnit.RoutedFrom != UnitRouteExplicit
		if result.Prototypes == nil {
			result.Prototypes = []PrototypeItemSummary{}
		}
		if result.Versions == nil {
			result.Versions = []PrototypeVersionSummary{}
		}
		result.Total = len(result.Prototypes)
		if result.ProtoPageURL == "" {
			result.ProtoPageURL = resolvedUnit.ProtoPageURL
		}
		if result.DetailADPageURL == "" {
			result.DetailADPageURL = resolvedUnit.ADPageURL
		}
		if result.Note == "" {
			result.Note = "仅列出目标交付单元下已导入与已交付原型摘要（不含原件字节）；只读，不改变上次项目/单元记忆。"
		}
		body, err := marshalMCPJSON(result)
		if err != nil {
			return nil, rpcFail(CodeInternalError, "序列化原型列表失败：%v", err), true
		}
		return textResult(body, false), nil, true

	case ToolSubmitPrototype:
		var args struct {
			Project         string  `json:"project"`
			ProjectName     string  `json:"projectName"`
			Unit            string  `json:"unit"`
			UnitName        string  `json:"unitName"`
			FileName        string  `json:"fileName"`
			Title           string  `json:"title"`
			Label           string  `json:"label"`
			HTML            *string `json:"html"`
			Content         *string `json:"content"`
			ContentBase64   *string `json:"contentBase64"`
			MimeType        string  `json:"mimeType"`
			Deliver         *bool   `json:"deliver"`
			Summary         string  `json:"summary"`
			ExternalID      string  `json:"externalId"`
			ExternalVersion string  `json:"externalVersion"`
			IdempotencyKey  string  `json:"idempotencyKey"`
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
		fileName := strings.TrimSpace(args.FileName)
		if fileName == "" {
			return nil, rpcFail(CodeInvalidParams, "submit_prototype 缺少 fileName（原型文件名，如 dashboard.html）"), true
		}
		var textPtr *string
		if args.HTML != nil && args.Content != nil {
			if *args.HTML != *args.Content {
				return nil, rpcFail(CodeInvalidParams, "submit_prototype 不能同时传入内容不同的 html 与 content，请二选一"), true
			}
			textPtr = args.HTML
		} else if args.HTML != nil {
			textPtr = args.HTML
		} else if args.Content != nil {
			textPtr = args.Content
		}
		if textPtr != nil && args.ContentBase64 != nil {
			return nil, rpcFail(CodeInvalidParams, "submit_prototype 不能同时传入 html/content 与 contentBase64，请二选一"), true
		}
		if textPtr == nil && args.ContentBase64 == nil {
			return nil, rpcFail(CodeInvalidParams, "submit_prototype 缺少原型内容：请提供 html/content（UTF-8 文本）或 contentBase64（Base64 编码）"), true
		}
		deliver := true
		if args.Deliver != nil {
			deliver = *args.Deliver
		}
		title := strings.TrimSpace(args.Title)
		if title == "" {
			title = strings.TrimSpace(args.Label)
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
		result, err := s.Service.SubmitPrototype(ctx, resolvedProj.ID, resolvedUnit.ID, PrototypeSubmitInput{
			Project:         resolvedProj.ID,
			Unit:            resolvedUnit.ID,
			FileName:        fileName,
			Title:           title,
			ContentText:     textPtr,
			ContentBase64:   args.ContentBase64,
			MimeType:        strings.TrimSpace(args.MimeType),
			Deliver:         deliver,
			Summary:         strings.TrimSpace(args.Summary),
			ExternalID:      strings.TrimSpace(args.ExternalID),
			ExternalVersion: strings.TrimSpace(args.ExternalVersion),
			IdempotencyKey:  strings.TrimSpace(args.IdempotencyKey),
			Source:          strings.TrimSpace(args.Source),
		})
		if err != nil {
			return toolError(err), nil, true
		}
		result.Project = resolvedProj.ID
		result.ProjectID = resolvedProj.ID
		if strings.TrimSpace(result.ProjectName) == "" {
			result.ProjectName = resolvedProj.Name
		}
		if result.ProjectName == "" {
			result.ProjectName = resolvedProj.ID
		}
		result.ProjectRoutedFrom = resolvedProj.RoutedFrom
		result.UsedLastProject = resolvedProj.RoutedFrom == RouteLastProject
		result.ProjectAutoResolved = resolvedProj.RoutedFrom != RouteExplicit
		result.Unit = resolvedUnit.ID
		result.UnitID = resolvedUnit.ID
		if strings.TrimSpace(result.UnitName) == "" {
			result.UnitName = resolvedUnit.Name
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
		result.UnitAutoResolved = resolvedUnit.RoutedFrom != UnitRouteExplicit
		result.Unchanged = result.Idempotent
		if result.ProtoPageURL == "" {
			result.ProtoPageURL = resolvedUnit.ProtoPageURL
		}
		if result.DetailADPageURL == "" {
			result.DetailADPageURL = resolvedUnit.ADPageURL
		}
		if strings.TrimSpace(result.NextStep) == "" {
			result.NextStep = defaultPrototypeNextStep(result)
		}
		result.Message = formatPrototypeSubmitMessage(result)

		// 原型导入/交付成功后更新令牌偏好（lastArtifact="proto"；尽力而为，不反悔已落账事实）。
		_ = s.Service.RecordLastUnit(ctx, resolvedProj.ID, result.ProjectName, resolvedUnit.ID, result.UnitName, "proto", scope.IsAllProjects())

		body, err := marshalMCPJSON(result)
		if err != nil {
			return nil, rpcFail(CodeInternalError, "序列化原型提交回执失败：%v", err), true
		}
		return textResult(body, false), nil, true

	default:
		return nil, nil, false
	}
}

func prototypeToolDefinitions(project, projectName map[string]any, object func(map[string]any, ...string) map[string]any) []map[string]any {
	unit := map[string]any{
		"type": "string",
		"description": "可选：目标交付单元（PBC）名称、编码或 id。" +
			"留空时自动沿用本项目上次推送的交付单元（该项目首次无记录将返回本项目已有单元列表供选择）；不支持自动新建单元。",
	}
	unitName := map[string]any{
		"type":        "string",
		"description": "可选：目标交付单元在 Ginloop 页面可见的名称，语义同 unit；同时传入 unit 与 unitName 时须指向同一单元。",
	}
	return []map[string]any{
		{
			"name": ToolListPrototypes,
			"description": "列出目标项目下目标交付单元已导入/已交付的原型文件与交付版本清单（含文件名、媒体类型、大小、交付状态/版本号、更新时间与 protoPageUrl）。" +
				"复用两级默认路由（Project → Unit），用于上传前查重与核验；只读，不改变上次项目/单元记忆。",
			"inputSchema": object(map[string]any{
				"project":     project,
				"projectName": projectName,
				"unit":        unit,
				"unitName":    unitName,
			}),
		},
		{
			"name": ToolSubmitPrototype,
			"description": "向 Ginloop 已有项目的已有交付单元导入或交付一份原型文件（支持 UTF-8 HTML 文本或 Base64 编码的 HTML/PNG/JPEG/PDF；严禁路径穿越，单文件上限 5 MiB）。" +
				"默认 deliver=true：对 PBC 交付单元的 HTML 原型直接生成交付原型草稿（1.0.x）并同步入库原件，确保原型页立即交互渲染且被 PBC 详细 AD 的原型语义提取与漂移检测实时识别；" +
				"传 deliver=false（或图片/PDF 原型）则作为评审原型原件导入暂存。支持 externalId / idempotencyKey 或完全相同文件+内容幂等去重。" +
				"回执必含 projectName、unitName、fileName、version、delivered、idempotent、protoPageUrl、detailAdPageUrl 与 nextStep。",
			"inputSchema": object(map[string]any{
				"project":     project,
				"projectName": projectName,
				"unit":        unit,
				"unitName":    unitName,
				"fileName": map[string]any{
					"type":        "string",
					"description": "必填：原型文件名（如 meter-list.html、overview.png、wireframe.pdf），禁止包含路径分隔符或 ..，支持 .html / .htm / .png / .jpg / .jpeg / .pdf。",
				},
				"title": map[string]any{
					"type":        "string",
					"description": "可选：原型展示标题；缺省取文件名去后缀。",
				},
				"label": map[string]any{
					"type":        "string",
					"description": "可选：原型展示标签，语义同 title。",
				},
				"html": map[string]any{
					"type":        "string",
					"description": "可选（与 content / contentBase64 三选一）：UTF-8 HTML 原型正文文本。",
				},
				"content": map[string]any{
					"type":        "string",
					"description": "可选（与 html / contentBase64 三选一）：UTF-8 原型正文文本。",
				},
				"contentBase64": map[string]any{
					"type":        "string",
					"description": "可选（与 html / content 三选一）：Base64 编码的原型文件字节（适用于 PNG/JPEG/PDF 或大体积 HTML）。",
				},
				"mimeType": map[string]any{
					"type":        "string",
					"description": "可选：媒体类型（text/html、image/png、image/jpeg、application/pdf）；缺省按扩展名与内容自动推断。",
				},
				"deliver": map[string]any{
					"type":        "boolean",
					"description": "可选，默认 true。为 true 时对 PBC 单元的 HTML 原型自动落交付版本（1.0.x 草稿+原件）以支持原型页渲染与详细 AD 原型语义提取；为 false 时仅作为评审原件暂存导入。",
				},
				"summary": map[string]any{
					"type":        "string",
					"description": "可选：本次原型变更说明（不超过 200 字）。",
				},
				"externalId": map[string]any{
					"type":        "string",
					"description": "可选：外部文档/原型标识，用于幂等去重与溯源（可单独使用，或与 externalVersion 配对）。",
				},
				"externalVersion": map[string]any{
					"type":        "string",
					"description": "可选：外部版本号，与 externalId 配对构成幂等键。",
				},
				"idempotencyKey": map[string]any{
					"type":        "string",
					"description": "可选：显式幂等键；重复提交同一幂等键或完全相同文件名+内容时直接返回既有记录不重复写入。",
				},
				"source": map[string]any{
					"type":        "string",
					"description": "可选：来源标签，缺省记为 WorkBuddy。",
				},
			}, "fileName"),
		},
	}
}
