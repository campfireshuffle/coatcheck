package auth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/campfireshuffle/coatcheck/internal/vault"
	"github.com/zalando/go-keyring"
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
	const serverURL = "https://mcp.example.com/v2/profile/default/one/mcp"
	for _, tc := range []struct {
		name     string
		resource string // what the stored session remembers
		want     string
	}{
		{"older session falls back to the server URL", "", serverURL},
		{"session remembers its resource", "https://mcp.example.com/issued/for", "https://mcp.example.com/issued/for"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			keyring.MockInit()
			var got []string
			tokens := strictRefresh(t, tc.want, &got)
			id := vault.NewID()
			session := expired(tokens.URL)
			session.Resource = tc.resource
			if err := vault.Save(id, session); err != nil {
				t.Fatal(err)
			}
			m := NewManager("http://127.0.0.1/v1/oauth/callback")
			m.Configure(map[string]string{id: serverURL})
			src, err := m.TokenSource(context.Background(), id, serverURL)
			if err != nil || src == nil {
				t.Fatalf("TokenSource: %v, %v", src, err)
			}
			tok, err := src.Token()
			if err != nil || tok.AccessToken != "fresh" {
				t.Fatalf("refresh: %v (sent resource %q)", err, got)
			}
			saved, _ := vault.Load(id)
			if saved == nil || saved.Resource != tc.want || saved.Token.RefreshToken != "next" {
				t.Fatalf("saved session: %+v", saved)
			}
		})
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
