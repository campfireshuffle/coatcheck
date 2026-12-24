package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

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
	h, path := entityFixture(t, upstream.URL)
	signIn(t, path, alphaID, upstream.URL)
	h, _ = restart(t, h)
	pasted := "/v1/mcp/alpha-00000000b001"
	if code := mcpCall(h, pasted); code != 200 {
		t.Fatalf("endpoint before rename: %d", code)
	}
	mustTool(t, h, "set_profile", `{"profile":"work","name":"office"}`)
	mustTool(t, h, "set_server", `{"server":"`+alphaID+`","name":"linear","url":"`+upstream.URL+`/mcp","profiles":["personal"]}`)
	mustTool(t, h, "remove_profile", `{"profile":"personal"}`)
	if code := mcpCall(h, pasted); code != 200 {
		t.Fatalf("pasted endpoint after renames: %d", code)
	}
	if !signedIn(t, path, alphaID) {
		t.Fatal("a rename or a tag change touched the sign-in")
	}
	status := readStatus(t, h)
	want := "http://" + config.DefaultListen + "/v1/mcp/linear-00000000b001"
	if status.Servers[2].Name != "linear" || status.Servers[2].Endpoint != want || !status.Servers[2].SignedIn || len(status.Servers[2].Profiles) != 0 {
		t.Fatalf("status after rename: %+v", status.Servers)
	}
	saved, _ := os.ReadFile(strings.TrimSpace(status.Config))
	if strings.Contains(string(saved), "work") || strings.Contains(string(saved), "alpha") {
		t.Fatalf("old names remembered:\n%s", saved)
	}
}

// restart rebuilds the handler from the saved config so stored sessions load.
func restart(t *testing.T, h http.Handler) (http.Handler, string) {
	t.Helper()
	status := readStatus(t, h)
	cfg, err := config.Load(status.Config)
	if err != nil {
		t.Fatal(err)
	}
	return New(status.Config, cfg, nil).Handler(), status.Config
}

// An endpoint resolves by the server's suffix alone; the name is only for people.
func TestEndpointsResolveBySuffix(t *testing.T) {
	upstream := signedInUpstream(t)
	h, path := entityFixture(t, upstream.URL)
	signIn(t, path, alphaID, upstream.URL)
	h, _ = restart(t, h)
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
	for _, id := range []string{alphaID, betaID, gammaID} {
		signIn(t, path, id, "https://example.com")
	}
	h, _ = restart(t, h)
	status := readStatus(t, h)
	if len(status.Profiles) != 2 || status.Profiles[1].Name != "work" || status.Profiles[1].Icon != "💼" ||
		!slices.Equal(status.Profiles[1].Servers, []string{alphaID, betaID}) || !slices.Equal(status.Servers[0].Profiles, []string{workID, personalID}) {
		t.Fatalf("status: %+v", status)
	}
	mustTool(t, h, "set_profile", `{"name":"team","icon":"🚀"}`)
	for args, want := range map[string]string{`{"name":"team"}`: "profile names: team is already used", `{"profile":"team","name":"work"}`: "profile names: work is already used", `{"profile":"team","name":"Bad"}`: "profile names: use lowercase",
		`{"profile":"team","id":"x"}`: "id", `{"profile":"team","servers":[]}`: "servers", `{"profile":"team","icon":"a\nb"}`: "icon", `{"profile":"team","color":"blue"}`: "color"} {
		if _, err := callTool(h, "set_profile", args); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("set_profile %s: %v", args, err)
		}
	}
	if _, err := callTool(h, "set_server", `{"server":"gamma","profiles":["nobody"]}`); err == nil {
		t.Error("unknown profile accepted")
	}
	mustTool(t, h, "set_server", `{"server":"gamma","profiles":["team","work"]}`)
	mustTool(t, h, "remove_profile", `{"profile":"work"}`)
	mustTool(t, h, "remove_server", `{"server":"alpha"}`)
	for id, kept := range map[string]bool{alphaID: false, betaID: true, gammaID: true} {
		if signedIn(t, path, id) != kept {
			t.Errorf("%s: kept=%t", id, !kept)
		}
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	beta, gamma := cfg.Server("beta"), cfg.Server("gamma")
	if cfg.Profile("work") != nil || len(cfg.ProfilesOf(beta)) != 0 ||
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

// set_profile says whether anything changed, as set_server does, and the
// remove tools name what they removed, by ID too.
func TestChangeResults(t *testing.T) {
	h, _ := entityFixture(t, "https://example.com")
	for _, tc := range []struct {
		tool, args string
		want       map[string]any
	}{
		{"set_profile", `{"name":"team","icon":"T"}`, map[string]any{"name": "team", "icon": "T", "changed": true}},
		{"set_profile", `{"profile":"team","icon":"T"}`, map[string]any{"name": "team", "icon": "T", "changed": false}},
		{"set_profile", `{"profile":"team","name":"crew"}`, map[string]any{"name": "crew", "icon": "T", "changed": true}},
		{"remove_profile", `{"profile":"` + workID + `"}`, map[string]any{"result": "removed", "id": workID, "name": "work"}},
		{"remove_server", `{"server":"` + alphaID + `"}`, map[string]any{"result": "removed", "id": alphaID, "name": "alpha"}},
	} {
		var out map[string]any
		if err := json.Unmarshal(mustTool(t, h, tc.tool, tc.args), &out); err != nil {
			t.Fatal(err)
		}
		for key, want := range tc.want {
			if out[key] != want {
				t.Errorf("%s %s: %s = %v, want %v", tc.tool, tc.args, key, out[key], want)
			}
		}
	}
}
