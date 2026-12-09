package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/zalando/go-keyring"
)

const (
	workID     = "01900000-0000-7000-8000-00000000a001"
	personalID = "01900000-0000-7000-8000-00000000a002"
	defaultID  = "01900000-0000-7000-8000-00000000a000"
	alphaID    = "01900000-0000-7000-8000-00000000b001"
	betaID     = "01900000-0000-7000-8000-00000000b002"
	gammaID    = "01900000-0000-7000-8000-00000000b003"
)

// entityFixture writes alpha and beta in work and gamma in personal, all
// pointing at upstream and each referring to its own sign-in.
func entityFixture(t *testing.T, upstream string) (http.Handler, string) {
	t.Helper()
	keyring.MockInit()
	body := `
[[profiles]]
id = "` + defaultID + `"
name = "default"
[[profiles]]
id = "` + workID + `"
name = "work"
icon = "💼"
[[profiles]]
id = "` + personalID + `"
name = "personal"
[[servers]]
id = "` + alphaID + `"
name = "alpha"
url = "` + upstream + `/mcp"
profile = "` + workID + `"
credential = "` + item(alphaID) + `"
[[servers]]
id = "` + betaID + `"
name = "beta"
url = "` + upstream + `/mcp"
profile = "` + workID + `"
credential = "` + item(betaID) + `"
[[servers]]
id = "` + gammaID + `"
name = "gamma"
url = "` + upstream + `/mcp"
profile = "` + personalID + `"
credential = "` + item(gammaID) + `"
`
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return New(path, cfg, nil).Handler(), path
}

func signedInUpstream(t *testing.T) *httptest.Server {
	t.Helper()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer only-for-first-origin" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{}}`))
	}))
	t.Cleanup(upstream.Close)
	return upstream
}

func storeSession(t *testing.T, key, upstream string) {
	t.Helper()
	credentialSession(t, upstream, upstream+"/token", time.Now().Add(time.Hour))
	raw, err := keyring.Get("coatcheck", item(sessionKey))
	if err != nil {
		t.Fatal(err)
	}
	keyring.Delete("coatcheck", sessionKey)
	if err := seed(key, raw); err != nil {
		t.Fatal(err)
	}
}

func mcpCall(h http.Handler, path string) int {
	r := httptest.NewRequest("POST", "http://"+config.DefaultListen+path, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Code
}

func TestRenamesKeepPastedEndpointsAndSignIns(t *testing.T) {
	upstream := signedInUpstream(t)
	h, _ := entityFixture(t, upstream.URL)
	// Sign-ins are keyed by IDs before the handler loads them.
	storeSession(t, alphaID, upstream.URL)
	h, _ = reload(t, h)
	pasted := "/v1/mcp/work-00000000a001/alpha-00000000b001"
	if code := mcpCall(h, pasted); code != 200 {
		t.Fatalf("canonical endpoint before rename: %d", code)
	}
	if w := credentialRequest(h, "PUT", "/v1/profiles/work", `{"name":"office","icon":"💼"}`); w.Code != 204 {
		t.Fatalf("rename profile: %d %s", w.Code, w.Body)
	}
	if w := credentialRequest(h, "PUT", "/v1/servers/"+alphaID, `{"name":"linear","url":"`+upstream.URL+`/mcp","profile":"personal"}`); w.Code != 204 {
		t.Fatalf("rename server: %d %s", w.Code, w.Body)
	}
	if code := mcpCall(h, pasted); code != 200 {
		t.Fatalf("pasted endpoint after renames: %d", code)
	}
	if raw, err := keyring.Get("coatcheck", item(alphaID)); err != nil || raw == "" {
		t.Fatalf("rename or move touched the sign-in: %v", err)
	}
	var status statusView
	json.Unmarshal(credentialRequest(h, "GET", "/v1/status", "").Body.Bytes(), &status)
	want := "http://" + config.DefaultListen + "/v1/mcp/personal-00000000a002/linear-00000000b001"
	if status.Servers[2].Name != "linear" || status.Servers[2].Endpoint != want || !status.Servers[2].SignedIn {
		t.Fatalf("status after rename: %+v", status.Servers)
	}
	saved, _ := os.ReadFile(strings.TrimSpace(status.Config))
	if strings.Contains(string(saved), "work") || strings.Contains(string(saved), "alpha") {
		t.Fatalf("old names remembered:\n%s", saved)
	}
}

// reload rebuilds the handler from the saved config so stored sessions load.
func reload(t *testing.T, h http.Handler) (http.Handler, string) {
	t.Helper()
	var status statusView
	json.Unmarshal(credentialRequest(h, "GET", "/v1/status", "").Body.Bytes(), &status)
	cfg, err := config.Load(status.Config)
	if err != nil {
		t.Fatal(err)
	}
	return New(status.Config, cfg, nil).Handler(), status.Config
}

// Endpoints resolve by both suffixes; the names are only for people.
func TestEndpointsResolveBySuffixes(t *testing.T) {
	upstream := signedInUpstream(t)
	h, _ := entityFixture(t, upstream.URL)
	storeSession(t, alphaID, upstream.URL)
	h, _ = reload(t, h)
	for path, want := range map[string]int{
		"/v1/mcp/work-00000000a001/alpha-00000000b001":        200,
		"/v1/mcp/garbage-00000000a001/x-y-z-00000000b001":     200,
		"/v1/mcp/00000000a001/00000000b001":                   200,
		"/v1/mcp/work/alpha":                                  404,
		"/v1/mcp/work-00000000a009/alpha-00000000b001":        404, // a profile alpha was never in
		"/v1/mcp/work00000000a001/alpha-00000000b001":         404,
		"/v1/mcp/work-00000000A001/alpha-00000000b001":        404,
		"/v1/mcp/personal-00000000a002/beta-00000000b002":     404, // not by the server alone
		"/v1/mcp/work-00000000a001/alpha-00000000b009":        404,
		"/v1/mcp/" + workID + "/" + alphaID:                   200, // a full ID ends in -<suffix>
		"/v1/mcp/work-00000000a001/alpha-00000000b001-extra":  404,
		"/v1/mcp/default-00000000a000/alpha-00000000b001":     404,
		"/v1/mcp/personal-00000000a002/gamma-00000000b003":    503, // not signed in
		"/v1/mcp/work-00000000a001/beta-00000000b002":         503,
		"/v1/mcp/office-00000000a001/linear-00000000b001?x=1": 200,
	} {
		if code := mcpCall(h, path); code != want {
			t.Errorf("%s: %d, want %d", path, code, want)
		}
	}
}

func TestProfileCRUD(t *testing.T) {
	h, path := entityFixture(t, "https://example.com")
	for _, key := range []string{alphaID, betaID, gammaID} {
		seed(key, "session")
	}
	var profiles []profileEntityView
	json.Unmarshal(credentialRequest(h, "GET", "/v1/profiles", "").Body.Bytes(), &profiles)
	if len(profiles) != 3 || profiles[2].Name != "work" || profiles[2].Icon != "💼" || len(profiles[2].Servers) != 2 ||
		profiles[2].Servers[0].Endpoint != "http://"+config.DefaultListen+"/v1/mcp/work-00000000a001/alpha-00000000b001" {
		t.Fatalf("profiles: %+v", profiles)
	}
	for ref, code := range map[string]int{"work": 200, workID: 200, "missing": 404} {
		if w := credentialRequest(h, "GET", "/v1/profiles/"+ref, ""); w.Code != code {
			t.Errorf("GET %s: %d", ref, w.Code)
		}
	}
	if w := credentialRequest(h, "PUT", "/v1/profiles/team", `{"icon":"🚀"}`); w.Code != 204 {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	for body, want := range map[string]string{`{"name":"work"}`: "unique", `{"name":"Bad"}`: "unique", `{"id":"x"}`: "invalid", `{"description":"Team"}`: "invalid", `{"icon":"a\nb"}`: "icon", `{"color":"blue"}`: "invalid"} {
		if w := credentialRequest(h, "PUT", "/v1/profiles/team", body); w.Code != 400 || !strings.Contains(w.Body.String(), want) {
			t.Errorf("PUT %s: %d %s", body, w.Code, w.Body)
		}
	}
	if w := credentialRequest(h, "PUT", "/v1/profiles/default", `{"name":"home"}`); w.Code != 400 {
		t.Fatalf("renamed the fallback: %d %s", w.Code, w.Body)
	}
	if w := credentialRequest(h, "PUT", "/v1/servers/gamma", `{"url":"https://example.com/mcp","profile":"nobody"}`); w.Code != 400 {
		t.Errorf("unknown profile accepted: %d", w.Code)
	}
	if w := credentialRequest(h, "DELETE", "/v1/profiles/work", ""); w.Code != 204 {
		t.Fatalf("delete: %d %s", w.Code, w.Body)
	}
	for key, kept := range map[string]bool{alphaID: true, betaID: true, gammaID: true} {
		_, err := keyring.Get("coatcheck", item(key))
		if kept != (err == nil) || (!kept && !errors.Is(err, keyring.ErrNotFound)) {
			t.Errorf("%s: kept=%t, err=%v", key, kept, err)
		}
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	// Work's servers moved to the fallback with their sign-ins.
	alpha, beta := cfg.Server("alpha"), cfg.Server("beta")
	if cfg.Profile("work") != nil || alpha.Profile != defaultID || beta.Profile != defaultID || beta.Credential != item(betaID) ||
		cfg.Server("gamma").Profile != personalID {
		t.Fatalf("servers after delete: %+v", cfg.Servers)
	}
	for _, ref := range []string{"personal", "team"} {
		if w := credentialRequest(h, "DELETE", "/v1/profiles/"+ref, ""); w.Code != 204 {
			t.Fatalf("delete %s: %d %s", ref, w.Code, w.Body)
		}
	}
	for _, ref := range []string{"default", defaultID} {
		if w := credentialRequest(h, "DELETE", "/v1/profiles/"+ref, ""); w.Code != 400 || !strings.Contains(w.Body.String(), "cannot be removed") {
			t.Errorf("deleted the fallback via %s: %d %s", ref, w.Code, w.Body)
		}
	}
}

// endpointPath is the canonical MCP path for a server.
func endpointPath(cfg *config.Config, server string) string {
	return strings.TrimPrefix(cfg.Endpoint(cfg.Server(server)), "http://"+cfg.Listen)
}

// member returns the server only when it is in the profile.
func member(cfg *config.Config, server, profile string) *config.Server {
	s, p := cfg.Server(server), cfg.Profile(profile)
	if s == nil || p == nil || s.Profile != p.ID {
		return nil
	}
	return s
}
