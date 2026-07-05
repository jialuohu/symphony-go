package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jialuohu/symphony-go/internal/codex"
	"github.com/jialuohu/symphony-go/internal/config"
	"github.com/jialuohu/symphony-go/internal/domain"
	"github.com/jialuohu/symphony-go/internal/sshworker"
	"github.com/jialuohu/symphony-go/internal/workspace"
)

func TestRunnerRendersPromptAndInvokesCodex(t *testing.T) {
	client := &fakeCodex{}
	runner := New("Issue {{ issue.identifier }} attempt {{ attempt }}", config.CodexConfig{}, client)
	result, err := runner.Run(context.Background(), domain.Issue{Identifier: "ABC-1", Title: "Title"}, workspace.Workspace{Path: t.TempDir()}, 3)
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if client.prompt != "Issue ABC-1 attempt 3" {
		t.Fatalf("bad prompt: %q", client.prompt)
	}
	if result.SessionID != "s" {
		t.Fatalf("bad result: %#v", result)
	}
}

func TestRunnerForwardsActivityCallbackToCodex(t *testing.T) {
	client := &fakeCodex{}
	runner := New("Issue {{ issue.identifier }} attempt {{ attempt }}", config.CodexConfig{}, client)
	var gotLabel string
	result, err := runner.RunWithActivity(context.Background(), domain.Issue{Identifier: "ABC-1", Title: "Title"}, workspace.Workspace{Path: t.TempDir()}, 3, func(label string) {
		gotLabel = label
	})
	if err != nil {
		t.Fatalf("RunWithActivity returned error: %v", err)
	}
	if client.prompt != "Issue ABC-1 attempt 3" {
		t.Fatalf("bad prompt: %q", client.prompt)
	}
	if result.SessionID != "s" {
		t.Fatalf("bad result: %#v", result)
	}
	if client.onActivityLabel == nil {
		t.Fatal("activity callback was not forwarded to Codex")
	}
	client.onActivityLabel("item/completed")
	if gotLabel != "item/completed" {
		t.Fatalf("activity callback label = %q, want item/completed", gotLabel)
	}
}

func TestRunnerUsesSSHHostWhenPoolConfigured(t *testing.T) {
	client := &fakeCodex{}
	cfg := config.CodexConfig{Command: "codex app-server"}
	runner := New("Issue {{ issue.identifier }}", cfg, client, WithSSHPool(sshworker.NewPool([]string{"root@127.0.0.1:2200"}, 1)))
	_, err := runner.Run(context.Background(), domain.Issue{Identifier: "ABC-1"}, workspace.Workspace{Path: "/tmp/ABC-1"}, 1)
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if !strings.Contains(client.command, "ssh") || !strings.Contains(client.command, "root@127.0.0.1") {
		t.Fatalf("expected remote command, got %q", client.command)
	}
}

func TestRunnerPreservesPreferredSSHHostForIssue(t *testing.T) {
	client := &fakeCodex{}
	cfg := config.CodexConfig{Command: "codex app-server"}
	pool := sshworker.NewPool([]string{"h1", "h2"}, 1)
	runner := New("Issue {{ issue.identifier }}", cfg, client, WithSSHPool(pool))
	issue := domain.Issue{ID: "issue-1", Identifier: "ABC-1"}
	if _, err := runner.Run(context.Background(), issue, workspace.Workspace{Path: "/tmp/ABC-1"}, 1); err != nil {
		t.Fatalf("initial Run returned error: %v", err)
	}
	if !strings.Contains(client.command, "h1") {
		t.Fatalf("expected first assignment to h1, got %q", client.command)
	}
	h1, ok := pool.Acquire("h1")
	if !ok {
		t.Fatal("expected to occupy h1")
	}
	defer pool.Release(h1)
	if _, err := runner.Run(context.Background(), issue, workspace.Workspace{Path: "/tmp/ABC-1"}, 2); !errors.Is(err, errSSHCapacity) {
		t.Fatalf("expected preferred-host capacity error, got %v", err)
	}
}

type fakeCodex struct {
	prompt          string
	command         string
	onActivityLabel func(string)
}

func (f *fakeCodex) Run(ctx context.Context, req codex.RunRequest) (codex.RunResult, error) {
	f.prompt = req.Prompt
	f.command = req.Codex.Command
	f.onActivityLabel = req.OnActivityLabel
	return codex.RunResult{SessionID: "s", ThreadID: "t", TurnID: "u", TurnCount: 1}, nil
}
