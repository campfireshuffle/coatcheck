package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"uuid"
)

// Any other shape, including the one with a profile per server, is refused
// in one line that names this one.
func TestOtherShapesNameTheShape(t *testing.T) {
	linear := "[[servers]]\nid = '" + serverID + "'\nname = 'linear'\nurl = 'https://example.com/mcp'\n"
	for _, body := range []string{
		"[servers.linear]\nurl = 'https://example.com/mcp'\nprofiles = ['work']\n",
		"[profiles.work.servers.linear]\nurl = 'https://example.com/mcp'\n",
		"[accounts.work.servers.linear]\nurl = 'https://example.com/mcp'\n",
		fixture(linear + "profile = '" + workID + "'\n"),
		fixture(linear + "profiles = [{ id = '" + workID + "' }]\n"),
		fixture(linear + "aliases = [{ profile = '" + workID + "', server = '" + otherID + "' }]\n"),
		fixture(linear + "credential = '0123456789abcdef0123456789abcdef'\n"),
		"[[profiles]]\nid = '" + workID + "'\nname = 'work'\ncolor = 'blue'\n",
		"[[profiles]]\nid = '" + workID + "'\nname = 'work'\nservers = '" + serverID + "'\n",
	} {
		_, _, err := load(t, body)
		if err == nil || !strings.Contains(err.Error(), "[[profiles]]") || !strings.Contains(err.Error(), "[[servers]]") || strings.Contains(err.Error(), "\n") {
			t.Errorf("%q: %v, want one line naming the shape", body, err)
		}
	}
	if _, _, err := load(t, "listen = "); err == nil || strings.Contains(err.Error(), "[[servers]]") {
		t.Errorf("a syntax error reads as a shape error: %v", err)
	}
}

// The switch that turned the admin MCP off is gone; its key names the fix.
func TestAdminKeyNamesTheFix(t *testing.T) {
	for _, body := range []string{"admin = true\n", "admin = false\n"} {
		_, _, err := load(t, body)
		if err == nil || !strings.HasSuffix(err.Error(), ": remove admin: the admin MCP is always on") {
			t.Errorf("%q: %v", body, err)
		}
	}
}

// The endpoint names the server alone, so profiles never change it.
func TestEndpointIsTheServers(t *testing.T) {
	cfg := &Config{}
	for _, name := range []string{"api", "oauth", "assets", "skills", "v1"} {
		if err := setServer(cfg, name, name, "https://example.com/mcp"); err != nil {
			t.Fatalf("valid name %q: %v", name, err)
		}
		s := cfg.Server(name)
		want := "http://127.0.0.1:7777/v1/mcp/" + name + "-" + Suffix(s.ID)
		if endpoint := cfg.Endpoint(s); endpoint != want {
			t.Fatalf("endpoint = %s, want %s", endpoint, want)
		}
		if _, err := cfg.SetProfile(name, Profile{Name: name + "-x"}); err != nil {
			t.Fatal(err)
		}
		if _, err := cfg.ReplaceServer(name, &Server{URL: s.URL}, []string{"api-x"}); err != nil {
			t.Fatal(err)
		}
		if cfg.Endpoint(s) != want {
			t.Fatalf("profiles changed the endpoint: %s", cfg.Endpoint(s))
		}
	}
}

// Only the suffix routes: any name, or none, before it.
func TestRoute(t *testing.T) {
	_, _, err := load(t, fixture("[[servers]]\nid = '"+serverID+"'\nname = 'linear'\nurl = 'https://example.com/mcp'\n"))
	if err != nil {
		t.Fatal(err)
	}
	cfg, _, _ := load(t, fixture("[[servers]]\nid = '"+serverID+"'\nname = 'linear'\nurl = 'https://example.com/mcp'\n"))
	for segment, ok := range map[string]bool{
		"linear-" + Suffix(serverID):  true,
		"renamed-" + Suffix(serverID): true,
		Suffix(serverID):              true,
		"linear" + Suffix(serverID):   false,
		"linear-" + Suffix(otherID):   false,
		"linear-" + Suffix(workID):    false,
		"linear":                      false,
	} {
		if got := cfg.Route(segment); (got != nil) != ok || got != nil && got.ID != serverID {
			t.Errorf("Route(%q) = %v, want found=%v", segment, got, ok)
		}
	}
}

// A profile lists existing servers by ID, each once.
func TestLinkValidation(t *testing.T) {
	linear := "[[servers]]\nid = '" + serverID + "'\nname = 'linear'\nurl = 'https://example.com/mcp'\n"
	tagged := func(ids string) string {
		return linear + "[[profiles]]\nid = '" + workID + "'\nname = 'work'\nservers = [" + ids + "]\n"
	}
	for body, want := range map[string]string{
		tagged("'" + otherID + "'"):                      "profile work: servers must list server ids",
		tagged("'linear'"):                               "profile work: servers must list server ids",
		tagged("'" + serverID + "', '" + serverID + "'"): "profile work: servers must list server ids",
		fixture("[[profiles]]\nid = '01900000-0000-7000-8000-00000000c000'\nname = 'work'\n"): "profile names: work is already used",
		fixture("[[profiles]]\nid = '01900000-0000-7000-9000-00000000a001'\nname = 'x'\n"):    "unique 12-hex suffix",
		fixture("[[profiles]]\nid = '01900000-0000-4000-8000-00000000c000'\nname = 'x'\n"):    "UUIDv7",
		fixture("[[profiles]]\nname = 'x'\n"):                                                 "profile x: id is missing",
		fixture(linear + linear):                                                              "server names: linear is already used",
		fixture(linear + strings.Replace(linear, "'linear'", "'other'", 1)):                   ": other: id must end in a unique 12-hex suffix",
		fixture("[[servers]]\nname = 'linear'\nurl = 'https://example.com/mcp'\n"):            ": linear: id is missing",
		fixture(strings.Replace(linear, serverID, "01900000-0000-4000-8000-00000000b000", 1)): ": linear: id must be a lowercase UUIDv7",
	} {
		if _, _, err := load(t, body); err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "\n") {
			t.Errorf("%q: Load = %v, want one line containing %q", body, err, want)
		}
	}
	cfg, _, err := load(t, tagged("'"+serverID+"'"))
	if err != nil {
		t.Fatal(err)
	}
	if s := cfg.Server("linear"); s.Icon != "auto" || !slices.Equal(cfg.ProfilesOf(s), []string{workID}) {
		t.Fatalf("server: %+v in %v", s, cfg.ProfilesOf(s))
	}
}

func TestNewIDsRerollSuffixClashes(t *testing.T) {
	taken := uuid.MustParse("01900000-0000-7000-8000-00000000a001")
	fresh := uuid.MustParse("01900000-0000-7000-8000-00000000f00d")
	calls := 0
	newUUID = func() uuid.UUID {
		calls++
		if calls < 4 {
			return taken // clashes with work, then with itself
		}
		return fresh
	}
	t.Cleanup(func() { newUUID = uuid.NewV7 })
	cfg := &Config{}
	if _, err := cfg.SetProfile("work", Profile{}); err != nil || cfg.Profile("work").ID != taken.String() {
		t.Fatalf("first id: %v %+v", err, cfg.Profiles)
	}
	if err := setServer(cfg, "linear", "work", "https://example.com/mcp"); err != nil {
		t.Fatal(err)
	}
	if id := cfg.Server("linear").ID; id != fresh.String() || calls != 4 {
		t.Fatalf("clash not re-rolled: %s after %d draws", id, calls)
	}
	for _, id := range []string{cfg.Profile("work").ID, cfg.Server("linear").ID} {
		if parsed, err := uuid.Parse(id); err != nil || id[14] != '7' || parsed.String() != id {
			t.Fatalf("not a UUIDv7: %s", id)
		}
	}
}

// Profiles are tags: a server is in any number of them, renaming or deleting
// one never touches a server, and deleting a server takes it out of all.
func TestProfilesAreTags(t *testing.T) {
	cfg := &Config{}
	if err := setServer(cfg, "linear", "work", "https://example.com/mcp"); err != nil {
		t.Fatal(err)
	}
	if err := setServer(cfg, "beta", "home", "https://example.org/mcp"); err != nil {
		t.Fatal(err)
	}
	work, home := cfg.Profile("work"), cfg.Profile("home")
	linear, beta := cfg.Server("linear"), cfg.Server("beta")
	endpoint := cfg.Endpoint(linear)
	if _, err := cfg.ReplaceServer("linear", &Server{URL: linear.URL}, []string{"work", home.ID}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(cfg.ProfilesOf(linear), []string{work.ID, home.ID}) || !slices.Equal(home.Servers, []string{beta.ID, linear.ID}) {
		t.Fatalf("tags: %v, home %v", cfg.ProfilesOf(linear), home.Servers)
	}
	if _, err := cfg.ReplaceServer("linear", &Server{URL: linear.URL, Icon: "🔷"}, nil); err != nil || len(cfg.ProfilesOf(linear)) != 2 {
		t.Fatalf("nil profiles dropped tags: %v %v", err, cfg.ProfilesOf(linear))
	}
	if _, err := cfg.ReplaceServer("linear", &Server{URL: linear.URL}, []string{"nope"}); err == nil || len(cfg.ProfilesOf(linear)) != 2 {
		t.Fatalf("unknown profile: %v %v", err, cfg.ProfilesOf(linear))
	}
	if _, err := cfg.SetProfile("work", Profile{Name: "office", Icon: "🏢"}); err != nil || work.ID != cfg.Profile("office").ID || cfg.Endpoint(linear) != endpoint {
		t.Fatalf("rename: %v %+v", err, cfg.Profiles)
	}
	if _, err := cfg.RemoveProfile("office"); err != nil || cfg.Server("linear") != linear || !slices.Equal(cfg.ProfilesOf(linear), []string{home.ID}) {
		t.Fatalf("remove profile: %v %+v", err, linear)
	}
	if _, err := cfg.RemoveProfile("office"); err == nil {
		t.Fatal("removed a missing profile")
	}
	if _, err := cfg.ReplaceServer("linear", &Server{URL: linear.URL}, []string{}); err != nil || len(cfg.ProfilesOf(linear)) != 0 || !slices.Equal(home.Servers, []string{beta.ID}) {
		t.Fatalf("no profiles: %v %v", err, home.Servers)
	}
	if err := cfg.RemoveServer("beta"); err != nil || len(home.Servers) != 0 || cfg.Server("beta") != nil {
		t.Fatalf("remove server: %v %v", err, home.Servers)
	}
}

// A save writes the profiles' server lists in place, so a dotfiles repo sees one line per change.
func TestLinksRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	cfg := &Config{}
	for _, name := range []string{"alpha", "beta"} {
		if err := setServer(cfg, name, "work", "https://example.com/"+name); err != nil {
			t.Fatal(err)
		}
	}
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	want := `servers = ["` + cfg.Server("alpha").ID + `", "` + cfg.Server("beta").ID + `"]`
	if !strings.Contains(string(raw), want) {
		t.Fatalf("file:\n%s\nwant %s", raw, want)
	}
	got, err := Read(path)
	if err != nil || !slices.Equal(got.Profile("work").Servers, cfg.Profile("work").Servers) {
		t.Fatalf("read back: %v %+v", err, got.Profile("work"))
	}
}

func TestProfileIcons(t *testing.T) {
	cfg := &Config{}
	if _, err := cfg.SetProfile("work", Profile{}); err != nil || cfg.Profile("work").Icon != "•" {
		t.Fatalf("default icon: %+v %v", cfg.Profile("work"), err)
	}
	for icon, ok := range map[string]bool{
		"🏢": true, "👩🏽‍💻": true, "👨‍👩‍👧‍👦": true, "🇫🇷": true, "🏴󠁧󠁢󠁳󠁣󠁴󠁿": true, "1️⃣": true, "AB": true, "דף": true, "e\u0301": true, "\u200b": true,
		"👩🏻‍❤️‍💋‍👨🏼": true, "🧑🏻‍❤️‍💋‍🧑🏼": true, "👩🏿‍❤️‍💋‍👩🏿": true, "👨🏿‍❤️‍👨🏻": true,
		"constructor": true, "12345678": true, strings.Repeat("x", 32): true, strings.Repeat("x", 33): true, strings.Repeat("x", 64): true,
		strings.Repeat("x", 65): false, "a\nb": false, "a\rb": false, "\t": false, "\x00": false, "\u0085": false, "a\u2028b": false, "\u2029": false,
	} {
		_, err := cfg.SetProfile("work", Profile{Icon: icon})
		if (err == nil) != ok {
			t.Errorf("icon %q: accepted=%v, want %v (%v)", icon, err == nil, ok, err)
		}
		if err != nil && !strings.Contains(err.Error(), "profile work: icon") {
			t.Errorf("icon %q: error %q does not name the icon", icon, err)
		}
	}
}
