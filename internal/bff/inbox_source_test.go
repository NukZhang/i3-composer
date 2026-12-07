package bff

import (
	"encoding/json"
	"net/http"
	"reflect"
	"testing"

	"github.com/zhangkun/i3-composer/internal/store"
)

func TestInboxProjectsItemSource(t *testing.T) {
	s, _, _, _ := prototypeReviewFixture(t)
	issueURL := "https://gitlab.example/team/repo/-/issues/12"
	seedItem(t, s.Log, store.Item{ID: "US-01", PBC: "fee", Kind: "Story", Source: &store.ItemSource{
		Kind: "issue", Number: "12", URL: issueURL, State: "open", Title: "原始标题", Revision: "r1",
	}})
	seedItem(t, s.Log, store.Item{ID: "US-02", PBC: "fee", Kind: "Story"})
	_, err := s.Log.Append(t.Context(), "fee", store.FactItemSource, "seed", map[string]any{
		"id": "US-01", "source": store.ItemSource{State: "closed", Revision: "r2"},
	})
	if err != nil {
		t.Fatal(err)
	}

	rec := signedRequest(t, s, http.MethodGet, "/api/inbox", RoleDA, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("需求池读取失败：%d %s", rec.Code, rec.Body)
	}
	var out struct {
		Items []struct {
			ID     string            `json:"id"`
			Source map[string]string `json:"source"`
		} `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Items) != 2 || out.Items[0].ID != "US-01" || out.Items[1].ID != "US-02" {
		t.Fatalf("需求池应同时保留两条工作项：%+v", out.Items)
	}
	want := map[string]string{"kind": "issue", "number": "12", "url": issueURL, "state": "closed"}
	if got := out.Items[0].Source; !reflect.DeepEqual(got, want) {
		t.Fatalf("需求池来源应取重放后的摘要：got %v, want %v", got, want)
	}
	if got := out.Items[1].Source; got != nil {
		t.Fatalf("历史工作项应省略缺失的来源：%+v", got)
	}
}
