// Package auth signs in to upstream MCP servers once per server profile,
// and hands out refreshing token sources to the proxy.
package auth

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	mcpauth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"golang.org/x/oauth2"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/vault"
)

// ErrNoAuthNeeded means the upstream server answered without asking for a token.
var ErrNoAuthNeeded = errors.New("server does not require sign-in")

var ErrSignedOut = errors.New("sign-in needed")

// ErrSignInOffered means the upstream server answered without asking for a
// token, but publishes protected resource metadata (RFC 9728): it is ready,
// and offers a sign-in.
var ErrSignInOffered = errors.New("sign-in offered")

// Ended is ErrSignedOut for a sign-in that ended, with why.
type Ended struct{ Why *Error }

func (e *Ended) Error() string        { return "sign-in needed: " + e.Why.Cause }
func (e *Ended) Is(target error) bool { return target == ErrSignedOut }

// Version is CoatCheck's version, sent when it registers with an authorization server.
var Version = "dev"

// Error says why an upstream or a sign-in failed. Cause is one plain line to
// show. Detail is safe to show: it never holds a body, a query or a token.
type Error struct {
	Cause  string `json:"cause"`
	Detail string `json:"detail,omitempty"`
}

func (e *Error) Error() string { return e.Cause }

// Line is the cause and its detail, as one line.
func (e *Error) Line() string {
	if e.Detail == "" {
		return e.Cause
	}
	return e.Cause + ": " + e.Detail
}

// storeUnavailable logs the credential store's own error, which may quote
// what it holds, and returns one that does not.
func storeUnavailable(err error) *Error {
	slog.Warn("credential store failed", "error", err)
	return &Error{Cause: "credential store unavailable"}
}

// account is one server's sign-in: its session file and what was read from
// it. Its fields are guarded by Manager.mu; mu is held while its file is
// written or removed, so a write never lands after a sign-out.
type account struct {
	mu     sync.Mutex
	origin string // the only resource origin its token may reach
	// gen counts sign-ins and sign-outs, so a refresh that started before
	// one never writes its file back.
	gen    int
	source Source // nil: signed out
	err    error  // why the file could not be read
	// unsaved says the source's newest token is not in the file yet.
	unsaved bool
	// health is the source's, or ended if the file is damaged. An ended
	// sign-in's file is kept, but no token is handed out until a sign-in.
	health health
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

// Source hands out a sign-in's access token, refreshing it when it expires.
type Source interface {
	oauth2.TokenSource
	// Renew refreshes stale, a token the server rejected before it expired.
	// Calls for the same stale token refresh once, and a 401 renews at most
	// once per wait. ErrRenewLater means the server's answer stands.
	Renew(stale *oauth2.Token) (*oauth2.Token, error)
	// Reject says the server rejected fresh, a token just renewed, so each
	// wait keeps doubling until the server takes a token just renewed.
	Reject(fresh *oauth2.Token)
	// Accept says the server took tok.
	Accept(tok *oauth2.Token)
}

// ErrRenewLater is Renew's answer while renewals are backed off.
var ErrRenewLater = errors.New("renewal backed off")

// Manager keeps one sign-in per server ID, as a file in the store. Configure
// names the servers the config has; no other file is read or kept.
type Manager struct {
	redirectURL string
	listen      string
	client      *http.Client
	store       *vault.Store

	mu       sync.Mutex
	accounts map[string]*account // by server ID
	pending  map[string]*callback

	// open shows a sign-in page in the browser.
	open func(ctx context.Context, url string) error
	// wait bounds how long the callback page waits for the sign-in to finish.
	wait time.Duration
	// closing stops new refreshes once Close is called.
	closing atomic.Bool
}

var errClosing = errors.New("coatcheck is stopping")

// Close waits, until ctx ends, for every refresh in flight to finish and
// save its token: the authorization server may have retired the old one.
// No refresh starts after Close.
func (m *Manager) Close(ctx context.Context) error {
	m.closing.Store(true)
	var sources []*savingSource
	m.mu.Lock()
	for _, a := range m.accounts {
		if s, ok := a.source.(*savingSource); ok {
			sources = append(sources, s)
		}
	}
	m.mu.Unlock()
	done := make(chan struct{})
	go func() {
		for _, s := range sources {
			s.mu.Lock() // held for a whole refresh and its save
			s.mu.Unlock()
		}
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// callback joins a sign-in to the browser tab it redirects to: the tab
// hands over the code, then shows how the sign-in ended.
type callback struct {
	code chan *mcpauth.AuthorizationResult // closed if the user refused
	done chan error
}

// NewManager serves sign-ins at redirectURL, on coatcheck's own listener,
// and keeps them in store.
func NewManager(redirectURL string, store *vault.Store) *Manager {
	redirect, _ := url.Parse(redirectURL)
	return &Manager{
		redirectURL: redirectURL,
		listen:      redirect.Host,
		client:      &http.Client{Timeout: 30 * time.Second, Transport: Guard{Listen: redirect.Host}},
		store:       store,
		accounts:    map[string]*account{},
		pending:     map[string]*callback{},
		open:        func(ctx context.Context, url string) error { return exec.CommandContext(ctx, "open", url).Run() },
		// Longer than the code exchange's own timeout, so the page can say it timed out.
		wait: 45 * time.Second,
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
	base := g.Base
	if base == nil {
		base = http.DefaultTransport
	}
	return base.RoundTrip(req)
}

// reaches reports whether u's host resolves to listen.
func reaches(ctx context.Context, listen string, u *url.URL) bool {
	port := config.Port(u)
	if _, own, _ := net.SplitHostPort(listen); port != own {
		return false
	}
	addrs, _ := net.DefaultResolver.LookupIPAddr(ctx, u.Hostname())
	for _, addr := range addrs {
		if config.Self(listen, net.JoinHostPort(addr.IP.String(), port)) {
			return true
		}
	}
	return false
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
		a := m.accounts[id]
		if a == nil {
			a = &account{origin: vault.Origin(rawURL)}
			m.accounts[id] = a
		}
		if a.source == nil {
			unread[id] = a
		}
	}
	m.mu.Unlock()
	for id, a := range unread {
		m.load(id, a)
	}
}

// load reads a's file. A file signed in to another origin is never handed out.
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
	if err == nil && session != nil && session.ResourceOrigin != a.origin {
		session = nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err != nil && a.err == nil && !errors.Is(err, vault.ErrDamaged) {
		slog.Warn("credential store failed", "server", id, "error", err)
	}
	a.err, a.unsaved, a.health = err, false, health{}
	switch {
	case errors.Is(err, vault.ErrDamaged):
		slog.Warn("stored sign-in is damaged", "server", id)
		a.err, a.health = nil, health{ended, &Error{Cause: "stored sign-in is damaged", Detail: "sign in again"}}
	case session == nil:
	case session.Refused != nil:
		a.health = health{ended, &Error{Cause: session.Refused.Cause, Detail: session.Refused.Detail}}
	case !session.Token.Valid() && session.Token.RefreshToken == "":
		a.health = health{ended, noRefreshToken}
	}
	if session != nil {
		a.source = m.refreshing(id, a, session, context.Background(), m.client)
	}
}

var noRefreshToken = &Error{Cause: "sign-in expired", Detail: "no refresh token"}

// TokenSource returns the source of the server's sign-in, if it has one for
// this resource origin, and none if it is signed out.
func (m *Manager) TokenSource(ctx context.Context, id, serverURL string) (Source, error) {
	m.reread(id)
	m.mu.Lock()
	defer m.mu.Unlock()
	a := m.accounts[id]
	if a == nil {
		return nil, nil
	}
	if a.health.phase == ended {
		return nil, &Ended{a.health.why}
	}
	if a.origin == "" || a.origin != vault.Origin(serverURL) {
		return nil, ErrSignedOut // an invalid URL matches no origin
	}
	if a.source == nil && a.err != nil {
		return nil, fmt.Errorf("read keychain: %w", a.err)
	}
	// A source whose last save failed saves again on its next refresh.
	return a.source, nil
}

// reread reads the server's file again if the credential store failed to
// give it out, so a store that comes back needs no restart.
func (m *Manager) reread(id string) {
	m.mu.Lock()
	a := m.accounts[id]
	failed := a != nil && a.source == nil && a.err != nil
	m.mu.Unlock()
	if failed {
		m.load(id, a)
	}
}

// State reports the server's sign-in as last read or saved. It reads the
// file only if the credential store failed to give it out. refused says
// why a sign-in that has a file needs a new one, or why its last renewal
// did not work.
func (m *Manager) State(id string) (signedIn bool, refused *Error, err error) {
	m.reread(id)
	m.mu.Lock()
	defer m.mu.Unlock()
	a := m.accounts[id]
	if a == nil {
		return false, nil, nil
	}
	if a.source == nil {
		return false, a.health.why, a.err
	}
	signedIn, why := a.health.shown()
	switch {
	case !signedIn || why != nil:
	case a.unsaved:
		why = &Error{Cause: "could not save the sign-in"}
	case a.stepUp != nil:
		why = &Error{Cause: NeedsMoreAccess, Detail: "sign in again"}
		if len(a.stepUp) > 0 {
			why.Detail += " for scope " + strings.Join(a.stepUp, " ")
		}
	}
	return signedIn, why, a.err
}

// stepping is stepUp, which is not nil once a step-up is asked for.
func stepping(stepUp []string) []string {
	if stepUp == nil {
		return []string{}
	}
	return stepUp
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
func (m *Manager) StepUp(id string, src Source, challenges []string) {
	parsed, _ := oauthex.ParseWWWAuthenticate(challenges)
	i := slices.IndexFunc(parsed, func(c oauthex.Challenge) bool {
		return strings.EqualFold(c.Scheme, "bearer") && c.Params["error"] == "insufficient_scope"
	})
	if i < 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if a := m.accounts[id]; a != nil && src != nil && a.source == src {
		a.stepUp = union(stepping(a.stepUp), strings.Fields(parsed[i].Params["scope"]))
	}
}

// NoRefreshToken reports whether the server is signed in with no refresh
// token: the sign-in ends when its access token expires.
func (m *Manager) NoRefreshToken(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	a := m.accounts[id]
	if a == nil {
		return false
	}
	s, ok := a.source.(*savingSource)
	return ok && !s.renewable
}

// SignedInAs is the client the server is signed in as, or "" if it is
// signed out, and whether that was its configured client_id when it
// signed in, as its file records.
func (m *Manager) SignedInAs(id string) (clientID string, preregistered bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a := m.accounts[id]
	if a == nil {
		return "", false
	}
	if s, ok := a.source.(*savingSource); ok {
		return s.cfg.ClientID, s.preregistered
	}
	return "", false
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
		if err := m.store.Delete(id); err != nil {
			return storeUnavailable(err)
		}
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := m.store.Delete(id); err != nil {
		return storeUnavailable(err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	a.gen++
	a.source, a.err, a.unsaved, a.health = nil, nil, false, health{}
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
		return storeUnavailable(err) // the file stays, for whichever origin it is
	case err == nil && session != nil && session.ResourceOrigin == vault.Origin(rawURL):
		return nil
	}
	return m.SignOut(id)
}

// SetSecret keeps value as the server's secret of this kind, for
// serverURL's origin and the configured clientID only, or clears it when
// value is "". Nothing gives a secret back: HasSecret says whether one is
// set. A secret lasts until it is cleared, the server is removed or stops
// being a URL (ForgetSecrets), or the server moves to another origin or
// client ID or adds or removes its api_key (KeepSecrets). A sign-out keeps it.
func (m *Manager) SetSecret(id, serverURL, clientID string, kind vault.Secret, value string) error {
	if err := m.store.SetSecret(id, owner(serverURL, clientID), kind, value); err != nil {
		return storeUnavailable(err)
	}
	return nil
}

// HasSecret reports whether the server has a secret of this kind for
// serverURL's origin and clientID.
func (m *Manager) HasSecret(id, serverURL, clientID string, kind vault.Secret) (bool, error) {
	value, err := m.store.Secret(id, owner(serverURL, clientID), kind)
	if err != nil {
		return false, storeUnavailable(err)
	}
	return value != "", nil
}

// APIKey returns the server's API key for serverURL's origin, or "" if it
// has none. Only the proxy reads it, to send it upstream.
func (m *Manager) APIKey(id, serverURL string) (string, error) {
	key, err := m.store.Secret(id, owner(serverURL, ""), vault.APIKey)
	if err != nil {
		return "", storeUnavailable(err)
	}
	return key, nil
}

// KeepSecrets deletes the server's secrets unless they were set for it as
// it is now: at serverURL's origin, with in's client_id, and of the kind it
// takes, its API key with an api_key and its client secret otherwise. Config
// edits, by hand or not, call it; until then, a secret for another owner is
// never read. A server with an api_key signs in with it, not with OAuth:
// its OAuth sign-in ends, and a removed api_key does not bring it back.
func (m *Manager) KeepSecrets(id, serverURL string, in config.SignIn) error {
	kind := vault.ClientSecret
	if in.APIKey != "" {
		kind = vault.APIKey
		if err := m.SignOut(id); err != nil {
			return err
		}
	}
	if err := m.store.KeepSecrets(id, owner(serverURL, in.ClientID), kind); err != nil {
		return storeUnavailable(err)
	}
	return nil
}

// CopyClientSecret gives server to the client secret of server from, and
// the authorization server it is bound to, for a copy of from at
// serverURL with clientID: the secret is the app's, not the account's.
// Without one, it does nothing.
func (m *Manager) CopyClientSecret(from, to, serverURL, clientID string) error {
	o := owner(serverURL, clientID)
	secret, issuer, err := m.store.ClientSecret(from, o)
	if err == nil && secret != "" {
		err = m.store.SetSecret(to, o, vault.ClientSecret, secret)
	}
	if err == nil && issuer != "" {
		err = m.store.BindIssuer(to, o, secret, issuer)
	}
	if err != nil {
		return storeUnavailable(err)
	}
	return nil
}

// ForgetSecrets deletes the server's secrets, as when it is removed.
func (m *Manager) ForgetSecrets(id string) error {
	if err := m.store.DeleteSecrets(id); err != nil {
		return storeUnavailable(err)
	}
	return nil
}

// owner is who a server's secrets are for.
func owner(serverURL, clientID string) vault.Owner {
	return vault.Owner{Origin: vault.Origin(serverURL), ClientID: clientID}
}

// Login runs the browser sign-in flow for server id against serverURL, as
// client says. The sign-in counts once its file is saved, and only while id
// still signs in to serverURL's origin and ctx is live.
func (m *Manager) Login(ctx context.Context, id, serverURL string, client Client) error {
	done := make(chan error, 1) // read by the callback page, if the flow reached it
	err := m.login(ctx, id, serverURL, client, done)
	done <- err
	return err
}

var errServerChanged = errors.New("server changed during sign-in")

func (m *Manager) login(ctx context.Context, id, serverURL string, client Client, done chan error) error {
	m.mu.Lock()
	a := m.accounts[id]
	var gen int // a sign-in or sign-out since ends this sign-in
	if a != nil {
		gen = a.gen
	}
	m.mu.Unlock()
	if a == nil || a.origin != vault.Origin(serverURL) {
		return errServerChanged
	}
	// Check that the Keychain works before opening a browser.
	if err := m.store.Ready(); err != nil {
		return storeUnavailable(err)
	}
	read := newSnapshot(Guard{Listen: m.listen})
	defer read.forget()
	trail := &trail{base: read}
	web := &http.Client{Timeout: m.client.Timeout, Transport: trail}
	req, resp, err := start(ctx, web, serverURL)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	challenges, _ := oauthex.ParseWWWAuthenticate(resp.Header.Values("WWW-Authenticate"))
	found, err := discover(ctx, web, read, serverURL, resourceMetadata(challenges), client)
	if err != nil {
		return failure(err, trail.failed())
	}
	m.mu.Lock()
	a.published = found.published
	stepUp := a.stepUp
	var granted []string // what the sign-in a step-up adds to asked for
	if s, ok := a.source.(*savingSource); ok {
		granted = s.cfg.Scopes
	}
	m.mu.Unlock()
	read.seal()
	if client.ID == "" && !found.registers(m.documented()) {
		return needsClientID(client.Server)
	}
	// A refresh must name the resource the authorization request named.
	var resource, secret string
	var issued *grant
	coded := -1 // requests sent before the code came back
	config := &mcpauth.AuthorizationCodeHandlerConfig{
		RedirectURL: m.redirectURL,
		AuthorizationCodeFetcher: func(ctx context.Context, args *mcpauth.AuthorizationArgs) (*mcpauth.AuthorizationResult, error) {
			if u, err := url.Parse(args.URL); err == nil {
				resource = u.Query().Get("resource")
				args = &mcpauth.AuthorizationArgs{URL: consent(u, found).String()}
			}
			res, err := m.fetchCode(ctx, args, done)
			if err != nil {
				return nil, err
			}
			if err := m.unchanged(id, serverURL, client.ID, secret); err != nil {
				return nil, err
			}
			// The code exchange sends the secret next: from now on it goes
			// to this authorization server only, whatever the answer.
			if err := m.store.BindIssuer(id, owner(serverURL, client.ID), secret, found.server.Issuer); err != nil {
				return nil, storeUnavailable(err)
			}
			coded = trail.sent()
			return res, nil
		},
		ScopeFilter: func(discovered []string) []string {
			if resp.StatusCode == http.StatusForbidden {
				// The SDK starts from a 403 only for insufficient_scope.
				stepUp = union(stepping(stepUp), discovered)
			}
			return scopes(client.Scopes, granted, stepUp, discovered, found)
		},
		// Some servers send iss without advertising it. The SDK still
		// requires an exact match: local policy, as RFC 9207 §2.4 allows.
		AcceptUnadvertisedIss: true,
		Client:                web,
		// The session is saved once the whole flow succeeds. Until then the
		// SDK reads the issued token as it is, and never refreshes it.
		NewTokenSource: func(ctx context.Context, cfg *oauth2.Config, tok *oauth2.Token) (oauth2.TokenSource, error) {
			refresher, _ := ctx.Value(oauth2.HTTPClient).(*http.Client)
			issued = &grant{cfg, tok, refresher, found.server.Issuer, "", client.ID != ""}
			if client.ID == "" {
				issued.registered = cfg.ClientSecret // registration issued it
			}
			return oauth2.StaticTokenSource(tok), nil
		},
	}
	secret, err = m.register(config, id, serverURL, client, found.server.Issuer)
	if err != nil {
		return err
	}
	h, err := mcpauth.NewAuthorizationCodeHandler(config)
	if err != nil {
		return err
	}
	err = h.Authorize(ctx, req, resp)
	switch refused := read.refusal(); {
	case refused != "":
		// The SDK looked for metadata discovery did not find, as it does
		// before its 2025-03-26 fallbacks: nothing was sent after.
		return &Error{Cause: "sign-in fallback refused", Detail: "GET " + refused + ": not the metadata discovery found"}
	case err != nil && coded >= 0 && trail.sent() == coded:
		// Nothing but the authorization response was checked since the code came back.
		return failure(err, "authorization response refused: issuer (iss) not accepted")
	case err != nil:
		return failure(err, trail.failed())
	case issued == nil:
		return &Error{Cause: "authorization failed", Detail: "no token issued"}
	}
	if err := m.unchanged(id, serverURL, client.ID, secret); err != nil {
		return err // changed during the exchange
	}
	return m.signIn(ctx, id, a, gen, resource, issued)
}

// unchanged returns errServerChanged unless the store holds secret as the
// server's client secret for serverURL's origin and clientID. The code
// exchange reads it as it is then: a secret cleared, replaced or deleted
// (with its client_id or its server) since the sign-in began ends the
// sign-in, so its exchange never sends the old one, and one changed during
// the exchange is not saved.
func (m *Manager) unchanged(id, serverURL, clientID, secret string) error {
	if clientID == "" {
		return nil // registration's secret is the sign-in's own
	}
	now, _, err := m.store.ClientSecret(id, owner(serverURL, clientID))
	switch {
	case err != nil:
		return storeUnavailable(err)
	case now != secret:
		return errServerChanged
	}
	return nil
}

// start is the challenge a sign-in to serverURL starts from: its answer to
// an initialize without credentials, or, when it answers without asking for
// a token but publishes protected resource metadata (RFC 9728), a bare 401,
// from which discovery and the SDK find that metadata at its well-known URL.
func start(ctx context.Context, web *http.Client, serverURL string) (*http.Request, *http.Response, error) {
	req, resp, err := probe(ctx, web, serverURL)
	switch {
	case err == nil:
		metadataURL := unchallenged(ctx, web, serverURL)
		if metadataURL == "" {
			return nil, nil, ErrNoAuthNeeded
		}
		return req, &http.Response{StatusCode: http.StatusUnauthorized, Header: http.Header{}, Body: http.NoBody}, nil
	case errors.Is(err, ErrSignedOut):
		return req, resp, nil
	}
	return nil, nil, err
}

// register sets how config's sign-in gets a client, in the spec's order:
// the user's own client, with its client secret if one is set, then a
// client metadata document that lists this daemon's redirect URL, then
// registration. The SDK tries a metadata document before a pre-registered
// client, so it gets one or the other. It returns the client secret it
// sends, which goes only to issuer: a secret bound to another
// authorization server is refused.
func (m *Manager) register(config *mcpauth.AuthorizationCodeHandlerConfig, id, serverURL string, client Client, issuer string) (string, error) {
	if client.ID != "" {
		secret, bound, err := m.store.ClientSecret(id, owner(serverURL, client.ID))
		switch {
		case err != nil:
			return "", storeUnavailable(err)
		case secret != "" && bound != "" && !sameIssuer(bound, issuer):
			return "", &Error{Cause: "authorization server changed", Detail: "the client secret is for " + bound + "; set it again to use " + issuer}
		}
		config.PreregisteredClient = &oauthex.ClientCredentials{ClientID: client.ID}
		if secret != "" {
			config.PreregisteredClient.ClientSecretAuth = &oauthex.ClientSecretAuth{ClientSecret: secret}
		}
		return secret, nil
	}
	if m.documented() {
		config.ClientIDMetadataDocumentConfig = &mcpauth.ClientIDMetadataDocumentConfig{URL: ClientMetadataURL}
	}
	registration := clientMetadata.ClientRegistrationMetadata
	registration.SoftwareID, registration.SoftwareVersion = "coatcheck", Version
	registration.RedirectURIs = []string{m.redirectURL}
	config.DynamicClientRegistrationConfig = &mcpauth.DynamicClientRegistrationConfig{Metadata: &registration}
	return "", nil
}

// documented reports whether CoatCheck's client metadata document lists
// this daemon's redirect URL, so an authorization server can take it.
func (m *Manager) documented() bool {
	return slices.Contains(clientMetadata.RedirectURIs, m.redirectURL)
}

// resourceMetadata is the challenges' resource_metadata URL, a Bearer
// challenge's first, as the SDK picks it.
func resourceMetadata(challenges []oauthex.Challenge) string {
	fallback := ""
	for _, c := range challenges {
		switch u := c.Params["resource_metadata"]; {
		case u == "":
		case strings.EqualFold(c.Scheme, "bearer"):
			return u
		case fallback == "":
			fallback = u
		}
	}
	return fallback
}

// consent adds prompt=consent to an OpenID provider's authorization URL
// that asks for offline_access, which OpenID Connect Core 1.0 §11 needs to
// issue a refresh token.
func consent(u *url.URL, found metadata) *url.URL {
	q := u.Query()
	if !found.openID || !slices.Contains(strings.Fields(q.Get("scope")), offlineAccess) {
		return u
	}
	q.Set("prompt", "consent")
	with := *u
	with.RawQuery = q.Encode()
	return &with
}

// grant is what a code exchange issued, the client that refreshes it, the
// authorization server that issued it, the client secret registration
// issued, if any, and whether the client was the configured one.
type grant struct {
	cfg           *oauth2.Config
	token         *oauth2.Token
	client        *http.Client
	issuer        string
	registered    string
	preregistered bool
}

// Check asks serverURL to initialize without credentials. It returns nil if
// the server answers as MCP, ErrSignedOut if it asks for an OAuth sign-in or
// answers but publishes protected resource metadata (RFC 9728),
// and an *Error saying why it is unavailable otherwise.
func (m *Manager) Check(ctx context.Context, serverURL string) error {
	_, resp, err := probe(ctx, m.client, serverURL)
	if resp != nil {
		resp.Body.Close()
	}
	if err == nil && unchallenged(ctx, m.client, serverURL) != "" {
		return ErrSignedOut // answering initialize is no sign it serves calls
	}
	return err
}

// signIn saves the session over a's file, if a is still the server's sign-in,
// with no sign-in or sign-out since gen, and the flow's context is live.
// resource is what the authorization named.
func (m *Manager) signIn(ctx context.Context, id string, a *account, gen int, resource string, issued *grant) error {
	session := vault.NewSession(issued.cfg, issued.token)
	session.ResourceOrigin = a.origin
	session.Resource = resource
	session.Issuer = issued.issuer
	session.RegisteredClientSecret = issued.registered
	session.Preregistered = issued.preregistered
	a.mu.Lock()
	defer a.mu.Unlock()
	m.mu.Lock()
	current := m.accounts[id] == a && a.gen == gen
	m.mu.Unlock()
	switch {
	case ctx.Err() != nil:
		return errors.New("sign-in canceled")
	case !current:
		return errServerChanged
	}
	if err := m.store.Save(id, session); err != nil {
		return storeUnavailable(err)
	}
	client := issued.client
	if client == nil {
		client = m.client
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	a.gen++
	a.err, a.unsaved, a.health, a.stepUp = nil, false, health{}, nil
	// The flow's context ends with the sign-in request; refreshes outlive it.
	a.source = m.refreshing(id, a, session, context.WithoutCancel(ctx), client)
	return nil
}

// Callback receives the OAuth redirect and completes a pending sign-in. The
// page waits for the code exchange and the saved session, then says how the
// sign-in ended.
func (m *Manager) Callback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	state := q.Get("state")
	m.mu.Lock()
	c := m.pending[state]
	delete(m.pending, state)
	m.mu.Unlock()
	if c == nil {
		http.Error(w, "This sign-in link has expired. Start again from CoatCheck.", http.StatusBadRequest)
		return
	}
	if e := q.Get("error"); e != "" {
		close(c.code)
		http.Error(w, "Sign-in was refused. Start again from CoatCheck.", http.StatusBadRequest)
		return
	}
	c.code <- &mcpauth.AuthorizationResult{Code: q.Get("code"), State: state, Iss: q.Get("iss")}
	timeout := time.NewTimer(m.wait)
	defer timeout.Stop()
	select {
	case err := <-c.done:
		if err != nil {
			page(w, http.StatusBadGateway, "Couldn't sign in", "Couldn't sign in: "+cause(err)+". Try again from CoatCheck.")
			return
		}
		page(w, http.StatusOK, "Signed in", "Signed in. You can close this tab.")
	case <-timeout.C:
		page(w, http.StatusGatewayTimeout, "Still signing in", "CoatCheck is still signing in. Check CoatCheck for the result.")
	case <-r.Context().Done():
	}
}

func page(w http.ResponseWriter, status int, title, text string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	fmt.Fprintf(w, `<!doctype html><title>%s</title><body style="font:16px system-ui;padding:3rem">%s</body>`, html.EscapeString(title), html.EscapeString(text))
}

// cause is err's one plain line.
func cause(err error) string {
	var known *Error
	if errors.As(err, &known) {
		return known.Cause
	}
	return err.Error()
}

// fetchCode opens the sign-in page and waits for the browser to hand back
// the code. done receives how the sign-in ended, for the callback page.
func (m *Manager) fetchCode(ctx context.Context, args *mcpauth.AuthorizationArgs, done chan error) (*mcpauth.AuthorizationResult, error) {
	u, err := url.Parse(args.URL)
	if err != nil {
		return nil, err
	}
	state := u.Query().Get("state")
	c := &callback{code: make(chan *mcpauth.AuthorizationResult, 1), done: done}
	m.mu.Lock()
	m.pending[state] = c
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.pending, state)
		m.mu.Unlock()
	}()

	// The browser may hand back the code before the opener returns.
	opened := make(chan error, 1)
	go func() { opened <- m.open(ctx, args.URL) }()
	for {
		select {
		case err := <-opened:
			if err != nil && ctx.Err() == nil {
				return nil, &Error{Cause: "could not open the browser", Detail: err.Error()}
			}
			opened = nil
		case res, ok := <-c.code:
			if !ok {
				return nil, &Error{Cause: "sign-in was refused"}
			}
			return res, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// probe sends an unauthenticated initialize. A server that asks for an OAuth
// sign-in yields ErrSignedOut with the request and its challenge, which
// starts discovery; one that answers as MCP yields the request and nil.
func probe(ctx context.Context, client *http.Client, serverURL string) (*http.Request, *http.Response, error) {
	body := []byte(`{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"coatcheck","version":"0"}}}`)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, serverURL, bytes.NewReader(body))
	if err != nil {
		return nil, nil, &Error{Cause: "invalid server URL"}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := client.Do(req)
	if err != nil {
		return nil, nil, failure(err, "")
	}
	if challenged(resp) {
		return req, resp, ErrSignedOut
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return nil, nil, &Error{Cause: fmt.Sprintf("server returned %d", resp.StatusCode)}
	}
	if !initialized(resp) {
		return nil, nil, &Error{Cause: "not an MCP server", Detail: resp.Header.Get("Content-Type")}
	}
	return req, nil, nil
}

func challenged(resp *http.Response) bool {
	if resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != http.StatusForbidden {
		return false
	}
	challenges, _ := oauthex.ParseWWWAuthenticate(resp.Header.Values("WWW-Authenticate"))
	if len(challenges) == 0 {
		// Servers before 2025-06-18 announce OAuth only through well-known metadata.
		return resp.StatusCode == http.StatusUnauthorized
	}
	for _, c := range challenges {
		if strings.EqualFold(c.Scheme, "bearer") {
			return true
		}
	}
	return false
}

// initialized reports whether resp answers initialize as JSON-RPC, directly
// or as the first event of a stream.
func initialized(resp *http.Response) bool {
	var body io.Reader = io.LimitReader(resp.Body, 1<<20)
	if mediaType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); mediaType == "text/event-stream" {
		lines := bufio.NewScanner(body)
		for lines.Scan() {
			if data, ok := strings.CutPrefix(lines.Text(), "data:"); ok {
				body = strings.NewReader(data)
				break
			}
		}
	}
	var msg struct {
		JSONRPC string          `json:"jsonrpc"`
		Result  json.RawMessage `json:"result"`
	}
	return json.NewDecoder(body).Decode(&msg) == nil && msg.JSONRPC == "2.0" && len(msg.Result) > 0
}

// failure says why a request failed, from the error's type. failed is the
// last failed request, for errors the SDK reports only as text.
func failure(err error, failed string) error {
	var known *Error
	var op *net.OpError
	var rejected *oauth2.RetrieveError
	var network net.Error
	detail := failed
	if errors.As(err, &op) {
		detail = op.Error()
	}
	switch {
	case errors.As(err, &known):
		return known
	case errors.Is(err, errServerChanged):
		return errServerChanged
	case errors.Is(err, context.Canceled):
		return &Error{Cause: "canceled"}
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &network) && network.Timeout():
		return &Error{Cause: "timed out", Detail: detail}
	case errors.As(err, &rejected):
		return &Error{Cause: "token request refused", Detail: rejected.ErrorCode}
	case op != nil:
		return &Error{Cause: "server unreachable", Detail: detail}
	}
	return &Error{Cause: "authorization failed", Detail: detail}
}

// trail remembers a sign-in's last failed request, without its query. A
// request that succeeds after it, as discovery does after a 404, clears it.
// When none failed, the last request names the answer the SDK refused.
type trail struct {
	base   http.RoundTripper
	last   atomic.Pointer[string]
	latest atomic.Pointer[string]
	count  atomic.Int32
}

func (t *trail) RoundTrip(req *http.Request) (*http.Response, error) {
	t.count.Add(1)
	resp, err := t.base.RoundTrip(req)
	what := req.Method + " " + req.URL.Host + req.URL.Path
	latest := what
	t.latest.Store(&latest)
	var op *net.OpError
	switch {
	case errors.As(err, &op):
		what += ": " + op.Error()
	case err != nil:
		what += ": failed"
	case resp.StatusCode < 400:
		t.last.Store(nil)
		return resp, nil
	default:
		what += fmt.Sprintf(": HTTP %d", resp.StatusCode)
	}
	t.last.Store(&what)
	return resp, err
}

// sent counts the requests sent so far.
func (t *trail) sent() int { return int(t.count.Load()) }

func (t *trail) failed() string {
	if last := t.last.Load(); last != nil {
		return *last
	}
	if latest := t.latest.Load(); latest != nil {
		return *latest + ": answer refused"
	}
	return ""
}
