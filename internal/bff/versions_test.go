package bff

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/gitcred"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 版本视图（Gitee #IL2RJH）的接口契约：
//   - 没同步时页面能拿到的仍是三个版本骨架，但每一版判不了、原因写明；
//   - 同步是显式 POST，读到的整份结果落一条事实；
//   - 平台读失败把原文回显（401/403/网络），且一个字都不落账；
//   - 交付指标按 ?version= 筛，归属判不了的单元单独说明，不硬算进任何一版。

type versionFixture struct {
	s        *Server
	handler  http.Handler
	platform *httpClientSwap
	reads    int
}

// httpClientSwap 让 Gitee 的固定 https://gitee.com 地址落到本地假服务上：
// 版本读取的地址校验是生产口径，测试只替换传输层。
type httpClientSwap struct {
	inner http.Client
}

func (c *httpClientSwap) Do(r *http.Request) (*http.Response, error) {
	return c.inner.Do(r)
}

func newVersionFixture(t *testing.T) *versionFixture {
	t.Helper()
	h := newHarness(t)
	s := NewServer(h.st, nil, NewSessions([]byte("test-key")), "")
	if err := s.Log.Ensure(t.Context(), projectsLog); err != nil {
		t.Fatal(err)
	}
	t.Setenv("I3_SECRET_KEY", base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef")))
	// 凭据：Gitee 的实例地址必须留空（走固定公开接口）。
	cred := signedRequest(t, s, http.MethodPost, "/api/integrations/git-credentials", RoleSA,
		map[string]any{"provider": "gitee", "baseUrl": "", "token": "synthetic-version-token"})
	if cred.Code != http.StatusCreated {
		t.Fatalf("建凭据失败：%d %s", cred.Code, cred.Body)
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(cred.Body.Bytes(), &created); err != nil || created.ID == "" {
		t.Fatalf("凭据回执不合法：%s", cred.Body)
	}
	if _, err := s.Log.Append(t.Context(), projectsLog, store.FactProjectCreated, "PA",
		map[string]any{"id": "p1", "name": "版本项目"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Log.Append(t.Context(), projectsLog, store.FactProjectRepoBound, "PA", map[string]any{
		"id": "p1", "repo": store.RepoBinding{Provider: gitcred.GiteeProvider, Repo: "space/repo", CredentialID: created.ID},
	}); err != nil {
		t.Fatal(err)
	}
	f := &versionFixture{s: s, handler: s.Handler(), platform: &httpClientSwap{}}
	f.platform.inner.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "gitee.com" || !strings.HasPrefix(r.URL.Path, "/api/v5/repos/space/repo") {
			t.Fatalf("版本读取只能打绑定的 Gitee 仓库：%s", r.URL)
		}
		if r.Header.Get("Authorization") != "Bearer synthetic-version-token" {
			t.Fatal("Gitee 读取必须带绑定凭据")
		}
		f.reads++
		switch r.URL.Path {
		case "/api/v5/repos/space/repo":
			return jsonResponse(200, `{"full_name":"space/repo","public":true}`), nil
		case "/api/v5/repos/space/repo/milestones":
			return jsonResponse(200, `[
				{"title":"1.0","description":"快速开发与部署","state":"open","due_on":"2027-03-31"},
				{"title":"2.0","description":"企业集成","state":"open","due_on":"2027-06-30"},
				{"title":"3.0","description":"ITSM 与 PLANNER","state":"open","due_on":"2027-12-31"}
			]`), nil
		case "/api/v5/repos/space/repo/issues":
			return jsonResponse(200, `[
				{"number":"I-1","title":"已完成","state":"closed","issue_state":"已完成","milestone":{"title":"1.0"}},
				{"number":"I-2","title":"在做","state":"open","issue_state":"进行中","milestone":{"title":"1.0"}},
				{"number":"I-3","title":"没开工","state":"open","issue_state":"待办的","milestone":{"title":"1.0"}},
				{"number":"I-4","title":"阻断","state":"open","issue_state":"待办的","milestone":{"title":"2.0"},
				 "labels":[{"name":"P0-阻断"}]},
				{"number":"I-5","title":"没挂里程碑","state":"open","issue_state":"待办的"}
			]`), nil
		default:
			t.Fatalf("意外请求：%s", r.URL.Path)
			return nil, nil
		}
	})
	orig := scmHTTPClient
	scmHTTPClient = &f.platform.inner
	t.Cleanup(func() { scmHTTPClient = orig })
	return f
}

func jsonResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}}
}

func (f *versionFixture) get(t *testing.T, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil).WithContext(t.Context())
	cookie := httptest.NewRecorder()
	f.s.Sess.Issue(cookie, RoleBA)
	req.AddCookie(cookie.Result().Cookies()[0])
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	return rec
}

func (f *versionFixture) sync(t *testing.T, body any) *httptest.ResponseRecorder {
	t.Helper()
	var payload []byte
	if body != nil {
		payload, _ = json.Marshal(body)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/versions/sync", strings.NewReader(string(payload))).WithContext(t.Context())
	req.Header.Set("Content-Type", "application/json")
	req.ContentLength = int64(len(payload))
	cookie := httptest.NewRecorder()
	f.s.Sess.Issue(cookie, RoleBA)
	req.AddCookie(cookie.Result().Cookies()[0])
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	return rec
}

func TestVersionsBeforeSyncIsUnknownNotZero(t *testing.T) {
	f := newVersionFixture(t)
	rec := f.get(t, "/api/versions?project=p1")
	if rec.Code != http.StatusOK {
		t.Fatalf("读版本视图：%d %s", rec.Code, rec.Body)
	}
	var out versionViewResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Synced || out.Known {
		t.Fatalf("没同步时不能声称已知：%+v", out)
	}
	if len(out.Versions) != len(domain.VersionBaselines) {
		t.Fatalf("三个基线版本都要列出来：%+v", out.Versions)
	}
	for _, v := range out.Versions {
		if v.Known || v.UnknownReason == "" {
			t.Fatalf("%s 没同步要判不了并写明原因：%+v", v.Label, v)
		}
	}
	if f.reads != 0 {
		t.Fatalf("GET 不应读平台（同步是显式动作），实际读了 %d 次", f.reads)
	}
}

func TestVersionsSyncPersistsOneSnapshotAndCounts(t *testing.T) {
	f := newVersionFixture(t)
	before := len(mustFacts(t, f.s, store.VersionLedger))
	rec := f.sync(t, map[string]string{"project": "p1"})
	if rec.Code != http.StatusOK {
		t.Fatalf("同步：%d %s", rec.Code, rec.Body)
	}
	var out versionViewResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if !out.Synced || !out.Known || out.Repo != "space/repo" || out.ReadAt == "" {
		t.Fatalf("同步回执要带仓库与读取时间：%+v", out)
	}
	one := out.Versions[0]
	if one.Label != "1.0" || one.Total != 3 || one.Done != 1 || one.InProgress != 1 || one.NotStarted != 1 {
		t.Fatalf("1.0 计数：%+v", one)
	}
	two := out.Versions[1]
	if two.Total != 1 || two.Blocked != 1 {
		t.Fatalf("2.0 阻断项：%+v", two)
	}
	if out.Unassigned != 1 {
		t.Fatalf("未挂里程碑的开启 issue 要单列：%+v", out.Unassigned)
	}
	if facts := mustFacts(t, f.s, store.VersionLedger); len(facts) != before+1 {
		t.Fatalf("一次同步只落一条快照事实：%d → %d", before, len(facts))
	}
	// 再同步一次仍落新事实，但投影只取最新一版（时间不同）。
	second := f.sync(t, map[string]string{"project": "p1"})
	if second.Code != http.StatusOK {
		t.Fatalf("第二次同步：%d %s", second.Code, second.Body)
	}
	snap, err := f.s.loadVersionSnapshot(t.Context(), &store.RepoBinding{Provider: gitcred.GiteeProvider, Repo: "space/repo"})
	if err != nil || snap == nil || len(snap.Issues) != 5 {
		t.Fatalf("投影读到最新快照：%+v %v", snap, err)
	}
}

func TestVersionsSyncSurfacesPlatformErrorAndPersistsNothing(t *testing.T) {
	f := newVersionFixture(t)
	f.platform.inner.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/api/v5/repos/space/repo" {
			return jsonResponse(200, `{"full_name":"space/repo","public":true}`), nil
		}
		return jsonResponse(http.StatusForbidden, `{"message":"denied"}`), nil
	})
	before := len(mustFacts(t, f.s, store.VersionLedger))
	rec := f.sync(t, map[string]string{"project": "p1"})
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("平台拒绝应回 502：%d %s", rec.Code, rec.Body)
	}
	var out struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if !strings.Contains(out.Error, "HTTP 403") {
		t.Fatalf("失败要回显平台原文：%q", out.Error)
	}
	if facts := mustFacts(t, f.s, store.VersionLedger); len(facts) != before {
		t.Fatal("同步失败不得落任何事实")
	}
	// 失败后读到的仍是判不了，而不是一次「同步过但 0 条」。
	var view versionViewResponse
	if err := json.Unmarshal(f.get(t, "/api/versions?project=p1").Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if view.Synced || view.Versions[0].Known {
		t.Fatalf("失败不能冒充同步过：%+v", view)
	}
}

func TestVersionsSyncRejectsProjectWithoutRepoBinding(t *testing.T) {
	h := newHarness(t)
	s := NewServer(h.st, nil, NewSessions([]byte("test-key")), "")
	if err := s.Log.Ensure(t.Context(), projectsLog); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Log.Append(t.Context(), projectsLog, store.FactProjectCreated, "PA",
		map[string]any{"id": "p2", "name": "没有仓库"}); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/versions/sync", strings.NewReader(`{"project":"p2"}`)).WithContext(t.Context())
	req.ContentLength = int64(len(`{"project":"p2"}`))
	cookie := httptest.NewRecorder()
	s.Sess.Issue(cookie, RoleBA)
	req.AddCookie(cookie.Result().Cookies()[0])
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "还没有绑定仓库") {
		t.Fatalf("没有绑定时要 400 并点名原因：%d %s", rec.Code, rec.Body)
	}
}

// 交付指标的版本维度：只把能唯一归到该版本的单元算进去；
// 判不了的不硬归，单独计数并在响应里说明原因。
func TestDeliveryMetricsFiltersByVersionAndNamesUnknowns(t *testing.T) {
	f := newVersionFixture(t)
	// 两个 PBC 单元：fee 的来源 issue 在 1.0，other 在 2.0；第三个 unit3 没有来源 issue。
	for id, proj := range map[string]string{"fee": "p1", "other": "p1", "unit3": "p1"} {
		if _, err := f.s.Log.Append(t.Context(), unitsLog, store.FactUnitCreated, "PA",
			map[string]any{"id": id, "name": id, "kind": "pbc", "proj": proj}); err != nil {
			t.Fatal(err)
		}
	}
	item := func(unit, number string) {
		if _, err := f.s.Log.Append(t.Context(), unit, store.FactItemCreated, "BA", store.Item{
			ID: "US-" + unit, Title: "需求", Kind: "Story", PBC: unit, St: "todo",
			Source: &store.ItemSource{Kind: "issue", Provider: gitcred.GiteeProvider, Repo: "space/repo",
				Number: number, State: "open"},
		}); err != nil {
			t.Fatal(err)
		}
	}
	item("fee", "I-2")
	item("other", "I-4")

	// 还没同步：按版本筛选判不了，任何单元都不硬归。
	rec := f.get(t, "/api/delivery-metrics?project=p1&version=1.0")
	if rec.Code != http.StatusOK {
		t.Fatalf("读交付指标：%d %s", rec.Code, rec.Body)
	}
	var metrics deliveryMetricsView
	if err := json.Unmarshal(rec.Body.Bytes(), &metrics); err != nil {
		t.Fatal(err)
	}
	if metrics.Version.Synced || !strings.Contains(metrics.Version.UnknownReason, "还没有同步") {
		t.Fatalf("没同步时要说明判不了：%+v", metrics.Version)
	}
	if metrics.Version.Skipped == 0 {
		t.Fatalf("判不了归属的单元要单独计数：%+v", metrics.Version)
	}

	// 同步之后：只留 1.0 的单元。
	if rec := f.sync(t, map[string]string{"project": "p1"}); rec.Code != http.StatusOK {
		t.Fatalf("同步：%d %s", rec.Code, rec.Body)
	}
	rec = f.get(t, "/api/delivery-metrics?project=p1&version=1.0")
	if rec.Code != http.StatusOK {
		t.Fatalf("按版本读交付指标：%d %s", rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &metrics); err != nil {
		t.Fatal(err)
	}
	if !metrics.Version.Synced || metrics.Version.Requested != "1.0" || metrics.Version.ReadAt == "" {
		t.Fatalf("版本筛选的回执：%+v", metrics.Version)
	}
	for _, sample := range metrics.Inputs.Samples {
		if sample.UnitID == "other" {
			t.Fatalf("2.0 的单元不该算进 1.0：%+v", sample)
		}
	}
	if metrics.Version.Skipped != 1 {
		t.Fatalf("没有来源 issue 的单元要计入 Skipped：%+v", metrics.Version)
	}
	// 不筛时两侧都在，且样本带版本标注。
	rec = f.get(t, "/api/delivery-metrics?project=p1")
	if rec.Code != http.StatusOK {
		t.Fatalf("全量交付指标：%d %s", rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &metrics); err != nil {
		t.Fatal(err)
	}
	byUnit := map[string]string{}
	for _, sample := range metrics.Inputs.Samples {
		byUnit[sample.UnitID] = sample.Version
	}
	if byUnit["fee"] != "1.0" || byUnit["other"] != "2.0" {
		t.Fatalf("样本的版本标注：%+v", byUnit)
	}
}

func TestDeliveryMetricsRejectsNonVersionFilter(t *testing.T) {
	f := newVersionFixture(t)
	rec := f.get(t, "/api/delivery-metrics?version=第一版")
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "主版本.次版本") {
		t.Fatalf("版本筛选只接受 x.y：%d %s", rec.Code, rec.Body)
	}
}
