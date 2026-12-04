package bff

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/store"
)

func TestBacklogAuditKeepsLockedInputAndMarksLegacyEvidenceMissing(t *testing.T) {
	s, run, path := backlogRecoveryFixture(t)
	backlogFact(t, s.Log, run.UnitID, store.FactBacklogRunStarted, map[string]string{"id": run.ID})
	backlogFact(t, s.Log, run.UnitID, store.FactBacklogRunFinished, store.BacklogRunResultRecord{
		BacklogRunExecution: store.BacklogRunExecution{
			ID: run.ID, Stage: "ready", Commit: "legacy-commit", ImageDigest: "legacy-image", PreviewReady: true,
		},
		PreviewTarget: "http://127.0.0.1:49152",
	})
	sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("历史审计不应访问运行环境：%s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(sidecar.Close)
	s.Dapr = dapr.New(sidecar.URL)
	unitFacts, registryFacts := mustFacts(t, s, run.UnitID), mustFacts(t, s, unitsLog)

	url := path + "/audit"
	reply := signedRequest(t, s, http.MethodGet, url, RoleSA, nil)
	var report struct {
		RunID            string
		Snapshot         *store.BacklogSnapshot
		ConfirmationSeq  int
		ProductionStatus string
		Timeline         store.BacklogRunTimeline
	}
	if reply.Code != http.StatusOK || json.Unmarshal(reply.Body.Bytes(), &report) != nil {
		t.Fatalf("读取审计失败：%d %s", reply.Code, reply.Body)
	}
	if report.RunID != run.ID || report.Snapshot == nil || report.Snapshot.Seq != run.SnapshotSeq ||
		report.Snapshot.Hash != run.SnapshotHash || !reflect.DeepEqual(report.Snapshot.Pins, run.Inputs) ||
		report.ConfirmationSeq != run.ConfirmationSeq {
		t.Fatalf("审计没有绑定本轮锁定输入：%+v", report)
	}
	if report.ProductionStatus != "unknown" {
		t.Fatalf("无发布关联事实时生产状态应为未知：%+v", report)
	}
	nodes := map[string]string{}
	for _, step := range report.Timeline.Steps {
		nodes[step.ID] = step.State
	}
	if nodes["request"] != "passed" || nodes["commit"] != "unknown" || nodes["runtime"] != "unknown" {
		t.Fatalf("历史汇总缺少节点凭据，不能据此标绿：%v", nodes)
	}
	if payload := reply.Body.String(); strings.Contains(payload, "127.0.0.1") || strings.Contains(payload, "legacy-commit") {
		t.Fatalf("审计暴露了内部地址或未核实凭据：%s", payload)
	}
	foreignScope := strings.Replace(url, "/"+run.GenerationID+"/", "/other-generation/", 1)
	if denied := signedRequest(t, s, http.MethodGet, foreignScope, RoleSA, nil); denied.Code != http.StatusNotFound {
		t.Fatalf("其他生成批次查询到原执行：%d %s", denied.Code, denied.Body)
	}
	if !reflect.DeepEqual(mustFacts(t, s, run.UnitID), unitFacts) ||
		!reflect.DeepEqual(mustFacts(t, s, unitsLog), registryFacts) {
		t.Fatal("审计读取改写了账本")
	}
}

func TestBacklogAuditFindsExactRunOnlyInItsProject(t *testing.T) {
	s, run, _ := backlogRecoveryFixture(t)
	backlogFact(t, s.Log, projectsLog, store.FactProjectCreated, map[string]string{"id": run.ProjectID, "name": "验收项目"})
	path := "/api/projects/" + run.ProjectID + "/backlog-audit"
	for _, query := range []string{"", "?runId=" + run.ID} {
		reply := signedRequest(t, s, http.MethodGet, path+query, RoleDA, nil)
		var result struct {
			Runs []struct{ UnitID, RunID, GenerationID string }
		}
		if reply.Code != http.StatusOK || json.Unmarshal(reply.Body.Bytes(), &result) != nil || len(result.Runs) != 1 {
			t.Fatalf("项目审计没有返回本项目的执行摘要：%d %s", reply.Code, reply.Body)
		}
		row := result.Runs[0]
		if row.UnitID != run.UnitID || row.RunID != run.ID || row.GenerationID != run.GenerationID ||
			strings.Contains(reply.Body.String(), "snapshotHash") {
			t.Fatalf("索引未能指向范围完整的执行摘要：%s", reply.Body)
		}
	}
	if reply := signedRequest(t, s, http.MethodGet, path+"?runId="+run.ID+"-other", RoleDA, nil); reply.Code != http.StatusNotFound {
		t.Fatalf("不存在的执行应返回 404：%d %s", reply.Code, reply.Body)
	}
	if reply := signedRequest(t, s, http.MethodGet, "/api/projects/other/backlog-audit?runId="+run.ID, RoleDA, nil); reply.Code != http.StatusNotFound {
		t.Fatalf("项目外不能检索原执行：%d %s", reply.Code, reply.Body)
	}
	anonymous := httptest.NewRecorder()
	s.Handler().ServeHTTP(anonymous, httptest.NewRequest(http.MethodGet, path, nil))
	if anonymous.Code != http.StatusForbidden {
		t.Fatalf("缺少签名会话时不应提供审计索引：%d %s", anonymous.Code, anonymous.Body)
	}
}

func TestBacklogAuditReadsRemovedUnitWithoutGivingAnotherProjectAccess(t *testing.T) {
	s, run, path := backlogRecoveryFixture(t)
	backlogFact(t, s.Log, projectsLog, store.FactProjectCreated, map[string]string{"id": run.ProjectID, "name": "原项目"})
	backlogFact(t, s.Log, projectsLog, store.FactProjectCreated, map[string]string{"id": "p2", "name": "其他项目"})
	backlogFact(t, s.Log, unitsLog, store.FactUnitRemoved, map[string]any{"id": run.UnitID, "createdSeq": run.RegistrySeq})
	indexPath := "/api/projects/" + run.ProjectID + "/backlog-audit?runId=" + run.ID
	for _, phase := range []string{"removed", "registered under another project"} {
		if phase == "registered under another project" {
			backlogFact(t, s.Log, unitsLog, store.FactUnitCreated, map[string]string{
				"id": run.UnitID, "name": "其他项目的登记", "proj": "p2", "kind": "pbc",
			})
		}
		for _, endpoint := range []string{indexPath, path + "/audit"} {
			reply := signedRequest(t, s, http.MethodGet, endpoint, RoleSA, nil)
			if reply.Code != http.StatusOK || !strings.Contains(reply.Body.String(), run.ID) {
				t.Fatalf("%s 后的原项目证据无法查询：%d %s", phase, reply.Code, reply.Body)
			}
			other := strings.Replace(endpoint, "/projects/"+run.ProjectID+"/", "/projects/p2/", 1)
			reply = signedRequest(t, s, http.MethodGet, other, RoleSA, nil)
			if reply.Code != http.StatusNotFound {
				t.Fatalf("%s 后，本轮执行仍不属于其他项目：%d %s", phase, reply.Code, reply.Body)
			}
		}
	}
}

func TestBacklogAuditDoesNotExposeFailedProbeAddress(t *testing.T) {
	s, run, path := backlogRecoveryFixture(t)
	backlogFact(t, s.Log, run.UnitID, store.FactBacklogRunStarted, map[string]string{"id": run.ID})
	backlogFact(t, s.Log, run.UnitID, store.FactBacklogRunFinished, store.BacklogRunResultRecord{
		BacklogRunExecution: store.BacklogRunExecution{
			ID: run.ID, Stage: "runtime", Error: "GET http://127.0.0.1:49152/healthz: connection refused",
		},
	})
	reply := signedRequest(t, s, http.MethodGet, path+"/audit", RoleSA, nil)
	if reply.Code != http.StatusOK || !strings.Contains(reply.Body.String(), "RUNTIME_FAILED") ||
		strings.Contains(reply.Body.String(), "127.0.0.1") {
		t.Fatalf("审计应只公开运行失败类别：%d %s", reply.Code, reply.Body)
	}
}
