package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestResolveDefaultsAndEnvIndirection(t *testing.T) {
	t.Setenv("LINEAR_API_KEY", "lin_test")
	t.Setenv("SYMPHONY_WORKSPACE_ROOT", "~/sym-workspaces")

	got, err := Resolve(map[string]any{
		"tracker": map[string]any{
			"kind":         "linear",
			"project_slug": "project-123",
			"api_key":      "$LINEAR_API_KEY",
		},
		"workspace": map[string]any{"root": "$SYMPHONY_WORKSPACE_ROOT"},
	}, "/tmp/repo/WORKFLOW.md")
	if err != nil {
		t.Fatalf("Resolve returned error: %v", err)
	}
	if got.Tracker.APIKey != "lin_test" {
		t.Fatalf("api key not resolved: %q", got.Tracker.APIKey)
	}
	if got.Polling.Interval != 30*time.Second {
		t.Fatalf("bad default poll interval: %s", got.Polling.Interval)
	}
	if got.Agent.MaxConcurrentAgents != 10 || got.Agent.MaxTurns != 20 {
		t.Fatalf("bad agent defaults: %#v", got.Agent)
	}
	if !filepath.IsAbs(got.Workspace.Root) {
		t.Fatalf("workspace root not absolute: %q", got.Workspace.Root)
	}
}

func TestResolveRelativeWorkspaceAgainstWorkflowDirectory(t *testing.T) {
	got, err := Resolve(map[string]any{
		"tracker":   map[string]any{"kind": "linear", "project_slug": "project-123"},
		"workspace": map[string]any{"root": "workspaces"},
	}, "/tmp/repo/WORKFLOW.md")
	if err != nil {
		t.Fatalf("Resolve returned error: %v", err)
	}
	if got.Workspace.Root != "/tmp/repo/workspaces" {
		t.Fatalf("bad workspace root: %q", got.Workspace.Root)
	}
}

func TestResolveRejectsUnsupportedTracker(t *testing.T) {
	_, err := Resolve(map[string]any{"tracker": map[string]any{"kind": "jira"}}, "/tmp/repo/WORKFLOW.md")
	if err == nil {
		t.Fatal("expected unsupported tracker to fail")
	}
}

func TestResolveMemoryTrackerIssues(t *testing.T) {
	got, err := Resolve(map[string]any{
		"tracker": map[string]any{
			"kind": "memory",
			"issues": []any{
				map[string]any{
					"id":          "issue-1",
					"identifier":  "MEM-1",
					"title":       "Smoke",
					"description": "Run fake app-server",
					"state":       "Ready",
					"labels":      []any{"codex-ready", "Symphony"},
					"priority":    2,
					"created_at":  "2026-07-04T12:00:00Z",
					"blocked_by": []any{
						map[string]any{"id": "issue-0", "identifier": "MEM-0", "state": "Done"},
					},
				},
			},
		},
	}, "/tmp/repo/WORKFLOW.md")
	if err != nil {
		t.Fatalf("Resolve returned error: %v", err)
	}
	if got.Tracker.Kind != "memory" || len(got.Tracker.MemoryIssues) != 1 {
		t.Fatalf("bad memory config: %#v", got.Tracker)
	}
	issue := got.Tracker.MemoryIssues[0]
	if issue.Identifier != "MEM-1" || issue.Priority == nil || *issue.Priority != 2 {
		t.Fatalf("bad issue: %#v", issue)
	}
	if len(issue.Labels) != 2 || issue.Labels[1] != "symphony" {
		t.Fatalf("labels not normalized: %#v", issue.Labels)
	}
	if issue.CreatedAt == nil || len(issue.BlockedBy) != 1 {
		t.Fatalf("issue metadata not parsed: %#v", issue)
	}
}

func TestResolveUsesDefaultLinearAPIKeyEnvWhenUnset(t *testing.T) {
	t.Setenv("LINEAR_API_KEY", "lin_default")
	got, err := Resolve(map[string]any{"tracker": map[string]any{"kind": "linear", "project_slug": "project-123"}}, "/tmp/repo/WORKFLOW.md")
	if err != nil {
		t.Fatalf("Resolve returned error: %v", err)
	}
	if got.Tracker.APIKey != "lin_default" {
		t.Fatalf("expected LINEAR_API_KEY fallback, got %q", got.Tracker.APIKey)
	}
}

func TestResolveParsesMaxConcurrentAgentsByState(t *testing.T) {
	got, err := Resolve(map[string]any{
		"agent": map[string]any{
			"max_concurrent_agents_by_state": map[string]any{
				" Todo ":      1,
				"In Progress": "2",
				"Done":        0,
			},
		},
	}, "/tmp/repo/WORKFLOW.md")
	if err != nil {
		t.Fatalf("Resolve returned error: %v", err)
	}
	want := map[string]int{"todo": 1, "in progress": 2}
	if len(got.Agent.MaxConcurrentAgentsByState) != len(want) {
		t.Fatalf("bad by-state caps: %#v", got.Agent.MaxConcurrentAgentsByState)
	}
	for state, cap := range want {
		if got.Agent.MaxConcurrentAgentsByState[state] != cap {
			t.Fatalf("cap for %q = %d, want %d", state, got.Agent.MaxConcurrentAgentsByState[state], cap)
		}
	}
	if _, ok := got.Agent.MaxConcurrentAgentsByState["done"]; ok {
		t.Fatalf("non-positive cap should be ignored: %#v", got.Agent.MaxConcurrentAgentsByState)
	}
}

func TestResolveEmptyEnvBecomesMissing(t *testing.T) {
	os.Unsetenv("EMPTY_LINEAR")
	got, err := Resolve(map[string]any{
		"tracker": map[string]any{"kind": "linear", "project_slug": "project-123", "api_key": "$EMPTY_LINEAR"},
	}, "/tmp/repo/WORKFLOW.md")
	if err != nil {
		t.Fatalf("Resolve returned error: %v", err)
	}
	if got.Tracker.APIKey != "" {
		t.Fatalf("expected empty api key, got %q", got.Tracker.APIKey)
	}
}
