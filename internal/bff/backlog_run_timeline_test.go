package bff

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

func TestBacklogHistoricalEvidenceRequiresSessionAndRedactsOnRead(t *testing.T) {
	s, repo, handler, _ := prototypeReviewFixture(t)
	units, err := store.ProjectUnits(mustFacts(t, s, unitsLog))
	if err != nil || len(units.Units) == 0 {
		t.Fatalf("登记投影失败：%+v %v", units, err)
	}
	unit := units.Units[0]
	const credential = "synthetic-test-only"
	const diagnostic = "request failed token=" + credential
	raw := []byte(`{"Action":"output","Output":"request failed token=` + credential + `\n"}` + "\n")
	digest, _, err := repo.Put(raw)
	if err != nil {
		t.Fatal(err)
	}
	reservation := store.BacklogRunReservation{
		BacklogRunRequest: store.BacklogRunRequest{
			ID: "run", ProjectID: unit.Proj, UnitID: unit.ID, RegistrySeq: unit.RegistrySeq, GenerationID: "g", ConfirmationSeq: 12,
		},
		Contract: &domain.BacklogRunContract{},
	}
	if _, err := s.Log.Append(t.Context(), unit.ID, store.FactBacklogRunRequested, "PA", reservation, store.AppendCondition{
		AfterSeq: len(mustFacts(t, s, unit.ID)),
		Guard: &store.AppendGuard{
			Ledger: unitsLog, AfterSeq: len(mustFacts(t, s, unitsLog)), ProofType: store.FactBacklogRunGuard,
		},
	}); err != nil {
		t.Fatal(err)
	}
	backlogFact(t, s.Log, unit.ID, store.FactBacklogRunStarted, map[string]string{"id": "run"})
	backlogFact(t, s.Log, unit.ID, store.FactBacklogRunWorkspace, store.BacklogRunWorkspaceRecord{
		ID: "run", BacklogRunWorkspace: store.BacklogRunWorkspace{Digest: "code", Generator: "go rules"},
	})
	backlogFact(t, s.Log, unit.ID, store.FactBacklogSourceCheck, store.BacklogSourceReportRecord{
		ID: "run", BacklogSourceReport: store.BacklogSourceReport{WorkspaceDigest: "code",
			Steps: []store.BacklogSourceCheck{{Command: "list"}, {Command: "vet"}, {Command: "build"}}},
	})
	backlogFact(t, s.Log, unit.ID, store.FactBacklogTestReport, store.BacklogTestReportRecord{
		ID: "run", BacklogTestReport: store.BacklogTestReport{
			WorkspaceDigest: "code", GenerationID: "g", ConfirmationSeq: 12, LogDigest: digest, Error: diagnostic,
		},
	})
	backlogFact(t, s.Log, unit.ID, store.FactBacklogRunFinished, store.BacklogRunResultRecord{
		BacklogRunExecution: store.BacklogRunExecution{ID: "run", Stage: "tests", Error: diagnostic},
	})
	path := "/api/projects/" + unit.Proj + "/units/" + unit.ID + "/backlog-generations/g/runs"
	denied := prototypeReviewRequest(handler, http.MethodGet, path+"/run/test-log", nil, "", "", nil)
	if denied.Code != http.StatusForbidden {
		t.Fatalf("无签名会话读日志返回 %d", denied.Code)
	}
	log := signedRequest(t, s, http.MethodGet, path+"/run/test-log", RolePA, nil)
	var event struct{ Output string }
	if log.Code != http.StatusOK || !json.Valid(log.Body.Bytes()) ||
		json.Unmarshal(log.Body.Bytes(), &event) != nil || strings.Contains(event.Output, credential) ||
		!strings.HasPrefix(event.Output, "request failed ") || !strings.HasSuffix(event.Output, "\n") {
		t.Fatal("下载应返回仍可解析、保留安全上下文的同一行")
	}
	for _, url := range []string{path, "/api/facts?pbc=" + unit.ID} {
		reply := signedRequest(t, s, http.MethodGet, url, RolePA, nil)
		if reply.Code != http.StatusOK || strings.Contains(reply.Body.String(), credential) ||
			!strings.Contains(reply.Body.String(), "request failed ") {
			t.Fatalf("历史事实或列表没有安全展示诊断：%s，HTTP %d", url, reply.Code)
		}
	}
	stored, err := repo.Get(digest)
	if err != nil || string(stored) != string(raw) {
		t.Fatal("只读保护不能改写已有内容寻址制品")
	}
}
