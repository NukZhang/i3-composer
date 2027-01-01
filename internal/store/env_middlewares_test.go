package store

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestProjectEnvMiddlewares(t *testing.T) {
	var facts []Fact
	add := func(typ, env, host string) {
		raw, _ := json.Marshal(EnvMiddlewareConfig{Env: env, Kind: "redis", Host: host})
		facts = append(facts, Fact{Type: typ, Payload: raw})
	}
	add(FactEnvMiddlewareSaved, "SIT", "a")
	add(FactEnvMiddlewareSaved, "UAT", "b")
	add(FactEnvMiddlewareSaved, "SIT", "c")
	add("unrelated", "SIT", "d")
	got := ProjectEnvMiddlewares(facts)
	if got["SIT"]["redis"].Host != "c" || !reflect.DeepEqual(got, ProjectEnvMiddlewares(facts)) {
		t.Fatal(got)
	}
	add(FactEnvMiddlewareRemoved, "SIT", "")
	after := ProjectEnvMiddlewares(facts)
	if len(after) != 1 || after["UAT"]["redis"].Host != "b" || got["SIT"]["redis"].Host != "c" {
		t.Fatal(after)
	}
}
