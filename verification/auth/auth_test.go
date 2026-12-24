// Package authcheck verifies the real auth manager and HTTP server against a
// strict, local OAuth server. Nothing in this package accesses the OS keychain.
package authcheck

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math/rand"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/campfireshuffle/coatcheck/internal/auth"
	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/server"
	"github.com/campfireshuffle/coatcheck/internal/vault"
	"github.com/zalando/go-keyring"
	"golang.org/x/oauth2"
)

const harnessCredential = "harness-secret-must-not-reach-upstream"

type grant struct{ profile, issuer, challenge, redirect, client string }
type refreshGrant struct{ profile, issuer, client string }
type access struct {
	profile string
	valid   bool
}
type authority struct {
	mu           sync.Mutex
	base         string
	seq          int
	clients      map[string][]string
	codes        map[string]grant
	refresh      map[string]refreshGrant
	uses         map[string]int
	latest       map[string]string
	tokens       map[string]access
	signins      map[string]int
	issues       []string
	stableAccess bool
	loginProfile string
	refreshGate  *refreshGate
	loginGate    *refreshGate
}

type refreshGate struct{ entered, release chan struct{} }

func (a *authority) id(prefix string) string { a.seq++; return fmt.Sprintf("%s-%06d", prefix, a.seq) }
func jsonReply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
func (a *authority) issue(w http.ResponseWriter, profile, issuer, client string) {
	at := a.id("upstream-access-secret-" + profile)
	if a.stableAccess {
		at = "upstream-access-secret-stable-" + profile
	}
	rt := a.id("refresh-secret-" + profile)
	a.tokens[at] = access{profile, true}
	a.refresh[rt] = refreshGrant{profile, issuer, client}
	a.latest[profile] = rt
	// oauth2's ten-second early-expiry window makes this refresh deterministically,
	// with no clock sleeps. The resource's explicit expiry operation is independent.
	jsonReply(w, map[string]any{"access_token": at, "refresh_token": rt, "token_type": "Bearer", "expires_in": 1})
}
func (a *authority) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	p := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	switch {
	case strings.HasPrefix(r.URL.Path, "/.well-known/oauth-protected-resource/"):
		profile := p[len(p)-2]
		jsonReply(w, map[string]any{"resource": a.base + "/" + profile + "/mcp", "authorization_servers": []string{a.base + "/" + profile}, "bearer_methods_supported": []string{"header"}})
	case strings.HasPrefix(r.URL.Path, "/.well-known/oauth-authorization-server/"):
		profile := p[len(p)-1]
		issuer := a.base + "/" + profile
		jsonReply(w, map[string]any{"issuer": issuer, "authorization_endpoint": issuer + "/authorize", "token_endpoint": issuer + "/token", "registration_endpoint": issuer + "/register", "response_types_supported": []string{"code"}, "grant_types_supported": []string{"authorization_code", "refresh_token"}, "token_endpoint_auth_methods_supported": []string{"none"}, "code_challenge_methods_supported": []string{"S256"}, "scopes_supported": []string{"offline_access"}})
	case len(p) == 2 && p[1] == "register":
		var in struct {
			RedirectURIs []string `json:"redirect_uris"`
			Auth         string   `json:"token_endpoint_auth_method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil || len(in.RedirectURIs) != 1 || in.Auth != "none" {
			http.Error(w, "invalid registration", 400)
			return
		}
		id := a.id("client")
		a.clients[id] = in.RedirectURIs
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(201)
		jsonReply(w, map[string]any{"client_id": id, "redirect_uris": in.RedirectURIs, "token_endpoint_auth_method": "none"})
	case len(p) == 2 && p[1] == "authorize":
		q := r.URL.Query()
		redirects := a.clients[q.Get("client_id")]
		if len(redirects) != 1 || redirects[0] != q.Get("redirect_uri") || q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" || q.Get("response_type") != "code" || q.Get("state") == "" {
			http.Error(w, "invalid authorization", 400)
			return
		}
		code := a.id("code")
		profile := p[0]
		if a.loginProfile != "" {
			profile = a.loginProfile
		}
		a.codes[code] = grant{profile, p[0], q.Get("code_challenge"), q.Get("redirect_uri"), q.Get("client_id")}
		a.signins[profile]++
		u, _ := url.Parse(q.Get("redirect_uri"))
		v := u.Query()
		v.Set("code", code)
		v.Set("state", q.Get("state"))
		u.RawQuery = v.Encode()
		http.Redirect(w, r, u.String(), 302)
	case len(p) == 2 && p[1] == "token":
		_ = r.ParseForm()
		switch r.Form.Get("grant_type") {
		case "authorization_code":
			if gate := a.loginGate; gate != nil {
				a.loginGate = nil
				close(gate.entered)
				<-gate.release
			}
			code := r.Form.Get("code")
			g, ok := a.codes[code]
			sum := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
			if !ok || g.issuer != p[0] || g.client != r.Form.Get("client_id") || g.redirect != r.Form.Get("redirect_uri") || g.challenge != base64.RawURLEncoding.EncodeToString(sum[:]) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				jsonReply(w, map[string]string{"error": "invalid_grant"})
				return
			}
			delete(a.codes, code)
			a.issue(w, g.profile, g.issuer, g.client)
		case "refresh_token":
			if gate := a.refreshGate; gate != nil {
				a.refreshGate = nil
				close(gate.entered)
				<-gate.release
			}
			rt := r.Form.Get("refresh_token")
			a.uses[rt]++
			g, ok := a.refresh[rt]
			if !ok || a.uses[rt] > 1 || g.issuer != p[0] || g.client != r.Form.Get("client_id") {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(400)
				jsonReply(w, map[string]string{"error": "invalid_grant", "error_description": fmt.Sprintf("refresh rejected: known=%t uses=%d issuer_match=%t client_match=%t", ok, a.uses[rt], g.issuer == p[0], g.client == r.Form.Get("client_id"))})
				return
			}
			a.issue(w, g.profile, g.issuer, g.client)
		default:
			http.Error(w, "unsupported grant", 400)
		}
	case len(p) == 2 && p[1] == "mcp":
		h := r.Header.Get("Authorization")
		if strings.Contains(h, harnessCredential) {
			a.issues = append(a.issues, "P4 harness Authorization reached upstream")
		}
		tok, ok := a.tokens[strings.TrimPrefix(h, "Bearer ")]
		expected := p[0]
		if expected == "shared" {
			expected = r.Header.Get("X-Expected-Profile")
		}
		if ok && tok.profile != expected {
			a.issues = append(a.issues, "P5 cross-profile access token")
		}
		if !ok || !tok.valid || tok.profile != expected {
			w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer resource_metadata="%s/.well-known/oauth-protected-resource/%s/mcp"`, a.base, p[0]))
			w.WriteHeader(401)
			return
		}
		jsonReply(w, map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"tools": []any{}}})
	default:
		http.NotFound(w, r)
	}
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}
func (b *lockedBuffer) String() string { b.mu.Lock(); defer b.mu.Unlock(); return b.b.String() }

type rig struct {
	t                 *testing.T
	a                 *authority
	up, local         *httptest.Server
	dispatchMu        sync.RWMutex
	handler           http.Handler
	cfg               *config.Config
	path              string
	logs              lockedBuffer
	active            map[string]bool
	expectedLogins    map[string]int
	observations      []string
	client            *http.Client
	reference         bool
	referenceSessions map[string]*vault.Session
	referenceMu       sync.Mutex
}

func listen(t *testing.T, port int, h http.Handler) *httptest.Server {
	t.Helper()
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		t.Fatal(err)
	}
	s := httptest.NewUnstartedServer(h)
	s.Listener = ln
	s.Start()
	t.Cleanup(s.Close)
	return s
}
func newRig(t *testing.T, profiles int, reference bool) *rig {
	t.Helper()
	if os.Getenv("COATCHECK_AUTH_SYNC_MOCK") != "1" {
		t.Fatal("use verification/auth/run.sh: keyring.MockInit needs test-only synchronization")
	}
	keyring.MockInit()
	// Keep the fixture below the loopback ephemeral-port budget during a long
	// campaign. This changes connection reuse, not token-source synchronization.
	oldTransport := http.DefaultTransport
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxIdleConnsPerHost = 64
	transport.MaxIdleConns = 256
	http.DefaultTransport = transport
	t.Cleanup(func() { transport.CloseIdleConnections(); http.DefaultTransport = oldTransport })
	r := &rig{t: t, active: map[string]bool{}, expectedLogins: map[string]int{}, client: &http.Client{Timeout: 10 * time.Second}, reference: reference, referenceSessions: map[string]*vault.Session{}}
	r.a = &authority{clients: map[string][]string{}, codes: map[string]grant{}, refresh: map[string]refreshGrant{}, uses: map[string]int{}, latest: map[string]string{}, tokens: map[string]access{}, signins: map[string]int{}}
	r.up = listen(t, 18101, r.a)
	r.a.base = r.up.URL
	r.cfg = &config.Config{Listen: "127.0.0.1:18102"}
	for i := 0; i < profiles; i++ {
		if _, err := r.cfg.SetProfile(profileName(i), config.Profile{}); err != nil {
			t.Fatal(err)
		}
		if _, err := r.cfg.ReplaceServer(serverName(profileName(i)), &config.Server{URL: r.up.URL + "/shared/mcp"}, []string{profileName(i)}); err != nil {
			t.Fatal(err)
		}
	}
	r.path = filepath.Join(t.TempDir(), "config.toml")
	if err := r.cfg.Save(r.path); err != nil {
		t.Fatal(err)
	}
	r.local = listen(t, 18102, http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		r.dispatchMu.RLock()
		h := r.handler
		r.dispatchMu.RUnlock()
		h.ServeHTTP(w, q)
	}))
	r.restart()
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&r.logs, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	dir, err := os.MkdirTemp(os.Getenv("COATCHECK_AUTH_SCRATCH"), "coatcheck-auth-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	browser(t, dir)
	return r
}

// browser puts an open command first on PATH that approves every sign-in:
// curl follows only local redirects from an auto-approving authorization endpoint.
func browser(t *testing.T, dir string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "open"), []byte("#!/bin/sh\nexec /usr/bin/curl --fail --silent --show-error --location --max-time 8 --proto '=http' \"$1\" >/dev/null 2>\"$COATCHECK_AUTH_SHIM_STDERR\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("COATCHECK_AUTH_SHIM_STDERR", filepath.Join(dir, "open.stderr"))
	t.Cleanup(func() {
		if t.Failed() {
			b, _ := os.ReadFile(filepath.Join(dir, "open.stderr"))
			if len(b) > 0 {
				t.Logf("open shim stderr: %s", b)
			}
		}
	})
}
func profileName(i int) string { return []string{"work", "personal", "third"}[i] }

// serverName names profile p's server; every one points at the same upstream.
func serverName(p string) string { return "x-" + p }

// key is the ID of profile p's server, which names its sign-in.
func (r *rig) key(p string) string {
	return r.cfg.Server(serverName(p)).ID
}

// store is the rig's sign-ins.
func (r *rig) store() *vault.Store { return vault.NewStore(config.Sessions(r.path)) }

// endpoint addresses profile p's server by ID, as the daemon does.
func (r *rig) endpoint(p string) string {
	return strings.TrimPrefix(r.cfg.Endpoint(r.cfg.Server(serverName(p))), "http://"+r.cfg.Listen)
}
func (r *rig) reset() {
	keyring.MockInit()
	r.a.mu.Lock()
	r.a.seq = 0
	r.a.clients = map[string][]string{}
	r.a.codes = map[string]grant{}
	r.a.refresh = map[string]refreshGrant{}
	r.a.uses = map[string]int{}
	r.a.latest = map[string]string{}
	r.a.tokens = map[string]access{}
	r.a.signins = map[string]int{}
	r.a.issues = nil
	r.a.mu.Unlock()
	r.active = map[string]bool{}
	r.expectedLogins = map[string]int{}
	r.observations = nil
	r.logs.mu.Lock()
	r.logs.b.Reset()
	r.logs.mu.Unlock()
	r.restart()
}
func (r *rig) restart() {
	cfg, err := config.Load(r.path)
	if err != nil {
		r.t.Fatal(err)
	}
	r.cfg = cfg
	s := server.New(r.path, cfg, fstest.MapFS{"index.html": {Data: []byte("test")}})
	r.dispatchMu.Lock()
	r.handler = s.Handler()
	r.dispatchMu.Unlock()
}
func (r *rig) call(method, path string) (int, string) {
	req, err := http.NewRequest(method, r.local.URL+path, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	if err != nil {
		r.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+harnessCredential)
	if strings.HasPrefix(path, "/v1/mcp/") {
		segment := strings.Split(strings.TrimPrefix(path, "/v1/mcp/"), "/")[0]
		req.Header.Set("X-Expected-Profile", strings.TrimPrefix(segment[:len(segment)-len("-")-12], "x-"))
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := r.client.Do(req)
	if err != nil {
		r.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		r.t.Fatal(err)
	}
	return resp.StatusCode, fmt.Sprintf("%v\n%s", resp.Header, b)
}

// tool calls an admin tool: 200 with its result, or 400 with why not.
func (r *rig) tool(name, args string) (int, string) {
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + name + `","arguments":` + args + `}}`
	req, err := http.NewRequest("POST", r.local.URL+"/v1/admin/mcp", strings.NewReader(body))
	if err != nil {
		r.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := r.client.Do(req)
	if err != nil {
		r.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		r.t.Fatal(err)
	}
	var out struct{ Result struct{ IsError bool } }
	if resp.StatusCode != 200 || json.Unmarshal(b, &out) != nil || out.Result.IsError {
		return http.StatusBadRequest, string(b)
	}
	return http.StatusOK, string(b)
}
func (r *rig) login(p string) {
	if r.reference {
		r.loginReference(p)
		return
	}
	r.a.mu.Lock()
	r.a.loginProfile = p
	r.a.mu.Unlock()
	status, body := r.tool("sign_in", `{"server":"`+serverName(p)+`"}`)
	r.observations = append(r.observations, body)
	if status != 200 {
		r.t.Fatalf("login setup: status=%d %s", status, body)
	}
	r.active[p] = true
	r.expectedLogins[p]++
}

func (r *rig) loginReference(p string) {
	r.a.mu.Lock()
	r.a.loginProfile = p
	r.a.mu.Unlock()
	issuer := r.up.URL + "/shared"
	redirect := r.local.URL + "/reference-callback"
	registration, _ := json.Marshal(map[string]any{"redirect_uris": []string{redirect}, "token_endpoint_auth_method": "none"})
	resp, err := r.client.Post(issuer+"/register", "application/json", bytes.NewReader(registration))
	if err != nil {
		r.t.Fatal(err)
	}
	var client struct {
		ID string `json:"client_id"`
	}
	err = json.NewDecoder(resp.Body).Decode(&client)
	resp.Body.Close()
	if err != nil || resp.StatusCode != 201 || client.ID == "" {
		r.t.Fatalf("reference registration: status=%d err=%v", resp.StatusCode, err)
	}
	verifier := strings.Repeat("v", 43)
	sum := sha256.Sum256([]byte(verifier))
	q := url.Values{"client_id": {client.ID}, "redirect_uri": {redirect}, "response_type": {"code"}, "state": {"reference-state"}, "code_challenge_method": {"S256"}, "code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}}
	browser := *r.client
	browser.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err = browser.Get(issuer + "/authorize?" + q.Encode())
	if err != nil {
		r.t.Fatal(err)
	}
	location, err := resp.Location()
	resp.Body.Close()
	if err != nil || resp.StatusCode != 302 {
		r.t.Fatalf("reference authorization: status=%d err=%v", resp.StatusCode, err)
	}
	if location.Query().Get("state") != "reference-state" {
		r.t.Fatal("reference state mismatch")
	}
	resp, err = r.client.PostForm(issuer+"/token", url.Values{"grant_type": {"authorization_code"}, "code": {location.Query().Get("code")}, "client_id": {client.ID}, "redirect_uri": {redirect}, "code_verifier": {verifier}})
	if err != nil {
		r.t.Fatal(err)
	}
	var tok struct {
		Access  string `json:"access_token"`
		Refresh string `json:"refresh_token"`
	}
	err = json.NewDecoder(resp.Body).Decode(&tok)
	resp.Body.Close()
	if err != nil || resp.StatusCode != 200 || tok.Refresh == "" {
		r.t.Fatalf("reference exchange: status=%d err=%v", resp.StatusCode, err)
	}
	cfg := &oauth2.Config{ClientID: client.ID, RedirectURL: redirect, Endpoint: oauth2.Endpoint{AuthURL: issuer + "/authorize", TokenURL: issuer + "/token"}}
	s := vault.NewSession(cfg, &oauth2.Token{AccessToken: tok.Access, RefreshToken: tok.Refresh, TokenType: "Bearer"})
	s.ResourceOrigin = vault.Origin(r.up.URL)
	r.commit(p, s)
	r.referenceSessions[p] = s
	r.active[p] = true
	r.expectedLogins[p]++
}

// commit saves s as p's server's sign-in, as sign-in does.
func (r *rig) commit(p string, s *vault.Session) {
	if err := r.store().Save(r.key(p), s); err != nil {
		r.t.Fatal(err)
	}
	r.restart()
}
func (r *rig) logout(p string) {
	status, body := r.tool("sign_out", `{"server":"`+serverName(p)+`"}`)
	r.observations = append(r.observations, body)
	if status != 200 {
		r.t.Fatalf("logout setup: %d %s", status, body)
	}
	r.active[p] = false
	delete(r.referenceSessions, p)
}
func (r *rig) requests(ps []string) []string {
	var wg sync.WaitGroup
	var mu sync.Mutex
	var issues []string
	for _, p := range ps {
		wg.Add(1)
		go func(p string) {
			defer wg.Done()
			var status int
			var body string
			if r.reference {
				status, body = r.direct(p)
			} else {
				status, body = r.call("POST", r.endpoint(p))
			}
			want := 503
			if r.active[p] {
				want = 200
			}
			if r.reference && !r.active[p] {
				want = 401
			}
			mu.Lock()
			defer mu.Unlock()
			r.observations = append(r.observations, body)
			if status != want {
				issues = append(issues, fmt.Sprintf("P1 %s request status=%d want=%d %s", p, status, want, body))
			}
		}(p)
	}
	wg.Wait()
	return issues
}

// The reference talks directly to the same protected resource, refreshing once
// per request under a lock. It shares protocol fixtures but not product refresh code.
func (r *rig) direct(p string) (int, string) {
	// Reference calls are deliberately serialized; the real daemon is tested concurrently.
	r.referenceMu.Lock()
	defer r.referenceMu.Unlock()
	req, _ := http.NewRequest("POST", r.up.URL+"/shared/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	req.Header.Set("X-Expected-Profile", p)
	if r.active[p] {
		s := r.referenceSessions[p]
		v := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {s.Token.RefreshToken}, "client_id": {s.ClientID}}
		resp, err := r.client.PostForm(s.TokenURL, v)
		if err != nil {
			r.t.Fatal(err)
		}
		var tok struct {
			Access  string `json:"access_token"`
			Refresh string `json:"refresh_token"`
			Error   string `json:"error_description"`
		}
		err = json.NewDecoder(resp.Body).Decode(&tok)
		resp.Body.Close()
		if err != nil {
			r.t.Fatal(err)
		}
		if resp.StatusCode != 200 {
			return resp.StatusCode, "reference refresh failed: " + tok.Error
		}
		s.Token = &oauth2.Token{AccessToken: tok.Access, RefreshToken: tok.Refresh, TokenType: "Bearer"}
		_ = r.store().Save(r.key(p), s)
		req.Header.Set("Authorization", "Bearer "+tok.Access)
	}
	resp, err := r.client.Do(req)
	if err != nil {
		r.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, fmt.Sprintf("%v\n%s", resp.Header, b)
}

func (r *rig) check() []string {
	status, body := r.tool("status", `{}`)
	if status != 200 {
		r.t.Fatalf("status setup: %d", status)
	}
	r.observations = append(r.observations, body)
	r.a.mu.Lock()
	defer r.a.mu.Unlock()
	var issues []string
	issues = append(issues, r.a.issues...)
	for token, n := range r.a.uses {
		if n > 1 {
			issues = append(issues, fmt.Sprintf("P2 refresh reused %d times (%s)", n, token))
		}
	}
	for p, active := range r.active {
		if r.a.signins[p] != r.expectedLogins[p] {
			issues = append(issues, "P1 unexpected second sign-in for "+p)
		}
		s, err := r.store().Load(r.key(p))
		if err != nil {
			r.t.Fatal(err)
		}
		if active && (s == nil || s.Token.RefreshToken != r.a.latest[p]) {
			issues = append(issues, "P3 newest refresh token not persisted for "+p)
		}
		if !active && s != nil {
			issues = append(issues, "logout session resurrected for "+p)
		}
	}
	all := strings.Join(r.observations, "\n") + r.logs.String()
	for at := range r.a.tokens {
		if strings.Contains(all, at) {
			issues = append(issues, "P4 upstream access token leaked to response or log")
			break
		}
	}
	r.observations = nil
	return issues
}
func assertClean(t *testing.T, where string, issues []string) {
	t.Helper()
	if len(issues) > 0 {
		t.Fatalf("%s: %s", where, strings.Join(issues, "; "))
	}
}

func TestSeededInterleavings(t *testing.T) {
	seeds := []int64{1, 17, 20260403, 922337}
	if raw := os.Getenv("COATCHECK_AUTH_SEED"); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		seeds = []int64{n}
	}
	for _, reference := range []bool{true, false} {
		for _, seed := range seeds {
			t.Run(fmt.Sprintf("reference=%t/seed=%d", reference, seed), func(t *testing.T) { runSeed(t, seed, reference) })
		}
	}
}
func runSeed(t *testing.T, seed int64, reference bool) {
	rng := rand.New(rand.NewSource(seed))
	n := 1 + rng.Intn(3)
	r := newRig(t, n, reference)
	exerciseSeed(t, r, seed, reference, rng, n)
}
func exerciseSeed(t *testing.T, r *rig, seed int64, reference bool, rng *rand.Rand, n int) {
	for i := 0; i < n; i++ {
		r.login(profileName(i))
	}
	assertClean(t, "initial login", r.check())
	for step := 0; step < 48; step++ {
		p := profileName(rng.Intn(n))
		op := rng.Intn(6)
		switch op {
		case 0, 1:
			ps := make([]string, 1+rng.Intn(8))
			for i := range ps {
				ps[i] = profileName(rng.Intn(n))
			}
			assertClean(t, fmt.Sprintf("seed=%d step=%d request", seed, step), r.requests(ps))
		case 2:
			r.a.mu.Lock()
			for at, v := range r.a.tokens {
				if v.profile == p {
					v.valid = false
					r.a.tokens[at] = v
				}
			}
			r.a.mu.Unlock()
			assertClean(t, fmt.Sprintf("seed=%d step=%d expire", seed, step), r.requests([]string{p, p, p}))
		case 3:
			r.restart()
			assertClean(t, fmt.Sprintf("seed=%d step=%d restart", seed, step), r.requests([]string{p, p}))
		case 4:
			if !r.active[p] {
				r.login(p)
			}
		case 5:
			r.logout(p)
		}
		assertClean(t, fmt.Sprintf("seed=%d step=%d op=%d", seed, step, op), r.check())
	}
	r.a.mu.Lock()
	refreshes := 0
	for _, uses := range r.a.uses {
		refreshes += uses
	}
	r.a.mu.Unlock()
	t.Logf("seed=%d profiles=%d steps=48 refreshes=%d reference=%t", seed, n, refreshes, reference)
}

func TestManagerLoginRefreshRestart(t *testing.T) {
	r := newRig(t, 1, false)
	var manager *auth.Manager
	callback := listen(t, 18103, http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) { manager.Callback(w, q) }))
	store := r.store()
	manager = auth.NewManager(callback.URL+"/oauth/callback", store)
	ctx, cancel := context.WithCancel(context.Background())
	upstream := r.up.URL + "/work/mcp"
	id := r.key("work")
	manager.Configure(map[string]string{id: upstream})
	if err := manager.Login(ctx, id, upstream, auth.Client{}); err != nil {
		cancel()
		t.Fatal(err)
	}
	cancel()
	for step := 0; step < 3; step++ {
		source, err := manager.TokenSource(context.Background(), id, upstream)
		if err != nil || source == nil {
			t.Fatalf("P1 source: %v", err)
		}
		tok, err := source.Token()
		if err != nil {
			t.Fatalf("P1 refresh after login context cancellation: %v", err)
		}
		r.a.mu.Lock()
		latest := r.a.latest["work"]
		r.a.mu.Unlock()
		stored, err := store.Load(id)
		if err != nil || stored == nil || stored.Token.RefreshToken != latest || tok.RefreshToken != latest {
			t.Fatalf("P3 refresh persistence step=%d err=%v", step, err)
		}
		manager = auth.NewManager(callback.URL+"/oauth/callback", store)
		manager.Configure(map[string]string{id: upstream})
	}
}

// OAuth permits reissuing the same access token while rotating the refresh token.
// Every persisted token field must survive restart, even with stable access tokens.
func TestRefreshRotationWithUnchangedAccessToken(t *testing.T) {
	for _, reference := range []bool{true, false} {
		t.Run(fmt.Sprintf("reference=%t", reference), func(t *testing.T) {
			r := newRig(t, 1, reference)
			r.a.stableAccess = true
			r.login("work")
			assertClean(t, "first refresh", r.requests([]string{"work"}))
			// Continue to restart so the failure includes user-visible harm.
			if issues := r.check(); len(issues) > 0 {
				t.Errorf("same access token, rotated refresh token: %v", issues)
			}
			r.restart()
			issues := append(r.requests([]string{"work"}), r.check()...)
			assertClean(t, "restart after rotation", issues)
		})
	}
}

// Set COATCHECK_AUTH_DURATION=10m for a bounded fresh-seed campaign.
func TestFreshSeeds(t *testing.T) {
	raw := os.Getenv("COATCHECK_AUTH_DURATION")
	if raw == "" {
		t.Skip("set COATCHECK_AUTH_DURATION for the extended campaign")
	}
	duration, err := time.ParseDuration(raw)
	if err != nil || duration <= 0 {
		t.Fatalf("invalid duration %q", raw)
	}
	deadline := time.Now().Add(duration)
	rng := rand.New(rand.NewSource(time.Now().UnixNano()))
	count := 0
	// Keep listeners alive across seeds. Rapid fixed-port teardown is a kernel
	// socket-exhaustion test, not an auth test.
	r := newRig(t, 3, false)
	for time.Now().Before(deadline) {
		seed := rng.Int63()
		if !t.Run(fmt.Sprintf("seed=%d", seed), func(t *testing.T) {
			r.t = t
			r.reset()
			seedRNG := rand.New(rand.NewSource(seed))
			exerciseSeed(t, r, seed, false, seedRNG, 1+seedRNG.Intn(3))
		}) {
			break
		}
		count++
	}
	t.Logf("fresh seeds=%d duration=%s", count, duration)
}

func TestOracleMutants(t *testing.T) {
	for _, mutant := range []string{"P1", "P2", "P3", "P4", "P4-header", "P5"} {
		t.Run(mutant, func(t *testing.T) {
			property := strings.Split(mutant, "-")[0]
			r := newRig(t, 2, false)
			r.login("work")
			r.login("personal")
			assertClean(t, "reference before mutation", r.check())
			var issues []string
			switch mutant {
			case "P1":
				// Mutant drops a valid session without a user logout.
				if err := r.store().Delete(r.key("work")); err != nil {
					t.Fatal(err)
				}
				r.restart()
				issues = append(issues, r.requests([]string{"work"})...)
			case "P2":
				s, _ := r.store().Load(r.key("work"))
				for i := 0; i < 2; i++ {
					resp, err := r.client.PostForm(s.TokenURL, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {s.Token.RefreshToken}, "client_id": {s.ClientID}})
					if err != nil {
						t.Fatal(err)
					}
					io.Copy(io.Discard, resp.Body)
					resp.Body.Close()
				}
			case "P3":
				stale, _ := r.store().Load(r.key("work"))
				assertClean(t, "mutant refresh", r.requests([]string{"work"}))
				if err := r.store().Save(r.key("work"), stale); err != nil {
					t.Fatal(err)
				}
			case "P4":
				s, _ := r.store().Load(r.key("work"))
				r.observations = append(r.observations, "response Authorization: Bearer "+s.Token.AccessToken)
			case "P4-header":
				req, _ := http.NewRequest("POST", r.up.URL+"/work/mcp", nil)
				req.Header.Set("Authorization", "Bearer "+harnessCredential)
				resp, err := r.client.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				resp.Body.Close()
			case "P5":
				s, _ := r.store().Load(r.key("personal"))
				req, _ := http.NewRequest("POST", r.up.URL+"/work/mcp", nil)
				req.Header.Set("Authorization", "Bearer "+s.Token.AccessToken)
				resp, err := r.client.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				resp.Body.Close()
			}
			issues = append(issues, r.check()...)
			found := false
			for _, issue := range issues {
				if strings.HasPrefix(issue, property+" ") {
					found = true
				}
			}
			if !found {
				t.Fatalf("mutant survived %s: %v", property, issues)
			}
			t.Logf("killed %s on invariant: %v", property, issues)
		})
	}
}
