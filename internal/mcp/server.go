package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"

	"notype/internal/agent"
	"notype/internal/native"
)

// Server exposes NoType's desktop observation and safe execution engine
// as a zero-dependency JSON-RPC 2.0 stdio MCP server for Claude Code / Codex / Cursor.
type Server struct {
	engine *agent.Engine
	driver native.Driver
}

func NewServer(engine *agent.Engine, driver native.Driver) *Server {
	return &Server{engine: engine, driver: driver}
}

type jsonRPCReq struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type jsonRPCResp struct {
	JSONRPC string `json:"jsonrpc"`
	ID      any    `json:"id,omitempty"`
	Result  any    `json:"result,omitempty"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

func (s *Server) ServeStdio(ctx context.Context, r io.Reader, w io.Writer) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	enc := json.NewEncoder(w)

	for sc.Scan() {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var req jsonRPCReq
		if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
			continue
		}
		if req.ID == nil {
			// Notification (e.g. notifications/initialized)
			continue
		}
		resp := s.handle(ctx, req)
		if err := enc.Encode(resp); err != nil {
			return err
		}
	}
	return sc.Err()
}

func (s *Server) handle(ctx context.Context, req jsonRPCReq) jsonRPCResp {
	resp := jsonRPCResp{JSONRPC: "2.0", ID: req.ID}

	switch req.Method {
	case "initialize":
		resp.Result = map[string]any{
			"protocolVersion": "2024-11-05",
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "notype", "version": "2.0.0"},
		}
	case "tools/list":
		resp.Result = map[string]any{
			"tools": []map[string]any{
				{
					"name":        "notype_observe",
					"description": "Inspect the frontmost macOS app and its interactive Accessibility + Vision OCR controls.",
					"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
				},
				{
					"name":        "notype_run",
					"description": "Run a natural-language desktop command through NoType's Tier 0 Grammar -> Tier 1 JEV 1.14 -> Tier 2 Planner pipeline and SafetyGate.",
					"inputSchema": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"prompt": map[string]any{"type": "string", "description": "Instruction to execute on macOS"},
						},
						"required": []string{"prompt"},
					},
				},
				{
					"name":        "notype_stop",
					"description": "Immediately cancel any running NoType desktop action.",
					"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
				},
				{
					"name":        "notype_note_read",
					"description": "Read a virtual Markdown file from NoType's encrypted local VFS (memory.md, preferences.md, notes.md, apps/<app>.md).",
					"inputSchema": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"path": map[string]any{"type": "string", "description": "Virtual path, e.g. memory.md, preferences.md, notes.md"},
						},
						"required": []string{"path"},
					},
				},
				{
					"name":        "notype_note_write",
					"description": "Write or append content into NoType's encrypted local VFS (memory.md, preferences.md, notes.md, apps/<app>.md).",
					"inputSchema": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"path":    map[string]any{"type": "string", "description": "Virtual path"},
							"content": map[string]any{"type": "string", "description": "Markdown content"},
							"append":  map[string]any{"type": "boolean", "description": "Append line instead of overwriting"},
						},
						"required": []string{"path", "content"},
					},
				},
			},
		}
	case "tools/call":
		var p struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			resp.Error = &struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			}{Code: -32602, Message: err.Error()}
			return resp
		}
		text, err := s.callTool(ctx, p.Name, p.Arguments)
		if err != nil {
			resp.Result = map[string]any{
				"isError": true,
				"content": []map[string]any{{"type": "text", "text": err.Error()}},
			}
		} else {
			resp.Result = map[string]any{
				"content": []map[string]any{{"type": "text", "text": text}},
			}
		}
	default:
		resp.Error = &struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		}{Code: -32601, Message: "Method not found: " + req.Method}
	}
	return resp
}

func (s *Server) callTool(ctx context.Context, name string, args map[string]any) (string, error) {
	switch name {
	case "notype_observe":
		app, err := s.driver.FrontmostApp(ctx)
		if err != nil {
			return "", err
		}
		els, _ := s.driver.InspectAX(ctx, app.PID, 50)
		b, _ := json.MarshalIndent(map[string]any{"app": app, "elements": els}, "", "  ")
		return string(b), nil

	case "notype_run":
		prompt, _ := args["prompt"].(string)
		if prompt == "" {
			return "", fmt.Errorf("prompt is required")
		}
		rec, err := s.engine.Execute(ctx, prompt)
		if err != nil {
			return "", err
		}
		b, _ := json.MarshalIndent(rec, "", "  ")
		return string(b), nil

	case "notype_stop":
		s.engine.Stop()
		return "stopped", nil

	case "notype_note_read":
		vfs := s.engine.VFS()
		if vfs == nil {
			return "", fmt.Errorf("memory VFS is not initialized")
		}
		path, _ := args["path"].(string)
		return vfs.Read(path)

	case "notype_note_write":
		vfs := s.engine.VFS()
		if vfs == nil {
			return "", fmt.Errorf("memory VFS is not initialized")
		}
		path, _ := args["path"].(string)
		content, _ := args["content"].(string)
		appendMode, _ := args["append"].(bool)
		if appendMode {
			meta, err := vfs.Append(path, content)
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("appended %s (v%d)", meta.Path, meta.Version), nil
		}
		meta, err := vfs.Write(path, content)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("wrote %s (v%d)", meta.Path, meta.Version), nil

	default:
		return "", fmt.Errorf("unknown tool: %s", name)
	}
}
