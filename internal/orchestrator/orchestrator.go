package orchestrator

import (
	"context"
	"fmt"
	"path/filepath"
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

type activityRunner interface {
	RunWithActivity(context.Context, domain.Issue, workspace.Workspace, int, func()) (RunResult, error)
}

type labeledActivityRunner interface {
	RunWithActivity(context.Context, domain.Issue, workspace.Workspace, int, func(string)) (RunResult, error)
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
	cfg        config.ServiceConfig
	tracker    tracker.Client
	workspace  *workspace.Manager
	runner     Runner
	publisher  HandoffPublisher
	stateStore StateStore

	mu            sync.Mutex
	running       map[string]runningRun
	claimed       map[string]bool
	completed     map[string]bool
	retrying      map[string]domain.RetryEntry
	retryIssues   map[string]domain.Issue
	dispatchOrder []string
}

type runningRun struct {
	issue       domain.Issue
	workspace   workspace.Workspace
	cancel      context.CancelFunc
	startedAt   time.Time
	lastEventAt time.Time
	lastEvent   string
	phase       string
	finalizing  bool
	attempt     int
	sessionID   string
	threadID    string
	turnID      string
	turnCount   int
}

type Option func(*Orchestrator)

func WithHandoffPublisher(publisher HandoffPublisher) Option {
	return func(o *Orchestrator) {
		o.publisher = publisher
	}
}

func WithStateStore(store StateStore) Option {
	return func(o *Orchestrator) {
		o.stateStore = store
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

func (o *Orchestrator) Recover(ctx context.Context) error {
	if o.stateStore == nil {
		return nil
	}
	state, err := o.stateStore.Load(ctx)
	if err != nil {
		return err
	}
	currentStates, err := o.fetchPersistedIssueStates(ctx, state)
	if err != nil {
		return err
	}
	completed := map[string]bool{}
	for _, id := range state.Completed {
		if strings.TrimSpace(id) != "" {
			completed[id] = true
		}
	}
	retrying := map[string]domain.RetryEntry{}
	retryIssues := map[string]domain.Issue{}
	for _, persisted := range state.Retrying {
		issue := persisted.Issue
		entry := persisted.Entry
		id := entry.IssueID
		if id == "" {
			id = issue.ID
			entry.IssueID = id
		}
		if id == "" {
			continue
		}
		if refreshed, ok := currentStates[id]; ok {
			issue.State = refreshed.State
			if issue.Identifier == "" {
				issue.Identifier = refreshed.Identifier
			}
		}
		if issue.ID == "" {
			issue.ID = id
		}
		if entry.Identifier == "" {
			entry.Identifier = issue.Identifier
		}
		if !o.isActive(issue.State) {
			continue
		}
		retrying[id] = entry
		retryIssues[id] = issue
	}
	now := time.Now().UTC()
	for _, run := range state.Running {
		issue := run.Issue
		if issue.ID == "" {
			continue
		}
		if refreshed, ok := currentStates[issue.ID]; ok {
			issue.State = refreshed.State
			if issue.Identifier == "" {
				issue.Identifier = refreshed.Identifier
			}
		}
		if o.isTerminal(issue.State) {
			if run.Workspace != "" {
				_ = o.workspace.Cleanup(workspace.Workspace{
					Path:         run.Workspace,
					WorkspaceKey: filepath.Base(run.Workspace),
				})
			}
			continue
		}
		if !o.isActive(issue.State) {
			continue
		}
		retrying[issue.ID] = domain.RetryEntry{
			IssueID:    issue.ID,
			Identifier: issue.Identifier,
			Attempt:    run.Attempt + 1,
			DueAt:      now,
			Error:      "recovered_after_restart: previous worker interrupted",
		}
		retryIssues[issue.ID] = issue
	}
	o.mu.Lock()
	o.running = map[string]runningRun{}
	o.claimed = map[string]bool{}
	o.completed = completed
	o.retrying = retrying
	o.retryIssues = retryIssues
	o.mu.Unlock()
	return o.saveState(ctx)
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
			if err := o.saveState(ctx); err != nil {
				return err
			}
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
			if saveErr := o.saveState(ctx); saveErr != nil {
				return saveErr
			}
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
	mutated := false
	for _, issue := range states {
		if o.isTerminal(issue.State) {
			o.mu.Lock()
			run, ok := o.running[issue.ID]
			if ok {
				run.cancel()
				delete(o.running, issue.ID)
				delete(o.claimed, issue.ID)
				mutated = true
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
				mutated = true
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
				mutated = true
				continue
			}
			run.cancel()
			delete(o.running, issue.ID)
			delete(o.claimed, issue.ID)
			mutated = true
		}
		o.mu.Unlock()
	}
	if mutated {
		return o.saveState(ctx)
	}
	return nil
}

func (o *Orchestrator) Snapshot() Snapshot {
	o.mu.Lock()
	defer o.mu.Unlock()
	now := time.Now().UTC()
	running := make([]domain.RunningEntry, 0, len(o.running))
	for _, run := range o.running {
		lastEventAt, lastEvent := runActivityMetadata(run)
		secondsSinceLastEvent := elapsedSecondsSince(now, lastEventAt)
		possiblyStalled := false
		if o.cfg.Codex.StallTimeout > 0 && !lastEventAt.IsZero() {
			possiblyStalled = !now.Before(lastEventAt.Add(o.cfg.Codex.StallTimeout))
		}
		running = append(running, domain.RunningEntry{
			Issue:                 run.issue,
			SessionID:             run.sessionID,
			ThreadID:              run.threadID,
			TurnID:                run.turnID,
			Workspace:             run.workspace.Path,
			State:                 run.issue.State,
			Phase:                 run.phase,
			TurnCount:             run.turnCount,
			StartedAt:             run.startedAt,
			LastEventAt:           lastEventAt,
			SecondsRunning:        elapsedSecondsSince(now, run.startedAt),
			SecondsSinceLastEvent: secondsSinceLastEvent,
			LastEvent:             lastEvent,
			PossiblyStalled:       possiblyStalled,
		})
	}
	retrying := make([]domain.RetryEntry, 0, len(o.retrying))
	for _, retry := range o.retrying {
		retrying = append(retrying, retry)
	}
	sort.Slice(retrying, func(i, j int) bool { return retrying[i].DueAt.Before(retrying[j].DueAt) })
	return Snapshot{
		GeneratedAt: now,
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
	startedAt := time.Now().UTC()
	run := runningRun{issue: issue, workspace: ws, cancel: cancel, startedAt: startedAt, lastEventAt: startedAt, lastEvent: "started", phase: "starting", attempt: attempt}
	o.mu.Lock()
	o.running[issue.ID] = run
	o.claimed[issue.ID] = true
	o.dispatchOrder = append(o.dispatchOrder, issue.Identifier)
	o.mu.Unlock()
	if err := o.saveState(parent); err != nil {
		cancel()
		o.mu.Lock()
		delete(o.running, issue.ID)
		delete(o.claimed, issue.ID)
		o.mu.Unlock()
		return err
	}
	go o.runWorker(ctx, issue, ws, attempt)
	return nil
}

func (o *Orchestrator) runWorker(ctx context.Context, issue domain.Issue, ws workspace.Workspace, attempt int) {
	o.setRunPhase(issue.ID, "running")
	onActivity := func() { o.recordRunActivity(issue.ID, "activity") }
	onLabeledActivity := func(label string) { o.recordRunActivity(issue.ID, label) }
	var result RunResult
	var err error
	if runner, ok := o.runner.(labeledActivityRunner); ok {
		result, err = runner.RunWithActivity(ctx, issue, ws, attempt, onLabeledActivity)
	} else if runner, ok := o.runner.(activityRunner); ok {
		result, err = runner.RunWithActivity(ctx, issue, ws, attempt, onActivity)
	} else {
		result, err = o.runner.Run(ctx, issue, ws, attempt)
	}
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
	run, ok := o.running[issue.ID]
	if !ok {
		o.mu.Unlock()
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
		o.mu.Unlock()
		_ = o.saveState(context.Background())
		return
	}
	o.completed[issue.ID] = true
	if final {
		delete(o.retrying, issue.ID)
		delete(o.retryIssues, issue.ID)
		o.mu.Unlock()
		_ = o.saveState(context.Background())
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
	o.mu.Unlock()
	_ = o.saveState(context.Background())
}

func (o *Orchestrator) markFinalizing(issueID string, result RunResult) bool {
	o.mu.Lock()
	run, ok := o.running[issueID]
	if !ok {
		o.mu.Unlock()
		return false
	}
	run.finalizing = true
	run.phase = "finalizing"
	run.sessionID = result.SessionID
	run.threadID = result.ThreadID
	run.turnID = result.TurnID
	run.turnCount = result.TurnCount
	o.running[issueID] = run
	o.mu.Unlock()
	_ = o.saveState(context.Background())
	return true
}

func (o *Orchestrator) setRunPhase(issueID, phase string) {
	o.mu.Lock()
	run, ok := o.running[issueID]
	if !ok {
		o.mu.Unlock()
		return
	}
	run.phase = phase
	o.running[issueID] = run
	o.mu.Unlock()
	_ = o.saveState(context.Background())
}

func (o *Orchestrator) recordRunActivity(issueID, label string) {
	o.mu.Lock()
	run, ok := o.running[issueID]
	if !ok {
		o.mu.Unlock()
		return
	}
	run.lastEventAt = time.Now().UTC()
	if label = strings.TrimSpace(label); label != "" {
		run.lastEvent = label
	}
	o.running[issueID] = run
	o.mu.Unlock()
	_ = o.saveState(context.Background())
}

func runActivityMetadata(run runningRun) (time.Time, string) {
	lastEventAt := run.lastEventAt
	if lastEventAt.IsZero() {
		lastEventAt = run.startedAt
	}
	lastEvent := strings.TrimSpace(run.lastEvent)
	if lastEvent == "" {
		lastEvent = "started"
	}
	return lastEventAt, lastEvent
}

func elapsedSecondsSince(now, since time.Time) int64 {
	if since.IsZero() || now.Before(since) {
		return 0
	}
	return int64(now.Sub(since).Seconds())
}

func (o *Orchestrator) saveState(ctx context.Context) error {
	if o.stateStore == nil {
		return nil
	}
	return o.stateStore.Save(ctx, o.persistedState())
}

func (o *Orchestrator) persistedState() PersistedState {
	o.mu.Lock()
	defer o.mu.Unlock()
	state := PersistedState{
		Version:   persistedStateVersion,
		SavedAt:   time.Now().UTC(),
		Completed: sortedCompleted(o.completed),
	}
	for id, retry := range o.retrying {
		issue, ok := o.retryIssues[id]
		if !ok {
			continue
		}
		state.Retrying = append(state.Retrying, PersistedRetry{Entry: retry, Issue: issue})
	}
	sort.Slice(state.Retrying, func(i, j int) bool {
		return state.Retrying[i].Entry.Identifier < state.Retrying[j].Entry.Identifier
	})
	for _, run := range o.running {
		lastEventAt, lastEvent := runActivityMetadata(run)
		state.Running = append(state.Running, PersistedRun{
			Issue:       run.issue,
			Workspace:   run.workspace.Path,
			Attempt:     run.attempt,
			Phase:       run.phase,
			StartedAt:   run.startedAt,
			LastEventAt: lastEventAt,
			LastEvent:   lastEvent,
		})
	}
	sort.Slice(state.Running, func(i, j int) bool {
		return state.Running[i].Issue.Identifier < state.Running[j].Issue.Identifier
	})
	return state
}

func (o *Orchestrator) fetchPersistedIssueStates(ctx context.Context, state PersistedState) (map[string]domain.Issue, error) {
	idSet := map[string]bool{}
	for _, retry := range state.Retrying {
		id := retry.Entry.IssueID
		if id == "" {
			id = retry.Issue.ID
		}
		if id != "" {
			idSet[id] = true
		}
	}
	for _, run := range state.Running {
		if run.Issue.ID != "" {
			idSet[run.Issue.ID] = true
		}
	}
	if len(idSet) == 0 {
		return nil, nil
	}
	ids := make([]string, 0, len(idSet))
	for id := range idSet {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	issues, err := o.tracker.FetchIssueStatesByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := map[string]domain.Issue{}
	for _, issue := range issues {
		out[issue.ID] = issue
	}
	return out, nil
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
