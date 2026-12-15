package bff

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/store"
)

// 工作台「我的待办」的归口（Gitee #IL2RJ4）：
//   - 验收失败产生的修复项归到「缺陷修复」，并写明修完重验哪一条；
//   - 来源 issue 指派了人，这条就进被指派人的待办；
//   - 来源已关闭仍可见，但不是等人的待办；
//   - 无人认领单独说，不冒充某个人的待办。

func TestInboxTodoRouting(t *testing.T) {
	s, _, _, _ := prototypeReviewFixture(t)
	issueURL := "https://gitlab.example/team/repo/-/issues/42"
	seedItem(t, s.Log, store.Item{ID: "US-01", PBC: "fee", Kind: "Story", Owner: "BA",
		Source: &store.ItemSource{Kind: "issue", Provider: "gitlab", Repo: "team/repo", Number: "42",
			Title: "仓库需求", URL: issueURL, State: "open", Assignees: []string{"DA"}}})
	seedItem(t, s.Log, store.Item{ID: "US-02", PBC: "fee", Kind: "Story", Owner: "—",
		Repair: &store.RepairRef{Defect: "BUG-118", Check: "AT-01"}})
	seedItem(t, s.Log, store.Item{ID: "US-03", PBC: "fee", Kind: "Story", Owner: "SA",
		Source: &store.ItemSource{Kind: "issue", Provider: "gitlab", Repo: "team/repo", Number: "43",
			Title: "已关闭的仓库需求", URL: issueURL, State: "closed"}})
	seedItem(t, s.Log, store.Item{ID: "US-04", PBC: "fee", Kind: "Story", Owner: "PA"})

	rec := signedRequest(t, s, http.MethodGet, "/api/inbox", RoleDA, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("需求池读取失败：%d %s", rec.Code, rec.Body)
	}
	var out struct {
		Items []struct {
			ID    string     `json:"id"`
			Todo  *inboxTodo `json:"todo"`
			Issue string     `json:"issue,omitempty"`
			Owner string     `json:"owner"`
		} `json:"items"`
		TodoSummary todoSummary `json:"todoSummary"`
		TodoText    string      `json:"todoText"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	byID := map[string]struct {
		Todo  *inboxTodo
		Issue string
		Owner string
	}{}
	for _, item := range out.Items {
		byID[item.ID] = struct {
			Todo  *inboxTodo
			Issue string
			Owner string
		}{item.Todo, item.Issue, item.Owner}
	}

	if todo := byID["US-01"].Todo; todo == nil || todo.For != "assignee" || todo.Assignee != "DA" || todo.Issue != "42" {
		t.Fatalf("来源指派 DA 时应归到被指派人：%+v", todo)
	}
	if todo := byID["US-02"].Todo; todo == nil || todo.For != "defect" {
		t.Fatalf("修复项应归到缺陷修复：%+v", todo)
	} else if todo.Note == "" || !strings.Contains(todo.Note, "BUG-118") || !strings.Contains(todo.Note, "AT-01") {
		t.Fatalf("修复项的说明要点名缺陷与验收项：%q", todo.Note)
	}
	if todo := byID["US-03"].Todo; todo == nil || todo.Note != "来源已关闭" || todo.State != "closed" {
		t.Fatalf("关闭的来源要如实标出：%+v", todo)
	}
	if todo := byID["US-04"].Todo; todo == nil || todo.For != "owner" {
		t.Fatalf("有负责方的工作项归负责方：%+v", todo)
	}
	// DA 的待办：只有被指派的那一条。
	if out.TodoSummary.Mine != 1 {
		t.Fatalf("DA 应只有 1 条待办（指派的那条），实际 %+v", out.TodoSummary)
	}
	if out.TodoSummary.Issues != 0 && out.TodoSummary.Unowned != 0 && out.TodoSummary.Defects != 0 {
		t.Logf("摘要：%+v / %s", out.TodoSummary, out.TodoText)
	}
	if out.TodoSummary.Defects != 1 || out.TodoSummary.SourceClosed != 1 {
		t.Fatalf("摘要应数出 1 条缺陷修复与 1 条来源已关闭：%+v", out.TodoSummary)
	}
	if !strings.Contains(out.TodoText, "分给 DA 的待办") {
		t.Fatalf("摘要文案应点名当前角色：%q", out.TodoText)
	}
}

// 没有负责方的工作项归「无人认领」，不计入任何人的 Mine。
func TestInboxTodoUnownedIsNotMine(t *testing.T) {
	s, _, _, _ := prototypeReviewFixture(t)
	seedItem(t, s.Log, store.Item{ID: "US-09", PBC: "fee", Kind: "Story", Owner: "—"})
	rec := signedRequest(t, s, http.MethodGet, "/api/inbox", RoleBA, nil)
	var out struct {
		Items []struct {
			ID   string     `json:"id"`
			Todo *inboxTodo `json:"todo"`
		} `json:"items"`
		TodoSummary todoSummary `json:"todoSummary"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Items) != 1 || out.Items[0].Todo == nil || out.Items[0].Todo.For != "unowned" {
		t.Fatalf("无负责方的工作项应归无人认领：%+v", out.Items)
	}
	if out.TodoSummary.Mine != 0 || out.TodoSummary.Unowned != 1 {
		t.Fatalf("无人认领不计入任何人的待办：%+v", out.TodoSummary)
	}
}
