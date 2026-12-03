package store

import (
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
)

type backlogRuntimeRetryLedger struct {
	t           *testing.T
	run         BacklogRun
	registryLog string
	facts       []Fact
	proofs      []Fact
	failure     BacklogRunResultRecord
	previous    Fact
}

func newBacklogRuntimeRetryLedger(t *testing.T, shared bool) *backlogRuntimeRetryLedger {
	t.Helper()
	run, artifact := backlogBuildTestRun(t)
	run.Environment = "test"
	build, err := NewBacklogRunBuild(run, artifact)
	if err != nil {
		t.Fatal(err)
	}
	l := &backlogRuntimeRetryLedger{t: t, run: run, registryLog: "units"}
	if shared {
		l.registryLog = run.UnitID
	}
	request := l.append(FactBacklogRunRequested, BacklogRunReservation{
		BacklogRunRequest: run.BacklogRunRequest, Contract: &domain.BacklogRunContract{},
	})
	l.prove(FactBacklogRunGuard, request)
	l.append(FactBacklogRunStarted, map[string]string{"id": run.ID})
	l.append(FactBacklogRunWorkspace, BacklogRunWorkspaceRecord{ID: run.ID, BacklogRunWorkspace: *run.Workspace})
	l.append(FactBacklogSourceCheck, BacklogSourceReportRecord{ID: run.ID, BacklogSourceReport: *run.SourceCheck})
	l.append(FactBacklogTestReport, BacklogTestReportRecord{ID: run.ID, BacklogTestReport: *run.TestReport})
	l.prove(FactBacklogRunVersionGuard, l.append(FactBacklogRunCommitted, run.CommitEvidence))
	l.prove(FactBacklogRunVersionGuard, l.append(FactBacklogRunImageBuilt, build))
	l.append(FactBacklogRunStage, BacklogRunStageRecord{ID: run.ID, Stage: "runtime", State: "running"})
	l.failure = BacklogRunResultRecord{BacklogRunExecution: BacklogRunExecution{
		ID: run.ID, Stage: "runtime", Error: "health probe failed",
		Commit: run.CommitEvidence.Artifact.BundleDigest, AtomicCommit: run.CommitEvidence.Number,
		BuiltImage: artifact.ImageDigest, BinaryDigest: artifact.BinaryDigest,
	}}
	l.previous = l.append(FactBacklogRunFinished, l.failure)
	return l
}

func (l *backlogRuntimeRetryLedger) append(kind string, value any) Fact {
	fact := factOf(l.t, len(l.facts)+1, kind, value)
	fact.At = "time-" + strconv.Itoa(fact.Seq)
	fact.Hash = hashFact(fact)
	l.facts = append(l.facts, fact)
	return fact
}

func (l *backlogRuntimeRetryLedger) prove(kind string, target Fact) {
	payload := AppendProof{Ledger: l.run.UnitID, Seq: target.Seq, Hash: target.Hash}
	if l.registryLog == l.run.UnitID {
		l.append(kind, payload)
	} else {
		l.proofs = append(l.proofs, factOf(l.t, len(l.proofs)+1, kind, payload))
	}
}

func (l *backlogRuntimeRetryLedger) project(id string) BacklogRun {
	l.t.Helper()
	runs, err := ProjectBacklogRuns(l.run.ProjectID, l.run.UnitID, l.registryLog, l.proofs, l.facts)
	if err == nil {
		if i := slices.IndexFunc(runs, func(run BacklogRun) bool { return run.ID == id }); i >= 0 {
			return runs[i]
		}
	}
	l.t.Fatalf("run %q missing from projection: %v", id, err)
	return BacklogRun{}
}

func (l *backlogRuntimeRetryLedger) retry(attempt string, previous int) Fact {
	return l.append(FactBacklogRunRuntimeRetry, BacklogRuntimeRetryRecord{
		ID: l.run.ID, AttemptID: attempt, PreviousFinishedSeq: previous,
	})
}

func (l *backlogRuntimeRetryLedger) runtimeStage(attempt string) Fact {
	return l.append(FactBacklogRunStage, BacklogRunStageRecord{
		ID: l.run.ID, Stage: "runtime", State: "running", RuntimeAttemptID: attempt,
	})
}

func (l *backlogRuntimeRetryLedger) ready(attempt string) BacklogRunResultRecord {
	result := l.failure
	result.RuntimeAttemptID = attempt
	result.Stage, result.Error = "ready", ""
	result.ImageDigest, result.ContainerID = result.BuiltImage, strings.Repeat("a", 64)
	result.PreviewReady, result.PreviewTarget = true, "http://127.0.0.1:49152"
	result.RuntimeHealthStatus = http.StatusOK
	return result
}

func TestBacklogRuntimeRetryGuardedReplay(t *testing.T) {
	for _, where := range []string{"separate", "shared"} {
		t.Run(where, func(t *testing.T) {
			l := newBacklogRuntimeRetryLedger(t, where == "shared")
			before := l.project(l.run.ID)
			if !before.RuntimeRetryable() {
				t.Fatalf("same-build runtime failure should be retryable: %+v", before.Result)
			}
			l.prove(FactBacklogRunVersionGuard, l.retry("wrong-sequence", l.previous.Seq-1))
			l.prove(FactBacklogRunVersionGuard, l.retry("", l.previous.Seq))
			retry := l.retry("attempt-1", l.previous.Seq)
			if got := l.project(l.run.ID); got.Status != "failed" || got.FinishedSeq != l.previous.Seq || got.RuntimeAttemptID != "" {
				t.Fatalf("wrong or unguarded retry changed terminal: %+v", got)
			}
			l.prove(FactBacklogRunVersionGuard, retry)
			got := l.project(l.run.ID)
			timeline := got.Timeline()
			runtime := timeline.Steps[len(timeline.Steps)-1]
			if got.Status != "queued" || got.Result != nil || got.FinishedAt != "" || got.FinishedSeq != 0 ||
				got.RuntimeAttemptID != "attempt-1" || got.RuntimeRetryFromSeq != l.previous.Seq || got.RuntimeRetryable() ||
				got.StartedAt != before.StartedAt || timeline.CurrentStep != "runtime" ||
				runtime.State != "waiting" || runtime.StartedAt != "" || runtime.FinishedAt != "" || runtime.Error != nil {
				t.Fatalf("retry did not reset only the runtime terminal: %+v, timeline=%+v", got, timeline)
			}
			beforeSteps, afterSteps := before.Timeline().Steps, timeline.Steps
			if !reflect.DeepEqual(beforeSteps[:len(beforeSteps)-1], afterSteps[:len(afterSteps)-1]) ||
				!reflect.DeepEqual(before.TestReport, got.TestReport) || !reflect.DeepEqual(before.BuildEvidence, got.BuildEvidence) ||
				!reflect.DeepEqual(before.CommitEvidence, got.CommitEvidence) {
				t.Fatal("retry changed accepted test, commit or build evidence")
			}
			raw, err := json.Marshal(got)
			if err != nil || strings.Contains(string(raw), "attempt-1") || strings.Contains(string(raw), "runtimeRetryFromSeq") {
				t.Fatalf("retry linkage leaked into the run projection JSON: %s, %v", raw, err)
			}
		})
	}
}

func TestBacklogRuntimeRetryTerminalRequiresExactAttemptAndHealthyImage(t *testing.T) {
	l := newBacklogRuntimeRetryLedger(t, false)
	l.prove(FactBacklogRunVersionGuard, l.retry("attempt-1", l.previous.Seq))
	l.append(FactBacklogRunFinished, l.ready("attempt-1"))
	l.append(FactBacklogRunStarted, map[string]string{"id": l.run.ID})
	l.prove(FactBacklogRunVersionGuard, l.runtimeStage(""))
	l.prove(FactBacklogRunVersionGuard, l.runtimeStage("earlier-attempt"))
	l.prove(FactBacklogRunVersionGuard, l.append(FactBacklogRunStage, BacklogRunStageRecord{
		ID: l.run.ID, Stage: "build", State: "running", RuntimeAttemptID: "attempt-1",
	}))
	l.prove(FactBacklogRunVersionGuard, l.append(FactBacklogRunStage, BacklogRunStageRecord{
		ID: l.run.ID, Stage: "runtime", State: "passed", RuntimeAttemptID: "attempt-1",
	}))
	stage := l.runtimeStage("attempt-1")
	if got := l.project(l.run.ID); got.Status != "queued" || got.Result != nil {
		t.Fatalf("legacy, mismatched or unguarded stage or premature ready advanced retry: %+v", got)
	}
	l.prove(FactBacklogRunVersionGuard, stage)
	if got := l.project(l.run.ID); got.Status != "running" || got.Timeline().CurrentStep != "runtime" {
		t.Fatalf("guarded runtime stage did not start retry: %+v", got)
	}
	for _, tc := range []struct {
		name string
		edit func(*BacklogRunResultRecord)
	}{
		{"legacy terminal", func(r *BacklogRunResultRecord) { r.RuntimeAttemptID = "" }},
		{"different attempt", func(r *BacklogRunResultRecord) { r.RuntimeAttemptID = "attempt-other" }},
		{"wrong stage", func(r *BacklogRunResultRecord) { r.Stage = "tests" }},
		{"missing health", func(r *BacklogRunResultRecord) { r.RuntimeHealthStatus = 0 }},
		{"failed health", func(r *BacklogRunResultRecord) { r.RuntimeHealthStatus = http.StatusServiceUnavailable }},
		{"missing preview flag", func(r *BacklogRunResultRecord) { r.PreviewReady = false }},
		{"missing preview target", func(r *BacklogRunResultRecord) { r.PreviewTarget = "" }},
		{"missing image pins", func(r *BacklogRunResultRecord) { r.BuiltImage, r.BinaryDigest = "", "" }},
		{"unrelated image", func(r *BacklogRunResultRecord) { r.ImageDigest = testCommitSHA('a') }},
		{"short container id", func(r *BacklogRunResultRecord) { r.ContainerID = "abc123" }},
	} {
		rejected := l.ready("attempt-1")
		tc.edit(&rejected)
		l.append(FactBacklogRunFinished, rejected)
		if got := l.project(l.run.ID); got.Status != "running" || got.Result != nil || got.FinishedSeq != 0 {
			t.Fatalf("%s unexpectedly finished retry: %+v", tc.name, got)
		}
	}
	ready := l.ready("attempt-1")
	finished := l.append(FactBacklogRunFinished, ready)
	got := l.project(l.run.ID)
	if got.Status != "passed" || got.FinishedSeq != finished.Seq || got.Result == nil ||
		got.Result.RuntimeHealthStatus != http.StatusOK || got.PreviewTarget != ready.PreviewTarget ||
		got.Timeline().Steps[len(got.Timeline().Steps)-1].State != "passed" {
		t.Fatalf("verified retry did not reach ready: %+v", got)
	}
}

func TestBacklogRuntimeRetryPreservesActiveSlotAndRejectsReusedAttempt(t *testing.T) {
	l := newBacklogRuntimeRetryLedger(t, false)
	other := l.run.BacklogRunRequest
	other.ID = "other"
	l.prove(FactBacklogRunGuard, l.append(FactBacklogRunRequested, BacklogRunReservation{
		BacklogRunRequest: other, Contract: &domain.BacklogRunContract{},
	}))
	l.prove(FactBacklogRunVersionGuard, l.retry("blocked-by-queue", l.previous.Seq))
	if got := l.project(l.run.ID); got.Status != "failed" {
		t.Fatalf("retry occupied another run's queue slot: %+v", got)
	}
	l.append(FactBacklogRunStarted, map[string]string{"id": other.ID})
	l.prove(FactBacklogRunVersionGuard, l.retry("blocked-by-running", l.previous.Seq))
	if got := l.project(l.run.ID); got.Status != "failed" || l.project(other.ID).Status != "running" {
		t.Fatalf("retry affected an occupied runtime slot: %+v", got)
	}
	l.append(FactBacklogRunFinished, BacklogRunResultRecord{BacklogRunExecution: BacklogRunExecution{ID: other.ID, Stage: "workflow", Error: "ended"}})
	previous := l.previous
	for _, attempt := range []string{"attempt-1", "attempt-2"} {
		l.prove(FactBacklogRunVersionGuard, l.retry(attempt, previous.Seq))
		failed := l.failure
		failed.RuntimeAttemptID = attempt
		wrongTerminal := failed
		wrongTerminal.Stage = "workflow"
		l.append(FactBacklogRunFinished, wrongTerminal)
		if got := l.project(l.run.ID); got.Status != "queued" || got.Result != nil {
			t.Fatalf("queued retry should only accept runtime failure: %+v", got)
		}
		previous = l.append(FactBacklogRunFinished, failed)
		got := l.project(l.run.ID)
		if !got.RuntimeRetryable() || got.RuntimeAttemptID != attempt || got.FinishedSeq != previous.Seq {
			t.Fatalf("same-build retry failure was not recorded: %+v", got)
		}
	}
	l.prove(FactBacklogRunVersionGuard, l.retry("attempt-1", previous.Seq))
	if got := l.project(l.run.ID); got.Status != "failed" || got.RuntimeAttemptID != "attempt-2" || got.FinishedSeq != previous.Seq {
		t.Fatalf("reused attempt could accept a stale terminal: %+v", got)
	}
}

func TestBacklogRuntimeRetryEligibilityRequiresPinnedFailure(t *testing.T) {
	l := newBacklogRuntimeRetryLedger(t, false)
	failed := l.project(l.run.ID)
	for _, env := range []string{"dev", "test"} {
		run := failed
		run.Environment = env
		if !run.RuntimeRetryable() {
			t.Errorf("expected the pinned runtime failure to be retryable in %s", env)
		}
	}
	for _, tc := range []struct {
		name string
		edit func(*BacklogRun)
	}{
		{"other environment", func(r *BacklogRun) { r.Environment = "prod" }},
		{"different failure stage", func(r *BacklogRun) { r.Result.Stage = "build" }},
		{"missing build proof", func(r *BacklogRun) { r.BuildEvidence = nil }},
		{"different image pin", func(r *BacklogRun) { r.Result.BuiltImage = testCommitSHA('a') }},
		{"different binary pin", func(r *BacklogRun) { r.Result.BinaryDigest = testCommitSHA('a') }},
		{"different launched image", func(r *BacklogRun) { r.Result.ImageDigest = testCommitSHA('a') }},
		{"ready preview", func(r *BacklogRun) { r.Result.PreviewReady = true }},
	} {
		run := failed
		result := *failed.Result
		run.Result = &result
		tc.edit(&run)
		if run.RuntimeRetryable() {
			t.Errorf("%s should not be retryable", tc.name)
		}
	}
}

func TestBacklogRuntimeRetryHistoricalWorkflowFailureAfterBuild(t *testing.T) {
	for _, tc := range []struct {
		name     string
		edit     func(*BacklogRunResultRecord)
		noBuild  bool
		eligible bool
	}{
		{name: "workflow failure before runtime stage", eligible: true},
		{name: "unproved build", noBuild: true},
		{name: "missing workflow error", edit: func(r *BacklogRunResultRecord) { r.Error = "" }},
		{name: "recorded launch image", edit: func(r *BacklogRunResultRecord) { r.ImageDigest = testCommitSHA('8') }},
		{name: "recorded container", edit: func(r *BacklogRunResultRecord) { r.ContainerID = strings.Repeat("a", 64) }},
		{name: "marked preview", edit: func(r *BacklogRunResultRecord) { r.PreviewReady = true }},
		{name: "recorded preview target", edit: func(r *BacklogRunResultRecord) { r.PreviewTarget = "http://127.0.0.1:49152" }},
		{name: "explicit runtime failure without pins", edit: func(r *BacklogRunResultRecord) { r.Stage = "runtime" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := newBacklogRuntimeRetryLedger(t, false)
			l.facts = l.facts[:len(l.facts)-2] // Remove runtime-running and the original fixture terminal.
			if tc.noBuild {
				l.proofs = l.proofs[:len(l.proofs)-1]
			}
			result := BacklogRunResultRecord{BacklogRunExecution: BacklogRunExecution{
				ID: l.run.ID, Stage: "workflow", Error: "worker stopped after committed image build",
			}}
			if tc.edit != nil {
				tc.edit(&result)
			}
			previous := l.append(FactBacklogRunFinished, result)
			before := l.project(l.run.ID)
			if before.Status != "failed" || before.RuntimeStarted() || before.RuntimeRetryable() != tc.eligible {
				t.Fatalf("unexpected pre-retry projection: %+v", before)
			}
			l.prove(FactBacklogRunVersionGuard, l.retry("attempt-1", previous.Seq))
			got := l.project(l.run.ID)
			if !tc.eligible {
				if got.Status != "failed" || got.FinishedSeq != previous.Seq {
					t.Fatalf("ineligible terminal was reopened: %+v", got)
				}
				return
			}
			if got.Status != "queued" || got.Result != nil || got.RuntimeRetryFromSeq != previous.Seq ||
				got.RetryRunID != "" || !reflect.DeepEqual(got.BuildEvidence, before.BuildEvidence) {
				t.Fatalf("retry did not queue the same run with the accepted image: %+v", got)
			}
			l.prove(FactBacklogRunVersionGuard, l.runtimeStage("attempt-1"))
			l.append(FactBacklogRunFinished, l.ready("attempt-1"))
			if ready := l.project(l.run.ID); ready.Status != "passed" || ready.Result.ImageDigest != before.BuildEvidence.Artifact.ImageDigest {
				t.Fatalf("retry did not start the original image: %+v", ready)
			}
		})
	}
}

func TestBacklogRuntimeRetryPendingDispatchDoesNotMoveFreshRun(t *testing.T) {
	l := newBacklogRuntimeRetryLedger(t, false)
	l.prove(FactBacklogRunVersionGuard, l.retry("waiting-attempt", l.previous.Seq))
	newer := l.run.BacklogRunRequest
	newer.ID, newer.ConfirmationSeq = "newer-run", newer.ConfirmationSeq+1
	l.prove(FactBacklogRunGuard, l.append(FactBacklogRunRequested, BacklogRunReservation{
		BacklogRunRequest: newer, Contract: &domain.BacklogRunContract{},
	}))
	l.append(FactBacklogRunStarted, map[string]string{"id": newer.ID})
	if old, fresh := l.project(l.run.ID), l.project(newer.ID); old.Status != "queued" || fresh.Status != "running" {
		t.Fatalf("pending retry should remain queued during a fresh run: old=%s fresh=%s", old.Status, fresh.Status)
	}
	stale := l.failure
	stale.RuntimeAttemptID, stale.Error = "waiting-attempt", "input changed before runtime start"
	finish := l.append(FactBacklogRunFinished, stale)
	if old, fresh := l.project(l.run.ID), l.project(newer.ID); old.Status != "failed" || old.FinishedSeq != finish.Seq || fresh.Status != "running" {
		t.Fatalf("queued retry failure moved a different run: old=%s fresh=%s", old.Status, fresh.Status)
	}
}

func TestBacklogRuntimeStartedUsesAcceptedBuildAndRuntimeStage(t *testing.T) {
	l := newBacklogRuntimeRetryLedger(t, false)
	originalStage := l.facts[len(l.facts)-2]
	l.facts = l.facts[:len(l.facts)-2]
	if got := l.project(l.run.ID); got.BuildEvidence == nil || got.RuntimeStarted() {
		t.Fatal("accepted build alone cannot establish that runtime started")
	}
	l.facts = append(l.facts, originalStage)
	proofs := l.proofs
	l.proofs = l.proofs[:len(l.proofs)-1]
	if got := l.project(l.run.ID); got.BuildEvidence != nil || got.RuntimeStarted() {
		t.Fatal("a runtime stage without accepted build evidence cannot establish that runtime started")
	}
	l.proofs = proofs
	if got := l.project(l.run.ID); !got.RuntimeStarted() {
		t.Fatal("accepted original runtime stage should establish that runtime started")
	}
	previous := l.append(FactBacklogRunFinished, l.failure)
	l.prove(FactBacklogRunVersionGuard, l.retry("attempt-1", previous.Seq))
	stage := l.runtimeStage("attempt-1")
	if got := l.project(l.run.ID); got.Status != "queued" || got.RuntimeStarted() {
		t.Fatal("queued retry or its unguarded stage must not inherit original runtime start")
	}
	l.prove(FactBacklogRunVersionGuard, stage)
	if got := l.project(l.run.ID); got.Status != "running" || !got.RuntimeStarted() {
		t.Fatal("accepted retry runtime stage should establish that runtime started")
	}
}

func TestBacklogRuntimeRetryRetainsLatestAcceptedFailures(t *testing.T) {
	l := newBacklogRuntimeRetryLedger(t, false)
	previous, failure := l.previous, l.failure
	var want []BacklogRuntimeFailure
	for n := 1; n <= 12; n++ {
		attempt := "attempt-" + strconv.Itoa(n)
		retry := l.retry(attempt, previous.Seq)
		if got := l.project(l.run.ID); !reflect.DeepEqual(got.RuntimeFailures, want) {
			t.Fatalf("unguarded retry changed failure history: %+v", got.RuntimeFailures)
		}
		l.prove(FactBacklogRunVersionGuard, retry)
		l.prove(FactBacklogRunVersionGuard, l.retry(attempt, previous.Seq))
		want = append(want, BacklogRuntimeFailure{Seq: previous.Seq, At: previous.At, Reason: failure.Error})
		if len(want) > 10 {
			want = want[len(want)-10:]
		}
		if got := l.project(l.run.ID); got.Status != "queued" || !reflect.DeepEqual(got.RuntimeFailures, want) {
			t.Fatalf("retry %s history = %+v, want %+v", attempt, got.RuntimeFailures, want)
		}
		failure.RuntimeAttemptID, failure.Error = attempt, "health timeout "+strconv.Itoa(n)
		previous = l.append(FactBacklogRunFinished, failure)
	}

	l.prove(FactBacklogRunVersionGuard, l.retry("attempt-1", previous.Seq))
	got := l.project(l.run.ID)
	if got.Status != "failed" || got.FinishedSeq != previous.Seq || !reflect.DeepEqual(got.RuntimeFailures, want) ||
		l.facts[l.previous.Seq-1].Hash != l.previous.Hash {
		t.Fatalf("replay changed the current failure or archived history: %+v", got)
	}
	raw, err := json.Marshal(got)
	if err != nil || strings.Contains(string(raw), "runtimeFailures") ||
		strings.Contains(string(raw), strconv.Quote(want[0].Reason)) {
		t.Fatalf("run projection JSON exposed detail-only history: %s, %v", raw, err)
	}
}

func TestBacklogRuntimeRetryKeepsLegacyTerminalCompatible(t *testing.T) {
	l := newBacklogRuntimeRetryLedger(t, true)
	l.facts = l.facts[:len(l.facts)-1]
	unmatched := l.ready("unrequested")
	l.append(FactBacklogRunFinished, unmatched)
	if got := l.project(l.run.ID); got.Result != nil {
		t.Fatalf("unrequested attempt ended an initial run: %+v", got)
	}
	legacy := l.ready("")
	legacy.RuntimeHealthStatus = 0
	legacy.ContainerID = "old-container-id"
	l.append(FactBacklogRunFinished, legacy)
	if got := l.project(l.run.ID); got.Status != "passed" || got.RuntimeRetryable() {
		t.Fatalf("old ready terminal should replay: %+v", got)
	}
}
