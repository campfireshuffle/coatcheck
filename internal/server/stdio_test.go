package server

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/stdio"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/zalando/go-keyring"
)

// The test binary serves as a stdio server when TEST_CHILD is set.
func TestMain(m *testing.M) {
	if os.Getenv("TEST_CHILD") != "" {
		server := mcp.NewServer(&mcp.Implementation{Name: "child", Version: "1"}, nil)
		server.AddTool(&mcp.Tool{Name: "pid", InputSchema: json.RawMessage(`{"type":"object"}`)},
			func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				return &mcp.CallToolResult{StructuredContent: map[string]int{"pid": os.Getpid()}}, nil
			})
		server.Run(context.Background(), &mcp.StdioTransport{})
		os.Exit(0)
	}
	// No test reaches the network: every name but localhost fails to resolve,
	// at once, for every transport.
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("tests are offline")
	}}
	// No test reaches the real browser: a sign-in that gets as far as opening
	// one finds an open that fails.
	folder, err := os.MkdirTemp("", "coatcheck-no-open-")
	if err == nil {
		err = os.WriteFile(filepath.Join(folder, "open"), []byte("#!/bin/sh\nexit 1\n"), 0o700)
	}
	if err != nil {
		panic(err)
	}
	os.Setenv("PATH", folder+":"+os.Getenv("PATH"))
	code := m.Run()
	os.RemoveAll(folder)
	os.Exit(code)
}

func TestOffline(t *testing.T) {
	if addrs, err := net.LookupHost("example.com"); err == nil || !strings.Contains(err.Error(), "tests are offline") {
		t.Fatalf("example.com = %v, %v", addrs, err)
	}
	if _, err := net.LookupHost("localhost"); err != nil {
		t.Fatal(err)
	}
}

func stdioServer(t *testing.T) (*Server, string) {
	t.Helper()
	keyring.MockInit()
	shellEnv, wait := stdio.ShellEnv, checkWait
	stdio.ShellEnv = func() []string { return []string{"PATH=/usr/bin:/bin"} }
	checkWait = time.Minute
	cfg, path := credentialConfig(t, "https://example.com/mcp")
	s := New(path, cfg, nil)
	t.Cleanup(func() {
		s.Close(context.Background())
		stdio.ShellEnv, checkWait = shellEnv, wait
	})
	self, _ := filepath.Abs(os.Args[0])
	return s, "'" + self + "' -test.run=none"
}

const initBody = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`

func TestStdioServer(t *testing.T) {
	s, command := stdioServer(t)
	h := s.Handler()
	var view ServerStatus
	json.Unmarshal(mustTool(t, h, "set_server", `{"name":"local","command":"`+command+`","env":{"TEST_CHILD":"1"}}`), &view)
	if view.Transport != "stdio" || !view.Available || view.Checking || view.Unavailable != "" || view.Command != command {
		t.Fatalf("added: %+v", view)
	}
	path := strings.TrimPrefix(view.Endpoint, "http://"+config.DefaultListen)
	init := credentialRequest(h, "POST", path, initBody)
	session := init.Header().Get("Mcp-Session-Id")
	if init.Code != 200 || session == "" || !strings.Contains(init.Body.String(), `"serverInfo":{"name":"child"`) {
		t.Fatalf("initialize: %d %s", init.Code, init.Body)
	}
	if w := credentialRequest(h, "POST", path, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`); w.Code != 400 {
		t.Fatalf("no session: %d %s", w.Code, w.Body)
	}

	var exported ExportResult
	json.Unmarshal(mustTool(t, h, "export", `{}`), &exported)
	if got := exported.MCPServers["local"]; got != (ExportEntry{"http", view.Endpoint}) {
		t.Fatalf("export: %+v", got)
	}
	transports := map[string]string{}
	for _, srv := range readStatus(t, h).Servers {
		transports[srv.Name] = srv.Transport
	}
	if transports["local"] != "stdio" || transports["work"] != "http" {
		t.Fatalf("transports %v", transports)
	}
	if out := mustTool(t, h, "sign_in", `{"server":"local"}`); !strings.Contains(string(out), "no sign-in needed") {
		t.Fatalf("sign_in: %s", out)
	}

	// A rename keeps the session; a new env ends it.
	mustTool(t, h, "set_server", `{"server":"local","name":"renamed"}`)
	if w := sessionRequest(h, path, session); w != 202 {
		t.Fatalf("after a rename: %d", w)
	}
	mustTool(t, h, "set_server", `{"server":"renamed","env":{"TEST_CHILD":"1","MORE":"1"}}`)
	if w := sessionRequest(h, path, session); w != 404 {
		t.Fatalf("after an env change: %d", w)
	}
	session = credentialRequest(h, "POST", path, initBody).Header().Get("Mcp-Session-Id")
	if err := s.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if w := sessionRequest(h, path, session); w != 404 {
		t.Fatalf("after Close: %d", w)
	}
	raw, _ := os.ReadFile(s.configPath)
	if !strings.Contains(string(raw), "[servers.env]\n    MORE = \"1\"\n    TEST_CHILD = \"1\"\n") {
		t.Fatalf("config file:\n%s", raw)
	}
}

// sessionRequest sends a notification in session and returns the status.
func sessionRequest(h http.Handler, path, session string) int {
	r := httptest.NewRequest("POST", "http://"+config.DefaultListen+path, strings.NewReader(`{"jsonrpc":"2.0","method":"notifications/initialized"}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	r.Header.Set("Mcp-Session-Id", session)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Code
}

// Adding a command that can't start, or one that exits, says why.
func TestStdioCheckReportsBadCommand(t *testing.T) {
	s, _ := stdioServer(t)
	for command, want := range map[string]string{
		"no-such-command --flag":                     "command not found: no-such-command",
		"sh -c 'sleep 1; echo no token >&2; exit 1'": "exit status 1: no token",
	} {
		var view ServerStatus
		json.Unmarshal(mustTool(t, s.Handler(), "set_server", `{"name":"local","command":"`+command+`"}`), &view)
		if view.Available || view.Checking || view.Unavailable != want {
			t.Fatalf("%s: %+v", command, view)
		}
		mustTool(t, s.Handler(), "remove_server", `{"server":"local"}`)
	}
	_, err := callTool(s.Handler(), "set_server", `{"name":"local","command":"npx pkg | tee log"}`)
	if err == nil || err.Error() != "unquoted |: run it with sh -c '…'" {
		t.Fatalf("a pipe: %v", err)
	}
}

// A command still being checked is not ready yet.
func TestStdioCheckingIsNotAvailable(t *testing.T) {
	s, _ := stdioServer(t)
	checkWait = 0
	var view ServerStatus
	json.Unmarshal(mustTool(t, s.Handler(), "set_server", `{"name":"slow","command":"sleep 60"}`), &view)
	if !view.Checking || view.Available || view.Unavailable != "" {
		t.Fatalf("checking: %+v", view)
	}
	for _, srv := range readStatus(t, s.Handler()).Servers {
		if srv.Name == "slow" && (!srv.Checking || srv.Available) {
			t.Fatalf("status: %+v", srv)
		}
	}
}

// An add whose check is cut short by shutdown answers with the stopping
// reason, not a Go-internal one.
func TestStdioAddAtStop(t *testing.T) {
	s, _ := stdioServer(t)
	fifo := filepath.Join(t.TempDir(), "started")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	answer := make(chan json.RawMessage, 1)
	go func() {
		out, err := callTool(s.Handler(), "set_server", `{"name":"slow","command":"sh -c 'echo > `+fifo+`; exec sleep 60'"}`)
		if err != nil {
			out, _ = json.Marshal(ServerStatus{Unavailable: "call failed: " + err.Error()})
		}
		answer <- out
	}()
	if _, err := os.ReadFile(fifo); err != nil { // the check's child runs
		t.Fatal(err)
	}
	s.Stop()
	var view ServerStatus
	json.Unmarshal(<-answer, &view)
	if view.Available || view.Checking || view.Unavailable != stdio.ErrStopping.Error() {
		t.Fatalf("answer: %+v", view)
	}
}

// An empty env clears the server's variables.
func TestStdioEnvCleared(t *testing.T) {
	s, _ := stdioServer(t)
	mustTool(t, s.Handler(), "set_server", `{"name":"local","command":"no-such-command","env":{"A":"1"}}`)
	var view ServerStatus
	json.Unmarshal(mustTool(t, s.Handler(), "set_server", `{"server":"local","env":{}}`), &view)
	if len(view.Env) != 0 {
		t.Fatalf("env: %+v", view.Env)
	}
}

// A copy of a stdio server answers once its own check ends, as an add does.
func TestStdioDuplicateWaitsForCheck(t *testing.T) {
	s, _ := stdioServer(t)
	mustTool(t, s.Handler(), "set_server", `{"name":"local","command":"sh -c 'sleep 0.2; exit 3'"}`)
	var view ServerStatus
	json.Unmarshal(mustTool(t, s.Handler(), "duplicate_server", `{"server":"local"}`), &view)
	if view.Checking || view.Unavailable != "exit status 3" {
		t.Fatalf("copy: %+v", view)
	}
}
