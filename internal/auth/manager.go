// Package auth signs in to upstream MCP servers once per profile and server,
// and hands out refreshing token sources to the proxy.
package auth

import (
	"bytes"
	"context"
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

type Manager struct {
	redirectURL string
	client      *http.Client

	mu       sync.Mutex
	handlers map[string]*mcpauth.AuthorizationCodeHandler
	pending  map[string]chan *mcpauth.AuthorizationResult
}

func NewManager(redirectURL string) *Manager {
	return &Manager{
		redirectURL: redirectURL,
		client:      &http.Client{Timeout: 30 * time.Second},
		handlers:    map[string]*mcpauth.AuthorizationCodeHandler{},
		pending:     map[string]chan *mcpauth.AuthorizationResult{},
	}
}

// TokenSource returns the token source for key, or nil if not signed in.
func (m *Manager) TokenSource(ctx context.Context, key string) (oauth2.TokenSource, error) {
	h, err := m.handler(key)
	if err != nil {
		return nil, err
	}
	return h.TokenSource(ctx)
}

// SignedIn reports whether a session is stored for key.
func (m *Manager) SignedIn(key string) bool {
	s, err := vault.Load(key)
	return err == nil && s != nil
}

// Login runs the browser sign-in flow for key against serverURL.
func (m *Manager) Login(ctx context.Context, key, serverURL string) error {
	h, err := m.handler(key)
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
	delete(m.handlers, key)
	m.mu.Unlock()
	return vault.Delete(key)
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

func (m *Manager) handler(key string) (*mcpauth.AuthorizationCodeHandler, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if h := m.handlers[key]; h != nil {
		return h, nil
	}
	var initial oauth2.TokenSource
	stored, err := vault.Load(key)
	if err != nil {
		return nil, fmt.Errorf("read keychain: %w", err)
	}
	if stored != nil {
		ctx := context.WithValue(context.Background(), oauth2.HTTPClient, m.client)
		initial = m.saving(key, stored.Config(), stored.Token, stored.Config().TokenSource(ctx, stored.Token))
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
			if err := vault.Save(key, vault.NewSession(cfg, tok)); err != nil {
				return nil, fmt.Errorf("save to keychain: %w", err)
			}
			// The flow's context ends with the sign-in request; refreshes outlive it.
			return m.saving(key, cfg, tok, cfg.TokenSource(context.WithoutCancel(ctx), tok)), nil
		},
	})
	if err != nil {
		return nil, err
	}
	m.handlers[key] = h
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
func (m *Manager) saving(key string, cfg *oauth2.Config, initial *oauth2.Token, src oauth2.TokenSource) oauth2.TokenSource {
	return &savingSource{key: key, cfg: cfg, src: src, last: initial.AccessToken}
}

type savingSource struct {
	key  string
	cfg  *oauth2.Config
	src  oauth2.TokenSource
	mu   sync.Mutex
	last string
}

func (s *savingSource) Token() (*oauth2.Token, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tok, err := s.src.Token()
	if err != nil {
		return nil, err
	}
	if tok.AccessToken != s.last {
		s.last = tok.AccessToken
		if err := vault.Save(s.key, vault.NewSession(s.cfg, tok)); err != nil {
			return nil, fmt.Errorf("save refreshed token: %w", err)
		}
	}
	return tok, nil
}
