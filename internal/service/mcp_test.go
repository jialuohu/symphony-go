package service

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunMainMCPHelpExitsZero(t *testing.T) {
	if code := RunMain([]string{"mcp", "--help"}); code != 0 {
		t.Fatalf("RunMain mcp --help returned %d", code)
	}
}

func TestMCPCreateIssueDefaultsToDryRun(t *testing.T) {
	var calls int
	linearServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		t.Fatalf("dry-run should not call Linear")
	}))
	defer linearServer.Close()
	workflowPath := writeMCPWorkflow(t, linearServer.URL)

	result := callServiceMCPTool(t, "symphony_create_issue", map[string]any{
		"workflow":   workflowPath,
		"title":      "Pilot: dry run MCP issue",
		"acceptance": []any{"Update only docs/operations.md."},
		"verify":     "go test ./...",
	})

	if calls != 0 {
		t.Fatalf("Linear was called %d time(s)", calls)
	}
	if result["dry_run"] != true {
		t.Fatalf("expected dry_run true by default, got %#v", result)
	}
	payload := result["payload"].(map[string]any)
	if payload["title"] != "Pilot: dry run MCP issue" || payload["project_slug"] != "pilot-slug" || payload["team_key"] != "JH" {
		t.Fatalf("bad dry-run payload: %#v", payload)
	}
	labels := payload["labels"].([]any)
	if len(labels) != 2 || labels[0] != "codex-ready" || labels[1] != "symphony" {
		t.Fatalf("bad labels: %#v", labels)
	}
}

func TestMCPCreateIssueRequiresConfirmForLiveMutation(t *testing.T) {
	workflowPath := writeMCPWorkflow(t, "http://127.0.0.1:1/graphql")

	result := callServiceMCPTool(t, "symphony_create_issue", map[string]any{
		"workflow":   workflowPath,
		"title":      "Pilot: rejected live create",
		"acceptance": []any{"Do not create without confirm."},
		"dry_run":    false,
	})

	if result["error"] != "confirm_required" {
		t.Fatalf("expected confirm_required error, got %#v", result)
	}
}

func TestMCPWorkflowInitDefaultsToDryRun(t *testing.T) {
	targetRoot := t.TempDir()
	output := filepath.Join(t.TempDir(), "WORKFLOW.md")

	result := callServiceMCPTool(t, "symphony_workflow_init", map[string]any{
		"target_root":  targetRoot,
		"output":       output,
		"project_slug": "pilot-slug",
		"team_key":     "JH",
		"port":         4012,
		"concurrency":  2,
	})

	if result["dry_run"] != true || result["output"] != output || result["target_root"] != targetRoot {
		t.Fatalf("bad dry-run result: %#v", result)
	}
	workflowText := result["workflow"].(string)
	if !strings.Contains(workflowText, `project_slug: "pilot-slug"`) || !strings.Contains(workflowText, "max_concurrent_agents: 2") {
		t.Fatalf("bad workflow text:\n%s", workflowText)
	}
	if _, err := os.Stat(output); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("dry-run should not write output, stat err=%v", err)
	}
}

func TestMCPWorkflowInitRequiresConfirmForLiveWrite(t *testing.T) {
	targetRoot := t.TempDir()
	output := filepath.Join(t.TempDir(), "WORKFLOW.md")

	result := callServiceMCPTool(t, "symphony_workflow_init", map[string]any{
		"target_root":  targetRoot,
		"output":       output,
		"project_slug": "pilot-slug",
		"dry_run":      false,
	})

	if result["error"] != "confirm_required" {
		t.Fatalf("expected confirm_required error, got %#v", result)
	}
	if _, err := os.Stat(output); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unconfirmed live write should not create output, stat err=%v", err)
	}
}

func TestMCPWorkflowInitWritesAfterConfirm(t *testing.T) {
	targetRoot := t.TempDir()
	output := filepath.Join(t.TempDir(), "WORKFLOW.md")

	result := callServiceMCPTool(t, "symphony_workflow_init", map[string]any{
		"target_root":  targetRoot,
		"output":       output,
		"project_slug": "pilot-slug",
		"team_key":     "JH",
		"port":         4013,
		"concurrency":  1,
		"dry_run":      false,
		"confirm":      true,
	})

	if result["written"] != true || result["dry_run"] != false {
		t.Fatalf("bad live write result: %#v", result)
	}
	got, err := os.ReadFile(output)
	if err != nil {
		t.Fatalf("read workflow output: %v", err)
	}
	if !strings.Contains(string(got), `project_slug: "pilot-slug"`) || !strings.Contains(string(got), "port: 4013") {
		t.Fatalf("bad written workflow:\n%s", got)
	}
}

func TestMCPWorkflowInitRejectsMissingTargetRoot(t *testing.T) {
	output := filepath.Join(t.TempDir(), "WORKFLOW.md")

	result := callServiceMCPTool(t, "symphony_workflow_init", map[string]any{
		"target_root":  filepath.Join(t.TempDir(), "missing"),
		"output":       output,
		"project_slug": "pilot-slug",
	})

	if result["error"] != "target_root_not_directory" {
		t.Fatalf("expected target_root_not_directory error, got %#v", result)
	}
	if _, err := os.Stat(output); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("invalid target root should not write output, stat err=%v", err)
	}
}

func TestMCPStateAndRefreshUseConfiguredBaseURL(t *testing.T) {
	var refreshed bool
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/state":
			writeServiceJSON(w, map[string]any{"counts": map[string]any{"running": 1}})
		case "/api/v1/refresh":
			refreshed = true
			writeServiceJSON(w, map[string]any{"ok": true})
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer api.Close()

	state := callServiceMCPTool(t, "symphony_state", map[string]any{"base_url": api.URL})
	if state["counts"].(map[string]any)["running"].(float64) != 1 {
		t.Fatalf("bad state result: %#v", state)
	}
	refresh := callServiceMCPTool(t, "symphony_refresh", map[string]any{"base_url": api.URL})
	if refresh["ok"] != true || !refreshed {
		t.Fatalf("bad refresh result: %#v refreshed=%v", refresh, refreshed)
	}
}

func TestMCPHandoffSummaryReportsSelectedChanges(t *testing.T) {
	target := t.TempDir()
	worker := t.TempDir()
	writeServiceFile(t, target, "docs/operations.md", "old\n")
	writeServiceFile(t, worker, "docs/operations.md", "new\n")
	writeServiceFile(t, worker, "docs/readiness.md", "unselected\n")

	result := callServiceMCPTool(t, "symphony_handoff_summary", map[string]any{
		"target":        target,
		"workspace":     worker,
		"include":       []any{"docs/operations.md"},
		"include_patch": true,
	})

	if result["change_count"].(float64) != 1 {
		t.Fatalf("bad handoff summary: %#v", result)
	}
	changes := result["changes"].([]any)
	if changes[0].(map[string]any)["path"] != "docs/operations.md" {
		t.Fatalf("bad changed file: %#v", changes)
	}
	if patch := result["patch"].(string); !strings.Contains(patch, "--- a/docs/operations.md") || !strings.Contains(patch, "+++ b/docs/operations.md") {
		t.Fatalf("bad patch: %s", patch)
	}
}

func TestMCPLinearCommentDefaultsToDryRun(t *testing.T) {
	var calls int
	linearServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		t.Fatalf("dry-run should not call Linear")
	}))
	defer linearServer.Close()
	workflowPath := writeMCPWorkflow(t, linearServer.URL)

	result := callServiceMCPTool(t, "symphony_add_linear_comment", map[string]any{
		"workflow": workflowPath,
		"issue":    "ABC-27",
		"body":     "Evidence: dry-run only",
	})

	if calls != 0 {
		t.Fatalf("Linear was called %d time(s)", calls)
	}
	if result["dry_run"] != true || result["issue"] != "ABC-27" || result["body"] != "Evidence: dry-run only" {
		t.Fatalf("bad dry-run result: %#v", result)
	}
}

func TestMCPLinearCommentRequiresConfirmForLiveMutation(t *testing.T) {
	workflowPath := writeMCPWorkflow(t, "http://127.0.0.1:1/graphql")

	result := callServiceMCPTool(t, "symphony_add_linear_comment", map[string]any{
		"workflow": workflowPath,
		"issue":    "ABC-27",
		"body":     "Evidence",
		"dry_run":  false,
	})

	if result["error"] != "confirm_required" {
		t.Fatalf("expected confirm_required error, got %#v", result)
	}
}

func TestMCPLinearCommentResolvesIssueAndWritesComment(t *testing.T) {
	workflowPath, calls := writeMCPLinearCloseoutWorkflow(t, func(call int, query string, vars map[string]any, w http.ResponseWriter) {
		switch call {
		case 1:
			if !strings.Contains(query, "issue(id:") || vars["id"] != "ABC-27" {
				t.Fatalf("bad resolve request query=%s vars=%#v", query, vars)
			}
			writeServiceGraphQL(w, map[string]any{"issue": mcpResolvedIssue("issue-27", "ABC-27", "In Review")})
		case 2:
			if !strings.Contains(query, "commentCreate") || vars["issueId"] != "issue-27" || vars["body"] != "Evidence: tests passed" {
				t.Fatalf("bad comment request query=%s vars=%#v", query, vars)
			}
			writeServiceGraphQL(w, map[string]any{"commentCreate": map[string]any{"success": true}})
		default:
			t.Fatalf("unexpected Linear call %d", call)
		}
	})

	result := callServiceMCPTool(t, "symphony_add_linear_comment", map[string]any{
		"workflow": workflowPath,
		"issue":    "ABC-27",
		"body":     "Evidence: tests passed",
		"dry_run":  false,
		"confirm":  true,
	})

	if result["commented"] != true || result["dry_run"] != false {
		t.Fatalf("bad live result: %#v", result)
	}
	issue := result["issue"].(map[string]any)
	if issue["identifier"] != "ABC-27" || issue["id"] != "issue-27" {
		t.Fatalf("bad resolved issue result: %#v", issue)
	}
	if *calls != 2 {
		t.Fatalf("expected 2 calls, got %d", *calls)
	}
}

func TestMCPMoveLinearIssueResolvesIssueAndMovesState(t *testing.T) {
	workflowPath, calls := writeMCPLinearCloseoutWorkflow(t, func(call int, query string, vars map[string]any, w http.ResponseWriter) {
		switch call {
		case 1:
			if !strings.Contains(query, "issue(id:") || vars["id"] != "ABC-27" {
				t.Fatalf("bad resolve request query=%s vars=%#v", query, vars)
			}
			writeServiceGraphQL(w, map[string]any{"issue": mcpResolvedIssue("issue-27", "ABC-27", "In Review")})
		case 2:
			if !strings.Contains(query, "states") || vars["issueId"] != "issue-27" || vars["stateName"] != "Done" {
				t.Fatalf("bad state lookup query=%s vars=%#v", query, vars)
			}
			writeServiceGraphQL(w, map[string]any{"issue": map[string]any{"team": map[string]any{"states": servicePage([]any{
				map[string]any{"id": "state-done", "name": "Done"},
			}, false, "")}}})
		case 3:
			if !strings.Contains(query, "issueUpdate") || vars["issueId"] != "issue-27" || vars["stateId"] != "state-done" {
				t.Fatalf("bad issue update query=%s vars=%#v", query, vars)
			}
			writeServiceGraphQL(w, map[string]any{"issueUpdate": map[string]any{"success": true}})
		default:
			t.Fatalf("unexpected Linear call %d", call)
		}
	})

	result := callServiceMCPTool(t, "symphony_move_linear_issue", map[string]any{
		"workflow": workflowPath,
		"issue":    "ABC-27",
		"state":    "Done",
		"dry_run":  false,
		"confirm":  true,
	})

	if result["moved"] != true || result["state"] != "Done" {
		t.Fatalf("bad live result: %#v", result)
	}
	if *calls != 3 {
		t.Fatalf("expected 3 calls, got %d", *calls)
	}
}

func writeMCPLinearCloseoutWorkflow(t *testing.T, handler func(int, string, map[string]any, http.ResponseWriter)) (string, *int) {
	t.Helper()
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		handler(calls, body["query"].(string), body["variables"].(map[string]any), w)
	}))
	t.Cleanup(server.Close)
	return writeMCPWorkflow(t, server.URL), &calls
}

func mcpResolvedIssue(id, identifier, state string) map[string]any {
	return map[string]any{
		"id":               id,
		"identifier":       identifier,
		"title":            "Closeout issue",
		"description":      "Ready for closeout",
		"state":            map[string]any{"name": state},
		"labels":           map[string]any{"nodes": []any{map[string]any{"name": "symphony"}}},
		"inverseRelations": map[string]any{"nodes": []any{}},
	}
}

func writeMCPWorkflow(t *testing.T, endpoint string) string {
	t.Helper()
	dir := t.TempDir()
	workflowPath := filepath.Join(dir, "WORKFLOW.md")
	body := fmt.Sprintf(`---
tracker:
  kind: linear
  endpoint: %q
  api_key: lin_test
  project_slug: pilot-slug
  team_key: ABC
  required_labels:
    - codex-ready
    - symphony
  active_states:
    - Todo
---
Work on {{ issue.identifier }}.
`, endpoint)
	if err := os.WriteFile(workflowPath, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return workflowPath
}

func callServiceMCPTool(t *testing.T, name string, args map[string]any) map[string]any {
	t.Helper()
	request := map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      name,
			"arguments": args,
		},
	}
	body, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := newMCPServer().Serve(strings.NewReader(string(body)+"\n"), &out); err != nil {
		t.Fatalf("MCP Serve returned error: %v", err)
	}
	var response map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(out.Bytes()), &response); err != nil {
		t.Fatalf("decode MCP response %q: %v", out.String(), err)
	}
	result := response["result"].(map[string]any)
	content := result["content"].([]any)
	text := content[0].(map[string]any)["text"].(string)
	var toolResult map[string]any
	if err := json.Unmarshal([]byte(text), &toolResult); err != nil {
		t.Fatalf("decode tool result %q: %v", text, err)
	}
	return toolResult
}

func writeServiceJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}
