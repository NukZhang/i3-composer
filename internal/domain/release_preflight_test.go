package domain

import (
	"slices"
	"strings"
	"testing"
)

func TestReleasePreflight(t *testing.T) {
	var in ReleasePreflightInput
	for _, id := range []string{"cc", "bb", "aa"} {
		m := CapabilityManifest{Metadata: ManifestMetadata{ID: id, Slug: id}}
		in.Candidates = append(in.Candidates, ReleaseCandidate{id, &m, []Gate{{OK: true}}})
		in.Nodes = append(in.Nodes, BlueprintNode{ID: id})
	}
	in.Edges = []BlueprintEdge{{From: "cc", To: "bb"}, {From: "bb", To: "aa"}}
	a, b, c := in.Candidates[2].Manifest, in.Candidates[1].Manifest, in.Candidates[0].Manifest
	a.EastWest.Pubsub.Publishes = []ManifestPublish{{Topic: "asset"}}
	b.EastWest.Pubsub.Subscribes = []ManifestSubscribe{{Topic: "asset", DeadLetterTopic: "dlq"}}
	check := func(index int, status string) {
		t.Helper()
		report := EvaluateReleasePreflight(in)
		if len(report.Checks) != 4 || report.Checks[index].Status != status || report.Passed != (status == "pass") {
			t.Fatalf("%+v", report)
		}
	}
	check(0, "pass")
	if !slices.Equal(EvaluateReleasePreflight(in).DeployOrder, []string{"aa", "bb", "cc"}) {
		t.Fatal("拓扑序错误")
	}
	in.Edges = append(in.Edges, BlueprintEdge{From: "aa", To: "cc"})
	check(0, "fail")
	in.Edges = in.Edges[:2]
	c.NorthSouth.Routes = []ManifestRoute{{Method: "GET", ExternalPath: "/api/conflict/{id}"}}
	b.NorthSouth.Routes = []ManifestRoute{{Method: "GET", ExternalPath: "/api/conflict/{code}"}}
	check(1, "fail")
	b.NorthSouth.Prefix = "/other"
	check(1, "pass")
	in.Candidates[0].Manifest = nil
	check(1, "unknown")
	in.Candidates[0].Manifest = c
	in.Candidates = in.Candidates[:2]
	check(0, "fail")
	in.Nodes[2].Online = true
	check(2, "fail")
	in.Active = []CapabilityManifest{*a}
	check(2, "pass")
	b.EastWest.Pubsub.Subscribes[0].DeadLetterTopic = ""
	check(2, "fail")
	b.EastWest.Pubsub.Subscribes[0].DeadLetterTopic = "dlq"
	in.Candidates[0].Gates[0].Unknown = true
	check(3, "unknown")
}
func TestReleasePreflightManifest(t *testing.T) {
	m, err := ParseReleaseManifest([]byte(maintenanceManifest))
	if err != nil || len(m.EastWest.Pubsub.Subscribes) != 1 {
		t.Fatal(err)
	}
	raw, _, _ := strings.Cut(maintenanceManifest, "eastWest:")
	m, err = ParseReleaseManifest([]byte(raw + "events:\n  publishes: [{topic: asset}]\n"))
	if err != nil || m.EastWest.Pubsub.Publishes[0].Topic != "asset" {
		t.Fatal(err)
	}
}
