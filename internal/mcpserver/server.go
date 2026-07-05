package mcpserver

import (
	"bufio"
	"encoding/json"
	"io"
	"sort"
)

const protocolVersion = "2024-11-05"

type ServerInfo struct {
	Name    string
	Version string
}

type Handler func(map[string]any) (any, error)

type Tool struct {
	Name        string
	Description string
	InputSchema map[string]any
	Handler     Handler
}

type Server struct {
	info  ServerInfo
	tools map[string]Tool
	order []string
}

func New(info ServerInfo, tools []Tool) *Server {
	byName := map[string]Tool{}
	order := make([]string, 0, len(tools))
	for _, tool := range tools {
		if tool.Name == "" {
			continue
		}
		byName[tool.Name] = tool
		order = append(order, tool.Name)
	}
	sort.Strings(order)
	return &Server{info: info, tools: byName, order: order}
}

func (s *Server) Serve(r io.Reader, w io.Writer) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 10*1024*1024)
	encoder := json.NewEncoder(w)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		response, ok := s.handle(line)
		if !ok {
			continue
		}
		if err := encoder.Encode(response); err != nil {
			return err
		}
	}
	return scanner.Err()
}

func (s *Server) handle(line []byte) (map[string]any, bool) {
	var req rpcRequest
	if err := json.Unmarshal(line, &req); err != nil {
		return errorResponse(nil, -32700, "parse error"), true
	}
	if len(req.ID) == 0 {
		if req.Method == "notifications/initialized" {
			return nil, false
		}
		return nil, false
	}
	switch req.Method {
	case "initialize":
		return resultResponse(req.ID, map[string]any{
			"protocolVersion": protocolVersion,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo": map[string]any{
				"name":    s.info.Name,
				"version": s.info.Version,
			},
		}), true
	case "tools/list":
		return resultResponse(req.ID, map[string]any{"tools": s.toolList()}), true
	case "tools/call":
		result := s.callTool(req.Params)
		return resultResponse(req.ID, result), true
	default:
		return errorResponse(req.ID, -32601, "method not found: "+req.Method), true
	}
}

func (s *Server) toolList() []map[string]any {
	tools := make([]map[string]any, 0, len(s.order))
	for _, name := range s.order {
		tool := s.tools[name]
		schema := tool.InputSchema
		if schema == nil {
			schema = map[string]any{"type": "object"}
		}
		tools = append(tools, map[string]any{
			"name":        tool.Name,
			"description": tool.Description,
			"inputSchema": schema,
		})
	}
	return tools
}

func (s *Server) callTool(raw json.RawMessage) map[string]any {
	var params struct {
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
	}
	if err := json.Unmarshal(raw, &params); err != nil {
		return toolText(true, "invalid tool call params: "+err.Error())
	}
	tool, ok := s.tools[params.Name]
	if !ok {
		return toolText(true, "unknown tool: "+params.Name)
	}
	if params.Arguments == nil {
		params.Arguments = map[string]any{}
	}
	result, err := tool.Handler(params.Arguments)
	if err != nil {
		return toolText(true, err.Error())
	}
	body, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return toolText(true, "tool result is not JSON serializable: "+err.Error())
	}
	return toolText(false, string(body))
}

func toolText(isError bool, text string) map[string]any {
	result := map[string]any{
		"content": []map[string]string{{"type": "text", "text": text}},
	}
	if isError {
		result["isError"] = true
	}
	return result
}

func resultResponse(id json.RawMessage, result any) map[string]any {
	return map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(id), "result": result}
}

func errorResponse(id json.RawMessage, code int, message string) map[string]any {
	resp := map[string]any{
		"jsonrpc": "2.0",
		"error":   map[string]any{"code": code, "message": message},
	}
	if len(id) > 0 {
		resp["id"] = json.RawMessage(id)
	} else {
		resp["id"] = nil
	}
	return resp
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}
