package bff

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/mcp"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 交付单元级 PRD / AT 的 MCP 工具服务实现（Gitee #IL5UHK）。
//
// 复用既有单元登记投影（unitsLog）、单元账本（s.Log）、artifact_upload.go 的正文校验与
// domain 的标准模板/体检纯函数，不复制任何校验口径。

func parseMCPUnitArtifact(raw string) (domain.Artifact, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "prd":
		return domain.PRD, nil
	case "at":
		return domain.AT, nil
	default:
		return "", fmt.Errorf("%w：单元制品类型只支持 prd 或 at", errBadRequest)
	}
}

func (m *mcpBRDService) requireActiveProjectUnit(ctx context.Context, project, unitID string) (store.Unit, error) {
	if err := m.requireProject(ctx, project); err != nil {
		return store.Unit{}, err
	}
	unitID = strings.TrimSpace(unitID)
	if unitID == "" {
		return store.Unit{}, fmt.Errorf("%w：缺少 unit（交付单元 id）", errBadRequest)
	}
	uv, err := m.s.loadUnits(ctx)
	if err != nil {
		return store.Unit{}, err
	}
	for _, u := range uv.Units {
		if u.ID == unitID {
			if u.Proj != project {
				return store.Unit{}, fmt.Errorf("%w：交付单元 %s 属于项目 %s，不属于 %s", errNotFound, unitID, u.Proj, project)
			}
			return u, nil
		}
	}
	if old, removed := uv.Removed[unitID]; removed && old.Proj == project {
		name := strings.TrimSpace(old.Name)
		if name == "" {
			name = old.ID
		}
		return store.Unit{}, fmt.Errorf("%w：交付单元「%s」（%s）已作废移除，无法经 MCP 操作", errBadRequest, name, old.ID)
	}
	return store.Unit{}, fmt.Errorf("%w：项目 %s 下不存在交付单元 %s", errNotFound, project, unitID)
}

// ListUnits 列出目标项目下全部活跃交付单元（含最新 PRD/AT 版本状态与方案页直达链接）。
func (m *mcpBRDService) ListUnits(ctx context.Context, project string) ([]mcp.UnitSummary, error) {
	if err := m.requireProject(ctx, project); err != nil {
		return nil, err
	}
	uv, err := m.s.loadUnits(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]mcp.UnitSummary, 0, len(uv.Units))
	for _, u := range uv.Units {
		if u.Proj != project {
			continue
		}
		summary := mcp.UnitSummary{
			ID:             u.ID,
			Name:           strings.TrimSpace(u.Name),
			Code:           strings.TrimSpace(u.Code),
			Kind:           u.Kind,
			KindLabel:      domain.ParseKind(u.Kind).Label(),
			Responsibility: strings.TrimSpace(u.Responsibility),
			PRDPageURL:     m.s.mcpArtifactPageURL(project, u.ID, "prd"),
			ATPageURL:      m.s.mcpArtifactPageURL(project, u.ID, "at"),
			ADPageURL:      m.s.mcpArtifactPageURL(project, u.ID, "ad"),
			ProtoPageURL:   m.s.mcpProtoPageURL(project, u.ID),
		}
		if v, verr := m.s.loadCurrent(ctx, u.ID); verr == nil && v != nil {
			if prd, ok := domain.LatestVersion(v.Versions, domain.PRD); ok {
				summary.LatestPRDVersion = prd.V
				summary.PRDStatus = prd.St
			}
			if at, ok := domain.LatestVersion(v.Versions, domain.AT); ok {
				summary.LatestATVersion = at.V
				summary.ATStatus = at.St
			}
		}
		out = append(out, summary)
	}
	return out, nil
}

// LookupUnit 在指定项目的活跃与已作废单元中查找，帮助协议层精准区分「已作废」与「不存在」。
func (m *mcpBRDService) LookupUnit(ctx context.Context, project, idCodeOrName string) (mcp.UnitLookup, error) {
	idCodeOrName = strings.TrimSpace(idCodeOrName)
	if idCodeOrName == "" {
		return mcp.UnitLookup{}, nil
	}
	uv, err := m.s.loadUnits(ctx)
	if err != nil {
		return mcp.UnitLookup{}, err
	}
	matchesUnit := func(u store.Unit) bool {
		if u.Proj != project {
			return false
		}
		if u.ID == idCodeOrName {
			return true
		}
		if u.Code != "" && strings.EqualFold(strings.TrimSpace(u.Code), idCodeOrName) {
			return true
		}
		if strings.EqualFold(strings.TrimSpace(u.Name), idCodeOrName) || mcp.UnitNameMatches(idCodeOrName, u.Name) {
			return true
		}
		return false
	}
	for _, u := range uv.Units {
		if matchesUnit(u) {
			return mcp.UnitLookup{
				Found: true, Removed: false,
				Unit: mcp.UnitSummary{
					ID: u.ID, Name: strings.TrimSpace(u.Name), Code: strings.TrimSpace(u.Code),
					Kind: u.Kind, KindLabel: domain.ParseKind(u.Kind).Label(),
				},
			}, nil
		}
	}
	for _, u := range uv.Removed {
		if matchesUnit(u) {
			return mcp.UnitLookup{
				Found: true, Removed: true,
				Unit: mcp.UnitSummary{
					ID: u.ID, Name: strings.TrimSpace(u.Name), Code: strings.TrimSpace(u.Code),
					Kind: u.Kind, KindLabel: domain.ParseKind(u.Kind).Label(),
				},
			}, nil
		}
	}
	return mcp.UnitLookup{}, nil
}

// RecordLastUnit 在 submit_artifact_draft 成功后更新本令牌的最近推送单元（全项目令牌同步更新最近项目）。
func (m *mcpBRDService) RecordLastUnit(ctx context.Context, projectID, projectName, unitID, unitName, artifact string, updateProject bool) error {
	if err := m.s.saveMCPTokenLastUnit(ctx, m.tokenID, projectID, projectName, unitID, unitName, artifact, updateProject); err != nil {
		slog.Warn("mcp.pref.saveUnit", "tokenId", m.tokenID, "project", projectID, "unit", unitID, "err", err)
		return err
	}
	return nil
}

func artifactExternalRefOf(e *domain.ArtifactExternal) *mcp.ExternalRef {
	if e == nil {
		return nil
	}
	return &mcp.ExternalRef{Source: e.Source, ID: e.ID, Version: e.Version, ReadAt: e.ReadAt}
}

// ListArtifactVersions 列出指定项目+单元的 PRD/AT 版本线摘要（不含正文）以及当前已接受版本号。
func (m *mcpBRDService) ListArtifactVersions(ctx context.Context, project, unit, artifact string) ([]mcp.ArtifactVersionSummary, string, error) {
	t, err := parseMCPUnitArtifact(artifact)
	if err != nil {
		return nil, "", err
	}
	if _, err := m.requireActiveProjectUnit(ctx, project, unit); err != nil {
		return nil, "", err
	}
	v, err := m.s.loadCurrent(ctx, unit)
	if err != nil {
		return nil, "", err
	}
	vs := v.Versions[t]
	out := make([]mcp.ArtifactVersionSummary, 0, len(vs))
	for _, ver := range vs {
		out = append(out, mcp.ArtifactVersionSummary{
			V:        ver.V,
			St:       ver.St,
			Source:   ver.Source,
			By:       ver.By,
			At:       ver.At,
			File:     ver.File,
			Note:     ver.Note,
			Words:    len([]rune(ver.MD)),
			External: artifactExternalRefOf(ver.External),
		})
	}
	acceptedVer, _ := acceptedArtifact(v, t, "")
	return out, acceptedVer, nil
}

// GetArtifactVersion 读取指定项目+单元某一版 PRD/AT 的正文 Markdown（超过 1 MiB 明确报错，不截断）。
func (m *mcpBRDService) GetArtifactVersion(ctx context.Context, project, unit, artifact, version string) (mcp.VersionText, error) {
	t, err := parseMCPUnitArtifact(artifact)
	if err != nil {
		return mcp.VersionText{}, err
	}
	if _, err := m.requireActiveProjectUnit(ctx, project, unit); err != nil {
		return mcp.VersionText{}, err
	}
	version = strings.TrimSpace(version)
	if version == "" {
		return mcp.VersionText{}, fmt.Errorf("%w：缺少 version（如 1.0.1）", errBadRequest)
	}
	v, err := m.s.loadCurrent(ctx, unit)
	if err != nil {
		return mcp.VersionText{}, err
	}
	found, ok := domain.Find(v.Versions, t, version)
	if !ok {
		return mcp.VersionText{}, fmt.Errorf("%w：交付单元 %s 没有 %s 版本 %s", errNotFound, unit, artifactAction(t), version)
	}
	if len(found.MD) > artifactUploadLimit {
		return mcp.VersionText{}, fmt.Errorf("%w：%s %s 正文 %d 字节，超过 %d 字节上限，无法经 MCP 返回",
			errTooLarge, artifactAction(t), version, len(found.MD), artifactUploadLimit)
	}
	return mcp.VersionText{
		V:      found.V,
		St:     found.St,
		Source: found.Source,
		Words:  len([]rune(found.MD)),
		Text:   found.MD,
	}, nil
}

func submittedArtifactVersion(vs []domain.Version, externalID, externalVersion string) (domain.Version, bool) {
	for i := len(vs) - 1; i >= 0; i-- {
		ver := vs[i]
		if ver.External == nil {
			continue
		}
		if ver.External.Source == mcpExternalSource && ver.External.ID == externalID && ver.External.Version == externalVersion {
			return ver, true
		}
	}
	return domain.Version{}, false
}

func artifactTemplateSummaryOf(t domain.Artifact, text, file string) *mcp.ArtifactTemplateSummary {
	var rep domain.ArtifactTemplateReport
	switch t {
	case domain.PRD:
		rep = domain.AnalyzePRDTemplate(text, file)
	case domain.AT:
		rep = domain.AnalyzeATTemplate(text, file)
	default:
		return nil
	}
	return &mcp.ArtifactTemplateSummary{
		Ready:      rep.Ready,
		Complete:   rep.Complete,
		Format:     rep.Format,
		IssueCount: len(rep.Issues),
		Summary:    rep.Summary,
		Counts: mcp.ArtifactTemplateCounts{
			H2Sections: rep.Counts.H2Sections,
			BodyRunes:  rep.Counts.BodyRunes,
			Checks:     rep.Counts.Checks,
		},
		MissingRequired:    rep.MissingRequired,
		MissingRecommended: rep.MissingRecommended,
	}
}

func artifactUpstreamHint(v *store.View, t domain.Artifact) string {
	if t != domain.AT || v == nil {
		return ""
	}
	var missing []string
	if _, ok := acceptedArtifact(v, domain.PRD, ""); !ok {
		missing = append(missing, "已接受的 PRD")
	}
	if _, ok := acceptedArtifact(v, domain.AD, ""); !ok {
		missing = append(missing, "已接受的 AD")
	}
	if len(missing) == 0 {
		return ""
	}
	return fmt.Sprintf("提示：当前单元尚未有 %s；AT 草稿已保存，后续在锦程执行「接受 AT」前需先补齐上游已接受版本。", strings.Join(missing, "与"))
}

// SubmitArtifactDraft 落一版单元级 PRD / AT 草稿（仅写 FactArtifactDrafted，不自动接受或提交）。
func (m *mcpBRDService) SubmitArtifactDraft(ctx context.Context, project, unit, artifact string, in mcp.ArtifactDraftInput) (mcp.ArtifactDraftResult, error) {
	t, err := parseMCPUnitArtifact(artifact)
	if err != nil {
		return mcp.ArtifactDraftResult{}, err
	}
	u, err := m.requireActiveProjectUnit(ctx, project, unit)
	if err != nil {
		return mcp.ArtifactDraftResult{}, err
	}
	cleanText, err := validateArtifactMarkdownText(t, in.Text)
	if err != nil {
		return mcp.ArtifactDraftResult{}, err
	}
	fileName, err := sanitizeArtifactFileName(in.File)
	if err != nil {
		return mcp.ArtifactDraftResult{}, err
	}
	source := strings.TrimSpace(in.Source)
	if source == "" {
		source = domain.SourceWorkBuddy
	}
	note := strings.TrimSpace(in.Note)
	if note == "" {
		note = "WorkBuddy 经 MCP 提交草稿"
	}
	if len([]rune(note)) > artifactNoteLimit {
		return mcp.ArtifactDraftResult{}, fmt.Errorf("%w：保存说明不能超过 %d 字", errBadRequest, artifactNoteLimit)
	}
	externalID := strings.TrimSpace(in.ExternalID)
	externalVersion := strings.TrimSpace(in.ExternalVersion)
	if (externalID == "") != (externalVersion == "") {
		return mcp.ArtifactDraftResult{}, fmt.Errorf("%w：externalId 与 externalVersion 需要同时提供", errBadRequest)
	}

	actor := mcpActor(source, m.tokenID)
	projectName := m.s.mcpProjectName(ctx, project)
	unitName := strings.TrimSpace(u.Name)
	pageURL := m.s.mcpArtifactPageURL(project, u.ID, string(t))
	detailADURL := m.s.mcpArtifactPageURL(project, u.ID, "ad")

	for range 8 {
		facts, err := m.s.Log.Load(ctx, u.ID)
		if err != nil {
			return mcp.ArtifactDraftResult{}, err
		}
		cur, err := store.Project(u.ID, facts)
		if err != nil {
			return mcp.ArtifactDraftResult{}, err
		}
		if externalID != "" {
			if prev, same := submittedArtifactVersion(cur.Versions[t], externalID, externalVersion); same {
				return mcp.ArtifactDraftResult{
					Project:         project,
					ProjectID:       project,
					ProjectName:     projectName,
					Unit:            u.ID,
					UnitID:          u.ID,
					UnitName:        unitName,
					UnitCode:        strings.TrimSpace(u.Code),
					UnitKind:        u.Kind,
					Artifact:        string(t),
					ArtifactLabel:   artifactAction(t),
					V:               prev.V,
					Status:          prev.St,
					Unchanged:       true,
					Source:          prev.Source,
					File:            prev.File,
					External:        artifactExternalRefOf(prev.External),
					TemplateCheck:   artifactTemplateSummaryOf(t, prev.MD, prev.File),
					UpstreamHint:    artifactUpstreamHint(cur, t),
					ArtifactPageURL: pageURL,
					DetailADPageURL: detailADURL,
				}, nil
			}
		}

		latest := func(x domain.Artifact) string { return domain.Latest(cur.Versions, x) }
		nv, err := domain.NextVersion(latest(t))
		if err != nil {
			return mcp.ArtifactDraftResult{}, fmt.Errorf("%w：%v", errBadRequest, err)
		}
		at := nowStamp()
		var ext *domain.ArtifactExternal
		if externalID != "" {
			ext = &domain.ArtifactExternal{
				Source:  mcpExternalSource,
				ID:      externalID,
				Version: externalVersion,
				ReadAt:  at,
			}
		}
		ver := domain.Version{
			T:        t,
			V:        nv,
			At:       at,
			By:       actor,
			Source:   source,
			DF:       domain.DeriveRefs(t, latest),
			St:       domain.StDraft,
			Note:     note,
			MD:       cleanText,
			File:     fileName,
			External: ext,
		}
		// 超 512 KiB 切到 MDBase64 编码，防止 JSON 转义突破 Dapr 4 MiB 载荷上限。
		var payload any = ver
		if len(cleanText) > 512<<10 {
			verForDisk := ver
			verForDisk.MD = ""
			payload = store.PrototypeDeliveryDraft{
				Version:  verForDisk,
				MDBase64: []byte(cleanText),
			}
		}
		_, err = m.s.Log.Append(ctx, u.ID, store.FactArtifactDrafted, actor, payload,
			store.AppendCondition{AfterSeq: len(facts)})
		if errors.Is(err, store.ErrSnapshotChanged) {
			continue
		}
		if err != nil {
			return mcp.ArtifactDraftResult{}, err
		}
		m.s.publish(u.ID, "artifact.drafted", map[string]any{
			"artifact": string(t), "version": nv, "source": source, "file": fileName,
		})
		return mcp.ArtifactDraftResult{
			Project:         project,
			ProjectID:       project,
			ProjectName:     projectName,
			Unit:            u.ID,
			UnitID:          u.ID,
			UnitName:        unitName,
			UnitCode:        strings.TrimSpace(u.Code),
			UnitKind:        u.Kind,
			Artifact:        string(t),
			ArtifactLabel:   artifactAction(t),
			V:               nv,
			Status:          domain.StDraft,
			Unchanged:       false,
			Source:          source,
			File:            fileName,
			External:        artifactExternalRefOf(ext),
			TemplateCheck:   artifactTemplateSummaryOf(t, cleanText, fileName),
			UpstreamHint:    artifactUpstreamHint(cur, t),
			ArtifactPageURL: pageURL,
			DetailADPageURL: detailADURL,
		}, nil
	}
	return mcp.ArtifactDraftResult{}, store.ErrAppendBusy
}

// GetArtifactTemplate 只读返回锦程标准 PRD 或 AT 模板（不写账本）。
func (m *mcpBRDService) GetArtifactTemplate(_ context.Context, artifact, unitName string) (mcp.TemplateDoc, error) {
	t, err := parseMCPUnitArtifact(artifact)
	if err != nil {
		return mcp.TemplateDoc{}, err
	}
	var (
		version, filename, markdown string
		specs                       []domain.ArtifactTemplateSectionSpec
	)
	switch t {
	case domain.PRD:
		version = domain.PRDStandardTemplateVersion
		filename = domain.PRDStandardTemplateFilename
		markdown = domain.PRDStandardTemplateMarkdown(unitName)
		specs = domain.PRDStandardTemplateSections()
	case domain.AT:
		version = domain.ATStandardTemplateVersion
		filename = domain.ATStandardTemplateFilename
		markdown = domain.ATStandardTemplateMarkdown(unitName)
		specs = domain.ATStandardTemplateSections()
	}
	sections := make([]mcp.TemplateSection, 0, len(specs))
	for _, sp := range specs {
		sections = append(sections, mcp.TemplateSection{
			Key:      sp.Key,
			Heading:  sp.Heading,
			Title:    sp.Title,
			Required: sp.Required,
			Level:    sp.Level,
			Purpose:  sp.Purpose,
			Example:  sp.Example,
		})
	}
	return mcp.TemplateDoc{
		Artifact: string(t),
		Version:  version,
		Filename: filename,
		Markdown: markdown,
		Sections: sections,
	}, nil
}

// CheckArtifactTemplate 对 PRD 或 AT 正文执行纯只读确定性规范体检（不落账）。
func (m *mcpBRDService) CheckArtifactTemplate(_ context.Context, artifact, text, file string) (any, error) {
	t, err := parseMCPUnitArtifact(artifact)
	if err != nil {
		return nil, err
	}
	cleanText, err := validateArtifactMarkdownText(t, text)
	if err != nil {
		return nil, err
	}
	switch t {
	case domain.PRD:
		return domain.AnalyzePRDTemplate(cleanText, strings.TrimSpace(file)), nil
	case domain.AT:
		return domain.AnalyzeATTemplate(cleanText, strings.TrimSpace(file)), nil
	default:
		return nil, fmt.Errorf("%w：不支持的制品类型 %s", errBadRequest, artifact)
	}
}
