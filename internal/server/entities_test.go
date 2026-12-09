package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/zalando/go-keyring"
)

const (
	workID     = "01900000-0000-7000-8000-00000000a001"
	personalID = "01900000-0000-7000-8000-00000000a002"
	alphaID    = "01900000-0000-7000-8000-00000000b001"
	betaID     = "01900000-0000-7000-8000-00000000b002"
	gammaID    = "01900000-0000-7000-8000-00000000b003"
)

// entityFixture writes alpha and beta in work, alpha also in personal, and
// gamma in personal, all pointing at upstream and each with its own sign-in.
func entityFixture(t *testing.T, upstream string) (http.Handler, string) {
	t.Helper()
	keyring.MockInit()
	body := `
[[servers]]
id = "` + alphaID + `"
name = "alpha"
url = "` + upstream + `/mcp"
[[servers]]
id = "` + betaID + `"
name = "beta"
url = "` + upstream + `/mcp"
[[servers]]
id = "` + gammaID + `"
name = "gamma"
url = "` + upstream + `/mcp"
[[profiles]]
id = "` + workID + `"
name = "work"
icon = "💼"
servers = ["` + alphaID + `", "` + betaID + `"]
[[profiles]]
id = "` + personalID + `"
name = "personal"
servers = ["` + alphaID + `", "` + gammaID + `"]
`
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := signedIn(t, path, map[string]string{"alpha": item(alphaID), "beta": item(betaID), "gamma": item(gammaID)})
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

// A server's endpoint is its own: renames and profile changes never move it,
// and the sign-in stays.
func TestEndpointsOutliveRenamesAndTags(t *testing.T) {
	upstream := signedInUpstream(t)
	h, _ := entityFixture(t, upstream.URL)
	// Sign-ins are keyed by IDs before the handler loads them.
	storeSession(t, alphaID, upstream.URL)
	h, _ = reload(t, h)
	pasted := "/v1/mcp/alpha-00000000b001"
	if code := mcpCall(h, pasted); code != 200 {
		t.Fatalf("endpoint before rename: %d", code)
	}
	if w := credentialRequest(h, "PUT", "/v1/profiles/work", `{"name":"office","icon":"💼"}`); w.Code != 204 {
		t.Fatalf("rename profile: %d %s", w.Code, w.Body)
	}
	if w := credentialRequest(h, "PUT", "/v1/servers/"+alphaID, `{"name":"linear","url":"`+upstream.URL+`/mcp","profiles":["personal"]}`); w.Code != 204 {
		t.Fatalf("rename server: %d %s", w.Code, w.Body)
	}
	if w := credentialRequest(h, "DELETE", "/v1/profiles/personal", ""); w.Code != 204 {
		t.Fatalf("delete profile: %d %s", w.Code, w.Body)
	}
	if code := mcpCall(h, pasted); code != 200 {
		t.Fatalf("pasted endpoint after renames: %d", code)
	}
	if raw, err := keyring.Get("coatcheck", item(alphaID)); err != nil || raw == "" {
		t.Fatalf("a rename or a tag change touched the sign-in: %v", err)
	}
	var status statusView
	json.Unmarshal(credentialRequest(h, "GET", "/v1/status", "").Body.Bytes(), &status)
	want := "http://" + config.DefaultListen + "/v1/mcp/linear-00000000b001"
	if status.Servers[2].Name != "linear" || status.Servers[2].Endpoint != want || !status.Servers[2].SignedIn || len(status.Servers[2].Profiles) != 0 {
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

// An endpoint resolves by the server's suffix alone; the name is only for people.
func TestEndpointsResolveBySuffix(t *testing.T) {
	upstream := signedInUpstream(t)
	h, _ := entityFixture(t, upstream.URL)
	storeSession(t, alphaID, upstream.URL)
	h, _ = reload(t, h)
	for path, want := range map[string]int{
		"/v1/mcp/alpha-00000000b001":                   200,
		"/v1/mcp/x-y-z-00000000b001":                   200,
		"/v1/mcp/00000000b001":                         200,
		"/v1/mcp/" + alphaID:                           200, // a full ID ends in -<suffix>
		"/v1/mcp/alpha-00000000b001?x=1":               200,
		"/v1/mcp/alpha":                                404,
		"/v1/mcp/alpha00000000b001":                    404,
		"/v1/mcp/alpha-00000000B001":                   404,
		"/v1/mcp/alpha-00000000b009":                   404,
		"/v1/mcp/work-00000000a001":                    404, // a profile is no endpoint
		"/v1/mcp/work-00000000a001/alpha-00000000b001": 404, // nor is a profile and server pair
		"/v1/mcp/alpha-00000000b001/extra":             404,
		"/v1/mcp/gamma-00000000b003":                   503, // not signed in
		"/v1/mcp/beta-00000000b002":                    503,
	} {
		if code := mcpCall(h, path); code != want {
			t.Errorf("%s: %d, want %d", path, code, want)
		}
	}
}

// Profiles are tags: deleting one keeps every server and sign-in; deleting a
// server takes it out of every profile.
func TestProfileCRUD(t *testing.T) {
	h, path := entityFixture(t, "https://example.com")
	for _, key := range []string{alphaID, betaID, gammaID} {
		seed(key, "session")
	}
	var status statusView
	json.Unmarshal(credentialRequest(h, "GET", "/v1/status", "").Body.Bytes(), &status)
	if len(status.Profiles) != 2 || status.Profiles[1].Name != "work" || status.Profiles[1].Icon != "💼" ||
		!slices.Equal(status.Profiles[1].Servers, []string{alphaID, betaID}) || !slices.Equal(status.Servers[0].Profiles, []string{workID, personalID}) {
		t.Fatalf("status: %+v", status)
	}
	if w := credentialRequest(h, "PUT", "/v1/profiles/team", `{"icon":"🚀"}`); w.Code != 204 {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	for body, want := range map[string]string{`{"name":"work"}`: "unique", `{"name":"Bad"}`: "unique", `{"id":"x"}`: "invalid", `{"servers":[]}`: "invalid", `{"icon":"a\nb"}`: "icon", `{"color":"blue"}`: "invalid"} {
		if w := credentialRequest(h, "PUT", "/v1/profiles/team", body); w.Code != 400 || !strings.Contains(w.Body.String(), want) {
			t.Errorf("PUT %s: %d %s", body, w.Code, w.Body)
		}
	}
	if w := credentialRequest(h, "PUT", "/v1/servers/gamma", `{"url":"https://example.com/mcp","profiles":["nobody"]}`); w.Code != 400 {
		t.Errorf("unknown profile accepted: %d", w.Code)
	}
	if w := credentialRequest(h, "PUT", "/v1/servers/gamma", `{"url":"https://example.com/mcp","profiles":["team","work"]}`); w.Code != 204 {
		t.Fatalf("tag: %d %s", w.Code, w.Body)
	}
	if w := credentialRequest(h, "DELETE", "/v1/profiles/work", ""); w.Code != 204 {
		t.Fatalf("delete: %d %s", w.Code, w.Body)
	}
	if w := credentialRequest(h, "DELETE", "/v1/servers/alpha", ""); w.Code != 204 {
		t.Fatalf("delete server: %d %s", w.Code, w.Body)
	}
	for key, kept := range map[string]bool{alphaID: false, betaID: true, gammaID: true} {
		_, err := keyring.Get("coatcheck", item(key))
		if kept != (err == nil) || (!kept && !errors.Is(err, keyring.ErrNotFound)) {
			t.Errorf("%s: kept=%t, err=%v", key, kept, err)
		}
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	beta, gamma := cfg.Server("beta"), cfg.Server("gamma")
	if cfg.Profile("work") != nil || len(cfg.ProfilesOf(beta)) != 0 || beta.Credential != item(betaID) ||
		!slices.Equal(cfg.ProfilesOf(gamma), []string{cfg.Profile("team").ID}) || len(cfg.Profile("personal").Servers) != 0 {
		t.Fatalf("after deletes: %v %v %v", cfg.ProfilesOf(beta), cfg.ProfilesOf(gamma), cfg.Profile("personal"))
	}
}

// endpointPath is the MCP path for a server.
func endpointPath(cfg *config.Config, server string) string {
	return strings.TrimPrefix(cfg.Endpoint(cfg.Server(server)), "http://"+cfg.Listen)
}

// member returns the server only when it is in the profile.
func member(cfg *config.Config, server, profile string) *config.Server {
	s, p := cfg.Server(server), cfg.Profile(profile)
	if s == nil || p == nil || !slices.Contains(p.Servers, s.ID) {
		return nil
	}
	return s
}
