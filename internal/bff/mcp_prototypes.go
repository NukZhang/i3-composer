package bff

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"image/jpeg"
	"image/png"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/mcp"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 交付单元原型的 MCP 发现与导入实现（Gitee #IL5XCU）。
//
// 复用原生原型原件仓库（s.Pipe.Store）、格式校验（validPrototypeHTML / validatePrototypeImage / validatePrototypePDF）、
// 交付版本线（store.PrototypeDeliveryDraft + FactArtifactDrafted）与评审原件导入（FactPrototypeImported），
// 确保经 MCP 导入的原型自动被 PrototypeView 渲染、被 PBC 详细 AD 的原型语义提取与 upstreamDrift.protoStale 实时识别。

const (
	// mcpPrototypeFileLimit 是单次经 MCP JSON-RPC 提交原型原件的原始字节上限（5 MiB）。
	// 5 MiB 二进制经 Base64 膨胀约 6.67 MiB，落在 MCP DefaultMaxBody（8.6 MiB）以内，
	// 既满足真实单文件交互 HTML/截图/PDF，也能在超限时给出清晰的业务级错误提示。
	mcpPrototypeFileLimit = 5 << 20

	// mcpPrototypeSummaryLimit 限制原型变更说明字数，防止账本元数据膨胀。
	mcpPrototypeSummaryLimit = 200
)

func sanitizeMCPPrototypeFileName(raw string) (string, string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", "", fmt.Errorf("%w：fileName 不能为空", errBadRequest)
	}
	if len(name) > 255 || !utf8.ValidString(name) || strings.ContainsFunc(name, unicode.IsControl) {
		return "", "", fmt.Errorf("%w：fileName 不合法（不能超过 255 字节或包含控制字符）", errBadRequest)
	}
	if strings.ContainsAny(name, `/\`) || strings.Contains(name, "..") || name == "." || strings.HasPrefix(name, ".") {
		return "", "", fmt.Errorf("%w：fileName 严禁包含路径分隔符（/、\\）、.. 或以点号开头", errBadRequest)
	}
	ext := strings.ToLower(path.Ext(name))
	switch ext {
	case ".html", ".htm", ".png", ".jpg", ".jpeg", ".pdf":
		return name, ext, nil
	default:
		return "", "", fmt.Errorf("%w：原型文件扩展名 %q 不受支持，仅支持 .html / .htm / .png / .jpg / .jpeg / .pdf（与原生原型上传保持一致）", errBadRequest, ext)
	}
}

func expectedPrototypeMediaTypeByExt(ext string) string {
	switch ext {
	case ".html", ".htm":
		return "text/html"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".pdf":
		return "application/pdf"
	default:
		return ""
	}
}

func normalizeMCPPrototypeMime(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	base, _, _ := strings.Cut(raw, ";")
	base = strings.ToLower(strings.TrimSpace(base))
	if base == "image/jpg" {
		return "image/jpeg"
	}
	return base
}

func decodeMCPPrototypeBytes(in mcp.PrototypeSubmitInput) ([]byte, error) {
	if in.ContentBase64 != nil {
		cleaned := strings.Map(func(r rune) rune {
			if unicode.IsSpace(r) {
				return -1
			}
			return r
		}, *in.ContentBase64)
		if cleaned == "" {
			return nil, fmt.Errorf("%w：contentBase64 不能为空", errBadRequest)
		}
		// 先按 Base64 预估字节上限，避免解码超大无效载荷。
		if base64.StdEncoding.DecodedLen(len(cleaned)) > mcpPrototypeFileLimit+4 {
			return nil, fmt.Errorf("%w：原型文件超过 %d 字节（5 MiB）上限，请压缩资源或拆分为独立单页后再提交", errTooLarge, mcpPrototypeFileLimit)
		}
		data, err := base64.StdEncoding.DecodeString(cleaned)
		if err != nil {
			data, err = base64.RawStdEncoding.DecodeString(cleaned)
			if err != nil {
				return nil, fmt.Errorf("%w：contentBase64 不是合法的 Base64 编码：%v", errBadRequest, err)
			}
		}
		if len(data) == 0 {
			return nil, fmt.Errorf("%w：原型文件内容不能为空", errBadRequest)
		}
		if len(data) > mcpPrototypeFileLimit {
			return nil, fmt.Errorf("%w：原型文件大小 %d 字节超过 %d 字节（5 MiB）上限", errTooLarge, len(data), mcpPrototypeFileLimit)
		}
		return data, nil
	}
	if in.ContentText == nil {
		return nil, fmt.Errorf("%w：缺少原型内容（html / content / contentBase64）", errBadRequest)
	}
	text := *in.ContentText
	if strings.TrimSpace(text) == "" {
		return nil, fmt.Errorf("%w：原型内容不能为空", errBadRequest)
	}
	data := []byte(text)
	if len(data) > mcpPrototypeFileLimit {
		return nil, fmt.Errorf("%w：原型文件大小 %d 字节超过 %d 字节（5 MiB）上限", errTooLarge, len(data), mcpPrototypeFileLimit)
	}
	return data, nil
}

func validateMCPPrototypePayload(ctx context.Context, ext, declaredMime string, data []byte) (store.PrototypeImport, error) {
	expected := expectedPrototypeMediaTypeByExt(ext)
	if declaredMime != "" && declaredMime != expected {
		return store.PrototypeImport{}, fmt.Errorf("%w：声明的 mimeType（%s）与文件扩展名 %s（%s）不一致", errBadRequest, declaredMime, ext, expected)
	}
	switch expected {
	case "text/html":
		if !validPrototypeHTML(data) {
			return store.PrototypeImport{}, fmt.Errorf("%w：HTML 原型必须是合法的 UTF-8 HTML 文档（不能包含 NUL 字节或纯 SVG/纯文本）", errBadRequest)
		}
		return store.PrototypeImport{MediaType: "text/html"}, nil
	case "image/png":
		return validatePrototypeImage(data, "image/png", png.DecodeConfig, png.Decode)
	case "image/jpeg":
		return validatePrototypeImage(data, "image/jpeg", jpeg.DecodeConfig, jpeg.Decode)
	case "application/pdf":
		if err := validatePrototypePDF(ctx, data); err != nil {
			return store.PrototypeImport{}, err
		}
		return store.PrototypeImport{MediaType: "application/pdf"}, nil
	default:
		return store.PrototypeImport{}, fmt.Errorf("%w：不支持的原型媒体类型", errBadRequest)
	}
}

func defaultPrototypeTitle(fileName, explicitTitle string) string {
	if t := strings.TrimSpace(explicitTitle); t != "" {
		return t
	}
	ext := path.Ext(fileName)
	return strings.TrimSuffix(fileName, ext)
}

func computePrototypeIdempotencyKey(idempotencyKey, externalID, externalVersion string) string {
	if k := strings.TrimSpace(idempotencyKey); k != "" {
		return k
	}
	extID := strings.TrimSpace(externalID)
	extVer := strings.TrimSpace(externalVersion)
	if extID != "" && extVer != "" {
		return extID + "@" + extVer
	}
	return extID
}

func prototypeDigestOf(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func prototypeVersionBySeq(v *store.View) map[int]domain.Version {
	out := make(map[int]domain.Version)
	if v == nil {
		return out
	}
	for _, ver := range v.Versions[domain.Proto] {
		if ver.PrototypeImportSeq > 0 {
			out[ver.PrototypeImportSeq] = ver
		}
	}
	return out
}

// findIdempotentPrototype 在单元现有原型记录中查找幂等命中：
//  1. 显式 idempotencyKey 或 mcp externalId(+externalVersion) 命中；
//  2. 完全相同（fileName + digest + delivered 形态）已存在时，直接复用既有记录避免批量同步造脏重复。
func findIdempotentPrototype(
	cur *store.View,
	fileName, digest string,
	wantDelivered bool,
	idempKey, extID, extVer string,
) (store.PrototypeImport, *domain.Version, bool) {
	if cur == nil {
		return store.PrototypeImport{}, nil, false
	}
	verBySeq := prototypeVersionBySeq(cur)
	for i := len(cur.ProtoImports) - 1; i >= 0; i-- {
		imp := cur.ProtoImports[i]
		ver, hasVer := verBySeq[imp.Seq]
		if idempKey != "" && imp.IdempotencyKey != "" && imp.IdempotencyKey == idempKey {
			if hasVer {
				vcp := ver
				return imp, &vcp, true
			}
			return imp, nil, true
		}
		if extID != "" && hasVer && ver.External != nil && ver.External.Source == mcpExternalSource &&
			ver.External.ID == extID && (extVer == "" || ver.External.Version == extVer) {
			vcp := ver
			return imp, &vcp, true
		}
	}
	for i := len(cur.ProtoImports) - 1; i >= 0; i-- {
		imp := cur.ProtoImports[i]
		impDelivered := strings.TrimSpace(imp.DeliveryVersion) != ""
		if imp.FileName == fileName && imp.Digest == digest && impDelivered == wantDelivered {
			if ver, ok := verBySeq[imp.Seq]; ok {
				vcp := ver
				return imp, &vcp, true
			}
			return imp, nil, true
		}
	}
	return store.PrototypeImport{}, nil, false
}

// ListPrototypes 列出指定项目+交付单元下全部已导入与已交付原型摘要（不含原件字节，只读不改偏好）。
func (m *mcpBRDService) ListPrototypes(ctx context.Context, project, unit string) (mcp.PrototypeListResult, error) {
	u, err := m.requireActiveProjectUnit(ctx, project, unit)
	if err != nil {
		return mcp.PrototypeListResult{}, err
	}
	v, err := m.s.loadCurrent(ctx, u.ID)
	if err != nil {
		return mcp.PrototypeListResult{}, err
	}
	verBySeq := prototypeVersionBySeq(v)
	items := make([]mcp.PrototypeItemSummary, 0, len(v.ProtoImports))
	latestSeq := 0
	for _, imp := range v.ProtoImports {
		if imp.ProjectID != "" && imp.ProjectID != u.Proj {
			continue
		}
		if imp.Seq > latestSeq {
			latestSeq = imp.Seq
		}
		item := mcp.PrototypeItemSummary{
			Seq:            imp.Seq,
			FileName:       imp.FileName,
			Title:          defaultPrototypeTitle(imp.FileName, imp.Title),
			MediaType:      imp.MediaType,
			Size:           imp.Size,
			Width:          imp.Width,
			Height:         imp.Height,
			Digest:         imp.Digest,
			Delivered:      strings.TrimSpace(imp.DeliveryVersion) != "",
			Version:        imp.DeliveryVersion,
			Status:         "imported",
			Source:         imp.Source,
			By:             imp.By,
			At:             imp.At,
			Summary:        imp.Summary,
			IdempotencyKey: imp.IdempotencyKey,
		}
		if ver, ok := verBySeq[imp.Seq]; ok {
			item.Delivered = true
			item.Version = ver.V
			item.Status = ver.St
			if item.Source == "" {
				item.Source = ver.Source
			}
			if item.Summary == "" {
				item.Summary = ver.Note
			}
			item.External = artifactExternalRefOf(ver.External)
		}
		items = append(items, item)
	}

	vers := make([]mcp.PrototypeVersionSummary, 0, len(v.Versions[domain.Proto]))
	latestDeliveryVer := ""
	for _, ver := range v.Versions[domain.Proto] {
		latestDeliveryVer = ver.V
		vers = append(vers, mcp.PrototypeVersionSummary{
			V:         ver.V,
			St:        ver.St,
			Source:    ver.Source,
			By:        ver.By,
			At:        ver.At,
			FileName:  ver.File,
			Note:      ver.Note,
			ImportSeq: ver.PrototypeImportSeq,
			External:  artifactExternalRefOf(ver.External),
		})
	}

	return mcp.PrototypeListResult{
		Project:               project,
		ProjectID:             project,
		ProjectName:           m.s.mcpProjectName(ctx, project),
		Unit:                  u.ID,
		UnitID:                u.ID,
		UnitName:              strings.TrimSpace(u.Name),
		UnitCode:              strings.TrimSpace(u.Code),
		UnitKind:              u.Kind,
		Total:                 len(items),
		LatestDeliveryVersion: latestDeliveryVer,
		LatestSeq:             latestSeq,
		Prototypes:            items,
		Versions:              vers,
		ProtoPageURL:          m.s.mcpProtoPageURL(project, u.ID),
		DetailADPageURL:       m.s.mcpArtifactPageURL(project, u.ID, "ad"),
	}, nil
}

// SubmitPrototype 将本地 HTML/图片/PDF 原型经 MCP 导入并默认交付到目标交付单元。
//
// 底层联动与一致性保障：
//  1. 复用 s.Pipe.Store 内容寻址原件存储与原生格式校验；
//  2. 默认 deliver=true 且目标为 PBC 单元的 HTML 原型时，写入同序号的 FactArtifactDrafted + PrototypeDeliveryDraft
//     （同时更新 v.ProtoImports 与 v.Versions[Proto]，确保 PrototypeView 渲染与 PBC 详细 AD 原型语义提取及 protoStale 漂移检测即时生效）；
//  3. deliver=false 或非 HTML（PNG/JPEG/PDF）或非 PBC 单元时，写入 FactPrototypeImported（进入 v.ProtoImports，同样可渲染并被详细 AD 识别）。
func (m *mcpBRDService) SubmitPrototype(ctx context.Context, project, unit string, in mcp.PrototypeSubmitInput) (mcp.PrototypeSubmitResult, error) {
	u, err := m.requireActiveProjectUnit(ctx, project, unit)
	if err != nil {
		return mcp.PrototypeSubmitResult{}, err
	}
	fileName, ext, err := sanitizeMCPPrototypeFileName(in.FileName)
	if err != nil {
		return mcp.PrototypeSubmitResult{}, err
	}
	data, err := decodeMCPPrototypeBytes(in)
	if err != nil {
		return mcp.PrototypeSubmitResult{}, err
	}
	declaredMime := normalizeMCPPrototypeMime(in.MimeType)
	metaBase, err := validateMCPPrototypePayload(ctx, ext, declaredMime, data)
	if err != nil {
		return mcp.PrototypeSubmitResult{}, err
	}
	if m.s.Pipe == nil || m.s.Pipe.Store == nil {
		return mcp.PrototypeSubmitResult{}, errors.New("原件制品仓库未配置")
	}
	title := defaultPrototypeTitle(fileName, in.Title)
	summary := strings.TrimSpace(in.Summary)
	if len([]rune(summary)) > mcpPrototypeSummaryLimit {
		return mcp.PrototypeSubmitResult{}, fmt.Errorf("%w：变更说明不能超过 %d 字", errBadRequest, mcpPrototypeSummaryLimit)
	}
	source := strings.TrimSpace(in.Source)
	if source == "" {
		source = domain.SourceWorkBuddy
	}
	externalID := strings.TrimSpace(in.ExternalID)
	externalVersion := strings.TrimSpace(in.ExternalVersion)
	idempKey := computePrototypeIdempotencyKey(in.IdempotencyKey, externalID, externalVersion)

	// 仅 PBC 交付单元的 HTML 原型走原生交付版本线（1.0.x）；其余（deliver=false、图片/PDF、非 PBC 单元）走原件导入态。
	useDelivery := in.Deliver && metaBase.MediaType == "text/html" && u.Kind == domain.KindPBC.String()
	digestPreview := prototypeDigestOf(data)

	actor := mcpActor(source, m.tokenID)
	projectName := m.s.mcpProjectName(ctx, project)
	unitName := strings.TrimSpace(u.Name)
	protoPageURL := m.s.mcpProtoPageURL(project, u.ID)
	detailADURL := m.s.mcpArtifactPageURL(project, u.ID, "ad")

	buildResult := func(imp store.PrototypeImport, ver *domain.Version, idempotent bool) mcp.PrototypeSubmitResult {
		res := mcp.PrototypeSubmitResult{
			Project:         project,
			ProjectID:       project,
			ProjectName:     projectName,
			Unit:            u.ID,
			UnitID:          u.ID,
			UnitName:        unitName,
			UnitCode:        strings.TrimSpace(u.Code),
			UnitKind:        u.Kind,
			Seq:             imp.Seq,
			FileName:        imp.FileName,
			Title:           defaultPrototypeTitle(imp.FileName, imp.Title),
			MediaType:       imp.MediaType,
			Size:            imp.Size,
			Width:           imp.Width,
			Height:          imp.Height,
			Digest:          imp.Digest,
			Version:         imp.DeliveryVersion,
			Status:          "imported",
			Delivered:       strings.TrimSpace(imp.DeliveryVersion) != "",
			Idempotent:      idempotent,
			Unchanged:       idempotent,
			Source:          imp.Source,
			Summary:         imp.Summary,
			IdempotencyKey:  imp.IdempotencyKey,
			ProtoPageURL:    protoPageURL,
			DetailADPageURL: detailADURL,
		}
		if res.Source == "" {
			res.Source = source
		}
		if ver != nil {
			res.Delivered = true
			res.Version = ver.V
			res.Status = ver.St
			if ver.Source != "" {
				res.Source = ver.Source
			}
			if res.Summary == "" {
				res.Summary = ver.Note
			}
			res.External = artifactExternalRefOf(ver.External)
		}
		return res
	}

	// 先快速查一次幂等命中，避免重复写原件仓库或争锁。
	if cur, cerr := m.s.loadCurrent(ctx, u.ID); cerr == nil && cur != nil {
		if imp, ver, hit := findIdempotentPrototype(cur, fileName, digestPreview, useDelivery, idempKey, externalID, externalVersion); hit {
			return buildResult(imp, ver, true), nil
		}
	}

	// 与 savePrototypeImport 对齐：写入前确认单元登记未变化，先落内容寻址原件再落账。
	m.s.unitRegistryMu.Lock()
	defer m.s.unitRegistryMu.Unlock()
	current, err := m.s.registeredUnit(ctx, u.ID)
	if errors.Is(err, errNotFound) {
		return mcp.PrototypeSubmitResult{}, errUnitRegistrationChanged
	}
	if err != nil {
		return mcp.PrototypeSubmitResult{}, err
	}
	if current.Proj != project || current.RegistrySeq != u.RegistrySeq {
		return mcp.PrototypeSubmitResult{}, errUnitRegistrationChanged
	}

	digest, size, err := m.s.Pipe.Store.Put(data)
	if err != nil {
		return mcp.PrototypeSubmitResult{}, fmt.Errorf("保存原型原件失败：%w", err)
	}

	for range 8 {
		facts, err := m.s.Log.Load(ctx, u.ID)
		if err != nil {
			return mcp.PrototypeSubmitResult{}, err
		}
		cur, err := store.Project(u.ID, facts)
		if err != nil {
			return mcp.PrototypeSubmitResult{}, err
		}
		if imp, ver, hit := findIdempotentPrototype(cur, fileName, digest, useDelivery, idempKey, externalID, externalVersion); hit {
			return buildResult(imp, ver, true), nil
		}

		at := nowStamp()
		meta := metaBase
		meta.Digest = digest
		meta.Size = size
		meta.FileName = fileName
		meta.ProjectID = current.Proj
		meta.Title = title
		meta.Source = source
		meta.Summary = summary
		meta.IdempotencyKey = idempKey

		if useDelivery {
			latest := func(t domain.Artifact) string { return domain.Latest(cur.Versions, t) }
			version, err := domain.NextVersion(latest(domain.Proto))
			if err != nil {
				return mcp.PrototypeSubmitResult{}, fmt.Errorf("%w：%v", errBadRequest, err)
			}
			meta.DeliveryVersion = version
			note := summary
			if note == "" {
				note = fileName
			}
			var extRef *domain.ArtifactExternal
			if externalID != "" {
				verTag := externalVersion
				if verTag == "" {
					verTag = version
				}
				extRef = &domain.ArtifactExternal{
					Source:  mcpExternalSource,
					ID:      externalID,
					Version: verTag,
					ReadAt:  at,
				}
			}
			draft := domain.Version{
				T:                  domain.Proto,
				V:                  version,
				At:                 at,
				By:                 actor,
				Source:             source,
				St:                 domain.StDraft,
				Note:               note,
				File:               fileName,
				DF:                 domain.DeriveRefs(domain.Proto, latest),
				PrototypeImportSeq: cur.Seq + 1,
				External:           extRef,
			}
			fact, err := m.s.Log.Append(ctx, u.ID, store.FactArtifactDrafted, actor,
				store.PrototypeDeliveryDraft{Version: draft, Original: &meta},
				store.AppendCondition{AfterSeq: cur.Seq})
			if errors.Is(err, store.ErrSnapshotChanged) {
				continue
			}
			if err != nil {
				return mcp.PrototypeSubmitResult{}, err
			}
			meta.Seq, meta.By, meta.At = fact.Seq, fact.Actor, fact.At
			m.s.publish(u.ID, "artifact.drafted", map[string]any{
				"artifact": "proto", "version": version, "source": source, "file": fileName, "seq": fact.Seq,
			})
			return buildResult(meta, &draft, false), nil
		}

		fact, err := m.s.Log.Append(ctx, u.ID, store.FactPrototypeImported, actor, meta,
			store.AppendCondition{AfterSeq: cur.Seq})
		if errors.Is(err, store.ErrSnapshotChanged) {
			continue
		}
		if err != nil {
			return mcp.PrototypeSubmitResult{}, err
		}
		meta.Seq, meta.By, meta.At = fact.Seq, fact.Actor, fact.At
		m.s.publish(u.ID, store.FactPrototypeImported, map[string]any{
			"artifact": "proto", "source": source, "file": fileName, "seq": fact.Seq,
		})
		return buildResult(meta, nil, false), nil
	}
	return mcp.PrototypeSubmitResult{}, store.ErrAppendBusy
}
