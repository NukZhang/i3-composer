package bff

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/store"
)

// #15 第一步：切角色时可以带上自报主体名，之后写的事实里就带主体；
// 不带名字时账本字节与 #15 之前完全一致（旧账本重放结果不变，宪法 I）。
func TestRoleSubjectLandsInFacts(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "fee")

	// 1. 不带主体名：/api/role 回的角色与 actor 都是旧形状。
	resp, out := h.do(t, "POST", "/api/role", map[string]any{"role": "BA"}, "")
	if resp.StatusCode != 200 {
		t.Fatalf("切角色应 200，实际 %d %v", resp.StatusCode, out)
	}
	if out["actor"] != "BA" || out["selfReported"] != false {
		t.Fatalf("不带名字时应回 actor=BA、selfReported=false，实际 %v", out)
	}

	// 2. 带主体名：走真的 /api/role（不是手拼 cookie），拿到它签发的会话，
	//    再用这个会话写一条事实——端到端证明主体真的进了账本。
	rec := httptest.NewRecorder()
	h.b.Sess.IssueAs(rec, RoleBA, "zk")
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("应写一个会话 cookie，实际 %d", len(cookies))
	}

	req, _ := http.NewRequest("POST", h.srv.URL+"/api/tasks?pbc=fee", strings.NewReader(`{"title":"带主体的工作项","type":"feature"}`))
	req.Header.Set("Content-Type", "application/json")
	for _, c := range cookies {
		req.AddCookie(c)
	}
	r2, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	r2.Body.Close()
	if r2.StatusCode != 200 && r2.StatusCode != 201 {
		t.Fatalf("带主体建工作项应 200/201，实际 %d", r2.StatusCode)
	}

	// 3. 账本里那条事实的 actor 必须是 BA:zk，且能被解析回主体。
	facts, err := h.st.Load(t.Context(), "fee")
	if err != nil {
		t.Fatal(err)
	}
	var got string
	for _, f := range facts {
		if f.Type == store.FactItemCreated && f.Actor == "BA:zk" {
			got = f.Actor
		}
	}
	if got != "BA:zk" {
		var all []string
		for _, f := range facts {
			all = append(all, f.Type+"="+f.Actor)
		}
		t.Fatalf("账本里应有 actor 为 BA:zk 的 item.created，实际 %v", all)
	}

	// 4. /api/facts 把解析结果一起给出来，页面不用自己再猜格式。
	_, fo := h.do(t, "GET", "/api/facts?pbc=fee", nil, RoleBA)
	list, _ := fo["facts"].([]any)
	var found bool
	for _, x := range list {
		m, _ := x.(map[string]any)
		if m["actor"] == "BA:zk" {
			found = true
			if m["actorRole"] != "BA" || m["actorSubject"] != "zk" {
				t.Fatalf("BA:zk 应解析成 actorRole=BA、actorSubject=zk，实际 %v", m)
			}
			if m["actorDisplay"] != "BA · zk" {
				t.Fatalf("展示应是「BA · zk」，实际 %v", m["actorDisplay"])
			}
		}
	}
	if !found {
		t.Fatal("/api/facts 里没有那条带主体的事实")
	}
}

// 旧事实（只有角色）在页面上的说法必须是「未记主体」，不能拿今天的会话名反填。
func TestOldFactsShowNoSubject(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "fee")
	if _, err := h.st.Append(t.Context(), "fee", store.FactItemCreated, "BA", map[string]any{"id": "i1", "title": "旧事实"}); err != nil {
		t.Fatal(err)
	}
	_, fo := h.do(t, "GET", "/api/facts?pbc=fee", nil, RoleBA)
	list, _ := fo["facts"].([]any)
	for _, x := range list {
		m, _ := x.(map[string]any)
		if m["actor"] != "BA" {
			continue
		}
		if _, has := m["actorSubject"]; has {
			t.Fatalf("旧事实不该凭空多出主体，实际 %v", m)
		}
		if m["actorDisplay"] != "BA · 未记主体" {
			t.Fatalf("旧事实应显示「BA · 未记主体」，实际 %v", m["actorDisplay"])
		}
		return
	}
	t.Fatal("没找到那条旧事实")
}

// 主体名进事实前要过校验：太长、带换行都不收，免得把一句话写进每一条 actor。
func TestRoleSubjectRejectsJunk(t *testing.T) {
	h := newHarness(t)
	for _, bad := range []string{"a\nb", strings.Repeat("长", 33)} {
		resp, out := h.do(t, "POST", "/api/role", map[string]any{"role": "BA", "subject": bad}, RoleBA)
		if resp.StatusCode != 400 {
			t.Fatalf("主体名 %q 应被 400 拒绝，实际 %d %v", bad, resp.StatusCode, out)
		}
	}
}
