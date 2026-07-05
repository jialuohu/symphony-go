package codex

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jialuohu/symphony-go/internal/config"
)

func TestRunCompletesTurnAndExtractsIDs(t *testing.T) {
	fake := writeFakeAppServer(t, `
import json, sys
for line in sys.stdin:
    msg = json.loads(line)
    method = msg.get("method")
    if method == "initialize":
        print(json.dumps({"id": msg["id"], "result": {"serverInfo": "fake"}}), flush=True)
    elif method == "initialized":
        pass
    elif method == "thread/start":
        print(json.dumps({"id": msg["id"], "result": {"thread": {"id": "thr_1"}, "cwd": msg["params"].get("cwd"), "sandbox": {}}}), flush=True)
    elif method == "turn/start":
        print(json.dumps({"id": msg["id"], "result": {"turn": {"id": "turn_1"}}}), flush=True)
        print(json.dumps({"method": "turn/completed", "params": {"turn": {"id": "turn_1"}, "status": "completed"}}), flush=True)
`)
	client := NewClient(Config{Command: fake, ReadTimeout: 5 * time.Second, TurnTimeout: 5 * time.Second})
	result, err := client.Run(context.Background(), RunRequest{
		Workspace: t.TempDir(),
		Prompt:    "do work",
		Codex:     defaultCodexConfig(),
	})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if result.ThreadID != "thr_1" || result.TurnID != "turn_1" || result.SessionID != "thr_1-turn_1" {
		t.Fatalf("bad result: %#v", result)
	}
}

func TestRunUsesRequestCommandOverride(t *testing.T) {
	fake := writeFakeAppServer(t, `
import json, sys
for line in sys.stdin:
    msg = json.loads(line)
    method = msg.get("method")
    if method == "initialize":
        print(json.dumps({"id": msg["id"], "result": {}}), flush=True)
    elif method == "initialized":
        pass
    elif method == "thread/start":
        print(json.dumps({"id": msg["id"], "result": {"thread": {"id": "thr_override"}, "cwd": ".", "sandbox": {}}}), flush=True)
    elif method == "turn/start":
        print(json.dumps({"id": msg["id"], "result": {"turn": {"id": "turn_override"}}}), flush=True)
        print(json.dumps({"method": "turn/completed", "params": {"turn": {"id": "turn_override"}, "status": "completed"}}), flush=True)
`)
	cfg := defaultCodexConfig()
	cfg.Command = fake
	client := NewClient(Config{Command: "exit 44", ReadTimeout: 5 * time.Second, TurnTimeout: 5 * time.Second})
	result, err := client.Run(context.Background(), RunRequest{
		Workspace: t.TempDir(),
		Prompt:    "do work",
		Codex:     cfg,
	})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if result.ThreadID != "thr_override" || result.TurnID != "turn_override" {
		t.Fatalf("request command override was not used: %#v", result)
	}
}

func TestRunNormalizesWorkspaceSandboxPolicy(t *testing.T) {
	fake := writeFakeAppServer(t, `
import json, sys
for line in sys.stdin:
    msg = json.loads(line)
    method = msg.get("method")
    if method == "initialize":
        print(json.dumps({"id": msg["id"], "result": {}}), flush=True)
    elif method == "initialized":
        pass
    elif method == "thread/start":
        print(json.dumps({"id": msg["id"], "result": {"thread": {"id": "thr_1"}, "sandbox": {}, "cwd": "."}}), flush=True)
    elif method == "turn/start":
        sandbox = msg["params"].get("sandboxPolicy", {})
        if sandbox.get("type") != "workspaceWrite":
            raise SystemExit("bad sandbox type: " + repr(sandbox))
        if msg["params"].get("cwd") not in sandbox.get("writableRoots", []):
            raise SystemExit("missing writable root: " + repr(sandbox))
        print(json.dumps({"id": msg["id"], "result": {"turn": {"id": "turn_1"}}}), flush=True)
        print(json.dumps({"method": "turn/completed", "params": {"turn": {"id": "turn_1"}, "status": "completed"}}), flush=True)
`)
	workspace := t.TempDir()
	client := NewClient(Config{Command: fake, ReadTimeout: 5 * time.Second, TurnTimeout: 5 * time.Second})
	_, err := client.Run(context.Background(), RunRequest{
		Workspace: workspace,
		Prompt:    "do work",
		Codex: config.CodexConfig{
			ApprovalPolicy: "never",
			ThreadSandbox:  "workspace-write",
			TurnSandboxPolicy: map[string]any{
				"mode":          "workspace-write",
				"networkAccess": true,
			},
		},
	})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
}

func TestRunCallsActivityCallbackWithServerMessageLabels(t *testing.T) {
	fake := writeFakeAppServer(t, `
import json, sys
for line in sys.stdin:
    msg = json.loads(line)
    method = msg.get("method")
    if method == "initialize":
        print(json.dumps({"id": msg["id"], "result": {}}), flush=True)
    elif method == "initialized":
        pass
    elif method == "thread/start":
        print(json.dumps({"method": "thread/started", "params": {"thread": {"id": "thr_1"}}}), flush=True)
        print(json.dumps({"id": msg["id"], "result": {"thread": {"id": "thr_1"}, "sandbox": {}, "cwd": "."}}), flush=True)
    elif method == "turn/start":
        print(json.dumps({"id": msg["id"], "result": {"turn": {"id": "turn_1"}}}), flush=True)
        print(json.dumps({"method": "item/completed", "params": {"item": {"id": "item_1"}}}), flush=True)
        print(json.dumps({"method": "turn/completed", "params": {"turn": {"id": "turn_1"}, "status": "completed"}}), flush=True)
`)
	var activityLabels []string
	client := NewClient(Config{Command: fake, ReadTimeout: 5 * time.Second, TurnTimeout: 5 * time.Second})
	_, err := client.Run(context.Background(), RunRequest{
		Workspace: t.TempDir(),
		Prompt:    "do work",
		Codex:     defaultCodexConfig(),
		OnActivityLabel: func(label string) {
			activityLabels = append(activityLabels, label)
		},
	})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	want := []string{"response", "thread/started", "response", "response", "item/completed", "turn/completed"}
	if len(activityLabels) != len(want) {
		t.Fatalf("activity labels = %v, want %v", activityLabels, want)
	}
	for i := range want {
		if activityLabels[i] != want[i] {
			t.Fatalf("activity labels = %v, want %v", activityLabels, want)
		}
	}
}

func TestRunHandlesLinearGraphQLToolCall(t *testing.T) {
	fake := writeFakeAppServer(t, `
import json, sys
for line in sys.stdin:
    msg = json.loads(line)
    method = msg.get("method")
    if method == "initialize":
        print(json.dumps({"id": msg["id"], "result": {}}), flush=True)
    elif method == "initialized":
        pass
    elif method == "thread/start":
        print(json.dumps({"id": msg["id"], "result": {"thread": {"id": "thr_1"}, "sandbox": {}, "cwd": "."}}), flush=True)
    elif method == "turn/start":
        print(json.dumps({"id": msg["id"], "result": {"turn": {"id": "turn_1"}}}), flush=True)
        print(json.dumps({"id": 77, "method": "item/tool/call", "params": {"tool": "linear_graphql", "callId": "call_1", "threadId": "thr_1", "turnId": "turn_1", "arguments": {"query": "query { viewer { id } }"}}}), flush=True)
    elif msg.get("id") == 77:
        if not msg.get("result", {}).get("success"):
            raise SystemExit("tool response was not successful")
        print(json.dumps({"method": "turn/completed", "params": {"turn": {"id": "turn_1"}, "status": "completed"}}), flush=True)
`)
	handler := ToolHandlerFunc(func(ctx context.Context, query string, variables map[string]any) (ToolResult, error) {
		if !strings.Contains(query, "viewer") {
			t.Fatalf("bad query: %s", query)
		}
		return ToolResult{Success: true, Body: map[string]any{"data": map[string]any{"ok": true}}}, nil
	})
	client := NewClient(Config{Command: fake, ReadTimeout: 5 * time.Second, TurnTimeout: 5 * time.Second, ToolHandler: handler})
	_, err := client.Run(context.Background(), RunRequest{Workspace: t.TempDir(), Prompt: "do work", Codex: defaultCodexConfig()})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
}

func TestRunDoesNotStallOnUserInputRequest(t *testing.T) {
	fake := writeFakeAppServer(t, `
import json, sys
for line in sys.stdin:
    msg = json.loads(line)
    method = msg.get("method")
    if method == "initialize":
        print(json.dumps({"id": msg["id"], "result": {}}), flush=True)
    elif method == "initialized":
        pass
    elif method == "thread/start":
        print(json.dumps({"id": msg["id"], "result": {"thread": {"id": "thr_1"}, "sandbox": {}, "cwd": "."}}), flush=True)
    elif method == "turn/start":
        print(json.dumps({"id": msg["id"], "result": {"turn": {"id": "turn_1"}}}), flush=True)
        print(json.dumps({"id": 99, "method": "item/tool/requestUserInput", "params": {"prompt": "need input"}}), flush=True)
`)
	client := NewClient(Config{Command: fake, ReadTimeout: 5 * time.Second, TurnTimeout: 5 * time.Second})
	_, err := client.Run(context.Background(), RunRequest{Workspace: t.TempDir(), Prompt: "do work", Codex: defaultCodexConfig()})
	if err == nil || !strings.Contains(err.Error(), "turn_input_required") {
		t.Fatalf("expected turn_input_required, got %v", err)
	}
}

func defaultCodexConfig() config.CodexConfig {
	return config.CodexConfig{
		ApprovalPolicy: "never",
		ThreadSandbox:  "workspace-write",
		TurnSandboxPolicy: map[string]any{
			"mode":          "workspace-write",
			"networkAccess": true,
		},
	}
}

func writeFakeAppServer(t *testing.T, source string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "fake_appserver.py")
	if err := os.WriteFile(path, []byte("#!/usr/bin/env python3\n"+source), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDynamicToolInputValidation(t *testing.T) {
	args := json.RawMessage(`{"query":"query { viewer { id } }","variables":{"a":1}}`)
	query, variables, err := parseLinearGraphQLArgs(args)
	if err != nil {
		t.Fatalf("parseLinearGraphQLArgs returned error: %v", err)
	}
	if query == "" || variables["a"].(float64) != 1 {
		t.Fatalf("bad parse: %q %#v", query, variables)
	}
}
