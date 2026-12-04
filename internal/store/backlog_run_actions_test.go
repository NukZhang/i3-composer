package store

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
)

func TestBacklogHumanStageRetryProjectsOnlyAcceptedParentAndChild(t *testing.T) {
	l := newBacklogStageRetryLedger(t, "check", false)
	retry := func(id string) Fact {
		return l.append(FactBacklogRunRetry, map[string]any{
			"id": id, "parentRunId": l.run.ID, "previousFinishedSeq": l.previous.Seq,
			"stage": "check", "opinion": "recheck source",
		})
	}
	retry("unproved-child")
	fact := retry("accepted-child")
	l.prove(FactBacklogRunVersionGuard, fact)
	l.prove(FactBacklogRunVersionGuard, retry("duplicate-child"))
	want := BacklogHumanAction{Seq: fact.Seq, At: fact.At, Role: fact.Actor, Kind: "run.retried",
		Opinion: "recheck source", Before: l.run.ID + " " + BacklogVersionSeq(l.previous.Seq),
		After: "accepted-child", Subject: "check"}
	for _, id := range []string{l.run.ID, "accepted-child"} {
		run := l.project(id)
		if !reflect.DeepEqual(run.HumanActions, []BacklogHumanAction{want}) {
			t.Fatalf("%s audit action = %+v, want %+v", id, run.HumanActions, want)
		}
		view, err := json.Marshal(run)
		if err != nil || bytes.Contains(view, []byte("recheck source")) {
			t.Fatalf("ordinary run JSON exposed a private audit opinion: %s, %v", view, err)
		}
	}
}

func TestBacklogHumanRuntimeRetryTracksActualAttemptChain(t *testing.T) {
	l := newBacklogRuntimeRetryLedger(t, false)
	retry := func(attempt string, previous int, opinion string) Fact {
		return l.append(FactBacklogRunRuntimeRetry, map[string]any{
			"id": l.run.ID, "attemptId": attempt, "previousFinishedSeq": previous, "opinion": opinion,
		})
	}
	first := retry("attempt-one", l.previous.Seq, "first attempt")
	l.prove(FactBacklogRunVersionGuard, first)
	l.prove(FactBacklogRunVersionGuard, l.runtimeStage("attempt-one"))
	failure := l.failure
	failure.RuntimeAttemptID = "attempt-one"
	terminal := l.append(FactBacklogRunFinished, failure)
	l.prove(FactBacklogRunVersionGuard, retry("obsolete-attempt", l.previous.Seq, "wrong sequence"))
	second := retry("attempt-two", terminal.Seq, "")
	l.prove(FactBacklogRunVersionGuard, second)
	want := []BacklogHumanAction{
		{Seq: first.Seq, At: first.At, Role: first.Actor, Kind: "runtime.retried", Opinion: "first attempt",
			Before: l.run.ID + " " + BacklogVersionSeq(l.previous.Seq), After: "attempt-one", Subject: l.run.ID},
		{Seq: second.Seq, At: second.At, Role: second.Actor, Kind: "runtime.retried",
			Before: "attempt-one " + BacklogVersionSeq(terminal.Seq), After: "attempt-two", Subject: l.run.ID},
	}
	if got := l.project(l.run.ID).HumanActions; !reflect.DeepEqual(got, want) {
		t.Fatalf("runtime audit actions = %+v, want %+v", got, want)
	}
}

func TestBacklogHumanContractDispatchAndManualRespectAcceptedVersions(t *testing.T) {
	run := backlogCommitRun()
	run.ManualTestIDs = []string{"AC-manual"}
	run.TaskContractVersion = 0
	l := &backlogRuntimeRetryLedger{t: t, run: run, registryLog: "units"}
	reservation := l.append(FactBacklogRunRequested, BacklogRunReservation{BacklogRunRequest: run.BacklogRunRequest})
	l.prove(FactBacklogRunGuard, reservation)
	contract := l.append(FactBacklogRunAdmitted, map[string]any{
		"id": run.ID, "contract": domain.BacklogRunContract{}, "opinion": "confirmed inputs",
	})
	l.prove(FactBacklogRunGuard, contract)
	dispatch := func(source int) Fact {
		return l.append("backlog.run.dispatch.retry.requested",
			map[string]any{"id": run.ID, "sourceSeq": source, "opinion": "request dispatch"})
	}
	l.prove(FactBacklogRunVersionGuard, dispatch(reservation.Seq))
	dispatch(contract.Seq)
	accepted := dispatch(contract.Seq)
	l.prove(FactBacklogRunVersionGuard, accepted)
	l.prove(FactBacklogRunVersionGuard, dispatch(contract.Seq))
	l.append(FactBacklogRunStarted, map[string]string{"id": run.ID})
	// 历史运行允许由原终态证明预览通过，不为此补造新版本的镜像事实。
	finished := l.append(FactBacklogRunFinished, BacklogRunResultRecord{
		BacklogRunExecution: BacklogRunExecution{ID: run.ID, Stage: "ready", PreviewReady: true, ImageDigest: "legacy"},
		PreviewTarget:       "http://127.0.0.1:49152",
	})
	manual := l.append(FactBacklogRunManual, BacklogRunManual{ID: run.ID, TestID: "AC-manual", Evidence: "signed paper evidence"})
	private := l.append(FactBacklogRunManual, BacklogRunManualRecord{
		BacklogRunManual: BacklogRunManual{ID: run.ID, TestID: "AC-manual", Evidence: "new public evidence"},
		Opinion:          "private acceptance opinion",
	})
	projected := l.project(run.ID)
	got := projected.HumanActions
	if len(got) != 4 || got[0].Kind != "contract.confirmed" || got[0].Opinion != "confirmed inputs" ||
		got[0].Before != BacklogVersionSeq(reservation.Seq) || got[0].After != BacklogVersionSeq(contract.Seq) ||
		got[1].Kind != "run.dispatch-retried" || got[1].Seq != accepted.Seq ||
		got[1].Before != BacklogVersionSeq(contract.Seq) || got[1].After != BacklogVersionSeq(accepted.Seq) ||
		got[2].Kind != "manual.recorded" || got[2].Opinion != "" ||
		got[2].Before != BacklogVersionSeq(finished.Seq) || got[2].After != BacklogVersionSeq(manual.Seq) ||
		got[3].Kind != "manual.recorded" || got[3].Opinion != "private acceptance opinion" ||
		got[3].Before != BacklogVersionSeq(manual.Seq) || got[3].After != BacklogVersionSeq(private.Seq) ||
		projected.Manual["AC-manual"].Evidence != "new public evidence" {
		t.Fatalf("audit history lacks accepted transition versions: %+v", got)
	}
}
