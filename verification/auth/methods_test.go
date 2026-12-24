package authcheck

import (
	"cmp"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/zalando/go-keyring"

	"github.com/campfireshuffle/coatcheck/internal/auth"
	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/server"
	"github.com/campfireshuffle/coatcheck/internal/vault"
)

// provider is an MCP server at /mcp and its authorization server, which
// publish only what the fields say: how clients register, which scopes the
// metadata lists, whether it is an OpenID provider, and whether the server
// challenges a call without a token. It checks each request as a strict
// server would and records what it refused.
type provider struct {
	cimd, dcr      bool
	openID         bool     // metadata only as OpenID Connect discovery; refresh tokens only for offline_access with prompt=consent
	open           bool     // initialize needs no token, and other calls without one fail (no challenge)
	refuses        bool     // with open, those calls get 401, not a JSON-RPC error
	noMetadata     bool     // no protected resource metadata, and a challenge that names none
	resourceScopes []string // the protected resource's scopes_supported
	serverScopes   []string // the authorization server's
	client, secret string   // the one pre-registered client, and its secret

	mu        sync.Mutex
	seq       int
	authorize []url.Values
	codes     map[string]url.Values // code: the authorization request
	refresh   map[string]string     // refresh token: resource
	access    map[string]bool
	refused   []string
}

func (p *provider) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	base := "http://" + r.Host
	reply := func(status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
	refuse := func(why string) {
		p.refused = append(p.refused, why)
		reply(400, map[string]string{"error": "invalid_request"})
	}
	metadata := map[string]any{"issuer": base, "authorization_endpoint": base + "/authorize", "token_endpoint": base + "/token",
		"response_types_supported": []string{"code"}, "code_challenge_methods_supported": []string{"S256"},
		"token_endpoint_auth_methods_supported": []string{"client_secret_post", "none"}, "client_id_metadata_document_supported": p.cimd}
	if p.serverScopes != nil {
		metadata["scopes_supported"] = p.serverScopes
	}
	if p.dcr {
		metadata["registration_endpoint"] = base + "/register"
	}
	switch r.URL.Path {
	case "/.well-known/oauth-protected-resource/mcp":
		if p.noMetadata {
			http.NotFound(w, r)
			return
		}
		resource := map[string]any{"resource": base + "/mcp", "authorization_servers": []string{base}}
		if p.resourceScopes != nil {
			resource["scopes_supported"] = p.resourceScopes
		}
		reply(200, resource)
	case "/.well-known/oauth-authorization-server":
		if p.openID {
			http.NotFound(w, r)
			return
		}
		reply(200, metadata)
	case "/.well-known/openid-configuration":
		if !p.openID {
			http.NotFound(w, r)
			return
		}
		metadata["subject_types_supported"] = []string{"public"}
		metadata["id_token_signing_alg_values_supported"] = []string{"RS256"}
		reply(200, metadata)
	case "/register":
		if !p.dcr {
			http.NotFound(w, r)
			return
		}
		reply(201, map[string]any{"client_id": "registered", "token_endpoint_auth_method": "none"})
	case "/authorize":
		q := r.URL.Query()
		if !p.knows(q.Get("client_id")) {
			p.refused = append(p.refused, "authorize: unknown client "+q.Get("client_id"))
			http.Error(w, "unknown client", 400)
			return
		}
		if q.Get("client_id") == auth.ClientMetadataURL && !documented(q.Get("redirect_uri")) {
			p.refused = append(p.refused, "authorize: redirect_uri not in the client metadata document")
			http.Error(w, "unregistered redirect_uri", 400)
			return
		}
		p.authorize = append(p.authorize, q)
		p.seq++
		code := fmt.Sprintf("code-%d", p.seq)
		p.codes[code] = q
		u, _ := url.Parse(q.Get("redirect_uri"))
		u.RawQuery = url.Values{"code": {code}, "state": {q.Get("state")}}.Encode()
		http.Redirect(w, r, u.String(), http.StatusFound)
	case "/token":
		_ = r.ParseForm()
		form := r.PostForm
		// A client authenticates in the body or the header, form-encoded (RFC 6749 §2.3.1).
		client, secret := form.Get("client_id"), form.Get("client_secret")
		if user, password, ok := r.BasicAuth(); ok {
			client, _ = url.QueryUnescape(user)
			secret, _ = url.QueryUnescape(password)
		}
		if !p.knows(client) || client == p.client && secret != p.secret {
			refuse("token: client " + client + " not authenticated")
			return
		}
		var resource, scope, prompt string
		switch form.Get("grant_type") {
		case "authorization_code":
			q, ok := p.codes[form.Get("code")]
			delete(p.codes, form.Get("code"))
			if !ok || q.Get("client_id") != client {
				refuse("token: code")
				return
			}
			resource, scope, prompt = q.Get("resource"), q.Get("scope"), q.Get("prompt")
		case "refresh_token":
			var ok bool
			resource, ok = p.refresh[form.Get("refresh_token")]
			delete(p.refresh, form.Get("refresh_token"))
			if !ok {
				refuse("token: refresh token")
				return
			}
			scope, prompt = "offline_access", "consent"
		}
		if form.Get("resource") != resource {
			refuse("token: resource " + form.Get("resource") + ", want " + resource)
			return
		}
		p.seq++
		at := fmt.Sprintf("access-%d", p.seq)
		p.access[at] = true
		tok := map[string]any{"access_token": at, "token_type": "Bearer", "expires_in": 1}
		if !p.openID || slices.Contains(strings.Fields(scope), "offline_access") && prompt == "consent" {
			rt := fmt.Sprintf("refresh-%d", p.seq)
			p.refresh[rt] = resource
			tok["refresh_token"] = rt
		}
		reply(200, tok)
	case "/mcp":
		var call struct{ Method string }
		_ = json.NewDecoder(r.Body).Decode(&call)
		switch {
		case p.access[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]:
			reply(200, map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{}})
		case p.open && call.Method == "initialize":
			reply(200, map[string]any{"jsonrpc": "2.0", "id": 0, "result": map[string]any{}})
		case p.open && p.refuses:
			w.WriteHeader(401)
		case p.open:
			reply(200, map[string]any{"jsonrpc": "2.0", "id": 1, "error": map[string]any{"code": -32001, "message": "sign in"}})
		case p.noMetadata:
			w.Header().Set("WWW-Authenticate", "Bearer")
			w.WriteHeader(401)
		default:
			w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+base+`/.well-known/oauth-protected-resource/mcp"`)
			w.WriteHeader(401)
		}
	default:
		http.NotFound(w, r)
	}
}

// knows reports whether client is one this authorization server takes:
// the pre-registered one, a registered one, or a client metadata document.
func (p *provider) knows(client string) bool {
	return client != "" && client == p.client || p.dcr && client == "registered" || p.cimd && client == auth.ClientMetadataURL
}

// documented reports whether CoatCheck's client metadata document, as the
// repo publishes it, lists redirect: an authorization server redirects a
// client metadata document's client only to its redirect_uris.
func documented(redirect string) bool {
	raw, err := os.ReadFile("../../docs/client-metadata.json")
	var document struct {
		RedirectURIs []string `json:"redirect_uris"`
	}
	return err == nil && json.Unmarshal(raw, &document) == nil && slices.Contains(document.RedirectURIs, redirect)
}

// scopeSet is scope in order: OAuth scopes are a set.
func scopeSet(scope string) string {
	scopes := strings.Fields(scope)
	slices.Sort(scopes)
	return strings.Join(scopes, " ")
}

// daemon runs CoatCheck with one server, "methods", at p's /mcp, set up by
// edit before the daemon starts.
func daemon(t *testing.T, p *provider, edit func(path string, s *config.Server)) (*rig, *config.Config, string) {
	t.Helper()
	return daemonAs(t, "", p, edit)
}

// daemonAs is daemon with listen in its config, so its redirect URL names
// listen, while it serves on a free port, where the browser reaches it:
// the machine's own CoatCheck may hold listen. "" is the free port itself.
func daemonAs(t *testing.T, listen string, p *provider, edit func(path string, s *config.Server)) (*rig, *config.Config, string) {
	t.Helper()
	keyring.MockInit()
	p.codes, p.refresh, p.access = map[string]url.Values{}, map[string]string{}, map[string]bool{}
	upstream := httptest.NewServer(p)
	t.Cleanup(upstream.Close)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{Listen: cmp.Or(listen, ln.Addr().String())}
	browserVia(t, t.TempDir(), cfg.Listen, ln.Addr().String())
	if _, err := cfg.ReplaceServer("methods", &config.Server{URL: upstream.URL + "/mcp"}, nil); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "config.toml")
	if edit != nil {
		edit(path, cfg.Server("methods"))
	}
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	coatcheck := server.New(path, cfg, fstest.MapFS{"index.html": {Data: []byte("test")}})
	coatcheck.CheckUpstreams() // as serve does at start
	local := httptest.NewUnstartedServer(coatcheck.Handler())
	local.Listener = ln
	local.Start()
	t.Cleanup(local.Close)
	return &rig{t: t, local: local, client: &http.Client{}}, cfg, path
}

// browserVia is browser, which reaches the address listen at served.
func browserVia(t *testing.T, dir, listen, served string) {
	t.Helper()
	browser(t, dir)
	if listen == served {
		return
	}
	shim := "#!/bin/sh\nexec /usr/bin/curl --fail --silent --show-error --location --max-time 8 --proto '=http' --connect-to '" +
		listen + ":" + served + "' \"$1\" >/dev/null 2>\"$COATCHECK_AUTH_SHIM_STDERR\"\n"
	if err := os.WriteFile(filepath.Join(dir, "open"), []byte(shim), 0o700); err != nil {
		t.Fatal(err)
	}
}

// status is the one server's row in status.
func (r *rig) status() server.ServerStatus {
	r.t.Helper()
	_, body := r.tool("status", `{}`)
	var out struct {
		Result struct {
			StructuredContent server.Status `json:"structuredContent"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil || len(out.Result.StructuredContent.Servers) != 1 {
		r.t.Fatalf("status: %v %s", err, body)
	}
	return out.Result.StructuredContent.Servers[0]
}

// calls makes three calls through CoatCheck, each after the last token
// expired, so each refreshes.
func (r *rig) calls(cfg *config.Config, p *provider) {
	r.t.Helper()
	endpoint := strings.TrimPrefix(cfg.Endpoint(cfg.Server("methods")), "http://"+cfg.Listen)
	for i := range 3 {
		status, body := r.call("POST", endpoint)
		if status != 200 || strings.Contains(body, `"error"`) {
			p.mu.Lock()
			defer p.mu.Unlock()
			r.t.Fatalf("call %d = %d %s (refused: %q)", i, status, body, p.refused)
		}
	}
}

// signIn signs in through the admin tool and checks the provider refused nothing.
func (r *rig) signIn(p *provider) url.Values {
	r.t.Helper()
	if status, body := r.tool("sign_in", `{"server":"methods"}`); status != 200 {
		r.t.Fatalf("sign-in: %s", body)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.refused) > 0 || len(p.authorize) != 1 {
		r.t.Fatalf("refused %q after %d authorizations", p.refused, len(p.authorize))
	}
	return p.authorize[0]
}

// A daemon on the default listener, whose redirect URL CoatCheck's client
// metadata document lists, signs in with the document where the
// authorization server takes only that, and refreshes. The strict server
// takes the document's client only for a redirect URL the repo's document
// lists.
func TestClientMetadataDocumentOnly(t *testing.T) {
	p := &provider{cimd: true}
	r, cfg, _ := daemonAs(t, config.DefaultListen, p, nil)
	if q := r.signIn(p); q.Get("client_id") != auth.ClientMetadataURL || q.Get("redirect_uri") != "http://"+config.DefaultListen+"/oauth/callback" {
		t.Fatalf("authorized as %q at %q", q.Get("client_id"), q.Get("redirect_uri"))
	}
	r.calls(cfg, p)
}

// A server that publishes no protected resource metadata, without an
// authorization_server in the config, is refused before a browser opens,
// though its origin serves authorization server metadata: status names the
// reason.
func TestNoSignInMetadataIsRefused(t *testing.T) {
	p := &provider{dcr: true, noMetadata: true}
	r, _, _ := daemon(t, p, nil)
	if status, _ := r.tool("sign_in", `{"server":"methods"}`); status == 200 {
		t.Fatal("signed in at the server's origin")
	}
	got := r.status()
	if got.SignedIn || got.SignInError == nil || got.SignInError.Cause != "publishes no sign-in metadata" ||
		got.SignInError.Detail != "next: coatcheck server edit --server methods --authorization-server URL" {
		t.Fatalf("status: %+v %+v", got, got.SignInError)
	}
	if len(p.authorize) != 0 || len(p.refused) != 0 {
		t.Fatalf("a browser opened: %d authorizations, refused %q", len(p.authorize), p.refused)
	}
}

// With an authorization_server in the config, a server that publishes no
// protected resource metadata signs in there, naming the server as the
// resource, and refreshes.
func TestConfiguredAuthorizationServerSignsIn(t *testing.T) {
	p := &provider{dcr: true, noMetadata: true}
	r, cfg, _ := daemon(t, p, func(_ string, s *config.Server) {
		s.AuthorizationServer = strings.TrimSuffix(s.URL, "/mcp")
	})
	if q := r.signIn(p); q.Get("resource") != cfg.Server("methods").URL || q.Get("client_id") != "registered" {
		t.Fatalf("authorized %q for %q", q.Get("client_id"), q.Get("resource"))
	}
	r.calls(cfg, p)
}

// CoatCheck's client metadata document lists only the default listener's
// redirect URLs, which an authorization server holds a sign-in to. A daemon
// on another port registers where the server also takes registrations, and
// refreshes; where it takes only the document, the sign-in needs a client ID.
func TestClientMetadataDocumentLacksTheRedirect(t *testing.T) {
	p := &provider{cimd: true, dcr: true}
	r, cfg, _ := daemon(t, p, nil)
	if q := r.signIn(p); q.Get("client_id") != "registered" {
		t.Fatalf("authorized as %q", q.Get("client_id"))
	}
	r.calls(cfg, p)

	p = &provider{cimd: true}
	r, _, _ = daemon(t, p, nil)
	if status, _ := r.tool("sign_in", `{"server":"methods"}`); status == 200 {
		t.Fatal("signed in with a client metadata document that lacks the redirect URL")
	}
	if got := r.status(); got.SignInError == nil || got.SignInError.Cause != "server needs a client ID" {
		t.Fatalf("status: %+v %+v", got, got.SignInError)
	}
	if len(p.authorize) != 0 || len(p.refused) != 0 {
		t.Fatalf("a browser opened: %d authorizations, refused %q", len(p.authorize), p.refused)
	}
}

// A server whose authorization server registers no clients needs a client
// ID, and status says so; with a configured client and its secret, kept
// out of the config, it signs in and refreshes as that client.
func TestNoRegistrationNeedsAClientID(t *testing.T) {
	p := &provider{client: "pre-client", secret: "pre-secret-value"}
	r, _, _ := daemon(t, p, nil)
	if status, _ := r.tool("sign_in", `{"server":"methods"}`); status == 200 {
		t.Fatal("signed in with no client")
	}
	if got := r.status(); got.SignedIn || got.SignInError == nil || got.SignInError.Cause != "server needs a client ID" {
		t.Fatalf("status: %+v %+v", got, got.SignInError)
	}
	if len(p.authorize) != 0 {
		t.Fatal("a browser opened")
	}

	r, cfg, path := daemon(t, p, func(path string, s *config.Server) {
		s.ClientID = p.client
		if err := vault.NewStore(config.Sessions(path)).SetSecret(s.ID, vault.Owner{Origin: vault.Origin(s.URL), ClientID: s.ClientID}, vault.ClientSecret, p.secret); err != nil {
			t.Fatal(err)
		}
	})
	if q := r.signIn(p); q.Get("client_id") != p.client {
		t.Fatalf("authorized as %q", q.Get("client_id"))
	}
	r.calls(cfg, p)
	_, body := r.tool("status", `{}`)
	raw, _ := os.ReadFile(path)
	if strings.Contains(body+string(raw), p.secret) {
		t.Fatal("the client secret is in status or the config")
	}
}

// An OpenID provider that lists no offline_access issues refresh tokens
// only for offline_access with prompt=consent: CoatCheck asks so, and keeps
// signed in.
func TestOpenIDProviderRefreshes(t *testing.T) {
	p := &provider{dcr: true, openID: true, resourceScopes: []string{"files"}, serverScopes: []string{"openid", "email"}}
	r, cfg, _ := daemon(t, p, nil)
	q := r.signIn(p)
	if q.Get("prompt") != "consent" || scopeSet(q.Get("scope")) != "files offline_access" {
		t.Fatalf("authorized scope %q prompt %q", q.Get("scope"), q.Get("prompt"))
	}
	if got := r.status(); !got.SignedIn || got.NoRefreshToken {
		t.Fatalf("status: %+v", got)
	}
	r.calls(cfg, p)
}

// A sign-in that got no refresh token says so in status.
func TestNoRefreshTokenInStatus(t *testing.T) {
	p := &provider{dcr: true, openID: true}
	r, _, _ := daemon(t, p, nil)
	r.signIn(p)
	if got := r.status(); !got.SignedIn || !got.NoRefreshToken {
		t.Fatalf("status: %+v", got)
	}
}

// A server that answers initialize without a challenge but publishes
// protected resource metadata is shown ready with a sign-in offered, never
// "not signed in" on that inference. A call it answers with 401 makes it
// need a sign-in, and the proxy answers 503. A sign-in runs from that
// metadata either way, and its calls then work.
func TestUnchallengedServerSignsIn(t *testing.T) {
	for _, refuses := range []bool{false, true} {
		p := &provider{dcr: true, open: true, refuses: refuses, resourceScopes: []string{"files"}}
		r, cfg, _ := daemon(t, p, nil)
		// Setting the URL it has waits for the check the daemon started with, if it still runs.
		if status, body := r.tool("set_server", `{"server":"methods","url":"`+cfg.Server("methods").URL+`"}`); status != 200 {
			t.Fatal(body)
		}
		if got := r.status(); got.State != "available" || !got.SignInOffered || got.SignInState != "" {
			t.Fatalf("status before sign-in: %+v", got)
		}
		if refuses {
			endpoint := strings.TrimPrefix(cfg.Endpoint(cfg.Server("methods")), "http://"+cfg.Listen)
			if status, body := r.call("POST", endpoint); status != 503 || !strings.Contains(body, "not signed in; next: coatcheck sign-in --server methods") {
				t.Fatalf("a call refused with 401: %d %s", status, body)
			}
			if got := r.status(); got.State != "signedOut" || got.SignInState != server.StateSignedOut || got.SignInOffered {
				t.Fatalf("status after a call refused with 401: %+v", got)
			}
		}
		if q := r.signIn(p); q.Get("resource") != cfg.Server("methods").URL || q.Get("scope") != "files" {
			t.Fatalf("authorized resource %q scope %q", q.Get("resource"), q.Get("scope"))
		}
		r.calls(cfg, p)
	}
}

// With no scopes in the protected resource's metadata, the sign-in has no
// scope (MCP 2025-11-25, "Scope Selection Strategy"), not the authorization
// server's; with only offline_access, it asks for that, as discovered.
func TestScopeOmittedWithoutResourceScopes(t *testing.T) {
	for _, tc := range []struct {
		resourceScopes []string
		want           string
	}{{nil, ""}, {[]string{"offline_access"}, "offline_access"}} {
		p := &provider{dcr: true, resourceScopes: tc.resourceScopes, serverScopes: []string{"offline_access", "files"}}
		r, cfg, _ := daemon(t, p, nil)
		if q := r.signIn(p); q.Get("scope") != tc.want || q.Has("scope") != (tc.want != "") {
			t.Fatalf("resource scopes %q: asked for %q, want %q", tc.resourceScopes, q.Get("scope"), tc.want)
		}
		r.calls(cfg, p)
	}
}
