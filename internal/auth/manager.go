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
	err    error  // why the file could not be read or saved
	// refused says why the sign-in ended: a refresh was refused or the file
	// is damaged. The file is kept, but no token is handed out until a sign-in.
	refused *Error
	// failing says why the last renewal did not work. It clears once the
	// server takes the token, and is never saved.
	failing *Error
}

// Source hands out a sign-in's access token, refreshing it when it expires.
type Source interface {
	oauth2.TokenSource
	// Renew refreshes stale, a token the server rejected before it expired.
	// Calls for the same stale token refresh once. ErrRenewLater means the
	// server's answer stands: the last renewal did not help, and the next
	// is backed off.
	Renew(stale *oauth2.Token) (*oauth2.Token, error)
	// Reject says the server rejected fresh, a token just renewed. Its
	// renewal waits, longer each time, until the server takes a token.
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
	a.err, a.refused, a.failing = err, nil, nil
	switch {
	case errors.Is(err, vault.ErrDamaged):
		slog.Warn("stored sign-in is damaged", "server", id)
		a.err, a.refused = nil, &Error{Cause: "stored sign-in is damaged", Detail: "sign in again"}
	case session == nil:
	case session.Refused != nil:
		a.refused = &Error{Cause: session.Refused.Cause, Detail: session.Refused.Detail}
	case !session.Token.Valid() && session.Token.RefreshToken == "":
		a.refused = noRefreshToken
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
	if a.refused != nil {
		return nil, &Ended{a.refused}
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
	if a.refused != nil {
		return false, a.refused, a.err
	}
	return a.source != nil && a.failing == nil, a.failing, a.err
}

// SignOut deletes the server's file. A refresh already running finishes but
// never writes it back.
func (m *Manager) SignOut(id string) error {
	m.mu.Lock()
	a := m.accounts[id]
	m.mu.Unlock()
	if a == nil {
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
	a.source, a.err, a.refused, a.failing = nil, nil, nil, nil
	return nil
}

// Moved deletes the server's file unless it signs in to rawURL's origin,
// where a change moves the server. A server moved back to its sign-in's
// origin keeps it.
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
	if err == nil && session != nil && session.ResourceOrigin == vault.Origin(rawURL) {
		return nil
	}
	return m.SignOut(id)
}

// Login runs the browser sign-in flow for server id against serverURL. The
// sign-in counts once its file is saved, and only while id still signs in to
// serverURL's origin and ctx is live.
func (m *Manager) Login(ctx context.Context, id, serverURL string) error {
	done := make(chan error, 1) // read by the callback page, if the flow reached it
	err := m.login(ctx, id, serverURL, done)
	done <- err
	return err
}

var errServerChanged = errors.New("server changed during sign-in")

func (m *Manager) login(ctx context.Context, id, serverURL string, done chan error) error {
	m.mu.Lock()
	a := m.accounts[id]
	m.mu.Unlock()
	if a == nil || a.origin != vault.Origin(serverURL) {
		return errServerChanged
	}
	// Check that the Keychain works before opening a browser.
	if err := m.store.Ready(); err != nil {
		return storeUnavailable(err)
	}
	trail := &trail{base: Guard{Listen: m.listen}}
	client := &http.Client{Timeout: m.client.Timeout, Transport: trail}
	// A refresh must name the resource the authorization request named.
	var resource string
	var issued *grant
	coded := -1 // requests sent before the code came back
	h, err := mcpauth.NewAuthorizationCodeHandler(&mcpauth.AuthorizationCodeHandlerConfig{
		DynamicClientRegistrationConfig: &mcpauth.DynamicClientRegistrationConfig{
			Metadata: &oauthex.ClientRegistrationMetadata{
				ClientName:              "CoatCheck",
				ClientURI:               "https://github.com/campfireshuffle/coatcheck",
				LogoURI:                 "https://raw.githubusercontent.com/campfireshuffle/coatcheck/main/web/public/apple-touch-icon.png",
				SoftwareID:              "coatcheck",
				SoftwareVersion:         Version,
				RedirectURIs:            []string{m.redirectURL},
				GrantTypes:              []string{"authorization_code", "refresh_token"},
				ResponseTypes:           []string{"code"},
				TokenEndpointAuthMethod: "none",
			},
		},
		RedirectURL: m.redirectURL,
		AuthorizationCodeFetcher: func(ctx context.Context, args *mcpauth.AuthorizationArgs) (*mcpauth.AuthorizationResult, error) {
			if u, err := url.Parse(args.URL); err == nil {
				resource = u.Query().Get("resource")
			}
			res, err := m.fetchCode(ctx, args, done)
			if err == nil {
				coded = trail.sent()
			}
			return res, err
		},
		RequestRefreshToken: true,
		Client:              client,
		// The session is saved once the whole flow succeeds. Until then the
		// SDK reads the issued token as it is, and never refreshes it.
		NewTokenSource: func(ctx context.Context, cfg *oauth2.Config, tok *oauth2.Token) (oauth2.TokenSource, error) {
			refresher, _ := ctx.Value(oauth2.HTTPClient).(*http.Client)
			issued = &grant{cfg, tok, refresher}
			return oauth2.StaticTokenSource(tok), nil
		},
	})
	if err != nil {
		return err
	}
	req, resp, err := probe(ctx, client, serverURL)
	if err == nil {
		return ErrNoAuthNeeded
	}
	if !errors.Is(err, ErrSignedOut) {
		return err
	}
	err = h.Authorize(ctx, req, resp)
	switch {
	case err != nil && coded >= 0 && trail.sent() == coded:
		// Nothing but the authorization response was checked since the code came back.
		return failure(err, "authorization response refused: issuer (iss) not accepted")
	case err != nil:
		return failure(err, trail.failed())
	case issued == nil:
		return &Error{Cause: "authorization failed", Detail: "no token issued"}
	}
	return m.signIn(ctx, id, a, resource, issued)
}

// grant is what a code exchange issued, and the client that refreshes it.
type grant struct {
	cfg    *oauth2.Config
	token  *oauth2.Token
	client *http.Client
}

// Check asks serverURL to initialize without credentials. It returns nil if
// the server answers as MCP, ErrSignedOut if it asks for an OAuth sign-in,
// and an *Error saying why it is unavailable otherwise.
func (m *Manager) Check(ctx context.Context, serverURL string) error {
	_, resp, err := probe(ctx, m.client, serverURL)
	if resp != nil {
		resp.Body.Close()
	}
	return err
}

// signIn saves the session over a's file, if a is still the server's sign-in
// and the flow's context is live. resource is what the authorization named.
func (m *Manager) signIn(ctx context.Context, id string, a *account, resource string, issued *grant) error {
	session := vault.NewSession(issued.cfg, issued.token)
	session.ResourceOrigin = a.origin
	session.Resource = resource
	a.mu.Lock()
	defer a.mu.Unlock()
	m.mu.Lock()
	current := m.accounts[id] == a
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
	a.err, a.refused, a.failing = nil, nil, nil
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
// starts discovery; one that answers as MCP yields nil.
func probe(ctx context.Context, client *http.Client, serverURL string) (*http.Request, *http.Response, error) {
	body := []byte(`{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"coatcheck","version":"0"}}}`)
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
	return nil, nil, nil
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

// refreshing persists refreshed tokens so restarts keep the newest refresh
// token. The caller holds m.mu.
func (m *Manager) refreshing(id string, a *account, session *vault.Session, ctx context.Context, client *http.Client) Source {
	cfg := session.Config()
	ctx = context.WithValue(ctx, oauth2.HTTPClient, withResource(client, session.Resource))
	last, _ := json.Marshal(vault.NewSession(cfg, session.Token))
	return &savingSource{manager: m, id: id, account: a, gen: a.gen, resource: session.Resource, cfg: cfg, ctx: ctx, src: cfg.TokenSource(ctx, session.Token), tok: session.Token, last: string(last)}
}

type savingSource struct {
	manager  *Manager
	id       string
	account  *account
	gen      int
	resource string
	cfg      *oauth2.Config
	ctx      context.Context // refreshes run in it
	mu       sync.Mutex
	src      oauth2.TokenSource
	tok      *oauth2.Token // the newest token
	last     string
	refused  error // why the sign-in ended, answered from then on
	// renewed is the access token Renew last got, until the server takes it.
	renewed string
	// rejected is the access token whose renewal waits until retryAt; wait
	// doubles with each renewal that does not help.
	rejected string
	retryAt  time.Time
	wait     time.Duration
	unsure   atomic.Bool // renewed or rejected is set
}

func (s *savingSource) Token() (*oauth2.Token, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.token()
}

func (s *savingSource) Renew(stale *oauth2.Token) (*oauth2.Token, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tok, err := s.token()
	if err != nil || tok.AccessToken != stale.AccessToken {
		return tok, err // refreshed since, or refused
	}
	switch {
	case tok.AccessToken == s.rejected:
		if time.Now().Before(s.retryAt) {
			return nil, ErrRenewLater
		}
	case tok.AccessToken == s.renewed:
		// Renewed, and rejected before the server took it.
		s.backOff(tok, rejectedRenewed)
		return nil, ErrRenewLater
	case tok.RefreshToken == "":
		s.backOff(tok, noRefreshToken)
		return nil, ErrRenewLater
	}
	expired := *tok
	expired.Expiry = time.Unix(1, 0)
	s.src = s.cfg.TokenSource(s.ctx, &expired)
	renewed, err := s.token()
	if ended := (*Ended)(nil); err != nil && !errors.As(err, &ended) {
		if s.tok.AccessToken == tok.AccessToken {
			// Nothing was issued: keep the token, so the next call does not refresh.
			s.src = s.cfg.TokenSource(s.ctx, tok)
		}
		s.backOff(tok, &Error{Cause: "sign-in renewal failed", Detail: refreshDetail(err)})
	}
	if err == nil {
		s.renewed = renewed.AccessToken
		s.unsure.Store(true)
	}
	return renewed, err
}

// firstWait and lastWait bound the wait between renewals that do not help.
var firstWait, lastWait = 30 * time.Second, 30 * time.Minute

var rejectedRenewed = &Error{Cause: "server rejected a renewed token"}

func (s *savingSource) Reject(fresh *oauth2.Token) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.refused == nil && s.tok.AccessToken == fresh.AccessToken && s.rejected != fresh.AccessToken {
		s.backOff(fresh, rejectedRenewed)
	}
}

func (s *savingSource) Accept(tok *oauth2.Token) {
	if !s.unsure.Load() {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tok.AccessToken != tok.AccessToken {
		return
	}
	if s.rejected != "" {
		s.mark(nil)
	}
	s.renewed, s.rejected, s.retryAt, s.wait = "", "", time.Time{}, 0
	s.unsure.Store(false)
}

// backOff waits before renewing tok again, and says why in status, without
// saving it: the sign-in still holds a refresh token. The caller holds s.mu.
func (s *savingSource) backOff(tok *oauth2.Token, why *Error) {
	s.wait = min(max(2*s.wait, firstWait), lastWait)
	s.rejected, s.retryAt = tok.AccessToken, time.Now().Add(s.wait)
	s.unsure.Store(true)
	s.mark(why)
}

// mark sets why the last renewal did not work, if this is still the
// account's source. The caller holds s.mu.
func (s *savingSource) mark(why *Error) {
	m, a := s.manager, s.account
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.accounts[s.id] == a && a.gen == s.gen {
		a.failing = why
	}
}

// refuse answers every later call with why and, if this is still the
// account's source, marks it as needing a sign-in, in its file too, so a
// restart keeps it. The caller holds s.mu.
func (s *savingSource) refuse(why *Error) error {
	s.refused = &Ended{why}
	m, a := s.manager, s.account
	a.mu.Lock()
	defer a.mu.Unlock()
	m.mu.Lock()
	kept := m.accounts[s.id] == a && a.gen == s.gen
	if kept {
		a.refused = why
	}
	m.mu.Unlock()
	if !kept {
		return s.refused
	}
	session := vault.NewSession(s.cfg, s.tok)
	session.ResourceOrigin, session.Resource = a.origin, s.resource
	session.Refused = &vault.Refusal{Cause: why.Cause, Detail: why.Detail}
	if err := m.store.Save(s.id, session); err != nil {
		slog.Warn("credential store failed", "error", err)
	}
	return s.refused
}

// The caller holds s.mu.
func (s *savingSource) token() (*oauth2.Token, error) {
	if s.refused != nil {
		return nil, s.refused
	}
	tok, err := s.src.Token()
	if err != nil {
		slog.Warn("refresh failed", "server", s.id, "detail", refreshDetail(err))
		if s.tok.RefreshToken == "" {
			return nil, s.refuse(noRefreshToken)
		}
		if why := refusal(err); why != nil {
			return nil, s.refuse(why)
		}
		return nil, err
	}
	s.tok = tok
	session := vault.NewSession(s.cfg, tok)
	raw, err := json.Marshal(session)
	if err != nil {
		return nil, err
	}
	if string(raw) == s.last {
		return tok, nil
	}
	m, a := s.manager, s.account
	a.mu.Lock()
	defer a.mu.Unlock()
	m.mu.Lock()
	current := m.accounts[s.id] == a && a.gen == s.gen
	m.mu.Unlock()
	if !current {
		// A request already in flight may finish, but cannot restore a session.
		return tok, nil
	}
	session.ResourceOrigin = a.origin
	session.Resource = s.resource
	err = m.store.Save(s.id, session)
	m.mu.Lock()
	defer m.mu.Unlock()
	if err != nil {
		a.err = err
		return nil, fmt.Errorf("save refreshed token: %w", err)
	}
	a.err = nil
	s.last = string(raw)
	return tok, nil
}
