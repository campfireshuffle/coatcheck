// Package auth signs in to upstream MCP servers once per profile and server,
// and hands out refreshing token sources to the proxy.
package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os/exec"
	"sync"
	"time"

	mcpauth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"golang.org/x/oauth2"

	"github.com/campfireshuffle/coatcheck/internal/vault"
)

// ErrNoAuthNeeded means the upstream server answered without asking for a token.
var ErrNoAuthNeeded = errors.New("server does not require sign-in")

var ErrSignedOut = errors.New("sign-in needed")

type account struct {
	origin  string
	session *vault.Session
	err     error
	handler *mcpauth.AuthorizationCodeHandler
}

type Manager struct {
	redirectURL string
	client      *http.Client

	mu       sync.Mutex
	accounts map[string]*account
	pending  map[string]chan *mcpauth.AuthorizationResult
}

func NewManager(redirectURL string) *Manager {
	return &Manager{
		redirectURL: redirectURL,
		client:      &http.Client{Timeout: 30 * time.Second},
		accounts:    map[string]*account{},
		pending:     map[string]chan *mcpauth.AuthorizationResult{},
	}
}

// Configure loads status before serving requests and invalidates replaced targets.
// Accounts live until logout, removal, or an origin change; reload retries store errors.
func (m *Manager) Configure(targets map[string]string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for key, a := range m.accounts {
		if rawURL, ok := targets[key]; !ok || vault.Origin(rawURL) != a.origin {
			delete(m.accounts, key)
			if err := vault.Delete(key); err != nil && ok {
				m.accounts[key] = &account{origin: vault.Origin(rawURL), err: err}
			}
		} else if a.err != nil && a.handler == nil {
			delete(m.accounts, key)
		}
	}
	for key, rawURL := range targets {
		m.account(key, vault.Origin(rawURL))
	}
}

// account is called with m.mu held. Unbound legacy sessions require a new sign-in.
func (m *Manager) account(key, origin string) *account {
	if a := m.accounts[key]; a != nil {
		return a
	}
	a := &account{origin: origin}
	m.accounts[key] = a
	a.session, a.err = vault.Load(key)
	if a.err == nil && a.session != nil && a.session.ResourceOrigin != origin {
		a.session = nil
		a.err = vault.Delete(key)
	}
	return a
}

// TokenSource returns a session only for the resource origin it was issued for.
func (m *Manager) TokenSource(ctx context.Context, key, serverURL string) (oauth2.TokenSource, error) {
	h, err := m.handler(key, vault.Origin(serverURL))
	if err != nil {
		return nil, err
	}
	return h.TokenSource(ctx)
}

// State reads the startup-loaded session state without accessing the Keychain.
func (m *Manager) State(key string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a := m.accounts[key]
	if a == nil {
		return false, nil
	}
	return a.session != nil, a.err
}

// Login runs the browser sign-in flow for key against serverURL.
func (m *Manager) Login(ctx context.Context, key, serverURL string) error {
	h, err := m.handler(key, vault.Origin(serverURL))
	if err != nil {
		return err
	}
	req, resp, err := m.probe(ctx, serverURL)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != http.StatusForbidden {
		resp.Body.Close()
		return ErrNoAuthNeeded
	}
	return h.Authorize(ctx, req, resp)
}

// Logout forgets the stored session for key.
func (m *Manager) Logout(key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	a := m.accounts[key]
	if a == nil {
		return vault.Delete(key)
	}
	// Replacing the account fences off token sources and callbacks already in flight.
	next := &account{origin: a.origin}
	m.accounts[key] = next
	next.err = vault.Delete(key)
	return next.err
}

// Callback receives the OAuth redirect and completes a pending sign-in.
func (m *Manager) Callback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	state := q.Get("state")
	m.mu.Lock()
	ch := m.pending[state]
	delete(m.pending, state)
	m.mu.Unlock()
	if ch == nil {
		http.Error(w, "This sign-in link has expired. Start again from coatcheck.", http.StatusBadRequest)
		return
	}
	if e := q.Get("error"); e != "" {
		close(ch)
		http.Error(w, "Sign-in was refused: "+e, http.StatusBadRequest)
		return
	}
	ch <- &mcpauth.AuthorizationResult{Code: q.Get("code"), State: state, Iss: q.Get("iss")}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprint(w, `<!doctype html><title>Signed in</title><body style="font:16px system-ui;padding:3rem">Signed in. You can close this tab.</body>`)
}

func (m *Manager) handler(key, origin string) (*mcpauth.AuthorizationCodeHandler, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if origin == "" {
		return nil, ErrSignedOut
	}
	a := m.account(key, origin)
	if a.origin != origin {
		return nil, ErrSignedOut
	}
	if a.handler != nil {
		return a.handler, nil
	}
	if a.err != nil {
		return nil, fmt.Errorf("read keychain: %w", a.err)
	}
	var initial oauth2.TokenSource
	if stored := a.session; stored != nil {
		ctx := context.WithValue(context.Background(), oauth2.HTTPClient, m.client)
		initial = m.saving(key, a, stored.Config(), stored.Token, stored.Config().TokenSource(ctx, stored.Token))
	}
	h, err := mcpauth.NewAuthorizationCodeHandler(&mcpauth.AuthorizationCodeHandlerConfig{
		DynamicClientRegistrationConfig: &mcpauth.DynamicClientRegistrationConfig{
			Metadata: &oauthex.ClientRegistrationMetadata{
				ClientName:              "Coatcheck",
				RedirectURIs:            []string{m.redirectURL},
				GrantTypes:              []string{"authorization_code", "refresh_token"},
				ResponseTypes:           []string{"code"},
				TokenEndpointAuthMethod: "none",
			},
		},
		RedirectURL:              m.redirectURL,
		AuthorizationCodeFetcher: m.fetchCode,
		RequestRefreshToken:      true,
		Client:                   m.client,
		InitialTokenSource:       initial,
		NewTokenSource: func(ctx context.Context, cfg *oauth2.Config, tok *oauth2.Token) (oauth2.TokenSource, error) {
			m.mu.Lock()
			defer m.mu.Unlock()
			if m.accounts[key] != a {
				return nil, ErrSignedOut
			}
			session := vault.NewSession(cfg, tok)
			session.ResourceOrigin = origin
			if err := vault.Save(key, session); err != nil {
				a.err = err
				return nil, fmt.Errorf("save to keychain: %w", err)
			}
			a.err = nil
			a.session = session
			// The flow's context ends with the sign-in request; refreshes outlive it.
			return m.saving(key, a, cfg, tok, cfg.TokenSource(context.WithoutCancel(ctx), tok)), nil
		},
	})
	if err != nil {
		return nil, err
	}
	a.handler = h
	return h, nil
}

func (m *Manager) fetchCode(ctx context.Context, args *mcpauth.AuthorizationArgs) (*mcpauth.AuthorizationResult, error) {
	u, err := url.Parse(args.URL)
	if err != nil {
		return nil, err
	}
	state := u.Query().Get("state")
	ch := make(chan *mcpauth.AuthorizationResult, 1)
	m.mu.Lock()
	m.pending[state] = ch
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.pending, state)
		m.mu.Unlock()
	}()

	if err := exec.Command("open", args.URL).Run(); err != nil {
		return nil, fmt.Errorf("open browser: %w (visit %s)", err, args.URL)
	}
	select {
	case res, ok := <-ch:
		if !ok {
			return nil, errors.New("sign-in was refused")
		}
		return res, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// probe sends an unauthenticated initialize so the server answers with its
// WWW-Authenticate challenge, which starts discovery.
func (m *Manager) probe(ctx context.Context, serverURL string) (*http.Request, *http.Response, error) {
	body := []byte(`{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"coatcheck","version":"0"}}}`)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, serverURL, bytes.NewReader(body))
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := m.client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	return req, resp, nil
}

// saving persists refreshed tokens so restarts keep the newest refresh token.
func (m *Manager) saving(key string, a *account, cfg *oauth2.Config, initial *oauth2.Token, src oauth2.TokenSource) oauth2.TokenSource {
	last, _ := json.Marshal(vault.NewSession(cfg, initial))
	return &savingSource{manager: m, account: a, key: key, cfg: cfg, src: src, last: string(last)}
}

type savingSource struct {
	manager *Manager
	account *account
	key     string
	cfg     *oauth2.Config
	src     oauth2.TokenSource
	mu      sync.Mutex
	last    string
}

func (s *savingSource) Token() (*oauth2.Token, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tok, err := s.src.Token()
	if err != nil {
		return nil, err
	}
	session := vault.NewSession(s.cfg, tok)
	raw, err := json.Marshal(session)
	if err != nil {
		return nil, err
	}
	if string(raw) != s.last {
		m := s.manager
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.accounts[s.key] != s.account {
			// A request already in flight may finish, but cannot restore a session.
			return tok, nil
		}
		session.ResourceOrigin = s.account.origin
		if err := vault.Save(s.key, session); err != nil {
			s.account.err = err
			return nil, fmt.Errorf("save refreshed token: %w", err)
		}
		s.account.err = nil
		s.account.session = session
		s.last = string(raw)
	}
	return tok, nil
}
