package store

import (
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
)

func TestBacklogTaskConfirmationRequiresGuardAndKeepsLegacyReplay(t *testing.T) {
	const project = "p1"
	for _, unit := range []string{"fee", UnitsLog} {
		t.Run(unit, func(t *testing.T) {
			generation := factOf(t, 1, FactBacklogGenerationRequested, BacklogGenerationRequest{
				ID: "generation-1", ProjectID: project, UnitID: unit, RegistrySeq: 1, SnapshotSeq: 4, SnapshotHash: "snapshot-4",
			})
			generation.Hash = "reservation"
			finish := factOf(t, 2, FactBacklogGenerationFinished, BacklogGenerationResult{
				ID: "generation-1", Draft: &domain.BacklogDraft{BacklogPlan: domain.BacklogPlan{Stories: []domain.BacklogStory{{ID: "US-001"}}}},
			})
			confirmation := factOf(t, 3, FactBacklogGenerationConfirmed, backlogGenerationConfirmRecord{
				ID: "generation-1", Snapshot: domain.BacklogConfirmedSnapshot{Seq: 4, Hash: "snapshot-4"},
			})
			confirmation.OpID, confirmation.Hash = guardedAttemptPrefix+"test", "confirmation"
			generationProof := factOf(t, 1, FactBacklogGenerationGuard, AppendProof{Ledger: unit, Seq: generation.Seq, Hash: generation.Hash})
			confirmationProof := factOf(t, 4, FactBacklogGenerationGuard, AppendProof{Ledger: unit, Seq: confirmation.Seq, Hash: confirmation.Hash})
			request := BacklogRunRequest{
				GenerationID: "generation-1", ProjectID: project, UnitID: unit, RegistrySeq: 1,
				SnapshotSeq: 4, SnapshotHash: "snapshot-4", ConfirmationSeq: confirmation.Seq,
				TaskContractVersion: BacklogTaskContractV1,
			}
			draft := func(confirmed Fact, proof bool) *domain.BacklogDraft {
				t.Helper()
				facts := []Fact{generation, finish, confirmed}
				registry := []Fact{generationProof}
				if unit == UnitsLog {
					registry = facts
				}
				if proof {
					registry = append(registry, confirmationProof)
				}
				if unit == UnitsLog {
					facts = registry
				}
				view, err := request.ConfirmedDraft(UnitsLog, registry, facts)
				if err != nil {
					t.Fatal(err)
				}
				return view
			}
			if got := draft(confirmation, false); got != nil {
				t.Fatal("只落在单元账本的确认不能驱动执行")
			}
			if got := draft(confirmation, true); got == nil || len(got.Stories) != 1 {
				t.Fatalf("双边确认必须能回放；同链凭据可以在确认序号之后：%+v", got)
			}
			confirmation.OpID = ""
			if got := draft(confirmation, false); got == nil {
				t.Fatal("旧版无凭据确认应仍可回放")
			}
		})
	}
}
