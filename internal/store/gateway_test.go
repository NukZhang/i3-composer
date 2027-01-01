package store

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestProjectGatewayReplay(t *testing.T) {
	var facts []Fact
	for _, v := range []GatewayRecord{{ProjectID: "a", Env: "SIT", BundleDigest: "first"}, {ProjectID: "b", Env: "SIT"}, {ProjectID: "a", Env: "UAT"}, {ProjectID: "a", Env: "SIT", BundleDigest: "second"}} {
		data, _ := json.Marshal(v)
		facts = append(facts, Fact{Type: FactGatewayReconciled, Payload: data})
	}
	facts = append(facts, Fact{Type: FactGatewayRolledBack, Payload: facts[0].Payload}, Fact{Type: "other"})
	state, e := ProjectGatewayState(facts, "a", "SIT", "")
	again, _ := ProjectGatewayState(facts, "a", "SIT", "")
	if e != nil || len(state.History) != 3 || state.Latest.BundleDigest != "first" || !reflect.DeepEqual(state, again) {
		t.Fatal(e, state)
	}
}
