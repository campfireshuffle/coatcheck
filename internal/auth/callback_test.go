package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/campfireshuffle/coatcheck/internal/vault"
	"github.com/zalando/go-keyring"
)

// signInUpstream asks for a sign-in and runs an authorization server whose
// token endpoint is token.
func signInUpstream(t *testing.T, token http.HandlerFunc) string {
	t.Helper()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base := "http://" + r.Host
		reply := func(v any) {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(v)
		}
		switch r.URL.Path {
		case "/mcp":
			w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+base+`/.well-known/oauth-protected-resource"`)
			w.WriteHeader(401)
		case "/.well-known/oauth-protected-resource":
			reply(map[string]any{"resource": base + "/mcp", "authorization_servers": []string{base}})
		case "/.well-known/oauth-authorization-server":
			reply(map[string]any{"issuer": base, "authorization_endpoint": base + "/authorize", "token_endpoint": base + "/token", "registration_endpoint": base + "/register",
				"response_types_supported": []string{"code"}, "grant_types_supported": []string{"authorization_code", "refresh_token"},
				"token_endpoint_auth_methods_supported": []string{"none"}, "code_challenge_methods_supported": []string{"S256"}})
		case "/register":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(201)
			fmt.Fprint(w, `{"client_id":"client","redirect_uris":["http://127.0.0.1/oauth/callback"]}`)
		case "/token":
			token(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(upstream.Close)
	return upstream.URL + "/mcp"
}

func issue(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprint(w, `{"access_token":"access","refresh_token":"refresh","token_type":"Bearer","expires_in":3600}`)
}

// tab is the browser: it follows the sign-in link straight to the callback
// with query, and keeps the page the callback shows.
type tab struct {
	status int
	body   string
}

func browse(m *Manager, query url.Values, before func()) <-chan tab {
	shown := make(chan tab, 1)
	m.open = func(ctx context.Context, link string) error {
		if before != nil {
			before()
		}
		u, _ := url.Parse(link)
		query.Set("state", u.Query().Get("state"))
		w := httptest.NewRecorder()
		m.Callback(w, httptest.NewRequest("GET", "http://127.0.0.1/oauth/callback?"+query.Encode(), nil))
		shown <- tab{w.Code, w.Body.String()}
		return nil
	}
	return shown
}

// The callback page says how the sign-in ended, after the code exchange and
// the saved session, and the sign-in returns the same cause.
func TestCallbackPageWaitsForResult(t *testing.T) {
	released := make(chan struct{})
	hang := func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-released:
		}
	}
	refuse := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(400)
		fmt.Fprint(w, `{"error":"invalid_grant","error_description":"private-provider-secret"}`)
	}
	var sessions string
	locked := func() { os.Chmod(sessions, 0o500) }
	for _, tc := range []struct {
		name          string
		token         http.HandlerFunc
		query         url.Values
		before        func()
		cause, detail string
		status        int
		page          string
	}{
		{"signed in", issue, url.Values{"code": {"c"}}, nil, "", "", 200, "Signed in."},
		{"refused", issue, url.Values{"error": {"access_denied"}}, nil, "sign-in was refused", "", 400, "Sign-in was refused."},
		{"exchange error", refuse, url.Values{"code": {"c"}}, nil, "token request refused", "invalid_grant", 502, "Couldn't sign in: token request refused."},
		{"store error", issue, url.Values{"code": {"c"}}, locked, "credential store unavailable", "", 502, "Couldn't sign in: credential store unavailable."},
		{"timeout", hang, url.Values{"code": {"c"}}, nil, "timed out", "", 502, "Couldn't sign in: timed out."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			keyring.MockInit()
			upstream := signInUpstream(t, tc.token)
			sessions = t.TempDir()
			t.Cleanup(func() { os.Chmod(sessions, 0o700) })
			store := vault.NewStore(sessions)
			m := NewManager("http://127.0.0.1/oauth/callback", store)
			m.Configure(map[string]string{serverID: upstream})
			m.client.Timeout = 500 * time.Millisecond
			shown := browse(m, tc.query, tc.before)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			// Runs before the upstream closes, so a hung exchange lets go of it.
			t.Cleanup(func() {
				select {
				case released <- struct{}{}:
				default:
				}
			})
			err := m.Login(ctx, serverID, upstream, Client{})
			saved, _ := store.Load(serverID)
			committed := saved != nil
			var got *Error
			if tc.cause == "" {
				if err != nil || !committed {
					t.Fatalf("Login = %v, committed %v", err, committed)
				}
			} else if !errors.As(err, &got) || got.Cause != tc.cause || !strings.Contains(got.Detail, tc.detail) || committed {
				t.Fatalf("Login = %#v, want %q %q", err, tc.cause, tc.detail)
			}
			var page tab
			select {
			case page = <-shown:
			case <-ctx.Done():
				t.Fatal("the callback page never answered")
			}
			if page.status != tc.status || !strings.Contains(html.UnescapeString(page.body), tc.page) || strings.Contains(page.body, "secret") {
				t.Fatalf("page = %d %q, want %d %q", page.status, page.body, tc.status, tc.page)
			}
		})
	}
}

// The page waits only so long for a sign-in that is still saving.
func TestCallbackPageWaitIsBounded(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var page tab
	var shown <-chan tab
	// The exchange outlasts the page: the browser is answered first.
	upstream := signInUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case page = <-shown:
		case <-ctx.Done():
		}
		issue(w, r)
	})
	m, _ := newManager(t, "http://127.0.0.1/oauth/callback", upstream)
	m.wait = 50 * time.Millisecond
	shown = browse(m, url.Values{"code": {"c"}}, nil)
	err := m.Login(ctx, serverID, upstream, Client{})
	if err != nil || page.status != http.StatusGatewayTimeout || !strings.Contains(page.body, "still signing in") {
		t.Fatalf("Login = %v, page = %d %q", err, page.status, page.body)
	}
}
