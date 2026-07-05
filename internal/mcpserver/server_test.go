package mcpserver

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestServerListsAndCallsTools(t *testing.T) {
	server := New(ServerInfo{Name: "test-server", Version: "0.1.0"}, []Tool{{
		Name:        "echo",
		Description: "Echoes input.",
		InputSchema: map[string]any{
			"type":       "object",
			"properties": map[string]any{"value": map[string]any{"type": "string"}},
		},
		Handler: func(_ map[string]any) (any, error) {
			return map[string]any{"ok": true}, nil
		},
	}})

	in := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"echo","arguments":{"value":"hello"}}}`,
	}, "\n") + "\n"
	var out bytes.Buffer
	if err := server.Serve(strings.NewReader(in), &out); err != nil {
		t.Fatalf("Serve returned error: %v", err)
	}

	responses := decodeJSONLines(t, out.String())
	if len(responses) != 3 {
		t.Fatalf("expected 3 responses, got %d: %s", len(responses), out.String())
	}
	initResult := responses[0]["result"].(map[string]any)
	if initResult["protocolVersion"] == "" {
		t.Fatalf("initialize response missing protocol version: %#v", initResult)
	}
	toolsResult := responses[1]["result"].(map[string]any)
	tools := toolsResult["tools"].([]any)
	if len(tools) != 1 || tools[0].(map[string]any)["name"] != "echo" {
		t.Fatalf("bad tools/list response: %#v", toolsResult)
	}
	callResult := responses[2]["result"].(map[string]any)
	content := callResult["content"].([]any)
	text := content[0].(map[string]any)["text"].(string)
	if !strings.Contains(text, `"ok": true`) {
		t.Fatalf("tools/call response missing JSON tool result: %s", text)
	}
}

func TestServerReturnsToolErrorsAsMCPContent(t *testing.T) {
	server := New(ServerInfo{Name: "test-server", Version: "0.1.0"}, []Tool{{
		Name:        "fail",
		Description: "Fails.",
		InputSchema: map[string]any{"type": "object"},
		Handler: func(_ map[string]any) (any, error) {
			return nil, errTestTool
		},
	}})
	in := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"fail","arguments":{}}}` + "\n"
	var out bytes.Buffer
	if err := server.Serve(strings.NewReader(in), &out); err != nil {
		t.Fatalf("Serve returned error: %v", err)
	}
	responses := decodeJSONLines(t, out.String())
	result := responses[0]["result"].(map[string]any)
	if result["isError"] != true {
		t.Fatalf("expected tool error result, got %#v", result)
	}
}

var errTestTool = testToolError("tool failed")

type testToolError string

func (e testToolError) Error() string { return string(e) }

func decodeJSONLines(t *testing.T, text string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(text), "\n") {
		var msg map[string]any
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			t.Fatalf("decode response %q: %v", line, err)
		}
		out = append(out, msg)
	}
	return out
}
