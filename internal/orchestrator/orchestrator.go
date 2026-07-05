package orchestrator

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jialuohu/symphony-go/internal/config"
	"github.com/jialuohu/symphony-go/internal/domain"
	"github.com/jialuohu/symphony-go/internal/tracker"
	"github.com/jialuohu/symphony-go/internal/workspace"
)

type Runner interface {
	Run(context.Context, domain.Issue, workspace.Workspace, int) (RunResult, error)
}

type HandoffPublisher interface {
	Publish(context.Context, domain.Issue, workspace.Workspace, RunResult) error
}

type RunResult struct {
	SessionID string
	ThreadID  string
	TurnID    string
	TurnCount int
}

type Snapshot struct {
	GeneratedAt time.Time             `json:"generated_at"`
	Running     []domain.RunningEntry `json:"running"`
	Retrying    []domain.RetryEntry   `json:"retrying"`
	Counts      map[string]int        `json:"counts"`
	CodexTotals domain.TokenTotals    `json:"codex_totals"`
	RateLimits  any                   `json:"rate_limits,omitempty"`
}

type Orchestrator struct {
	cfg       config.ServiceConfig
	tracker   tracker.Client
	workspace *workspace.Manager
	runner    Runner
	publisher HandoffPublisher

	mu            sync.Mutex
	running       map[string]runningRun
	claimed       map[string]bool
	completed     map[string]bool
	retrying      map[string]domain.RetryEntry
	retryIssues   map[string]domain.Issue
	dispatchOrder []string
}

type runningRun struct {
	issue      domain.Issue
	workspace  workspace.Workspace
	cancel     context.CancelFunc
	startedAt  time.Time
	phase      string
	finalizing bool
	sessionID  string
	threadID   string
	turnID     string
	turnCount  int
}

type Option func(*Orchestrator)

func WithHandoffPublisher(publisher HandoffPublisher) Option {
	return func(o *Orchestrator) {
		o.publisher = publisher
	}
}

func New(cfg config.ServiceConfig, tracker tracker.Client, workspace *workspace.Manager, runner Runner, opts ...Option) *Orchestrator {
	orch := &Orchestrator{
		cfg:         cfg,
		tracker:     tracker,
		workspace:   workspace,
		runner:      runner,
		running:     map[string]runningRun{},
		claimed:     map[string]bool{},
		completed:   map[string]bool{},
		retrying:    map[string]domain.RetryEntry{},
		retryIssues: map[string]domain.Issue{},
	}
	for _, opt := range opts {
		opt(orch)
	}
	return orch
}

func (o *Orchestrator) Tick(ctx context.Context) error {
	if err := o.Reconcile(ctx); err != nil {
		return err
	}
	if err := o.dispatchDueRetries(ctx); err != nil {
		return err
	}
	issues, err := o.tracker.FetchCandidateIssues(ctx)
	if err != nil {
		return err
	}
	sortIssues(issues)
	for _, issue := range issues {
		if !o.canDispatch(issue) {
			continue
		}
		if err := o.startRun(ctx, issue, 0); err != nil {
			return err
		}
	}
	return nil
}

func (o *Orchestrator) dispatchDueRetries(ctx context.Context) error {
	now := time.Now()
	o.mu.Lock()
	due := make([]domain.RetryEntry, 0, len(o.retrying))
	ids := make([]string, 0, len(o.retrying))
	issues := map[string]domain.Issue{}
	for id, retry := range o.retrying {
		if retry.DueAt.After(now) {
			continue
		}
		issue, ok := o.retryIssues[id]
		if !ok {
			continue
		}
		due = append(due, retry)
		ids = append(ids, id)
		issues[id] = issue
	}
	o.mu.Unlock()
	if len(due) == 0 {
		return nil
	}
	sort.Slice(due, func(i, j int) bool { return due[i].DueAt.Before(due[j].DueAt) })
	stateIssues, err := o.tracker.FetchIssueStatesByIDs(ctx, ids)
	if err != nil {
		return err
	}
	states := map[string]string{}
	for _, issue := range stateIssues {
		states[issue.ID] = issue.State
	}
	for _, retry := range due {
		issue := issues[retry.IssueID]
		if state, ok := states[retry.IssueID]; ok {
			issue.State = state
		}
		if !o.isActive(issue.State) {
			o.mu.Lock()
			delete(o.retrying, retry.IssueID)
			delete(o.retryIssues, retry.IssueID)
			o.mu.Unlock()
			continue
		}
		if !o.canDispatchRetry(issue) {
			continue
		}
		o.mu.Lock()
		delete(o.retrying, retry.IssueID)
		delete(o.retryIssues, retry.IssueID)
		o.mu.Unlock()
		if err := o.startRun(ctx, issue, retry.Attempt); err != nil {
			o.mu.Lock()
			o.retrying[retry.IssueID] = retry
			o.retryIssues[retry.IssueID] = issue
			o.mu.Unlock()
			return err
		}
	}
	return nil
}

func (o *Orchestrator) Reconcile(ctx context.Context) error {
	o.mu.Lock()
	ids := make([]string, 0, len(o.running))
	for id := range o.running {
		ids = append(ids, id)
	}
	o.mu.Unlock()
	if len(ids) == 0 {
		return nil
	}
	states, err := o.tracker.FetchIssueStatesByIDs(ctx, ids)
	if err != nil {
		return err
	}
	for _, issue := range states {
		if o.isTerminal(issue.State) {
			o.mu.Lock()
			run, ok := o.running[issue.ID]
			if ok {
				run.cancel()
				delete(o.running, issue.ID)
				delete(o.claimed, issue.ID)
			}
			o.mu.Unlock()
			if ok {
				_ = o.workspace.Cleanup(run.workspace)
			}
			continue
		}
		if o.isActive(issue.State) {
			o.mu.Lock()
			if run, ok := o.running[issue.ID]; ok {
				run.issue.State = issue.State
				o.running[issue.ID] = run
			}
			o.mu.Unlock()
			continue
		}
		o.mu.Lock()
		run, ok := o.running[issue.ID]
		if ok {
			if run.finalizing {
				run.issue.State = issue.State
				o.running[issue.ID] = run
				o.mu.Unlock()
				continue
			}
			run.cancel()
			delete(o.running, issue.ID)
			delete(o.claimed, issue.ID)
		}
		o.mu.Unlock()
	}
	return nil
}

func (o *Orchestrator) Snapshot() Snapshot {
	o.mu.Lock()
	defer o.mu.Unlock()
	running := make([]domain.RunningEntry, 0, len(o.running))
	for _, run := range o.running {
		running = append(running, domain.RunningEntry{
			Issue:       run.issue,
			SessionID:   run.sessionID,
			ThreadID:    run.threadID,
			TurnID:      run.turnID,
			Workspace:   run.workspace.Path,
			State:       run.issue.State,
			Phase:       run.phase,
			TurnCount:   run.turnCount,
			StartedAt:   run.startedAt,
			LastEventAt: run.startedAt,
		})
	}
	retrying := make([]domain.RetryEntry, 0, len(o.retrying))
	for _, retry := range o.retrying {
		retrying = append(retrying, retry)
	}
	sort.Slice(retrying, func(i, j int) bool { return retrying[i].DueAt.Before(retrying[j].DueAt) })
	return Snapshot{
		GeneratedAt: time.Now().UTC(),
		Running:     running,
		Retrying:    retrying,
		Counts:      map[string]int{"running": len(running), "retrying": len(retrying)},
	}
}

func (o *Orchestrator) canDispatch(issue domain.Issue) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.canDispatchLocked(issue, false, false)
}

func (o *Orchestrator) canDispatchRetry(issue domain.Issue) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.canDispatchLocked(issue, true, true)
}

func (o *Orchestrator) canDispatchLocked(issue domain.Issue, allowRetrying bool, allowCompleted bool) bool {
	if o.claimed[issue.ID] || len(o.running) >= o.maxConcurrent() {
		return false
	}
	if !allowRetrying {
		if _, ok := o.retrying[issue.ID]; ok {
			return false
		}
	}
	if !allowCompleted && o.completed[issue.ID] {
		return false
	}
	if !o.isActive(issue.State) || !o.hasRequiredLabels(issue.Labels) || !o.blockersTerminal(issue.BlockedBy) {
		return false
	}
	if !o.hasStateCapacity(issue.State) {
		return false
	}
	return true
}

func (o *Orchestrator) startRun(parent context.Context, issue domain.Issue, attempt int) error {
	ws, err := o.workspace.Ensure(issue)
	if err != nil {
		return err
	}
	if err := o.workspace.BeforeRun(ws); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(parent)
	run := runningRun{issue: issue, workspace: ws, cancel: cancel, startedAt: time.Now().UTC(), phase: "starting"}
	o.mu.Lock()
	o.running[issue.ID] = run
	o.claimed[issue.ID] = true
	o.dispatchOrder = append(o.dispatchOrder, issue.Identifier)
	o.mu.Unlock()
	go o.runWorker(ctx, issue, ws, attempt)
	return nil
}

func (o *Orchestrator) runWorker(ctx context.Context, issue domain.Issue, ws workspace.Workspace, attempt int) {
	o.setRunPhase(issue.ID, "running")
	result, err := o.runner.Run(ctx, issue, ws, attempt)
	_ = o.workspace.AfterRun(ws)
	final := o.isFinalAttempt(attempt)
	if err == nil && final && o.publisher != nil {
		if !o.markFinalizing(issue.ID, result) {
			return
		}
		if publishErr := o.publisher.Publish(ctx, issue, ws, result); publishErr != nil {
			err = fmt.Errorf("handoff_failed: %w", publishErr)
		}
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	run, ok := o.running[issue.ID]
	if !ok {
		return
	}
	run.sessionID = result.SessionID
	run.threadID = result.ThreadID
	run.turnID = result.TurnID
	run.turnCount = result.TurnCount
	delete(o.running, issue.ID)
	delete(o.claimed, issue.ID)
	if err != nil {
		o.retrying[issue.ID] = domain.RetryEntry{
			IssueID:    issue.ID,
			Identifier: issue.Identifier,
			Attempt:    attempt + 1,
			DueAt:      time.Now().Add(o.retryBackoff(attempt + 1)),
			Error:      err.Error(),
		}
		o.retryIssues[issue.ID] = issue
		return
	}
	o.completed[issue.ID] = true
	if final {
		delete(o.retrying, issue.ID)
		delete(o.retryIssues, issue.ID)
		return
	}
	nextAttempt := attempt + 1
	o.retrying[issue.ID] = domain.RetryEntry{
		IssueID:    issue.ID,
		Identifier: issue.Identifier,
		Attempt:    nextAttempt,
		DueAt:      time.Now(),
		Error:      "continuation",
	}
	o.retryIssues[issue.ID] = issue
}

func (o *Orchestrator) markFinalizing(issueID string, result RunResult) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	run, ok := o.running[issueID]
	if !ok {
		return false
	}
	run.finalizing = true
	run.phase = "finalizing"
	run.sessionID = result.SessionID
	run.threadID = result.ThreadID
	run.turnID = result.TurnID
	run.turnCount = result.TurnCount
	o.running[issueID] = run
	return true
}

func (o *Orchestrator) setRunPhase(issueID, phase string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	run, ok := o.running[issueID]
	if !ok {
		return
	}
	run.phase = phase
	o.running[issueID] = run
}

func (o *Orchestrator) isFinalAttempt(attempt int) bool {
	maxTurns := o.cfg.Agent.MaxTurns
	if maxTurns <= 0 {
		return true
	}
	return attempt+1 >= maxTurns
}

func (o *Orchestrator) retryBackoff(attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	backoff := time.Duration(10*(1<<(attempt-1))) * time.Second
	cap := o.cfg.Agent.MaxRetryBackoff
	if cap <= 0 {
		cap = 5 * time.Minute
	}
	if backoff > cap {
		return cap
	}
	return backoff
}

func (o *Orchestrator) maxConcurrent() int {
	if o.cfg.Agent.MaxConcurrentAgents > 0 {
		return o.cfg.Agent.MaxConcurrentAgents
	}
	return 10
}

func (o *Orchestrator) hasStateCapacity(state string) bool {
	limit, ok := o.cfg.Agent.MaxConcurrentAgentsByState[normalizeState(state)]
	if !ok || limit <= 0 {
		return true
	}
	running := 0
	for _, run := range o.running {
		if normalizeState(run.issue.State) == normalizeState(state) {
			running++
		}
	}
	return running < limit
}

func (o *Orchestrator) hasRequiredLabels(labels []string) bool {
	required := o.cfg.Tracker.RequiredLabels
	if len(required) == 0 {
		return true
	}
	have := map[string]bool{}
	for _, label := range labels {
		have[strings.ToLower(strings.TrimSpace(label))] = true
	}
	for _, label := range required {
		if !have[strings.ToLower(strings.TrimSpace(label))] {
			return false
		}
	}
	return true
}

func (o *Orchestrator) blockersTerminal(blockers []domain.BlockerRef) bool {
	for _, blocker := range blockers {
		if !o.isTerminal(blocker.State) {
			return false
		}
	}
	return true
}

func (o *Orchestrator) isActive(state string) bool {
	return containsState(o.cfg.Tracker.ActiveStates, state)
}

func (o *Orchestrator) isTerminal(state string) bool {
	return containsState(o.cfg.Tracker.TerminalStates, state)
}

func containsState(states []string, state string) bool {
	state = normalizeState(state)
	for _, candidate := range states {
		if normalizeState(candidate) == state {
			return true
		}
	}
	return false
}

func normalizeState(state string) string {
	return strings.ToLower(strings.TrimSpace(state))
}

func sortIssues(issues []domain.Issue) {
	sort.SliceStable(issues, func(i, j int) bool {
		left, right := issues[i], issues[j]
		if left.Priority != nil && right.Priority != nil && *left.Priority != *right.Priority {
			return *left.Priority < *right.Priority
		}
		if left.Priority != nil && right.Priority == nil {
			return true
		}
		if left.Priority == nil && right.Priority != nil {
			return false
		}
		if left.CreatedAt != nil && right.CreatedAt != nil && !left.CreatedAt.Equal(*right.CreatedAt) {
			return left.CreatedAt.Before(*right.CreatedAt)
		}
		return left.Identifier < right.Identifier
	})
}
