package orchestrator

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jialuohu/symphony-go/internal/config"
	"github.com/jialuohu/symphony-go/internal/domain"
	"github.com/jialuohu/symphony-go/internal/workspace"
)

func TestTickDispatchesByPriorityThenOldestCreated(t *testing.T) {
	now := time.Date(2026, 1, 4, 0, 0, 0, 0, time.UTC)
	old := now.Add(-2 * time.Hour)
	newer := now.Add(-1 * time.Hour)
	p1, p2 := 1, 2
	tracker := &fakeTracker{candidates: []domain.Issue{
		{ID: "3", Identifier: "ABC-3", State: "Todo", Priority: &p2, CreatedAt: &old},
		{ID: "1", Identifier: "ABC-1", State: "Todo", Priority: &p1, CreatedAt: &newer},
		{ID: "2", Identifier: "ABC-2", State: "Todo", Priority: &p1, CreatedAt: &old},
	}}
	runner := &recordingRunner{}
	orch := newTestOrchestrator(t, tracker, runner, 3)
	if err := orch.Tick(context.Background()); err != nil {
		t.Fatalf("Tick returned error: %v", err)
	}
	runner.waitFor(3)
	orch.mu.Lock()
	got := append([]string(nil), orch.dispatchOrder...)
	orch.mu.Unlock()
	want := []string{"ABC-2", "ABC-1", "ABC-3"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("dispatch order = %v, want %v", got, want)
		}
	}
}

func TestTickSkipsIssueWithNonTerminalBlocker(t *testing.T) {
	tracker := &fakeTracker{candidates: []domain.Issue{
		{ID: "1", Identifier: "ABC-1", State: "Todo", BlockedBy: []domain.BlockerRef{{Identifier: "ABC-0", State: "In Progress"}}},
		{ID: "2", Identifier: "ABC-2", State: "Todo", BlockedBy: []domain.BlockerRef{{Identifier: "ABC-9", State: "Done"}}},
	}}
	runner := &recordingRunner{}
	orch := newTestOrchestrator(t, tracker, runner, 2)
	if err := orch.Tick(context.Background()); err != nil {
		t.Fatalf("Tick returned error: %v", err)
	}
	runner.waitFor(1)
	got := runner.identifiers()
	if len(got) != 1 || got[0] != "ABC-2" {
		t.Fatalf("expected only unblocked issue, got %v", got)
	}
}

func TestTickEnforcesPerStateConcurrentLimit(t *testing.T) {
	tracker := &fakeTracker{candidates: []domain.Issue{
		{ID: "1", Identifier: "ABC-1", State: "Todo"},
		{ID: "2", Identifier: "ABC-2", State: "Todo"},
		{ID: "3", Identifier: "ABC-3", State: "Todo"},
	}}
	runner := newGateRunner()
	defer runner.release()
	orch := newTestOrchestratorWithAgent(t, tracker, runner, config.AgentConfig{
		MaxConcurrentAgents:        3,
		MaxRetryBackoff:            time.Minute,
		MaxConcurrentAgentsByState: map[string]int{"todo": 1},
	})

	if err := orch.Tick(context.Background()); err != nil {
		t.Fatalf("Tick returned error: %v", err)
	}
	got := dispatchOrder(orch)
	want := []string{"ABC-1"}
	if !sameStrings(got, want) {
		t.Fatalf("dispatch order = %v, want %v", got, want)
	}
}

func TestTickAllowsDifferentStatesUnderSeparateCaps(t *testing.T) {
	tracker := &fakeTracker{candidates: []domain.Issue{
		{ID: "1", Identifier: "ABC-1", State: "Todo"},
		{ID: "2", Identifier: "ABC-2", State: "Todo"},
		{ID: "3", Identifier: "ABC-3", State: "In Progress"},
		{ID: "4", Identifier: "ABC-4", State: "In Progress"},
	}}
	runner := newGateRunner()
	defer runner.release()
	orch := newTestOrchestratorWithAgent(t, tracker, runner, config.AgentConfig{
		MaxConcurrentAgents:        4,
		MaxRetryBackoff:            time.Minute,
		MaxConcurrentAgentsByState: map[string]int{"todo": 1, "in progress": 1},
	})

	if err := orch.Tick(context.Background()); err != nil {
		t.Fatalf("Tick returned error: %v", err)
	}
	got := dispatchOrder(orch)
	want := []string{"ABC-1", "ABC-3"}
	if !sameStrings(got, want) {
		t.Fatalf("dispatch order = %v, want %v", got, want)
	}
}

func TestWorkerFailureSchedulesExponentialRetry(t *testing.T) {
	tracker := &fakeTracker{candidates: []domain.Issue{{ID: "1", Identifier: "ABC-1", State: "Todo"}}}
	runner := &recordingRunner{err: errors.New("boom")}
	orch := newTestOrchestrator(t, tracker, runner, 1)
	if err := orch.Tick(context.Background()); err != nil {
		t.Fatalf("Tick returned error: %v", err)
	}
	runner.waitFor(1)
	waitForRetry(t, orch, "1")
	snap := orch.Snapshot()
	if len(snap.Retrying) != 1 || snap.Retrying[0].Attempt != 1 {
		t.Fatalf("bad retry snapshot: %#v", snap.Retrying)
	}
}

func TestWorkerFinalSuccessPublishesHandoff(t *testing.T) {
	tracker := &fakeTracker{candidates: []domain.Issue{{ID: "1", Identifier: "ABC-1", State: "Todo"}}}
	runner := &recordingRunner{}
	publisher := &fakePublisher{}
	orch := newTestOrchestratorWithPublisher(t, tracker, runner, config.AgentConfig{MaxConcurrentAgents: 1, MaxTurns: 1, MaxRetryBackoff: time.Minute}, publisher)
	if err := orch.Tick(context.Background()); err != nil {
		t.Fatalf("Tick returned error: %v", err)
	}
	runner.waitFor(1)
	publisher.waitFor(1)
	if got := publisher.identifiers(); len(got) != 1 || got[0] != "ABC-1" {
		t.Fatalf("expected final handoff publish, got %v", got)
	}
	if snap := orch.Snapshot(); len(snap.Retrying) != 0 {
		t.Fatalf("final successful turn should not schedule continuation, got %#v", snap.Retrying)
	}
}

func TestSnapshotReportsRunningPhaseDuringWorkerExecution(t *testing.T) {
	tracker := &fakeTracker{candidates: []domain.Issue{{ID: "1", Identifier: "ABC-1", State: "Todo"}}}
	runner := newGateRunner()
	defer runner.release()
	orch := newTestOrchestrator(t, tracker, runner, 1)

	if err := orch.Tick(context.Background()); err != nil {
		t.Fatalf("Tick returned error: %v", err)
	}
	waitForRunningPhase(t, orch, "running")
}

func TestWorkerActivityUpdatesRunningLastEventAt(t *testing.T) {
	tracker := &fakeTracker{candidates: []domain.Issue{{ID: "1", Identifier: "ABC-1", State: "Todo"}}}
	runner := newActivityGateRunner()
	defer runner.release()
	orch := newTestOrchestrator(t, tracker, runner, 1)

	if err := orch.Tick(context.Background()); err != nil {
		t.Fatalf("Tick returned error: %v", err)
	}
	runner.waitStarted(t)
	waitForRunningPhase(t, orch, "running")
	snap := orch.Snapshot()
	if len(snap.Running) != 1 || snap.Running[0].LastEventAt.IsZero() {
		t.Fatalf("expected running LastEventAt to be initialized, got %#v", snap.Running)
	}
	initial := snap.Running[0].LastEventAt
	time.Sleep(20 * time.Millisecond)

	if !runner.emitActivity("item/completed") {
		t.Fatal("orchestrator did not pass an activity callback to the runner")
	}
	eventuallyOrchestrator(t, func() bool {
		snap := orch.Snapshot()
		return len(snap.Running) == 1 &&
			snap.Running[0].Phase == "running" &&
			snap.Running[0].LastEventAt.After(initial) &&
			snap.Running[0].LastEvent == "item/completed"
	})
}

func TestSnapshotReportsRunningActivityAgesAndStallStatus(t *testing.T) {
	tracker := &fakeTracker{}
	orch := newTestOrchestratorWithAgent(t, tracker, &recordingRunner{}, config.AgentConfig{MaxConcurrentAgents: 1, MaxRetryBackoff: time.Minute})
	orch.cfg.Codex.StallTimeout = 2 * time.Second
	startedAt := time.Now().UTC().Add(-10 * time.Second)
	lastEventAt := time.Now().UTC().Add(-3 * time.Second)
	orch.mu.Lock()
	orch.running["1"] = runningRun{
		issue:       domain.Issue{ID: "1", Identifier: "ABC-1", State: "Todo"},
		workspace:   workspace.Workspace{Path: "/tmp/ABC-1"},
		startedAt:   startedAt,
		lastEventAt: lastEventAt,
		lastEvent:   "response",
		phase:       "running",
	}
	orch.mu.Unlock()

	snap := orch.Snapshot()
	if len(snap.Running) != 1 {
		t.Fatalf("expected one running row, got %#v", snap.Running)
	}
	row := snap.Running[0]
	if row.SecondsRunning < 9 {
		t.Fatalf("seconds_running = %d, want at least 9", row.SecondsRunning)
	}
	if row.SecondsSinceLastEvent < 2 {
		t.Fatalf("seconds_since_last_event = %d, want at least 2", row.SecondsSinceLastEvent)
	}
	if row.LastEvent != "response" {
		t.Fatalf("last_event = %q, want response", row.LastEvent)
	}
	if !row.PossiblyStalled {
		t.Fatalf("possibly_stalled = false, want true for idle row: %#v", row)
	}
}

func TestWorkerContinuationDoesNotPublishHandoff(t *testing.T) {
	tracker := &fakeTracker{candidates: []domain.Issue{{ID: "1", Identifier: "ABC-1", State: "Todo"}}}
	runner := &recordingRunner{}
	publisher := &fakePublisher{}
	orch := newTestOrchestratorWithPublisher(t, tracker, runner, config.AgentConfig{MaxConcurrentAgents: 1, MaxTurns: 2, MaxRetryBackoff: time.Minute}, publisher)
	if err := orch.Tick(context.Background()); err != nil {
		t.Fatalf("Tick returned error: %v", err)
	}
	runner.waitFor(1)
	waitForRetry(t, orch, "1")
	if got := publisher.identifiers(); len(got) != 0 {
		t.Fatalf("continuation turn should not publish handoff, got %v", got)
	}
}

func TestWorkerHandoffFailureSchedulesRetry(t *testing.T) {
	tracker := &fakeTracker{candidates: []domain.Issue{{ID: "1", Identifier: "ABC-1", State: "Todo"}}}
	runner := &recordingRunner{}
	publisher := &fakePublisher{err: errors.New("publish failed")}
	orch := newTestOrchestratorWithPublisher(t, tracker, runner, config.AgentConfig{MaxConcurrentAgents: 1, MaxTurns: 1, MaxRetryBackoff: time.Minute}, publisher)
	if err := orch.Tick(context.Background()); err != nil {
		t.Fatalf("Tick returned error: %v", err)
	}
	runner.waitFor(1)
	waitForRetry(t, orch, "1")
	snap := orch.Snapshot()
	if !strings.Contains(snap.Retrying[0].Error, "handoff_failed") {
		t.Fatalf("expected structured handoff retry error, got %#v", snap.Retrying)
	}
}

func TestReconcileDoesNotCancelFinalizingHandoffInReview(t *testing.T) {
	tracker := &fakeTracker{candidates: []domain.Issue{{ID: "1", Identifier: "ABC-1", State: "Todo"}}}
	runner := &recordingRunner{}
	publisher := newBlockingPublisher()
	orch := newTestOrchestratorWithPublisher(t, tracker, runner, config.AgentConfig{MaxConcurrentAgents: 1, MaxTurns: 1, MaxRetryBackoff: time.Minute}, publisher)

	if err := orch.Tick(context.Background()); err != nil {
		t.Fatalf("Tick returned error: %v", err)
	}
	publisher.waitStarted(t)
	tracker.states = []domain.Issue{{ID: "1", Identifier: "ABC-1", State: "In Review"}}

	if err := orch.Reconcile(context.Background()); err != nil {
		t.Fatalf("Reconcile returned error: %v", err)
	}
	select {
	case <-publisher.canceled:
		t.Fatal("publisher context was canceled while finalizing handoff")
	default:
	}
	snap := orch.Snapshot()
	if len(snap.Running) != 1 || snap.Running[0].State != "In Review" || snap.Running[0].Phase != "finalizing" {
		t.Fatalf("expected finalizing run to remain running in review, got %#v", snap.Running)
	}

	publisher.release()
	publisher.waitDone(t)
	waitForNoRetry(t, orch, "1")
}

func TestReconciledAwayWorkerExitDoesNotScheduleRetry(t *testing.T) {
	tracker := &fakeTracker{candidates: []domain.Issue{{ID: "1", Identifier: "ABC-1", State: "Todo"}}}
	runner := &blockingRunner{started: make(chan struct{}), released: make(chan struct{})}
	orch := newTestOrchestrator(t, tracker, runner, 1)

	if err := orch.Tick(context.Background()); err != nil {
		t.Fatalf("Tick returned error: %v", err)
	}
	<-runner.started
	tracker.states = []domain.Issue{{ID: "1", Identifier: "ABC-1", State: "Done"}}
	if err := orch.Reconcile(context.Background()); err != nil {
		t.Fatalf("Reconcile returned error: %v", err)
	}
	<-runner.released
	waitForNoRetry(t, orch, "1")
}

func TestTickDispatchesDueRetryWithStoredAttempt(t *testing.T) {
	tracker := &fakeTracker{states: []domain.Issue{{ID: "1", Identifier: "ABC-1", State: "Todo"}}}
	runner := &recordingRunner{}
	orch := newTestOrchestrator(t, tracker, runner, 1)
	issue := domain.Issue{ID: "1", Identifier: "ABC-1", State: "Todo"}
	orch.mu.Lock()
	orch.retrying["1"] = domain.RetryEntry{IssueID: "1", Identifier: "ABC-1", Attempt: 2, DueAt: time.Now().Add(-time.Second)}
	orch.retryIssues["1"] = issue
	orch.mu.Unlock()

	if err := orch.Tick(context.Background()); err != nil {
		t.Fatalf("Tick returned error: %v", err)
	}
	runner.waitFor(1)
	gotAttempts := runner.attempts()
	if len(gotAttempts) != 1 || gotAttempts[0] != 2 {
		t.Fatalf("retry dispatched with attempts %v, want [2]", gotAttempts)
	}
}

func TestTickLeavesDueRetryQueuedWhenPerStateLimitIsFull(t *testing.T) {
	tracker := &fakeTracker{states: []domain.Issue{{ID: "2", Identifier: "ABC-2", State: "Todo"}}}
	runner := newGateRunner()
	defer runner.release()
	orch := newTestOrchestratorWithAgent(t, tracker, runner, config.AgentConfig{
		MaxConcurrentAgents:        2,
		MaxRetryBackoff:            time.Minute,
		MaxConcurrentAgentsByState: map[string]int{"todo": 1},
	})
	ws, err := orch.workspace.Ensure(domain.Issue{ID: "1", Identifier: "ABC-1", State: "Todo"})
	if err != nil {
		t.Fatal(err)
	}
	orch.mu.Lock()
	ctx, cancel := context.WithCancel(context.Background())
	orch.running["1"] = runningRun{issue: domain.Issue{ID: "1", Identifier: "ABC-1", State: "Todo"}, workspace: ws, cancel: cancel}
	orch.claimed["1"] = true
	orch.retrying["2"] = domain.RetryEntry{IssueID: "2", Identifier: "ABC-2", Attempt: 1, DueAt: time.Now().Add(-time.Second)}
	orch.retryIssues["2"] = domain.Issue{ID: "2", Identifier: "ABC-2", State: "Todo"}
	orch.mu.Unlock()
	_ = ctx
	defer cancel()

	if err := orch.Tick(context.Background()); err != nil {
		t.Fatalf("Tick returned error: %v", err)
	}
	if got := dispatchOrder(orch); len(got) != 0 {
		t.Fatalf("expected retry not to dispatch, got %v", got)
	}
	snap := orch.Snapshot()
	if len(snap.Retrying) != 1 || snap.Retrying[0].IssueID != "2" {
		t.Fatalf("expected retry to stay queued, got %#v", snap.Retrying)
	}
}

func TestTickClearsDueRetryWhenIssueMovedToNonActiveState(t *testing.T) {
	tracker := &fakeTracker{states: []domain.Issue{{ID: "1", Identifier: "ABC-1", State: "In Review"}}}
	runner := &recordingRunner{}
	orch := newTestOrchestrator(t, tracker, runner, 1)
	orch.mu.Lock()
	orch.retrying["1"] = domain.RetryEntry{IssueID: "1", Identifier: "ABC-1", Attempt: 1, DueAt: time.Now().Add(-time.Second)}
	orch.retryIssues["1"] = domain.Issue{ID: "1", Identifier: "ABC-1", State: "Todo"}
	orch.mu.Unlock()

	if err := orch.Tick(context.Background()); err != nil {
		t.Fatalf("Tick returned error: %v", err)
	}
	if got := runner.identifiers(); len(got) != 0 {
		t.Fatalf("expected non-active retry not to run, got %v", got)
	}
	if snap := orch.Snapshot(); len(snap.Retrying) != 0 {
		t.Fatalf("expected non-active retry to be removed, got %#v", snap.Retrying)
	}
}

func TestTickDoesNotBypassFutureRetryFromCandidateFetch(t *testing.T) {
	tracker := &fakeTracker{candidates: []domain.Issue{{ID: "1", Identifier: "ABC-1", State: "Todo"}}}
	runner := &recordingRunner{}
	orch := newTestOrchestrator(t, tracker, runner, 1)
	orch.mu.Lock()
	orch.retrying["1"] = domain.RetryEntry{IssueID: "1", Identifier: "ABC-1", Attempt: 1, DueAt: time.Now().Add(time.Hour)}
	orch.retryIssues["1"] = domain.Issue{ID: "1", Identifier: "ABC-1", State: "Todo"}
	orch.mu.Unlock()

	if err := orch.Tick(context.Background()); err != nil {
		t.Fatalf("Tick returned error: %v", err)
	}
	if got := runner.identifiers(); len(got) != 0 {
		t.Fatalf("expected future retry to suppress candidate dispatch, got %v", got)
	}
}

func TestTickDropsDueRetryWhenTrackerStateIsTerminal(t *testing.T) {
	tracker := &fakeTracker{states: []domain.Issue{{ID: "1", Identifier: "ABC-1", State: "Done"}}}
	runner := &recordingRunner{}
	orch := newTestOrchestrator(t, tracker, runner, 1)
	orch.mu.Lock()
	orch.retrying["1"] = domain.RetryEntry{IssueID: "1", Identifier: "ABC-1", Attempt: 1, DueAt: time.Now().Add(-time.Second)}
	orch.retryIssues["1"] = domain.Issue{ID: "1", Identifier: "ABC-1", State: "Todo"}
	orch.mu.Unlock()

	if err := orch.Tick(context.Background()); err != nil {
		t.Fatalf("Tick returned error: %v", err)
	}
	if got := runner.identifiers(); len(got) != 0 {
		t.Fatalf("expected terminal retry not to run, got %v", got)
	}
	if snap := orch.Snapshot(); len(snap.Retrying) != 0 {
		t.Fatalf("expected terminal retry to be removed, got %#v", snap.Retrying)
	}
}

func TestReconcileTerminalStateCancelsAndCleansWorkspace(t *testing.T) {
	tracker := &fakeTracker{states: []domain.Issue{{ID: "1", Identifier: "ABC-1", State: "Done"}}}
	runner := &blockingRunner{started: make(chan struct{}), released: make(chan struct{})}
	orch := newTestOrchestrator(t, tracker, runner, 1)
	ws, err := orch.workspace.Ensure(domain.Issue{ID: "1", Identifier: "ABC-1", State: "Todo"})
	if err != nil {
		t.Fatal(err)
	}
	orch.mu.Lock()
	ctx, cancel := context.WithCancel(context.Background())
	orch.running["1"] = runningRun{issue: domain.Issue{ID: "1", Identifier: "ABC-1", State: "Todo"}, workspace: ws, cancel: cancel}
	orch.claimed["1"] = true
	orch.mu.Unlock()
	_ = ctx

	if err := orch.Reconcile(context.Background()); err != nil {
		t.Fatalf("Reconcile returned error: %v", err)
	}
	if len(orch.Snapshot().Running) != 0 {
		t.Fatalf("expected no running issues")
	}
}

func TestReconcileRefreshesActiveRunningState(t *testing.T) {
	tracker := &fakeTracker{states: []domain.Issue{{ID: "1", Identifier: "ABC-1", State: "In Progress"}}}
	runner := &recordingRunner{}
	orch := newTestOrchestratorWithAgent(t, tracker, runner, config.AgentConfig{
		MaxConcurrentAgents:        2,
		MaxRetryBackoff:            time.Minute,
		MaxConcurrentAgentsByState: map[string]int{"todo": 1},
	})
	ws, err := orch.workspace.Ensure(domain.Issue{ID: "1", Identifier: "ABC-1", State: "Todo"})
	if err != nil {
		t.Fatal(err)
	}
	orch.mu.Lock()
	ctx, cancel := context.WithCancel(context.Background())
	orch.running["1"] = runningRun{issue: domain.Issue{ID: "1", Identifier: "ABC-1", State: "Todo"}, workspace: ws, cancel: cancel}
	orch.claimed["1"] = true
	orch.mu.Unlock()
	defer cancel()
	_ = ctx

	if err := orch.Reconcile(context.Background()); err != nil {
		t.Fatalf("Reconcile returned error: %v", err)
	}
	snap := orch.Snapshot()
	if len(snap.Running) != 1 || snap.Running[0].State != "In Progress" {
		t.Fatalf("expected active running state to refresh, got %#v", snap.Running)
	}
}

func TestRecoverRestoresCompletedIssuesAndSuppressesCandidateDispatch(t *testing.T) {
	tracker := &fakeTracker{candidates: []domain.Issue{{ID: "1", Identifier: "ABC-1", State: "Todo"}}}
	runner := &recordingRunner{}
	store := &memoryStateStore{loaded: PersistedState{Version: persistedStateVersion, Completed: []string{"1"}}}
	orch := newTestOrchestratorWithStore(t, tracker, runner, config.AgentConfig{MaxConcurrentAgents: 1, MaxRetryBackoff: time.Minute}, store)

	if err := orch.Recover(context.Background()); err != nil {
		t.Fatalf("Recover returned error: %v", err)
	}
	if err := orch.Tick(context.Background()); err != nil {
		t.Fatalf("Tick returned error: %v", err)
	}
	if got := runner.identifiers(); len(got) != 0 {
		t.Fatalf("completed issue was dispatched after recovery: %v", got)
	}
}

func TestRecoverDispatchesPersistedDueRetryWithStoredAttempt(t *testing.T) {
	tracker := &fakeTracker{states: []domain.Issue{{ID: "1", Identifier: "ABC-1", State: "Todo"}}}
	runner := &recordingRunner{}
	store := &memoryStateStore{loaded: PersistedState{Version: persistedStateVersion, Retrying: []PersistedRetry{{
		Entry: domain.RetryEntry{IssueID: "1", Identifier: "ABC-1", Attempt: 2, DueAt: time.Now().Add(-time.Second), Error: "boom"},
		Issue: domain.Issue{ID: "1", Identifier: "ABC-1", State: "Todo"},
	}}}}
	orch := newTestOrchestratorWithStore(t, tracker, runner, config.AgentConfig{MaxConcurrentAgents: 1, MaxRetryBackoff: time.Minute}, store)

	if err := orch.Recover(context.Background()); err != nil {
		t.Fatalf("Recover returned error: %v", err)
	}
	if err := orch.Tick(context.Background()); err != nil {
		t.Fatalf("Tick returned error: %v", err)
	}
	runner.waitFor(1)
	if got := runner.attempts(); len(got) != 1 || got[0] != 2 {
		t.Fatalf("retry dispatched with attempts %v, want [2]", got)
	}
}

func TestRecoverKeepsPersistedFutureRetryQueued(t *testing.T) {
	tracker := &fakeTracker{states: []domain.Issue{{ID: "1", Identifier: "ABC-1", State: "Todo"}}}
	runner := &recordingRunner{}
	dueAt := time.Now().Add(time.Hour)
	store := &memoryStateStore{loaded: PersistedState{Version: persistedStateVersion, Retrying: []PersistedRetry{{
		Entry: domain.RetryEntry{IssueID: "1", Identifier: "ABC-1", Attempt: 2, DueAt: dueAt, Error: "boom"},
		Issue: domain.Issue{ID: "1", Identifier: "ABC-1", State: "Todo"},
	}}}}
	orch := newTestOrchestratorWithStore(t, tracker, runner, config.AgentConfig{MaxConcurrentAgents: 1, MaxRetryBackoff: time.Minute}, store)

	if err := orch.Recover(context.Background()); err != nil {
		t.Fatalf("Recover returned error: %v", err)
	}
	if err := orch.Tick(context.Background()); err != nil {
		t.Fatalf("Tick returned error: %v", err)
	}
	if got := runner.identifiers(); len(got) != 0 {
		t.Fatalf("future retry dispatched after recovery: %v", got)
	}
	snap := orch.Snapshot()
	if len(snap.Retrying) != 1 || snap.Retrying[0].Attempt != 2 || !snap.Retrying[0].DueAt.Equal(dueAt) {
		t.Fatalf("future retry not preserved: %#v", snap.Retrying)
	}
}

func TestRecoverConvertsActivePersistedRunningToDueRetry(t *testing.T) {
	tracker := &fakeTracker{states: []domain.Issue{{ID: "1", Identifier: "ABC-1", State: "Todo"}}}
	runner := &recordingRunner{}
	store := &memoryStateStore{loaded: PersistedState{Version: persistedStateVersion, Running: []PersistedRun{{
		Issue:     domain.Issue{ID: "1", Identifier: "ABC-1", State: "Todo"},
		Workspace: "/tmp/ABC-1",
		Attempt:   0,
		Phase:     "running",
		StartedAt: time.Now().Add(-time.Minute),
	}}}}
	orch := newTestOrchestratorWithStore(t, tracker, runner, config.AgentConfig{MaxConcurrentAgents: 1, MaxRetryBackoff: time.Minute}, store)

	if err := orch.Recover(context.Background()); err != nil {
		t.Fatalf("Recover returned error: %v", err)
	}
	snap := orch.Snapshot()
	if len(snap.Retrying) != 1 || snap.Retrying[0].Attempt != 1 || !strings.Contains(snap.Retrying[0].Error, "recovered_after_restart") {
		t.Fatalf("active running issue was not converted to retry: %#v", snap.Retrying)
	}
	if len(snap.Running) != 0 {
		t.Fatalf("recovered process should not restore old goroutines as running: %#v", snap.Running)
	}
}

func TestRecoverDropsNonActivePersistedRunning(t *testing.T) {
	tracker := &fakeTracker{states: []domain.Issue{{ID: "1", Identifier: "ABC-1", State: "In Review"}}}
	runner := &recordingRunner{}
	store := &memoryStateStore{loaded: PersistedState{Version: persistedStateVersion, Running: []PersistedRun{{
		Issue:     domain.Issue{ID: "1", Identifier: "ABC-1", State: "Todo"},
		Workspace: "/tmp/ABC-1",
		Attempt:   0,
		Phase:     "running",
		StartedAt: time.Now().Add(-time.Minute),
	}}}}
	orch := newTestOrchestratorWithStore(t, tracker, runner, config.AgentConfig{MaxConcurrentAgents: 1, MaxRetryBackoff: time.Minute}, store)

	if err := orch.Recover(context.Background()); err != nil {
		t.Fatalf("Recover returned error: %v", err)
	}
	snap := orch.Snapshot()
	if len(snap.Retrying) != 0 || len(snap.Running) != 0 {
		t.Fatalf("non-active running issue should be dropped, got running=%#v retrying=%#v", snap.Running, snap.Retrying)
	}
}

func TestRecoverDropsTerminalPersistedRunningAndCleansWorkspace(t *testing.T) {
	tracker := &fakeTracker{states: []domain.Issue{{ID: "1", Identifier: "ABC-1", State: "Done"}}}
	runner := &recordingRunner{}
	orch := newTestOrchestratorWithAgent(t, tracker, runner, config.AgentConfig{MaxConcurrentAgents: 1, MaxRetryBackoff: time.Minute})
	ws, err := orch.workspace.Ensure(domain.Issue{ID: "1", Identifier: "ABC-1", State: "Todo"})
	if err != nil {
		t.Fatal(err)
	}
	store := &memoryStateStore{loaded: PersistedState{Version: persistedStateVersion, Running: []PersistedRun{{
		Issue:     domain.Issue{ID: "1", Identifier: "ABC-1", State: "Todo"},
		Workspace: ws.Path,
		Attempt:   0,
		Phase:     "running",
		StartedAt: time.Now().Add(-time.Minute),
	}}}}
	orch.stateStore = store

	if err := orch.Recover(context.Background()); err != nil {
		t.Fatalf("Recover returned error: %v", err)
	}
	if _, err := os.Stat(ws.Path); !os.IsNotExist(err) {
		t.Fatalf("terminal recovered workspace was not cleaned up: %v", err)
	}
}

func TestRecoverReturnsTrackerRefreshError(t *testing.T) {
	tracker := &fakeTracker{err: errors.New("linear unavailable")}
	runner := &recordingRunner{}
	store := &memoryStateStore{loaded: PersistedState{Version: persistedStateVersion, Retrying: []PersistedRetry{{
		Entry: domain.RetryEntry{IssueID: "1", Identifier: "ABC-1", Attempt: 1, DueAt: time.Now().Add(-time.Second)},
		Issue: domain.Issue{ID: "1", Identifier: "ABC-1", State: "Todo"},
	}}}}
	orch := newTestOrchestratorWithStore(t, tracker, runner, config.AgentConfig{MaxConcurrentAgents: 1, MaxRetryBackoff: time.Minute}, store)

	err := orch.Recover(context.Background())
	if err == nil || !strings.Contains(err.Error(), "linear unavailable") {
		t.Fatalf("expected tracker refresh error, got %v", err)
	}
	if got := runner.identifiers(); len(got) != 0 {
		t.Fatalf("worker dispatched despite recovery error: %v", got)
	}
}

func TestStateStorePersistsRunningActivityMetadata(t *testing.T) {
	tracker := &fakeTracker{candidates: []domain.Issue{{ID: "1", Identifier: "ABC-1", State: "Todo"}}}
	runner := newActivityGateRunner()
	defer runner.release()
	store := &memoryStateStore{}
	orch := newTestOrchestratorWithStore(t, tracker, runner, config.AgentConfig{MaxConcurrentAgents: 1, MaxRetryBackoff: time.Minute}, store)

	if err := orch.Tick(context.Background()); err != nil {
		t.Fatalf("Tick returned error: %v", err)
	}
	runner.waitStarted(t)
	run := waitForPersistedRun(t, store, func(run PersistedRun) bool {
		return run.Phase == "running"
	})
	initial, event := persistedRunActivityMetadata(run)
	if initial.IsZero() || event != "started" {
		t.Fatalf("persisted initial activity metadata = (%v, %q), want non-zero started", initial, event)
	}
	time.Sleep(20 * time.Millisecond)

	if !runner.emitActivity("item/completed") {
		t.Fatal("orchestrator did not pass an activity callback to the runner")
	}
	run = waitForPersistedRun(t, store, func(run PersistedRun) bool {
		lastEventAt, lastEvent := persistedRunActivityMetadata(run)
		return lastEvent == "item/completed" && lastEventAt.After(initial)
	})
	lastEventAt, lastEvent := persistedRunActivityMetadata(run)
	if lastEvent != "item/completed" || !lastEventAt.After(initial) {
		t.Fatalf("persisted activity metadata = (%v, %q), want event after %v", lastEventAt, lastEvent, initial)
	}
}

func TestRecoverConvertsLegacyRunningStateFileToDueRetry(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/orchestrator-state.json"
	body := []byte(`{
  "version": 1,
  "running": [
    {
      "issue": {"id": "1", "identifier": "ABC-1", "state": "Todo", "labels": null, "blocked_by": null},
      "workspace": "/tmp/ABC-1",
      "attempt": 0,
      "phase": "running",
      "started_at": "2026-07-05T10:00:00Z"
    }
  ]
}`)
	if err := os.WriteFile(path, body, 0o644); err != nil {
		t.Fatal(err)
	}
	tracker := &fakeTracker{states: []domain.Issue{{ID: "1", Identifier: "ABC-1", State: "Todo"}}}
	runner := &recordingRunner{}
	store := NewFileStateStore(path)
	orch := newTestOrchestratorWithStore(t, tracker, runner, config.AgentConfig{MaxConcurrentAgents: 1, MaxRetryBackoff: time.Minute}, store)

	if err := orch.Recover(context.Background()); err != nil {
		t.Fatalf("Recover returned error for legacy state file: %v", err)
	}
	snap := orch.Snapshot()
	if len(snap.Running) != 0 {
		t.Fatalf("legacy recovered process should not restore old goroutines as running: %#v", snap.Running)
	}
	if len(snap.Retrying) != 1 || snap.Retrying[0].Attempt != 1 || !strings.Contains(snap.Retrying[0].Error, "recovered_after_restart") {
		t.Fatalf("legacy active running issue was not converted to retry: %#v", snap.Retrying)
	}
}

func TestStateStorePersistsRunningAndFinalizingPhases(t *testing.T) {
	tracker := &fakeTracker{candidates: []domain.Issue{{ID: "1", Identifier: "ABC-1", State: "Todo"}}}
	runner := newGateRunner()
	defer runner.release()
	publisher := newBlockingPublisher()
	store := &memoryStateStore{}
	orch := newTestOrchestratorWithStoreAndPublisher(t, tracker, runner, config.AgentConfig{MaxConcurrentAgents: 1, MaxTurns: 1, MaxRetryBackoff: time.Minute}, store, publisher)

	if err := orch.Tick(context.Background()); err != nil {
		t.Fatalf("Tick returned error: %v", err)
	}
	eventuallyOrchestrator(t, func() bool {
		state := store.latest()
		return len(state.Running) == 1 && state.Running[0].Phase == "running"
	})
	runner.release()
	publisher.waitStarted(t)
	eventuallyOrchestrator(t, func() bool {
		state := store.latest()
		return len(state.Running) == 1 && state.Running[0].Phase == "finalizing"
	})
	publisher.release()
	publisher.waitDone(t)
}

func newTestOrchestrator(t *testing.T, tracker *fakeTracker, runner Runner, max int) *Orchestrator {
	t.Helper()
	return newTestOrchestratorWithAgent(t, tracker, runner, config.AgentConfig{MaxConcurrentAgents: max, MaxRetryBackoff: time.Minute})
}

func newTestOrchestratorWithAgent(t *testing.T, tracker *fakeTracker, runner Runner, agent config.AgentConfig) *Orchestrator {
	t.Helper()
	root := t.TempDir()
	cfg := config.ServiceConfig{
		Tracker: config.TrackerConfig{ActiveStates: []string{"Todo", "In Progress"}, TerminalStates: []string{"Done", "Closed"}},
		Agent:   agent,
	}
	manager := workspace.NewManager(config.WorkspaceConfig{Root: root}, config.HooksConfig{Timeout: time.Second})
	return New(cfg, tracker, manager, runner)
}

func newTestOrchestratorWithPublisher(t *testing.T, tracker *fakeTracker, runner Runner, agent config.AgentConfig, publisher HandoffPublisher) *Orchestrator {
	t.Helper()
	root := t.TempDir()
	cfg := config.ServiceConfig{
		Tracker: config.TrackerConfig{ActiveStates: []string{"Todo", "In Progress"}, TerminalStates: []string{"Done", "Closed"}},
		Agent:   agent,
	}
	manager := workspace.NewManager(config.WorkspaceConfig{Root: root}, config.HooksConfig{Timeout: time.Second})
	return New(cfg, tracker, manager, runner, WithHandoffPublisher(publisher))
}

func newTestOrchestratorWithStore(t *testing.T, tracker *fakeTracker, runner Runner, agent config.AgentConfig, store StateStore) *Orchestrator {
	t.Helper()
	root := t.TempDir()
	cfg := config.ServiceConfig{
		Tracker: config.TrackerConfig{ActiveStates: []string{"Todo", "In Progress"}, TerminalStates: []string{"Done", "Closed"}},
		Agent:   agent,
	}
	manager := workspace.NewManager(config.WorkspaceConfig{Root: root}, config.HooksConfig{Timeout: time.Second})
	return New(cfg, tracker, manager, runner, WithStateStore(store))
}

func newTestOrchestratorWithStoreAndPublisher(t *testing.T, tracker *fakeTracker, runner Runner, agent config.AgentConfig, store StateStore, publisher HandoffPublisher) *Orchestrator {
	t.Helper()
	root := t.TempDir()
	cfg := config.ServiceConfig{
		Tracker: config.TrackerConfig{ActiveStates: []string{"Todo", "In Progress"}, TerminalStates: []string{"Done", "Closed"}},
		Agent:   agent,
	}
	manager := workspace.NewManager(config.WorkspaceConfig{Root: root}, config.HooksConfig{Timeout: time.Second})
	return New(cfg, tracker, manager, runner, WithStateStore(store), WithHandoffPublisher(publisher))
}

func dispatchOrder(orch *Orchestrator) []string {
	orch.mu.Lock()
	defer orch.mu.Unlock()
	return append([]string(nil), orch.dispatchOrder...)
}

func sameStrings(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}

type fakeTracker struct {
	candidates []domain.Issue
	states     []domain.Issue
	err        error
}

func (f *fakeTracker) FetchCandidateIssues(context.Context) ([]domain.Issue, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.candidates, nil
}
func (f *fakeTracker) FetchIssuesByStates(context.Context, []string) ([]domain.Issue, error) {
	if f.err != nil {
		return nil, f.err
	}
	return nil, nil
}
func (f *fakeTracker) FetchIssueStatesByIDs(context.Context, []string) ([]domain.Issue, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.states, nil
}

type recordingRunner struct {
	mu        sync.Mutex
	seen      []string
	attemptsV []int
	err       error
}

type fakePublisher struct {
	mu   sync.Mutex
	seen []string
	err  error
}

func (p *fakePublisher) Publish(ctx context.Context, issue domain.Issue, ws workspace.Workspace, result RunResult) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.seen = append(p.seen, issue.Identifier)
	return p.err
}

func (p *fakePublisher) identifiers() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.seen...)
}

func (p *fakePublisher) waitFor(n int) {
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if len(p.identifiers()) >= n {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

type blockingPublisher struct {
	started  chan struct{}
	released chan struct{}
	done     chan struct{}
	canceled chan struct{}
}

func newBlockingPublisher() *blockingPublisher {
	return &blockingPublisher{
		started:  make(chan struct{}),
		released: make(chan struct{}),
		done:     make(chan struct{}),
		canceled: make(chan struct{}),
	}
}

func (p *blockingPublisher) Publish(ctx context.Context, issue domain.Issue, ws workspace.Workspace, result RunResult) error {
	close(p.started)
	defer close(p.done)
	select {
	case <-ctx.Done():
		close(p.canceled)
		return ctx.Err()
	case <-p.released:
		return nil
	}
}

func (p *blockingPublisher) waitStarted(t *testing.T) {
	t.Helper()
	select {
	case <-p.started:
	case <-time.After(time.Second):
		t.Fatal("publisher did not start")
	}
}

func (p *blockingPublisher) release() {
	close(p.released)
}

func (p *blockingPublisher) waitDone(t *testing.T) {
	t.Helper()
	select {
	case <-p.done:
	case <-time.After(time.Second):
		t.Fatal("publisher did not finish")
	}
}

func (r *recordingRunner) Run(ctx context.Context, issue domain.Issue, ws workspace.Workspace, attempt int) (RunResult, error) {
	r.mu.Lock()
	r.seen = append(r.seen, issue.Identifier)
	r.attemptsV = append(r.attemptsV, attempt)
	r.mu.Unlock()
	return RunResult{SessionID: "s", ThreadID: "t", TurnID: "u", TurnCount: 1}, r.err
}

func (r *recordingRunner) waitFor(n int) {
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if len(r.identifiers()) >= n {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (r *recordingRunner) identifiers() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.seen...)
}

func (r *recordingRunner) attempts() []int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]int(nil), r.attemptsV...)
}

type blockingRunner struct {
	started  chan struct{}
	released chan struct{}
}

func (r *blockingRunner) Run(ctx context.Context, issue domain.Issue, ws workspace.Workspace, attempt int) (RunResult, error) {
	close(r.started)
	<-ctx.Done()
	close(r.released)
	return RunResult{}, ctx.Err()
}

type gateRunner struct {
	releaseOnce sync.Once
	released    chan struct{}
}

func newGateRunner() *gateRunner {
	return &gateRunner{released: make(chan struct{})}
}

func (r *gateRunner) Run(ctx context.Context, issue domain.Issue, ws workspace.Workspace, attempt int) (RunResult, error) {
	select {
	case <-ctx.Done():
		return RunResult{}, ctx.Err()
	case <-r.released:
		return RunResult{SessionID: "s", ThreadID: "t", TurnID: "u", TurnCount: 1}, nil
	}
}

func (r *gateRunner) release() {
	r.releaseOnce.Do(func() { close(r.released) })
}

type activityGateRunner struct {
	startOnce   sync.Once
	releaseOnce sync.Once
	started     chan struct{}
	released    chan struct{}
	mu          sync.Mutex
	onActivity  func(string)
}

func newActivityGateRunner() *activityGateRunner {
	return &activityGateRunner{started: make(chan struct{}), released: make(chan struct{})}
}

func (r *activityGateRunner) Run(ctx context.Context, issue domain.Issue, ws workspace.Workspace, attempt int) (RunResult, error) {
	r.startOnce.Do(func() { close(r.started) })
	select {
	case <-ctx.Done():
		return RunResult{}, ctx.Err()
	case <-r.released:
		return RunResult{SessionID: "s", ThreadID: "t", TurnID: "u", TurnCount: 1}, nil
	}
}

func (r *activityGateRunner) RunWithActivity(ctx context.Context, issue domain.Issue, ws workspace.Workspace, attempt int, onActivity func(string)) (RunResult, error) {
	r.mu.Lock()
	r.onActivity = onActivity
	r.mu.Unlock()
	return r.Run(ctx, issue, ws, attempt)
}

func (r *activityGateRunner) emitActivity(label string) bool {
	r.mu.Lock()
	onActivity := r.onActivity
	r.mu.Unlock()
	if onActivity == nil {
		return false
	}
	onActivity(label)
	return true
}

func (r *activityGateRunner) waitStarted(t *testing.T) {
	t.Helper()
	select {
	case <-r.started:
	case <-time.After(time.Second):
		t.Fatal("runner did not start")
	}
}

func (r *activityGateRunner) release() {
	r.releaseOnce.Do(func() { close(r.released) })
}

type memoryStateStore struct {
	mu     sync.Mutex
	loaded PersistedState
	saves  []PersistedState
	err    error
}

func (s *memoryStateStore) Load(context.Context) (PersistedState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return PersistedState{}, s.err
	}
	return s.loaded, nil
}

func (s *memoryStateStore) Save(_ context.Context, state PersistedState) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	s.saves = append(s.saves, state)
	s.loaded = state
	return nil
}

func (s *memoryStateStore) latest() PersistedState {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.saves) == 0 {
		return PersistedState{}
	}
	return s.saves[len(s.saves)-1]
}

func waitForPersistedRun(t *testing.T, store *memoryStateStore, check func(PersistedRun) bool) PersistedRun {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	var latest PersistedState
	for time.Now().Before(deadline) {
		latest = store.latest()
		for _, run := range latest.Running {
			if check(run) {
				return run
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for persisted running row; latest running=%#v", latest.Running)
	return PersistedRun{}
}

func persistedRunActivityMetadata(run PersistedRun) (time.Time, string) {
	return run.LastEventAt, run.LastEvent
}

func eventuallyOrchestrator(t *testing.T, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if check() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition was not met before timeout")
}

func waitForRetry(t *testing.T, orch *Orchestrator, issueID string) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		snap := orch.Snapshot()
		if len(snap.Retrying) > 0 && snap.Retrying[0].IssueID == issueID {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for retry")
}

func waitForRunningPhase(t *testing.T, orch *Orchestrator, phase string) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		snap := orch.Snapshot()
		if len(snap.Running) > 0 && snap.Running[0].Phase == phase {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for running phase %q; snapshot %#v", phase, orch.Snapshot().Running)
}

func waitForNoRetry(t *testing.T, orch *Orchestrator, issueID string) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		snap := orch.Snapshot()
		found := false
		for _, retry := range snap.Retrying {
			if retry.IssueID == issueID {
				found = true
				break
			}
		}
		if !found {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("retry for issue %s remained queued", issueID)
}
