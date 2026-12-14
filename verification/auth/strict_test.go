package authcheck

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/zalando/go-keyring"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/server"
)

// rootOnly is an MCP server that publishes its protected-resource metadata
// only at the root, so its resource is its origin. Its authorization server
// takes each refresh token once, and only with the resource it was issued
// for. Access tokens last one second, so every request refreshes.
type rootOnly struct {
	mu      sync.Mutex
	seq     int
	codes   map[string]string // code: resource
	refresh map[string]string // refresh token: resource
	access  map[string]bool
	refused []string
}

func (a *rootOnly) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	base := "http://" + r.Host
	reply := func(status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
	issue := func(resource string) {
		a.seq++
		at, rt := fmt.Sprintf("access-%d", a.seq), fmt.Sprintf("refresh-%d", a.seq)
		a.access[at], a.refresh[rt] = true, resource
		reply(200, map[string]any{"access_token": at, "refresh_token": rt, "token_type": "Bearer", "expires_in": 1})
	}
	switch r.URL.Path {
	case "/.well-known/oauth-protected-resource":
		reply(200, map[string]any{"resource": base, "authorization_servers": []string{base}})
	case "/.well-known/oauth-authorization-server":
		reply(200, map[string]any{"issuer": base, "authorization_endpoint": base + "/authorize", "token_endpoint": base + "/token", "registration_endpoint": base + "/register",
			"response_types_supported": []string{"code"}, "code_challenge_methods_supported": []string{"S256"}, "token_endpoint_auth_methods_supported": []string{"none"}})
	case "/register":
		reply(201, map[string]any{"client_id": "client", "token_endpoint_auth_method": "none"})
	case "/authorize":
		q := r.URL.Query()
		a.seq++
		code := fmt.Sprintf("code-%d", a.seq)
		a.codes[code] = q.Get("resource")
		u, _ := url.Parse(q.Get("redirect_uri"))
		u.RawQuery = url.Values{"code": {code}, "state": {q.Get("state")}}.Encode()
		http.Redirect(w, r, u.String(), http.StatusFound)
	case "/token":
		_ = r.ParseForm()
		form := r.PostForm
		grant := map[string]map[string]string{"authorization_code": a.codes, "refresh_token": a.refresh}[form.Get("grant_type")]
		key := form.Get("code") + form.Get("refresh_token")
		resource, ok := grant[key]
		delete(grant, key)
		switch {
		case !ok:
			a.refused = append(a.refused, form.Get("grant_type")+" invalid_grant")
			reply(400, map[string]string{"error": "invalid_grant"})
		case form.Get("resource") != resource:
			a.refused = append(a.refused, form.Get("grant_type")+" invalid_target "+form.Get("resource"))
			reply(400, map[string]string{"error": "invalid_target"})
		default:
			issue(resource)
		}
	case "/mcp":
		if !a.access[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")] {
			w.Header().Set("WWW-Authenticate", "Bearer")
			w.WriteHeader(401)
			return
		}
		reply(200, map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{}})
	default:
		http.NotFound(w, r)
	}
}

// Sign-in and refresh agree on the resource with a server whose metadata is
// only at the root: requests after the first token expires still succeed.
func TestRootMetadataRefresh(t *testing.T) {
	keyring.MockInit()
	browser(t, t.TempDir())
	a := &rootOnly{codes: map[string]string{}, refresh: map[string]string{}, access: map[string]bool{}}
	upstream := httptest.NewServer(a)
	defer upstream.Close()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{Listen: ln.Addr().String()}
	if _, err := cfg.SetProfile("work", config.Profile{}); err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.ReplaceServer("strict", &config.Server{URL: upstream.URL + "/mcp"}, []string{"work"}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	local := httptest.NewUnstartedServer(server.New(path, cfg, fstest.MapFS{"index.html": {Data: []byte("test")}}).Handler())
	local.Listener = ln
	local.Start()
	defer local.Close()
	r := &rig{t: t, local: local, client: &http.Client{}}
	if status, body := r.tool("sign_in", `{"server":"strict"}`); status != 200 {
		t.Fatalf("sign-in: %s", body)
	}
	endpoint := strings.TrimPrefix(cfg.Endpoint(cfg.Server("strict")), "http://"+cfg.Listen)
	for i := range 3 {
		if status, body := r.call("POST", endpoint); status != 200 {
			t.Fatalf("call %d = %d %s (refused: %q)", i, status, body, a.refused)
		}
	}
	a.mu.Lock()
	if len(a.refused) > 0 || a.seq < 4 {
		t.Fatalf("refused %q after %d grants", a.refused, a.seq)
	}
	// The authorization server ends the sign-in: one refusal, then a sign-in
	// is needed, and status says why.
	clear(a.refresh)
	a.mu.Unlock()
	for range 3 {
		if status, body := r.call("POST", endpoint); status != 503 {
			t.Fatalf("call after refusal = %d %s", status, body)
		}
	}
	a.mu.Lock()
	if len(a.refused) != 1 {
		t.Fatalf("token endpoint refused %q, want one refresh", a.refused)
	}
	a.mu.Unlock()
	_, body := r.tool("status", `{}`)
	var status struct {
		Result struct {
			StructuredContent server.Status `json:"structuredContent"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(body), &status); err != nil || len(status.Result.StructuredContent.Servers) != 1 {
		t.Fatalf("status: %v %s", err, body)
	}
	got := status.Result.StructuredContent.Servers[0]
	if got.SignedIn || got.SignInError == nil || got.SignInError.Detail != "invalid_grant" {
		t.Fatalf("status after refusal: %s", body)
	}
}
