package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jialuohu/symphony-go/internal/config"
	"github.com/jialuohu/symphony-go/internal/domain"
	"github.com/jialuohu/symphony-go/internal/orchestrator"
	"github.com/jialuohu/symphony-go/internal/workspace"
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

func TestRunMainHelpExitsZero(t *testing.T) {
	if code := RunMain([]string{"--help"}); code != 0 {
		t.Fatalf("RunMain --help returned %d", code)
	}
}

func TestRunMainHandoffHelpExitsZero(t *testing.T) {
	if code := RunMain([]string{"handoff", "--help"}); code != 0 {
		t.Fatalf("RunMain handoff --help returned %d", code)
	}
}

func TestRunMainIssueCreateHelpExitsZero(t *testing.T) {
	if code := RunMain([]string{"issue", "create", "--help"}); code != 0 {
		t.Fatalf("RunMain issue create --help returned %d", code)
	}
}

func TestRunMainWorkflowInitHelpExitsZero(t *testing.T) {
	if code := RunMain([]string{"workflow", "init", "--help"}); code != 0 {
		t.Fatalf("RunMain workflow init --help returned %d", code)
	}
}

func TestWorkflowInitDryRunRendersProjectWorkflow(t *testing.T) {
	targetRoot := t.TempDir()
	workflowText, err := renderWorkflowInit(workflowInitOptions{
		TargetRoot:  targetRoot,
		Output:      filepath.Join(t.TempDir(), "WORKFLOW.md"),
		ProjectSlug: "project-slug",
		TeamKey:     "ABC",
		Port:        4010,
		Concurrency: 3,
	})
	if err != nil {
		t.Fatalf("renderWorkflowInit returned error: %v", err)
	}
	for _, expected := range []string{
		`project_slug: "project-slug"`,
		"team_key: ABC",
		"- codex-ready",
		"- symphony",
		"max_concurrent_agents: 3",
		"Todo: 3",
		"In Progress: 3",
		"port: 4010",
		"handoff:",
		"mode: manual",
		"Code changes are allowed when they are within the issue scope.",
		serviceShellQuote(targetRoot) + "/ .",
	} {
		if !strings.Contains(workflowText, expected) {
			t.Fatalf("workflow missing %q:\n%s", expected, workflowText)
		}
	}
	if strings.Contains(workflowText, "documentation-only") {
		t.Fatalf("project workflow should not inherit docs-only rule:\n%s", workflowText)
	}
}

func TestRunMainWorkflowInitWritesOutputFile(t *testing.T) {
	targetRoot := t.TempDir()
	output := filepath.Join(t.TempDir(), "WORKFLOW.md")

	code := RunMain([]string{
		"workflow", "init",
		"--target-root", targetRoot,
		"--output", output,
		"--project-slug", "pilot-slug",
		"--team-key", "ABC",
		"--port", "4011",
		"--concurrency", "2",
	})
	if code != 0 {
		t.Fatalf("RunMain returned %d", code)
	}
	got, err := os.ReadFile(output)
	if err != nil {
		t.Fatalf("read output workflow: %v", err)
	}
	if !strings.Contains(string(got), `project_slug: "pilot-slug"`) || !strings.Contains(string(got), "port: 4011") {
		t.Fatalf("bad workflow output:\n%s", got)
	}
}

func TestRunMainWorkflowInitDefaultsToProductionConcurrency(t *testing.T) {
	targetRoot := t.TempDir()
	output := filepath.Join(t.TempDir(), "WORKFLOW.md")

	code := RunMain([]string{
		"workflow", "init",
		"--target-root", targetRoot,
		"--output", output,
		"--project-slug", "pilot-slug",
		"--team-key", "ABC",
		"--port", "4014",
	})
	if code != 0 {
		t.Fatalf("RunMain returned %d", code)
	}
	got, err := os.ReadFile(output)
	if err != nil {
		t.Fatalf("read output workflow: %v", err)
	}
	for _, expected := range []string{
		"max_concurrent_agents: 4",
		"Todo: 4",
		"In Progress: 4",
	} {
		if !strings.Contains(string(got), expected) {
			t.Fatalf("workflow missing default production concurrency %q:\n%s", expected, got)
		}
	}
}

func TestRunMainWorkflowInitRejectsMissingTargetRoot(t *testing.T) {
	output := filepath.Join(t.TempDir(), "WORKFLOW.md")
	code := RunMain([]string{
		"workflow", "init",
		"--target-root", filepath.Join(t.TempDir(), "missing"),
		"--output", output,
		"--project-slug", "pilot-slug",
	})
	if code == 0 {
		t.Fatal("expected missing target root to fail")
	}
	if _, err := os.Stat(output); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("output file should not be written, stat err=%v", err)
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

func TestServiceHandoffPublisherCreatesPRCommentAndMovesToReview(t *testing.T) {
	target := t.TempDir()
	worker := t.TempDir()
	writeServiceFile(t, target, "docs/operations.md", "old\n")
	writeServiceFile(t, worker, "docs/operations.md", "new\n")
	runner := &serviceFakeCommandRunner{t: t, remote: "https://github.com/jialuohu/symphony-go.git", prURL: "https://github.com/jialuohu/symphony-go/pull/22"}
	writer := &fakeTrackerWriter{}
	publisher := serviceHandoffPublisher{
		cfg: config.HandoffConfig{
			Mode:       "github_pr",
			TargetRoot: target,
			Include:    []string{"docs/operations.md"},
			GitHub: config.GitHubHandoffConfig{
				BaseBranch:   "main",
				BranchPrefix: "symphony",
				Draft:        true,
			},
			Linear: config.LinearHandoffConfig{ReviewState: "In Review"},
		},
		writer: writer,
		runner: runner,
	}

	err := publisher.Publish(context.Background(),
		domain.Issue{ID: "issue-22", Identifier: "ABC-22", Title: "Document PR handoff", URL: "https://linear.app/issue/ABC-22"},
		workspace.Workspace{Path: worker},
		orchestrator.RunResult{SessionID: "sess", ThreadID: "thr", TurnID: "turn", TurnCount: 1},
	)
	if err != nil {
		t.Fatalf("Publish returned error: %v", err)
	}
	if writer.commentIssueID != "issue-22" || !strings.Contains(writer.commentBody, "https://github.com/jialuohu/symphony-go/pull/22") || !strings.Contains(writer.commentBody, "docs/operations.md") || !strings.Contains(writer.commentBody, "session=sess") {
		t.Fatalf("bad Linear comment: issue=%q body=%q", writer.commentIssueID, writer.commentBody)
	}
	if writer.moveIssueID != "issue-22" || writer.moveState != "In Review" {
		t.Fatalf("bad Linear state move: issue=%q state=%q", writer.moveIssueID, writer.moveState)
	}
}

func TestServiceHandoffPublisherDoesNotCommentWhenStateMoveFails(t *testing.T) {
	target := t.TempDir()
	worker := t.TempDir()
	writeServiceFile(t, target, "docs/operations.md", "old\n")
	writeServiceFile(t, worker, "docs/operations.md", "new\n")
	runner := &serviceFakeCommandRunner{t: t, remote: "https://github.com/jialuohu/symphony-go.git", prURL: "https://github.com/jialuohu/symphony-go/pull/24"}
	writer := &fakeTrackerWriter{moveErr: errors.New("state unavailable")}
	publisher := serviceHandoffPublisher{
		cfg: config.HandoffConfig{
			Mode:       "github_pr",
			TargetRoot: target,
			Include:    []string{"docs/operations.md"},
			GitHub:     config.GitHubHandoffConfig{BaseBranch: "main", BranchPrefix: "symphony", Draft: true},
			Linear:     config.LinearHandoffConfig{ReviewState: "In Review"},
		},
		writer: writer,
		runner: runner,
	}

	err := publisher.Publish(context.Background(),
		domain.Issue{ID: "issue-24", Identifier: "ABC-24", Title: "State failure"},
		workspace.Workspace{Path: worker},
		orchestrator.RunResult{SessionID: "sess", ThreadID: "thr", TurnID: "turn", TurnCount: 1},
	)
	if err == nil {
		t.Fatal("expected state move error")
	}
	if writer.commentIssueID != "" || writer.commentBody != "" {
		t.Fatalf("comment should not be written after state failure: %#v", writer)
	}
}

func TestRunMainHandoffPRCreatesReviewPR(t *testing.T) {
	target := t.TempDir()
	worker := t.TempDir()
	writeServiceFile(t, target, "docs/operations.md", "old\n")
	writeServiceFile(t, worker, "docs/operations.md", "new\n")
	bin := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "commands.log")
	writeFakeGitHubCommands(t, bin, logPath)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	code := RunMain([]string{
		"handoff",
		"--workspace", worker,
		"--target", target,
		"--include", "docs/operations.md",
		"--pr",
		"--issue-key", "ABC-23",
		"--issue-title", "Document CLI PR handoff",
	})
	if code != 0 {
		t.Fatalf("RunMain returned %d", code)
	}
	log := readServiceFile(t, filepath.Dir(logPath), filepath.Base(logPath))
	if !strings.Contains(log, "gh pr create") || !strings.Contains(log, "--draft") || !strings.Contains(log, "symphony/abc-23-document-cli-pr-handoff") {
		t.Fatalf("fake gh/git log missing PR creation evidence:\n%s", log)
	}
}

func TestRunMainIssueCreateUsesWorkflowLinearDefaults(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		query := body["query"].(string)
		vars := body["variables"].(map[string]any)
		switch calls {
		case 1:
			if !strings.Contains(query, "projects") || vars["projectSlug"] != "pilot-slug" {
				t.Fatalf("bad defaults request query=%s vars=%#v", query, vars)
			}
			writeServiceGraphQL(w, map[string]any{"projects": servicePage([]any{
				map[string]any{
					"id":     "project-1",
					"slugId": "pilot-slug",
					"teams": servicePage([]any{
						map[string]any{
							"id":     "team-1",
							"key":    "ABC",
							"states": servicePage([]any{map[string]any{"id": "state-todo", "name": "Todo"}}, false, ""),
							"labels": servicePage([]any{
								map[string]any{"id": "label-ready", "name": "codex-ready"},
								map[string]any{"id": "label-symphony", "name": "symphony"},
							}, false, ""),
						},
					}, false, ""),
				},
			}, false, "")})
		case 2:
			if !strings.Contains(query, "issueCreate") {
				t.Fatalf("query missing issueCreate mutation: %s", query)
			}
			input := vars["input"].(map[string]any)
			if input["teamId"] != "team-1" || input["projectId"] != "project-1" || input["stateId"] != "state-todo" {
				t.Fatalf("bad create input ids: %#v", input)
			}
			if input["title"] != "Pilot: create via CLI" || !strings.Contains(input["description"].(string), "- go test ./...") {
				t.Fatalf("bad create input text: %#v", input)
			}
			writeServiceGraphQL(w, map[string]any{"issueCreate": map[string]any{
				"success": true,
				"issue": map[string]any{
					"id":               "issue-25",
					"identifier":       "ABC-25",
					"title":            "Pilot: create via CLI",
					"description":      input["description"],
					"state":            map[string]any{"name": "Todo"},
					"labels":           map[string]any{"nodes": []any{map[string]any{"name": "codex-ready"}, map[string]any{"name": "symphony"}}},
					"inverseRelations": map[string]any{"nodes": []any{}},
				},
			}})
		default:
			t.Fatalf("unexpected call %d", calls)
		}
	}))
	defer server.Close()
	t.Setenv("LINEAR_API_KEY", "lin_test")
	dir := t.TempDir()
	workflowPath := filepath.Join(dir, "WORKFLOW.md")
	body := fmt.Sprintf(`---
tracker:
  kind: linear
  endpoint: %q
  project_slug: pilot-slug
  team_key: ABC
  required_labels: [codex-ready, symphony]
  active_states: [Todo, In Progress]
---
Prompt.
`, server.URL)
	if err := os.WriteFile(workflowPath, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	code := RunMain([]string{
		"issue", "create",
		"--workflow", workflowPath,
		"--title", "Pilot: create via CLI",
		"--acceptance", "Update docs/operations.md",
		"--verify", "go test ./...",
	})
	if code != 0 {
		t.Fatalf("RunMain returned %d", code)
	}
	if calls != 2 {
		t.Fatalf("expected 2 Linear calls, got %d", calls)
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
	if _, err := os.Stat(filepath.Join(dir, "logs", "orchestrator-state.json")); err != nil {
		t.Fatalf("expected orchestrator state file under logs root: %v", err)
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

func TestRefreshReturnsCorruptStateErrorBeforeDispatch(t *testing.T) {
	dir := t.TempDir()
	workspaceRoot := filepath.Join(dir, "workspaces")
	logsRoot := filepath.Join(dir, "logs")
	if err := os.MkdirAll(logsRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(logsRoot, "orchestrator-state.json"), []byte("{bad json"), 0o644); err != nil {
		t.Fatal(err)
	}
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

	app, err := Build(Options{WorkflowPath: workflowPath, LogsRoot: logsRoot, Port: -1})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	err = app.Refresh()
	if err == nil || !strings.Contains(err.Error(), "orchestrator_state_load_failed") {
		t.Fatalf("expected corrupt state error, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(workspaceRoot, "MEM-1", "symphony-smoke.txt")); !os.IsNotExist(err) {
		t.Fatalf("worker dispatched despite corrupt state, stat error: %v", err)
	}
}

func TestRefreshSecondAppRecoversPersistedRetry(t *testing.T) {
	dir := t.TempDir()
	workspaceRoot := filepath.Join(dir, "workspaces")
	logsRoot := filepath.Join(dir, "logs")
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
      title: Restart issue
      description: Exercise retry recovery.
      state: Ready
      labels:
        - codex-ready
        - symphony
workspace:
  root: %q
agent:
  max_concurrent_agents: 1
  max_turns: 2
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

	first, err := Build(Options{WorkflowPath: workflowPath, LogsRoot: logsRoot, Port: -1})
	if err != nil {
		t.Fatalf("first Build returned error: %v", err)
	}
	if err := first.Refresh(); err != nil {
		t.Fatalf("first Refresh returned error: %v", err)
	}
	eventually(t, 2*time.Second, func() bool {
		snapshot := first.Snapshot()
		return len(snapshot.Retrying) == 1 && snapshot.Retrying[0].Attempt == 1
	})

	second, err := Build(Options{WorkflowPath: workflowPath, LogsRoot: logsRoot, Port: -1})
	if err != nil {
		t.Fatalf("second Build returned error: %v", err)
	}
	if err := second.Refresh(); err != nil {
		t.Fatalf("second Refresh returned error: %v", err)
	}
	smokeFile := filepath.Join(workspaceRoot, "MEM-1", "symphony-smoke.txt")
	eventually(t, 2*time.Second, func() bool {
		body, err := os.ReadFile(smokeFile)
		return err == nil && strings.Contains(string(body), "attempt 1")
	})
	eventually(t, 2*time.Second, func() bool {
		snapshot := second.Snapshot()
		return snapshot.Counts["running"] == 0 && snapshot.Counts["retrying"] == 0
	})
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

func servicePage(nodes []any, hasNext bool, cursor string) map[string]any {
	return map[string]any{
		"nodes":    nodes,
		"pageInfo": map[string]any{"hasNextPage": hasNext, "endCursor": cursor},
	}
}

func writeServiceGraphQL(w http.ResponseWriter, data map[string]any, errors ...map[string]any) {
	w.Header().Set("Content-Type", "application/json")
	resp := map[string]any{"data": data}
	if len(errors) > 0 {
		errs := make([]any, len(errors))
		for i, e := range errors {
			errs[i] = e
		}
		resp["errors"] = errs
	}
	_ = json.NewEncoder(w).Encode(resp)
}

type fakeTrackerWriter struct {
	commentIssueID string
	commentBody    string
	moveIssueID    string
	moveState      string
	moveErr        error
}

func (w *fakeTrackerWriter) AddComment(_ context.Context, issueID, body string) error {
	w.commentIssueID = issueID
	w.commentBody = body
	return nil
}

func (w *fakeTrackerWriter) MoveIssueToState(_ context.Context, issueID, state string) error {
	w.moveIssueID = issueID
	w.moveState = state
	return w.moveErr
}

type serviceFakeCommandRunner struct {
	t      *testing.T
	remote string
	prURL  string
}

func (r *serviceFakeCommandRunner) Run(_ context.Context, dir, name string, args ...string) (string, error) {
	if name == "git" && len(args) >= 3 && args[0] == "config" {
		return r.remote, nil
	}
	if name == "git" && len(args) >= 5 && args[0] == "clone" {
		if err := os.MkdirAll(args[len(args)-1], 0o755); err != nil {
			r.t.Fatal(err)
		}
		return "", nil
	}
	if name == "gh" && len(args) >= 2 && args[0] == "pr" && args[1] == "list" {
		return "", nil
	}
	if name == "gh" && len(args) >= 2 && args[0] == "pr" && args[1] == "create" {
		return r.prURL + "\n", nil
	}
	_ = dir
	return "", nil
}

func writeFakeGitHubCommands(t *testing.T, bin, logPath string) {
	t.Helper()
	gitPath := filepath.Join(bin, "git")
	ghPath := filepath.Join(bin, "gh")
	gitScript := "#!/bin/sh\nprintf 'git %s\\n' \"$*\" >> " + shellQuote(logPath) + "\nif [ \"$1\" = \"config\" ]; then echo https://github.com/jialuohu/symphony-go.git; exit 0; fi\nif [ \"$1\" = \"clone\" ]; then eval \"dest=\\${$#}\"; mkdir -p \"$dest\"; exit 0; fi\nexit 0\n"
	ghScript := "#!/bin/sh\nprintf 'gh %s\\n' \"$*\" >> " + shellQuote(logPath) + "\nif [ \"$1\" = \"pr\" ] && [ \"$2\" = \"list\" ]; then exit 0; fi\nif [ \"$1\" = \"pr\" ] && [ \"$2\" = \"create\" ]; then echo https://github.com/jialuohu/symphony-go/pull/23; exit 0; fi\nexit 0\n"
	if err := os.WriteFile(gitPath, []byte(gitScript), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ghPath, []byte(ghScript), 0o755); err != nil {
		t.Fatal(err)
	}
}
