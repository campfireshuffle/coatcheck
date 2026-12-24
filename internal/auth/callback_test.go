package auth

import (
	"context"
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

// exchanging is a provider whose token endpoint is token.
func exchanging(t *testing.T, token http.HandlerFunc) *provider {
	return hooked(t, &provider{dcr: true}, func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path == "/token" {
			token(w, r)
		}
		return r.URL.Path == "/token"
	})
}

func issue(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprint(w, `{"access_token":"access","refresh_token":"refresh","token_type":"Bearer","expires_in":3600}`)
}

// browse makes m's browser hand back query, after before, and keeps the
// page the callback shows.
func browse(m *Manager, query url.Values, before func()) <-chan *httptest.ResponseRecorder {
	shown := make(chan *httptest.ResponseRecorder, 1)
	m.open = func(ctx context.Context, link string) error {
		if before != nil {
			before()
		}
		shown <- handBack(m, link, query)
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
		{"refused", issue, url.Values{"error": {"private-provider-secret"}}, nil, "sign-in was refused", "", 400, "Sign-in was refused."},
		{"exchange error", refuse, url.Values{"code": {"c"}}, nil, "token request refused", "invalid_grant", 502, "Couldn't sign in: token request refused."},
		{"store error", issue, url.Values{"code": {"c"}}, locked, "credential store unavailable", "", 502, "Couldn't sign in: credential store unavailable."},
		{"timeout", hang, url.Values{"code": {"c"}}, nil, "timed out", "", 502, "Couldn't sign in: timed out."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			keyring.MockInit()
			upstream := exchanging(t, tc.token).URL + "/mcp"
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
			var page *httptest.ResponseRecorder
			select {
			case page = <-shown:
			case <-ctx.Done():
				t.Fatal("the callback page never answered")
			}
			if page.Code != tc.status || !strings.Contains(html.UnescapeString(page.Body.String()), tc.page) || strings.Contains(page.Body.String(), "secret") {
				t.Fatalf("page = %d %q, want %d %q", page.Code, page.Body.String(), tc.status, tc.page)
			}
		})
	}
}

// The page waits only so long for a sign-in that is still saving.
func TestCallbackPageWaitIsBounded(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var page *httptest.ResponseRecorder
	var shown <-chan *httptest.ResponseRecorder
	// The exchange outlasts the page: the browser is answered first.
	upstream := exchanging(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case page = <-shown:
		case <-ctx.Done():
		}
		issue(w, r)
	}).URL + "/mcp"
	m, _ := newManager(t, "http://127.0.0.1/oauth/callback", upstream)
	m.wait = 50 * time.Millisecond
	shown = browse(m, url.Values{"code": {"c"}}, nil)
	err := m.Login(ctx, serverID, upstream, Client{})
	if err != nil || page.Code != http.StatusGatewayTimeout || !strings.Contains(page.Body.String(), "still signing in") {
		t.Fatalf("Login = %v, page = %d %q", err, page.Code, page.Body.String())
	}
}
