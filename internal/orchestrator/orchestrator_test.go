package orchestrator

import (
	"context"
	"errors"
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

func newTestOrchestrator(t *testing.T, tracker *fakeTracker, runner Runner, max int) *Orchestrator {
	t.Helper()
	root := t.TempDir()
	cfg := config.ServiceConfig{
		Tracker: config.TrackerConfig{ActiveStates: []string{"Todo", "In Progress"}, TerminalStates: []string{"Done", "Closed"}},
		Agent:   config.AgentConfig{MaxConcurrentAgents: max, MaxRetryBackoff: time.Minute},
	}
	manager := workspace.NewManager(config.WorkspaceConfig{Root: root}, config.HooksConfig{Timeout: time.Second})
	return New(cfg, tracker, manager, runner)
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
