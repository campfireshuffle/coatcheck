// Package auth signs in to upstream MCP servers once per server profile,
// and hands out refreshing token sources to the proxy.
package auth

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"golang.org/x/oauth2"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/vault"
)

// Version is CoatCheck's version, sent when it registers with an authorization server.
var Version = "dev"

// account is one server's sign-in, as read from its file. Its fields are
// guarded by Manager.mu; mu is held while its file is written or removed,
// so a write never lands after a sign-out.
type account struct {
	mu     sync.Mutex
	origin string // the only resource origin its token may reach
	// gen counts sign-ins and sign-outs, so a sign-in that started before
	// one never writes its file.
	gen    int
	source *Source // nil: signed out
	err    error   // why the file could not be read
	// published says the last sign-in's discovery found protected resource
	// metadata. Set by each sign-in whose discovery succeeds; it lives as
	// long as the account, which a removal or a move to another origin
	// drops, and is not kept across a restart.
	published bool
	// stepUp is the scopes 403 insufficient_scope challenges to calls with
	// source's token asked for (MCP 2025-11-25, "Step-Up Authorization
	// Flow"), and nil when none did. Set by StepUp; cleared by the next
	// sign-in that succeeds; dropped with the account, when the server is
	// removed or moves to another origin; not kept across a restart.
	stepUp []string
}

// Manager keeps one sign-in per server ID, as a file in the store. Configure
// names the servers the config has; no other file is read or kept.
type Manager struct {
	redirectURL string
	client      *http.Client
	store       *vault.Store

	mu       sync.Mutex
	accounts map[string]*account // by server ID
	pending  map[string]*callback

	// open shows a sign-in page in the browser.
	open func(ctx context.Context, url string) error
	// wait bounds how long the callback page waits for the sign-in to finish.
	wait time.Duration
	// refreshing is read-locked by each refresh, and locked by Close, for good.
	refreshing sync.RWMutex
	closed     sync.Once
}

// NewManager serves sign-ins at redirectURL, on coatcheck's own listener,
// and keeps them in store.
func NewManager(redirectURL string, store *vault.Store) *Manager {
	redirect, _ := url.Parse(redirectURL)
	return &Manager{
		redirectURL: redirectURL,
		client:      &http.Client{Timeout: 30 * time.Second, Transport: Guard{Listen: redirect.Host}},
		store:       store,
		accounts:    map[string]*account{},
		pending:     map[string]*callback{},
		open:        func(ctx context.Context, url string) error { return exec.CommandContext(ctx, "open", url).Run() },
		// Longer than the code exchange's own timeout, so the page can say it timed out.
		wait: 45 * time.Second,
	}
}

// Close waits, until ctx ends, for every refresh in flight to finish and
// save its token: the authorization server may have retired the old one.
// No refresh starts after Close.
func (m *Manager) Close(ctx context.Context) error {
	done := make(chan struct{})
	go func() {
		m.closed.Do(m.refreshing.Lock)
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Guard refuses requests that would reach Listen, coatcheck's own listener,
// and sends the rest through Base, or http.DefaultTransport when Base is nil.
type Guard struct {
	Listen string
	Base   http.RoundTripper
}

func (g Guard) RoundTrip(req *http.Request) (*http.Response, error) {
	if reaches(req.Context(), g.Listen, req.URL) {
		if req.Body != nil {
			req.Body.Close()
		}
		return nil, &Error{Cause: config.ErrSelf.Error()}
	}
	return cmp.Or(g.Base, http.DefaultTransport).RoundTrip(req)
}

// reaches reports whether u's host resolves to listen.
func reaches(ctx context.Context, listen string, u *url.URL) bool {
	port := config.Port(u)
	if _, own, _ := net.SplitHostPort(listen); port != own {
		return false
	}
	addrs, _ := net.DefaultResolver.LookupIPAddr(ctx, u.Hostname())
	return slices.ContainsFunc(addrs, func(addr net.IPAddr) bool {
		return config.Self(listen, net.JoinHostPort(addr.IP.String(), port))
	})
}

// Configure switches to targets, server ID to URL: the servers the config
// has. A server that is gone or moved to another origin is dropped, so its
// file is never read or written again, and comes back if the server does.
// Files not read yet, or that failed to read, are read. Calls must not overlap.
func (m *Manager) Configure(targets map[string]string) {
	unread := map[string]*account{}
	m.mu.Lock()
	for id, a := range m.accounts {
		if rawURL, ok := targets[id]; !ok || vault.Origin(rawURL) != a.origin {
			delete(m.accounts, id)
		}
	}
	for id, rawURL := range targets {
		if m.accounts[id] == nil {
			m.accounts[id] = &account{origin: vault.Origin(rawURL)}
		}
		if a := m.accounts[id]; a.source == nil {
			unread[id] = a
		}
	}
	m.mu.Unlock()
	for id, a := range unread {
		m.load(id, a)
	}
}

// load reads a's file. A file signed in to another origin is never handed
// out. A damaged one is a sign-in that ended.
func (m *Manager) load(id string, a *account) {
	a.mu.Lock()
	defer a.mu.Unlock()
	m.mu.Lock()
	current := m.accounts[id] == a && a.source == nil
	m.mu.Unlock()
	if !current {
		return
	}
	session, err := m.store.Load(id)
	switch {
	case errors.Is(err, vault.ErrDamaged):
		slog.Warn("stored sign-in is damaged", "server", id)
		err = nil
		session = &vault.Session{Token: &oauth2.Token{}, Refused: &vault.Refusal{Cause: "stored sign-in is damaged", Detail: "sign in again"}}
	case session == nil:
	case session.ResourceOrigin != a.origin:
		session = nil
	case session.Refused == nil && !session.Token.Valid() && session.Token.RefreshToken == "":
		session.Refused = (*vault.Refusal)(noRefreshToken)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err != nil && a.err == nil {
		slog.Warn("credential store failed", "server", id, "error", err)
	}
	a.err = err
	if session != nil {
		a.source = &Source{manager: m, id: id, account: a, session: session}
	}
}

// account returns the server's account, or nil. It reads the file again if
// the credential store failed to give it out, so a store that comes back
// needs no restart.
func (m *Manager) account(id string) *account {
	m.mu.Lock()
	a := m.accounts[id]
	failed := a != nil && a.err != nil
	m.mu.Unlock()
	if failed {
		m.load(id, a)
	}
	return a
}

// TokenSource returns the source of the server's sign-in, if it has one for
// this resource origin, and nil if it is signed out.
func (m *Manager) TokenSource(ctx context.Context, id, serverURL string) (*Source, error) {
	a := m.account(id)
	m.mu.Lock()
	defer m.mu.Unlock()
	switch {
	case a == nil:
		return nil, nil
	case a.source != nil && a.source.session.Refused != nil:
		return nil, &Ended{(*Error)(a.source.session.Refused)}
	case a.origin == "" || a.origin != vault.Origin(serverURL):
		return nil, ErrSignedOut // an invalid URL matches no origin
	case a.err != nil:
		return nil, fmt.Errorf("read keychain: %w", a.err)
	}
	return a.source, nil
}

// State reports the server's sign-in as last read or saved. It reads the
// file only if the credential store failed to give it out. refused says
// why a sign-in that has a file needs a new one, or why its last renewal
// did not work.
func (m *Manager) State(id string) (signedIn bool, refused *Error, err error) {
	a := m.account(id)
	m.mu.Lock()
	defer m.mu.Unlock()
	if a == nil {
		return false, nil, nil
	}
	s := a.source
	switch {
	case s == nil:
		return false, nil, a.err
	case s.session.Refused != nil:
		return false, (*Error)(s.session.Refused), nil
	case s.trouble != nil:
		return true, &Error{Cause: "renewing", Detail: s.trouble.Line()}, nil
	case s.unsaved:
		return true, &Error{Cause: "could not save the sign-in"}, nil
	case a.stepUp != nil:
		detail := "sign in again"
		if len(a.stepUp) > 0 {
			detail += " for scope " + strings.Join(a.stepUp, " ")
		}
		return true, &Error{Cause: NeedsMoreAccess, Detail: detail}, nil
	}
	return true, nil, nil
}

// NeedsMoreAccess is a sign-in the server refused a call with 403
// insufficient_scope: the next sign-in steps up.
const NeedsMoreAccess = "needs more access"

// StepUp takes the server's answer to a call signed in with src's token: a
// 403 whose challenges are read here. A Bearer insufficient_scope challenge
// asks the next sign-in for its scopes with the ones it asks for anyway
// (MCP 2025-11-25, "Step-Up Authorization Flow"), and status says it needs
// more access. Its WWW-Authenticate never reaches the harness: the
// harness signs in only through CoatCheck. Nothing else is read, and an
// answer to a sign-in replaced since is ignored.
func (m *Manager) StepUp(id string, src *Source, challenges []string) {
	parsed, _ := oauthex.ParseWWWAuthenticate(challenges)
	i := slices.IndexFunc(parsed, func(c oauthex.Challenge) bool {
		return c.Scheme == "bearer" && c.Params["error"] == "insufficient_scope"
	})
	m.mu.Lock()
	defer m.mu.Unlock()
	if a := m.accounts[id]; i >= 0 && a != nil && src != nil && a.source == src {
		a.stepUp = union(a.stepUp, strings.Fields(parsed[i].Params["scope"]))
	}
}

// session is the server's sign-in now, or an empty one if it is signed out.
func (m *Manager) session(id string) vault.Session {
	m.mu.Lock()
	defer m.mu.Unlock()
	if a := m.accounts[id]; a != nil && a.source != nil {
		return *a.source.session
	}
	return vault.Session{}
}

// NoRefreshToken reports whether the server is signed in with no refresh
// token: the sign-in ends when its access token expires.
func (m *Manager) NoRefreshToken(id string) bool {
	tok := m.session(id).Token
	return tok != nil && tok.RefreshToken == ""
}

// SignedInAs is the client the server is signed in as, or "" if it is
// signed out, and whether that was its configured client_id when it
// signed in, as its file records.
func (m *Manager) SignedInAs(id string) (clientID string, preregistered bool) {
	session := m.session(id)
	return session.ClientID, session.Preregistered
}

// Published reports whether the server's last sign-in since the daemon
// started found its protected resource metadata, so a configured
// authorization server was not used.
func (m *Manager) Published(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	a := m.accounts[id]
	return a != nil && a.published
}

// SignOut deletes the server's file, whatever kind the server is. A refresh
// already running finishes but never writes it back.
func (m *Manager) SignOut(id string) error {
	m.mu.Lock()
	a := m.accounts[id]
	m.mu.Unlock()
	if a == nil {
		return storeError(m.store.Delete(id))
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := m.store.Delete(id); err != nil {
		return storeError(err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	a.gen++
	a.source, a.err = nil, nil
	return nil
}

// Moved deletes the server's file unless it signs in to rawURL's origin,
// where a change moves the server. A server moved back to its sign-in's
// origin keeps it, and a file the credential store cannot read is kept.
func (m *Manager) Moved(id, rawURL string) error {
	m.mu.Lock()
	a := m.accounts[id]
	m.mu.Unlock()
	if a == nil {
		return nil
	}
	a.mu.Lock()
	session, err := m.store.Load(id)
	a.mu.Unlock()
	switch {
	case err != nil && !errors.Is(err, vault.ErrDamaged):
		return storeError(err) // the file stays, for whichever origin it is
	case err == nil && session != nil && session.ResourceOrigin == vault.Origin(rawURL):
		return nil
	}
	return m.SignOut(id)
}
