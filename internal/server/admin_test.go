package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"slices"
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

func TestManagementTools(t *testing.T) {
	keyring.MockInit()
	cfg, path := credentialConfig(t, "https://example.com/mcp")
	h := New(path, cfg, fstest.MapFS{"index.html": {Data: []byte("UI")}}).Handler()
	for _, path := range []string{"/v1/mcp/x"} {
		if w := credentialRequest(h, "GET", path, ""); w.Code != 404 {
			t.Errorf("removed %s = %d", path, w.Code)
		}
	}
	readStatus(t, h)
	for _, profile := range []string{"work", "home"} {
		mustTool(t, h, "set_profile", `{"name":"`+profile+`"}`)
	}
	mustTool(t, h, "set_server", `{"name":"new","url":"https://example.com/mcp","profiles":["home"]}`)
	mustTool(t, h, "link", `{"server":"new","profile":"work"}`)
	mustTool(t, h, "link", `{"server":"new","profile":"home","unlink":true}`)
	if got := readStatus(t, h).Servers; len(got) != 2 || got[0].Name != "new" || len(got[0].Profiles) != 1 {
		t.Fatalf("after link and unlink: %+v", got)
	}
	if _, err := callTool(h, "set_server", `{"name":"new","url":"https://example.com/other"}`); err == nil {
		t.Fatal("adding over an existing name changed it")
	}
	for _, want := range []string{"new-2", "new-3"} {
		var copied ServerStatus
		json.Unmarshal(mustTool(t, h, "duplicate_server", `{"server":"new"}`), &copied)
		if copied.Name != want || copied.URL != "https://example.com/mcp" || len(copied.Profiles) != 1 || copied.SignedIn {
			t.Fatalf("duplicate = %+v, want %s in work, signed out", copied, want)
		}
	}
	var exported ExportResult
	json.Unmarshal(mustTool(t, h, "export", `{"profiles":["x"]}`), &exported)
	if len(exported.MCPServers) != 1 || exported.MCPServers["work"].Type != "http" {
		t.Fatalf("export of x = %+v", exported)
	}
	mustTool(t, h, "sign_out", `{"server":"new"}`)
	mustTool(t, h, "remove_server", `{"server":"new"}`)
}

// Export lists its entries as status lists names, numbers by value; the
// JSON object alone could not carry that order.
func TestExportOrder(t *testing.T) {
	keyring.MockInit()
	cfg, path := credentialConfig(t, "https://example.com/mcp")
	h := New(path, cfg, nil).Handler()
	for _, name := range []string{"svc-10", "beta", "svc-2", "alpha"} {
		mustTool(t, h, "set_server", `{"name":"`+name+`","url":"https://`+name+`.example.com/mcp"}`)
	}
	var exported ExportResult
	json.Unmarshal(mustTool(t, h, "export", `{}`), &exported)
	want := []string{"alpha", "beta", "svc-2", "svc-10", "work"}
	if !slices.Equal(exported.Order, want) || len(exported.MCPServers) != len(want) {
		t.Fatalf("export = %+v, want order %v", exported, want)
	}
	json.Unmarshal(mustTool(t, h, "export", `{"profiles":["x"]}`), &exported)
	if !slices.Equal(exported.Order, []string{"work"}) {
		t.Fatalf("export of x = %+v", exported)
	}
}

func TestAdminToolsAndSkill(t *testing.T) {
	keyring.MockInit()
	cfg, path := credentialConfig(t, "https://example.com/mcp")
	h := New(path, cfg, nil).Handler()
	result := adminCall(t, h, "tools/list", `{}`)
	tools := result["tools"].([]any)
	if len(tools) != 11 {
		t.Fatalf("tools = %v", tools)
	}
	expectedAnnotations := map[string]map[string]any{
		"status":        {"readOnlyHint": true, "idempotentHint": false},
		"set_server":    {"readOnlyHint": false, "idempotentHint": false, "destructiveHint": true},
		"remove_server": {"readOnlyHint": false, "idempotentHint": false, "destructiveHint": true},
		"sign_in":       {"readOnlyHint": false, "idempotentHint": false, "destructiveHint": false},
		"sign_out":      {"readOnlyHint": false, "idempotentHint": false, "destructiveHint": true},
		// Renaming changes endpoint names, so set_profile is destructive too.
		"set_profile":      {"readOnlyHint": false, "idempotentHint": false, "destructiveHint": true},
		"remove_profile":   {"readOnlyHint": false, "idempotentHint": false, "destructiveHint": true},
		"duplicate_server": {"readOnlyHint": false, "idempotentHint": false, "destructiveHint": false},
		"link":             {"readOnlyHint": false, "idempotentHint": false, "destructiveHint": false},
		"export":           {"readOnlyHint": true, "idempotentHint": false},
		"set_settings":     {"readOnlyHint": false, "idempotentHint": false, "destructiveHint": true},
	}
	names := map[string]bool{}
	for _, raw := range tools {
		tool := raw.(map[string]any)
		name := tool["name"].(string)
		names[name] = true
		schema, _ := tool["inputSchema"].(map[string]any)
		if schema == nil || schema["additionalProperties"] == nil {
			t.Errorf("%s schema = %v", name, schema)
		}
		properties, _ := schema["properties"].(map[string]any)
		for property, raw := range properties {
			description, _ := raw.(map[string]any)["description"].(string)
			if description == "" {
				t.Errorf("%s.%s has no description", name, property)
			}
			// Agents send JSON: a flag's wording doesn't apply.
			if strings.Contains(description, "Repeat") {
				t.Errorf("%s.%s = %q, written for the command line", name, property, description)
			}
		}
		if name == "set_server" && !strings.HasSuffix(properties["server"].(map[string]any)["description"].(string), "Leave it out to add one.") {
			t.Errorf("set_server.server = %v, want how to add", properties["server"])
		}
		annotations, _ := tool["annotations"].(map[string]any)
		if !reflect.DeepEqual(annotations, expectedAnnotations[name]) {
			t.Errorf("%s annotations = %v, want %v", name, annotations, expectedAnnotations[name])
		}
	}
	for name := range expectedAnnotations {
		if !names[name] {
			t.Errorf("missing %s", name)
		}
	}
	disc := adminCall(t, h, "server/discover", `{}`)
	caps := disc["capabilities"].(map[string]any)
	if caps["extensions"].(map[string]any)["io.modelcontextprotocol/skills"] == nil {
		t.Fatal("missing Skills extension")
	}
	r := httptest.NewRequest("POST", "http://"+config.DefaultListen+"/v1/admin/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if want := `"serverInfo":{"name":"coatcheck","version":"` + Version + `"}`; !strings.Contains(w.Body.String(), want) {
		t.Errorf("initialize = %s, want %s", w.Body, want)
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

// Clients see the constraints in the schema, and the server holds calls to them.
func TestInputSchemaConstraints(t *testing.T) {
	keyring.MockInit()
	cfg, path := credentialConfig(t, "https://example.com/mcp")
	h := New(path, cfg, nil).Handler()
	schemas := map[string]map[string]any{}
	for _, raw := range adminCall(t, h, "tools/list", `{}`)["tools"].([]any) {
		tool := raw.(map[string]any)
		schemas[tool["name"].(string)], _ = tool["inputSchema"].(map[string]any)["properties"].(map[string]any)
	}
	property := func(tool, name, key string) any { return schemas[tool][name].(map[string]any)[key] }
	if property("set_server", "url", "format") != "uri" || property("set_server", "name", "pattern") != "^[a-z0-9][a-z0-9-]*$" || property("set_server", "dir", "pattern") != "^(/|~$|~/)" {
		t.Errorf("set_server = %v", schemas["set_server"])
	}
	for _, tool := range []string{"set_server", "set_profile"} {
		if property(tool, "icon", "maxLength") != 64.0 {
			t.Errorf("%s icon = %v", tool, schemas[tool]["icon"])
		}
		icon := regexp.MustCompile(property(tool, "icon", "pattern").(string))
		for value, ok := range map[string]bool{"🏡": true, "auto": true, "": true, "a\tb": false, "a\u2028b": false, "\u0085": false} {
			if icon.MatchString(value) != ok {
				t.Errorf("%s icon pattern on %q = %v", tool, value, !ok)
			}
		}
	}
	for _, args := range []string{`{"name":"Bad","url":"https://example.com/mcp"}`, `{"name":"ok","dir":"relative/path"}`, `{"name":"ok","url":"ftp://example.com"}`} {
		if _, err := callTool(h, "set_server", args); err == nil {
			t.Errorf("set_server %s succeeded", args)
		}
	}
}
