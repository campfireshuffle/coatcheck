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

// profile is a stored session, read once and then refreshed in memory.
type profile struct {
	origin  string
	session *vault.Session
	err     error
	source  oauth2.TokenSource
}

// Manager keys sessions by credential ID. Configure names the IDs the saved
// config refers to; no other session is ever handed out, so a session the
// Keychain fails to delete stays unreachable.
type Manager struct {
	redirectURL string
	listen      string
	client      *http.Client

	// An ID's lock is held for reading while its session is read or saved,
	// and for writing while it is deleted. IDs never wait on each other.
	locks map[string]*sync.RWMutex

	mu       sync.Mutex
	targets  map[string]string // credential ID -> resource origin
	profiles map[string]*profile
	signing  map[string]bool // saved, but not yet in the config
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

// NewManager serves sign-ins at redirectURL, on coatcheck's own listener.
func NewManager(redirectURL string) *Manager {
	redirect, _ := url.Parse(redirectURL)
	return &Manager{
		redirectURL: redirectURL,
		listen:      redirect.Host,
		client:      &http.Client{Timeout: 30 * time.Second, Transport: Guard{Listen: redirect.Host}},
		locks:       map[string]*sync.RWMutex{},
		targets:     map[string]string{},
		profiles:    map[string]*profile{},
		signing:     map[string]bool{},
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

// Configure switches to targets (credential ID to server URL), the sign-ins
// the saved config refers to. It reads new sessions and ones that failed to
// read; a failed save is retried by the next refresh. Calls must not overlap.
func (m *Manager) Configure(targets map[string]string) {
	origins := map[string]string{}
	loaded := map[string]*profile{}
	m.mu.Lock()
	for id, rawURL := range targets {
		origins[id] = vault.Origin(rawURL)
		if a := m.profiles[id]; a == nil || a.err != nil && a.source == nil || a.origin != origins[id] {
			loaded[id] = nil
		}
	}
	m.mu.Unlock()
	for id := range loaded {
		loaded[id] = m.load(id, origins[id], targets[id])
	}
	m.mu.Lock()
	m.targets = origins
	for id, a := range loaded {
		m.profiles[id] = a
	}
	for id := range m.profiles {
		if _, ok := origins[id]; !ok && !m.signing[id] {
			delete(m.profiles, id)
		}
	}
	m.mu.Unlock()
}

// Forget deletes those of ids the config no longer refers to, such as the
// ones a saved change dropped. A failed delete is logged and leaves an item
// nothing refers to; it never fails the change.
func (m *Manager) Forget(ids []string) {
	for _, id := range ids {
		m.mu.Lock()
		_, kept := m.targets[id]
		m.mu.Unlock()
		if kept {
			continue
		}
		l := m.lock(id)
		l.Lock()
		err := vault.Delete(id)
		l.Unlock()
		m.mu.Lock()
		delete(m.locks, id)
		m.mu.Unlock()
		if err != nil {
			slog.Warn("could not delete an unused sign-in", "item", id, "error", err)
		}
	}
}

// load reads id's session for origin. A session bound to another origin is
// never handed out.
func (m *Manager) load(id, origin, serverURL string) *profile {
	l := m.lock(id)
	l.RLock()
	defer l.RUnlock()
	a := &profile{origin: origin}
	a.session, a.err = vault.Load(id)
	if a.err != nil || a.session == nil || a.session.ResourceOrigin != origin {
		a.session = nil
		return a
	}
	resource := a.session.Resource
	if resource == "" {
		resource = serverURL
	}
	cfg := a.session.Config()
	ctx := context.WithValue(context.Background(), oauth2.HTTPClient, withResource(m.client, resource))
	a.source = m.saving(id, a, resource, cfg, a.session.Token, cfg.TokenSource(ctx, a.session.Token))
	return a
}

func (m *Manager) lock(id string) *sync.RWMutex {
	m.mu.Lock()
	defer m.mu.Unlock()
	l := m.locks[id]
	if l == nil {
		l = new(sync.RWMutex)
		m.locks[id] = l
	}
	return l
}

// TokenSource returns id's session only if the config refers to it for this
// resource origin, and none if the config refers to no session.
func (m *Manager) TokenSource(ctx context.Context, id, serverURL string) (oauth2.TokenSource, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	origin, ok := m.targets[id]
	a := m.profiles[id]
	if !ok || a == nil {
		return nil, nil
	}
	if origin == "" {
		return nil, ErrSignedOut // an invalid URL matches no origin
	}
	if origin != vault.Origin(serverURL) {
		return nil, ErrSignedOut
	}
	if a.source == nil && a.err != nil {
		return nil, fmt.Errorf("read keychain: %w", a.err)
	}
	// A source whose last save failed saves again on its next refresh.
	return a.source, nil
}

// State reads the loaded session state without accessing the Keychain.
func (m *Manager) State(id string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a := m.profiles[id]
	if _, ok := m.targets[id]; !ok || a == nil {
		return false, nil
	}
	return a.source != nil, a.err
}

// Login runs the browser sign-in flow against serverURL. It saves the session
// under a new credential ID and calls commit with it; the sign-in counts only
// once commit has saved the config.
func (m *Manager) Login(ctx context.Context, serverURL string, commit func(id string) error) error {
	done := make(chan error, 1) // read by the callback page, if the flow reached it
	err := m.login(ctx, serverURL, commit, done)
	done <- err
	return err
}

func (m *Manager) login(ctx context.Context, serverURL string, commit func(id string) error, done chan error) error {
	// Check that the Keychain works before opening a browser.
	if _, err := vault.Load(vault.NewID()); err != nil {
		return storeUnavailable(err)
	}
	trail := &trail{base: Guard{Listen: m.listen}}
	client := &http.Client{Timeout: m.client.Timeout, Transport: trail}
	var commitErr error
	committed := false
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
			return m.signIn(ctx, serverURL, cfg, tok, func(id string) error {
				commitErr = commit(id)
				committed = commitErr == nil
				return commitErr
			})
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
	case commitErr != nil:
		return commitErr // the caller's own error
	case err != nil:
		return failure(err, trail.failed())
	case !committed:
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

// signIn saves a new session under a new ID, then commits it.
func (m *Manager) signIn(ctx context.Context, serverURL string, cfg *oauth2.Config, tok *oauth2.Token, commit func(id string) error) (oauth2.TokenSource, error) {
	origin := vault.Origin(serverURL)
	id := vault.NewID()
	session := vault.NewSession(cfg, tok)
	session.ResourceOrigin = origin
	session.Resource = serverURL
	a := &profile{origin: origin, session: session}
	// The flow's context ends with the sign-in request; refreshes outlive it.
	client, _ := ctx.Value(oauth2.HTTPClient).(*http.Client)
	if client == nil {
		client = m.client
	}
	refreshCtx := context.WithValue(context.WithoutCancel(ctx), oauth2.HTTPClient, withResource(client, serverURL))
	a.source = m.saving(id, a, serverURL, cfg, tok, cfg.TokenSource(refreshCtx, tok))
	m.mu.Lock()
	m.signing[id] = true
	m.profiles[id] = a
	m.mu.Unlock()
	refused := false
	defer func() {
		m.mu.Lock()
		delete(m.signing, id)
		if _, ok := m.targets[id]; !ok {
			delete(m.profiles, id)
		}
		m.mu.Unlock()
		if refused {
			m.Forget([]string{id})
		}
	}()
	if err := vault.Save(id, session); err != nil {
		return nil, storeUnavailable(err)
	}
	if err := commit(id); err != nil {
		refused = true // the config never referred to id
		return nil, err
	}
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

// saving persists refreshed tokens so restarts keep the newest refresh token.
func (m *Manager) saving(key string, a *profile, resource string, cfg *oauth2.Config, initial *oauth2.Token, src oauth2.TokenSource) oauth2.TokenSource {
	last, _ := json.Marshal(vault.NewSession(cfg, initial))
	return &savingSource{manager: m, profile: a, key: key, resource: resource, cfg: cfg, src: src, last: string(last)}
}

type savingSource struct {
	manager  *Manager
	profile  *profile
	key      string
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
		slog.Warn("refresh failed", "item", s.key, "detail", refreshDetail(err))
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
	m := s.manager
	l := m.lock(s.key)
	l.RLock()
	defer l.RUnlock()
	m.mu.Lock()
	current := m.profiles[s.key] == s.profile
	m.mu.Unlock()
	if !current {
		// A request already in flight may finish, but cannot restore a session.
		return tok, nil
	}
	session.ResourceOrigin = s.profile.origin
	session.Resource = s.resource
	err = vault.Save(s.key, session)
	m.mu.Lock()
	defer m.mu.Unlock()
	if err != nil {
		s.profile.err = err
		return nil, fmt.Errorf("save refreshed token: %w", err)
	}
	s.profile.err = nil
	s.profile.session = session
	s.last = string(raw)
	return tok, nil
}
