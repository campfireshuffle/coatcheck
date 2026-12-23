package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zalando/go-keyring"
)

// strictServer is an MCP server whose protected-resource metadata is only at
// the root, so its resource is the origin, with an authorization server that
// takes each refresh token once and only for the resource it was issued for.
type strictServer struct {
	*httptest.Server
	expiresIn      int // 0: no expires_in
	issParam       bool
	callbackIssuer string
	pkce           []string

	mu       sync.Mutex
	issued   map[string]string // refresh token: resource
	resource []string          // as sent at authorize, exchange, refresh
}

func newStrictServer(t *testing.T, expiresIn int) *strictServer {
	t.Helper()
	s := &strictServer{expiresIn: expiresIn, issParam: true, pkce: []string{"S256"}, issued: map[string]string{}}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	s.callbackIssuer = s.URL
	t.Cleanup(s.Close)
	return s
}

func (s *strictServer) serve(w http.ResponseWriter, r *http.Request) {
	base := "http://" + r.Host
	reply := func(status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(v)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch r.URL.Path {
	case "/mcp":
		w.Header().Set("WWW-Authenticate", "Bearer")
		w.WriteHeader(401)
	case "/.well-known/oauth-protected-resource":
		reply(200, map[string]any{"resource": base, "authorization_servers": []string{base}})
	case "/.well-known/oauth-authorization-server":
		reply(200, map[string]any{"issuer": base, "authorization_endpoint": base + "/authorize", "token_endpoint": base + "/token", "registration_endpoint": base + "/register",
			"response_types_supported": []string{"code"}, "code_challenge_methods_supported": s.pkce,
			"authorization_response_iss_parameter_supported": s.issParam})
	case "/register":
		reply(201, map[string]any{"client_id": "client", "redirect_uris": []string{"http://127.0.0.1/oauth/callback"}})
	case "/authorize":
		s.resource = append(s.resource, "authorize "+r.URL.Query().Get("resource"))
		w.WriteHeader(204)
	case "/token":
		r.ParseForm()
		resource := r.PostForm.Get("resource")
		s.resource = append(s.resource, r.PostForm.Get("grant_type")+" "+resource)
		if r.PostForm.Get("grant_type") == "refresh_token" {
			want, ok := s.issued[r.PostForm.Get("refresh_token")]
			delete(s.issued, r.PostForm.Get("refresh_token"))
			switch {
			case !ok:
				reply(400, map[string]string{"error": "invalid_grant"})
				return
			case resource != want:
				reply(400, map[string]string{"error": "invalid_target", "error_description": "private-provider-secret"})
				return
			}
		}
		refresh := fmt.Sprintf("refresh-%d", len(s.resource))
		s.issued[refresh] = resource
		tok := map[string]any{"access_token": "access-" + refresh, "refresh_token": refresh, "token_type": "Bearer"}
		if s.expiresIn > 0 {
			tok["expires_in"] = s.expiresIn
		}
		reply(200, tok)
	default:
		http.NotFound(w, r)
	}
}

func (s *strictServer) sent() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.resource...)
}

// signInStrict signs in to s, with the browser handing back the code and iss.
func signInStrict(t *testing.T, s *strictServer) (*Manager, error) {
	t.Helper()
	keyring.MockInit()
	m, _ := newManager(t, "http://127.0.0.1/oauth/callback", s.URL+"/mcp")
	return m, signInAgain(m, s)
}

func signInAgain(m *Manager, s *strictServer) error {
	m.open = func(ctx context.Context, link string) error {
		u, _ := url.Parse(link)
		if resp, err := http.Get(link); err == nil {
			resp.Body.Close()
		}
		q := url.Values{"code": {"c"}, "state": {u.Query().Get("state")}, "iss": {s.callbackIssuer}}
		m.Callback(httptest.NewRecorder(), httptest.NewRequest("GET", "http://127.0.0.1/oauth/callback?"+q.Encode(), nil))
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return m.Login(ctx, serverID, s.URL+"/mcp", Client{})
}

// A refresh names the resource the authorization and the code exchange named,
// here the origin, not the server's URL.
func TestRefreshNamesTheGrantedResource(t *testing.T) {
	s := newStrictServer(t, 1) // inside oauth2's expiry margin: every Token refreshes
	m, err := signInStrict(t, s)
	if err != nil {
		t.Fatal(err)
	}
	src, err := m.TokenSource(context.Background(), serverID, s.URL+"/mcp")
	if err != nil || src == nil {
		t.Fatalf("TokenSource: %v %v", src, err)
	}
	for range 2 {
		if _, err := src.Token(); err != nil {
			t.Fatalf("refresh: %v (sent %q)", err, s.sent())
		}
	}
	want := []string{"authorize " + s.URL, "authorization_code " + s.URL, "refresh_token " + s.URL, "refresh_token " + s.URL}
	if got := s.sent(); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("resource sent %q, want %q", got, want)
	}
}

// A sign-in either fails and saves nothing, or succeeds: the SDK's own read
// of the new token never refreshes it.
func TestSignInIsSavedOnlyOnSuccess(t *testing.T) {
	s := newStrictServer(t, 1)
	m, err := signInStrict(t, s)
	signedIn, _, _ := m.State(serverID)
	if err != nil || !signedIn {
		t.Fatalf("Login = %v, signed in %v", err, signedIn)
	}
	if got := s.sent(); len(got) != 2 {
		t.Fatalf("sign-in sent %q, want an authorization and an exchange only", got)
	}
}

func TestMatchingUnadvertisedIssuer(t *testing.T) {
	s := newStrictServer(t, 3600)
	s.issParam = false
	if _, err := signInStrict(t, s); err != nil {
		t.Fatal(err)
	}
}

// An authorization response the SDK refuses is named as such, never as a
// discovery request it recovered from.
func TestIssuerRefusalIsNamed(t *testing.T) {
	s := newStrictServer(t, 3600)
	s.issParam = false
	s.callbackIssuer = "https://different.example"
	m, err := signInStrict(t, s)
	var got *Error
	if !errors.As(err, &got) || !strings.Contains(got.Detail, "iss") || strings.Contains(got.Detail, "404") {
		t.Fatalf("Login = %#v, want a detail naming iss", err)
	}
	if signedIn, _, _ := m.State(serverID); signedIn {
		t.Fatal("signed in after a failed sign-in")
	}
}

// A failure after discovery recovered from a 404 is not reported as that 404.
func TestRecoveredDiscoveryIsNotTheCause(t *testing.T) {
	s := newStrictServer(t, 3600)
	s.pkce = []string{"plain"}
	_, err := signInStrict(t, s)
	var got *Error
	if !errors.As(err, &got) || strings.Contains(got.Detail, "HTTP 404") {
		t.Fatalf("Login = %#v, want no discovery 404", err)
	}
}

// A refresh the authorization server refuses needs a sign-in, says why, keeps
// the file, and is not sent again. The server's own text is not logged.
func TestRefusedRefreshNeedsSignIn(t *testing.T) {
	var logged bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	s := newStrictServer(t, 1)
	m, err := signInStrict(t, s)
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	for refresh := range s.issued {
		s.issued[refresh] = "https://elsewhere.example"
	}
	s.mu.Unlock()
	src, _ := m.TokenSource(context.Background(), serverID, s.URL+"/mcp")
	for range 3 {
		if _, err := src.Token(); !errors.Is(err, ErrSignedOut) {
			t.Fatalf("Token = %v, want a sign-in needed", err)
		}
	}
	if got := s.sent(); len(got) != 3 {
		t.Fatalf("token endpoint got %q, want one refresh", got)
	}
	signedIn, refused, err := m.State(serverID)
	if signedIn || err != nil || refused == nil || refused.Detail != "invalid_target" {
		t.Fatalf("State = %v %#v %v", signedIn, refused, err)
	}
	if again, err := m.TokenSource(context.Background(), serverID, s.URL+"/mcp"); again != nil || !errors.Is(err, ErrSignedOut) {
		t.Fatalf("TokenSource after refusal = %v %v", again, err)
	}
	if saved, _ := m.store.Load(serverID); saved == nil {
		t.Fatal("the refused sign-in's file is gone")
	}
	if strings.Contains(logged.String(), "private-provider-secret") {
		t.Fatalf("log: %s", logged.String())
	}
	if err := signInAgain(m, s); err != nil {
		t.Fatal(err)
	}
	if signedIn, refused, _ := m.State(serverID); !signedIn || refused != nil {
		t.Fatalf("after a new sign-in: %v %#v", signedIn, refused)
	}
}
