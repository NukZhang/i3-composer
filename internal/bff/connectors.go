package bff

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/zhangkun/i3-composer/internal/connector"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/gitcred"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 通用连接器登记与 WorkBuddy 拉取（Gitee #IL2RJ7）。
//
// 三件事在这里收口：
//
//  1. 登记只落元数据 + 凭据引用。凭据复用 internal/gitcred 的 AES-GCM 状态存储
//     （provider=connector），账本事实里只有 id 与掩码，写入接口也不回显明文。
//  2. 登记/编辑/停用/测试是平台配置：要求签名会话、ActConfig 与 SA 角色。
//     越权在追加事实之前拒绝——403 且账本不增一条（宪法 V）。
//  3. WorkBuddy 拉取不是「WorkBuddy 专属实现」：它调 internal/connector 定义的
//     最小 HTTP 契约，WorkBuddy 只是一个 profile。真实 WorkBuddy 未联调，
//     接口回执与页面都按这份口径写「未接入真实服务」，不假装接通。

// connectorHTTPClient 可在测试里替换，用来打 httptest 假服务；生产为 nil。
var connectorHTTPClient *http.Client

const connectorNoteLimit = 512

type connectorInput struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Type         string   `json:"type"`
	BaseURL      string   `json:"baseUrl"`
	Token        string   `json:"token"`
	CredentialID string   `json:"credentialId"`
	Capabilities []string `json:"capabilities"`
	PullPath     string   `json:"pullPath"`
	TestPath     string   `json:"testPath"`
}

type connectorContract struct {
	// Pull 是代码常量里的契约：路径模板、请求头、返回字段。
	Pull struct {
		Method       string   `json:"method"`
		PathTemplate string   `json:"pathTemplate"`
		PathEnv      string   `json:"pathEnv"`
		AuthHeader   string   `json:"authHeader"`
		Fields       []string `json:"fields"`
		Required     []string `json:"required"`
		Limit        int      `json:"limitBytes"`
	} `json:"pull"`
	// Integration 说明这份能力到底接到哪一步：verified 恒为 false，
	// 因为没有任何一个真实外部系统与本实现联调过。
	Integration struct {
		Verified bool   `json:"verified"`
		Note     string `json:"note"`
	} `json:"integration"`
	// Capabilities 是每个能力的接入状态（已实现/未接入）。
	Capabilities []connectorCapability `json:"capabilities"`
}

type connectorCapability struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Status string `json:"status"` // implemented | unavailable
	Note   string `json:"note"`
}

func connectorContractView(typ string) connectorContract {
	var c connectorContract
	c.Pull.Method = http.MethodGet
	c.Pull.PathTemplate = connector.DefaultPullPath
	c.Pull.PathEnv = connector.EnvPullPath
	c.Pull.AuthHeader = "Authorization: Bearer <凭据>"
	c.Pull.Fields = []string{"id", "version", "updatedAt", "markdown"}
	c.Pull.Required = []string{"id", "version", "markdown"}
	c.Pull.Limit = connector.DocumentLimit
	c.Integration.Verified = false
	// WorkBuddy 与通用 HTTP 各说各的缺什么；两者都没有真实联调证据。
	if typ == connector.TypeWorkBuddy {
		c.Integration.Note = connector.WorkBuddyContractNote
	} else {
		c.Integration.Note = connector.GenericContractNote
	}
	c.Capabilities = connectorCapabilities()
	return c
}

// connectorCapabilities 是能力清单的唯一一份：接口回执与页面都读它。
// 只声明、不假装：brd.read 已实现（通用 HTTP 契约），另外两项没有调用入口。
func connectorCapabilities() []connectorCapability {
	return []connectorCapability{
		{ID: connector.CapabilityBRDRead, Label: "拉取 BRD", Status: "implemented",
			Note: "按最小 HTTP 契约拉取，落成 BRD 新草稿版本；未与真实外部系统联调"},
		{ID: connector.CapabilityIssuesRead, Label: "拉取需求", Status: "unavailable",
			Note: "未接入：没有外部需求读取的契约与凭据"},
		{ID: connector.CapabilityStatusWrite, Label: "回写状态", Status: "unavailable",
			Note: "未接入：回写会改外部系统状态，需先定契约与授权边界"},
	}
}

func (s *Server) loadConnectors(ctx context.Context) (*store.ConnectorsView, error) {
	facts, err := s.Log.Load(ctx, integrationsLog)
	if err != nil {
		return nil, err
	}
	return store.ProjectConnectors(facts)
}

// connectorConfigRole 判定「平台配置」类动作：签名会话 + ActConfig + SA。
//
// 为什么还要单独判角色：演示期间四个角色共用工作台操作权限，但连接器登记
// 会把凭据交给一个外部地址，这属于平台级配置，本单按 issue 明确限 SA。
func connectorConfigRole(c reqCtx) error {
	if err := c.require(ActConfig); err != nil {
		return err
	}
	if c.Role != RoleSA {
		return ErrForbidden
	}
	return nil
}

// connectorReadRole 是读列表：PA 与 SA 可读（PA 在建项目时要选数据源）。
// 其它角色看不到登记，页面据此显示「只对 PA / SA 开放」而不是空列表。
func connectorReadRole(c reqCtx) error {
	if err := c.requireSigned(); err != nil {
		return err
	}
	if c.Role != RolePA && c.Role != RoleSA {
		return ErrForbidden
	}
	return nil
}

func connectorBody(w http.ResponseWriter, r *http.Request) (connectorInput, error) {
	var in connectorInput
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in); err != nil {
		return in, fmt.Errorf("%w：%v", errBadRequest, err)
	}
	return in, nil
}

// normalizeConnectorInput 只做格式校验，不碰网络、不写账本。
func normalizeConnectorInput(in connectorInput) (connectorInput, error) {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || len([]rune(in.Name)) > 40 {
		return in, fmt.Errorf("%w：连接器名称必填且不超过 40 字", errBadRequest)
	}
	typ, err := connector.NormalizeType(in.Type)
	if err != nil {
		return in, fmt.Errorf("%w：%v", errBadRequest, err)
	}
	in.Type = typ
	in.BaseURL = strings.TrimRight(strings.TrimSpace(in.BaseURL), "/")
	if in.BaseURL == "" {
		return in, fmt.Errorf("%w：请填写 Base URL", errBadRequest)
	}
	// 只允许 http(s)：这个地址会被服务端真发请求，别的 scheme 没有意义。
	if !strings.HasPrefix(in.BaseURL, "http://") && !strings.HasPrefix(in.BaseURL, "https://") {
		return in, fmt.Errorf("%w：Base URL 必须是 http(s) 地址", errBadRequest)
	}
	caps, err := connector.NormalizeCapabilities(in.Capabilities)
	if err != nil {
		return in, fmt.Errorf("%w：%v", errBadRequest, err)
	}
	in.Capabilities = caps
	in.PullPath = strings.TrimSpace(in.PullPath)
	in.TestPath = strings.TrimSpace(in.TestPath)
	for _, p := range []struct{ name, value string }{{"拉取路径", in.PullPath}, {"探测路径", in.TestPath}} {
		if p.value != "" && !strings.HasPrefix(p.value, "/") {
			return in, fmt.Errorf("%w：%s 必须以 / 开头", errBadRequest, p.name)
		}
	}
	// 声明了拉取 BRD 就必须有一个能放文档标识的路径：没有 {id} 的模板
	// 会让「拉哪一份」变成空话，而接口里 documentId 看起来仍然有效。
	if slicesContains(caps, connector.CapabilityBRDRead) {
		path := connector.DefaultPullPath
		if in.PullPath != "" {
			path = in.PullPath
		}
		if !strings.Contains(path, "{id}") {
			return in, fmt.Errorf("%w：拉取路径必须包含 {id} 占位符", errBadRequest)
		}
	}
	if len([]rune(strings.TrimSpace(in.Token))) > connectorNoteLimit {
		return in, fmt.Errorf("%w：凭据过长", errBadRequest)
	}
	return in, nil
}

func slicesContains(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

// saveConnectorCredential 把明文 token 加密存进状态存储，返回凭据 id 与掩码。
// 账本只拿这两个值；明文在函数返回后不再离开这块内存。
func (s *Server) saveConnectorCredential(ctx context.Context, id, token string) (string, string, error) {
	cs, err := s.gitCredentialStore()
	if err != nil {
		return "", "", err
	}
	if id == "" {
		id = newID("cn")
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return id, "", nil
	}
	if err := cs.Save(ctx, id, gitcred.ProviderConnector, "", token); err != nil {
		return "", "", err
	}
	return id, gitcred.Mask(token), nil
}

func (s *Server) connectorRead(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := connectorReadRole(c); err != nil {
		return err
	}
	v, err := s.loadConnectors(r.Context())
	if err != nil {
		return err
	}
	rows := make([]map[string]any, 0, len(v.List))
	for _, row := range v.List {
		rows = append(rows, connectorRowJSON(row))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"connectors": rows,
		// 没有登记任何连接器时也带回契约，页面不需要自己硬编码一份口径。
		"contract": connectorContractView(""),
		"workbuddy": map[string]any{
			"integrated": false,
			"note":       connector.WorkBuddyContractNote,
		},
	})
	return nil
}

// connectorRowJSON 是列表/回执里的一行：登记字段 + 健康状态 + 是否接入真实服务。
//
// 明文凭据不在任何字段里；掩码只用来辨认「是哪一把凭据」。
func connectorRowJSON(row store.ConnectorRow) map[string]any {
	out := map[string]any{
		"id": row.ID, "name": row.Name, "type": row.Type, "baseUrl": row.BaseURL,
		"credentialId": row.CredentialID, "credentialMask": row.CredentialMask,
		"capabilities": row.Capabilities, "disabled": row.Disabled,
		"by": row.By, "at": row.At,
		"health": row.Health,
		// 每个已登记连接器都明确「未与真实服务联调」：一条登记本身不是接通证据。
		"integration": map[string]any{"verified": false, "note": connectorContractView(row.Type).Integration.Note},
	}
	if row.PullPath != "" {
		out["pullPath"] = row.PullPath
	}
	if row.TestPath != "" {
		out["testPath"] = row.TestPath
	}
	return out
}

// registerConnector 是 POST /api/integrations/connectors。
func (s *Server) registerConnector(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := connectorConfigRole(c); err != nil {
		return err
	}
	in, err := connectorBody(w, r)
	if err != nil {
		return err
	}
	if strings.TrimSpace(in.ID) != "" {
		return fmt.Errorf("%w：新增连接器不能带 id", errBadRequest)
	}
	in, err = normalizeConnectorInput(in)
	if err != nil {
		return err
	}
	view, err := s.loadConnectors(r.Context())
	if err != nil {
		return err
	}
	for _, row := range view.List {
		if row.Name == in.Name {
			return fmt.Errorf("%w：连接器名称「%s」已存在", errBadRequest, in.Name)
		}
	}
	// 先加密落密文，再落账本事实：密文写失败时账本里不能出现一条指向不存在凭据的登记。
	var credID, mask string
	if strings.TrimSpace(in.Token) != "" {
		credID, mask, err = s.saveConnectorCredential(r.Context(), "", in.Token)
		if err != nil {
			return s.connectorCredentialError(w, err)
		}
	} else if strings.TrimSpace(in.CredentialID) != "" {
		return fmt.Errorf("%w：引用的凭据必须同时给出 token（凭据只在登记时写入）", errBadRequest)
	}
	rec := store.Connector{
		ID: newID("cx"), Name: in.Name, Type: in.Type, BaseURL: in.BaseURL,
		CredentialID: credID, CredentialMask: mask, Capabilities: in.Capabilities,
		PullPath: in.PullPath, TestPath: in.TestPath,
		By: c.Role.String(), At: nowStamp(),
	}
	if _, err := s.Log.Append(r.Context(), integrationsLog, store.FactConnectorRegistered, c.Role.String(), rec); err != nil {
		return err
	}
	s.publish(integrationsLog, store.FactConnectorRegistered, map[string]any{"id": rec.ID, "name": rec.Name, "type": rec.Type})
	writeJSON(w, http.StatusCreated, connectorRowJSON(store.ConnectorRow{Connector: rec}))
	return nil
}

// connectorCredentialError 把「没配加密密钥」翻成可操作的提示，而不是 500。
func (s *Server) connectorCredentialError(w http.ResponseWriter, err error) error {
	if errors.Is(err, gitcred.ErrNoKey) {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return nil
	}
	return err
}

// updateConnector 是 PUT /api/integrations/connectors/{id}。
//
// 只改登记字段。Token 为空表示「沿用原凭据」——页面不回显明文，人看不到旧 token，
// 也就没法把它再填一遍；要求重填会把「改个名字」变成「换一把凭据」。
func (s *Server) updateConnector(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := connectorConfigRole(c); err != nil {
		return err
	}
	id := r.PathValue("id")
	in, err := connectorBody(w, r)
	if err != nil {
		return err
	}
	if in.ID != "" && in.ID != id {
		return fmt.Errorf("%w：路径与请求体的连接器 id 不一致", errBadRequest)
	}
	in.ID = id
	in, err = normalizeConnectorInput(in)
	if err != nil {
		return err
	}
	view, err := s.loadConnectors(r.Context())
	if err != nil {
		return err
	}
	old, ok := view.ConnectorByID(id)
	if !ok {
		return fmt.Errorf("%w：连接器 %s 不存在", errNotFound, id)
	}
	if old.Disabled {
		return fmt.Errorf("%w：连接器 %s 已停用，不能编辑", errBadRequest, id)
	}
	for _, row := range view.List {
		if row.ID != id && row.Name == in.Name {
			return fmt.Errorf("%w：连接器名称「%s」已存在", errBadRequest, in.Name)
		}
	}
	credID, mask := old.CredentialID, old.CredentialMask
	if strings.TrimSpace(in.Token) != "" {
		// 轮换沿用同一个凭据 id：账本事实引用它，换 id 会让历史登记指空。
		credID, mask, err = s.saveConnectorCredential(r.Context(), old.CredentialID, in.Token)
		if err != nil {
			return s.connectorCredentialError(w, err)
		}
	}
	rec := store.Connector{
		ID: id, Name: in.Name, Type: in.Type, BaseURL: in.BaseURL,
		CredentialID: credID, CredentialMask: mask, Capabilities: in.Capabilities,
		PullPath: in.PullPath, TestPath: in.TestPath,
		By: c.Role.String(), At: nowStamp(),
	}
	if _, err := s.Log.Append(r.Context(), integrationsLog, store.FactConnectorUpdated, c.Role.String(), rec); err != nil {
		return err
	}
	s.publish(integrationsLog, store.FactConnectorUpdated, map[string]any{"id": id})
	row := store.ConnectorRow{Connector: rec, Health: old.Health}
	writeJSON(w, http.StatusOK, connectorRowJSON(row))
	return nil
}

// disableConnector 是 POST /api/integrations/connectors/{id}/disable。
func (s *Server) disableConnector(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := connectorConfigRole(c); err != nil {
		return err
	}
	id := r.PathValue("id")
	view, err := s.loadConnectors(r.Context())
	if err != nil {
		return err
	}
	row, ok := view.ConnectorByID(id)
	if !ok {
		return fmt.Errorf("%w：连接器 %s 不存在", errNotFound, id)
	}
	if row.Disabled {
		writeJSON(w, http.StatusOK, connectorRowJSON(row))
		return nil
	}
	if _, err := s.Log.Append(r.Context(), integrationsLog, store.FactConnectorDisabled, c.Role.String(),
		map[string]string{"id": id, "by": c.Role.String(), "at": nowStamp()}); err != nil {
		return err
	}
	s.publish(integrationsLog, store.FactConnectorDisabled, map[string]any{"id": id})
	row.Disabled = true
	writeJSON(w, http.StatusOK, connectorRowJSON(row))
	return nil
}

// testConnector 是 POST /api/integrations/connectors/{id}/test。
//
// 真发一次请求，把结果落成 connector.tested：成功与失败都记，
// 页面读回执里的 detail 原文判断「哪一步不通」。
// 失败本身不是接口错误（HTTP 200 + ok:false）：它是一次成功的「检查」。
func (s *Server) testConnector(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := connectorConfigRole(c); err != nil {
		return err
	}
	id := r.PathValue("id")
	view, err := s.loadConnectors(r.Context())
	if err != nil {
		return err
	}
	row, ok := view.ConnectorByID(id)
	if !ok {
		return fmt.Errorf("%w：连接器 %s 不存在", errNotFound, id)
	}
	if row.Disabled {
		return fmt.Errorf("%w：连接器 %s 已停用，不能再测试", errBadRequest, id)
	}
	cli, err := s.connectorClient(r.Context(), row.Connector)
	if err != nil {
		return err
	}
	checkErr := cli.Check(r.Context())
	test := store.ConnectorTest{ID: id, OK: checkErr == nil, At: nowStamp(), By: c.Role.String(), Path: cli.TestPathHint()}
	if checkErr != nil {
		test.Error = checkErr.Error()
	}
	if _, err := s.Log.Append(r.Context(), integrationsLog, store.FactConnectorTested, c.Role.String(), test); err != nil {
		return err
	}
	s.publish(integrationsLog, store.FactConnectorTested, map[string]any{"id": id, "ok": test.OK})
	writeJSON(w, http.StatusOK, map[string]any{
		"id": id, "ok": test.OK, "error": test.Error, "at": test.At, "path": test.Path,
	})
	return nil
}

// connectorClient 用登记里的地址、路径覆盖与加密凭据造一个调用上下文。
// 凭据在这里解密，只活在本次请求里，不出现在任何回执或账本中。
func (s *Server) connectorClient(ctx context.Context, rec store.Connector) (connector.Client, error) {
	cli := connector.Client{
		HTTP: connectorHTTPClient, BaseURL: rec.BaseURL, PullPath: rec.PullPath, TestPath: rec.TestPath,
	}
	if rec.CredentialID == "" {
		return cli, nil
	}
	cs, err := s.gitCredentialStore()
	if err != nil {
		return cli, err
	}
	sec, err := cs.Load(ctx, rec.CredentialID)
	if errors.Is(err, gitcred.ErrNotFound) {
		return cli, fmt.Errorf("%w：连接器 %s 的凭据密文不存在，请重新登记凭据", errBadRequest, rec.ID)
	}
	if err != nil {
		return cli, err
	}
	cli.Token = sec.Token
	return cli, nil
}

// brdPull 是 POST /api/projects/{id}/brd/pull：从已登记的连接器拉一份文档，
// 落成这个项目 BRD 的新草稿版本（Gitee #IL2RJ7）。
//
// 它只做两件外部的事：读一次外部文档、写一条 brd.saved。不做后台轮询，
// 不在保存时静默覆盖，也不在失败时落占位内容。
func (s *Server) brdPull(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	project := r.PathValue("id")
	if queryProject := r.URL.Query().Get("proj"); queryProject != "" && queryProject != project {
		return fmt.Errorf("%w：BRD 拉取的项目必须与路径一致", errBadRequest)
	}
	if err := connectorReadRole(c); err != nil {
		return err
	}
	if project != store.DefaultProject {
		if err := s.requireBRDProject(r.Context(), project); err != nil {
			return err
		}
	}
	var in struct {
		ConnectorID string `json:"connectorId"`
		DocumentID  string `json:"documentId"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in); err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	in.ConnectorID = strings.TrimSpace(in.ConnectorID)
	in.DocumentID = strings.TrimSpace(in.DocumentID)
	if in.ConnectorID == "" || in.DocumentID == "" {
		return fmt.Errorf("%w：请选择连接器并填写外部文档标识", errBadRequest)
	}
	view, err := s.loadConnectors(r.Context())
	if err != nil {
		return err
	}
	row, ok := view.ConnectorByID(in.ConnectorID)
	if !ok {
		return fmt.Errorf("%w：连接器 %s 不存在", errNotFound, in.ConnectorID)
	}
	if row.Disabled {
		return fmt.Errorf("%w：连接器 %s 已停用，不能拉取", errBadRequest, in.ConnectorID)
	}
	if !slicesContains(row.Capabilities, connector.CapabilityBRDRead) {
		return fmt.Errorf("%w：连接器 %s 没有登记「拉取 BRD」能力", errBadRequest, in.ConnectorID)
	}
	cli, err := s.connectorClient(r.Context(), row.Connector)
	if err != nil {
		return err
	}
	doc, err := cli.Fetch(r.Context(), in.DocumentID)
	if err != nil {
		// 失败逐项回显原因原文（401/403/404/超时/非 UTF-8/空内容），
		// 并且不落任何 BRD 事实：一次没成功的拉取不是一版 BRD。
		kind := connector.KindStatus
		var fe *connector.Error
		if errors.As(err, &fe) {
			kind = fe.Kind
		}
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"error": err.Error(), "kind": kind, "connectorId": row.ID, "documentId": in.DocumentID,
		})
		return nil
	}
	source := domain.SourceConnectorPull
	if row.Type == connector.TypeWorkBuddy {
		source = domain.SourceWorkBuddy
	}
	return s.writePulledBRD(w, r, project, c.Role, row.ID, doc, source)
}

// writePulledBRD 把外部文档落成一版草稿，并处理幂等与冲突。
//
// 幂等键是「外部文档 id + 外部版本号」：同一对出现过的版本不生成第二版，
// 回执说「已是最新，未新增」。外部版本变了就新增一版。本地已有比这份外部内容
// 更新的草稿时不覆盖——回执点名当前本地版本，由人决定是否先保存/确认再拉。
func (s *Server) writePulledBRD(w http.ResponseWriter, r *http.Request, project string, role Role,
	connectorID string, doc connector.Document, source string) error {
	readAt := nowStamp()
	for range 8 {
		facts, err := s.sharedLog().Load(r.Context(), unitsLog)
		if err != nil {
			return err
		}
		cur, err := store.ProjectBRD(facts, project)
		if err != nil {
			return err
		}
		if prev, same := pulledVersion(cur, connectorID, doc); same {
			writeJSON(w, http.StatusOK, map[string]any{
				"unchanged": true, "v": prev.V, "proj": project, "source": prev.Source,
				"external": prev.External, "message": "已是最新，未新增",
			})
			return nil
		}
		// 冲突：本地最新草稿比这次拉取更新（外部版本没变，或本地已经有同源更新的版本）。
		// 只在「本地有草稿且它的外部版本不比这次旧」时提示；本单不静默覆盖。
		if latest := cur.Latest(); latest != nil && latest.St == domain.StDraft && latest.External != nil &&
			latest.External.ID == doc.ID && compareExternalVersion(latest.External.Version, doc.Version) > 0 {
			writeJSON(w, http.StatusConflict, map[string]any{
				"error":         fmt.Sprintf("本地草稿 %s 已基于更新的外部版本 %s，本次拉取是 %s；请刷新后再决定", latest.V, latest.External.Version, doc.Version),
				"conflict":      true,
				"localVersion":  latest.V,
				"localExternal": latest.External,
				"external":      store.BRDExternal{ConnectorID: connectorID, ID: doc.ID, Version: doc.Version, UpdatedAt: doc.UpdatedAt, ReadAt: readAt},
			})
			return nil
		}
		version := nextBRDVersion(cur)
		external := &store.BRDExternal{ConnectorID: connectorID, ID: doc.ID, Version: doc.Version,
			UpdatedAt: doc.UpdatedAt, ReadAt: readAt}
		payload := struct {
			Proj string `json:"proj"`
			V    string `json:"v"`
			At   string `json:"at"`
			By   string `json:"by"`
			St   string `json:"st"`
			brdDraft
		}{
			Proj: project, V: version, At: readAt, By: role.String(), St: domain.StDraft,
			brdDraft: brdDraft{Text: doc.Markdown, Note: pullNote(source, doc), Source: source, External: external},
		}
		_, err = s.sharedLog().Append(r.Context(), unitsLog, store.FactBRDSaved, role.String(), payload,
			store.AppendCondition{AfterSeq: len(facts)})
		if errors.Is(err, store.ErrSnapshotChanged) {
			continue
		}
		if err != nil {
			return err
		}
		s.publish("units", "brd.saved", map[string]any{"v": version, "proj": project})
		writeJSON(w, http.StatusCreated, map[string]any{
			"unchanged": false, "v": version, "proj": project, "source": source, "external": external,
			"message": "已新增草稿 " + version,
		})
		return nil
	}
	return store.ErrAppendBusy
}

// pulledVersion 找「同一外部 id + 同一外部版本」已经落过的那一版。
func pulledVersion(cur *store.BRDView, connectorID string, doc connector.Document) (store.BRDVersion, bool) {
	for i := len(cur.Vers) - 1; i >= 0; i-- {
		v := cur.Vers[i]
		if v.External == nil {
			continue
		}
		// 连接器也参与匹配：同一个外部 id 经不同连接器指向的是不同来源，
		// 把 A 连接器拉过的版本当成 B 连接器的「已是最新」会让出处失真。
		if v.External.ConnectorID == connectorID && v.External.ID == doc.ID && v.External.Version == doc.Version {
			return v, true
		}
	}
	return store.BRDVersion{}, false
}

// compareExternalVersion 比较外部版本号。-1/0/1。
//
// 外部系统的版本号没有统一形状（数字、日期、语义化版本都有），所以：
//   - 两边都是纯数字按数值比；
//   - 形如 a.b.c 的分段版本按段比；
//   - 其它情况只判相等，返回 0（「判不了先后」），不猜大小。
func compareExternalVersion(a, b string) int {
	an, aok := parseVersionParts(a)
	bn, bok := parseVersionParts(b)
	if !aok || !bok {
		if a == b {
			return 0
		}
		return 0
	}
	for i := 0; i < len(an) && i < len(bn); i++ {
		if an[i] != bn[i] {
			if an[i] < bn[i] {
				return -1
			}
			return 1
		}
	}
	switch {
	case len(an) < len(bn):
		return -1
	case len(an) > len(bn):
		return 1
	}
	return 0
}

func parseVersionParts(raw string) ([]int, bool) {
	raw = strings.TrimPrefix(strings.TrimSpace(raw), "v")
	if raw == "" {
		return nil, false
	}
	parts := strings.Split(raw, ".")
	out := make([]int, 0, len(parts))
	for _, p := range parts {
		var n int
		if _, err := fmt.Sscanf(p, "%d", &n); err != nil || fmt.Sprintf("%d", n) != p {
			return nil, false
		}
		out = append(out, n)
	}
	return out, true
}

func pullNote(source string, doc connector.Document) string {
	note := "从" + source + "拉取 · 外部 " + doc.ID + " @" + doc.Version
	if strings.TrimSpace(doc.UpdatedAt) != "" {
		note += " · 更新于 " + doc.UpdatedAt
	} else {
		note += " · 外部未提供更新时间"
	}
	return note
}
