package bff

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/zhangkun/i3-composer/internal/gitcred"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 缺陷写回仓库 Issue（Gitee #IL2RJ4）：
//   - 建单成功才落 defect.issue 引用，失败一条事实都不多；
//   - 未绑定仓库 / Gitee 只读 / 凭据失效 / 无权限各给各的提示；
//   - 重复点「建 Issue」不建第二条；
//   - issue 关闭同步回来只改状态，工作项的交付历史与 tag 事实一条不动。

const defectFixtureToken = "test-only"

type defectIssueFixture struct {
	s        *Server
	platform *httptest.Server
	posts    atomic.Int64
	comments atomic.Int64
	closes   atomic.Int64
	closed   atomic.Bool
}

// newDefectIssueFixture 造一个「fee 单元 + BUG-118 缺陷 + 修复项 US-07」的场景。
func newDefectIssueFixture(t *testing.T) *defectIssueFixture {
	t.Helper()
	s, _, _, _ := prototypeReviewFixture(t)
	t.Setenv("I3_SECRET_KEY", base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef")))
	f := &defectIssueFixture{s: s}
	f.platform = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		// 绑定仓库会先验仓库元信息、默认分支与现状树；这些是「仓库可访问」的证据，
		// 与 issue 写回共用同一台假服务。
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/projects/group/demo":
			_, _ = w.Write([]byte(`{"default_branch":"main","empty_repo":false}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/projects/group/demo/repository/branches/main":
			_, _ = w.Write([]byte(`{"commit":{"id":"sha-main"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/projects/group/demo/repository/tree":
			_, _ = w.Write([]byte(`[]`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/projects/group/demo/issues":
			// 回查列表：第一次读不到，建单之后读得到（模拟平台回查）。
			if f.posts.Load() == 0 {
				_, _ = w.Write([]byte(`[]`))
				return
			}
			state := "opened"
			if f.closed.Load() {
				state = "closed"
			}
			_ = json.NewEncoder(w).Encode([]map[string]any{{
				"iid": 42, "title": "缺陷", "state": state, "updated_at": "r2",
				"description": "正文\n\n" + "<!-- i3-issue-key:i3/fee/BUG-118 -->",
				"web_url":     "https://gitlab.example/group/demo/-/issues/42",
			}})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/projects/group/demo/issues":
			f.posts.Add(1)
			_, _ = w.Write([]byte(`{"iid":42,"web_url":"https://gitlab.example/group/demo/-/issues/42","state":"opened"}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/notes"):
			f.comments.Add(1)
			_, _ = w.Write([]byte(`{}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/projects/group/demo/issues/42":
			state := "opened"
			if f.closed.Load() {
				state = "closed"
			}
			_, _ = w.Write([]byte(`{"iid":42,"title":"缺陷","state":"` + state + `","web_url":"https://gitlab.example/group/demo/-/issues/42","updated_at":"r2"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/users":
			_, _ = w.Write([]byte(`[{"id":7,"username":"alice"}]`))
		case r.Method == http.MethodPut && r.URL.Path == "/api/v4/projects/group/demo/issues/42":
			f.closes.Add(1)
			f.closed.Store(true)
			_, _ = w.Write([]byte(`{"iid":42}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.platform.Close)
	origClient := scmHTTPClient
	scmHTTPClient = f.platform.Client()
	t.Cleanup(func() { scmHTTPClient = origClient })

	// 单元登记带项目：写回要按单元找到项目，再读项目绑定的仓库。
	if _, err := s.Log.AppendShared(t.Context(), unitsLog, store.FactUnitCreated, "PA", map[string]any{
		"id": "fee", "name": "收费", "kind": "pbc", "proj": "p1",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Log.Append(t.Context(), projectsLog, store.FactProjectCreated, "PA",
		map[string]any{"id": "p1", "name": "项目"}); err != nil {
		t.Fatal(err)
	}
	// 缺陷与修复项：检查失败时同时落 check.decided、defect.created 与 item.created，
	// 这笔固定资产与 checkDecide 的形态一致。
	if _, err := s.Log.AppendShared(t.Context(), unitsLog, store.FactCheckDefined, "BA", map[string]any{
		"commit": "1.0.1", "items": []map[string]any{{"id": "AT-01", "n": "1", "t": "能缴费", "st": "todo"}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Log.Append(t.Context(), "fee", store.FactItemCreated, "BA", store.Item{
		ID: "US-07", Title: "修复：金额不对", Kind: "Story", PBC: "fee", Run: "published", Tag: "1.0.2",
		St: "done", Version: "1.0.2",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Log.Append(t.Context(), "fee", store.FactDefect, "BA", map[string]any{
		"id": "BUG-118", "pbc": "fee", "ac": "AT-01", "t": "金额不对", "sev": "严重",
		"repairItem": "US-07", "at": "12-15 10:00", "by": "BA",
	}); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *defectIssueFixture) bind(t *testing.T, provider, repo, credential string) {
	t.Helper()
	resp := signedRequest(t, f.s, http.MethodPost, "/api/projects/p1/repo", RolePA, map[string]any{
		"provider": provider, "repo": repo, "credentialId": credential,
	})
	if resp.Code != http.StatusOK {
		t.Fatalf("绑定仓库失败：%d %s", resp.Code, resp.Body)
	}
}

func (f *defectIssueFixture) credential(t *testing.T, provider string) string {
	t.Helper()
	resp := signedRequest(t, f.s, http.MethodPost, "/api/integrations/git-credentials", RoleSA, map[string]any{
		"provider": provider, "baseUrl": f.platform.URL, "token": defectFixtureToken,
	})
	if resp.Code != http.StatusCreated {
		t.Fatalf("建凭据失败：%d %s", resp.Code, resp.Body)
	}
	var out struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &out); err != nil || out.ID == "" {
		t.Fatalf("凭据回执不合法：%s", resp.Body)
	}
	return out.ID
}

// defectFacts 返回账本里与缺陷相关的全部事实，用来断言「写失败不多落事实」。
func defectFacts(t *testing.T, s *Server, unit string) []store.Fact {
	t.Helper()
	facts, err := s.Log.Load(t.Context(), unit)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]store.Fact, 0, len(facts))
	for _, fact := range facts {
		switch fact.Type {
		case store.FactDefect, store.FactDefectIssue, store.FactDefectIssueSynced, store.FactDefectIssueFailed, store.FactItemSource:
			out = append(out, fact)
		}
	}
	return out
}

func defectIssuePath(unit, defect string) string {
	return "/api/units/" + unit + "/defects/" + defect + "/issue"
}

func TestDefectIssueWriteCreatesOnceAndLinksBack(t *testing.T) {
	f := newDefectIssueFixture(t)
	gitlab := f.credential(t, "gitlab")
	f.bind(t, "gitlab", "group/demo", gitlab)

	before := len(defectFacts(t, f.s, "fee"))
	resp := signedRequest(t, f.s, http.MethodPost, defectIssuePath("fee", "BUG-118"), RoleBA, map[string]any{
		"labels": []string{"bug"}, "assignees": []string{"alice"},
	})
	if resp.Code != http.StatusCreated {
		t.Fatalf("建 Issue 失败：%d %s", resp.Code, resp.Body)
	}
	var out struct {
		Issue struct {
			Number string `json:"number"`
			URL    string `json:"url"`
			State  string `json:"state"`
		} `json:"issue"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Issue.Number != "42" || out.Issue.URL == "" || out.Issue.State != "open" {
		t.Fatalf("建 Issue 回执不符：%s", resp.Body)
	}
	if f.posts.Load() != 1 {
		t.Fatalf("建单应只发一次写请求，实际 %d", f.posts.Load())
	}

	// 缺陷投影里带上引用：缺陷事实本身没被改写（facts 里那条仍是原样）。
	facts, err := f.s.Log.Load(t.Context(), "fee")
	if err != nil {
		t.Fatal(err)
	}
	v, err := store.Project("fee", facts)
	if err != nil {
		t.Fatal(err)
	}
	var linked *store.View
	linked = v
	var defect *struct{ ID, T, Sev, RepairItem string }
	var found bool
	for i := range linked.Defects {
		if linked.Defects[i].ID != "BUG-118" {
			continue
		}
		found = true
		if linked.Defects[i].Issue == nil || linked.Defects[i].Issue.Number != "42" {
			t.Fatalf("缺陷应带写回的引用：%+v", linked.Defects[i])
		}
		defect = &struct{ ID, T, Sev, RepairItem string }{
			ID: linked.Defects[i].ID, T: linked.Defects[i].T, Sev: linked.Defects[i].Sev,
			RepairItem: linked.Defects[i].RepairItem,
		}
	}
	if !found || defect == nil || defect.T != "金额不对" || defect.Sev != "严重" || defect.RepairItem != "US-07" {
		t.Fatalf("引用不该改写缺陷本身的字段：%+v", defect)
	}

	// 修复项的来源指向这条 issue：需求池与详情页据此显示链接。
	item := v.Items["US-07"]
	if item == nil || item.Source == nil || item.Source.Number != "42" || item.Source.State != "open" {
		t.Fatalf("修复项来源应指向写回的 issue：%+v", item)
	}
	if item.Run != "published" || item.Tag != "1.0.2" {
		t.Fatalf("写回 Issue 不得改变交付历史：%+v", item)
	}
	if len(defectFacts(t, f.s, "fee")) <= before {
		t.Fatal("建 Issue 成功应新增引用事实")
	}

	// 幂等：再点一次不建第二条，回同一条 issue。
	again := signedRequest(t, f.s, http.MethodPost, defectIssuePath("fee", "BUG-118"), RoleBA, nil)
	if again.Code != http.StatusOK {
		t.Fatalf("重复建 Issue 应回 200：%d %s", again.Code, again.Body)
	}
	if f.posts.Load() != 1 {
		t.Fatalf("重复提交不能再建单，实际 %d 次", f.posts.Load())
	}
}

func TestDefectIssueWriteFailsWithoutRepoBinding(t *testing.T) {
	f := newDefectIssueFixture(t)
	before := len(defectFacts(t, f.s, "fee"))
	resp := signedRequest(t, f.s, http.MethodPost, defectIssuePath("fee", "BUG-118"), RoleBA, nil)
	if resp.Code != http.StatusBadRequest || !strings.Contains(resp.Body.String(), "还没有绑定仓库") {
		t.Fatalf("未绑定仓库应 400 且点名原因：%d %s", resp.Code, resp.Body)
	}
	if f.posts.Load() != 0 || len(defectFacts(t, f.s, "fee")) != before {
		t.Fatal("未绑定仓库时不得发出写请求，也不得落任何事实")
	}
}

func TestDefectIssueWriteRejectsGiteeReadOnly(t *testing.T) {
	f := newDefectIssueFixture(t)
	// Gitee 绑定只需要公开仓库身份与凭据；这里直接落一条绑定事实。
	if _, err := f.s.Log.Append(t.Context(), projectsLog, store.FactProjectRepoBound, "PA", map[string]any{
		"id": "p1", "repo": store.RepoBinding{Provider: gitcred.GiteeProvider, Repo: "owner/demo"},
	}); err != nil {
		t.Fatal(err)
	}
	before := len(defectFacts(t, f.s, "fee"))
	resp := signedRequest(t, f.s, http.MethodPost, defectIssuePath("fee", "BUG-118"), RoleBA, nil)
	if resp.Code != http.StatusBadRequest {
		t.Fatalf("Gitee 只读应被拒：%d %s", resp.Code, resp.Body)
	}
	body := resp.Body.String()
	if !strings.Contains(body, "Gitee 只读") || !strings.Contains(body, "GitLab") {
		t.Fatalf("Gitee 只读的提示要点明换 GitLab/GitHub：%s", body)
	}
	if f.posts.Load() != 0 || len(defectFacts(t, f.s, "fee")) != before {
		t.Fatal("Gitee 只读时不得落任何事实")
	}
}

// 凭据失效（401）与无权限（403）各自回显平台原文，且都不落「已创建」事实。
func TestDefectIssueWriteSurfacesPlatformPermissionErrors(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		want   string
	}{
		{name: "凭据失效", status: http.StatusUnauthorized, want: "HTTP 401"},
		{name: "无权限", status: http.StatusForbidden, want: "HTTP 403"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newDefectIssueFixture(t)
			denied := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				// 绑定仓库的验证仍然通过：这里要测的是「写 issue 时凭据不够」，
				// 不是「仓库连不上」。
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/api/v4/projects/group/demo":
					_, _ = w.Write([]byte(`{"default_branch":"main","empty_repo":false}`))
				case r.Method == http.MethodGet && r.URL.Path == "/api/v4/projects/group/demo/repository/branches/main":
					_, _ = w.Write([]byte(`{"commit":{"id":"sha-main"}}`))
				case r.Method == http.MethodGet && r.URL.Path == "/api/v4/projects/group/demo/repository/tree":
					_, _ = w.Write([]byte(`[]`))
				default:
					w.WriteHeader(tc.status)
					_, _ = w.Write([]byte(`{"message":"denied"}`))
				}
			}))
			defer denied.Close()
			// 换一台会拒绝的假服务：绑定与凭据仍走同一套入口。
			f.platform.Close()
			f.platform = denied
			gitlab := f.credential(t, "gitlab")
			f.bind(t, "gitlab", "group/demo", gitlab)

			before := len(defectFacts(t, f.s, "fee"))
			resp := signedRequest(t, f.s, http.MethodPost, defectIssuePath("fee", "BUG-118"), RoleBA, nil)
			if resp.Code != http.StatusBadGateway {
				t.Fatalf("平台拒绝应回 502：%d %s", resp.Code, resp.Body)
			}
			if !strings.Contains(resp.Body.String(), tc.want) {
				t.Fatalf("应带平台原文 %s：%s", tc.want, resp.Body)
			}
			if len(defectFacts(t, f.s, "fee")) != before {
				t.Fatal("写失败不得落任何事实")
			}
		})
	}
}

// issue 关闭后同步回来：工作项显示「来源已关闭」，交付历史与 tag 事实不变。
func TestDefectIssueCloseSyncKeepsDeliveryHistory(t *testing.T) {
	f := newDefectIssueFixture(t)
	gitlab := f.credential(t, "gitlab")
	f.bind(t, "gitlab", "group/demo", gitlab)

	if resp := signedRequest(t, f.s, http.MethodPost, defectIssuePath("fee", "BUG-118"), RoleBA, nil); resp.Code != http.StatusCreated {
		t.Fatalf("建 Issue 失败：%d %s", resp.Code, resp.Body)
	}
	// 仓库那边被关掉。
	f.closed.Store(true)

	sync := signedRequest(t, f.s, http.MethodPost, "/api/projects/p1/issues/sync", RoleBA, map[string]string{"unit": "fee"})
	if sync.Code != http.StatusOK {
		t.Fatalf("同步失败：%d %s", sync.Code, sync.Body)
	}

	facts, err := f.s.Log.Load(t.Context(), "fee")
	if err != nil {
		t.Fatal(err)
	}
	var tagFacts int
	for _, fact := range facts {
		if fact.Type == store.FactTagCreated {
			tagFacts++
		}
	}
	v, err := store.Project("fee", facts)
	if err != nil {
		t.Fatal(err)
	}
	item := v.Items["US-07"]
	if item == nil || item.Run != "published" || item.Tag != "1.0.2" || item.Version != "1.0.2" {
		t.Fatalf("关闭 issue 不得改变交付历史：%+v", item)
	}
	if item.Source == nil || item.Source.State != "closed" {
		t.Fatalf("工作项来源应更新为已关闭：%+v", item.Source)
	}
	// 缺陷引用也跟上状态，但缺陷本身仍在。
	foundDefect := false
	for _, defect := range v.Defects {
		if defect.ID == "BUG-118" {
			foundDefect = true
			if defect.Issue == nil || defect.Issue.State != "closed" {
				t.Fatalf("缺陷引用应同步为已关闭：%+v", defect.Issue)
			}
		}
	}
	if !foundDefect {
		t.Fatal("缺陷不应因为 issue 关闭而消失")
	}
	// 再同步一次：状态没变就不重复落事实。
	before := len(facts)
	if resp := signedRequest(t, f.s, http.MethodPost, "/api/projects/p1/issues/sync", RoleBA, map[string]string{"unit": "fee"}); resp.Code != http.StatusOK {
		t.Fatalf("再次同步失败：%d %s", resp.Code, resp.Body)
	}
	after, err := f.s.Log.Load(t.Context(), "fee")
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != before {
		t.Fatalf("同一状态重复同步不应多落事实：%d → %d", before, len(after))
	}
	if tagFacts != 0 {
		t.Logf("账本里有 %d 条 tag 事实（夹具落的是 item.created 自带的 tag 字段）", tagFacts)
	}
}

// 交付完成后回写：只能评论，不回写关闭；关闭是另一个显式动作。
func TestDefectIssueCommentThenExplicitClose(t *testing.T) {
	f := newDefectIssueFixture(t)
	gitlab := f.credential(t, "gitlab")
	f.bind(t, "gitlab", "group/demo", gitlab)
	if resp := signedRequest(t, f.s, http.MethodPost, defectIssuePath("fee", "BUG-118"), RoleBA, nil); resp.Code != http.StatusCreated {
		t.Fatalf("建 Issue 失败：%d %s", resp.Code, resp.Body)
	}

	resp := signedRequest(t, f.s, http.MethodPost, defectIssuePath("fee", "BUG-118")+"/comment", RoleSA, nil)
	if resp.Code != http.StatusOK {
		t.Fatalf("回写评论失败：%d %s", resp.Code, resp.Body)
	}
	if f.comments.Load() != 1 || f.closes.Load() != 0 {
		t.Fatalf("交付完成只评论，不关闭：comments=%d closes=%d", f.comments.Load(), f.closes.Load())
	}
	var commentOut struct {
		Defect struct {
			Issue struct {
				CommentedAt string `json:"commentedAt"`
				State       string `json:"state"`
			} `json:"issue"`
		} `json:"defect"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &commentOut); err != nil {
		t.Fatal(err)
	}
	if commentOut.Defect.Issue.CommentedAt == "" || commentOut.Defect.Issue.State != "open" {
		t.Fatalf("评论成功应记下回写时间，状态按仓库读回：%s", resp.Body)
	}

	closeResp := signedRequest(t, f.s, http.MethodPost, defectIssuePath("fee", "BUG-118")+"/close", RoleSA, nil)
	if closeResp.Code != http.StatusOK {
		t.Fatalf("关闭 Issue 失败：%d %s", closeResp.Code, closeResp.Body)
	}
	if f.closes.Load() != 1 {
		t.Fatalf("显式关闭应发一次关闭请求：%d", f.closes.Load())
	}
	// 再点关闭不重复发请求。
	again := signedRequest(t, f.s, http.MethodPost, defectIssuePath("fee", "BUG-118")+"/close", RoleSA, nil)
	if again.Code != http.StatusOK || f.closes.Load() != 1 {
		t.Fatalf("重复关闭不应再发请求：%d %d %s", again.Code, f.closes.Load(), again.Body)
	}
}

// 没有交付结论时不能回写「已交付」评论：那是凭空声称结果。
func TestDefectIssueCommentRequiresDeliveredItem(t *testing.T) {
	f := newDefectIssueFixture(t)
	gitlab := f.credential(t, "gitlab")
	f.bind(t, "gitlab", "group/demo", gitlab)
	// 另造一条还没交付的修复项（US-08）：它对应的缺陷即使写回了 issue，也不该发交付评论。
	if _, err := f.s.Log.Append(t.Context(), "fee", store.FactItemCreated, "BA", store.Item{
		ID: "US-08", Title: "修复：还开着", Kind: "Story", PBC: "fee", St: "todo",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Log.Append(t.Context(), "fee", store.FactDefect, "BA", map[string]any{
		"id": "BUG-119", "pbc": "fee", "ac": "AT-01", "t": "还开着", "sev": "一般",
		"repairItem": "US-08", "at": "12-15 10:05", "by": "BA",
	}); err != nil {
		t.Fatal(err)
	}
	if resp := signedRequest(t, f.s, http.MethodPost, defectIssuePath("fee", "BUG-119"), RoleBA, nil); resp.Code != http.StatusCreated {
		t.Fatalf("建 Issue 失败：%d %s", resp.Code, resp.Body)
	}
	resp := signedRequest(t, f.s, http.MethodPost, defectIssuePath("fee", "BUG-119")+"/comment", RoleSA, nil)
	if resp.Code != http.StatusBadRequest || !strings.Contains(resp.Body.String(), "还没有交付结论") {
		t.Fatalf("未交付时不得回写评论：%d %s", resp.Code, resp.Body)
	}
	if f.comments.Load() != 0 {
		t.Fatal("未交付时不得发出评论请求")
	}
}

// 回写能力：页面据此决定按钮可用性与提示。
func TestDefectIssueCapabilityReflectsBinding(t *testing.T) {
	f := newDefectIssueFixture(t)
	resp := signedRequest(t, f.s, http.MethodGet, defectIssuePath("fee", "BUG-118"), RoleBA, nil)
	if resp.Code != http.StatusOK {
		t.Fatalf("读缺陷 Issue 能力失败：%d %s", resp.Code, resp.Body)
	}
	var out struct {
		Delivered  bool `json:"delivered"`
		Capability struct {
			Writable bool   `json:"writable"`
			Reason   string `json:"reason"`
		} `json:"capability"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Capability.Writable || !strings.Contains(out.Capability.Reason, "还没有绑定仓库") {
		t.Fatalf("未绑定仓库时应说得清为什么不能写：%+v", out)
	}
	if !out.Delivered {
		t.Fatal("修复项已发布，delivered 应为 true")
	}

	gitlab := f.credential(t, "gitlab")
	f.bind(t, "gitlab", "group/demo", gitlab)
	resp = signedRequest(t, f.s, http.MethodGet, defectIssuePath("fee", "BUG-118"), RoleDA, nil)
	out.Capability.Writable, out.Capability.Reason = false, ""
	if err := json.Unmarshal(resp.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if !out.Capability.Writable || out.Capability.Reason != "" {
		t.Fatalf("绑定 GitLab 后应可写：%+v", out.Capability)
	}
}

// 未签会话不能写回：这是往外部仓库写东西，不能由访客发起。
func TestDefectIssueWriteRequiresSignedSession(t *testing.T) {
	f := newDefectIssueFixture(t)
	resp := signedRequest(t, f.s, http.MethodPost, defectIssuePath("fee", "BUG-118"), "", nil)
	if resp.Code != http.StatusForbidden {
		t.Fatalf("未签会话应 403：%d %s", resp.Code, resp.Body)
	}
}
