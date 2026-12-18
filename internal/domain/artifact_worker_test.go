package domain

import "testing"

// 派单表是 BFF 与 Workflow 共用的唯一口径（IL48ZS）。
//
// 这里既锁「每个制品归谁」，也锁「未知制品不落到空串」——空串会让
// ensureWorkerEnabled 以「未知平台员工」拒绝，报错看不出是派单表漏登记。
func TestWorkerForArtifactDispatchTable(t *testing.T) {
	want := map[Artifact]string{
		PRD:     "x-ba",
		Backlog: "x-ba",
		Proto:   "x-ui",
		AD:      "x-architect",
		Code:    "x-fe",
		AT:      "x-qa",
	}
	for tpe, id := range want {
		if got := WorkerForArtifact(tpe); got != id {
			t.Fatalf("WorkerForArtifact(%s) = %q, want %q", tpe, got, id)
		}
	}
	// 每一种制品都必须落在平台员工白名单里：派单表与员工注册表不能各说各话。
	for _, tpe := range Order {
		id := WorkerForArtifact(tpe)
		if !IsPlatformWorker(id) {
			t.Fatalf("制品 %s 被派给非平台员工 %q", tpe, id)
		}
	}
	if got := WorkerForArtifact(Artifact("unknown")); got != "x-fe" {
		t.Fatalf("未知制品应回落 x-fe，实际 %q", got)
	}
}
