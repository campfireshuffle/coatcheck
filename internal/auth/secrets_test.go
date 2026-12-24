package auth

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/vault"
)

// A secret is set and cleared, and only whether it is set is ever told.
func TestSecretIsWriteOnly(t *testing.T) {
	m, _ := newManager(t, "http://127.0.0.1/cb")
	const url = "https://example.com/mcp"
	if err := m.SetSecret(serverID, url, "client", "client_secret", "typed"); err != nil {
		t.Fatal(err)
	}
	if set, err := m.HasSecret(serverID, url, "client", "client_secret"); err != nil || !set {
		t.Fatalf("HasSecret = %v %v", set, err)
	}
	if set, _ := m.HasSecret(serverID, "https://other.example/mcp", "client", "client_secret"); set {
		t.Fatal("another origin has the secret")
	}
	if set, _ := m.HasSecret(serverID, url, "other", "client_secret"); set {
		t.Fatal("another client has the secret")
	}
	if err := m.ForgetSecrets(serverID); err != nil {
		t.Fatal(err)
	}
	if set, _ := m.HasSecret(serverID, url, "client", "client_secret"); set {
		t.Fatal("a forgotten secret is set")
	}
}

// A refresh sends the client secret the secret store holds now, never a
// copy the sign-in kept: cleared, it is not sent; rotated, the new one is,
// and is bound to the sign-in's authorization server; for another client,
// or bound to another authorization server, none is. The same holds after
// a restart, and the saved sign-in holds no secret.
func TestRefreshSendsTheSecretAsItIsNow(t *testing.T) {
	mine := Client{ID: "mine"}
	for _, tc := range []struct {
		name   string
		change func(t *testing.T, m *Manager, store *vault.Store, p *provider)
		sent   string
	}{
		{"kept", func(*testing.T, *Manager, *vault.Store, *provider) {}, "S-OLD"},
		{"cleared", func(t *testing.T, m *Manager, _ *vault.Store, p *provider) {
			m.SetSecret(serverID, p.URL, mine.ID, vault.ClientSecret, "")
		}, ""},
		{"rotated", func(t *testing.T, m *Manager, _ *vault.Store, p *provider) {
			m.SetSecret(serverID, p.URL, mine.ID, vault.ClientSecret, "S-NEW")
		}, "S-NEW"},
		{"another client", func(t *testing.T, m *Manager, _ *vault.Store, p *provider) {
			m.KeepSecrets(serverID, p.URL+"/mcp", config.SignIn{ClientID: "other"})
		}, ""},
		{"api_key added", func(t *testing.T, m *Manager, _ *vault.Store, p *provider) {
			m.KeepSecrets(serverID, p.URL+"/mcp", config.SignIn{APIKey: "Authorization"})
			m.KeepSecrets(serverID, p.URL+"/mcp", config.SignIn{ClientID: mine.ID})
		}, ""},
		{"bound elsewhere", func(t *testing.T, m *Manager, store *vault.Store, p *provider) {
			m.SetSecret(serverID, p.URL, mine.ID, vault.ClientSecret, "S-NEW")
			store.BindIssuer(serverID, owner(p.URL, mine.ID), "S-NEW", "https://elsewhere.example")
		}, ""},
	} {
		for _, restart := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/restart=%v", tc.name, restart), func(t *testing.T) {
				p := newProvider(t, &provider{})
				m, store := newManager(t, defaultRedirect, p.URL+"/mcp")
				m.SetSecret(serverID, p.URL, mine.ID, vault.ClientSecret, "S-OLD")
				if err := p.login(t, m, mine); err != nil || p.basic != "S-OLD" {
					t.Fatalf("Login = %v, secret %q", err, p.basic)
				}
				saved, _ := store.Load(serverID)
				if raw, _ := json.Marshal(saved); strings.Contains(string(raw), "S-OLD") {
					t.Errorf("the saved sign-in holds the secret")
				}
				tc.change(t, m, store, p)
				if restart {
					m = NewManager(defaultRedirect, store)
					m.Configure(map[string]string{serverID: p.URL + "/mcp"})
				}
				src, err := m.TokenSource(context.Background(), serverID, p.URL+"/mcp")
				if src == nil || err != nil {
					if tc.name == "api_key added" {
						return // the sign-in ended with it
					}
					t.Fatalf("TokenSource = %v, %v", src, err)
				}
				p.mu.Lock()
				p.basic, p.token = "", nil
				p.mu.Unlock()
				tok, _ := src.Token()
				src.Renew(tok)
				if p.token == nil || p.token.Get("grant_type") != "refresh_token" {
					t.Fatalf("no refresh: %v", p.token)
				}
				if got := cmp.Or(p.basic, p.token.Get("client_secret")); got != tc.sent {
					t.Fatalf("refresh sent secret %q, want %q", got, tc.sent)
				}
				if tc.sent == "S-NEW" {
					if _, bound, _ := store.ClientSecret(serverID, owner(p.URL, mine.ID)); bound != p.URL {
						t.Fatalf("the rotated secret is bound to %q, want %s", bound, p.URL)
					}
				}
			})
		}
	}
}

// A client secret is bound to an authorization server once it is sent
// there: a code exchange the server refuses binds it all the same.
func TestClientSecretIsBoundOnceSent(t *testing.T) {
	mine := Client{ID: "mine"}
	p := newProvider(t, &provider{refuseCode: true})
	m, store := newManager(t, defaultRedirect, p.URL+"/mcp")
	m.SetSecret(serverID, p.URL, mine.ID, vault.ClientSecret, "typed")
	if err := p.login(t, m, mine); err == nil || p.basic != "typed" {
		t.Fatalf("Login = %v, secret %q: want a refused exchange that sent it", err, p.basic)
	}
	if _, bound, _ := store.ClientSecret(serverID, owner(p.URL, mine.ID)); bound != p.URL {
		t.Fatalf("bound to %q after it was sent, want %s", bound, p.URL)
	}
}

// Adding api_key to a server ends its OAuth sign-in: the file is deleted,
// so removing api_key again does not bring the sign-in back.
func TestAPIKeyEndsTheSignIn(t *testing.T) {
	p := newProvider(t, &provider{dcr: true})
	m, err := p.signIn(t, Client{}, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.KeepSecrets(serverID, p.URL+"/mcp", config.SignIn{APIKey: "Authorization"}); err != nil {
		t.Fatal(err)
	}
	m.KeepSecrets(serverID, p.URL+"/mcp", config.SignIn{})
	m.Configure(map[string]string{serverID: p.URL + "/mcp"})
	if signedIn, _, _ := m.State(serverID); signedIn {
		t.Fatal("still signed in after api_key was added")
	}
	if saved, _ := m.store.Load(serverID); saved != nil {
		t.Fatal("the sign-in's file outlived api_key")
	}
}

// A client secret that registration issued (RFC 7591 §3.2.1) is the
// sign-in's: it is sent on the code exchange and on every refresh, after a
// restart too, and goes with the sign-in. The secret store never holds it.
func TestRegisteredSecretIsTheSignIns(t *testing.T) {
	for _, restart := range []bool{false, true} {
		t.Run(fmt.Sprintf("restart=%v", restart), func(t *testing.T) {
			p := hooked(t, &provider{dcr: true}, func(w http.ResponseWriter, r *http.Request) bool {
				if r.URL.Path != "/register" {
					return false
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusCreated)
				json.NewEncoder(w).Encode(map[string]any{"client_id": "registered", "client_secret": "DCR-S", "token_endpoint_auth_method": "client_secret_basic"})
				return true
			})
			m, err := p.signIn(t, Client{}, "")
			if err != nil || p.basic != "DCR-S" {
				t.Fatalf("Login = %v, code exchange sent %q, want DCR-S", err, p.basic)
			}
			if set, _ := m.HasSecret(serverID, p.URL+"/mcp", "registered", vault.ClientSecret); set {
				t.Fatal("the secret store holds the registered secret")
			}
			if restart {
				store := m.store
				m = NewManager(defaultRedirect, store)
				m.Configure(map[string]string{serverID: p.URL + "/mcp"})
			}
			src, err := m.TokenSource(context.Background(), serverID, p.URL+"/mcp")
			if src == nil || err != nil {
				t.Fatalf("TokenSource = %v %v", src, err)
			}
			p.mu.Lock()
			p.basic, p.token = "", nil
			p.mu.Unlock()
			tok, _ := src.Token()
			src.Renew(tok)
			if p.token == nil || p.token.Get("grant_type") != "refresh_token" {
				t.Fatalf("no refresh: %v", p.token)
			}
			if got := cmp.Or(p.basic, p.token.Get("client_secret")); got != "DCR-S" {
				t.Fatalf("refresh sent secret %q, want the registered DCR-S", got)
			}
			if saved, _ := m.store.Load(serverID); saved == nil || !strings.Contains(fmt.Sprint(*saved), "DCR-S") {
				t.Fatal("the refreshed sign-in's file lost its registered secret")
			}
			m.SignOut(serverID)
			if saved, _ := m.store.Load(serverID); saved != nil {
				t.Fatal("the registered secret outlived its sign-in")
			}
		})
	}
}

// Adding api_key while a sign-in waits on the browser ends that sign-in
// too: it saves nothing, and removing api_key does not bring it back.
func TestAPIKeyEndsASignInInFlight(t *testing.T) {
	p := newProvider(t, &provider{dcr: true})
	m, store := newManager(t, defaultRedirect, p.URL+"/mcp")
	m.open = func(ctx context.Context, link string) error {
		if err := m.KeepSecrets(serverID, p.URL+"/mcp", config.SignIn{APIKey: "Authorization"}); err != nil {
			t.Fatal(err)
		}
		m.Configure(map[string]string{serverID: p.URL + "/mcp"})
		u, _ := url.Parse(link)
		q := url.Values{"code": {"c"}, "state": {u.Query().Get("state")}}
		m.Callback(httptest.NewRecorder(), httptest.NewRequest("GET", m.redirectURL+"?"+q.Encode(), nil))
		return nil
	}
	if err := m.Login(context.Background(), serverID, p.URL+"/mcp", Client{}); !errors.Is(err, errServerChanged) {
		t.Fatalf("a sign-in begun before api_key was added: Login = %v, want %v", err, errServerChanged)
	}
	if saved, _ := store.Load(serverID); saved != nil {
		t.Fatal("a sign-in begun before api_key was added saved its file")
	}
	m.KeepSecrets(serverID, p.URL+"/mcp", config.SignIn{})
	m.Configure(map[string]string{serverID: p.URL + "/mcp"})
	if signedIn, _, _ := m.State(serverID); signedIn {
		t.Fatal("signed in after api_key was added and removed")
	}
}

// A client secret cleared, rotated or deleted while the browser is open,
// by a secret edit, a client_id change, api_key or the server's removal,
// is never sent in that sign-in's code exchange: the sign-in ends, unsaved,
// as a server changed during sign-in.
func TestChangedSecretEndsASignInInFlight(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(m *Manager, serverURL string)
	}{
		{"cleared", func(m *Manager, serverURL string) { m.SetSecret(serverID, serverURL, "mine", vault.ClientSecret, "") }},
		{"rotated", func(m *Manager, serverURL string) {
			m.SetSecret(serverID, serverURL, "mine", vault.ClientSecret, "new")
		}},
		{"client_id changed", func(m *Manager, serverURL string) {
			m.KeepSecrets(serverID, serverURL, config.SignIn{ClientID: "other"})
		}},
		{"server removed", func(m *Manager, serverURL string) {
			m.ForgetSecrets(serverID)
			m.Configure(map[string]string{})
		}},
		{"api_key added", func(m *Manager, serverURL string) {
			m.KeepSecrets(serverID, serverURL, config.SignIn{APIKey: "Authorization"})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newProvider(t, &provider{})
			m, store := newManager(t, defaultRedirect, p.URL+"/mcp")
			m.SetSecret(serverID, p.URL+"/mcp", "mine", vault.ClientSecret, "old")
			m.open = func(ctx context.Context, link string) error {
				tc.change(m, p.URL+"/mcp")
				u, _ := url.Parse(link)
				q := url.Values{"code": {"c"}, "state": {u.Query().Get("state")}}
				m.Callback(httptest.NewRecorder(), httptest.NewRequest("GET", m.redirectURL+"?"+q.Encode(), nil))
				return nil
			}
			err := m.Login(context.Background(), serverID, p.URL+"/mcp", Client{ID: "mine"})
			if p.basic != "" || p.token.Get("client_secret") != "" {
				t.Fatalf("the code exchange sent secret %q %q", p.basic, p.token.Get("client_secret"))
			}
			if !errors.Is(err, errServerChanged) {
				t.Fatalf("Login = %v, want %v", err, errServerChanged)
			}
			if saved, _ := store.Load(serverID); saved != nil {
				t.Fatal("the sign-in saved its file")
			}
		})
	}
}

// A client secret rotated while the code exchange is under way ends the
// sign-in: the exchange sent the secret the store held when it began, and
// the session it got is not saved.
func TestSecretChangedDuringTheExchangeEndsTheSignIn(t *testing.T) {
	var m *Manager
	var p *provider
	p = hooked(t, &provider{}, func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path == "/token" {
			m.SetSecret(serverID, p.URL+"/mcp", "mine", vault.ClientSecret, "new")
		}
		return false
	})
	m, store := newManager(t, defaultRedirect, p.URL+"/mcp")
	m.SetSecret(serverID, p.URL+"/mcp", "mine", vault.ClientSecret, "old")
	if err := p.login(t, m, Client{ID: "mine"}); err == nil || p.basic != "old" {
		t.Fatalf("Login = %v, secret %q: want the exchange to send old and the sign-in to end", err, p.basic)
	}
	if saved, _ := store.Load(serverID); saved != nil {
		t.Fatal("the sign-in saved its file")
	}
}

// A server whose URL moves to another path at the same origin keeps its
// sign-in, and its refresh names the resource the token was issued for.
func TestPathChangeKeepsTheSignIn(t *testing.T) {
	p := newProvider(t, &provider{dcr: true})
	m, err := p.signIn(t, Client{}, "")
	if err != nil {
		t.Fatal(err)
	}
	moved := p.URL + "/v2/mcp"
	if err := m.Moved(serverID, moved); err != nil {
		t.Fatal(err)
	}
	m.Configure(map[string]string{serverID: moved})
	src, err := m.TokenSource(context.Background(), serverID, moved)
	if src == nil || err != nil {
		t.Fatalf("TokenSource after a path change = %v, %v", src, err)
	}
	tok, _ := src.Token()
	if _, err := src.Renew(tok); err != nil || p.token.Get("resource") != p.URL+"/mcp" {
		t.Fatalf("Renew = %v, resource %q, want %s", err, p.token.Get("resource"), p.URL+"/mcp")
	}
}
