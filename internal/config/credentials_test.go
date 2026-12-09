package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const credential = "0123456789abcdef0123456789abcdef"

func alpha(fields string) string {
	return fixture("[[servers]]\nid = '" + serverID + "'\nname = 'alpha'\nurl = 'https://example.com/mcp'\n" + fields + "\n")
}

func load(t *testing.T, body string) (*Config, string, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	return cfg, path, err
}

func TestBareProfileIDsNameTheNewShape(t *testing.T) {
	_, _, err := load(t, alpha("profiles = ['"+workID+"']"))
	if err == nil || strings.Contains(err.Error(), "\n") || !strings.Contains(err.Error(), "profile = profile id") {
		t.Fatalf("old shape = %v", err)
	}
}

func TestCredentialRoundTrip(t *testing.T) {
	cfg, path, err := load(t, alpha("profile = '"+workID+"'\ncredential = '"+credential+"'"))
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	if !strings.Contains(string(raw), "profile = \""+workID+"\"\n  credential = \""+credential+"\"") || strings.Contains(string(raw), "profiles =") {
		t.Fatalf("saved:\n%s", raw)
	}
}

func TestInvalidCredentials(t *testing.T) {
	twice := alpha("profile = '"+workID+"'\ncredential = '"+credential+"'") +
		"[[servers]]\nid = '" + otherID + "'\nname = 'beta'\nurl = 'https://example.com/mcp'\nprofile = '" + homeID + "'\ncredential = '" + credential + "'\n"
	for _, body := range []string{alpha("profile = '" + workID + "'\ncredential = 'work/alpha'"), twice} {
		if _, _, err := load(t, body); err == nil || !strings.Contains(err.Error(), "credential") {
			t.Errorf("%s: %v", body, err)
		}
	}
	dir := fixture("[[servers]]\nid = '" + serverID + "'\nname = 'team'\ndir = '/tmp'\nprofile = '" + workID + "'\ncredential = '" + credential + "'\n")
	if _, _, err := load(t, dir); err == nil || !strings.Contains(err.Error(), "credential") {
		t.Errorf("folder with a credential: %v", err)
	}
}

// The sign-in moves with the server and stays while its origin stays the same.
func TestReplaceServerKeepsTheCredentialOnlyForTheSameOrigin(t *testing.T) {
	for url, kept := range map[string]bool{
		"https://example.com:443/other": true,
		"https://other.example/mcp":     false,
		"https://example.com:8443/mcp":  false,
	} {
		cfg, _, err := load(t, alpha("profile = '"+workID+"'\ncredential = '"+credential+"'"))
		if err != nil {
			t.Fatal(err)
		}
		srv, err := cfg.ReplaceServer("alpha", &Server{URL: url, Profile: "home"})
		if err != nil {
			t.Fatal(err)
		}
		if (srv.Credential == credential) != kept || srv.Profile != homeID {
			t.Errorf("%s: %+v", url, srv)
		}
	}
}

// An older config listing several profiles becomes one server per profile:
// the first keeps the ID and name, every one keeps its own sign-in, and every
// read agrees on the new IDs, so endpoints hold still until the next save.
func TestSplitOlderServers(t *testing.T) {
	other := strings.Repeat("b", 32)
	body := alpha("profiles = [{ id = '"+workID+"', credential = '"+credential+"' }, { id = '"+homeID+"', credential = '"+other+"' }, { id = '"+defaultID+"' }]") +
		"[[servers]]\nid = '" + otherID + "'\nname = 'alpha-home'\nurl = 'https://example.com/mcp'\nprofile = '" + workID + "'\n"
	cfg, path, err := load(t, body)
	if err != nil {
		t.Fatal(err)
	}
	again, err := Read(path)
	if err != nil {
		t.Fatal(err)
	}
	first, home, none := cfg.Server("alpha"), cfg.Server("alpha-home-2"), cfg.Server("alpha-default")
	if first == nil || home == nil || none == nil || len(cfg.Servers) != 4 {
		t.Fatalf("split: %+v", cfg.Servers)
	}
	if first.ID != serverID || first.Profile != workID || first.Credential != credential {
		t.Fatalf("first: %+v", first)
	}
	if home.Profile != homeID || home.Credential != other || none.Profile != defaultID || none.Credential != "" {
		t.Fatalf("copies: %+v %+v", home, none)
	}
	if again.Server("alpha-home-2").ID != home.ID || home.ID == serverID {
		t.Fatalf("IDs differ between reads: %s %s", home.ID, again.Server("alpha-home-2").ID)
	}
	// The old home endpoint still reaches the home copy, and its sign-in.
	if s, p := cfg.Route("home-"+Suffix(homeID), "alpha-"+Suffix(serverID)); s != home || p.ID != homeID {
		t.Fatalf("old home endpoint: %+v", s)
	}
	if s, _ := cfg.Route("work-"+Suffix(workID), "alpha-"+Suffix(serverID)); s != first {
		t.Fatalf("old work endpoint: %+v", s)
	}
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(path); strings.Contains(string(raw), "profiles =") {
		t.Fatalf("saved the old shape:\n%s", raw)
	}
	if _, _, err := load(t, alpha("profile = '"+workID+"'\nprofiles = [{ id = '"+homeID+"' }]")); err == nil {
		t.Fatal("accepted both shapes on one server")
	}
}

// A server moved to another profile keeps its endpoints.
func TestMoveKeepsEndpoints(t *testing.T) {
	cfg, _, err := load(t, alpha("profile = '"+workID+"'"))
	if err != nil {
		t.Fatal(err)
	}
	old := cfg.Endpoint(cfg.Server("alpha"))
	if _, err := cfg.ReplaceServer("alpha", &Server{URL: "https://example.com/mcp", Profile: homeID}); err != nil {
		t.Fatal(err)
	}
	segments := strings.Split(strings.TrimPrefix(old, "http://127.0.0.1:7777/v1/mcp/"), "/")
	if s, p := cfg.Route(segments[0], segments[1]); s != cfg.Server("alpha") || p.ID != homeID {
		t.Fatalf("old endpoint after a move: %+v", s)
	}
}

// split reads alpha listed in work and home, each with its own sign-in.
func split(t *testing.T) (*Config, string) {
	t.Helper()
	other := strings.Repeat("b", 32)
	cfg, path, err := load(t, alpha("profiles = [{ id = '"+workID+"', credential = '"+credential+"' }, { id = '"+homeID+"', credential = '"+other+"' }]"))
	if err != nil {
		t.Fatal(err)
	}
	return cfg, path
}

// The home copy's old endpoint keeps reaching it after its profile is deleted,
// also once saved and read again, and never reaches the work sign-in.
func TestSplitEndpointSurvivesProfileDelete(t *testing.T) {
	cfg, path := split(t)
	home := cfg.Server("alpha-home")
	if _, err := cfg.RemoveProfile("home"); err != nil {
		t.Fatal(err)
	}
	if s, _ := cfg.Route("home-"+Suffix(homeID), "alpha-"+Suffix(serverID)); s != home {
		t.Fatalf("old home endpoint after delete: %+v", s)
	}
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	again, err := Read(path)
	if err != nil {
		t.Fatal(err)
	}
	if s, _ := again.Route("home-"+Suffix(homeID), "alpha-"+Suffix(serverID)); s == nil || s.ID != home.ID || s.Credential != home.Credential {
		t.Fatalf("old home endpoint after a save: %+v", s)
	}
}

// Moving the first copy into home never takes the home copy's old endpoint:
// the first copy gets a fresh id and keeps its sign-in and old endpoint.
func TestMoveKeepsAnotherServersAlias(t *testing.T) {
	cfg, path := split(t)
	first, home := cfg.Server("alpha"), cfg.Server("alpha-home")
	if _, err := cfg.ReplaceServer("alpha", &Server{URL: first.URL, Profile: "home"}); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	cfg, err := Read(path)
	if err != nil {
		t.Fatal(err)
	}
	if s, _ := cfg.Route("home-"+Suffix(homeID), "alpha-"+Suffix(serverID)); s == nil || s.ID != home.ID || s.Credential != home.Credential {
		t.Fatalf("home copy's old endpoint: %+v", s)
	}
	moved := cfg.Server("alpha")
	if moved.ID == serverID || moved.Credential != credential || moved.Profile != homeID {
		t.Fatalf("moved first copy: %+v", moved)
	}
	if s, _ := cfg.Route("work-"+Suffix(workID), "alpha-"+Suffix(serverID)); s != moved {
		t.Fatalf("old work endpoint: %+v", s)
	}
	if s, _ := cfg.Route("home-"+Suffix(homeID), "alpha-"+Suffix(moved.ID)); s != moved {
		t.Fatalf("new endpoint: %+v", s)
	}
}

// A server answers its current endpoint and every endpoint it moved from; any
// other profile on its server segment is not found.
func TestMoveThenOldEndpoints(t *testing.T) {
	cfg, path, err := load(t, alpha("profile = '"+workID+"'"))
	if err != nil {
		t.Fatal(err)
	}
	for _, to := range []string{"home", Fallback, "work"} {
		if _, err := cfg.ReplaceServer("alpha", &Server{URL: "https://example.com/mcp", Profile: to}); err != nil {
			t.Fatal(err)
		}
	}
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	if cfg, err = Read(path); err != nil {
		t.Fatal(err)
	}
	for _, pid := range []string{workID, homeID, defaultID} {
		if s, p := cfg.Route("any-"+Suffix(pid), "alpha-"+Suffix(serverID)); s == nil || p.ID != workID {
			t.Errorf("endpoint in %s: %+v", pid, s)
		}
	}
	if s, _ := cfg.Route("any-"+Suffix(otherID), "alpha-"+Suffix(serverID)); s != nil {
		t.Fatalf("a profile alpha never joined reached it: %+v", s)
	}
	if n := len(cfg.Server("alpha").Aliases); n != 2 {
		t.Fatalf("aliases: %+v", cfg.Server("alpha").Aliases)
	}
}

// A hand-edited alias that another endpoint already names is refused.
func TestSharedAliasRefused(t *testing.T) {
	body := alpha("profile = '"+workID+"'\naliases = [{ profile = '"+homeID+"', server = '"+otherID+"' }]") +
		"[[servers]]\nid = '" + otherID + "'\nname = 'beta'\nurl = 'https://example.com/mcp'\nprofile = '" + homeID + "'\n"
	if _, _, err := load(t, body); err == nil || !strings.Contains(err.Error(), "alias") {
		t.Fatalf("shared alias: %v", err)
	}
}
