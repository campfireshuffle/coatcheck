package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/campfireshuffle/coatcheck/internal/vault"
	"github.com/zalando/go-keyring"
	"golang.org/x/oauth2"
)

func storeSession(t *testing.T, origin string, cfg *oauth2.Config, tok *oauth2.Token) {
	t.Helper()
	raw, err := json.Marshal(vault.NewSession(cfg, tok))
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	fields["resource_origin"] = vault.Origin(origin)
	raw, err = json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	if err := keyring.Set("coatcheck", "work/x", string(raw)); err != nil {
		t.Fatal(err)
	}
}

func TestPersistEveryTokenField(t *testing.T) {
	for _, field := range []string{"refresh_token", "expiry", "token_type"} {
		t.Run(field, func(t *testing.T) {
			keyring.MockInit()
			response := map[string]any{"access_token": "same", "refresh_token": "old", "token_type": "Bearer", "expires_in": 3600}
			if field == "refresh_token" {
				response[field] = "rotated"
			}
			if field == "token_type" {
				response[field] = "Different"
			}
			endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode(response)
			}))
			defer endpoint.Close()
			cfg := &oauth2.Config{Endpoint: oauth2.Endpoint{TokenURL: endpoint.URL, AuthStyle: oauth2.AuthStyleInParams}}
			storeSession(t, "https://example.com", cfg, &oauth2.Token{AccessToken: "same", RefreshToken: "old", TokenType: "Bearer", Expiry: time.Unix(1, 0)})
			m := NewManager("http://127.0.0.1/v1/oauth/callback")
			m.Configure(map[string]string{"work/x": "https://example.com/mcp"})
			src, err := m.TokenSource(context.Background(), "work/x", "https://example.com/mcp")
			if err != nil {
				t.Fatal(err)
			}
			tok, err := src.Token()
			if err != nil {
				t.Fatal(err)
			}
			saved, err := vault.Load("work/x")
			if err != nil {
				t.Fatal(err)
			}
			if saved.Token.RefreshToken != tok.RefreshToken || !saved.Token.Expiry.Equal(tok.Expiry) || saved.Token.TokenType != tok.TokenType {
				t.Fatalf("refreshed %s not persisted: saved=%+v returned=%+v", field, saved.Token, tok)
			}
		})
	}
}

func TestTokenSourceRejectsStaleOrigin(t *testing.T) {
	keyring.MockInit()
	storeSession(t, "https://example.com", &oauth2.Config{}, &oauth2.Token{AccessToken: "bound", Expiry: time.Now().Add(time.Hour)})
	m := NewManager("http://127.0.0.1/v1/oauth/callback")
	m.Configure(map[string]string{"work/x": "https://example.com/mcp"})
	if signedIn, err := m.State("work/x"); err != nil || !signedIn {
		t.Fatalf("invalid URL discarded the stored session: %v %v", signedIn, err)
	}
	for _, rawURL := range []string{"https://other.example/mcp", "not a URL"} {
		if src, err := m.TokenSource(context.Background(), "work/x", rawURL); !errors.Is(err, ErrSignedOut) || src != nil {
			t.Fatalf("stale origin accepted: %q %v %v", rawURL, src, err)
		}
	}
	if src, err := m.TokenSource(context.Background(), "work/x", "https://EXAMPLE.com:443/other"); err != nil || src == nil {
		t.Fatalf("same origin rejected: %v %v", src, err)
	}
	storeSession(t, "not a URL", &oauth2.Config{}, &oauth2.Token{AccessToken: "unbound", Expiry: time.Now().Add(time.Hour)})
	m.Configure(map[string]string{"work/x": "not a URL"})
	if src, err := m.TokenSource(context.Background(), "work/x", "also not a URL"); !errors.Is(err, ErrSignedOut) || src != nil {
		t.Fatalf("invalid origin accepted: %v %v", src, err)
	}
}

func TestUnboundSessionRequiresSignIn(t *testing.T) {
	keyring.MockInit()
	if err := vault.Save("work/x", vault.NewSession(&oauth2.Config{}, &oauth2.Token{AccessToken: "legacy"})); err != nil {
		t.Fatal(err)
	}
	m := NewManager("http://127.0.0.1/v1/oauth/callback")
	m.Configure(map[string]string{"work/x": "https://example.com/mcp"})
	if signedIn, err := m.State("work/x"); err != nil || signedIn {
		t.Fatalf("unbound legacy session accepted: %v %v", signedIn, err)
	}
	if src, err := m.TokenSource(context.Background(), "work/x", "https://example.com/mcp"); err != nil || src != nil {
		t.Fatalf("unbound session handed out: %v %v", src, err)
	}
}

func TestSaveFailureRetriesBeforeUse(t *testing.T) {
	keyring.MockInit()
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"access_token":"new","refresh_token":"rotated","token_type":"Bearer","expires_in":3600}`))
	}))
	defer endpoint.Close()
	cfg := &oauth2.Config{Endpoint: oauth2.Endpoint{TokenURL: endpoint.URL, AuthStyle: oauth2.AuthStyleInParams}}
	storeSession(t, "https://example.com", cfg, &oauth2.Token{AccessToken: "old", RefreshToken: "old", Expiry: time.Unix(1, 0)})
	m := NewManager("http://127.0.0.1/v1/oauth/callback")
	m.Configure(map[string]string{"work/x": "https://example.com/mcp"})
	src, err := m.TokenSource(context.Background(), "work/x", "https://example.com/mcp")
	if err != nil {
		t.Fatal(err)
	}
	keyring.MockInitWithError(errors.New("locked"))
	if tok, err := src.Token(); err == nil || tok != nil {
		t.Fatalf("token used despite failed save: %v %v", tok, err)
	}
	if _, err := m.State("work/x"); err == nil {
		t.Fatal("failed credential write not exposed in status")
	}
	keyring.MockInit()
	m.Configure(map[string]string{"work/x": "https://example.com/mcp"})
	if _, err := src.Token(); err != nil {
		t.Fatal(err)
	}
	if signedIn, err := m.State("work/x"); err != nil || !signedIn {
		t.Fatalf("successful retry did not restore status: %v %v", signedIn, err)
	}
	saved, err := vault.Load("work/x")
	if err != nil || saved == nil || saved.Token.RefreshToken != "rotated" {
		t.Fatalf("failed save not retried: %v %v", saved, err)
	}
}

// A sign-in the config refuses to commit leaves nothing in the Keychain.
func TestRefusedSignInIsDeleted(t *testing.T) {
	keyring.MockInit()
	m := NewManager("http://127.0.0.1/v1/oauth/callback")
	var id string
	_, err := m.signIn(context.Background(), "https://example.com:443", &oauth2.Config{}, &oauth2.Token{AccessToken: "new"}, func(saved string) error {
		id = saved
		if stored, err := vault.Load(id); err != nil || stored == nil {
			t.Fatalf("setup: not saved before commit: %v", err)
		}
		return errors.New("server changed during sign-in")
	})
	if err == nil {
		t.Fatal("refused commit succeeded")
	}
	if stored, err := vault.Load(id); err != nil || stored != nil {
		t.Fatalf("refused sign-in kept: %v %v", stored, err)
	}
}

// The session is saved before the state refers to it: a session the store
// cannot save is never committed.
func TestSessionSavedBeforeCommit(t *testing.T) {
	keyring.MockInitWithError(errors.New("keychain locked"))
	defer keyring.MockInit()
	m := NewManager("http://127.0.0.1/v1/oauth/callback")
	committed := false
	_, err := m.signIn(context.Background(), "https://example.com:443", &oauth2.Config{}, &oauth2.Token{AccessToken: "new"}, func(string) error {
		committed = true
		return nil
	})
	if err == nil || committed {
		t.Fatalf("committed a session that was never saved: %v", err)
	}
}
