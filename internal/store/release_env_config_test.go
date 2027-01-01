package store

import (
	"reflect"
	"testing"
)

func TestProjectReleaseEnvConfigs(t *testing.T) {
	a := ReleaseEnvConfig{ProjectID: "p", ID: "a", Order: 10, Name: "A"}
	b := ReleaseEnvConfig{ProjectID: "p", ID: "b", Order: 10, Name: "B"}
	facts := []Fact{releaseFact(t, FactReleaseEnvSaved, b), releaseFact(t, FactReleaseEnvSaved, a), releaseFact(t, FactReleaseEnvSaved, ReleaseEnvConfig{ProjectID: "other", ID: "a"}), releaseFact(t, FactReleaseEnvDisabled, ReleaseEnvConfig{ID: "a", ProjectID: "p"})}
	a.Disabled = true
	for range 2 {
		v, err := ProjectReleaseEnvConfigs(facts, "p")
		if err != nil || !reflect.DeepEqual(v.Envs, []ReleaseEnvConfig{a, b}) {
			t.Fatal(v, err)
		}
	}
}

func TestProjectReleasesGatewayHistory(t *testing.T) {
	b := ReleaseBatch{ID: "b", Proj: "p", Env: "A", Remote: &RemoteRelease{}, Units: []ReleaseUnit{{ID: "x"}}}
	f := releaseFact(t, FactReleaseGatewaySynced, ReleaseGatewaySynced{ID: b.ID, Proj: "p", GatewaySyncReceipt: GatewaySyncReceipt{RouteIDs: []string{"route"}, UnitPublicURLs: map[string]string{"x": "https://app/x"}}})
	f.At = "2026-01-01"
	v, err := ProjectReleases([]Fact{releaseFact(t, FactReleaseBatch, b), f, releaseFact(t, FactReleaseEnvDisabled, ReleaseEnvConfig{ProjectID: "p", Name: "A"})})
	if err != nil || v.Batches[0].Remote.GatewaySyncedAt != f.At || v.Batches[0].Remote.UnitPublicURLs["x"] != "https://app/x" {
		t.Fatal(v, err)
	}
}
