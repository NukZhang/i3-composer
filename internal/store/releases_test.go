package store

import (
	"encoding/json"
	"testing"
)

func releaseFact(t *testing.T, typ string, payload any) Fact {
	t.Helper()
	b, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return Fact{Type: typ, Payload: b}
}

func TestProjectReleases(t *testing.T) {
	facts := []Fact{
		releaseFact(t, FactReleaseBatch, map[string]any{
			"id": "REL-1", "proj": "p1", "env": "SIT", "mode": "full", "by": "SA", "at": "11-25 10:00",
			"units": []map[string]any{
				{"id": "dun", "name": "催缴策略", "kind": "pbc", "tag": "v2.0.0", "commit": "1.0.1", "digest": "sha256:a", "binary": true, "url": "http://x", "status": "deployed"},
				{"id": "qa", "name": "交付质检 Agent", "kind": "agent", "tag": "v1.0.0", "commit": "1.0.1", "digest": "sha256:b", "binary": false, "status": "activated"},
			},
		}),
		releaseFact(t, FactReleaseRollback, map[string]any{"id": "REL-1", "by": "SA", "at": "11-25 11:00"}),
		releaseFact(t, FactReleaseBatch, map[string]any{
			"id": "REL-2", "proj": "p1", "env": "生产", "mode": "gray",
			"units": []map[string]any{{"id": "dun", "name": "催缴策略", "tag": "v2.0.0"}},
		}),
	}
	v, err := ProjectReleases(facts)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Batches) != 2 {
		t.Fatalf("批次应新的在前、共 2 个：%+v", v.Batches)
	}
	if v.Batches[0].ID != "REL-2" {
		t.Errorf("第一个应是 REL-2：%s", v.Batches[0].ID)
	}
	b := v.Batches[1]
	if b.Status != "rolledback" || b.RollbackAt == "" {
		t.Errorf("REL-1 应记为已回滚：%+v", b)
	}
	if len(b.Units) != 2 || b.Units[1].URL != "" {
		t.Errorf("Agent 产物不该有 URL：%+v", b.Units)
	}
	if v.Batches[0].Status != "active" {
		t.Errorf("REL-2 应是 active：%s", v.Batches[0].Status)
	}
}

func TestProjectReleasesEmpty(t *testing.T) {
	v, err := ProjectReleases(nil)
	if err != nil {
		t.Fatal(err)
	}
	if v.Batches == nil {
		t.Fatal("空账本应给空数组而不是 null（前端要直接 map）")
	}
	if len(v.Batches) != 0 {
		t.Fatalf("不应有批次：%+v", v.Batches)
	}
}

func TestLegacyReleaseFactsCannotChangeRemoteBatchWithSameNumber(t *testing.T) {
	const releaseID = "REL-1"
	facts := []Fact{
		releaseFact(t, FactReleaseBatch, ReleaseBatch{ID: releaseID, Proj: "remote", Status: "pending",
			Remote: &RemoteRelease{ProjectID: 3}, Units: []ReleaseUnit{{ID: "remote-pbc"}}}),
		releaseFact(t, FactReleaseBatch, ReleaseBatch{ID: releaseID, Proj: "local",
			Units: []ReleaseUnit{{ID: "local-pbc"}}}),
		releaseFact(t, FactReleaseProgress, map[string]string{"id": releaseID, "url": "http://local"}),
		releaseFact(t, FactReleaseFailed, map[string]string{"id": releaseID, "reason": "local process failed"}),
		releaseFact(t, FactReleaseRollback, map[string]string{"id": releaseID}),
	}
	view, err := ProjectReleases(facts)
	if err != nil {
		t.Fatal(err)
	}
	if view.Batches[0].Status != "rolledback" || view.Batches[1].Status != "pending" || view.Batches[1].Units[0].URL != "" {
		t.Fatalf("legacy release facts changed the wrong project: %+v", view.Batches)
	}
}

func TestDeployRollbackMatchesBatchAtSharedURL(t *testing.T) {
	const address = "http://192.0.2.1:18081"
	facts := []Fact{
		releaseFact(t, FactDeploySucceeded, Deploy{URL: address, Batch: "old", Status: "success"}),
		releaseFact(t, FactDeploySucceeded, Deploy{URL: address, Batch: "restored", Status: "success"}),
		releaseFact(t, FactDeployRolledback, map[string]string{"url": address, "batch": "old"}),
	}
	view, err := Project("material-master", facts)
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Deploys) != 2 || view.Deploys[0].Status != "rolledback" || view.Deploys[1].Status != "success" {
		t.Fatalf("回滚撤销了错误的部署批次：%+v", view.Deploys)
	}
}

func TestProjectReleasesRollbackIsScopedToProject(t *testing.T) {
	var facts []Fact
	for _, project := range []string{"p1", "p2"} {
		facts = append(facts, releaseFact(t, FactReleaseBatch, ReleaseBatch{
			ID: "REL-1", Proj: project, Env: "SIT", Units: []ReleaseUnit{{ID: project + "-unit"}},
		}))
	}
	facts = append(facts, releaseFact(t, FactReleaseRollback, map[string]any{"id": "REL-1", "proj": "p1"}))
	view, err := ProjectReleases(facts)
	if err != nil {
		t.Fatal(err)
	}
	if view.Batches[0].Status != "active" || view.Batches[1].Status != "rolledback" {
		t.Fatalf("只应回滚项目 p1 的批次，实际 %+v", view.Batches)
	}
}

// progress 要按单元认领，不能按「第一个还没 URL 的」填（#41 自测发现）：
// 批次里 Agent 排在前面时（它不部署、不发 progress），PBC 的地址会被填到 Agent 名下，
// 真正部署的那个单元读出来 URL 是空——回滚按 URL 判空跳过它，进程就留在机器上了。
func TestReleaseProgressClaimsNamedUnit(t *testing.T) {
	rv, err := ProjectReleases([]Fact{
		releaseFact(t, FactReleaseBatch, map[string]any{
			"id": "REL-9", "proj": "p1", "env": "SIT", "mode": "full",
			"units": []map[string]any{
				{"id": "qa", "kind": "agent", "binary": false},
				{"id": "dun", "kind": "pbc", "binary": true},
			},
		}),
		releaseFact(t, FactReleaseProgress, map[string]any{"id": "REL-9", "unit": "dun", "url": "http://dun", "at": "x"}),
	})
	if err != nil {
		t.Fatal(err)
	}
	b := rv.Batches[0]
	if b.Units[0].URL != "" || b.Units[0].Status == "deployed" {
		t.Fatalf("progress 不该落到没部署的 Agent 上：%+v", b.Units[0])
	}
	if b.Units[1].URL != "http://dun" || b.Units[1].Status != "deployed" {
		t.Fatalf("PBC 应认领自己的部署地址：%+v", b.Units[1])
	}
}

func TestRemoteReleaseReplaysActiveVersionAndRollback(t *testing.T) {
	unit := ReleaseUnit{ID: "material-pilot", Commit: "1.0.1"}
	first := ReleaseBatch{ID: "REL-1", Proj: "pilot", Env: "SIT", Status: "pending", Units: []ReleaseUnit{unit},
		Remote: &RemoteRelease{ProjectID: 7, Ref: "i3-sit-first", PublicURL: "http://192.0.2.8:18081"}}
	second := first
	second.ID = "REL-2"
	second.Units = []ReleaseUnit{{ID: unit.ID, Commit: "1.0.2"}}
	rollback := first
	rollback.ID = "REL-3"
	rollback.Remote = &RemoteRelease{ProjectID: 7, Ref: "i3-sit-rollback", PublicURL: first.Remote.PublicURL, RollbackOf: second.ID}
	facts := []Fact{
		releaseFact(t, FactReleaseBatch, first),
		releaseFact(t, FactReleaseRemote, RemoteReleaseUpdate{ID: first.ID, Proj: first.Proj, Phase: "deployed"}),
		releaseFact(t, FactReleaseBatch, second),
		releaseFact(t, FactReleaseRemote, RemoteReleaseUpdate{ID: second.ID, Proj: second.Proj, Phase: "deployed"}),
		releaseFact(t, FactReleaseBatch, rollback),
		releaseFact(t, FactReleaseRemote, RemoteReleaseUpdate{ID: rollback.ID, Proj: rollback.Proj, Phase: "deployed"}),
	}
	got, err := ProjectReleases(facts)
	if err != nil {
		t.Fatal(err)
	}
	if got.Batches[0].Status != "active" || got.Batches[0].Units[0].URL != first.Remote.PublicURL ||
		got.Batches[1].Status != "rolledback" || got.Batches[2].Status != "superseded" {
		t.Fatalf("远端批次状态不正确：%+v", got.Batches)
	}
}

// 晋级批次带 sourceBatch（#IL2RJ0）：新事实能重放出来；没有这个字段的老事实重放结果不变。
func TestProjectReleasesSourceBatch(t *testing.T) {
	facts := []Fact{
		releaseFact(t, FactReleaseBatch, map[string]any{
			"id": "REL-1", "proj": "p1", "env": "SIT", "mode": "full", "by": "SA", "at": "11-25 10:00",
			"units": []map[string]any{{"id": "u1", "name": "u1", "kind": "pbc", "tag": "v1", "commit": "1", "digest": "sha256:a"}},
		}),
		releaseFact(t, FactReleaseBatch, map[string]any{
			"id": "REL-2", "proj": "p1", "env": "UAT", "mode": "full", "by": "SA", "at": "11-25 11:00",
			"sourceBatch": "REL-1",
			"units":       []map[string]any{{"id": "u1", "name": "u1", "kind": "pbc", "tag": "v1", "commit": "1", "digest": "sha256:a"}},
		}),
	}
	v, err := ProjectReleases(facts)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Batches) != 2 {
		t.Fatalf("应有两个批次：%+v", v.Batches)
	}
	if v.Batches[1].ID != "REL-1" || v.Batches[1].SourceBatch != "" || v.Batches[1].Status != "active" {
		t.Fatalf("老事实重放应保持原样、sourceBatch 为空：%+v", v.Batches[1])
	}
	if v.Batches[0].ID != "REL-2" || v.Batches[0].SourceBatch != "REL-1" {
		t.Fatalf("晋级批次应记来源批次：%+v", v.Batches[0])
	}
}
