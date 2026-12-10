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

// Version is CoatCheck's version, sent when it registers with an authorization server.
var Version = "dev"

// Error says why an upstream or a sign-in failed. Cause is one plain line to
// show. Detail is safe to show: it never holds a body, a query or a token.
type Error struct {
	Cause  string `json:"cause"`
	Detail string `json:"detail,omitempty"`
}

func (e *Error) Error() string { return e.Cause }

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
	source oauth2.TokenSource // nil: signed out
	err    error              // why the file could not be read or saved
}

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
// has. A server that is gone or moved to another origin is signed out, and
// files of servers not in targets are deleted, so none is ever read again.
// Files not read yet, or that failed to read, are read. Calls must not overlap.
func (m *Manager) Configure(targets map[string]string) {
	dropped, unread := map[string]*account{}, map[string]*account{}
	m.mu.Lock()
	for id, a := range m.accounts {
		if rawURL, ok := targets[id]; !ok || vault.Origin(rawURL) != a.origin {
			dropped[id] = a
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
	for id, a := range dropped {
		a.mu.Lock()
		m.remove(id)
		a.mu.Unlock()
	}
	ids, err := m.store.IDs()
	if err != nil {
		slog.Warn("could not list sign-ins", "error", err)
	}
	for _, id := range ids {
		if _, ok := targets[id]; !ok {
			m.remove(id)
		}
	}
	for id, a := range unread {
		m.load(id, a)
	}
}

// remove deletes id's file. A failure is logged; the file stays unreachable.
func (m *Manager) remove(id string) {
	if err := m.store.Delete(id); err != nil {
		slog.Warn("could not delete a sign-in", "server", id, "error", err)
	}
}

// load reads a's file. A file signed in to another origin is deleted, never
// handed out.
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
		m.remove(id)
		session = nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	a.err = err
	if session != nil {
		a.source = m.saving(id, a, session)
	}
}

// TokenSource returns the source of the server's sign-in, if it has one for
// this resource origin, and none if it is signed out.
func (m *Manager) TokenSource(ctx context.Context, id, serverURL string) (oauth2.TokenSource, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a := m.accounts[id]
	if a == nil {
		return nil, nil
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

// State reports the server's sign-in as last read or saved, without I/O.
func (m *Manager) State(id string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a := m.accounts[id]
	if a == nil {
		return false, nil
	}
	return a.source != nil, a.err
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
	a.source, a.err = nil, nil
	return nil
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
	var saveErr error
	saved := false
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
			return m.fetchCode(ctx, args, done)
		},
		RequestRefreshToken: true,
		Client:              client,
		NewTokenSource: func(ctx context.Context, cfg *oauth2.Config, tok *oauth2.Token) (oauth2.TokenSource, error) {
			src, err := m.signIn(ctx, id, a, serverURL, cfg, tok)
			saveErr, saved = err, err == nil
			return src, err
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
	case saveErr != nil:
		return saveErr
	case err != nil:
		return failure(err, trail.failed())
	case !saved:
		return &Error{Cause: "authorization failed", Detail: "no token issued"}
	}
	return nil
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
// and the flow's context is live.
func (m *Manager) signIn(ctx context.Context, id string, a *account, serverURL string, cfg *oauth2.Config, tok *oauth2.Token) (oauth2.TokenSource, error) {
	session := vault.NewSession(cfg, tok)
	session.ResourceOrigin = a.origin
	session.Resource = serverURL
	a.mu.Lock()
	defer a.mu.Unlock()
	m.mu.Lock()
	current := m.accounts[id] == a
	m.mu.Unlock()
	switch {
	case ctx.Err() != nil:
		return nil, errors.New("sign-in canceled")
	case !current:
		return nil, errServerChanged
	}
	if err := m.store.Save(id, session); err != nil {
		return nil, storeUnavailable(err)
	}
	// The flow's context ends with the sign-in request; refreshes outlive it.
	client, _ := ctx.Value(oauth2.HTTPClient).(*http.Client)
	m.mu.Lock()
	defer m.mu.Unlock()
	a.gen++
	a.err = nil
	a.source = m.refreshing(id, a, session, context.WithoutCancel(ctx), client)
	return a.source, nil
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

// trail remembers a sign-in's last failed request, without its query.
type trail struct {
	base http.RoundTripper
	mu   sync.Mutex
	last string
}

func (t *trail) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	what := req.Method + " " + req.URL.Host + req.URL.Path
	var op *net.OpError
	switch {
	case errors.As(err, &op):
		what += ": " + op.Error()
	case err != nil:
		what += ": failed"
	case resp.StatusCode < 400:
		return resp, nil
	default:
		what += fmt.Sprintf(": HTTP %d", resp.StatusCode)
	}
	t.mu.Lock()
	t.last = what
	t.mu.Unlock()
	return resp, err
}

func (t *trail) failed() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.last
}

// saving is the source of a's session read from its file.
func (m *Manager) saving(id string, a *account, session *vault.Session) oauth2.TokenSource {
	return m.refreshing(id, a, session, context.Background(), nil)
}

// refreshing persists refreshed tokens so restarts keep the newest refresh
// token. The caller holds m.mu. A nil client is the manager's own.
func (m *Manager) refreshing(id string, a *account, session *vault.Session, ctx context.Context, client *http.Client) oauth2.TokenSource {
	if client == nil {
		client = m.client
	}
	cfg := session.Config()
	ctx = context.WithValue(ctx, oauth2.HTTPClient, withResource(client, session.Resource))
	last, _ := json.Marshal(vault.NewSession(cfg, session.Token))
	return &savingSource{manager: m, id: id, account: a, gen: a.gen, resource: session.Resource, cfg: cfg, src: cfg.TokenSource(ctx, session.Token), last: string(last)}
}

type savingSource struct {
	manager  *Manager
	id       string
	account  *account
	gen      int
	resource string
	cfg      *oauth2.Config
	src      oauth2.TokenSource
	mu       sync.Mutex
	last     string
}

func (s *savingSource) Token() (*oauth2.Token, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tok, err := s.src.Token()
	if err != nil {
		slog.Warn("refresh failed", "server", s.id, "detail", refreshDetail(err))
		return nil, err
	}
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
