package store

import (
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
)

func TestBacklogDraftRejectionRequiresExactGuardAndRevision(t *testing.T) {
	const project, unit, registry = "p1", "fee", "units"
	request := factOf(t, 1, FactBacklogGenerationRequested, BacklogGenerationRequest{ID: "draft", ProjectID: project, UnitID: unit})
	finished := factOf(t, 2, FactBacklogGenerationFinished, BacklogGenerationResult{ID: "draft", Draft: &domain.BacklogDraft{}})
	otherRevision, initialRevision := 7, 0
	wrong := factOf(t, 3, FactBacklogGenerationRejected, backlogGenerationRejectRecord{
		ID: "draft", Action: BacklogDraftAction{Opinion: "wrong revision", ExpectedRevision: &otherRevision},
	})
	reject := factOf(t, 4, FactBacklogGenerationRejected, backlogGenerationRejectRecord{
		ID: "draft", Action: BacklogDraftAction{Opinion: "needs changes", ExpectedRevision: &initialRevision},
	})
	prove := func(seq int, fact Fact) Fact {
		return factOf(t, seq, FactBacklogGenerationGuard, AppendProof{Ledger: unit, Seq: fact.Seq, Hash: fact.Hash})
	}
	proofs := []Fact{prove(1, request), prove(2, wrong)}
	replay := func() BacklogGeneration {
		t.Helper()
		jobs, err := ProjectBacklogGenerations(project, unit, registry, proofs, []Fact{request, finished, wrong, reject})
		if err != nil || len(jobs) != 1 {
			t.Fatalf("replay: %+v, %v", jobs, err)
		}
		return jobs[0]
	}
	if job := replay(); job.Rejection != nil || len(job.HumanActions) != 0 {
		t.Fatalf("unproved or stale rejection accepted: %+v", job)
	}
	proofs = append(proofs, prove(3, reject))
	job := replay()
	if job.Rejection == nil || job.Rejection.Seq != reject.Seq || job.Revision != 0 || job.Confirmed != 0 ||
		len(job.HumanActions) != 1 || job.HumanActions[0].Before != "#2" || job.HumanActions[0].After != "#2" {
		t.Fatalf("proved rejection failed to retain the original draft version: %+v", job)
	}
}
