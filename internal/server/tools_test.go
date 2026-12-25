package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/zalando/go-keyring"
)

// callTool calls an admin tool on h with args as JSON. It returns the structured
// result, or the tool's error as text.
func callTool(h http.Handler, name, args string) (json.RawMessage, error) {
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + name + `","arguments":` + args + `}}`
	r := httptest.NewRequest("POST", "http://"+config.DefaultListen+"/v1/admin/mcp", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	var response struct {
		Error  *struct{ Message string }
		Result struct {
			IsError           bool
			Content           []struct{ Text string }
			StructuredContent json.RawMessage
		}
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &response) != nil {
		return nil, fmt.Errorf("%s: HTTP %d %s", name, w.Code, w.Body)
	}
	if response.Error != nil {
		return nil, errors.New(response.Error.Message)
	}
	if response.Result.IsError {
		return response.Result.StructuredContent, errors.New(response.Result.Content[0].Text)
	}
	return response.Result.StructuredContent, nil
}

// mustTool calls an admin tool and fails the test on an error.
func mustTool(t *testing.T, h http.Handler, name, args string) json.RawMessage {
	t.Helper()
	out, err := callTool(h, name, args)
	if err != nil {
		t.Fatalf("%s %s: %v", name, args, err)
	}
	return out
}

// readStatus reads the status tool.
func readStatus(t *testing.T, h http.Handler) Status {
	t.Helper()
	var st Status
	if err := json.Unmarshal(mustTool(t, h, "status", `{}`), &st); err != nil {
		t.Fatal(err)
	}
	return st
}

// set_settings writes listen into the config file; the daemon keeps its
// address and status reports the new one as waiting for a restart.
func TestSetSettings(t *testing.T) {
	keyring.MockInit()
	cfg, path := credentialConfig(t, "https://example.com/mcp")
	h := New(path, cfg, nil).Handler()
	for _, bad := range []string{`{"listen":"0.0.0.0"}`, `{"listen":"example.com:7777"}`, `{"listen":"127.0.0.1:0"}`, `{"listen":7777}`, `{"port":"1"}`} {
		if _, err := callTool(h, "set_settings", bad); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	if out := mustTool(t, h, "set_settings", `{"listen":"0.0.0.0:7777"}`); string(out) != `{"message":"saved","result":"saved"}` {
		t.Fatalf("set_settings = %s", out)
	}
	if raw, _ := os.ReadFile(path); !strings.Contains(string(raw), "listen = \"0.0.0.0:7777\"") {
		t.Fatalf("config.toml:\n%s", raw)
	}
	st := readStatus(t, h)
	if st.Listen != config.DefaultListen || st.Restart != "0.0.0.0:7777" {
		t.Fatalf("status listen %q, restart %q", st.Listen, st.Restart)
	}
	mustTool(t, h, "set_settings", `{"listen":"`+config.DefaultListen+`"}`)
	if st := readStatus(t, h); st.Restart != "" {
		t.Fatalf("restart %q after setting the running address back", st.Restart)
	}
	mustTool(t, h, "set_settings", `{"listen":"0.0.0.0:7777"}`)
	mustTool(t, h, "set_settings", `{"listen":""}`) // empty is the default
	if st := readStatus(t, h); st.Restart != "" {
		t.Fatalf("restart %q after clearing listen", st.Restart)
	}
}

// status gives the admin MCP's URL as this machine reaches it.
func TestStatusAdminURL(t *testing.T) {
	keyring.MockInit()
	for listen, want := range map[string]string{"0.0.0.0:7777": "http://127.0.0.1:7777/v1/admin/mcp", "[::]:7777": "http://127.0.0.1:7777/v1/admin/mcp", "[::1]:7777": "http://[::1]:7777/v1/admin/mcp"} {
		cfg, path := credentialConfig(t, "https://example.com/mcp")
		cfg.Listen = listen
		if got := readStatus(t, New(path, cfg, nil).Handler()).Admin; got != want {
			t.Errorf("listen %s: admin %q, want %q", listen, got, want)
		}
	}
}
