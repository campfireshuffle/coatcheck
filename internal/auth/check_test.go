package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zalando/go-keyring"
	"golang.org/x/oauth2"

	"github.com/campfireshuffle/coatcheck/internal/config"
)

func TestCheck(t *testing.T) {
	for _, tc := range []struct {
		name, contentType, challenge, body string
		status                             int
		want                               error
	}{
		{"json", "application/json", "", `{"jsonrpc":"2.0","id":0,"result":{}}`, 200, nil},
		{"stream", "text/event-stream", "", "event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":0,\"result\":{}}\n\n", 200, nil},
		{"oauth", "", `Bearer resource_metadata="https://example.com/m"`, "", 401, ErrSignedOut},
		{"scope", "", `Bearer error="insufficient_scope"`, "", 403, ErrSignedOut},
		{"no challenge", "", "", "", 401, ErrSignedOut},
		{"forbidden", "", "", "", 403, &Error{Cause: "server returned 403"}},
		{"basic", "", `Basic realm="x"`, "", 401, &Error{Cause: "server returned 401"}},
		{"missing", "", "", "", 404, &Error{Cause: "server returned 404"}},
		{"broken", "", "", "", 500, &Error{Cause: "server returned 500"}},
		{"page", "text/html", "", "<!doctype html><p>hello", 200, &Error{Cause: "not an MCP server", Detail: "text/html"}},
		{"rpc error", "application/json", "", `{"jsonrpc":"2.0","id":0,"error":{"code":-1}}`, 200, &Error{Cause: "not an MCP server", Detail: "application/json"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "" {
					t.Error("check sent a credential")
				}
				if tc.challenge != "" {
					w.Header().Set("WWW-Authenticate", tc.challenge)
				}
				if tc.contentType != "" {
					w.Header().Set("Content-Type", tc.contentType)
				}
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer upstream.Close()
			err := NewManager("http://127.0.0.1/cb", nil).Check(context.Background(), upstream.URL)
			if want, ok := tc.want.(*Error); ok {
				if got, ok := err.(*Error); !ok || *got != *want {
					t.Fatalf("Check = %#v, want %#v", err, want)
				}
			} else if err != tc.want {
				t.Fatalf("Check = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestCheckUnreachable(t *testing.T) {
	upstream := httptest.NewServer(http.NotFoundHandler())
	upstream.Close()
	var got *Error
	if !errors.As(NewManager("http://127.0.0.1/cb", nil).Check(context.Background(), upstream.URL), &got) || got.Cause != "server unreachable" || !strings.Contains(got.Detail, "connection refused") {
		t.Fatalf("Check = %#v", got)
	}
}

func TestCheckTimesOut(t *testing.T) {
	release := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-release }))
	defer upstream.Close()
	defer close(release)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	var got *Error
	if !errors.As(NewManager("http://127.0.0.1/cb", nil).Check(ctx, upstream.URL), &got) || got.Cause != "timed out" {
		t.Fatalf("Check = %#v", got)
	}
}

// Causes come from error types, and details never carry provider text.
func TestFailureCause(t *testing.T) {
	const secret = "private-provider-secret"
	for _, tc := range []struct {
		err           error
		cause, detail string
	}{
		{fmt.Errorf("wrapped: %w", &Error{Cause: "sign-in was refused"}), "sign-in was refused", ""},
		{fmt.Errorf("%s: %w", secret, context.Canceled), "canceled", ""},
		{fmt.Errorf("%s: %w", secret, context.DeadlineExceeded), "timed out", "GET a/b: HTTP 504"},
		{&net.DNSError{Err: secret, IsTimeout: true}, "timed out", "GET a/b: HTTP 504"},
		{fmt.Errorf("token exchange failed: %w", &oauth2.RetrieveError{ErrorCode: "invalid_client", ErrorDescription: secret, Body: []byte(secret), Response: &http.Response{StatusCode: 401}}), "token request refused", "invalid_client"},
		{&net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}, "server unreachable", "dial tcp: connection refused"},
		{errors.New(secret), "authorization failed", "GET a/b: HTTP 504"},
	} {
		got, ok := failure(tc.err, "GET a/b: HTTP 504").(*Error)
		if !ok || got.Cause != tc.cause || got.Detail != tc.detail || strings.Contains(got.Cause+got.Detail, secret) {
			t.Errorf("failure(%v) = %#v, want %q %q", tc.err, got, tc.cause, tc.detail)
		}
	}
}

// oauthUpstream asks for sign-in and serves metadata as given; anything else is 404.
func oauthUpstream(t *testing.T, metadata func(host string) string) *httptest.Server {
	t.Helper()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "POST":
			w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="http://`+r.Host+`/.well-known/oauth-protected-resource"`)
			w.WriteHeader(401)
		case r.URL.Path == "/.well-known/oauth-protected-resource" && metadata != nil:
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, metadata(r.Host))
		case r.URL.Path == "/.well-known/oauth-authorization-server/as" && metadata != nil:
			w.Header().Set("Content-Type", "application/json")
			base := "http://" + r.Host + "/as"
			fmt.Fprintf(w, `{"issuer":%q,"authorization_endpoint":"javascript:alert(1)","token_endpoint":%q,"response_types_supported":["code"],"code_challenge_methods_supported":["S256"]}`, base, base+"/token")
		default:
			http.Error(w, "private-provider-secret", 404)
		}
	}))
	t.Cleanup(upstream.Close)
	return upstream
}

func TestLoginFailure(t *testing.T) {
	for _, tc := range []struct {
		name          string
		upstream      func() string
		keychain      error
		cause, detail string
	}{
		{"broken upstream", func() string {
			upstream := httptest.NewServer(http.NotFoundHandler())
			t.Cleanup(upstream.Close)
			return upstream.URL
		}, nil, "server returned 404", ""},
		{"keychain", func() string { return "http://127.0.0.1:1" }, errors.New("locked"), "credential store unavailable", ""},
		// The challenge's resource_metadata URL is the only one read.
		{"challenged metadata not found", func() string { return oauthUpstream(t, nil).URL + "/mcp" }, nil, "sign-in metadata unavailable", "/.well-known/oauth-protected-resource: HTTP 404"},
		// The step that failed is named, not the discovery before it.
		{"registration refused", func() string {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case published(w, r):
				case r.URL.Path == "/register":
					http.Error(w, "private-provider-secret", 401)
				default:
					w.Header().Set("WWW-Authenticate", "Bearer")
					w.WriteHeader(401)
				}
			}))
			t.Cleanup(upstream.Close)
			return upstream.URL + "/mcp"
		}, nil, "authorization failed", "/register: HTTP 401"},
		{"no authorization server", func() string {
			return oauthUpstream(t, func(host string) string { return `{"resource":"http://` + host + `/mcp","authorization_servers":[]}` }).URL + "/mcp"
		}, nil, "names no authorization server", ""},
		// The SDK refuses the metadata, which names no failed request.
		{"script authorization endpoint", func() string {
			return oauthUpstream(t, func(host string) string {
				return `{"resource":"http://` + host + `/mcp","authorization_servers":["http://` + host + `/as"]}`
			}).URL + "/mcp"
		}, nil, "authorization failed", "/.well-known/oauth-authorization-server/as: answer refused"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := tc.upstream()
			m, store := newManager(t, "http://127.0.0.1/cb", upstream)
			if tc.keychain != nil {
				keyring.MockInitWithError(tc.keychain)
			}
			t.Cleanup(keyring.MockInit)
			err := m.Login(context.Background(), serverID, upstream, Client{})
			keyring.MockInit()
			if saved, _ := store.Load(serverID); saved != nil {
				t.Error("saved a failed sign-in")
			}
			var got *Error
			if !errors.As(err, &got) || got.Cause != tc.cause || !strings.HasSuffix(got.Detail, tc.detail) || strings.Contains(got.Detail, "secret") {
				t.Fatalf("Login = %#v, want %q %q", err, tc.cause, tc.detail)
			}
		})
	}
}

// Registration names CoatCheck: where it lives, its logo, and which software and version asked.
func TestRegistrationMetadata(t *testing.T) {
	keyring.MockInit()
	registered := make(chan map[string]any, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/register" {
			var body map[string]any
			json.NewDecoder(r.Body).Decode(&body)
			registered <- body
			http.Error(w, "", 400)
			return
		}
		if published(w, r) {
			return
		}
		w.Header().Set("WWW-Authenticate", "Bearer")
		w.WriteHeader(401)
	}))
	defer upstream.Close()
	previous := Version
	Version = "1.2.3"
	t.Cleanup(func() { Version = previous })
	m, _ := newManager(t, "http://127.0.0.1/cb", upstream.URL+"/mcp")
	m.Login(context.Background(), serverID, upstream.URL+"/mcp", Client{})
	got := <-registered
	for key, want := range map[string]string{
		"client_name":      "CoatCheck",
		"client_uri":       "https://github.com/campfireshuffle/coatcheck",
		"logo_uri":         "https://raw.githubusercontent.com/campfireshuffle/coatcheck/main/web/public/apple-touch-icon.png",
		"software_id":      "coatcheck",
		"software_version": "1.2.3",
	} {
		if got[key] != want {
			t.Errorf("%s = %v, want %q", key, got[key], want)
		}
	}
}

// published answers r if it asks for metadata: that of a server that is
// its own authorization server and registers clients, published at the
// root, and 404 Not Found at any other well-known URL.
func published(w http.ResponseWriter, r *http.Request) bool {
	base := "http://" + r.Host
	var document map[string]any
	switch r.URL.Path {
	case "/.well-known/oauth-protected-resource":
		document = map[string]any{"resource": base, "authorization_servers": []string{base}}
	case "/.well-known/oauth-authorization-server":
		document = map[string]any{"issuer": base, "authorization_endpoint": base + "/authorize", "token_endpoint": base + "/token",
			"registration_endpoint": base + "/register", "response_types_supported": []string{"code"}, "code_challenge_methods_supported": []string{"S256"}}
	default:
		if !strings.HasPrefix(r.URL.Path, "/.well-known/") {
			return false
		}
		http.NotFound(w, r)
		return true
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(document)
	return true
}

// A 403 that is not a step-up asks for nothing the SDK can sign in to.
func TestLoginWithoutTokenFails(t *testing.T) {
	keyring.MockInit()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if published(w, r) {
			return
		}
		w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
		w.WriteHeader(403)
	}))
	defer upstream.Close()
	m, _ := newManager(t, "http://127.0.0.1/cb", upstream.URL)
	err := m.Login(context.Background(), serverID, upstream.URL, Client{})
	var got *Error
	if !errors.As(err, &got) || got.Cause != "authorization failed" {
		t.Fatalf("Login = %v", err)
	}
}

// Neither a check nor a sign-in sends a request to coatcheck's own listener.
func TestCheckRefusesSelf(t *testing.T) {
	keyring.MockInit()
	var reached atomic.Int32
	own := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reached.Add(1) }))
	defer own.Close()
	_, port, _ := net.SplitHostPort(own.Listener.Addr().String())
	m, _ := newManager(t, own.URL+"/oauth/callback")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, host := range []string{"localhost", "127.0.0.1", "127.1.2.3"} {
		serverURL := "http://" + host + ":" + port + "/mcp"
		m.Configure(map[string]string{serverID: serverURL})
		for name, err := range map[string]error{
			"check":   m.Check(ctx, serverURL),
			"sign-in": m.Login(ctx, serverID, serverURL, Client{}),
		} {
			if got, ok := err.(*Error); !ok || got.Cause != config.ErrSelf.Error() {
				t.Errorf("%s %s = %#v", name, serverURL, err)
			}
		}
	}
	if n := reached.Load(); n != 0 {
		t.Fatalf("coatcheck's listener got %d requests", n)
	}
}
