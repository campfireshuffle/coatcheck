package auth

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"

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
	refuseRefresh  string // the OAuth error its token endpoint refuses a refresh with
	atRoot         bool   // its metadata is only at the root, so its resource is the origin
	expiresIn      int    // its tokens', or an hour
	issParam       bool   // its authorization server advertises iss
	iss            string // the iss its browser hands back
	pkce           string // the one challenge method it takes, or S256
	movesToken     bool   // its token endpoint after its metadata is first read is /elsewhere

	mu         sync.Mutex
	reads      int // of its protected resource metadata
	registered int
	authorize  url.Values
	authorized string // the host the browser was sent to
	token      url.Values
	basic      string   // the token request's client secret, sent in the header
	tokenAt    string   // the path it was sent to
	metaReads  int      // of its authorization server's metadata
	sent       []string // each token request's grant type and resource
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
	issuer, resourceMetadata, resource := base+p.issuerPath, cmp.Or(p.metadataPath, "/.well-known/oauth-protected-resource/mcp"), base+"/mcp"
	if p.atRoot {
		resourceMetadata, resource = "/.well-known/oauth-protected-resource", base
	}
	openID := "/.well-known/openid-configuration" + p.issuerPath
	if p.openIDAppended {
		openID = p.issuerPath + "/.well-known/openid-configuration"
	}
	advertised := issuer
	if p.issuerSlash {
		advertised += "/"
	}
	server := map[string]any{"issuer": advertised, "authorization_endpoint": base + "/authorize", "token_endpoint": base + "/token",
		"response_types_supported": []string{"code"}, "code_challenge_methods_supported": []string{cmp.Or(p.pkce, "S256")},
		"token_endpoint_auth_methods_supported": []string{"client_secret_basic", "none"}, "scopes_supported": p.serverScopes,
		"client_id_metadata_document_supported": p.cimd, "authorization_response_iss_parameter_supported": p.issParam}
	if p.movesToken && p.metaReads > 0 {
		server["token_endpoint"] = base + "/elsewhere"
	}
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
		case p.noMetadata, p.atRoot:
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
		reply(200, map[string]any{"resource": resource, "authorization_servers": servers, "scopes_supported": p.resourceScopes})
	case "/.well-known/oauth-authorization-server" + p.issuerPath:
		if p.openID || p.noAuthMetadata {
			http.NotFound(w, r)
			return
		}
		p.metaReads++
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
	case "/token", "/elsewhere":
		r.ParseForm()
		grant := r.PostForm.Get("grant_type")
		p.token, p.tokenAt = r.PostForm, r.URL.Path
		p.sent = append(p.sent, grant+" "+p.token.Get("resource"))
		_, p.basic, _ = r.BasicAuth()
		refusal := p.refuseRefresh
		if grant == "authorization_code" {
			refusal = map[bool]string{true: "invalid_grant"}[p.refuseCode]
		}
		if refusal != "" {
			reply(400, map[string]any{"error": refusal, "error_description": "private-provider-secret"})
			return
		}
		tok := map[string]any{"access_token": "access", "token_type": "Bearer", "expires_in": cmp.Or(p.expiresIn, 3600)}
		// A refresh's answer has no refresh token: the client keeps its own (RFC 6749 §6).
		if grant == "refresh_token" {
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
		handBack(m, link, url.Values{"code": {"c"}, "iss": {p.iss}})
		return nil
	}
	return m.Login(context.Background(), serverID, p.URL+"/mcp", client)
}

// handBack is the browser redirected to m's callback with q, from the
// sign-in at link, and the page it then shows.
func handBack(m *Manager, link string, q url.Values) *httptest.ResponseRecorder {
	u, _ := url.Parse(link)
	q.Set("state", u.Query().Get("state"))
	w := httptest.NewRecorder()
	m.Callback(w, httptest.NewRequest("GET", m.redirectURL+"?"+q.Encode(), nil))
	return w
}

// refresh renews m's token at p, whose record of token requests starts anew.
func (p *provider) refresh(t *testing.T, m *Manager) {
	t.Helper()
	src, err := m.TokenSource(context.Background(), serverID, p.URL+"/mcp")
	if src == nil || err != nil {
		t.Fatalf("TokenSource = %v, %v", src, err)
	}
	p.mu.Lock()
	p.basic, p.token = "", nil
	p.mu.Unlock()
	tok, _ := src.Token()
	src.Renew(tok)
	if p.token.Get("grant_type") != "refresh_token" {
		t.Fatalf("no refresh: %v", p.token)
	}
}

// scopeSet is a request's scope, in order: OAuth scopes are a set.
func scopeSet(q url.Values) string {
	scopes := strings.Fields(q.Get("scope"))
	slices.Sort(scopes)
	return strings.Join(scopes, " ")
}

// hooked serves p behind hook, which answers first: true when it did.
func hooked(t *testing.T, p *provider, hook func(w http.ResponseWriter, r *http.Request) bool) *provider {
	t.Helper()
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !hook(w, r) {
			p.serve(w, r)
		}
	}))
	t.Cleanup(p.Close)
	return p
}

// reads counts the GETs of each path.
type reads struct {
	mu    sync.Mutex
	paths map[string]int
}

func (c *reads) add(path string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.paths == nil {
		c.paths = map[string]int{}
	}
	c.paths[path]++
}

func (c *reads) of(path string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.paths[path]
}
