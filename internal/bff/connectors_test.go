package bff

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/connector"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 通用连接器 + WorkBuddy 拉取（Gitee #IL2RJ7）。
//
// 所有外部调用都打在 httptest 假服务上：没有一条用例去连真实 WorkBuddy
// （它的 MCP 代理需要自己的鉴权，仓库里没有凭据），所以这些用例证明的是
// 「契约与错误分类正确」，不是「与 WorkBuddy 联调成功」。

const connectorToken = "wb_secret_token_9f3a1c"

// fakeWorkBuddy 是一个按契约回答的假外部服务。
type fakeWorkBuddy struct {
	mu       sync.Mutex
	docs     map[string]connector.Document
	status   int           // 非 0 时所有请求回这个状态码
	rawBody  []byte        // 非空时文档接口原样返回它（用来造非法 JSON / 非 UTF-8）
	delay    time.Duration // 模拟超时
	authSeen []string
	paths    []string
	baseURL  string // httptest 服务地址，测试装配时写入
}

func newFakeWorkBuddy() *fakeWorkBuddy { return &fakeWorkBuddy{docs: map[string]connector.Document{}} }

func (f *fakeWorkBuddy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	status, raw, delay, docs := f.status, f.rawBody, f.delay, f.docs
	f.authSeen = append(f.authSeen, r.Header.Get("Authorization"))
	f.paths = append(f.paths, r.URL.Path)
	f.mu.Unlock()
	if delay > 0 {
		select {
		case <-time.After(delay):
		case <-r.Context().Done():
			return
		}
	}
	if status != 0 {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"message":"denied"}`))
		return
	}
	if r.URL.Path == "/" || r.URL.Path == "/healthz" {
		_, _ = w.Write([]byte(`ok`))
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/docs/")
	doc, ok := docs[id]
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message":"document not found"}`))
		return
	}
	if raw != nil {
		_, _ = w.Write(raw)
		return
	}
	_ = json.NewEncoder(w).Encode(doc)
}

func (f *fakeWorkBuddy) setDoc(d connector.Document) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.docs[d.ID] = d
}

func (f *fakeWorkBuddy) set(fn func(*fakeWorkBuddy)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

// withFakeConnector 把 BFF 的出站客户端换成假服务，测试结束恢复。
func withFakeConnector(t *testing.T) *fakeWorkBuddy {
	t.Helper()
	fake := newFakeWorkBuddy()
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	old := connectorHTTPClient
	connectorHTTPClient = srv.Client()
	t.Cleanup(func() { connectorHTTPClient = old })
	t.Setenv("I3_CONNECTOR_PULL_PATH", "")
	t.Setenv("I3_CONNECTOR_TEST_PATH", "")
	fake.baseURL = srv.URL
	return fake
}

func connectorFacts(t *testing.T, h *harness) []store.Fact {
	t.Helper()
	facts, err := h.st.Load(t.Context(), integrationsLog)
	if err != nil {
		t.Fatal(err)
	}
	return facts
}

func registerBody(name, baseURL, token string, caps ...string) string {
	if len(caps) == 0 {
		caps = []string{connector.CapabilityBRDRead}
	}
	b, _ := json.Marshal(map[string]any{
		"name": name, "type": connector.TypeWorkBuddy, "baseUrl": baseURL,
		"token": token, "capabilities": caps, "pullPath": "/docs/{id}", "testPath": "/healthz",
	})
	return string(b)
}

func registerConnectorForTest(t *testing.T, h *harness, name, baseURL string, token string) map[string]any {
	t.Helper()
	rec := archiveRequest(t, h.bff.Handler(), RoleSA, http.MethodPost, "/api/integrations/connectors",
		registerBody(name, baseURL, token))
	if rec.Code != http.StatusCreated {
		t.Fatalf("登记连接器 = %d %s", rec.Code, rec.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// TestConnectorLifecycleLedgerAndProjection 覆盖登记 / 编辑 / 停用 / 测试（成功与失败）
// 的落账与「从账本重放出来的投影」一致，并断言账本与回执里都没有 token 原文。
func TestConnectorLifecycleLedgerAndProjection(t *testing.T) {
	h := newHarness(t)
	setSecretKey(t)
	fake := withFakeConnector(t)

	created := registerConnectorForTest(t, h, "WorkBuddy 研发", fake.baseURL, connectorToken)
	id, _ := created["id"].(string)
	if id == "" {
		t.Fatalf("登记回执缺 id：%v", created)
	}
	if created["credentialMask"] != "wb_s****3a1c" {
		t.Fatalf("掩码应只露头尾：%v", created["credentialMask"])
	}
	if strings.Contains(connectorJSON(t, created), connectorToken) {
		t.Fatal("登记回执不得回显 token")
	}
	if integration, _ := created["integration"].(map[string]any); integration == nil || integration["verified"] != false {
		t.Fatalf("登记回执必须写明未与真实服务联调：%v", created["integration"])
	}

	// 列表：PA 可读，且同样不出现明文。
	rec := archiveRequest(t, h.bff.Handler(), RolePA, http.MethodGet, "/api/integrations/connectors", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("PA 读连接器 = %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), connectorToken) {
		t.Fatal("列表回执不得回显 token")
	}
	var listed struct {
		Connectors []map[string]any  `json:"connectors"`
		Contract   connectorContract `json:"contract"`
		Workbuddy  map[string]any    `json:"workbuddy"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Connectors) != 1 || listed.Connectors[0]["id"] != id {
		t.Fatalf("列表 = %v", listed.Connectors)
	}
	if listed.Contract.Integration.Verified || listed.Contract.Integration.Note == "" {
		t.Fatalf("契约必须写明未与真实服务联调：%+v", listed.Contract.Integration)
	}
	if row := listed.Connectors[0]; row["integration"] == nil ||
		!strings.Contains(connectorJSON(t, row["integration"]), "未接入真实 WorkBuddy 服务") {
		t.Fatalf("WorkBuddy 行的接入状态必须点名未接入：%v", row["integration"])
	}
	if note, _ := listed.Workbuddy["note"].(string); !strings.Contains(note, "未接入真实 WorkBuddy 服务") {
		t.Fatalf("workbuddy.note 必须写明缺鉴权与契约：%v", listed.Workbuddy)
	}
	if listed.Workbuddy["integrated"] != false {
		t.Fatalf("workbuddy.integrated 必须为 false：%v", listed.Workbuddy)
	}

	// 编辑：只改名字与地址，token 留空表示沿用原凭据。
	rec = archiveRequest(t, h.bff.Handler(), RoleSA, http.MethodPut, "/api/integrations/connectors/"+id,
		`{"name":"WorkBuddy 研发（改）","type":"workbuddy","baseUrl":"`+fake.baseURL+`","capabilities":["brd.read"],"pullPath":"/docs/{id}","testPath":"/healthz"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("编辑连接器 = %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "WorkBuddy 研发（改）") || !strings.Contains(rec.Body.String(), "wb_s****3a1c") {
		t.Fatalf("编辑后应保留原凭据掩码：%s", rec.Body.String())
	}

	// 测试连通：先成功。
	rec = archiveRequest(t, h.bff.Handler(), RoleSA, http.MethodPost, "/api/integrations/connectors/"+id+"/test", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("连通性检查应成功 = %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "/healthz") {
		t.Fatalf("回执应带探测路径：%s", rec.Body.String())
	}

	// 测试连通：再失败（401），原因原文照搬。
	fake.set(func(f *fakeWorkBuddy) { f.status = http.StatusUnauthorized })
	rec = archiveRequest(t, h.bff.Handler(), RoleSA, http.MethodPost, "/api/integrations/connectors/"+id+"/test", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("失败检查也是 200 = %d %s", rec.Code, rec.Body.String())
	}
	var tested struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &tested)
	if tested.OK || !strings.Contains(tested.Error, "401") {
		t.Fatalf("失败回执应带真实状态码：%+v", tested)
	}
	fake.set(func(f *fakeWorkBuddy) { f.status = 0 })

	// 停用：再编辑被拒，再测试被拒。
	rec = archiveRequest(t, h.bff.Handler(), RoleSA, http.MethodPost, "/api/integrations/connectors/"+id+"/disable", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"disabled":true`) {
		t.Fatalf("停用 = %d %s", rec.Code, rec.Body.String())
	}
	if rec := archiveRequest(t, h.bff.Handler(), RoleSA, http.MethodPut, "/api/integrations/connectors/"+id,
		registerBody("改不了", fake.baseURL, "")); rec.Code != http.StatusBadRequest {
		t.Fatalf("停用后编辑应 400：%d %s", rec.Code, rec.Body.String())
	}

	// 账本：四种事实齐全，token 一个字节都没有落链。
	facts := connectorFacts(t, h)
	counts := map[string]int{}
	for _, f := range facts {
		counts[f.Type]++
		if strings.Contains(string(f.Payload), connectorToken) {
			t.Fatalf("token 落链：%s", f.Payload)
		}
		if f.Type == store.FactConnectorTested && !strings.Contains(string(f.Payload), "path") {
			t.Fatalf("测试事实应带探测路径：%s", f.Payload)
		}
	}
	if counts[store.FactConnectorRegistered] != 1 || counts[store.FactConnectorUpdated] != 1 ||
		counts[store.FactConnectorDisabled] != 1 || counts[store.FactConnectorTested] != 2 {
		t.Fatalf("连接器事实 = %+v", counts)
	}

	// 投影重建：拿同一批事实重放，结果与接口一致（登记字段、健康状态、停用）。
	view, err := store.ProjectConnectors(facts)
	if err != nil {
		t.Fatal(err)
	}
	row, ok := view.ConnectorByID(id)
	if !ok || !row.Disabled || row.Name != "WorkBuddy 研发（改）" || row.CredentialMask != "wb_s****3a1c" {
		t.Fatalf("重放 = %+v", row)
	}
	// 最后一次检查是失败：LastTestOK=false、原因原文在，且最近成功时间仍保留——
	// 只留最后一条会说不清「是一直不通，还是刚坏」。
	if row.Health.LastTestOK || !strings.Contains(row.Health.LastError, "401") {
		t.Fatalf("健康状态 = %+v", row.Health)
	}
	if row.Health.LastSuccessAt == "" || row.Health.LastFailureAt == "" {
		t.Fatalf("健康状态应分别记最近成功与最近失败：%+v", row.Health)
	}
}

// TestConnectorDeniedForNonSA 覆盖权限：登记/编辑/停用/测试都只给 SA，
// 非 SA 403 且账本不增事实。
func TestConnectorDeniedForNonSA(t *testing.T) {
	h := newHarness(t)
	setSecretKey(t)
	fake := withFakeConnector(t)
	created := registerConnectorForTest(t, h, "只许 SA", fake.baseURL, connectorToken)
	id := created["id"].(string)
	before := len(connectorFacts(t, h))
	body := registerBody("PA 想登记", fake.baseURL, "pa-token")
	for _, role := range []Role{RolePA, RoleBA, RoleDA, ""} {
		if rec := archiveRequest(t, h.bff.Handler(), role, http.MethodPost, "/api/integrations/connectors", body); rec.Code != http.StatusForbidden {
			t.Fatalf("%s 登记连接器应 403：%d %s", role, rec.Code, rec.Body.String())
		}
		if rec := archiveRequest(t, h.bff.Handler(), role, http.MethodPut, "/api/integrations/connectors/"+id, body); rec.Code != http.StatusForbidden {
			t.Fatalf("%s 编辑连接器应 403：%d %s", role, rec.Code, rec.Body.String())
		}
		if rec := archiveRequest(t, h.bff.Handler(), role, http.MethodPost, "/api/integrations/connectors/"+id+"/disable", ""); rec.Code != http.StatusForbidden {
			t.Fatalf("%s 停用连接器应 403：%d %s", role, rec.Code, rec.Body.String())
		}
		if rec := archiveRequest(t, h.bff.Handler(), role, http.MethodPost, "/api/integrations/connectors/"+id+"/test", ""); rec.Code != http.StatusForbidden {
			t.Fatalf("%s 测试连接器应 403：%d %s", role, rec.Code, rec.Body.String())
		}
	}
	if got := len(connectorFacts(t, h)); got != before {
		t.Fatalf("越权请求改写了账本：%d → %d", before, got)
	}
	if len(fake.authSeen) != 0 {
		t.Fatalf("越权请求不应真发外部请求：%v", fake.authSeen)
	}
}

// TestBRDPullCreatesDraftAndIsIdempotent 覆盖：拉取成功落成草稿（来源 + 外部 id/版本都在）、
// 同外部版本重复拉取不新增、外部版本变新则新增。
func TestBRDPullCreatesDraftAndIsIdempotent(t *testing.T) {
	h := newHarness(t)
	setSecretKey(t)
	fake := withFakeConnector(t)
	conn := registerConnectorForTest(t, h, "WorkBuddy", fake.baseURL, connectorToken)
	project := newBRDProject(t, h, "拉取项目")
	fake.setDoc(connector.Document{ID: "brd-1", Version: "3", UpdatedAt: "2026-12-15T10:00:00Z", Markdown: "# 需求\n\n从外部拉回来的正文"})
	pullPath := "/api/projects/" + project + "/brd/pull"
	body := `{"connectorId":"` + conn["id"].(string) + `","documentId":"brd-1"}`

	rec := archiveRequest(t, h.bff.Handler(), RolePA, http.MethodPost, pullPath, body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("拉取 = %d %s", rec.Code, rec.Body.String())
	}
	var pulled map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &pulled)
	if pulled["v"] != "v0.1" || pulled["source"] != "WorkBuddy" || pulled["unchanged"] != false {
		t.Fatalf("拉取回执 = %v", pulled)
	}
	ext, _ := pulled["external"].(map[string]any)
	if ext["id"] != "brd-1" || ext["version"] != "3" || ext["updatedAt"] != "2026-12-15T10:00:00Z" {
		t.Fatalf("外部出处 = %v", ext)
	}
	// 凭据只走请求头，且不回显。
	if len(fake.authSeen) == 0 || fake.authSeen[len(fake.authSeen)-1] != "Bearer "+connectorToken {
		t.Fatalf("外部请求应带上解密后的凭据：%v", fake.authSeen)
	}
	if strings.Contains(rec.Body.String(), connectorToken) {
		t.Fatal("拉取回执不得回显 token")
	}

	facts := brdFacts(t, h)
	version := findVersionFact(t, facts, "v0.1")
	payload := map[string]any{}
	_ = json.Unmarshal(version.Payload, &payload)
	if payload["source"] != "WorkBuddy" || payload["note"] == "" {
		t.Fatalf("brd.saved payload = %v", payload)
	}
	if ext, _ := payload["external"].(map[string]any); ext["id"] != "brd-1" || ext["version"] != "3" {
		t.Fatalf("brd.saved 应保留外部 id 与版本：%v", payload["external"])
	}

	// 同一外部版本再拉：不新增，回执说「已是最新」。
	before := countBRDSaved(t, h)
	rec = archiveRequest(t, h.bff.Handler(), RolePA, http.MethodPost, pullPath, body)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "已是最新，未新增") {
		t.Fatalf("幂等回执 = %d %s", rec.Code, rec.Body.String())
	}
	if after := countBRDSaved(t, h); after != before {
		t.Fatalf("同版本重复拉取新增了 BRD 版本：%d → %d", before, after)
	}

	// 外部版本变新：新增一版，版本号条数与出处都跟上。
	fake.setDoc(connector.Document{ID: "brd-1", Version: "4", UpdatedAt: "2026-12-16T09:00:00Z", Markdown: "# 需求\n\n第二版正文"})
	rec = archiveRequest(t, h.bff.Handler(), RolePA, http.MethodPost, pullPath, body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("外部版本变新应新增：%d %s", rec.Code, rec.Body.String())
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &pulled)
	if pulled["v"] != "v0.2" {
		t.Fatalf("新一版版本号 = %v", pulled)
	}
	if after := countBRDSaved(t, h); after != before+1 {
		t.Fatalf("外部版本变新应只新增一版：%d → %d", before, after)
	}

	// 当前投影：最新版是 v0.2，上一版 v0.1 被覆盖，外部出处各自保留。
	resp, brd := h.do(t, http.MethodGet, "/api/brd?proj="+project, nil, RolePA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("读 BRD = %d %v", resp.StatusCode, brd)
	}
	versions, _ := brd["versions"].([]any)
	if len(versions) != 2 {
		t.Fatalf("版本线 = %v", versions)
	}
	first := versions[0].(map[string]any)
	if first["source"] != "WorkBuddy" || first["st"] != "superseded" {
		t.Fatalf("v0.1 = %v", first)
	}
	if ext, _ := first["external"].(map[string]any); ext["version"] != "3" {
		t.Fatalf("v0.1 外部版本 = %v", first["external"])
	}
}

// TestBRDPullConflictKeepsLocalDraft 覆盖冲突：本地已有更新的同源草稿时，
// 拉取不覆盖，回执点名当前本地版本。
func TestBRDPullConflictKeepsLocalDraft(t *testing.T) {
	h := newHarness(t)
	setSecretKey(t)
	fake := withFakeConnector(t)
	conn := registerConnectorForTest(t, h, "WorkBuddy", fake.baseURL, connectorToken)
	project := newBRDProject(t, h, "冲突项目")
	fake.setDoc(connector.Document{ID: "brd-2", Version: "9", Markdown: "# 新版"})
	pullPath := "/api/projects/" + project + "/brd/pull"
	body := `{"connectorId":"` + conn["id"].(string) + `","documentId":"brd-2"}`
	rec := archiveRequest(t, h.bff.Handler(), RolePA, http.MethodPost, pullPath, body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("首次拉取 = %d %s", rec.Code, rec.Body.String())
	}
	// 外部系统回退到更旧的版本（例如有人回滚了文档），本地已有的 9 更新。
	fake.setDoc(connector.Document{ID: "brd-2", Version: "8", Markdown: "# 旧版"})
	before := countBRDSaved(t, h)
	rec = archiveRequest(t, h.bff.Handler(), RolePA, http.MethodPost, pullPath, body)
	if rec.Code != http.StatusConflict {
		t.Fatalf("外部版本更旧应 409：%d %s", rec.Code, rec.Body.String())
	}
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if out["localVersion"] != "v0.1" || !strings.Contains(out["error"].(string), "v0.1") {
		t.Fatalf("冲突回执应点名当前本地版本：%v", out)
	}
	if after := countBRDSaved(t, h); after != before {
		t.Fatalf("冲突时不得落新版本：%d → %d", before, after)
	}
}

// TestBRDPullFailurePaths 覆盖失败逐项：401 / 404 / 超时 / 非 UTF-8 / 空内容，
// 每种都要求「明确错误 + 账本不增 BRD 版本事实」。
func TestBRDPullFailurePaths(t *testing.T) {
	cases := []struct {
		name  string
		setup func(*fakeWorkBuddy)
		kind  string
		match string
	}{
		{"凭据失效", func(f *fakeWorkBuddy) { f.status = http.StatusUnauthorized }, connector.KindUnauthorized, "401"},
		{"无权限", func(f *fakeWorkBuddy) { f.status = http.StatusForbidden }, connector.KindForbidden, "403"},
		{"文档不存在", func(f *fakeWorkBuddy) { delete(f.docs, "doc-x") }, connector.KindNotFound, "404"},
		{"非 UTF-8", func(f *fakeWorkBuddy) { f.rawBody = []byte{0xff, 0xfe, '{', '}'} }, connector.KindNotUTF8, "UTF-8"},
		{"非法 JSON", func(f *fakeWorkBuddy) { f.rawBody = []byte(`{"id":`) }, connector.KindInvalidJSON, "JSON"},
		{"空内容", func(f *fakeWorkBuddy) {
			f.docs["doc-x"] = connector.Document{ID: "doc-x", Version: "1", Markdown: "   \n "}
		}, connector.KindEmpty, "为空"},
		{"缺版本号", func(f *fakeWorkBuddy) {
			f.docs["doc-x"] = connector.Document{ID: "doc-x", Markdown: "# x"}
		}, connector.KindBadContract, "version"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			setSecretKey(t)
			fake := withFakeConnector(t)
			fake.setDoc(connector.Document{ID: "doc-x", Version: "1", Markdown: "# 正文"})
			conn := registerConnectorForTest(t, h, "WorkBuddy", fake.baseURL, connectorToken)
			project := newBRDProject(t, h, "失败项目")
			tc.setup(fake)
			before := countBRDSaved(t, h)
			rec := archiveRequest(t, h.bff.Handler(), RolePA, http.MethodPost, "/api/projects/"+project+"/brd/pull",
				`{"connectorId":"`+conn["id"].(string)+`","documentId":"doc-x"}`)
			if rec.Code != http.StatusBadGateway {
				t.Fatalf("%s 应回 502：%d %s", tc.name, rec.Code, rec.Body.String())
			}
			var out map[string]any
			_ = json.Unmarshal(rec.Body.Bytes(), &out)
			if out["kind"] != tc.kind || !strings.Contains(out["error"].(string), tc.match) {
				t.Fatalf("%s 错误应逐项回显（kind=%s）：%v", tc.name, tc.kind, out)
			}
			if after := countBRDSaved(t, h); after != before {
				t.Fatalf("%s 失败落下了 BRD 版本：%d → %d", tc.name, before, after)
			}
		})
	}
}

// TestBRDPullTimeout 单独拉出来：超时用服务端 sleep 触发，客户端超时设得比它短。
func TestBRDPullTimeout(t *testing.T) {
	h := newHarness(t)
	setSecretKey(t)
	fake := withFakeConnector(t)
	fake.setDoc(connector.Document{ID: "slow", Version: "1", Markdown: "# 慢"})
	fake.set(func(f *fakeWorkBuddy) { f.delay = 2 * time.Second })
	old := connectorHTTPClient
	connectorHTTPClient = &http.Client{Timeout: 150 * time.Millisecond}
	t.Cleanup(func() { connectorHTTPClient = old })

	conn := registerConnectorForTest(t, h, "WorkBuddy", fake.baseURL, connectorToken)
	project := newBRDProject(t, h, "超时项目")
	before := countBRDSaved(t, h)
	rec := archiveRequest(t, h.bff.Handler(), RolePA, http.MethodPost, "/api/projects/"+project+"/brd/pull",
		`{"connectorId":"`+conn["id"].(string)+`","documentId":"slow"}`)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("超时应回 502：%d %s", rec.Code, rec.Body.String())
	}
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if out["kind"] != connector.KindTimeout {
		t.Fatalf("超时分类 = %v", out)
	}
	if after := countBRDSaved(t, h); after != before {
		t.Fatalf("超时落下了 BRD 版本：%d → %d", before, after)
	}
}

// TestConnectorValidation 覆盖输入校验：类型、Base URL、能力、路径模板。
func TestConnectorValidation(t *testing.T) {
	h := newHarness(t)
	setSecretKey(t)
	cases := []struct{ name, body string }{
		{"缺名称", `{"name":"","type":"http","baseUrl":"http://x","capabilities":["brd.read"],"pullPath":"/d/{id}"}`},
		{"未知类型", `{"name":"a","type":"sap","baseUrl":"http://x"}`},
		{"非 http 地址", `{"name":"a","type":"http","baseUrl":"ftp://x"}`},
		{"未知能力", `{"name":"a","type":"http","baseUrl":"http://x","capabilities":["delete.everything"]}`},
		{"拉取路径没有 {id}", `{"name":"a","type":"http","baseUrl":"http://x","capabilities":["brd.read"],"pullPath":"/docs"}`},
	}
	for _, tc := range cases {
		if rec := archiveRequest(t, h.bff.Handler(), RoleSA, http.MethodPost, "/api/integrations/connectors", tc.body); rec.Code != http.StatusBadRequest {
			t.Fatalf("%s 应 400：%d %s", tc.name, rec.Code, rec.Body.String())
		}
	}
	if got := len(connectorFacts(t, h)); got != 0 {
		t.Fatalf("非法登记不得落账：%d", got)
	}
	// 没配加密密钥时拒绝保存凭据（不落账）。
	t.Setenv("I3_SECRET_KEY", "")
	rec := archiveRequest(t, h.bff.Handler(), RoleSA, http.MethodPost, "/api/integrations/connectors",
		registerBody("无密钥", "http://127.0.0.1:1", "token"))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("无密钥应 503：%d %s", rec.Code, rec.Body.String())
	}
	if got := len(connectorFacts(t, h)); got != 0 {
		t.Fatalf("无密钥登记不得落账：%d", got)
	}
}

// TestPulledBRDSourceDistinguishesGenericConnector 是反证：通用 HTTP 连接器拉回来的
// 来源不能冒充 WorkBuddy。
func TestPulledBRDSourceDistinguishesGenericConnector(t *testing.T) {
	h := newHarness(t)
	setSecretKey(t)
	fake := withFakeConnector(t)
	fake.setDoc(connector.Document{ID: "doc-g", Version: "1", Markdown: "# 通用"})
	rec := archiveRequest(t, h.bff.Handler(), RoleSA, http.MethodPost, "/api/integrations/connectors",
		`{"name":"通用 HTTP","type":"http","baseUrl":"`+fake.baseURL+`","token":"t0ken-abcdef","capabilities":["brd.read"],"pullPath":"/docs/{id}"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("登记 = %d %s", rec.Code, rec.Body.String())
	}
	var conn map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &conn)
	project := newBRDProject(t, h, "通用拉取")
	rec = archiveRequest(t, h.bff.Handler(), RolePA, http.MethodPost, "/api/projects/"+project+"/brd/pull",
		`{"connectorId":"`+conn["id"].(string)+`","documentId":"doc-g"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("拉取 = %d %s", rec.Code, rec.Body.String())
	}
	var pulled map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &pulled)
	if pulled["source"] != "连接器拉取" {
		t.Fatalf("通用连接器来源 = %v", pulled["source"])
	}
}

func findVersionFact(t *testing.T, facts []store.Fact, version string) store.Fact {
	t.Helper()
	for _, f := range facts {
		if f.Type != store.FactBRDSaved {
			continue
		}
		var v map[string]any
		if err := json.Unmarshal(f.Payload, &v); err != nil {
			continue
		}
		if v["v"] == version {
			return f
		}
	}
	t.Fatalf("账本里没有 %s 的 brd.saved", version)
	return store.Fact{}
}

func countBRDSaved(t *testing.T, h *harness) int {
	t.Helper()
	n := 0
	for _, f := range brdFacts(t, h) {
		if f.Type == store.FactBRDSaved {
			n++
		}
	}
	return n
}

func connectorJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
