package bff

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/gitcred"
	"github.com/zhangkun/i3-composer/internal/mcp"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 锦程侧 MCP 服务器（Gitee #IL367H）。
//
// 形态：WorkBuddy（客户机）作为 MCP 客户端，经自定义连接器**出站**连到锦程（服务器）。
// 服务器不读客户机文件、不要求入向端口，也不需要分发任何客户端程序。
//
// 本文件收口三件事：
//
//  1. 鉴权：每个「MCP 连接」一把长期令牌，令牌绑定项目。服务端只保存 SHA-256 摘要
//     （写进 Dapr 状态存储，不进账本），账本只落 id、绑定项目、掩码、创建人、时间与
//     吊销状态。摘要的保存与比对参照 internal/bff/agent_invoke.go 的口径。
//  2. 令牌生命周期：生成 / 轮换 / 吊销是平台配置（签名会话 + ActConfig + SA），
//     落在 integrations 账本上，可重放。明文只在生成（或轮换）那一次的响应里出现一次。
//  3. 工具语义：五个工具复用既有 BRD 路径——写入沿用 saveBRD 同一条校验
//     （validateBRDText）与同一个版本线递增 / 落账形状，读取走 loadBRD 的投影，
//     模板与体检直接复用 domain.BRDStandardTemplateMarkdown / AnalyzeBRDTemplate，
//     不复制校验逻辑，也不造第二套版本线。

const (
	// mcpTokenDigestKeyPrefix 是「摘要 → 令牌」的反查格。请求只带令牌、不带项目，
	// 所以要按摘要直接找到「这是哪一把、绑哪个项目」，不能先知道项目再验。
	mcpTokenDigestKeyPrefix = "i3-mcp-token-d-"
	// mcpTokenPointerKeyPrefix 是「令牌 id → 当前摘要」的指针格。
	// 轮换与吊销要靠它找到旧摘要格去删；鉴权时也用它核对「这一把现在是不是还在用」，
	// 这样即使旧摘要格没删干净，轮换过的令牌也立即失效。
	mcpTokenPointerKeyPrefix = "i3-mcp-token-i-"

	// mcpTokenIDLength 是令牌 id 的随机字节数。比其它实体的 2 字节长：
	// 令牌 id 会进账本 actor，也会被页面拿来轮换/吊销，撞号的代价比别的 id 大。
	mcpTokenIDBytes = 6
)

// DefaultMCPPath 是 MCP 端点默认路径（可用 I3_MCP_PATH 覆盖）。
const DefaultMCPPath = "/mcp"

// mcpDigestRecord 是反查格的载荷：只够回答「这把令牌是谁、绑哪」，不含明文。
type mcpDigestRecord struct {
	ID   string `json:"id"`
	Proj string `json:"proj"`
}

// mcpPointerRecord 是 id → 摘要的指针格。摘要用 hex 存，便于常时比较。
type mcpPointerRecord struct {
	Digest string `json:"digest"`
	Proj   string `json:"proj"`
}

func mcpDigest(token string) [sha256.Size]byte { return sha256.Sum256([]byte(token)) }

// 摘要格与指针格都带账本前缀：同一套 Dapr 上跑多套账本（LEDGER_PREFIX）时，
// 令牌索引也必须隔开，否则 A 实例验到的摘要会指到 B 实例的令牌登记上。
func (s *Server) mcpDigestKey(digest [sha256.Size]byte) string {
	return s.Log.Ledger(mcpTokenDigestKeyPrefix + hex.EncodeToString(digest[:]))
}

func (s *Server) mcpPointerKey(id string) string {
	return s.Log.Ledger(mcpTokenPointerKeyPrefix + id)
}

// newMCPToken 造一把令牌：可辨认的前缀 + 32 字节随机数的 base64url。
// 前缀只给人看（凭据出现在日志里时能一眼认出这是什么），不是安全性的一部分。
func newMCPToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return "i3mcp_" + base64.RawURLEncoding.EncodeToString(buf), nil
}

// newMCPTokenID 生成令牌 id（mt + 12 位十六进制）。
func newMCPTokenID() string {
	buf := make([]byte, mcpTokenIDBytes)
	_, _ = rand.Read(buf)
	return "mt" + hex.EncodeToString(buf)
}

// errMCPUnauthorized 表示鉴权没通过。所有原因都收敛到 401：
// MCP 客户端拿到 401 的反应是「令牌要重新配置」，这正是每一种失败要做的事。
var errMCPUnauthorized = errors.New("MCP 令牌无效")

// loadMCPTokens 读某个项目的令牌登记；proj 为空表示全部项目。
func (s *Server) loadMCPTokens(ctx context.Context, proj string) (*store.MCPTokensView, error) {
	facts, err := s.Log.Load(ctx, integrationsLog)
	if err != nil {
		return nil, err
	}
	return store.ProjectMCPTokens(facts, proj)
}

// authenticateMCP 校验 Authorization: Bearer <token>，返回令牌范围。
//
// 判定顺序：格式 → 摘要反查 → 指针核对（轮换后旧摘要格即使残留也失效）→
// 账本核对（吊销立即失效、项目以账本为准）。
// 全程只读，不落任何事实：一次没通过的鉴权不是一次调用。
func (s *Server) authenticateMCP(r *http.Request) (mcp.Scope, error) {
	scheme, token, ok := strings.Cut(strings.TrimSpace(r.Header.Get("Authorization")), " ")
	token = strings.TrimSpace(token)
	if !ok || !strings.EqualFold(scheme, "Bearer") || token == "" {
		return mcp.Scope{}, fmt.Errorf("%w：缺少 Authorization: Bearer <MCP 访问令牌>；"+
			"请在客户机 ~/.workbuddy/mcp.json（项目级/插件级为 .mcp.json）的 headers 里配置", errMCPUnauthorized)
	}
	digest := mcpDigest(token)
	client := s.Log.Client()
	stateStore := s.Log.StateStore()
	raw, _, err := client.GetState(r.Context(), stateStore, s.mcpDigestKey(digest))
	if err != nil {
		return mcp.Scope{}, err
	}
	if len(raw) == 0 {
		return mcp.Scope{}, fmt.Errorf("%w：令牌无法识别（写错、已轮换或已吊销），"+
			"请到锦程「配置 · MCP 接入」重新生成", errMCPUnauthorized)
	}
	var rec mcpDigestRecord
	if err := json.Unmarshal(raw, &rec); err != nil || rec.ID == "" {
		return mcp.Scope{}, fmt.Errorf("%w：令牌索引损坏，请重新生成令牌", errMCPUnauthorized)
	}
	// 指针核对：轮换写的是同一个 id 的新摘要，旧摘要格可能还没删掉。
	rawPointer, _, err := client.GetState(r.Context(), stateStore, s.mcpPointerKey(rec.ID))
	if err != nil {
		return mcp.Scope{}, err
	}
	if len(rawPointer) == 0 {
		return mcp.Scope{}, fmt.Errorf("%w：令牌已被替换，请使用最新生成的令牌", errMCPUnauthorized)
	}
	var pointer mcpPointerRecord
	if err := json.Unmarshal(rawPointer, &pointer); err != nil || pointer.Digest == "" {
		return mcp.Scope{}, fmt.Errorf("%w：令牌索引损坏，请重新生成令牌", errMCPUnauthorized)
	}
	if !strings.EqualFold(pointer.Digest, hex.EncodeToString(digest[:])) {
		return mcp.Scope{}, fmt.Errorf("%w：令牌已被轮换，请使用最新生成的令牌", errMCPUnauthorized)
	}
	// 账本核对：吊销是账本事实，删索引格只是清理。事实还在时以事实为准。
	tokens, err := s.loadMCPTokens(r.Context(), "")
	if err != nil {
		return mcp.Scope{}, err
	}
	row, ok := tokens.MCPTokenByID(rec.ID)
	if !ok {
		return mcp.Scope{}, fmt.Errorf("%w：令牌没有登记记录，请重新生成", errMCPUnauthorized)
	}
	if row.Revoked {
		return mcp.Scope{}, fmt.Errorf("%w：令牌已吊销，请到锦程「配置 · MCP 接入」重新生成", errMCPUnauthorized)
	}
	if row.Proj != rec.Proj || pointer.Proj != rec.Proj {
		return mcp.Scope{}, fmt.Errorf("%w：令牌索引与登记的项目不一致，请重新生成", errMCPUnauthorized)
	}
	return mcp.Scope{
		TokenID:     row.ID,
		Project:     row.Proj,
		ProjectName: s.mcpProjectName(r.Context(), row.Proj),
		BRDPageURL:  s.mcpBRDPageURL(row.Proj),
	}, nil
}

// mcpProjectName 查出令牌绑定项目在页面上可见的名称，供防误推校验与人话回执使用。
func (s *Server) mcpProjectName(ctx context.Context, project string) string {
	project = strings.TrimSpace(project)
	if project == "" {
		return ""
	}
	pv, err := s.loadProjects(ctx)
	if err != nil || pv == nil {
		return ""
	}
	if row, ok := pv.ProjectByID(project); ok && strings.TrimSpace(row.Name) != "" {
		return strings.TrimSpace(row.Name)
	}
	return ""
}

// mcpBRDPageURL 拼出该项目 BRD 页面的入口地址：已配 I3_PUBLIC_URL 给完整 URL，否则给相对路径。
func (s *Server) mcpBRDPageURL(project string) string {
	project = strings.TrimSpace(project)
	if project == "" {
		return ""
	}
	rel := "/?view=brd&project=" + url.QueryEscape(project)
	if base := strings.TrimRight(strings.TrimSpace(s.PublicURL), "/"); base != "" {
		return base + rel
	}
	return rel
}

// mcpHandler 是 POST <I3_MCP_PATH>（默认 /mcp）。
//
// 鉴权先于协议处理：401 的响应体仍是 JSON-RPC 错误对象，
// 客户端一眼能看出「这是令牌的问题」，而不是「服务端坏了」。
func (s *Server) mcpHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		mcp.WriteHTTPError(w, http.StatusMethodNotAllowed, "MCP 端点只接受 POST（JSON-RPC over HTTP）")
		return
	}
	scope, err := s.authenticateMCP(r)
	if err != nil {
		if errors.Is(err, errMCPUnauthorized) {
			mcp.WriteHTTPError(w, http.StatusUnauthorized, err.Error())
			return
		}
		mcp.WriteHTTPError(w, http.StatusServiceUnavailable, "读取 MCP 令牌失败："+err.Error())
		return
	}
	s.mcpServer(scope).Handle(w, r, scope)
}

// mcpServer 给协议层装上工具实现。结构里只有指针与常量，
// 每次请求新建是廉价的；工具调用的状态一律从账本现读，鉴权阶段已查得的项目名直接复用。
func (s *Server) mcpServer(scope mcp.Scope) *mcp.Server {
	return &mcp.Server{
		Service: &mcpBRDService{
			s:           s,
			tokenID:     scope.TokenID,
			projectName: scope.ProjectName,
			brdPageURL:  scope.BRDPageURL,
		},
		Version: s.MCPVersion,
	}
}

// MCPPath 是 MCP 端点的实际路径。
func (s *Server) MCPPath() string {
	if s.mcpPath != "" {
		return s.mcpPath
	}
	return DefaultMCPPath
}

// NormalizeMCPPath 把环境变量里给的路径规范成「以 / 开头、无尾斜杠」。
// 配错时返回错误而不是悄悄回落默认值：让部署方知道自己的配置没生效。
func NormalizeMCPPath(raw string) (string, error) {
	p := strings.TrimSpace(raw)
	if p == "" {
		return DefaultMCPPath, nil
	}
	if !strings.HasPrefix(p, "/") {
		return "", fmt.Errorf("I3_MCP_PATH 必须以 / 开头，实际是 %q", raw)
	}
	if strings.ContainsAny(p, "? #") {
		return "", fmt.Errorf("I3_MCP_PATH 不能带查询串或片段，实际是 %q", raw)
	}
	p = strings.TrimRight(p, "/")
	if p == "" {
		return "", errors.New("I3_MCP_PATH 不能是根路径 /")
	}
	return p, nil
}

// ConfigureMCP 装配端点路径；ma 为空时用默认路径。
func (s *Server) ConfigureMCP(rawPath string) error {
	p, err := NormalizeMCPPath(rawPath)
	if err != nil {
		return err
	}
	s.mcpPath = p
	return nil
}

// ---------- 工具实现 ----------

// mcpBRDService 是五个工具的实现，复用既有 BRD 读写、标准模板与解析校验路径。
type mcpBRDService struct {
	s           *Server
	tokenID     string
	projectName string
	brdPageURL  string
}

// mcpActor 是工具写账时用的操作者名：来源 + 令牌 id。
// 令牌 id 进 actor 让「哪一台客户机写的」可追，同时不暴露令牌本身。
func mcpActor(source, tokenID string) string {
	if source == "" {
		source = domain.SourceWorkBuddy
	}
	if tokenID == "" {
		return source
	}
	return source + " · " + tokenID
}

// requireProject 与 saveBRD 的判据同口径：种子项目允许直接写，
// 其它项目必须已登记（老账本在引入项目登记前就有的种子项目不算例外之外）。
func (m *mcpBRDService) requireProject(ctx context.Context, project string) error {
	project = strings.TrimSpace(project)
	if project == "" {
		return fmt.Errorf("%w：缺少 project（项目 id）", errBadRequest)
	}
	if project == store.DefaultProject {
		return nil
	}
	return m.s.requireBRDProject(ctx, project)
}

func (m *mcpBRDService) ListBRDVersions(ctx context.Context, project string) ([]mcp.VersionSummary, error) {
	if err := m.requireProject(ctx, project); err != nil {
		return nil, err
	}
	v, err := m.s.loadBRD(ctx, project)
	if err != nil {
		return nil, err
	}
	out := make([]mcp.VersionSummary, 0, len(v.Vers))
	for _, ver := range v.Vers {
		out = append(out, mcp.VersionSummary{
			V: ver.V, St: ver.St, Source: brdSourceOf(ver), By: ver.By, At: ver.At,
			ConfirmedBy: ver.ConfirmedBy, ConfirmedAt: ver.ConfirmedAt,
			Words:    brdWords(ver.Text),
			External: externalRefOf(ver.External),
		})
	}
	return out, nil
}

func (m *mcpBRDService) GetBRDVersion(ctx context.Context, project, version string) (mcp.VersionText, error) {
	if err := m.requireProject(ctx, project); err != nil {
		return mcp.VersionText{}, err
	}
	v, err := m.s.loadBRD(ctx, project)
	if err != nil {
		return mcp.VersionText{}, err
	}
	version = strings.TrimSpace(version)
	if version == "" {
		// 协议层已经拦住缺版本号；这里再判一次是为了让服务层单独被调用时也能说清楚。
		return mcp.VersionText{}, fmt.Errorf("%w：缺少 version（如 v0.1）", errBadRequest)
	}
	found := v.Version(version)
	if found == nil {
		return mcp.VersionText{}, fmt.Errorf("%w：项目 %s 没有 BRD 版本 %s", errNotFound, project, version)
	}
	if len(found.Text) > brdTextLimit {
		// 超限明确报错，不截断：截断的 Markdown 交给 AI 会被当成完整需求。
		return mcp.VersionText{}, fmt.Errorf("%w：BRD %s 正文 %d 字节，超过 %d 字节上限，无法经 MCP 返回",
			errTooLarge, version, len(found.Text), brdTextLimit)
	}
	return mcp.VersionText{
		V: found.V, St: found.St, Source: brdSourceOf(*found),
		Words: brdWords(found.Text), Text: found.Text,
	}, nil
}

// SubmitBRDDraft 落一版草稿。
//
// 写入沿用与 saveBRD 一致的那一套：validateBRDText 校验、brdNoteLimit 量说明长度、
// nextBRDVersion 递增版本号、brdSavedPayload 的落账形状、appendBRDDraft 同款的
// 「超 512 KiB 转 base64」与 CAS 重试、落链后的 SSE 通知。本方法不复制任何一条校验。
//
// 幂等：externalId + externalVersion 同时给出时，同一对已经落过就返回那一版并标
// unchanged=true，不产生第二版。键是「通道(mcp) + 外部 id + 外部版本」，
// 与 #IL2RJ7 连接器拉取的幂等口径一致（那里还多带一个 connectorId）。
//
// 只落草稿：这里不写 brd.confirmed。确认是人的动作。
func (m *mcpBRDService) SubmitBRDDraft(ctx context.Context, project string, in mcp.DraftInput) (mcp.DraftResult, error) {
	if err := m.requireProject(ctx, project); err != nil {
		return mcp.DraftResult{}, err
	}
	if err := validateBRDText(in.Text); err != nil {
		return mcp.DraftResult{}, err
	}
	source := strings.TrimSpace(in.Source)
	if source == "" {
		source = domain.SourceWorkBuddy
	}
	note := strings.TrimSpace(in.Note)
	if note == "" {
		note = "WorkBuddy 经 MCP 提交草稿"
	}
	if encoded, err := json.Marshal(note); err == nil && len(encoded) > brdNoteLimit {
		return mcp.DraftResult{}, fmt.Errorf("%w：保存说明过长", errTooLarge)
	}
	externalID := strings.TrimSpace(in.ExternalID)
	externalVersion := strings.TrimSpace(in.ExternalVersion)
	if (externalID == "") != (externalVersion == "") {
		return mcp.DraftResult{}, fmt.Errorf("%w：externalId 与 externalVersion 需要同时提供", errBadRequest)
	}
	actor := mcpActor(source, m.tokenID)
	projectName := m.projectName
	if projectName == "" {
		projectName = m.s.mcpProjectName(ctx, project)
	}
	brdPageURL := m.brdPageURL
	if brdPageURL == "" {
		brdPageURL = m.s.mcpBRDPageURL(project)
	}

	for range 8 {
		facts, err := m.s.sharedLog().Load(ctx, unitsLog)
		if err != nil {
			return mcp.DraftResult{}, err
		}
		cur, err := store.ProjectBRD(facts, project)
		if err != nil {
			return mcp.DraftResult{}, err
		}
		if externalID != "" {
			if prev, same := submittedVersion(cur, externalID, externalVersion); same {
				msg := fmt.Sprintf("已是最新：外部文档 %s 版本 %s 已落为 %s，本次未新增",
					externalID, externalVersion, prev.V)
				if projectName != "" {
					msg = fmt.Sprintf("已是最新：项目「%s」的外部文档 %s 版本 %s 已落为 %s，本次未新增",
						projectName, externalID, externalVersion, prev.V)
				}
				return mcp.DraftResult{
					Project: project, ProjectName: projectName, V: prev.V, Unchanged: true,
					Source: brdSourceOf(prev), External: externalRefOf(prev.External),
					TemplateCheck: draftTemplateSummaryOf(prev.Text, prev.V),
					BRDPageURL:    brdPageURL,
					Message:       msg,
				}, nil
			}
		}
		version := nextBRDVersion(cur)
		var external *store.BRDExternal
		if externalID != "" {
			external = &store.BRDExternal{ConnectorID: mcpExternalSource, ID: externalID,
				Version: externalVersion, ReadAt: nowStamp()}
		}
		at := nowStamp()
		payload := newBRDSavedPayload(project, version, at, actor, domain.StDraft, brdDraft{
			Text: in.Text, Note: note, Source: source, External: external,
		})
		_, err = m.s.sharedLog().Append(ctx, unitsLog, store.FactBRDSaved, actor, payload,
			store.AppendCondition{AfterSeq: len(facts)})
		if errors.Is(err, store.ErrSnapshotChanged) {
			continue
		}
		if err != nil {
			return mcp.DraftResult{}, err
		}
		m.s.publish(unitsLog, store.FactBRDSaved, map[string]any{"proj": project, "v": version, "source": source})
		msg := fmt.Sprintf("已新增草稿 %s（未确认；确认请在锦程页面完成）", version)
		if projectName != "" {
			msg = fmt.Sprintf("已为项目「%s」新增草稿 %s（未确认；确认请在锦程页面完成）", projectName, version)
		}
		return mcp.DraftResult{
			Project: project, ProjectName: projectName, V: version, Unchanged: false, Source: source,
			External:      externalRefOf(external),
			TemplateCheck: draftTemplateSummaryOf(in.Text, version),
			BRDPageURL:    brdPageURL,
			Message:       msg,
		}, nil
	}
	return mcp.DraftResult{}, store.ErrAppendBusy
}

func draftTemplateSummaryOf(text, file string) *mcp.DraftTemplateSummary {
	rep := domain.AnalyzeBRDTemplate(text, domain.BRDParseOptions{File: strings.TrimSpace(file)})
	return &mcp.DraftTemplateSummary{
		Ready:      rep.Ready,
		Complete:   rep.Complete,
		PBCLocked:  rep.PBCLocked,
		IssueCount: len(rep.Issues),
		Summary:    rep.Summary,
		Counts: mcp.DraftTemplateCounts{
			Requirements:    rep.Counts.Requirements,
			Actors:          rep.Counts.Actors,
			ExternalSystems: rep.Counts.ExternalSystems,
			PBCBoundaries:   rep.Counts.PBCBoundaries,
			Scenarios:       rep.Counts.Scenarios,
			BusinessRules:   rep.Counts.BusinessRules,
			OpenQuestions:   rep.Counts.OpenQuestions,
		},
		MissingRequired:    rep.MissingRequired,
		MissingRecommended: rep.MissingRecommended,
	}
}

// GetBRDTemplate 只读返回锦程标准 BRD 模板与章节规范（复用 domain 单一来源，不写账本）。
func (m *mcpBRDService) GetBRDTemplate(_ context.Context, projectName string) (mcp.TemplateDoc, error) {
	specs := domain.BRDStandardTemplateSections()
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
		Version:  domain.BRDStandardTemplateVersion,
		Filename: domain.BRDStandardTemplateFilename,
		Markdown: domain.BRDStandardTemplateMarkdown(projectName),
		Sections: sections,
	}, nil
}

// CheckBRDTemplate 按标准模板执行纯只读确定性解析检查（不写账本）。
// 复用与 BRD 保存/上传一致的 UTF-8、NUL 字节、非空与 1 MiB 硬限制。
func (m *mcpBRDService) CheckBRDTemplate(_ context.Context, text, file string) (any, error) {
	if !utf8.ValidString(text) || strings.IndexByte(text, 0) >= 0 {
		return nil, fmt.Errorf("%w：BRD 必须是合法 UTF-8 Markdown 文本且不能包含 NUL 字节", errBadRequest)
	}
	if err := validateBRDText(text); err != nil {
		return nil, err
	}
	return domain.AnalyzeBRDTemplate(text, domain.BRDParseOptions{File: strings.TrimSpace(file)}), nil
}

// mcpExternalSource 是 MCP 提交落进 BRDExternal.ConnectorID 的来源标记。
// 它只回答「这份外部出处是哪条通道写的」，与连接器 id 共用同一个字段，
// 但不会与任何连接器 id 冲突（连接器 id 以 cx 开头）。
const mcpExternalSource = "mcp"

// submittedVersion 找同一外部 id + 同一外部版本已经落过的那一版（幂等键）。
func submittedVersion(cur *store.BRDView, externalID, externalVersion string) (store.BRDVersion, bool) {
	for i := len(cur.Vers) - 1; i >= 0; i-- {
		v := cur.Vers[i]
		if v.External == nil {
			continue
		}
		if v.External.ConnectorID == mcpExternalSource && v.External.ID == externalID &&
			v.External.Version == externalVersion {
			return v, true
		}
	}
	return store.BRDVersion{}, false
}

func externalRefOf(e *store.BRDExternal) *mcp.ExternalRef {
	if e == nil {
		return nil
	}
	return &mcp.ExternalRef{Source: e.ConnectorID, ID: e.ID, Version: e.Version, ReadAt: e.ReadAt}
}

// brdSourceOf 补出这一版的来源：老账本没有 source 字段时按旧口径回落
// （有 file 是「手动上传」，没有是「手动编辑」），与 brdDraft 的判断同一处口径。
func brdSourceOf(v store.BRDVersion) string {
	if v.Source != "" {
		return v.Source
	}
	if v.File != "" {
		return domain.SourceManualUpload
	}
	return domain.SourceManual
}

func brdWords(text string) int { return len([]rune(text)) }

// ---------- 令牌管理（配置页动作） ----------

// mcpTokenConfigRole 判「平台配置」：签名会话 + ActConfig + SA，与连接器登记同一口径。
func mcpTokenConfigRole(c reqCtx) error { return connectorConfigRole(c) }

// mcpTokenReadRole 判读列表：与连接器读列表一致，PA / SA 可读。
func mcpTokenReadRole(c reqCtx) error { return connectorReadRole(c) }

// mcpTokenRow 是给页面的令牌行：只有掩码，没有摘要与明文。
func mcpTokenRow(t store.MCPToken) map[string]any {
	return map[string]any{
		"id": t.ID, "proj": t.Proj, "mask": t.Mask, "by": t.By, "at": t.At,
		"revoked": t.Revoked, "revokedBy": t.RevokedBy, "revokedAt": t.RevokedAt,
	}
}

// mcpTokensRead 是 GET /api/integrations/mcp/tokens?proj=<项目>。
func (s *Server) mcpTokensRead(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := mcpTokenReadRole(c); err != nil {
		return err
	}
	project := strings.TrimSpace(r.URL.Query().Get("proj"))
	if project == "" {
		return fmt.Errorf("%w：请指定项目（proj）", errBadRequest)
	}
	view, err := s.loadMCPTokens(r.Context(), project)
	if err != nil {
		return err
	}
	rows := make([]map[string]any, 0, len(view.List))
	for _, t := range view.List {
		rows = append(rows, mcpTokenRow(t))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"project": project,
		"tokens":  rows,
		// 端点按部署的对外地址拼；未配 I3_PUBLIC_URL 时给空串，
		// 页面显示「未配置对外地址」并点名环境变量，不编一个地址出来。
		"endpoint":     s.mcpEndpoint(),
		"publicUrl":    s.PublicURL,
		"publicUrlEnv": "I3_PUBLIC_URL",
		"mcpPath":      s.MCPPath(),
		"mcpPathEnv":   "I3_MCP_PATH",
		"protocols":    mcp.SupportedProtocolVersions,
		"integration":  mcpIntegrationNote(),
		// 没有令牌时也给一段带占位符的片段：页面不用自己拼一份口径。
		"configExample": s.mcpConfigExample("Bearer <MCP 访问令牌>"),
	})
	return nil
}

// mcpEndpoint 是页面展示的服务端点：按部署的对外地址拼。
//
// PublicURL 没配时返回空串：拼一个 host 出来只会在客户机上得到一个连不上的地址，
// 比空着更糟。
func (s *Server) mcpEndpoint() string {
	base := strings.TrimRight(strings.TrimSpace(s.PublicURL), "/")
	if base == "" {
		return ""
	}
	return base + s.MCPPath()
}

// mcpConfigExample 给一段能直接粘进 WorkBuddy ~/.workbuddy/mcp.json（项目级/插件级为 .mcp.json）的片段。
func (s *Server) mcpConfigExample(authHeader string) string {
	endpoint := s.mcpEndpoint()
	if endpoint == "" {
		// 未配对外地址时连 scheme 都不给：给了 https:// 就会有人直接粘进 ~/.workbuddy/mcp.json，
		// 然后在客户机上得到一个连不上的端点。页面按「未配置对外地址」显示。
		endpoint = "<配置 I3_PUBLIC_URL 后的域名>" + s.MCPPath()
	}
	cfg := map[string]any{
		"mcpServers": map[string]any{
			"jincheng": map[string]any{
				"type": "http",
				"url":  endpoint,
				// WorkBuddy 5.12.3 / 5.13.2 运行时（hasStaticAuthorization / StreamableHTTPClientTransport）
				// 要求 mcp.json 的 headers 为普通键值对象；数组格式 [{name,value}] 会导致静态鉴权失效或报错。
				"headers": map[string]string{"Authorization": authHeader},
			},
		},
	}
	b, _ := json.MarshalIndent(cfg, "", "  ")
	return string(b)
}

func mcpIntegrationNote() string {
	return "WorkBuddy 主动连到锦程：客户机上的 WorkBuddy 用自定义连接器（HTTP MCP）出站访问锦程的 " +
		"MCP 端点（默认 /mcp），服务器不读客户机文件、不要求客户机开入向端口；需客户机与服务器网络可达。"
}

// mcpTokenInput 是生成 / 轮换的请求体。
type mcpTokenInput struct {
	Project string `json:"project"`
	// TokenID 只在轮换时给。轮换 = 同一把令牌换新值：旧的立即失效，页面上还是那一行。
	TokenID string `json:"tokenId"`
}

// mcpTokenIssue 是 POST /api/integrations/mcp/tokens：生成或轮换。
//
// 轮换的语义：同 id 上把新摘要写进反查格与指针格，再删旧摘要格；
// 旧令牌立刻失效（鉴权核对指针，不依赖删除是否成功）。
// 落一条 mcp.token.issued（同 id 的新掩码）——账本保留历史事实，投影只显示当前掩码。
func (s *Server) mcpTokenIssue(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := mcpTokenConfigRole(c); err != nil {
		return err
	}
	var in mcpTokenInput
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&in); err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	project := strings.TrimSpace(in.Project)
	if project == "" {
		return fmt.Errorf("%w：请指定项目（project）", errBadRequest)
	}
	if project != store.DefaultProject {
		if err := s.requireBRDProject(r.Context(), project); err != nil {
			return err
		}
	}
	view, err := s.loadMCPTokens(r.Context(), project)
	if err != nil {
		return err
	}
	tokenID := strings.TrimSpace(in.TokenID)
	rotating := tokenID != ""
	if rotating {
		existing, ok := view.MCPTokenByID(tokenID)
		if !ok {
			return fmt.Errorf("%w：令牌 %s 不存在，不能轮换", errBadRequest, tokenID)
		}
		if existing.Proj != project {
			return fmt.Errorf("%w：令牌 %s 属于项目 %s，不能给项目 %s 轮换",
				errBadRequest, tokenID, existing.Proj, project)
		}
		if existing.Revoked {
			return fmt.Errorf("%w：令牌 %s 已吊销，不能轮换；请新生成一把", errBadRequest, tokenID)
		}
	} else {
		tokenID = newMCPTokenID()
	}

	plain, err := newMCPToken()
	if err != nil {
		return err
	}
	digest := mcpDigest(plain)
	client, stateStore := s.Log.Client(), s.Log.StateStore()

	// 先写反查格与指针格，再落账本事实：反过来会有一段「账本说发了、令牌却验不过」的窗口。
	oldPointerRaw, _, err := client.GetState(r.Context(), stateStore, s.mcpPointerKey(tokenID))
	if err != nil {
		return err
	}
	if _, err := client.SetState(r.Context(), stateStore, s.mcpDigestKey(digest),
		mcpDigestRecord{ID: tokenID, Proj: project}, ""); err != nil {
		return err
	}
	if _, err := client.SetState(r.Context(), stateStore, s.mcpPointerKey(tokenID),
		mcpPointerRecord{Digest: hex.EncodeToString(digest[:]), Proj: project}, ""); err != nil {
		return err
	}
	if len(oldPointerRaw) > 0 {
		var old mcpPointerRecord
		if json.Unmarshal(oldPointerRaw, &old) == nil && old.Digest != "" &&
			!strings.EqualFold(old.Digest, hex.EncodeToString(digest[:])) {
			// 删旧反查格是清理；即使失败，鉴权的指针核对也让旧令牌失效。
			_ = client.DeleteState(r.Context(), stateStore, s.Log.Ledger(mcpTokenDigestKeyPrefix+strings.ToLower(old.Digest)))
		}
	}

	rec := store.MCPToken{ID: tokenID, Proj: project, Mask: gitcred.Mask(plain),
		By: c.Role.String(), At: nowStamp()}
	if _, err := s.Log.Append(r.Context(), integrationsLog,
		store.FactMCPTokenIssued, c.Role.String(), rec); err != nil {
		return err
	}
	s.publish(integrationsLog, store.FactMCPTokenIssued,
		map[string]any{"id": tokenID, "proj": project, "rotated": rotating})
	// 明文只在这一个响应里出现一次。轮换时页面拿到的是新的那把，旧掩码留在账本里。
	writeJSON(w, http.StatusCreated, map[string]any{
		"id": tokenID, "proj": project, "mask": rec.Mask, "token": plain, "rotated": rotating,
		"endpoint":      s.mcpEndpoint(),
		"configExample": s.mcpConfigExample("Bearer " + plain),
	})
	return nil
}

// mcpTokenRevoke 是 DELETE /api/integrations/mcp/tokens/{id}?proj=<项目>。
//
// 吊销先落账本事实再删索引格：事实是权威，删格只是清理。
// 已在账本里吊销过的重复调用直接返回当前状态（幂等），不重复落账。
func (s *Server) mcpTokenRevoke(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := mcpTokenConfigRole(c); err != nil {
		return err
	}
	id := strings.TrimSpace(r.PathValue("id"))
	project := strings.TrimSpace(r.URL.Query().Get("proj"))
	view, err := s.loadMCPTokens(r.Context(), project)
	if err != nil {
		return err
	}
	row, ok := view.MCPTokenByID(id)
	if !ok || (project != "" && row.Proj != project) {
		return fmt.Errorf("%w：令牌 %s 不存在", errNotFound, id)
	}
	if row.Revoked {
		writeJSON(w, http.StatusOK, mcpTokenRow(row))
		return nil
	}
	payload := struct {
		ID        string `json:"id"`
		RevokedBy string `json:"revokedBy"`
		RevokedAt string `json:"revokedAt"`
	}{ID: id, RevokedBy: c.Role.String(), RevokedAt: nowStamp()}
	if _, err := s.Log.Append(r.Context(), integrationsLog,
		store.FactMCPTokenRevoked, c.Role.String(), payload); err != nil {
		return err
	}
	// 账本先落，删格尽力而为：鉴权以账本吊销状态为准，删不干净也不会让旧令牌复活。
	client, stateStore := s.Log.Client(), s.Log.StateStore()
	rawPointer, _, err := client.GetState(r.Context(), stateStore, s.mcpPointerKey(id))
	if err == nil && len(rawPointer) > 0 {
		var pointer mcpPointerRecord
		if json.Unmarshal(rawPointer, &pointer) == nil && pointer.Digest != "" {
			_ = client.DeleteState(r.Context(), stateStore, s.Log.Ledger(mcpTokenDigestKeyPrefix+strings.ToLower(pointer.Digest)))
		}
	}
	_ = client.DeleteState(r.Context(), stateStore, s.mcpPointerKey(id))
	s.publish(integrationsLog, store.FactMCPTokenRevoked, map[string]any{"id": id, "proj": row.Proj})
	row.Revoked = true
	row.RevokedBy = payload.RevokedBy
	row.RevokedAt = payload.RevokedAt
	writeJSON(w, http.StatusOK, mcpTokenRow(row))
	return nil
}