package activity

import "testing"

func TestPeek(t *testing.T) {
	tests := []struct {
		body, method, tool, client string
	}{
		{`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"create_issue"}}`, "tools/call", "create_issue", ""},
		{`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, "tools/list", "", ""},
		{`[{"jsonrpc":"2.0","method":"notifications/initialized"}]`, "notifications/initialized", "", ""},
		{`{"method":"initialize","params":{"clientInfo":{"name":"Claude Code","version":"ignore"}}}`, "initialize", "", "Claude Code"},
		{` [{"method":"initialize","params":{"clientInfo":{"name":"Codex"}}}] `, "initialize", "", "Codex"},
		{`{"method":"tools/call","params":{"name":"echo","clientInfo":{"name":"not initialize"}}}`, "tools/call", "echo", ""},
		{`{"method":"initialize","params":{"clientInfo":{"version":"no name"}}}`, "initialize", "", ""},
		{``, "", "", ""},
		{`[]`, "", "", ""},
		{`not json`, "", "", ""},
	}
	for _, tt := range tests {
		m, tool, client := Peek([]byte(tt.body))
		if m != tt.method || tool != tt.tool || client != tt.client {
			t.Errorf("Peek(%q) = %q, %q, %q; want %q, %q, %q", tt.body, m, tool, client, tt.method, tt.tool, tt.client)
		}
	}
}
