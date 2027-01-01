package store

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestProjectPortal(t *testing.T) {
	facts := []Fact{{Type: FactPortalRedirectUpserted, Payload: json.RawMessage(`{"id":"b"}`)}, {Type: FactPortalRedirectUpserted, Payload: json.RawMessage(`{"id":"a"}`)}, {Type: FactPortalRedirectUpserted, Payload: json.RawMessage(`{"id":"a","note":"updated"}`)}, {Type: FactNonProdContextUpdated, Payload: json.RawMessage(`{"enabled":true}`)}}
	v, err := ProjectPortal(facts)
	if err != nil || len(v.Redirects) != 2 || v.Redirects[0].Note != "updated" || !v.Context.Enabled {
		t.Fatal(v, err)
	}
	a, _ := json.Marshal(v)
	again, _ := ProjectPortal(facts)
	b, _ := json.Marshal(again)
	if !bytes.Equal(a, b) {
		t.Fatal("重放不一致")
	}
	v, err = ProjectPortal(append(facts, Fact{Type: FactPortalRedirectDeleted, Payload: json.RawMessage(`{"id":"a"}`)}))
	if err != nil || len(v.Redirects) != 1 || v.Redirects[0].ID != "b" {
		t.Fatal(v, err)
	}
}
