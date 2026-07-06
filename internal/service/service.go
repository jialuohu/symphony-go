package service

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/jialuohu/symphony-go/internal/agent"
	"github.com/jialuohu/symphony-go/internal/codex"
	"github.com/jialuohu/symphony-go/internal/config"
	"github.com/jialuohu/symphony-go/internal/domain"
	"github.com/jialuohu/symphony-go/internal/handoff"
	"github.com/jialuohu/symphony-go/internal/observability"
	"github.com/jialuohu/symphony-go/internal/orchestrator"
	"github.com/jialuohu/symphony-go/internal/sshworker"
	"github.com/jialuohu/symphony-go/internal/tracker"
	"github.com/jialuohu/symphony-go/internal/tracker/linear"
	"github.com/jialuohu/symphony-go/internal/tracker/memory"
	"github.com/jialuohu/symphony-go/internal/workflow"
	"github.com/jialuohu/symphony-go/internal/workspace"
)

type Options struct {
	WorkflowPath string
	LogsRoot     string
	Port         int
}

type App struct {
	workflowPath string
	cfg          config.ServiceConfig
	orchestrator *orchestrator.Orchestrator
	recoverMu    sync.Mutex
	recovered    bool
}

func ParseArgs(args []string) (Options, error) {
	fs := flag.NewFlagSet("symphony", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	var opts Options
	fs.StringVar(&opts.LogsRoot, "logs-root", "./log", "directory for logs")
	fs.IntVar(&opts.Port, "port", -1, "loopback HTTP observability port")
	if err := fs.Parse(args); err != nil {
		return Options{}, err
	}
	rest := fs.Args()
	switch len(rest) {
	case 0:
		opts.WorkflowPath = "WORKFLOW.md"
	case 1:
		opts.WorkflowPath = rest[0]
	default:
		return Options{}, fmt.Errorf("expected at most one workflow path")
	}
	return opts, nil
}

func Build(opts Options) (*App, error) {
	logsRoot := opts.LogsRoot
	if logsRoot == "" {
		logsRoot = "./log"
	}
	def, err := workflow.Load(opts.WorkflowPath)
	if err != nil {
		return nil, err
	}
	cfg, err := config.Resolve(def.Config, opts.WorkflowPath)
	if err != nil {
		return nil, err
	}
	if opts.Port >= 0 {
		cfg.Server.Port = opts.Port
	}
	trackerClient, tool, writer, err := buildTracker(cfg)
	if err != nil {
		return nil, err
	}
	codexClient := codex.NewClient(codex.Config{
		Command:     cfg.Codex.Command,
		ReadTimeout: cfg.Codex.ReadTimeout,
		TurnTimeout: cfg.Codex.TurnTimeout,
		ToolHandler: tool,
	})
	agentOptions := []agent.Option{}
	if len(cfg.Worker.SSHHosts) > 0 {
		agentOptions = append(agentOptions, agent.WithSSHPool(sshworker.NewPool(cfg.Worker.SSHHosts, cfg.Worker.MaxConcurrentAgentsPerHost)))
	}
	agentRunner := agent.New(def.PromptTemplate, cfg.Codex, codexClient, agentOptions...)
	workspaceManager := workspace.NewManager(cfg.Workspace, cfg.Hooks)
	orchOptions := []orchestrator.Option{}
	if cfg.Handoff.Mode == "github_pr" {
		orchOptions = append(orchOptions, orchestrator.WithHandoffPublisher(serviceHandoffPublisher{
			cfg:    cfg.Handoff,
			writer: writer,
			runner: handoff.ExecRunner{},
		}))
	}
	orchOptions = append(orchOptions, orchestrator.WithStateStore(orchestrator.NewFileStateStore(filepath.Join(logsRoot, "orchestrator-state.json"))))
	orch := orchestrator.New(cfg, trackerClient, workspaceManager, agentRunner, orchOptions...)
	return &App{workflowPath: opts.WorkflowPath, cfg: cfg, orchestrator: orch}, nil
}

func buildTracker(cfg config.ServiceConfig) (tracker.Client, codex.ToolHandler, tracker.Writer, error) {
	switch cfg.Tracker.Kind {
	case "linear":
		linearClient := linear.New(cfg.Tracker)
		return linearClient, linearToolHandler{client: linearClient}, linearClient, nil
	case "memory":
		return memory.New(cfg.Tracker.MemoryIssues), nil, nil, nil
	default:
		return nil, nil, nil, fmt.Errorf("unsupported_tracker_kind: %s", cfg.Tracker.Kind)
	}
}

func (a *App) Snapshot() orchestrator.Snapshot {
	return a.orchestrator.Snapshot()
}

func (a *App) Refresh() error {
	if err := a.ensureRecovered(context.Background()); err != nil {
		return err
	}
	return a.orchestrator.Tick(context.Background())
}

func (a *App) Run(ctx context.Context) error {
	if err := a.ensureRecovered(ctx); err != nil {
		return err
	}
	if a.cfg.Server.Port >= 0 {
		server := &http.Server{Addr: observability.ListenAddr(a.cfg.Server.Port), Handler: observability.NewHandler(a)}
		go func() {
			if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				fmt.Fprintf(os.Stderr, "symphony http failed: %v\n", err)
			}
		}()
		defer server.Shutdown(context.Background())
	}
	ticker := time.NewTicker(a.cfg.Polling.Interval)
	defer ticker.Stop()
	for {
		if err := a.Refresh(); err != nil {
			fmt.Fprintf(os.Stderr, "symphony refresh failed: %v\n", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

func (a *App) ensureRecovered(ctx context.Context) error {
	a.recoverMu.Lock()
	defer a.recoverMu.Unlock()
	if a.recovered {
		return nil
	}
	if err := a.orchestrator.Recover(ctx); err != nil {
		return err
	}
	a.recovered = true
	return nil
}

func RunMain(args []string) int {
	if len(args) > 0 && args[0] == "handoff" {
		return runHandoff(args[1:])
	}
	if len(args) > 0 && args[0] == "issue" {
		return runIssue(args[1:])
	}
	if len(args) > 0 && args[0] == "workflow" {
		return runWorkflow(args[1:])
	}
	if len(args) > 0 && args[0] == "mcp" {
		return runMCP(args[1:])
	}
	if len(args) > 0 && args[0] == "service" {
		return runService(args[1:])
	}
	opts, err := ParseArgs(args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	app, err := Build(opts)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if err := app.Run(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

func runWorkflow(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "expected workflow subcommand: init")
		return 2
	}
	switch args[0] {
	case "init":
		return runWorkflowInit(args[1:])
	default:
		fmt.Fprintf(os.Stderr, "unknown workflow subcommand: %s\n", args[0])
		return 2
	}
}

type workflowInitOptions struct {
	TargetRoot  string
	Output      string
	ProjectSlug string
	TeamKey     string
	Port        int
	Concurrency int
}

const defaultWorkflowConcurrency = 4

func runWorkflowInit(args []string) int {
	fs := flag.NewFlagSet("symphony workflow init", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	opts := workflowInitOptions{TeamKey: "ABC", Port: 4000, Concurrency: defaultWorkflowConcurrency}
	var dryRun bool
	fs.StringVar(&opts.TargetRoot, "target-root", "", "repository root copied into worker workspaces")
	fs.StringVar(&opts.Output, "output", "", "workflow file to write")
	fs.StringVar(&opts.ProjectSlug, "project-slug", "", "Linear project slug")
	fs.StringVar(&opts.TeamKey, "team-key", opts.TeamKey, "Linear team key")
	fs.IntVar(&opts.Port, "port", opts.Port, "loopback HTTP observability port")
	fs.IntVar(&opts.Concurrency, "concurrency", opts.Concurrency, "global and per-active-state worker concurrency")
	fs.BoolVar(&dryRun, "dry-run", false, "print workflow without writing")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	workflowText, err := renderWorkflowInit(opts)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	_, output, _, _, _, _, err := normalizeWorkflowInitOptions(opts)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	if dryRun {
		fmt.Print(workflowText)
		return 0
	}
	if err := writeWorkflowInit(output, workflowText); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Fprintf(os.Stderr, "wrote workflow: %s\n", output)
	return 0
}

func renderWorkflowInit(opts workflowInitOptions) (string, error) {
	targetRoot, _, projectSlug, teamKey, port, concurrency, err := normalizeWorkflowInitOptions(opts)
	if err != nil {
		return "", err
	}
	quotedTargetRoot := serviceShellQuote(targetRoot)
	return fmt.Sprintf(`---
tracker:
  kind: linear
  api_key: $LINEAR_API_KEY
  project_slug: %q
  team_key: %s
  required_labels:
    - codex-ready
    - symphony
  active_states:
    - Todo
    - In Progress
  terminal_states:
    - Done
    - Closed
    - Cancelled
    - Canceled
    - Duplicate
polling:
  interval_ms: 30000
workspace:
  root: ~/symphony-workspaces
hooks:
  timeout_ms: 60000
  after_create: |
    rsync -a \
      --exclude .git \
      --exclude node_modules \
      --exclude .next \
      --exclude dist \
      --exclude build \
      --exclude coverage \
      --exclude .env* \
      %s/ .
  before_run: |
    git status --short || true
agent:
  max_concurrent_agents: %d
  max_concurrent_agents_by_state:
    Todo: %d
    In Progress: %d
  max_turns: 1
  max_retry_backoff_ms: 300000
codex:
  command: codex app-server
  approval_policy: never
  thread_sandbox: workspace-write
  turn_sandbox_policy:
    type: workspaceWrite
    networkAccess: true
  turn_timeout_ms: 900000
  read_timeout_ms: 5000
handoff:
  mode: manual
  target_root: %q
server:
  port: %d
---
You are a Symphony worker running inside an isolated workspace for Linear issue {{ issue.identifier }}.

Title: {{ issue.title }}

Description:
{{ issue.description }}

Attempt: {{ attempt }}

Rules:
- Work only in the current issue workspace.
- Code changes are allowed when they are within the issue scope.
- Do not create or modify additional Linear objects.
- If requirements are ambiguous, credentials are missing, or Codex asks for approval/user input, stop and report the blocker.
- Before finishing, run the smallest relevant verification command and report the result.
`, projectSlug, teamKey, quotedTargetRoot, concurrency, concurrency, concurrency, targetRoot, port), nil
}

func normalizeWorkflowInitOptions(opts workflowInitOptions) (targetRoot, output, projectSlug, teamKey string, port, concurrency int, err error) {
	targetRoot = strings.TrimSpace(opts.TargetRoot)
	output = strings.TrimSpace(opts.Output)
	projectSlug = strings.TrimSpace(opts.ProjectSlug)
	teamKey = strings.TrimSpace(opts.TeamKey)
	port = opts.Port
	concurrency = opts.Concurrency
	if targetRoot == "" {
		return "", "", "", "", 0, 0, fmt.Errorf("missing --target-root")
	}
	absTargetRoot, err := filepath.Abs(targetRoot)
	if err != nil {
		return "", "", "", "", 0, 0, fmt.Errorf("invalid_target_root: %w", err)
	}
	info, err := os.Stat(absTargetRoot)
	if err != nil || !info.IsDir() {
		return "", "", "", "", 0, 0, fmt.Errorf("target_root_not_directory: %s", absTargetRoot)
	}
	if output == "" {
		return "", "", "", "", 0, 0, fmt.Errorf("missing --output")
	}
	absOutput, err := filepath.Abs(output)
	if err != nil {
		return "", "", "", "", 0, 0, fmt.Errorf("invalid_output: %w", err)
	}
	if projectSlug == "" {
		return "", "", "", "", 0, 0, fmt.Errorf("missing --project-slug")
	}
	if teamKey == "" {
		teamKey = "ABC"
	}
	if port <= 0 {
		return "", "", "", "", 0, 0, fmt.Errorf("invalid --port: %d", port)
	}
	if concurrency <= 0 {
		return "", "", "", "", 0, 0, fmt.Errorf("invalid --concurrency: %d", concurrency)
	}
	return absTargetRoot, absOutput, projectSlug, teamKey, port, concurrency, nil
}

func writeWorkflowInit(output, workflowText string) error {
	if strings.TrimSpace(output) == "" {
		return fmt.Errorf("missing --output")
	}
	if err := os.MkdirAll(filepath.Dir(output), 0o755); err != nil {
		return fmt.Errorf("create_output_parent: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(output), "."+filepath.Base(output)+".*.tmp")
	if err != nil {
		return fmt.Errorf("create_temp_workflow: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.WriteString(workflowText); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write_temp_workflow: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close_temp_workflow: %w", err)
	}
	if err := os.Rename(tmpName, output); err != nil {
		return fmt.Errorf("write_workflow: %w", err)
	}
	return nil
}

func runIssue(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "expected issue subcommand: create")
		return 2
	}
	switch args[0] {
	case "create":
		return runIssueCreate(args[1:])
	default:
		fmt.Fprintf(os.Stderr, "unknown issue subcommand: %s\n", args[0])
		return 2
	}
}

func runIssueCreate(args []string) int {
	fs := flag.NewFlagSet("symphony issue create", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	var labels repeatedString
	var acceptance repeatedString
	var workflowPath string
	var title string
	var description string
	var descriptionFile string
	var verify string
	var state string
	var teamKey string
	var dryRun bool
	fs.StringVar(&workflowPath, "workflow", "WORKFLOW.md", "workflow file with Linear tracker defaults")
	fs.StringVar(&title, "title", "", "Linear issue title")
	fs.StringVar(&description, "description", "", "Linear issue description")
	fs.StringVar(&descriptionFile, "description-file", "", "file containing the Linear issue description")
	fs.Var(&acceptance, "acceptance", "acceptance criterion; repeatable")
	fs.StringVar(&verify, "verify", "", "verification command for the issue")
	fs.StringVar(&state, "state", "", "initial Linear state; defaults to first tracker active state")
	fs.Var(&labels, "label", "extra Linear label; repeatable")
	fs.StringVar(&teamKey, "team-key", "", "Linear team key override")
	fs.BoolVar(&dryRun, "dry-run", false, "print the issue payload without creating it")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	cfg, err := loadConfig(workflowPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	input, err := buildIssueCreateInput(cfg, issueCreateFlags{
		Title:           title,
		Description:     description,
		DescriptionFile: descriptionFile,
		Acceptance:      acceptance,
		Verify:          verify,
		State:           state,
		Labels:          labels,
		TeamKey:         teamKey,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	if dryRun {
		_ = json.NewEncoder(os.Stdout).Encode(issueCreatePayload(cfg, input))
		return 0
	}
	issue, err := createIssue(context.Background(), cfg, input)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	_ = json.NewEncoder(os.Stdout).Encode(issue)
	return 0
}

type issueCreateFlags struct {
	Title           string
	Description     string
	DescriptionFile string
	Acceptance      []string
	Verify          string
	State           string
	Labels          []string
	TeamKey         string
}

func loadConfig(workflowPath string) (config.ServiceConfig, error) {
	def, err := workflow.Load(workflowPath)
	if err != nil {
		return config.ServiceConfig{}, err
	}
	return config.Resolve(def.Config, workflowPath)
}

func buildIssueCreateInput(cfg config.ServiceConfig, flags issueCreateFlags) (tracker.IssueCreateInput, error) {
	title := strings.TrimSpace(flags.Title)
	if title == "" {
		return tracker.IssueCreateInput{}, fmt.Errorf("missing --title")
	}
	description, err := issueDescription(flags)
	if err != nil {
		return tracker.IssueCreateInput{}, err
	}
	if strings.TrimSpace(description) == "" {
		return tracker.IssueCreateInput{}, fmt.Errorf("missing issue description: pass --description, --description-file, --acceptance, or --verify")
	}
	state := strings.TrimSpace(flags.State)
	if state == "" && len(cfg.Tracker.ActiveStates) > 0 {
		state = cfg.Tracker.ActiveStates[0]
	}
	if state == "" {
		state = "Todo"
	}
	return tracker.IssueCreateInput{
		Title:       title,
		Description: description,
		State:       state,
		Labels:      issueCreateLabels(cfg.Tracker.RequiredLabels, flags.Labels),
		TeamKey:     firstNonEmptyString(flags.TeamKey, cfg.Tracker.TeamKey),
	}, nil
}

func issueDescription(flags issueCreateFlags) (string, error) {
	parts := []string{}
	if strings.TrimSpace(flags.DescriptionFile) != "" {
		body, err := os.ReadFile(flags.DescriptionFile)
		if err != nil {
			return "", fmt.Errorf("read_description_file: %w", err)
		}
		parts = append(parts, strings.TrimSpace(string(body)))
	} else if strings.TrimSpace(flags.Description) != "" {
		parts = append(parts, strings.TrimSpace(flags.Description))
	}
	if len(flags.Acceptance) > 0 {
		lines := []string{"Acceptance criteria:"}
		for _, item := range flags.Acceptance {
			if trimmed := strings.TrimSpace(item); trimmed != "" {
				lines = append(lines, "- "+trimmed)
			}
		}
		if len(lines) > 1 {
			parts = append(parts, strings.Join(lines, "\n"))
		}
	}
	if strings.TrimSpace(flags.Verify) != "" {
		parts = append(parts, "Verification:\n- "+strings.TrimSpace(flags.Verify))
	}
	return strings.Join(parts, "\n\n"), nil
}

func issueCreateLabels(required, extra []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, label := range append(required, extra...) {
		trimmed := strings.TrimSpace(label)
		key := strings.ToLower(trimmed)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, trimmed)
	}
	return out
}

func firstNonEmptyString(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func runHandoff(args []string) int {
	fs := flag.NewFlagSet("symphony handoff", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	var includes repeatedString
	var workspaceRoot string
	var targetRoot string
	var patchPath string
	var apply bool
	var all bool
	var pr bool
	var issueKey string
	var issueTitle string
	var issueURL string
	var baseBranch string
	var branchPrefix string
	var draft bool
	fs.StringVar(&workspaceRoot, "workspace", "", "worker workspace to hand off from")
	fs.StringVar(&targetRoot, "target", ".", "target repository to hand off into")
	fs.Var(&includes, "include", "relative file or glob to hand off; repeatable")
	fs.BoolVar(&all, "all", false, "include all changed or added workspace files")
	fs.BoolVar(&apply, "apply", false, "copy selected workspace files into the target")
	fs.StringVar(&patchPath, "patch", "", "write review patch to this file")
	fs.BoolVar(&pr, "pr", false, "publish selected workspace files as a draft GitHub PR")
	fs.StringVar(&issueKey, "issue-key", "", "issue key for PR branch and title")
	fs.StringVar(&issueTitle, "issue-title", "", "issue title for PR title")
	fs.StringVar(&issueURL, "issue-url", "", "issue URL for PR body")
	fs.StringVar(&baseBranch, "base", "main", "base branch for PR handoff")
	fs.StringVar(&branchPrefix, "branch-prefix", "symphony", "branch prefix for PR handoff")
	fs.BoolVar(&draft, "draft", true, "create a draft PR")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if workspaceRoot == "" {
		fmt.Fprintln(os.Stderr, "missing --workspace")
		return 2
	}
	if pr {
		result, err := handoff.PublishGitHubPR(context.Background(), handoff.GitHubPROptions{
			TargetRoot:    targetRoot,
			WorkspaceRoot: workspaceRoot,
			Include:       includes,
			All:           all,
			Issue: domain.Issue{
				Identifier: issueKey,
				Title:      issueTitle,
				URL:        issueURL,
			},
			BaseBranch:   baseBranch,
			BranchPrefix: branchPrefix,
			Draft:        draft,
		})
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		if result.Noop {
			fmt.Fprintln(os.Stderr, "handoff pr: no selected changes")
			return 0
		}
		fmt.Fprintln(os.Stdout, result.PRURL)
		fmt.Fprintf(os.Stderr, "handoff pr: %s (%d change(s))\n", result.Branch, len(result.ChangedFiles))
		return 0
	}
	plan, err := handoff.BuildPlan(handoff.Options{
		TargetRoot:    targetRoot,
		WorkspaceRoot: workspaceRoot,
		Include:       includes,
		All:           all,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	patch := plan.Patch()
	if patchPath != "" {
		if err := os.WriteFile(patchPath, []byte(patch), 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	} else if !apply {
		fmt.Print(patch)
	}
	if apply {
		if err := handoff.Apply(plan); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	fmt.Fprintf(os.Stderr, "handoff: %d change(s)\n", len(plan.Changes))
	return 0
}

type repeatedString []string

func (r *repeatedString) String() string {
	return strings.Join(*r, ",")
}

func (r *repeatedString) Set(value string) error {
	*r = append(*r, value)
	return nil
}

type linearToolHandler struct {
	client *linear.Client
}

func (h linearToolHandler) ExecuteGraphQL(ctx context.Context, query string, variables map[string]any) (codex.ToolResult, error) {
	result, err := h.client.ExecuteGraphQL(ctx, query, variables)
	if err != nil {
		return codex.ToolResult{}, err
	}
	body := result.Body
	if body == nil {
		body = map[string]any{}
	}
	if _, err := json.Marshal(body); err != nil {
		return codex.ToolResult{}, err
	}
	return codex.ToolResult{Success: result.Success, Body: body}, nil
}

type serviceHandoffPublisher struct {
	cfg    config.HandoffConfig
	writer tracker.Writer
	runner handoff.CommandRunner
}

func (p serviceHandoffPublisher) Publish(ctx context.Context, issue domain.Issue, ws workspace.Workspace, result orchestrator.RunResult) error {
	pr, err := handoff.PublishGitHubPR(ctx, handoff.GitHubPROptions{
		TargetRoot:    p.cfg.TargetRoot,
		WorkspaceRoot: ws.Path,
		Include:       p.cfg.Include,
		All:           p.cfg.All,
		Issue:         issue,
		BaseBranch:    p.cfg.GitHub.BaseBranch,
		BranchPrefix:  p.cfg.GitHub.BranchPrefix,
		Draft:         p.cfg.GitHub.Draft,
		Runner:        p.runner,
		Evidence:      codexEvidence(result),
	})
	if err != nil {
		return err
	}
	if p.writer == nil {
		return nil
	}
	if !pr.Noop && p.cfg.Linear.ReviewState != "" {
		if err := p.writer.MoveIssueToState(ctx, issue.ID, p.cfg.Linear.ReviewState); err != nil {
			return err
		}
	}
	if err := p.writer.AddComment(ctx, issue.ID, linearHandoffComment(pr, result)); err != nil {
		return err
	}
	return nil
}

func linearHandoffComment(pr handoff.GitHubPRResult, result orchestrator.RunResult) string {
	var b strings.Builder
	if pr.Noop {
		b.WriteString("Symphony handoff found no selected changes to publish.\n")
	} else {
		b.WriteString("Symphony created a draft PR: " + pr.PRURL + "\n")
		b.WriteString("Branch: `" + pr.Branch + "`\n")
	}
	if len(pr.ChangedFiles) > 0 {
		b.WriteString("\nChanged files:\n")
		for _, file := range pr.ChangedFiles {
			b.WriteString("- `" + file + "`\n")
		}
	}
	b.WriteString("\nTest evidence:\n")
	b.WriteString(codexEvidence(result) + "\n")
	return b.String()
}

func codexEvidence(result orchestrator.RunResult) string {
	return fmt.Sprintf("Codex turn completed: session=%s thread=%s turn=%s turns=%d", result.SessionID, result.ThreadID, result.TurnID, result.TurnCount)
}
