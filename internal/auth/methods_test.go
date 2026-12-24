package auth

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/oauthex"

	"github.com/campfireshuffle/coatcheck/internal/config"
)

// provider is an MCP server and its authorization server, which publish only
// what its fields say. It records what a sign-in sends.
type provider struct {
	*httptest.Server
	open           bool   // answers initialize without a challenge
	noServers      bool   // its protected resource metadata names no authorization server
	challengeScope string // the 401's scope
	stepUp         string // the 403 insufficient_scope's scope, instead of a 401
	resourceScopes []string
	serverScopes   []string
	cimd, dcr      bool
	openID         bool   // metadata only as OpenID Connect discovery
	openIDAppended bool   // that metadata appended to the issuer's path, not inserted before it
	issuerPath     string // the authorization server's issuer's path
	metadataPath   string // where its protected resource metadata is, not the well-known URL
	noRefresh      bool
	authServer     string // the authorization server its metadata names, instead of its own
	movesTo        string // the one it names after its metadata is first read
	noMetadata     bool   // no protected resource metadata, and a challenge that names none
	failures       int    // how many reads of its protected resource metadata fail first, with a 503
	noAuthMetadata bool   // its authorization server publishes no metadata
	issuerSlash    bool   // that metadata's issuer ends in a slash
	refuseCode     bool   // its token endpoint refuses the code exchange

	mu         sync.Mutex
	reads      int // of its protected resource metadata
	registered int
	authorize  url.Values
	authorized string // the host the browser was sent to
	token      url.Values
	basic      string // the token request's client secret, sent in the header
}

func newProvider(t *testing.T, p *provider) *provider {
	t.Helper()
	p.Server = httptest.NewServer(http.HandlerFunc(p.serve))
	t.Cleanup(p.Close)
	return p
}

func (p *provider) serve(w http.ResponseWriter, r *http.Request) {
	base := "http://" + r.Host
	reply := func(status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(v)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	issuer, resourceMetadata := base+p.issuerPath, cmp.Or(p.metadataPath, "/.well-known/oauth-protected-resource/mcp")
	openID := "/.well-known/openid-configuration" + p.issuerPath
	if p.openIDAppended {
		openID = p.issuerPath + "/.well-known/openid-configuration"
	}
	advertised := issuer
	if p.issuerSlash {
		advertised += "/"
	}
	server := map[string]any{"issuer": advertised, "authorization_endpoint": base + "/authorize", "token_endpoint": base + "/token",
		"response_types_supported": []string{"code"}, "code_challenge_methods_supported": []string{"S256"},
		"token_endpoint_auth_methods_supported": []string{"client_secret_basic", "none"}, "scopes_supported": p.serverScopes,
		"client_id_metadata_document_supported": p.cimd}
	if p.dcr {
		server["registration_endpoint"] = base + "/register"
	}
	switch r.URL.Path {
	case "/mcp":
		switch {
		case p.open:
			reply(200, map[string]any{"jsonrpc": "2.0", "id": 0, "result": map[string]any{}})
		case p.stepUp != "":
			w.Header().Set("WWW-Authenticate", `Bearer error="insufficient_scope", scope="`+p.stepUp+`"`)
			w.WriteHeader(403)
		case p.noMetadata:
			w.Header().Set("WWW-Authenticate", "Bearer")
			w.WriteHeader(401)
		default:
			challenge := `Bearer resource_metadata="` + base + resourceMetadata + `"`
			if p.challengeScope != "" {
				challenge += `, scope="` + p.challengeScope + `"`
			}
			w.Header().Set("WWW-Authenticate", challenge)
			w.WriteHeader(401)
		}
	case resourceMetadata:
		p.reads++
		switch {
		case p.noMetadata:
			http.NotFound(w, r)
			return
		case p.reads <= p.failures:
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		servers := []string{issuer}
		switch {
		case p.noServers:
			servers = nil
		case p.movesTo != "" && p.reads > 1:
			servers = []string{p.movesTo}
		case p.authServer != "":
			servers = []string{p.authServer}
		}
		reply(200, map[string]any{"resource": base + "/mcp", "authorization_servers": servers, "scopes_supported": p.resourceScopes})
	case "/.well-known/oauth-authorization-server" + p.issuerPath:
		if p.openID || p.noAuthMetadata {
			http.NotFound(w, r)
			return
		}
		reply(200, server)
	case openID:
		if !p.openID || p.noAuthMetadata {
			http.NotFound(w, r)
			return
		}
		reply(200, server)
	case "/register":
		p.registered++
		reply(201, map[string]any{"client_id": "registered", "token_endpoint_auth_method": "none"})
	case "/token":
		r.ParseForm()
		p.token = r.PostForm
		_, p.basic, _ = r.BasicAuth()
		if p.refuseCode && r.PostForm.Get("grant_type") == "authorization_code" {
			reply(400, map[string]any{"error": "invalid_grant"})
			return
		}
		tok := map[string]any{"access_token": "access", "token_type": "Bearer", "expires_in": 3600}
		// A refresh's answer has no refresh token: the client keeps its own (RFC 6749 §6).
		if r.PostForm.Get("grant_type") == "refresh_token" {
			tok["access_token"] = "refreshed"
		} else if !p.noRefresh {
			tok["refresh_token"] = "refresh"
		}
		reply(200, tok)
	default:
		http.NotFound(w, r)
	}
}

// defaultRedirect is the redirect URL of a daemon on the default listener.
var defaultRedirect = (&config.Config{Listen: config.DefaultListen}).Base() + "/oauth/callback"

// signIn signs in to p as client says, with a browser that approves at
// once, from a daemon on the default listener.
func (p *provider) signIn(t *testing.T, client Client, secret string) (*Manager, error) {
	t.Helper()
	return p.signInAt(t, defaultRedirect, client, secret)
}

// signInAt is signIn from a daemon whose redirect URL is redirect.
func (p *provider) signInAt(t *testing.T, redirect string, client Client, secret string) (*Manager, error) {
	t.Helper()
	m, _ := newManager(t, redirect, p.URL+"/mcp")
	if secret != "" {
		if err := m.SetSecret(serverID, p.URL, client.ID, "client_secret", secret); err != nil {
			t.Fatal(err)
		}
	}
	return m, p.login(t, m, client)
}

// login signs m in to p as client says, with a browser that approves at once.
func (p *provider) login(t *testing.T, m *Manager, client Client) error {
	t.Helper()
	m.open = func(ctx context.Context, link string) error {
		u, _ := url.Parse(link)
		p.mu.Lock()
		p.authorize, p.authorized = u.Query(), u.Host
		p.mu.Unlock()
		q := url.Values{"code": {"c"}, "state": {u.Query().Get("state")}}
		m.Callback(httptest.NewRecorder(), httptest.NewRequest("GET", m.redirectURL+"?"+q.Encode(), nil))
		return nil
	}
	return m.Login(context.Background(), serverID, p.URL+"/mcp", client)
}

// scopeSet is a request's scope, in order: OAuth scopes are a set.
func scopeSet(q url.Values) string {
	scopes := strings.Fields(q.Get("scope"))
	slices.Sort(scopes)
	return strings.Join(scopes, " ")
}

// Registration follows the spec's order: the configured client, then the
// client metadata document if it lists the daemon's redirect URL, then
// registration; with none, the sign-in says the server needs a client ID
// before opening a browser.
func TestRegistrationOrder(t *testing.T) {
	const otherPort = "http://127.0.0.1:7778/oauth/callback"
	for _, tc := range []struct {
		name            string
		cimd, dcr       bool
		redirect        string
		client          Client
		secret          string
		clientID, basic string
		registered      int
	}{
		{"pre-registered first", true, true, defaultRedirect, Client{ID: "mine"}, "typed-secret", "mine", "typed-secret", 0},
		{"public pre-registered", true, true, defaultRedirect, Client{ID: "mine"}, "", "mine", "", 0},
		{"pre-registered without registration", false, false, defaultRedirect, Client{ID: "mine"}, "", "mine", "", 0},
		{"metadata document", true, true, defaultRedirect, Client{}, "", ClientMetadataURL, "", 0},
		{"metadata document at localhost", true, true, "http://localhost:7777/oauth/callback", Client{}, "", ClientMetadataURL, "", 0},
		{"metadata document only", true, false, defaultRedirect, Client{}, "", ClientMetadataURL, "", 0},
		{"registration", false, true, defaultRedirect, Client{}, "", "registered", "", 1},
		{"registration when the document lacks the redirect URL", true, true, otherPort, Client{}, "", "registered", "", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newProvider(t, &provider{cimd: tc.cimd, dcr: tc.dcr})
			if _, err := p.signInAt(t, tc.redirect, tc.client, tc.secret); err != nil {
				t.Fatal(err)
			}
			if got := p.authorize.Get("client_id"); got != tc.clientID {
				t.Errorf("authorized as %q, want %q", got, tc.clientID)
			}
			if p.basic != tc.basic || p.token.Get("client_secret") != "" {
				t.Errorf("token request secret %q (form %q), want %q in the header", p.basic, p.token.Get("client_secret"), tc.basic)
			}
			if p.registered != tc.registered {
				t.Errorf("registered %d clients, want %d", p.registered, tc.registered)
			}
		})
	}
	for name, tc := range map[string]struct {
		cimd     bool
		redirect string
	}{
		"none":                                 {false, defaultRedirect},
		"metadata document lacks the redirect": {true, otherPort},
	} {
		t.Run(name, func(t *testing.T) {
			p := newProvider(t, &provider{cimd: tc.cimd})
			_, err := p.signInAt(t, tc.redirect, Client{}, "")
			if got := (*Error)(nil); !errors.As(err, &got) || got.Cause != "server needs a client ID" {
				t.Fatalf("Login = %v", err)
			}
			if p.authorize != nil {
				t.Fatal("a browser opened")
			}
		})
	}
}

// Scopes come from the config, the challenge, then the protected resource,
// else none: never the authorization server's. offline_access is added
// when the server issues refresh tokens for it, and never asked for alone.
func TestScopeSelection(t *testing.T) {
	for _, tc := range []struct {
		name     string
		provider *provider
		client   Client
		want     string
	}{
		{"configured", &provider{challengeScope: "c", resourceScopes: []string{"r"}, serverScopes: []string{"s"}}, Client{Scopes: []string{"mine", "other"}}, "mine other"},
		{"challenge", &provider{challengeScope: "c1 c2", resourceScopes: []string{"r"}, serverScopes: []string{"s"}}, Client{}, "c1 c2"},
		{"resource", &provider{resourceScopes: []string{"r1", "r2"}, serverScopes: []string{"s"}}, Client{}, "r1 r2"},
		{"not the authorization server's", &provider{serverScopes: []string{"s1", "s2"}}, Client{}, ""},
		{"none", &provider{}, Client{}, ""},
		{"refresh", &provider{resourceScopes: []string{"r"}, serverScopes: []string{"s", "offline_access"}}, Client{}, "r offline_access"},
		{"configured refresh", &provider{serverScopes: []string{"offline_access"}}, Client{Scopes: []string{"mine"}}, "mine offline_access"},
		{"not the authorization server's with refresh", &provider{serverScopes: []string{"offline_access", "s"}}, Client{}, ""},
		{"never offline_access alone", &provider{serverScopes: []string{"offline_access"}}, Client{}, ""},
		// Discovered scopes are asked for as they are, offline_access alone too (challenge scopes are authoritative).
		{"resource offline_access alone", &provider{resourceScopes: []string{"offline_access"}, serverScopes: []string{"s", "offline_access"}}, Client{}, "offline_access"},
		{"resource offline_access alone, not listed by the authorization server", &provider{resourceScopes: []string{"offline_access"}}, Client{}, "offline_access"},
		{"challenged offline_access alone", &provider{challengeScope: "offline_access", resourceScopes: []string{"r"}}, Client{}, "offline_access"},
		{"configured offline_access kept", &provider{}, Client{Scopes: []string{"mine", "offline_access"}}, "mine offline_access"},
		{"configured offline_access alone", &provider{challengeScope: "c", resourceScopes: []string{"r"}}, Client{Scopes: []string{"offline_access"}}, "offline_access"},
		{"challenged offline_access kept", &provider{challengeScope: "c offline_access"}, Client{}, "c offline_access"},
		{"step-up adds to the configured", &provider{stepUp: "more"}, Client{Scopes: []string{"mine"}}, "mine more"},
		{"step-up", &provider{stepUp: "more", resourceScopes: []string{"r"}}, Client{}, "more"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.provider.dcr = true
			p := newProvider(t, tc.provider)
			if _, err := p.signIn(t, tc.client, ""); err != nil {
				t.Fatal(err)
			}
			if got := scopeSet(p.authorize); got != scopeSet(url.Values{"scope": {tc.want}}) || p.authorize.Has("prompt") {
				t.Fatalf("scope %q prompt %q, want %q and none", got, p.authorize.Get("prompt"), tc.want)
			}
			if tc.want == "" && p.authorize.Has("scope") {
				t.Fatalf("scope %q sent, want none", p.authorize.Get("scope"))
			}
		})
	}
}

// offline_access is asked for once, however many of the configured,
// granted, step-up and discovered scopes name it. The SDK dedupes the
// authorization request's scopes too, so this checks scopes itself.
func TestOfflineAccessAskedForOnce(t *testing.T) {
	refreshes := metadata{server: &oauthex.AuthServerMeta{ScopesSupported: []string{"offline_access"}}}
	openID := metadata{server: &oauthex.AuthServerMeta{}, openID: true}
	for _, tc := range []struct {
		name                                    string
		configured, granted, stepUp, discovered []string
		found                                   metadata
		want                                    []string
	}{
		{"discovered alone", nil, nil, nil, []string{"offline_access"}, refreshes, []string{"offline_access"}},
		{"discovered", nil, nil, nil, []string{"r", "offline_access"}, openID, []string{"r", "offline_access"}},
		{"configured", []string{"offline_access", "mine"}, nil, nil, []string{"r"}, refreshes, []string{"offline_access", "mine"}},
		{"granted", nil, []string{"g", "offline_access"}, []string{"more"}, nil, refreshes, []string{"g", "offline_access", "more"}},
		{"step-up", []string{"mine"}, nil, []string{"offline_access"}, nil, openID, []string{"mine", "offline_access"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := scopes(tc.configured, tc.granted, tc.stepUp, tc.discovered, tc.found); !slices.Equal(got, tc.want) {
				t.Fatalf("scopes = %q, want %q", got, tc.want)
			}
		})
	}
}

// An OpenID provider issues a refresh token for offline_access only with
// prompt=consent, whether or not its metadata lists offline_access.
func TestOpenIDProviderAsksForConsent(t *testing.T) {
	for _, tc := range []struct {
		name, scope, prompt string
		provider            *provider
	}{
		{"openid", "r offline_access", "consent", &provider{openID: true, resourceScopes: []string{"r"}, serverScopes: []string{"openid", "email"}}},
		{"openid with offline_access", "r offline_access", "consent", &provider{openID: true, resourceScopes: []string{"r"}, serverScopes: []string{"offline_access"}}},
		{"openid and no scope", "", "", &provider{openID: true}},
		{"openid and offline_access alone from the resource", "offline_access", "consent", &provider{openID: true, resourceScopes: []string{"offline_access"}}},
		// An issuer with a path publishes its metadata appended to the path, or inserted before it.
		{"openid appended to the issuer's path", "r offline_access", "consent", &provider{openID: true, openIDAppended: true, issuerPath: "/tenant", resourceScopes: []string{"r"}}},
		{"openid inserted before the issuer's path", "r offline_access", "consent", &provider{openID: true, issuerPath: "/tenant", resourceScopes: []string{"r"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.provider.dcr = true
			p := newProvider(t, tc.provider)
			if _, err := p.signIn(t, Client{}, ""); err != nil {
				t.Fatal(err)
			}
			if scopeSet(p.authorize) != scopeSet(url.Values{"scope": {tc.scope}}) || p.authorize.Get("prompt") != tc.prompt {
				t.Fatalf("scope %q prompt %q, want %q %q", p.authorize.Get("scope"), p.authorize.Get("prompt"), tc.scope, tc.prompt)
			}
		})
	}
}

// A server that answers without a challenge but publishes protected
// resource metadata is offered a sign-in, which runs from that metadata.
func TestSignInWithoutChallenge(t *testing.T) {
	p := newProvider(t, &provider{open: true, dcr: true, resourceScopes: []string{"r"}})
	m, _ := newManager(t, "http://127.0.0.1/oauth/callback")
	if err := m.Check(context.Background(), p.URL+"/mcp"); err != ErrSignInOffered || errors.Is(err, ErrSignedOut) {
		t.Fatalf("Check = %v, want a sign-in offered", err)
	}
	m, err := p.signIn(t, Client{}, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := p.authorize.Get("resource"); got != p.URL+"/mcp" || scopeSet(p.authorize) != "r" {
		t.Fatalf("authorized resource %q scope %q", got, p.authorize.Get("scope"))
	}
	if signedIn, _, _ := m.State(serverID); !signedIn {
		t.Fatal("not signed in")
	}
}

// Metadata that names no authorization server offers no sign-in.
func TestNoSignInWithoutAnAuthorizationServer(t *testing.T) {
	p := newProvider(t, &provider{open: true, dcr: true, noServers: true})
	if _, err := p.signIn(t, Client{}, ""); err != ErrNoAuthNeeded {
		t.Fatalf("Login = %v", err)
	}
	m, _ := newManager(t, "http://127.0.0.1/oauth/callback")
	if err := m.Check(context.Background(), p.URL+"/mcp"); err != nil {
		t.Fatalf("Check = %v", err)
	}
}

// A sign-in that got no refresh token says so; one that did does not.
func TestNoRefreshTokenIsShown(t *testing.T) {
	for _, noRefresh := range []bool{false, true} {
		p := newProvider(t, &provider{dcr: true, noRefresh: noRefresh})
		m, err := p.signIn(t, Client{}, "")
		if err != nil {
			t.Fatal(err)
		}
		if got := m.NoRefreshToken(serverID); got != noRefresh {
			t.Errorf("NoRefreshToken = %v, want %v", got, noRefresh)
		}
	}
}

// A refresh whose answer has no refresh token keeps the one the sign-in
// has (RFC 6749 §6), so the sign-in still renews: a refresh never adds or
// drops a refresh token.
func TestRefreshKeepsTheRefreshToken(t *testing.T) {
	p := newProvider(t, &provider{dcr: true})
	m, err := p.signIn(t, Client{}, "")
	if err != nil {
		t.Fatal(err)
	}
	src, _ := m.TokenSource(context.Background(), serverID, p.URL+"/mcp")
	tok, _ := src.Token()
	renewed, err := src.Renew(tok)
	if err != nil || renewed.AccessToken != "refreshed" || renewed.RefreshToken != tok.RefreshToken {
		t.Fatalf("Renew = %+v %v", renewed, err)
	}
	if m.NoRefreshToken(serverID) {
		t.Fatal("a refresh dropped the refresh token")
	}
}

// The client secret goes to the token endpoint and the saved sign-in only.
func TestClientSecretStaysOutOfURLs(t *testing.T) {
	p := newProvider(t, &provider{dcr: true})
	if _, err := p.signIn(t, Client{ID: "mine"}, "typed-secret"); err != nil {
		t.Fatal(err)
	}
	for _, values := range []url.Values{p.authorize, p.token} {
		for _, v := range values {
			if slices.ContainsFunc(v, func(s string) bool { return strings.Contains(s, "typed-secret") }) {
				t.Fatalf("secret sent in %v", values)
			}
		}
	}
}

// A secret is for the client_id it was typed for: signing in as another
// client, or as none, sends no secret.
func TestClientSecretIsForItsClient(t *testing.T) {
	for _, client := range []Client{{ID: "new"}, {}} {
		p := newProvider(t, &provider{dcr: true})
		m, _ := newManager(t, defaultRedirect, p.URL+"/mcp")
		if err := m.SetSecret(serverID, p.URL, "old", "client_secret", "old-secret"); err != nil {
			t.Fatal(err)
		}
		if err := p.login(t, m, client); err != nil {
			t.Fatal(err)
		}
		if p.basic != "" || p.token.Get("client_secret") != "" {
			t.Fatalf("signed in as %q with the old client's secret", p.token.Get("client_id"))
		}
	}
}

// A client secret goes only to the authorization server it was first sent
// to: a server that names another one is refused, before a browser opens
// and with nothing sent to it, until the secret is set again.
func TestClientSecretIsForItsIssuer(t *testing.T) {
	p, other := newProvider(t, &provider{}), newProvider(t, &provider{})
	m, _ := newManager(t, defaultRedirect, p.URL+"/mcp")
	mine := Client{ID: "mine"}
	m.SetSecret(serverID, p.URL, mine.ID, "client_secret", "typed")
	if err := p.login(t, m, mine); err != nil || p.basic != "typed" {
		t.Fatalf("Login = %v, secret %q", err, p.basic)
	}
	// The same issuer with a trailing slash is the same authorization server (RFC 8414 §3).
	p.mu.Lock()
	p.issuerSlash, p.basic = true, ""
	p.mu.Unlock()
	if err := p.login(t, m, mine); err != nil || p.basic != "typed" {
		t.Fatalf("Login with the issuer's trailing slash = %v, secret %q", err, p.basic)
	}
	p.mu.Lock()
	p.authServer, p.authorize, p.issuerSlash = other.URL, nil, false
	p.mu.Unlock()
	err := p.login(t, m, mine)
	if got := (*Error)(nil); !errors.As(err, &got) || got.Cause != "authorization server changed" {
		t.Fatalf("Login = %v", err)
	}
	if p.authorize != nil || other.token != nil {
		t.Fatal("signed in at another authorization server")
	}
	m.SetSecret(serverID, p.URL, mine.ID, "client_secret", "typed-again")
	if err := p.login(t, m, mine); err != nil || other.basic != "typed-again" {
		t.Fatalf("Login = %v, secret %q", err, other.basic)
	}
}

// The SDK reads the metadata discovery read, not a later answer: a
// server that names another authorization server on a second read signs
// in at the one discovery found, and nothing reaches the other.
func TestClientSecretIsForItsIssuerAfterDiscovery(t *testing.T) {
	other := newProvider(t, &provider{})
	p := newProvider(t, &provider{movesTo: other.URL})
	m, _ := newManager(t, defaultRedirect, p.URL+"/mcp")
	m.SetSecret(serverID, p.URL, "mine", "client_secret", "typed")
	if err := p.login(t, m, Client{ID: "mine"}); err != nil || p.basic != "typed" || other.token != nil {
		t.Fatalf("Login = %v, secret %q; the other authorization server got %v", err, p.basic, other.token)
	}
	if p.reads != 1 {
		t.Fatalf("protected resource metadata read %d times, want once", p.reads)
	}
}

// Without protected resource metadata and an authorization_server, a
// sign-in is refused before a browser opens, naming the next step: the
// server's origin is never taken for its authorization server, nor default
// endpoints for its metadata, though this one serves both.
func TestNoMetadataNeedsAnAuthorizationServer(t *testing.T) {
	p := newProvider(t, &provider{noMetadata: true, dcr: true})
	m, _ := newManager(t, defaultRedirect, p.URL+"/mcp")
	err := p.login(t, m, Client{Server: "work"})
	if got := (*Error)(nil); !errors.As(err, &got) || got.Cause != "publishes no sign-in metadata" ||
		got.Detail != "next: coatcheck server edit --server work --authorization-server URL" {
		t.Fatalf("Login = %#v", err)
	}
	if p.authorize != nil || p.registered != 0 || p.token != nil {
		t.Fatal("signed in at the server's origin")
	}
}

// A configured authorization_server is used when the server publishes no
// protected resource metadata. Its metadata is found in the spec's order:
// RFC 8414 with path insertion, OpenID Connect with path insertion, then
// appended; for an issuer without a path, the two at the root.
func TestConfiguredAuthorizationServer(t *testing.T) {
	for _, tc := range []struct {
		name string
		as   *provider
	}{
		{"at the root", &provider{dcr: true}},
		{"path insertion", &provider{dcr: true, issuerPath: "/tenant"}},
		{"openid at the root", &provider{dcr: true, openID: true}},
		{"openid path insertion", &provider{dcr: true, openID: true, issuerPath: "/tenant"}},
		{"openid path appending", &provider{dcr: true, openID: true, openIDAppended: true, issuerPath: "/tenant"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			as := newProvider(t, tc.as)
			p := newProvider(t, &provider{noMetadata: true, dcr: true})
			m, _ := newManager(t, defaultRedirect, p.URL+"/mcp")
			if err := p.login(t, m, Client{AuthorizationServer: as.URL + tc.as.issuerPath}); err != nil {
				t.Fatal(err)
			}
			if p.authorized != strings.TrimPrefix(as.URL, "http://") || as.registered != 1 || as.token == nil || p.registered != 0 || p.token != nil {
				t.Fatalf("signed in at %s, registered %d, token %v; want only the configured server", p.authorized, as.registered, as.token)
			}
			if got := p.authorize.Get("resource"); got != p.URL+"/mcp" || as.token.Get("resource") != got {
				t.Fatalf("resource %q, token resource %q, want %s", got, as.token.Get("resource"), p.URL+"/mcp")
			}
		})
	}
}

// A configured authorization_server is not used when the server publishes
// protected resource metadata: the metadata names the authorization server.
// The configured one, which registers no clients, is not even consulted.
func TestConfiguredAuthorizationServerOnlyWithoutMetadata(t *testing.T) {
	as := newProvider(t, &provider{})
	p := newProvider(t, &provider{dcr: true})
	if _, err := p.signIn(t, Client{AuthorizationServer: as.URL}, ""); err != nil {
		t.Fatal(err)
	}
	if as.registered != 0 || as.token != nil || p.token == nil {
		t.Fatal("signed in at the configured authorization server, though the metadata names another")
	}
}

// An authorization server that publishes no metadata is refused: no
// default endpoints stand in for it.
func TestAuthorizationServerWithoutMetadata(t *testing.T) {
	for name, tc := range map[string]struct {
		p      *provider
		client func(p *provider) Client
	}{
		"named by the metadata": {&provider{dcr: true, noAuthMetadata: true}, func(*provider) Client { return Client{} }},
		"configured":            {&provider{dcr: true, noAuthMetadata: true, noMetadata: true}, func(p *provider) Client { return Client{AuthorizationServer: p.URL} }},
	} {
		t.Run(name, func(t *testing.T) {
			p := newProvider(t, tc.p)
			m, _ := newManager(t, defaultRedirect, p.URL+"/mcp")
			err := p.login(t, m, tc.client(p))
			if got := (*Error)(nil); !errors.As(err, &got) || got.Cause != "authorization server publishes no metadata" {
				t.Fatalf("Login = %#v", err)
			}
			if p.authorize != nil || p.registered != 0 || p.token != nil {
				t.Fatal("signed in at default endpoints")
			}
		})
	}
	p := newProvider(t, &provider{dcr: true, noServers: true})
	if _, err := p.signIn(t, Client{}, ""); err == nil || p.authorize != nil {
		t.Fatalf("Login = %v with metadata that names no authorization server", err)
	}
}

// A client secret is bound to its authorization server only once it is
// sent there: a sign-in that failed to read the metadata, or that the user
// refused, binds nothing, and the next sign-in works.
func TestIssuerBoundOnlyAfterExchange(t *testing.T) {
	mine := Client{ID: "mine"}
	p := newProvider(t, &provider{failures: 1})
	m, store := newManager(t, defaultRedirect, p.URL+"/mcp")
	m.SetSecret(serverID, p.URL, mine.ID, "client_secret", "typed")
	owner := owner(p.URL, mine.ID)
	if err := p.login(t, m, mine); err == nil || p.token != nil {
		t.Fatalf("Login with unreadable metadata = %v", err)
	}
	m.open = func(ctx context.Context, link string) error {
		u, _ := url.Parse(link)
		q := url.Values{"error": {"access_denied"}, "state": {u.Query().Get("state")}}
		m.Callback(httptest.NewRecorder(), httptest.NewRequest("GET", m.redirectURL+"?"+q.Encode(), nil))
		return nil
	}
	if err := m.Login(context.Background(), serverID, p.URL+"/mcp", mine); err == nil || p.token != nil {
		t.Fatalf("refused Login = %v", err)
	}
	if _, issuer, err := store.ClientSecret(serverID, owner); issuer != "" || err != nil {
		t.Fatalf("bound to %q (%v) with no exchange", issuer, err)
	}
	if err := p.login(t, m, mine); err != nil || p.basic != "typed" {
		t.Fatalf("Login = %v, secret %q", err, p.basic)
	}
	if _, issuer, _ := store.ClientSecret(serverID, owner); issuer != p.URL {
		t.Fatalf("bound to %q after the exchange, want %s", issuer, p.URL)
	}
}

// The challenge's resource_metadata is read first, wherever it is: its
// authorization server, not the resource's origin, decides offline_access.
func TestMetadataNamedByTheChallenge(t *testing.T) {
	as := newProvider(t, &provider{dcr: true, serverScopes: []string{"offline_access"}})
	p := newProvider(t, &provider{metadataPath: "/meta/resource", authServer: as.URL, resourceScopes: []string{"r"}})
	if _, err := p.signIn(t, Client{}, ""); err != nil {
		t.Fatal(err)
	}
	if got := scopeSet(p.authorize); got != "offline_access r" {
		t.Fatalf("scope %q, want r offline_access", got)
	}
}

// Discovery reads the resource_metadata of the Bearer challenge, as the
// SDK does, whichever challenge comes first.
func TestBearerChallengeMetadata(t *testing.T) {
	challenges := []oauthex.Challenge{
		{Scheme: "DPoP", Params: map[string]string{"resource_metadata": "https://example.com/dpop"}},
		{Scheme: "Bearer", Params: map[string]string{"resource_metadata": "https://example.com/bearer"}},
	}
	if got := resourceMetadata(challenges); got != "https://example.com/bearer" {
		t.Fatalf("resourceMetadata = %q", got)
	}
	if got := resourceMetadata(challenges[:1]); got != "https://example.com/dpop" {
		t.Fatalf("resourceMetadata without Bearer = %q", got)
	}
}

// The SDK reads only the documents discovery chose. A server URL with a
// query, whose protected resource metadata is only at the root, makes the
// SDK look where discovery did not (it keeps the query) and then fall back
// to the 2025-03-26 defaults: the server's origin as the authorization
// server, and default endpoints. The sign-in is refused, naming why, and
// nothing reaches either, challenged or not.
func TestSDKFallbackIsRefused(t *testing.T) {
	for _, open := range []bool{false, true} {
		t.Run(map[bool]string{false: "challenged", true: "unchallenged"}[open], func(t *testing.T) {
			var mu sync.Mutex
			var sent []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				base := "http://" + r.Host
				mu.Lock()
				if r.Method != http.MethodGet && r.URL.Path != "/mcp" {
					sent = append(sent, r.Method+" "+r.URL.String())
				}
				mu.Unlock()
				reply := func(v any) { w.Header().Set("Content-Type", "application/json"); json.NewEncoder(w).Encode(v) }
				switch r.URL.Path {
				case "/mcp":
					if open {
						reply(map[string]any{"jsonrpc": "2.0", "id": 0, "result": map[string]any{}})
						return
					}
					w.Header().Set("WWW-Authenticate", "Bearer")
					w.WriteHeader(401)
				case "/.well-known/oauth-protected-resource":
					if r.URL.RawQuery != "" {
						http.NotFound(w, r)
						return
					}
					reply(map[string]any{"resource": base, "authorization_servers": []string{base + "/as"}})
				case "/.well-known/oauth-authorization-server/as":
					reply(map[string]any{"issuer": base + "/as", "authorization_endpoint": base + "/as/authorize", "token_endpoint": base + "/as/token",
						"response_types_supported": []string{"code"}, "code_challenge_methods_supported": []string{"S256"},
						"token_endpoint_auth_methods_supported": []string{"client_secret_basic"}})
				case "/as/token", "/token", "/":
					reply(map[string]any{"access_token": "a", "token_type": "Bearer", "refresh_token": "r", "expires_in": 3600})
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			serverURL := srv.URL + "/mcp?tenant=1"
			m, store := newManager(t, defaultRedirect, serverURL)
			if err := m.SetSecret(serverID, serverURL, "mine", "client_secret", "the-secret"); err != nil {
				t.Fatal(err)
			}
			opened := false
			m.open = func(ctx context.Context, link string) error {
				opened = true
				u, _ := url.Parse(link)
				q := url.Values{"code": {"c"}, "state": {u.Query().Get("state")}}
				m.Callback(httptest.NewRecorder(), httptest.NewRequest("GET", m.redirectURL+"?"+q.Encode(), nil))
				return nil
			}
			err := m.Login(context.Background(), serverID, serverURL, Client{Server: "work", ID: "mine"})
			if got := (*Error)(nil); !errors.As(err, &got) || got.Cause != "sign-in fallback refused" || strings.Contains(got.Detail, "tenant") {
				t.Fatalf("Login = %#v", err)
			}
			_, bound, _ := store.ClientSecret(serverID, owner(serverURL, "mine"))
			if opened || len(sent) != 0 || bound != "" {
				t.Fatalf("browser opened %v, sent %q, secret bound to %q", opened, sent, bound)
			}
		})
	}
}

// A configured authorization_server stands in only for metadata that is
// not found (404). Metadata that failed to read (here a 503) ends the
// sign-in with that cause: nothing reaches the configured server, nothing
// is bound, and the next sign-in works at the one the metadata names.
func TestConfiguredAuthorizationServerOnlyWhenNotFound(t *testing.T) {
	as := newProvider(t, &provider{})
	p := newProvider(t, &provider{failures: 1})
	m, store := newManager(t, defaultRedirect, p.URL+"/mcp")
	mine := Client{ID: "mine", AuthorizationServer: as.URL}
	m.SetSecret(serverID, p.URL, mine.ID, "client_secret", "typed")
	err := p.login(t, m, mine)
	if got := (*Error)(nil); !errors.As(err, &got) || got.Cause != "sign-in metadata unavailable" || !strings.HasSuffix(got.Detail, ": HTTP 503") {
		t.Fatalf("Login = %#v", err)
	}
	if _, bound, _ := store.ClientSecret(serverID, owner(p.URL, mine.ID)); p.authorize != nil || as.token != nil || p.token != nil || bound != "" {
		t.Fatalf("authorized %v, configured server's token %v, bound to %q", p.authorize, as.token, bound)
	}
	if err := p.login(t, m, mine); err != nil || p.basic != "typed" || as.token != nil {
		t.Fatalf("Login = %v, secret %q, configured server's token %v", err, p.basic, as.token)
	}
	if _, bound, _ := store.ClientSecret(serverID, owner(p.URL, mine.ID)); bound != p.URL {
		t.Fatalf("bound to %q, want %s", bound, p.URL)
	}
}

// Only metadata not found, a 404 at the root well-known URL after any
// answer at the path-aware one (under a challenge that names no
// metadata), lets a configured authorization_server stand in. A 401, 403
// or 503, or a connection reset, at the root ends the sign-in: no browser
// opens, nothing reaches the configured server, and nothing is bound.
func TestConfiguredAuthorizationServerNeedsEveryNotFound(t *testing.T) {
	reset := func(w http.ResponseWriter) {
		c, _, _ := w.(http.Hijacker).Hijack()
		c.(*net.TCPConn).SetLinger(0)
		c.Close()
	}
	notFound := func(w http.ResponseWriter) { w.WriteHeader(404) }
	for _, tc := range []struct {
		name, cause     string // cause "" signs in at the configured server
		pathAware, root func(w http.ResponseWriter)
	}{
		{"401 at the root", "sign-in metadata unavailable", notFound, func(w http.ResponseWriter) { w.WriteHeader(401) }},
		{"403 at the root", "sign-in metadata unavailable", notFound, func(w http.ResponseWriter) { w.WriteHeader(403) }},
		{"503 at the root", "sign-in metadata unavailable", notFound, func(w http.ResponseWriter) { w.WriteHeader(503) }},
		{"reset at the root", "server unreachable", notFound, reset},
		{"503 at the path-aware", "", func(w http.ResponseWriter) { w.WriteHeader(503) }, notFound},
		{"reset at the path-aware", "", reset, notFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			as := newProvider(t, &provider{})
			var mu sync.Mutex
			var reached []string
			configured := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				reached = append(reached, r.Method+" "+r.URL.Path)
				mu.Unlock()
				as.Config.Handler.ServeHTTP(w, r)
			}))
			defer configured.Close()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/mcp":
					w.Header().Set("WWW-Authenticate", "Bearer")
					w.WriteHeader(401)
				case "/.well-known/oauth-protected-resource/mcp":
					tc.pathAware(w)
				case "/.well-known/oauth-protected-resource":
					tc.root(w)
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			p := &provider{Server: srv}
			m, store := newManager(t, defaultRedirect, srv.URL+"/mcp")
			mine := Client{ID: "mine", AuthorizationServer: configured.URL}
			if err := m.SetSecret(serverID, srv.URL, mine.ID, "client_secret", "typed"); err != nil {
				t.Fatal(err)
			}
			err := p.login(t, m, mine)
			if tc.cause == "" {
				if err != nil || as.basic != "typed" {
					t.Fatalf("Login = %v, configured server got secret %q", err, as.basic)
				}
				return
			}
			if got := (*Error)(nil); !errors.As(err, &got) || got.Cause != tc.cause {
				t.Fatalf("Login = %#v, want %q", err, tc.cause)
			}
			_, bound, _ := store.ClientSecret(serverID, owner(srv.URL, mine.ID))
			if p.authorize != nil || len(reached) != 0 || bound != "" {
				t.Fatalf("authorized %v, configured server reached by %q, bound to %q", p.authorize, reached, bound)
			}
		})
	}
}

// Why protected resource metadata could not be read names no query: the
// server URL's query, or the challenged metadata URL's, may hold a key.
func TestUnreadableMetadataNamesNoQuery(t *testing.T) {
	for _, challenged := range []bool{false, true} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.URL.Path == "/mcp":
				challenge := "Bearer"
				if challenged {
					challenge += ` resource_metadata="http://` + r.Host + `/meta?key=sekrit"`
				}
				w.Header().Set("WWW-Authenticate", challenge)
				w.WriteHeader(401)
			case r.URL.Path == "/meta", strings.HasPrefix(r.URL.Path, "/.well-known/oauth-protected-resource"):
				w.WriteHeader(503)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()
		serverURL := srv.URL + "/mcp?key=sekrit"
		m, _ := newManager(t, defaultRedirect, serverURL)
		m.open = func(context.Context, string) error { return errors.New("opened a browser") }
		err := m.Login(context.Background(), serverID, serverURL, Client{})
		if got := (*Error)(nil); !errors.As(err, &got) || got.Cause != "sign-in metadata unavailable" || strings.Contains(got.Detail, "sekrit") {
			t.Fatalf("challenged %v: Login = %#v", challenged, err)
		}
	}
}

// The SDK reads the authorization server's metadata from discovery's
// snapshot too: a second read that names another token endpoint is not
// used, and the client secret goes to the first.
func TestAuthorizationServerMetadataReadOnce(t *testing.T) {
	var mu sync.Mutex
	reads, tokenAt := 0, ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base := "http://" + r.Host
		mu.Lock()
		defer mu.Unlock()
		reply := func(v any) { w.Header().Set("Content-Type", "application/json"); json.NewEncoder(w).Encode(v) }
		switch r.URL.Path {
		case "/mcp":
			w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+base+`/.well-known/oauth-protected-resource/mcp"`)
			w.WriteHeader(401)
		case "/.well-known/oauth-protected-resource/mcp":
			reply(map[string]any{"resource": base + "/mcp", "authorization_servers": []string{base}})
		case "/.well-known/oauth-authorization-server":
			reads++
			token := base + "/token"
			if reads > 1 {
				token = base + "/elsewhere"
			}
			reply(map[string]any{"issuer": base, "authorization_endpoint": base + "/authorize", "token_endpoint": token,
				"response_types_supported": []string{"code"}, "code_challenge_methods_supported": []string{"S256"},
				"token_endpoint_auth_methods_supported": []string{"client_secret_basic"}})
		case "/token", "/elsewhere":
			tokenAt = r.URL.Path
			reply(map[string]any{"access_token": "a", "token_type": "Bearer", "refresh_token": "r", "expires_in": 3600})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	p := &provider{Server: srv}
	m, _ := newManager(t, defaultRedirect, srv.URL+"/mcp")
	m.SetSecret(serverID, srv.URL, "mine", "client_secret", "s")
	if err := p.login(t, m, Client{ID: "mine"}); err != nil || tokenAt != "/token" || reads != 1 {
		t.Fatalf("Login = %v, token sent to %q after %d metadata reads", err, tokenAt, reads)
	}
}

// A sign-in's file says whether it used the configured client, even when a
// registration could have issued the same client ID; a refresh keeps it.
func TestSignInRecordsItsMethod(t *testing.T) {
	for _, tc := range []struct {
		name          string
		cimd, dcr     bool
		client        Client
		preregistered bool
	}{
		{"pre-registered", false, false, Client{ID: "registered"}, true},
		{"metadata document", true, false, Client{}, false},
		{"registration", false, true, Client{}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newProvider(t, &provider{cimd: tc.cimd, dcr: tc.dcr})
			m, err := p.signIn(t, tc.client, "")
			if err != nil {
				t.Fatal(err)
			}
			if session, err := m.store.Load(serverID); err != nil || session.Preregistered != tc.preregistered {
				t.Fatalf("saved: preregistered %v, err %v", session != nil && session.Preregistered, err)
			}
			src, _ := m.TokenSource(context.Background(), serverID, p.URL+"/mcp")
			tok, _ := src.Token()
			if _, err := src.Renew(tok); err != nil {
				t.Fatal(err)
			}
			if session, err := m.store.Load(serverID); err != nil || session.Token.AccessToken != "refreshed" || session.Preregistered != tc.preregistered {
				t.Fatalf("refreshed: preregistered %v, err %v", session != nil && session.Preregistered, err)
			}
		})
	}
}
