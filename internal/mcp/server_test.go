package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"notype/internal/agent"
	"notype/internal/config"
	"notype/internal/native"
	"notype/internal/telemetry"
)

func TestMCPStdioServer(t *testing.T) {
	tmp := t.TempDir()
	cfgMgr, _ := config.NewManager(tmp, config.NewMemorySecretStore())
	ledger, _ := telemetry.NewLedger(tmp)
	mock := native.NewMockDriver()
	eng := agent.NewEngine(cfgMgr, mock, ledger, agent.Callbacks{})
	srv := NewServer(eng, mock)

	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"notype_run","arguments":{"prompt":"scroll down"}}}`,
	}, "\n") + "\n"

	var out bytes.Buffer
	if err := srv.ServeStdio(context.Background(), strings.NewReader(input), &out); err != nil {
		t.Fatalf("ServeStdio error: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 JSON-RPC replies, got %d: %s", len(lines), out.String())
	}
	var third map[string]any
	if err := json.Unmarshal([]byte(lines[2]), &third); err != nil {
		t.Fatalf("invalid json response: %v", err)
	}
	if third["error"] != nil {
		t.Fatalf("unexpected MCP error: %+v", third)
	}
}
