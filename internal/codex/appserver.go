package codex

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/jialuohu/symphony-go/internal/config"
)

type Config struct {
	Command     string
	ReadTimeout time.Duration
	TurnTimeout time.Duration
	ToolHandler ToolHandler
}

type RunRequest struct {
	Workspace       string
	Prompt          string
	Codex           config.CodexConfig
	OnActivity      func()
	OnActivityLabel func(string)
}

type RunResult struct {
	ThreadID  string
	TurnID    string
	SessionID string
	TurnCount int
}

type ToolResult struct {
	Success bool
	Body    map[string]any
}

type ToolHandler interface {
	ExecuteGraphQL(context.Context, string, map[string]any) (ToolResult, error)
}

type ToolHandlerFunc func(context.Context, string, map[string]any) (ToolResult, error)

func (f ToolHandlerFunc) ExecuteGraphQL(ctx context.Context, query string, variables map[string]any) (ToolResult, error) {
	return f(ctx, query, variables)
}

type Client struct {
	cfg Config
}

func NewClient(cfg Config) *Client {
	return &Client{cfg: cfg}
}

func (c *Client) Run(ctx context.Context, req RunRequest) (RunResult, error) {
	command := req.Codex.Command
	if command == "" {
		command = c.cfg.Command
	}
	if command == "" {
		command = "codex app-server"
	}
	turnTimeout := c.cfg.TurnTimeout
	if turnTimeout <= 0 {
		turnTimeout = req.Codex.TurnTimeout
	}
	if turnTimeout <= 0 {
		turnTimeout = time.Hour
	}
	ctx, cancel := context.WithTimeout(ctx, turnTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "bash", "-lc", command)
	cmd.Dir = req.Workspace
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return RunResult{}, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return RunResult{}, err
	}
	if err := cmd.Start(); err != nil {
		return RunResult{}, fmt.Errorf("codex_not_found: %w", err)
	}
	defer func() {
		_ = stdin.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()

	session := &jsonlSession{
		stdin:           stdin,
		scanner:         newScanner(stdout),
		toolHandler:     c.cfg.ToolHandler,
		onActivity:      req.OnActivity,
		onActivityLabel: req.OnActivityLabel,
	}

	if _, err := session.request(ctx, "initialize", map[string]any{
		"clientInfo":   map[string]any{"name": "symphony_go", "title": "Symphony Go", "version": "0.1.0"},
		"capabilities": map[string]any{"experimentalApi": true},
	}); err != nil {
		return RunResult{}, err
	}
	if err := session.notify("initialized", map[string]any{}); err != nil {
		return RunResult{}, err
	}
	threadResp, err := session.request(ctx, "thread/start", map[string]any{
		"cwd":            req.Workspace,
		"approvalPolicy": req.Codex.ApprovalPolicy,
		"sandbox":        req.Codex.ThreadSandbox,
		"ephemeral":      true,
	})
	if err != nil {
		return RunResult{}, err
	}
	threadID := nestedString(threadResp, "thread", "id")
	if threadID == "" {
		return RunResult{}, fmt.Errorf("response_error: missing thread id")
	}

	turnResp, err := session.request(ctx, "turn/start", map[string]any{
		"threadId":       threadID,
		"cwd":            req.Workspace,
		"approvalPolicy": req.Codex.ApprovalPolicy,
		"sandboxPolicy":  normalizeSandboxPolicy(req.Codex.TurnSandboxPolicy, req.Workspace),
		"input":          []map[string]any{{"type": "text", "text": req.Prompt}},
	})
	if err != nil {
		return RunResult{}, err
	}
	turnID := nestedString(turnResp, "turn", "id")
	if turnID == "" {
		return RunResult{}, fmt.Errorf("response_error: missing turn id")
	}
	if err := session.waitForTurn(ctx, turnID); err != nil {
		return RunResult{}, err
	}
	return RunResult{ThreadID: threadID, TurnID: turnID, SessionID: threadID + "-" + turnID, TurnCount: 1}, nil
}

func normalizeSandboxPolicy(policy map[string]any, workspace string) map[string]any {
	if policy == nil {
		policy = map[string]any{}
	}
	out := make(map[string]any, len(policy)+1)
	for k, v := range policy {
		if k != "mode" {
			out[k] = v
		}
	}
	policyType, _ := out["type"].(string)
	if policyType == "" {
		mode, _ := policy["mode"].(string)
		policyType = sandboxPolicyType(mode)
	}
	if policyType == "" {
		policyType = "workspaceWrite"
	}
	out["type"] = policyType
	if policyType == "workspaceWrite" && workspace != "" {
		if _, ok := out["writableRoots"]; !ok {
			out["writableRoots"] = []string{workspace}
		}
	}
	return out
}

func sandboxPolicyType(value string) string {
	switch value {
	case "workspace-write", "workspaceWrite":
		return "workspaceWrite"
	case "read-only", "readOnly":
		return "readOnly"
	case "danger-full-access", "dangerFullAccess":
		return "dangerFullAccess"
	case "externalSandbox":
		return "externalSandbox"
	default:
		return value
	}
}

type jsonlSession struct {
	stdin           io.Writer
	scanner         *bufio.Scanner
	toolHandler     ToolHandler
	onActivity      func()
	onActivityLabel func(string)
	nextID          int64
	mu              sync.Mutex
}

func (s *jsonlSession) request(ctx context.Context, method string, params map[string]any) (map[string]any, error) {
	id := s.nextRequestID()
	if err := s.write(map[string]any{"id": id, "method": method, "params": params}); err != nil {
		return nil, err
	}
	for {
		msg, err := s.read(ctx)
		if err != nil {
			return nil, err
		}
		if msgID, ok := numberID(msg["id"]); ok && msgID == id {
			if errObj, ok := msg["error"]; ok {
				return nil, fmt.Errorf("response_error: %v", errObj)
			}
			result, _ := msg["result"].(map[string]any)
			return result, nil
		}
		if err := s.handleServerMessage(ctx, msg); err != nil {
			return nil, err
		}
	}
}

func (s *jsonlSession) notify(method string, params map[string]any) error {
	return s.write(map[string]any{"method": method, "params": params})
}

func (s *jsonlSession) waitForTurn(ctx context.Context, turnID string) error {
	for {
		msg, err := s.read(ctx)
		if err != nil {
			return err
		}
		method, _ := msg["method"].(string)
		if method == "turn/completed" {
			return nil
		}
		if method == "turn/failed" {
			return fmt.Errorf("turn_failed")
		}
		if method == "turn/cancelled" {
			return fmt.Errorf("turn_cancelled")
		}
		if err := s.handleServerMessage(ctx, msg); err != nil {
			return err
		}
	}
}

func (s *jsonlSession) handleServerMessage(ctx context.Context, msg map[string]any) error {
	method, _ := msg["method"].(string)
	id, hasID := numberID(msg["id"])
	switch method {
	case "item/tool/call":
		if !hasID {
			return nil
		}
		result := s.handleToolCall(ctx, msg["params"])
		return s.write(map[string]any{"id": id, "result": result})
	case "item/tool/requestUserInput", "mcpServer/elicitation/request":
		if hasID {
			_ = s.write(map[string]any{"id": id, "error": map[string]any{"code": -32000, "message": "user input is not available in unattended Symphony runs"}})
		}
		return fmt.Errorf("turn_input_required")
	case "item/commandExecution/requestApproval", "item/fileChange/requestApproval", "item/permissions/requestApproval":
		if hasID {
			_ = s.write(map[string]any{"id": id, "result": map[string]any{"approved": false, "reason": "unexpected approval request in high-trust unattended mode"}})
		}
		return fmt.Errorf("approval_required")
	default:
		return nil
	}
}

func (s *jsonlSession) handleToolCall(ctx context.Context, params any) map[string]any {
	p, _ := params.(map[string]any)
	tool, _ := p["tool"].(string)
	if tool != "linear_graphql" {
		return dynamicToolText(false, "unsupported tool: "+tool)
	}
	if s.toolHandler == nil {
		return dynamicToolText(false, "linear_graphql is not configured")
	}
	argBytes, err := json.Marshal(p["arguments"])
	if err != nil {
		return dynamicToolText(false, err.Error())
	}
	query, variables, err := parseLinearGraphQLArgs(argBytes)
	if err != nil {
		return dynamicToolText(false, err.Error())
	}
	result, err := s.toolHandler.ExecuteGraphQL(ctx, query, variables)
	if err != nil {
		return dynamicToolText(false, err.Error())
	}
	body, _ := json.Marshal(result.Body)
	return dynamicToolText(result.Success, string(body))
}

func parseLinearGraphQLArgs(raw json.RawMessage) (string, map[string]any, error) {
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		var query string
		if err2 := json.Unmarshal(raw, &query); err2 == nil && strings.TrimSpace(query) != "" {
			return query, nil, nil
		}
		return "", nil, fmt.Errorf("invalid linear_graphql arguments")
	}
	query, _ := obj["query"].(string)
	query = strings.TrimSpace(query)
	if query == "" {
		return "", nil, fmt.Errorf("linear_graphql query is required")
	}
	variables := map[string]any{}
	if rawVars, ok := obj["variables"]; ok {
		vars, ok := rawVars.(map[string]any)
		if !ok {
			return "", nil, fmt.Errorf("linear_graphql variables must be an object")
		}
		variables = vars
	}
	return query, variables, nil
}

func dynamicToolText(success bool, text string) map[string]any {
	return map[string]any{
		"success": success,
		"contentItems": []map[string]any{{
			"type": "inputText",
			"text": text,
		}},
	}
}

func (s *jsonlSession) nextRequestID() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := s.nextID
	s.nextID++
	return id
}

func (s *jsonlSession) write(msg map[string]any) error {
	body, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(s.stdin, "%s\n", body)
	return err
}

func (s *jsonlSession) read(ctx context.Context) (map[string]any, error) {
	type result struct {
		msg map[string]any
		err error
	}
	ch := make(chan result, 1)
	go func() {
		if !s.scanner.Scan() {
			if err := s.scanner.Err(); err != nil {
				ch <- result{err: err}
				return
			}
			ch <- result{err: io.EOF}
			return
		}
		var msg map[string]any
		if err := json.Unmarshal(s.scanner.Bytes(), &msg); err != nil {
			ch <- result{err: fmt.Errorf("malformed: %w", err)}
			return
		}
		ch <- result{msg: msg}
	}()
	select {
	case <-ctx.Done():
		return nil, fmt.Errorf("turn_timeout: %w", ctx.Err())
	case result := <-ch:
		if result.err == nil && result.msg != nil && s.onActivityLabel != nil {
			s.onActivityLabel(activityLabel(result.msg))
		}
		if result.err == nil && result.msg != nil && s.onActivity != nil {
			s.onActivity()
		}
		return result.msg, result.err
	}
}

func activityLabel(msg map[string]any) string {
	if method, _ := msg["method"].(string); strings.TrimSpace(method) != "" {
		return method
	}
	if _, ok := msg["id"]; ok {
		return "response"
	}
	return "message"
}

func newScanner(r io.Reader) *bufio.Scanner {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), 10*1024*1024)
	return scanner
}

func numberID(value any) (int64, bool) {
	switch typed := value.(type) {
	case float64:
		return int64(typed), true
	case int64:
		return typed, true
	case int:
		return int64(typed), true
	default:
		return 0, false
	}
}

func nestedString(raw map[string]any, keys ...string) string {
	var cur any = raw
	for _, key := range keys {
		obj, ok := cur.(map[string]any)
		if !ok {
			return ""
		}
		cur = obj[key]
	}
	s, _ := cur.(string)
	return s
}
