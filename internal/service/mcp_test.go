package service

import (
	"bytes"
	"encoding/json"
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
