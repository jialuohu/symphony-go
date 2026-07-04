package service

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseArgsUsesDefaultWorkflow(t *testing.T) {
	opts, err := ParseArgs(nil)
	if err != nil {
		t.Fatalf("ParseArgs returned error: %v", err)
	}
	if opts.WorkflowPath != "WORKFLOW.md" {
		t.Fatalf("bad workflow path: %q", opts.WorkflowPath)
	}
}

func TestParseArgsAcceptsFlagsAndWorkflowPath(t *testing.T) {
	opts, err := ParseArgs([]string{"--logs-root", "/tmp/logs", "--port", "4500", "/tmp/WORKFLOW.md"})
	if err != nil {
		t.Fatalf("ParseArgs returned error: %v", err)
	}
	if opts.LogsRoot != "/tmp/logs" || opts.Port != 4500 || opts.WorkflowPath != "/tmp/WORKFLOW.md" {
		t.Fatalf("bad opts: %#v", opts)
	}
}

func TestParseArgsRejectsMultipleWorkflowPaths(t *testing.T) {
	_, err := ParseArgs([]string{"one.md", "two.md"})
	if err == nil {
		t.Fatal("expected multiple workflow paths to fail")
	}
}

func TestRunMainHandoffAppliesSelectedFile(t *testing.T) {
	target := t.TempDir()
	workspace := t.TempDir()
	writeServiceFile(t, target, "docs/operations.md", "old operations\n")
	writeServiceFile(t, target, "internal/codex/appserver.go", "new protocol fix\n")
	writeServiceFile(t, workspace, "docs/operations.md", "new operations\n")
	writeServiceFile(t, workspace, "internal/codex/appserver.go", "stale protocol code\n")

	code := RunMain([]string{
		"handoff",
		"--workspace", workspace,
		"--target", target,
		"--include", "docs/operations.md",
		"--apply",
	})
	if code != 0 {
		t.Fatalf("RunMain returned %d", code)
	}
	if got := readServiceFile(t, target, "docs/operations.md"); got != "new operations\n" {
		t.Fatalf("selected file was not copied, got %q", got)
	}
	if got := readServiceFile(t, target, "internal/codex/appserver.go"); got != "new protocol fix\n" {
		t.Fatalf("unselected stale file was copied, got %q", got)
	}
}

func TestRefreshSmokeWithMemoryTrackerAndFakeAppServer(t *testing.T) {
	dir := t.TempDir()
	workspaceRoot := filepath.Join(dir, "workspaces")
	fake := writeServiceFakeAppServer(t)
	workflowPath := filepath.Join(dir, "WORKFLOW.md")
	body := fmt.Sprintf(`---
tracker:
  kind: memory
  required_labels:
    - codex-ready
    - symphony
  active_states:
    - Ready
  terminal_states:
    - Done
  issues:
    - id: issue-1
      identifier: MEM-1
      title: Smoke issue
      description: Exercise fake app-server.
      state: Ready
      labels:
        - codex-ready
        - symphony
workspace:
  root: %q
agent:
  max_concurrent_agents: 1
codex:
  command: %q
  read_timeout_ms: 5000
  turn_timeout_ms: 5000
---
Work on {{ issue.identifier }} attempt {{ attempt }}.
`, workspaceRoot, "python3 "+shellQuote(fake))
	if err := os.WriteFile(workflowPath, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	app, err := Build(Options{WorkflowPath: workflowPath, LogsRoot: filepath.Join(dir, "logs"), Port: -1})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	if err := app.Refresh(); err != nil {
		t.Fatalf("Refresh returned error: %v", err)
	}

	smokeFile := filepath.Join(workspaceRoot, "MEM-1", "symphony-smoke.txt")
	eventually(t, 2*time.Second, func() bool {
		snapshot := app.Snapshot()
		return len(snapshot.Retrying) == 1 && snapshot.Retrying[0].Identifier == "MEM-1"
	})
	bodyBytes, err := os.ReadFile(smokeFile)
	if err != nil {
		t.Fatalf("expected smoke side effect: %v", err)
	}
	if !strings.Contains(string(bodyBytes), "MEM-1") {
		t.Fatalf("prompt was not passed through fake app-server: %q", string(bodyBytes))
	}
}

func eventually(t *testing.T, timeout time.Duration, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if check() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition was not met before timeout")
}

func writeServiceFakeAppServer(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fake_appserver.py")
	source := `#!/usr/bin/env python3
import json
import os
import sys

for line in sys.stdin:
    msg = json.loads(line)
    method = msg.get("method")
    if method == "initialize":
        print(json.dumps({"id": msg["id"], "result": {"serverInfo": "fake"}}), flush=True)
    elif method == "initialized":
        pass
    elif method == "thread/start":
        print(json.dumps({"id": msg["id"], "result": {"thread": {"id": "thr_smoke"}, "cwd": os.getcwd(), "sandbox": {}}}), flush=True)
    elif method == "turn/start":
        prompt = msg["params"]["input"][0]["text"]
        with open("symphony-smoke.txt", "w", encoding="utf-8") as handle:
            handle.write(prompt)
        print(json.dumps({"id": msg["id"], "result": {"turn": {"id": "turn_smoke"}}}), flush=True)
        print(json.dumps({"method": "turn/completed", "params": {"turn": {"id": "turn_smoke"}, "status": "completed"}}), flush=True)
`
	if err := os.WriteFile(path, []byte(source), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

func writeServiceFile(t *testing.T, root, rel, body string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readServiceFile(t *testing.T, root, rel string) string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}
