package server

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/campfireshuffle/coatcheck/internal/auth"
	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/zalando/go-keyring"
)

// mcpUpstream answers every request as an MCP server that needs no sign-in,
// until it is told to fail with a status.
func mcpUpstream(t *testing.T, status *atomic.Int32) *httptest.Server {
	t.Helper()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if code := int(status.Load()); code != 0 {
			w.WriteHeader(code)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"jsonrpc":"2.0","id":0,"result":{}}`))
	}))
	t.Cleanup(upstream.Close)
	return upstream
}

// settle waits for the upstream checks running now.
func settle(s *Server) {
	for {
		s.mu.RLock()
		var running chan struct{}
		for _, done := range s.checking {
			running = done
		}
		s.mu.RUnlock()
		if running == nil {
			return
		}
		<-running
	}
}

func membershipOf(t *testing.T, s *Server) profileView {
	t.Helper()
	for _, srv := range s.statusData().Servers {
		for _, m := range srv.Profiles {
			if m.ID == xID {
				return m
			}
		}
	}
	t.Fatal("membership missing")
	return profileView{}
}

func TestReadyWithoutSignIn(t *testing.T) {
	keyring.MockInit()
	upstream := mcpUpstream(t, new(atomic.Int32))
	cfg, path := credentialConfig(t, upstream.URL+"/mcp")
	for range 2 { // the second start is a restart
		loaded, err := config.Load(path)
		if err != nil {
			t.Fatal(err)
		}
		s := New(path, loaded, nil)
		s.CheckUpstreams()
		settle(s)
		if got := membershipOf(t, s); !got.Available || got.SignedIn || got.Unavailable != "" {
			t.Fatalf("membership = %+v, want ready", got)
		}
	}
	s := New(path, cfg, nil)
	if w := credentialRequest(s.Handler(), "POST", "/v1/sign-in/x/work", ""); w.Code != 200 || !strings.Contains(w.Body.String(), "no sign-in needed") {
		t.Fatal(w.Code, w.Body.String())
	}
	if got := membershipOf(t, s); !got.Available {
		t.Fatalf("membership = %+v, want ready", got)
	}
}

// Adding or retargeting a server checks the new upstream before it answers.
func TestAddChecksUpstream(t *testing.T) {
	keyring.MockInit()
	broken := new(atomic.Int32)
	broken.Store(404)
	missing := mcpUpstream(t, broken)
	open := mcpUpstream(t, new(atomic.Int32))
	oauth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="http://`+r.Host+`/m"`)
		w.WriteHeader(401)
	}))
	defer oauth.Close()
	cfg, path := credentialConfig(t, "https://example.com/mcp")
	s := New(path, cfg, nil)
	h := s.Handler()
	for _, tc := range []struct {
		url         string
		ready       bool
		unavailable string
	}{
		{missing.URL + "/mcp", false, "server returned 404"},
		{open.URL + "/mcp", true, ""},
		{oauth.URL + "/mcp", false, ""},
		{open.URL + "/mcp", true, ""},
	} {
		if w := credentialRequest(h, "PUT", "/v1/servers/work", `{"url":"`+tc.url+`","profiles":["x"]}`); w.Code != 204 {
			t.Fatal(w.Code, w.Body.String())
		}
		if got := membershipOf(t, s); got.Available != tc.ready || got.Unavailable != tc.unavailable || got.SignedIn {
			t.Fatalf("%s: membership = %+v", tc.url, got)
		}
	}
}

// Only an upstream that answers as MCP needs no sign-in.
func TestSignInToBrokenUpstream(t *testing.T) {
	for _, tc := range []struct {
		name, cause, detail string
		status              int32
	}{
		{"missing", "server returned 404", "", 404},
		{"broken", "server returned 500", "", 500},
		{"unreachable", "server unreachable", "connection refused", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			keyring.MockInit()
			status := new(atomic.Int32)
			status.Store(tc.status)
			upstream := mcpUpstream(t, status)
			if tc.status == 0 {
				upstream.Close()
			}
			cfg, path := credentialConfig(t, upstream.URL+"/mcp")
			s := New(path, cfg, nil)
			var logs bytes.Buffer
			previous := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
			defer slog.SetDefault(previous)
			w := credentialRequest(s.Handler(), "POST", "/v1/sign-in/x/work", "")
			var failed auth.Error
			if w.Code != 502 || w.Header().Get("Content-Type") != "application/json" || json.Unmarshal(w.Body.Bytes(), &failed) != nil ||
				failed.Cause != tc.cause || !strings.Contains(failed.Detail, tc.detail) {
				t.Fatalf("sign-in = %d %q", w.Code, w.Body.String())
			}
			if !strings.Contains(logs.String(), tc.cause) || !strings.Contains(logs.String(), tc.detail) {
				t.Fatalf("log = %s", &logs)
			}
			if got := membershipOf(t, s); got.Available || got.SignInError == nil || *got.SignInError != failed {
				t.Fatalf("membership = %+v, want not ready, with the failure", got)
			}
		})
	}
}

// A failed sign-in shows on its row until the next sign-in, a sign-out, or
// a change to the server's URL.
func TestSignInFailureLifetime(t *testing.T) {
	keyring.MockInit()
	status := new(atomic.Int32)
	status.Store(404)
	upstream := mcpUpstream(t, status)
	cfg, path := credentialConfig(t, upstream.URL+"/mcp")
	s := New(path, cfg, nil)
	h := s.Handler()
	failed := func() bool { return membershipOf(t, s).SignInError != nil }
	signIn := func() { credentialRequest(h, "POST", "/v1/sign-in/x/work", "") }
	signIn()
	if !failed() {
		t.Fatal("failure not shown")
	}
	credentialRequest(h, "POST", "/v1/sign-out/x/work", "")
	if failed() {
		t.Fatal("sign-out kept the failure")
	}
	signIn()
	status.Store(0)
	if w := credentialRequest(h, "POST", "/v1/sign-in/x/work", ""); w.Code != 200 || failed() {
		t.Fatalf("sign-in = %d, failure shown %v", w.Code, failed())
	}
	status.Store(404)
	signIn()
	if w := credentialRequest(h, "PUT", "/v1/servers/work", `{"url":"`+upstream.URL+`/other","profiles":["x"]}`); w.Code/100 != 2 {
		t.Fatalf("retarget = %d %s", w.Code, w.Body)
	}
	if failed() || len(s.failed) != 0 {
		t.Fatalf("a new URL kept the failure: %v", s.failed)
	}
}

// Reading the status checks unavailable upstreams again.
func TestStatusRechecksUnavailableUpstream(t *testing.T) {
	keyring.MockInit()
	status := new(atomic.Int32)
	status.Store(500)
	upstream := mcpUpstream(t, status)
	cfg, path := credentialConfig(t, upstream.URL+"/mcp")
	s := New(path, cfg, nil)
	s.CheckUpstreams()
	settle(s)
	if got := membershipOf(t, s); got.Unavailable != "server returned 500" {
		t.Fatalf("membership = %+v", got)
	}
	status.Store(0)
	s.statusData()
	settle(s)
	if got := membershipOf(t, s); !got.Available || got.Unavailable != "" {
		t.Fatalf("membership = %+v, want ready", got)
	}
}

// A check that ends after its URL left the config is dropped.
func TestCheckOfRemovedUpstreamIsDropped(t *testing.T) {
	keyring.MockInit()
	started, release := make(chan struct{}), make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow" {
			close(started)
			<-release
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"jsonrpc":"2.0","id":0,"result":{}}`))
	}))
	defer upstream.Close()
	cfg, path := credentialConfig(t, upstream.URL+"/slow")
	s := New(path, cfg, nil)
	s.CheckUpstreams()
	<-started
	if err := s.setServer(setServerInput{Server: "work", URL: upstream.URL + "/other", Profiles: []string{"x"}}); err != nil {
		t.Fatal(err)
	}
	close(release)
	settle(s)
	s.mu.RLock()
	_, kept := s.upstreams[upstream.URL+"/slow"]
	s.mu.RUnlock()
	if kept {
		t.Fatal("kept the check of a removed upstream")
	}
}

// Retargeting a server forgets the old URL's check.
func TestRetargetForgetsCheck(t *testing.T) {
	keyring.MockInit()
	upstream := mcpUpstream(t, new(atomic.Int32))
	cfg, path := credentialConfig(t, upstream.URL+"/mcp")
	s := New(path, cfg, nil)
	s.CheckUpstreams()
	settle(s)
	if err := s.setServer(setServerInput{Server: "work", URL: upstream.URL + "/other", Profiles: []string{"x"}}); err != nil {
		t.Fatal(err)
	}
	s.mu.RLock()
	_, kept := s.upstreams[upstream.URL+"/mcp"]
	s.mu.RUnlock()
	if kept {
		t.Fatal("kept the check of a removed upstream")
	}
}

func TestSignInCanceledCause(t *testing.T) {
	keyring.MockInit()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer upstream.Close()
	cfg, path := credentialConfig(t, upstream.URL)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := New(path, cfg, nil).signIn(ctx, targetInput{Server: "work", Profile: "x"})
	if err == nil || err.Error() != "sign-in failed: canceled" {
		t.Fatalf("cause = %v", err)
	}
}
