package store

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
)

func TestProjectReleasesMultiRemote(t *testing.T) {
	var facts []Fact
	appendFact := func(kind string, payload any) {
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		facts = append(facts, Fact{Type: kind, Payload: raw})
	}
	batch := func(id, env, rollback string, ids ...string) {
		b := ReleaseBatch{ID: id, Proj: "p", Env: env, Status: "pending", Remote: &RemoteRelease{Provider: "ssh", PublicURL: "legacy", RollbackOf: rollback}}
		update := RemoteReleaseUpdate{ID: id, Proj: "p", Phase: "deployed", UnitURLs: map[string]string{}, UnitDigests: map[string]string{}}
		for _, u := range ids {
			b.Units = append(b.Units, ReleaseUnit{ID: u})
			if len(ids) > 1 {
				update.UnitURLs[u] = "https://" + u
				update.UnitDigests[u] = "digest-" + u
			}
		}
		appendFact(FactReleaseBatch, b)
		appendFact(FactReleaseRemote, update)
	}
	batch("old", "SIT", "", "a", "b")
	batch("other", "UAT", "", "a")
	batch("legacy", "SIT", "", "c")
	batch("new", "SIT", "legacy", "a", "c", "d")
	v, err := ProjectReleases(facts)
	if err != nil {
		t.Fatal(err)
	}
	again, _ := ProjectReleases(facts)
	if !reflect.DeepEqual(v, again) {
		t.Fatal("重放不同")
	}
	for i, status := range []string{"active", "rolledback", "active", "superseded"} {
		b := v.Batches[i]
		if b.Status != status {
			t.Fatal(b)
		}
		for _, u := range b.Units {
			if status != "active" && u.Status != status {
				t.Fatal(u)
			}
			if status == "active" && u.Status != "deployed" {
				t.Fatal(u)
			}
			if len(b.Units) == 1 && u.URL != "legacy" {
				t.Fatal(u)
			}
			if len(b.Units) > 1 && (u.URL != "https://"+u.ID || u.ImageDigest != "digest-"+u.ID) {
				t.Fatal(u)
			}
		}
	}
	appendFact(FactReleaseRemote, RemoteReleaseUpdate{ID: "new", Proj: "p", Phase: "rolledback"})
	v, _ = ProjectReleases(facts)
	for _, u := range v.Batches[0].Units {
		if u.Status != "rolledback" {
			t.Fatal(u)
		}
	}
}

func TestCheckpointMultiRemoteEverySplit(t *testing.T) {
	s, _, _ := checkpointStore(t)
	ctx := t.Context()
	var facts []Fact
	add := func(kind string, payload any) {
		t.Helper()
		if _, err := s.Append(ctx, "releases", kind, "seed", payload); err != nil {
			t.Fatal(err)
		}
		var err error
		facts, err = s.Load(ctx, "releases")
		if err != nil {
			t.Fatal(err)
		}
		want, err := ProjectReleases(facts)
		if err != nil {
			t.Fatal(err)
		}
		got, err := s.LoadReleasesView(ctx)
		if err != nil {
			t.Fatal(err)
		}
		assertCheckpointEqual(t, want, got)
	}

	for _, id := range []string{"first", "second"} {
		b := ReleaseBatch{ID: id, Proj: "p", Env: "SIT", Status: "pending",
			Remote: &RemoteRelease{Provider: "ssh", DeployMode: "ssh", EnvID: "SIT", UnitImages: map[string]string{}, UnitDigests: map[string]string{}}}
		for i, name := range []string{"asset", "maint", "energy"} {
			digest := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(id+"/"+name)))
			u := ReleaseUnit{ID: name, DeployOrder: i + 1, ImageRef: "registry/team/" + name + "@" + digest, ImageDigest: digest, ManifestDigest: fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(name)))}
			b.Units = append(b.Units, u)
			b.Remote.UnitImages[name] = u.ImageRef
			b.Remote.UnitDigests[name] = u.ImageDigest
		}
		add(FactReleaseBatch, b)
		add(FactReleaseRemote, RemoteReleaseUpdate{ID: id, Proj: "p", Phase: "deployed",
			UnitStatuses: map[string]string{"asset": "deployed", "maint": "deployed", "energy": "deployed"},
			UnitURLs:     map[string]string{"asset": "https://sit/asset", "maint": "https://sit/maint", "energy": "https://sit/energy"}})
	}
	add(FactReleaseRemote, RemoteReleaseUpdate{ID: "second", Proj: "p", Phase: "rolledback"})

	// 强制经过序列化边界，防止快照读取失败后回退全量重放掩盖增量路径的问题。
	want, err := ProjectReleases(facts)
	if err != nil {
		t.Fatal(err)
	}
	for k := 0; k <= len(facts); k++ {
		_, snap, err := projectReleasesIncremental(nil, "releases", facts[:k])
		if err != nil {
			t.Fatal(k, err)
		}
		var base releasesCheckpointSnapshot
		if err := json.Unmarshal(checkpointJSON(t, snap), &base); err != nil {
			t.Fatal(k, err)
		}
		got, _, err := projectReleasesIncremental(&base, "releases", facts[k:])
		if err != nil {
			t.Fatal(k, err)
		}
		assertCheckpointEqual(t, want, got)
	}
}
