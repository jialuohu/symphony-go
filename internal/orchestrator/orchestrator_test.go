package orchestrator

import (
	"context"
	"errors"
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
}

func (f *fakeTracker) FetchCandidateIssues(context.Context) ([]domain.Issue, error) {
	return f.candidates, nil
}
func (f *fakeTracker) FetchIssuesByStates(context.Context, []string) ([]domain.Issue, error) {
	return nil, nil
}
func (f *fakeTracker) FetchIssueStatesByIDs(context.Context, []string) ([]domain.Issue, error) {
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
