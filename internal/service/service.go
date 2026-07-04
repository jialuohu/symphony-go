package service

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/jialuohu/symphony-go/internal/agent"
	"github.com/jialuohu/symphony-go/internal/codex"
	"github.com/jialuohu/symphony-go/internal/config"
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
	trackerClient, tool, err := buildTracker(cfg)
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
	orch := orchestrator.New(cfg, trackerClient, workspaceManager, agentRunner)
	return &App{workflowPath: opts.WorkflowPath, cfg: cfg, orchestrator: orch}, nil
}

func buildTracker(cfg config.ServiceConfig) (tracker.Client, codex.ToolHandler, error) {
	switch cfg.Tracker.Kind {
	case "linear":
		linearClient := linear.New(cfg.Tracker)
		return linearClient, linearToolHandler{client: linearClient}, nil
	case "memory":
		return memory.New(cfg.Tracker.MemoryIssues), nil, nil
	default:
		return nil, nil, fmt.Errorf("unsupported_tracker_kind: %s", cfg.Tracker.Kind)
	}
}

func (a *App) Snapshot() orchestrator.Snapshot {
	return a.orchestrator.Snapshot()
}

func (a *App) Refresh() error {
	return a.orchestrator.Tick(context.Background())
}

func (a *App) Run(ctx context.Context) error {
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

func RunMain(args []string) int {
	if len(args) > 0 && args[0] == "handoff" {
		return runHandoff(args[1:])
	}
	opts, err := ParseArgs(args)
	if err != nil {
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
	fs.StringVar(&workspaceRoot, "workspace", "", "worker workspace to hand off from")
	fs.StringVar(&targetRoot, "target", ".", "target repository to hand off into")
	fs.Var(&includes, "include", "relative file or glob to hand off; repeatable")
	fs.BoolVar(&all, "all", false, "include all changed or added workspace files")
	fs.BoolVar(&apply, "apply", false, "copy selected workspace files into the target")
	fs.StringVar(&patchPath, "patch", "", "write review patch to this file")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if workspaceRoot == "" {
		fmt.Fprintln(os.Stderr, "missing --workspace")
		return 2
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
