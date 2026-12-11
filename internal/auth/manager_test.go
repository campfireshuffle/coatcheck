package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/campfireshuffle/coatcheck/internal/vault"
	"github.com/zalando/go-keyring"
	"golang.org/x/oauth2"
)

const serverID = "0190a4b2-7c3d-7e4f-8a5b-6c7d8e9f0a1b"

// newManager is a manager with an empty store whose one server, serverID,
// is at serverURL, if given.
func newManager(t *testing.T, redirectURL string, serverURL ...string) (*Manager, *vault.Store) {
	t.Helper()
	keyring.MockInit()
	store := vault.NewStore(filepath.Join(t.TempDir(), "sessions"))
	m := NewManager(redirectURL, store)
	if len(serverURL) > 0 {
		m.Configure(map[string]string{serverID: serverURL[0]})
	}
	return m, store
}

func storeSession(t *testing.T, store *vault.Store, origin string, cfg *oauth2.Config, tok *oauth2.Token) {
	t.Helper()
	session := vault.NewSession(cfg, tok)
	session.ResourceOrigin = vault.Origin(origin)
	if err := store.Save(serverID, session); err != nil {
		t.Fatal(err)
	}
}

func TestPersistEveryTokenField(t *testing.T) {
	for _, field := range []string{"refresh_token", "expiry", "token_type"} {
		t.Run(field, func(t *testing.T) {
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
			m, store := newManager(t, "http://127.0.0.1/v1/oauth/callback")
			cfg := &oauth2.Config{Endpoint: oauth2.Endpoint{TokenURL: endpoint.URL, AuthStyle: oauth2.AuthStyleInParams}}
			storeSession(t, store, "https://example.com", cfg, &oauth2.Token{AccessToken: "same", RefreshToken: "old", TokenType: "Bearer", Expiry: time.Unix(1, 0)})
			m.Configure(map[string]string{serverID: "https://example.com/mcp"})
			src, err := m.TokenSource(context.Background(), serverID, "https://example.com/mcp")
			if err != nil {
				t.Fatal(err)
			}
			tok, err := src.Token()
			if err != nil {
				t.Fatal(err)
			}
			saved, err := store.Load(serverID)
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
	m, store := newManager(t, "http://127.0.0.1/v1/oauth/callback")
	storeSession(t, store, "https://example.com", &oauth2.Config{}, &oauth2.Token{AccessToken: "bound", Expiry: time.Now().Add(time.Hour)})
	m.Configure(map[string]string{serverID: "https://example.com/mcp"})
	if signedIn, why, err := m.State(serverID); err != nil || !signedIn || why != nil {
		t.Fatalf("the stored session was not read: %v %v", signedIn, err)
	}
	for _, rawURL := range []string{"https://other.example/mcp", "not a URL"} {
		if src, err := m.TokenSource(context.Background(), serverID, rawURL); !errors.Is(err, ErrSignedOut) || src != nil {
			t.Fatalf("stale origin accepted: %q %v %v", rawURL, src, err)
		}
	}
	if src, err := m.TokenSource(context.Background(), serverID, "https://EXAMPLE.com:443/other"); err != nil || src == nil {
		t.Fatalf("same origin rejected: %v %v", src, err)
	}
	m.Configure(map[string]string{serverID: "not a URL"})
	storeSession(t, store, "not a URL", &oauth2.Config{}, &oauth2.Token{AccessToken: "unbound", Expiry: time.Now().Add(time.Hour)})
	m.Configure(map[string]string{serverID: "not a URL"})
	if src, err := m.TokenSource(context.Background(), serverID, "also not a URL"); !errors.Is(err, ErrSignedOut) || src != nil {
		t.Fatalf("invalid origin accepted: %v %v", src, err)
	}
}

// A file signed in to another origin is never handed out, nor deleted.
func TestUnboundSessionRequiresSignIn(t *testing.T) {
	m, store := newManager(t, "http://127.0.0.1/v1/oauth/callback")
	if err := store.Save(serverID, vault.NewSession(&oauth2.Config{}, &oauth2.Token{AccessToken: "unbound"})); err != nil {
		t.Fatal(err)
	}
	m.Configure(map[string]string{serverID: "https://example.com/mcp"})
	if signedIn, _, err := m.State(serverID); err != nil || signedIn {
		t.Fatalf("unbound session accepted: %v %v", signedIn, err)
	}
	if src, err := m.TokenSource(context.Background(), serverID, "https://example.com/mcp"); err != nil || src != nil {
		t.Fatalf("unbound session handed out: %v %v", src, err)
	}
	if saved, _ := store.Load(serverID); saved == nil {
		t.Fatal("the unbound session is deleted")
	}
}

// A damaged file asks for a new sign-in; it is no credential store failure.
func TestDamagedSessionNeedsSignIn(t *testing.T) {
	keyring.MockInit()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, serverID), []byte("junk"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := NewManager("http://127.0.0.1/v1/oauth/callback", vault.NewStore(dir))
	m.Configure(map[string]string{serverID: "https://example.com/mcp"})
	signedIn, refused, err := m.State(serverID)
	if signedIn || err != nil || refused == nil || refused.Cause != "stored sign-in is damaged" || refused.Detail != "sign in again" {
		t.Fatalf("State = %v %#v %v", signedIn, refused, err)
	}
	if _, err := m.TokenSource(context.Background(), serverID, "https://example.com/mcp"); !errors.Is(err, ErrSignedOut) {
		t.Fatalf("TokenSource = %v", err)
	}
}

func TestUnsavedTokenIsSavedLater(t *testing.T) {
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"access_token":"new","refresh_token":"rotated","token_type":"Bearer","expires_in":3600}`))
	}))
	defer endpoint.Close()
	keyring.MockInit()
	dir := t.TempDir()
	store := vault.NewStore(dir)
	m := NewManager("http://127.0.0.1/v1/oauth/callback", store)
	cfg := &oauth2.Config{Endpoint: oauth2.Endpoint{TokenURL: endpoint.URL, AuthStyle: oauth2.AuthStyleInParams}}
	storeSession(t, store, "https://example.com", cfg, &oauth2.Token{AccessToken: "old", RefreshToken: "old", Expiry: time.Unix(1, 0)})
	m.Configure(map[string]string{serverID: "https://example.com/mcp"})
	src, err := m.TokenSource(context.Background(), serverID, "https://example.com/mcp")
	if err != nil {
		t.Fatal(err)
	}
	os.Chmod(dir, 0o500)
	t.Cleanup(func() { os.Chmod(dir, 0o700) })
	if tok, err := src.Token(); err != nil || tok.AccessToken != "new" {
		t.Fatalf("refreshed token not used after a failed save: %v %v", tok, err)
	}
	if signedIn, why, err := m.State(serverID); !signedIn || err != nil || why == nil || why.Cause != "could not save the sign-in" {
		t.Fatalf("failed save not shown in status: %v %#v %v", signedIn, why, err)
	}
	os.Chmod(dir, 0o700)
	m.Configure(map[string]string{serverID: "https://example.com/mcp"})
	if _, err := src.Token(); err != nil {
		t.Fatal(err)
	}
	if signedIn, why, err := m.State(serverID); err != nil || !signedIn || why != nil {
		t.Fatalf("successful retry did not restore status: %v %v", signedIn, err)
	}
	saved, err := store.Load(serverID)
	if err != nil || saved == nil || saved.Token.RefreshToken != "rotated" {
		t.Fatalf("failed save not retried: %v %v", saved, err)
	}
}

// A sign-in that finishes after its server was removed or moved writes nothing.
func TestSignInAfterChangeIsRefused(t *testing.T) {
	for name, after := range map[string]map[string]string{
		"removed": {},
		"moved":   {serverID: "https://other.example/mcp"},
	} {
		t.Run(name, func(t *testing.T) {
			m, store := newManager(t, "http://127.0.0.1/v1/oauth/callback", "https://example.com/mcp")
			m.mu.Lock()
			a := m.accounts[serverID]
			m.mu.Unlock()
			m.Configure(after)
			if err := m.signIn(context.Background(), serverID, a, "https://example.com/mcp", &grant{cfg: &oauth2.Config{}, token: &oauth2.Token{AccessToken: "new"}}); !errors.Is(err, errServerChanged) {
				t.Fatalf("signIn = %v", err)
			}
			if saved, _ := store.Load(serverID); saved != nil {
				t.Fatal("the refused sign-in was saved")
			}
		})
	}
}

// A refresh that started before a sign-out, or before its server was
// removed, finishes but never writes the file back.
func TestRefreshAfterSignOut(t *testing.T) {
	for name, signOut := range map[string]func(*Manager) error{
		"sign-out": func(m *Manager) error { return m.SignOut(serverID) },
		"removed":  func(m *Manager) error { m.Configure(map[string]string{}); return nil },
	} {
		t.Run(name, func(t *testing.T) {
			entered, release := make(chan struct{}), make(chan struct{})
			endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				close(entered)
				<-release
				w.Header().Set("Content-Type", "application/json")
				w.Write([]byte(`{"access_token":"new","refresh_token":"rotated","token_type":"Bearer","expires_in":3600}`))
			}))
			defer endpoint.Close()
			m, store := newManager(t, "http://127.0.0.1/v1/oauth/callback")
			cfg := &oauth2.Config{Endpoint: oauth2.Endpoint{TokenURL: endpoint.URL, AuthStyle: oauth2.AuthStyleInParams}}
			storeSession(t, store, "https://example.com", cfg, &oauth2.Token{AccessToken: "old", RefreshToken: "old", Expiry: time.Unix(1, 0)})
			m.Configure(map[string]string{serverID: "https://example.com/mcp"})
			src, _ := m.TokenSource(context.Background(), serverID, "https://example.com/mcp")
			refreshed := make(chan error, 1)
			go func() { _, err := src.Token(); refreshed <- err }()
			<-entered
			if err := signOut(m); err != nil {
				t.Fatal(err)
			}
			close(release)
			if err := <-refreshed; err != nil {
				t.Fatal(err)
			}
			// Sign-out deletes the file; removal keeps it as it was.
			if saved, _ := store.Load(serverID); saved != nil && (name == "sign-out" || saved.Token.AccessToken != "old") {
				t.Fatal("the refresh wrote the session back")
			}
			if signedIn, _, _ := m.State(serverID); signedIn {
				t.Fatal("still signed in")
			}
		})
	}
}

// The file of a server the config no longer has is kept, unused, and is the
// server's sign-in again when the config has it back.
func TestConfigureKeepsDroppedFiles(t *testing.T) {
	m, store := newManager(t, "http://127.0.0.1/v1/oauth/callback")
	storeSession(t, store, "https://example.com", &oauth2.Config{}, &oauth2.Token{AccessToken: "kept", Expiry: time.Now().Add(time.Hour)})
	targets := map[string]string{serverID: "https://example.com/mcp"}
	m.Configure(targets)
	for _, drop := range []map[string]string{{}, {serverID: "https://other.example/mcp"}} {
		m.Configure(drop)
		if src, _ := m.TokenSource(context.Background(), serverID, drop[serverID]); src != nil {
			t.Fatalf("dropped to %v: handed out", drop)
		}
		m.Configure(targets)
		if signedIn, _, err := m.State(serverID); !signedIn || err != nil {
			t.Fatalf("back from %v: signed in %v, %v", drop, signedIn, err)
		}
	}
}

// A 401 renews once per wait. The wait doubles while renewed tokens are
// rejected, and a token that works meanwhile does not reset it; a renewed
// token the server takes makes the next wait the first.
func TestRenewalBacksOff(t *testing.T) {
	refreshes := 0
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		refreshes++
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"access_token": "access-" + strconv.Itoa(refreshes), "refresh_token": "refresh", "token_type": "Bearer", "expires_in": 3600})
	}))
	defer endpoint.Close()
	m, store := newManager(t, "http://127.0.0.1/v1/oauth/callback")
	cfg := &oauth2.Config{Endpoint: oauth2.Endpoint{TokenURL: endpoint.URL, AuthStyle: oauth2.AuthStyleInParams}}
	storeSession(t, store, "https://example.com", cfg, &oauth2.Token{AccessToken: "revoked", RefreshToken: "refresh", TokenType: "Bearer", Expiry: time.Now().Add(time.Hour)})
	m.Configure(map[string]string{serverID: "https://example.com/mcp"})
	src, err := m.TokenSource(context.Background(), serverID, "https://example.com/mcp")
	if err != nil {
		t.Fatal(err)
	}
	s := src.(*savingSource)
	tok, _ := src.Token()
	renew := func(want error) {
		t.Helper()
		renewed, err := src.Renew(tok)
		if !errors.Is(err, want) {
			t.Fatalf("Renew = %v, want %v", err, want)
		}
		if err == nil {
			tok = renewed
		}
	}
	over := func() { s.retryAt = time.Now() }
	renew(nil)
	src.Accept(tok)
	renew(ErrRenewLater) // revoked again within the wait
	if refreshes != 1 || s.wait != 0 {
		t.Fatalf("%d refreshes, wait %v", refreshes, s.wait)
	}
	over()
	renew(nil)
	src.Reject(tok)
	src.Accept(tok) // another call took the rejected token
	renew(ErrRenewLater)
	if signedIn, why, _ := m.State(serverID); !signedIn || why != nil || refreshes != 2 || s.wait != firstWait {
		t.Fatalf("taken after a rejection: %v %#v, %d refreshes, wait %v", signedIn, why, refreshes, s.wait)
	}
	over()
	renew(nil)
	src.Reject(tok)
	if signedIn, why, _ := m.State(serverID); !signedIn || why == nil || why.Line() != "renewing: server rejected a renewed token" || refreshes != 3 || s.wait != 2*firstWait {
		t.Fatalf("backed off: %v %#v, %d refreshes, wait %v", signedIn, why, refreshes, s.wait)
	}
	over()
	renew(nil)
	src.Accept(tok)
	over()
	renew(nil)
	if refreshes != 5 || s.wait != firstWait {
		t.Fatalf("after a renewal that helped: %d refreshes, wait %v", refreshes, s.wait)
	}
}
