package agent

import (
	"context"
	"errors"
	"sync"

	"github.com/jialuohu/symphony-go/internal/codex"
	"github.com/jialuohu/symphony-go/internal/config"
	"github.com/jialuohu/symphony-go/internal/domain"
	"github.com/jialuohu/symphony-go/internal/orchestrator"
	"github.com/jialuohu/symphony-go/internal/sshworker"
	"github.com/jialuohu/symphony-go/internal/workflow"
	"github.com/jialuohu/symphony-go/internal/workspace"
)

var errSSHCapacity = errors.New("ssh_worker_capacity_exhausted")

type CodexClient interface {
	Run(context.Context, codex.RunRequest) (codex.RunResult, error)
}

type Runner struct {
	template string
	cfg      config.CodexConfig
	client   CodexClient
	pool     *sshworker.Pool
	hostMu   sync.Mutex
	hosts    map[string]string
}

type Option func(*Runner)

func WithSSHPool(pool *sshworker.Pool) Option {
	return func(r *Runner) { r.pool = pool }
}

func New(template string, cfg config.CodexConfig, client CodexClient, opts ...Option) *Runner {
	runner := &Runner{template: template, cfg: cfg, client: client, hosts: map[string]string{}}
	for _, opt := range opts {
		opt(runner)
	}
	return runner
}

func (r *Runner) Run(ctx context.Context, issue domain.Issue, ws workspace.Workspace, attempt int) (orchestrator.RunResult, error) {
	return r.RunWithActivity(ctx, issue, ws, attempt, nil)
}

func (r *Runner) RunWithActivity(ctx context.Context, issue domain.Issue, ws workspace.Workspace, attempt int, onActivity func(string)) (orchestrator.RunResult, error) {
	promptTemplate := r.template
	if promptTemplate == "" {
		promptTemplate = "You are working on Linear issue {{ issue.identifier }}.\n\nTitle: {{ issue.title }}\n\n{{ issue.description }}"
	}
	prompt, err := workflow.Render(promptTemplate, workflow.IssueToView(issue), attempt)
	if err != nil {
		return orchestrator.RunResult{}, err
	}
	codexCfg := r.cfg
	if r.pool != nil {
		host, ok := r.pool.Acquire(r.preferredHost(issue))
		if !ok {
			return orchestrator.RunResult{}, errSSHCapacity
		}
		defer r.pool.Release(host)
		if host != "" {
			r.rememberHost(issue, host)
			codexCfg.Command = sshworker.RemoteCodexCommand(host, ws.Path, codexCfg.Command, "")
		}
	}
	result, err := r.client.Run(ctx, codex.RunRequest{Workspace: ws.Path, Prompt: prompt, Codex: codexCfg, OnActivityLabel: onActivity})
	if err != nil {
		return orchestrator.RunResult{}, err
	}
	return orchestrator.RunResult{
		SessionID: result.SessionID,
		ThreadID:  result.ThreadID,
		TurnID:    result.TurnID,
		TurnCount: result.TurnCount,
	}, nil
}

func (r *Runner) preferredHost(issue domain.Issue) string {
	key := issueHostKey(issue)
	if key == "" {
		return ""
	}
	r.hostMu.Lock()
	defer r.hostMu.Unlock()
	return r.hosts[key]
}

func (r *Runner) rememberHost(issue domain.Issue, host string) {
	key := issueHostKey(issue)
	if key == "" || host == "" {
		return
	}
	r.hostMu.Lock()
	defer r.hostMu.Unlock()
	r.hosts[key] = host
}

func issueHostKey(issue domain.Issue) string {
	if issue.ID != "" {
		return issue.ID
	}
	return issue.Identifier
}
