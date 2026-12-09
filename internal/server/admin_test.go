package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/zalando/go-keyring"
)

func adminCall(t *testing.T, h http.Handler, method, params string) map[string]any {
	t.Helper()
	var args map[string]any
	if err := json.Unmarshal([]byte(params), &args); err != nil {
		t.Fatal(err)
	}
	args["_meta"] = map[string]any{"io.modelcontextprotocol/protocolVersion": "2026-07-28", "io.modelcontextprotocol/clientInfo": map[string]any{"name": "admin-test", "version": "1"}, "io.modelcontextprotocol/clientCapabilities": map[string]any{"extensions": map[string]any{"io.modelcontextprotocol/skills": map[string]any{}}}}
	bodyBytes, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": args})
	body := string(bodyBytes)
	r := httptest.NewRequest("POST", "http://"+config.DefaultListen+"/v1/admin/mcp", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	r.Header.Set("MCP-Protocol-Version", "2026-07-28")
	r.Header.Set("MCP-Method", method)
	if method == "tools/call" {
		r.Header.Set("MCP-Name", args["name"].(string))
	}
	if method == "resources/read" {
		r.Header.Set("MCP-Name", args["uri"].(string))
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	var response map[string]any
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &response) != nil {
		t.Fatalf("%s: %d %s", method, w.Code, w.Body.String())
	}
	if response["error"] != nil {
		t.Fatalf("%s: %v", method, response)
	}
	return response["result"].(map[string]any)
}

func TestVersionedManagementRoutes(t *testing.T) {
	keyring.MockInit()
	cfg, path := credentialConfig(t, "https://example.com/mcp")
	h := New(path, cfg, fstest.MapFS{"index.html": {Data: []byte("UI")}}).Handler()
	for _, path := range []string{"/api/status", "/api/servers", "/api/login/work/x", "/api/reload", "/oauth/callback", "/v1/mcp/x"} {
		if w := credentialRequest(h, "GET", path, ""); w.Code != 404 {
			t.Errorf("removed %s = %d", path, w.Code)
		}
	}
	if w := credentialRequest(h, "GET", "/v1/status", ""); w.Code != 200 {
		t.Fatalf("status: %d %s", w.Code, w.Body)
	}
	for _, profile := range []string{"work", "home"} {
		if w := credentialRequest(h, "PUT", "/v1/profiles/"+profile, `{}`); w.Code != 204 {
			t.Fatalf("profile: %d %s", w.Code, w.Body)
		}
	}
	if w := credentialRequest(h, "PUT", "/v1/servers/new", `{"url":"https://example.com/mcp","profiles":["work","home"]}`); w.Code != 204 {
		t.Fatalf("set: %d %s", w.Code, w.Body)
	}
	if w := credentialRequest(h, "POST", "/v1/sign-out/home/new", ""); w.Code != 204 {
		t.Fatalf("sign-out: %d %s", w.Code, w.Body)
	}
	if w := credentialRequest(h, "DELETE", "/v1/servers/new", ""); w.Code != 204 {
		t.Fatalf("remove: %d %s", w.Code, w.Body)
	}
}

func TestAdminToolsAndSkill(t *testing.T) {
	keyring.MockInit()
	cfg, path := credentialConfig(t, "https://example.com/mcp")
	h := New(path, cfg, nil).Handler()
	result := adminCall(t, h, "tools/list", `{}`)
	tools := result["tools"].([]any)
	if len(tools) != 7 {
		t.Fatalf("tools = %v", tools)
	}
	expectedAnnotations := map[string]map[string]any{
		"status":        {"readOnlyHint": true, "idempotentHint": false},
		"set_server":    {"readOnlyHint": false, "idempotentHint": false, "destructiveHint": true},
		"remove_server": {"readOnlyHint": false, "idempotentHint": false, "destructiveHint": true},
		"sign_in":       {"readOnlyHint": false, "idempotentHint": false, "destructiveHint": false},
		"sign_out":      {"readOnlyHint": false, "idempotentHint": false, "destructiveHint": true},
		// Renaming changes endpoint names, so set_profile is destructive too.
		"set_profile":    {"readOnlyHint": false, "idempotentHint": false, "destructiveHint": true},
		"remove_profile": {"readOnlyHint": false, "idempotentHint": false, "destructiveHint": true},
	}
	names := map[string]bool{}
	for _, raw := range tools {
		tool := raw.(map[string]any)
		name := tool["name"].(string)
		names[name] = true
		if tool["inputSchema"] == nil {
			t.Errorf("%s has no schema", name)
		}
		annotations, _ := tool["annotations"].(map[string]any)
		if !reflect.DeepEqual(annotations, expectedAnnotations[name]) {
			t.Errorf("%s annotations = %v, want %v", name, annotations, expectedAnnotations[name])
		}
	}
	for _, name := range []string{"status", "set_server", "remove_server", "sign_in", "sign_out", "set_profile", "remove_profile"} {
		if !names[name] {
			t.Errorf("missing %s", name)
		}
	}
	disc := adminCall(t, h, "server/discover", `{}`)
	caps := disc["capabilities"].(map[string]any)
	if caps["extensions"].(map[string]any)["io.modelcontextprotocol/skills"] == nil {
		t.Fatal("missing Skills extension")
	}
	list := adminCall(t, h, "skills/list", `{}`)["skills"].([]any)
	if len(list) != 1 {
		t.Fatalf("skills = %v", list)
	}
	skill := list[0].(map[string]any)
	if skill["frontmatter"].(map[string]any)["name"] != "coatcheck" {
		t.Fatalf("skill = %v", skill)
	}
	read := adminCall(t, h, "resources/read", `{"uri":"skill://coatcheck/SKILL.md"}`)
	text := read["contents"].([]any)[0].(map[string]any)["text"].(string)
	for name := range names {
		if !strings.Contains(text, name) {
			t.Errorf("skill omits %s", name)
		}
	}
}
