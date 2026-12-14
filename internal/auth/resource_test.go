package auth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/campfireshuffle/coatcheck/internal/vault"
	"golang.org/x/oauth2"
)

// A token server that, like some MCP authorization servers, refuses a
// refresh without the resource the token was issued for.
func strictRefresh(t *testing.T, want string, got *[]string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		*got = append(*got, r.PostForm.Get("resource"))
		if r.PostForm.Get("grant_type") != "refresh_token" || r.PostForm.Get("resource") != want {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte(`{"error":"invalid_request","error_description":"Invalid token request parameters"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"access_token": "fresh", "token_type": "Bearer", "expires_in": 600, "refresh_token": "next"})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func expired(tokenURL string) *vault.Session {
	return &vault.Session{
		ResourceOrigin: "https://mcp.example.com:443",
		ClientID:       "client",
		TokenURL:       tokenURL,
		AuthStyle:      oauth2.AuthStyleInParams,
		Token:          &oauth2.Token{AccessToken: "old", RefreshToken: "refresh", Expiry: time.Now().Add(-time.Hour)},
	}
}

func TestRefreshSendsResource(t *testing.T) {
	// The resource the token was issued for, not the server's current URL.
	const serverURL = "https://mcp.example.com/v2/profile/default/one/mcp"
	const issued = "https://mcp.example.com/issued/for"
	var got []string
	tokens := strictRefresh(t, issued, &got)
	m, store := newManager(t, "http://127.0.0.1/oauth/callback")
	session := expired(tokens.URL)
	session.Resource = issued
	session.ResourceOrigin = vault.Origin(serverURL)
	if err := store.Save(serverID, session); err != nil {
		t.Fatal(err)
	}
	m.Configure(map[string]string{serverID: serverURL})
	src, err := m.TokenSource(context.Background(), serverID, serverURL)
	if err != nil || src == nil {
		t.Fatalf("TokenSource: %v, %v", src, err)
	}
	tok, err := src.Token()
	if err != nil || tok.AccessToken != "fresh" {
		t.Fatalf("refresh: %v (sent resource %q)", err, got)
	}
	saved, _ := store.Load(serverID)
	if saved == nil || saved.Resource != issued || saved.Token.RefreshToken != "next" {
		t.Fatalf("saved session: %+v", saved)
	}
}

func TestResourceTransportTouchesOnlyRefreshes(t *testing.T) {
	var bodies []string
	echo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		bodies = append(bodies, r.PostForm.Encode())
	}))
	defer echo.Close()
	client := withResource(http.DefaultClient, "https://mcp.example.com/mcp")
	post := func(form string) {
		resp, err := client.Post(echo.URL, "application/x-www-form-urlencoded", strings.NewReader(form))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
	post("grant_type=authorization_code&code=x")
	post("grant_type=refresh_token&refresh_token=r")
	post("grant_type=refresh_token&refresh_token=r&resource=https%3A%2F%2Fother.example.com")
	want := []string{
		"code=x&grant_type=authorization_code",
		"grant_type=refresh_token&refresh_token=r&resource=https%3A%2F%2Fmcp.example.com%2Fmcp",
		"grant_type=refresh_token&refresh_token=r&resource=https%3A%2F%2Fother.example.com",
	}
	for i := range want {
		if bodies[i] != want[i] {
			t.Errorf("request %d sent %q, want %q", i, bodies[i], want[i])
		}
	}
}

// A session signed in before the callback moved keeps refreshing: a refresh
// never sends the redirect URI it was registered with.
func TestRefreshOutlivesCallbackMove(t *testing.T) {
	const serverURL = "https://mcp.example.com/mcp"
	var form url.Values
	tokens := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		form = r.PostForm
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"access_token": "fresh", "token_type": "Bearer", "expires_in": 600})
	}))
	t.Cleanup(tokens.Close)
	m, store := newManager(t, "http://127.0.0.1/oauth/callback")
	session := expired(tokens.URL)
	session.RedirectURL = "http://127.0.0.1/v1/oauth/callback"
	if err := store.Save(serverID, session); err != nil {
		t.Fatal(err)
	}
	m.Configure(map[string]string{serverID: serverURL})
	src, err := m.TokenSource(context.Background(), serverID, serverURL)
	if err != nil || src == nil {
		t.Fatalf("TokenSource: %v, %v", src, err)
	}
	if tok, err := src.Token(); err != nil || tok.AccessToken != "fresh" {
		t.Fatalf("refresh: %v", err)
	}
	if form.Get("grant_type") != "refresh_token" || form.Has("redirect_uri") {
		t.Fatalf("refresh sent %v", form)
	}
}
