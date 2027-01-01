package store

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestProjectDepWhitelist(t *testing.T) {
	e := DepWhitelistEntry{ID: "1", Ecosystem: "npm", Coord: "dayjs", Version: "1.2.3", License: "MIT", Reason: "日期", CacheReady: true, SHA256: strings.Repeat("a", 64)}
	var facts []Fact
	add := func(kind string) { b, _ := json.Marshal(e); facts = append(facts, Fact{Type: kind, Payload: b}) }
	add(FactDepWhitelistProposed)
	add(FactDepCacheSynced)
	if ProjectDepWhitelist(facts)["1"].CacheReady {
		t.Fatal("未审批不能同步")
	}
	add(FactDepWhitelistApproved)
	add(FactDepCacheSynced)
	v := ProjectDepWhitelist(facts)
	if !v.Ready(e.Dependency()) || !reflect.DeepEqual(v, ProjectDepWhitelist(facts)) {
		t.Fatal(v)
	}
	add(FactDepWhitelistRevoked)
	add(FactDepWhitelistApproved)
	add(FactDepCacheSynced)
	if ProjectDepWhitelist(facts).Ready(e.Dependency()) {
		t.Fatal("撤销不能复活")
	}
	e.ID = "2"
	e.Version = "^1.0"
	add(FactDepWhitelistProposed)
	if len(ProjectDepWhitelist(facts)) != 1 {
		t.Fatal("浮动版本")
	}
}
