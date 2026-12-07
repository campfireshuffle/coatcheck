package activity

import "testing"

func TestPeek(t *testing.T) {
	tests := []struct {
		body, method, tool string
	}{
		{`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"create_issue"}}`, "tools/call", "create_issue"},
		{`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, "tools/list", ""},
		{`[{"jsonrpc":"2.0","method":"notifications/initialized"}]`, "notifications/initialized", ""},
		{``, "", ""},
		{`not json`, "", ""},
	}
	for _, tt := range tests {
		m, tool := Peek([]byte(tt.body))
		if m != tt.method || tool != tt.tool {
			t.Errorf("Peek(%q) = %q, %q; want %q, %q", tt.body, m, tool, tt.method, tt.tool)
		}
	}
}
