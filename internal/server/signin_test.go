package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/campfireshuffle/coatcheck/internal/auth"
	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/vault"
	"github.com/zalando/go-keyring"
	"golang.org/x/oauth2"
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

func workServer(t *testing.T, s *Server) ServerStatus {
	t.Helper()
	for _, srv := range s.statusData().Servers {
		if srv.Name == "work" {
			return srv
		}
	}
	t.Fatal("server missing")
	return ServerStatus{}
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
		if got := workServer(t, s); !got.Available || got.SignedIn || got.Unavailable != "" {
			t.Fatalf("server = %+v, want ready", got)
		}
	}
	s := New(path, cfg, nil)
	if out := mustTool(t, s.Handler(), "sign_in", `{"server":"work"}`); !strings.Contains(string(out), "no sign-in needed") {
		t.Fatal(string(out))
	}
	if got := workServer(t, s); !got.Available {
		t.Fatalf("server = %+v, want ready", got)
	}
}

// A server that answers without a token but publishes protected resource
// metadata (RFC 9728) is ready, with a sign-in offered: never "not signed
// in" on that inference. A call it answers with 401 makes it need one:
// status says so, and the proxy answers 503, as for any signed-out server.
func TestSignInOfferedUntilACallIsRefused(t *testing.T) {
	keyring.MockInit()
	var refuse atomic.Bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/.well-known/oauth-protected-resource/mcp" {
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"resource":"http://` + r.Host + `/mcp","authorization_servers":["http://` + r.Host + `"]}`))
			return
		}
		var call struct{ Method string }
		json.NewDecoder(r.Body).Decode(&call)
		if refuse.Load() && call.Method != "initialize" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{}}`))
	}))
	t.Cleanup(upstream.Close)
	cfg, path := credentialConfig(t, upstream.URL+"/mcp")
	s := New(path, cfg, nil)
	s.CheckUpstreams()
	settle(s)
	h := s.Handler()
	for _, when := range []string{"checked", "after a call it answers"} {
		if got := workServer(t, s); got.State != "available" || !got.SignInOffered || !got.SignInStarts || got.SignInNeeds != "" || got.SignInState != "" || got.SignInMethod != "" || got.Next != "" {
			t.Fatalf("%s: %+v", when, got)
		}
		if code := mcpCall(h, xWorkPath); code != http.StatusOK {
			t.Fatalf("%s: call = %d", when, code)
		}
	}
	refuse.Store(true)
	r := httptest.NewRequest("POST", "http://"+config.DefaultListen+xWorkPath, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "work: not signed in; next: coatcheck sign-in --server work") {
		t.Fatalf("a refused call: %d %s", w.Code, w.Body.String())
	}
	if got := workServer(t, s); got.State != "signedOut" || got.SignInState != StateSignedOut || got.SignInOffered || got.Available {
		t.Fatalf("after a refused call: %+v", got)
	}
	// One that publishes no metadata offers no sign-in, so a 401 leaves it
	// ready: a sign-in would say it needs none.
	status := new(atomic.Int32)
	plain := mcpUpstream(t, status)
	cfg, path = credentialConfig(t, plain.URL+"/mcp")
	s = New(path, cfg, nil)
	s.CheckUpstreams()
	settle(s)
	status.Store(http.StatusUnauthorized)
	if code := mcpCall(s.Handler(), xWorkPath); code != http.StatusServiceUnavailable {
		t.Fatalf("a refused call to a server with no metadata: %d", code)
	}
	if got := workServer(t, s); got.State != "available" || got.SignInOffered || got.SignInStarts || got.SignInMethod != MethodNone {
		t.Fatalf("a server with no metadata after a refused call: %+v", got)
	}
}

// offeringNoRegistration is a server that answers without a token and
// publishes protected resource metadata naming itself as its authorization
// server, which takes neither a client ID metadata document nor a
// registration: it offers a sign-in that needs a client ID.
func offeringNoRegistration(t *testing.T) string {
	t.Helper()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base := "http://" + r.Host
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/.well-known/oauth-protected-resource/mcp":
			w.Write([]byte(`{"resource":"` + base + `/mcp","authorization_servers":["` + base + `"]}`))
		case "/.well-known/oauth-authorization-server":
			w.Write([]byte(`{"issuer":"` + base + `","authorization_endpoint":"` + base + `/authorize","token_endpoint":"` + base + `/token","response_types_supported":["code"],"code_challenge_methods_supported":["S256"]}`))
		case "/mcp":
			w.Write([]byte(`{"jsonrpc":"2.0","id":0,"result":{}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(upstream.Close)
	return upstream.URL + "/mcp"
}

// A sign-in that failed on a server that offers one shows as it would on
// any server, with the next step that fixes it: never as ready with the
// failure hidden, and never with a sign-in that fails the same way again
// as its next step.
func TestOfferedServerShowsAFailedSignIn(t *testing.T) {
	keyring.MockInit()
	cfg, path := credentialConfig(t, offeringNoRegistration(t))
	s := New(path, cfg, nil)
	s.CheckUpstreams()
	settle(s)
	if got := workServer(t, s); !got.SignInOffered {
		t.Fatalf("before the sign-in: %+v", got)
	}
	r := &recorder{t: t, h: s.Handler()}
	if _, err := r.call("sign_in", `{"server":"work"}`); err == nil {
		t.Fatal("a sign-in that needs a client ID succeeded")
	}
	got := workServer(t, s)
	if got.State != "signedOut" || got.Available || got.SignInOffered || got.SignInState != StateNeedsClientID || got.SignInNeeds != "client_id" || !got.SignInStarts ||
		got.Next != "coatcheck server edit --server work --client-id ID" {
		t.Fatalf("after a failed sign-in: state=%s available=%v offered=%v signInState=%q next=%q", got.State, got.Available, got.SignInOffered, got.SignInState, got.Next)
	}
}

// A sign-in the authorization server ended, on a server that offers one,
// shows as it would on any server, with the next step its cause names:
// status agrees with the proxy, which answers 503.
func TestOfferedServerShowsAnEndedSignIn(t *testing.T) {
	for _, tc := range []struct {
		name, clientID, detail, next string
	}{
		{"refused", "", "invalid_grant", ""},
		{"invalid client", "app", "invalid_client", "coatcheck server edit --server work --client-secret"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			keyring.MockInit()
			upstream := offeringNoRegistration(t)
			cfg, path := credentialConfig(t, upstream)
			if tc.clientID != "" {
				cfg.Server("work").ClientID = tc.clientID
			}
			session := vault.NewSession(&oauth2.Config{ClientID: "c"}, &oauth2.Token{AccessToken: "a", TokenType: "Bearer", Expiry: time.Now().Add(-time.Hour)})
			session.ResourceOrigin = vault.Origin(upstream)
			session.Refused = &vault.Refusal{Cause: causeTokenRefused, Detail: tc.detail}
			if err := store(path).Save(workSrvID, session); err != nil {
				t.Fatal(err)
			}
			s := New(path, cfg, nil)
			s.CheckUpstreams()
			settle(s)
			got := workServer(t, s)
			if got.State != "signedOut" || got.Available || got.SignInOffered || got.SignInState != StateSignedOut || got.Next != tc.next ||
				got.SignInError == nil || got.SignInError.Cause != causeTokenRefused {
				t.Fatalf("ended: state=%s available=%v offered=%v signInState=%q next=%q error=%+v", got.State, got.Available, got.SignInOffered, got.SignInState, got.Next, got.SignInError)
			}
			if code := mcpCall(s.Handler(), xWorkPath); code != http.StatusServiceUnavailable {
				t.Fatalf("a call = %d", code)
			}
		})
	}
}

// Offered means no session and no store error: a live session on a server
// that offers a sign-in shows as signed in, and a locked store shows as
// unavailable, never as ready with a sign-in offered.
func TestOfferedServerShowsASession(t *testing.T) {
	for _, tc := range []struct {
		name, state, unavailable string
		locked                   bool
	}{
		{"signed in", "signedIn", "", false},
		{"store locked", "unavailable", "credential store unavailable", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			keyring.MockInit()
			upstream := offeringNoRegistration(t)
			cfg, path := credentialConfig(t, upstream)
			signIn(t, path, workSrvID, upstream)
			if tc.locked {
				keyring.MockInitWithError(errors.New("keychain locked"))
				defer keyring.MockInit()
			}
			s := New(path, cfg, nil)
			s.CheckUpstreams()
			settle(s)
			got := workServer(t, s)
			if got.State != tc.state || got.SignInOffered || got.Unavailable != tc.unavailable {
				t.Fatalf("state=%s offered=%v unavailable=%q", got.State, got.SignInOffered, got.Unavailable)
			}
		})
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
		state       string
	}{
		{missing.URL + "/mcp", false, "server returned 404", "unavailable"},
		{open.URL + "/mcp", true, "", "available"},
		{oauth.URL + "/mcp", false, "", "signedOut"},
		{open.URL + "/mcp", true, "", "available"},
	} {
		mustTool(t, h, "set_server", `{"server":"work","url":"`+tc.url+`","profiles":["x"]}`)
		if got := workServer(t, s); got.Available != tc.ready || got.Unavailable != tc.unavailable || got.SignedIn || got.State != tc.state {
			t.Fatalf("%s: membership = %+v", tc.url, got)
		}
	}
}

// Saving a server to an upstream that never answers replies before the
// check ends, and says it is still checking.
func TestAddToHungUpstreamReplies(t *testing.T) {
	keyring.MockInit()
	release := make(chan struct{})
	hung := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-release }))
	defer hung.Close()
	defer close(release)
	saved := checkWait
	checkWait = 50 * time.Millisecond
	t.Cleanup(func() { checkWait = saved })
	cfg, path := credentialConfig(t, "https://example.com/mcp")
	s := New(path, cfg, nil)
	out := mustTool(t, s.Handler(), "set_server", `{"name":"slow","url":"`+hung.URL+`/mcp"}`)
	var got ServerStatus
	json.Unmarshal(out, &got)
	if got.Name != "slow" || !got.Checking || got.Unavailable != "" || got.State != "checking" {
		t.Fatalf("set_server = %s", out)
	}

	// A change that keeps the URL has nothing to wait for.
	checkWait = time.Hour
	edited := make(chan json.RawMessage)
	go func() {
		out, _ := callTool(s.Handler(), "set_server", `{"server":"slow","profiles":["x"]}`)
		edited <- out
	}()
	select {
	case out = <-edited:
	// The check itself gives up after 10 seconds.
	case <-time.After(5 * time.Second):
		t.Fatal("a profile change waited for the check")
	}
	if json.Unmarshal(out, &got); len(got.Profiles) != 1 {
		t.Fatalf("set_server = %s", out)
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
			out, err := callTool(s.Handler(), "sign_in", `{"server":"work"}`)
			var failed auth.Error
			if err == nil || json.Unmarshal(out, &failed) != nil || failed.Cause != tc.cause || !strings.Contains(failed.Detail, tc.detail) {
				t.Fatalf("sign-in = %v %s", err, out)
			}
			if !strings.Contains(logs.String(), tc.cause) || !strings.Contains(logs.String(), tc.detail) {
				t.Fatalf("log = %s", &logs)
			}
			if got := workServer(t, s); got.Available || got.SignInError == nil || *got.SignInError != failed {
				t.Fatalf("server = %+v, want not ready, with the failure", got)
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
	failed := func() bool { return workServer(t, s).SignInError != nil }
	signIn := func() { callTool(h, "sign_in", `{"server":"work"}`) }
	signIn()
	if !failed() {
		t.Fatal("failure not shown")
	}
	mustTool(t, h, "sign_out", `{"server":"work"}`)
	if failed() {
		t.Fatal("sign-out kept the failure")
	}
	signIn()
	status.Store(0)
	if _, err := callTool(h, "sign_in", `{"server":"work"}`); err != nil || failed() {
		t.Fatalf("sign-in = %v, failure shown %v", err, failed())
	}
	status.Store(404)
	signIn()
	mustTool(t, h, "set_server", `{"server":"work","url":"`+upstream.URL+`/other"}`)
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
	if got := workServer(t, s); got.Unavailable != "server returned 500" {
		t.Fatalf("server = %+v", got)
	}
	status.Store(0)
	s.statusData()
	settle(s)
	if got := workServer(t, s); !got.Available || got.Unavailable != "" {
		t.Fatalf("server = %+v, want ready", got)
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
	if _, err := s.setServer(t.Context(), SetServerInput{Server: new("work"), ServerSpec: ServerSpec{URL: new(upstream.URL + "/other")}}); err != nil {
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
	if _, err := s.setServer(t.Context(), SetServerInput{Server: new("work"), ServerSpec: ServerSpec{URL: new(upstream.URL + "/other")}}); err != nil {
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
	_, err := New(path, cfg, nil).signIn(ctx, ServerInput{Server: "work"})
	if err == nil || err.Error() != "sign-in failed: canceled" {
		t.Fatalf("cause = %v", err)
	}
}
