package server

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/zalando/go-keyring"
)

func TestStatusShape(t *testing.T) {
	keyring.MockInit()
	path := filepath.Join(t.TempDir(), "config.toml")
	body := "[[profiles]]\nid = '" + workID + "'\nname = 'work'\nservers = ['" + alphaID + "']\n" +
		"[[servers]]\nid = '" + alphaID + "'\nname = 'alpha'\nurl = 'https://mcp.example.com/mcp'\n"
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	h := New(path, cfg, nil).Handler()
	status := readStatus(t, h)
	if len(status.Servers) != 1 || status.Servers[0].Name != "alpha" || !slices.Equal(status.Servers[0].Profiles, []string{workID}) ||
		status.Servers[0].Endpoint != "http://"+cfg.Listen+"/v1/mcp/alpha-00000000b001" {
		t.Fatalf("status: %+v", status)
	}
	for _, name := range []string{"sign_out", "remove_server", "sign_in", "duplicate_server"} {
		if _, err := callTool(h, name, `{"server":"missing"}`); err == nil || err.Error() != `no server "missing"` {
			t.Fatalf("%s of an unknown server: %v", name, err)
		}
	}
}

func TestStatusSortsNumbersByValue(t *testing.T) {
	keyring.MockInit()
	path := filepath.Join(t.TempDir(), "config.toml")
	s, _ := watched(t, path) // first run: no file yet
	h := s.Handler()
	for _, name := range []string{"svc-10", "svc-2", "svc-3"} {
		mustTool(t, h, "set_profile", `{"name":"`+name+`"}`)
		mustTool(t, h, "set_server", `{"name":"`+name+`","url":"https://mcp.example.com/mcp"}`)
	}
	status := readStatus(t, h)
	want := []string{"svc-2", "svc-3", "svc-10"}
	var profiles, servers []string
	for i := range want {
		profiles, servers = append(profiles, status.Profiles[i].Name), append(servers, status.Servers[i].Name)
	}
	if !slices.Equal(profiles, want) || !slices.Equal(servers, want) {
		t.Errorf("profiles %v and servers %v, want both in order %v", profiles, servers, want)
	}
}

func TestServerMutations(t *testing.T) {
	keyring.MockInit()
	path := filepath.Join(t.TempDir(), "config.toml")
	s, _ := watched(t, path) // first run: no file yet
	h := s.Handler()
	mustTool(t, h, "set_profile", `{"name":"work"}`)
	mustTool(t, h, "set_server", `{"name":"alpha","url":"https://mcp.example.com/mcp","profiles":["work"]}`)
	mustTool(t, h, "set_server", `{"name":"beta","url":"https://mcp.example.com/mcp"}`)
	cfg, _ := config.Load(path)
	alpha, beta := cfg.Server("alpha").ID, cfg.Server("beta").ID
	signIn(t, path, alpha, "https://mcp.example.com")
	signIn(t, path, beta, "https://mcp.example.com")
	mustTool(t, h, "remove_server", `{"server":"alpha"}`)
	cfg, err := config.Load(path)
	if err != nil || cfg.Server("alpha") != nil || cfg.Server("beta") == nil || len(cfg.Profile("work").Servers) != 0 {
		t.Fatalf("remove: %+v %v", cfg.Servers, err)
	}
	if !signedIn(t, path, beta) {
		t.Fatal("another server's sign-in deleted")
	}
	if signedIn(t, path, alpha) {
		t.Fatal("removed server's sign-in retained")
	}
}

// The admin MCP refuses other hosts and origins, and browser calls without its header.
func TestRequestGuards(t *testing.T) {
	h := New("", &config.Config{Listen: config.DefaultListen}, nil).Handler()
	for _, tc := range []struct {
		host, origin, header string
		want                 int
	}{
		{config.DefaultListen, "", "", 200},
		{config.DefaultListen, "http://" + config.DefaultListen, "1", 200},
		{config.DefaultListen, "http://" + config.DefaultListen, "", 403},
		{"evil.example:7777", "", "1", 403},
		{config.DefaultListen, "https://evil.example", "1", 403},
	} {
		r := httptest.NewRequest("POST", "http://"+config.DefaultListen+"/v1/admin/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"status","arguments":{}}}`))
		r.Host = tc.host
		r.Header.Set("Origin", tc.origin)
		r.Header.Set(BrowserHeader, tc.header)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Fatalf("%+v: %d %s", tc, w.Code, w.Body.String())
		}
	}
	// Without the header a browser may still initialize, but not call a tool.
	for body, want := range map[string]int{
		`{"jsonrpc":"2.0","id":1,"method":"ping"}`:                                                 200,
		`[{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"status"}}]`:              403,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"status","arguments":{}}}`: 403,
		`not json`: 403,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","METHOD":"ping","params":{"name":"status","arguments":{}}}`: 403,
		`{"jsonrpc":"2.0","id":1,"method":"ping"} {"jsonrpc":"2.0","id":2,"method":"tools/call"}`:                  403,
	} {
		r := httptest.NewRequest("POST", "http://"+config.DefaultListen+"/v1/admin/mcp", strings.NewReader(body))
		r.Header.Set("Origin", "http://"+config.DefaultListen)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Errorf("%s from a browser without the header = %d, want %d", body, w.Code, want)
		}
	}
	for _, path := range []string{"/v1/status", "/v1/servers/x", "/v1/profiles/x", "/v1/sign-in/x", "/v1/reload", "/v1/activity", "/v1/settings"} {
		for _, method := range []string{"GET", "PUT", "POST", "DELETE"} {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(method, "http://"+config.DefaultListen+path, nil))
			if w.Code != 404 {
				t.Errorf("%s %s = %d, want 404", method, path, w.Code)
			}
		}
	}
}

func TestRejectProfilesFirstConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("[profiles.work.servers.linear]\nurl = 'https://mcp.linear.app/mcp'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err := config.Load(path)
	if err == nil || !strings.Contains(err.Error(), "[[servers]]") || strings.Contains(err.Error(), "\n") {
		t.Fatalf("want one-line new-shape error, got %v", err)
	}
}
