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
