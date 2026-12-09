package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"uuid"
)

func TestProfileConfigContract(t *testing.T) {
	for _, body := range []string{
		"[servers.linear]\nurl = 'https://example.com/mcp'\nprofiles = ['work']\n",
		"[profiles.work.servers.linear]\nurl = 'https://example.com/mcp'\n",
		"[servers.linear]\nurl = 'https://example.com/mcp'\naccounts = ['work']\n",
		"[accounts.work.servers.linear]\nurl = 'https://example.com/mcp'\n",
		fixture("[[servers]]\nid = '" + serverID + "'\nname = 'linear'\nurl = 'https://example.com/mcp'\naccounts = ['work']\n"),
		// The default flag and descriptions are gone: profiles are name and icon.
		"[[profiles]]\nid = '" + defaultID + "'\nname = 'default'\ndefault = true\n",
		"[[profiles]]\nid = '" + defaultID + "'\nname = 'default'\ndescription = 'Day job'\n",
	} {
		path := filepath.Join(t.TempDir(), "config.toml")
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		_, err := Load(path)
		if err == nil || !strings.Contains(err.Error(), "[[profiles]]") || !strings.Contains(err.Error(), "[[servers]]") || strings.Contains(err.Error(), "\n") {
			t.Errorf("old config must name new shape in one line: %q: %v", body, err)
		}
	}
	for _, name := range []string{"api", "oauth", "assets", "skills", "v1"} {
		cfg := &Config{}
		if err := cfg.SetServer(name, name, "https://example.com/mcp"); err != nil {
			t.Errorf("valid name %q: %v", name, err)
		}
		s, p := cfg.Member(name, name)
		if endpoint := cfg.Endpoint(s, p); endpoint != "http://127.0.0.1:7777/v1/mcp/"+name+"-"+Suffix(p.ID)+"/"+name+"-"+Suffix(s.ID) {
			t.Errorf("endpoint = %s", endpoint)
		}
	}
}

func TestEntityValidation(t *testing.T) {
	linear := "[[servers]]\nid = '" + serverID + "'\nname = 'linear'\nurl = 'https://example.com/mcp'\n"
	joined := linear + "profiles = [{ id = '" + defaultID + "' }]\n"
	for body, want := range map[string]string{
		linear:          "join at least one profile",
		fixture(linear): "join at least one profile",
		fixture("[[profiles]]\nid = '01900000-0000-7000-8000-00000000c000'\nname = 'work'\n"):   "unique",
		fixture("[[profiles]]\nid = '01900000-0000-7000-9000-00000000a001'\nname = 'x'\n"):      "unique 12-hex suffix",
		fixture("[[profiles]]\nid = '01900000-0000-4000-8000-00000000c000'\nname = 'x'\n"):      "UUIDv7",
		fixture("[[profiles]]\nid = '01900000-0000-7000-8000-00000000C000'\nname = 'x'\n"):      "UUIDv7",
		fixture("[[profiles]]\nname = 'x'\n"):                                                   "UUIDv7",
		fixture(linear + "profiles = [{ id = 'work' }]\n"):                                      "unknown or duplicate profile id",
		fixture(linear + "profiles = [{ id = '" + workID + "' }, { id = '" + workID + "' }]\n"): "unknown or duplicate profile id",
		fixture(joined + joined): "name already used",
		fixture(joined + strings.Replace(joined, "'linear'", "'other'", 1)):                                "unique 12-hex suffix",
		fixture(joined + "[[servers]]\nid = '" + otherID + "'\nname = 'Bad'\nurl = 'https://x.example'\n"): "lowercase",
	} {
		path := filepath.Join(t.TempDir(), "config.toml")
		os.WriteFile(path, []byte(body), 0o600)
		if _, err := Load(path); err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "\n") {
			t.Errorf("%q: Load = %v, want one line containing %q", body, err, want)
		}
	}
	path := filepath.Join(t.TempDir(), "config.toml")
	os.WriteFile(path, []byte(fixture(linear+"profiles = [{ id = '"+defaultID+"' }]\n")), 0o600)
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if s := cfg.Server("linear"); s.Icon != "auto" {
		t.Fatalf("icon not defaulted: %+v", s)
	}
	if s, p := cfg.Route("anything-"+Suffix(defaultID), Suffix(serverID)); s == nil || p.ID != defaultID {
		t.Fatal("suffix route did not resolve")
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
	if err := cfg.SetServer("linear", "work", "https://example.com/mcp"); err != nil {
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

func TestProfileEntities(t *testing.T) {
	cfg := &Config{}
	if err := cfg.SetServer("linear", "work", "https://example.com/mcp"); err != nil {
		t.Fatal(err)
	}
	work := cfg.Profile("work")
	server := cfg.Server("linear")
	server.Profiles[0].Credential = strings.Repeat("a", 32)
	if _, err := cfg.SetProfile("work", Profile{Name: "office", Icon: "🏢"}); err != nil {
		t.Fatal(err)
	}
	if work.ID != cfg.Profile("office").ID || cfg.Profile("work") != nil || !strings.Contains(cfg.Endpoint(server, work), "/v1/mcp/office-"+Suffix(work.ID)+"/linear-") {
		t.Fatalf("rename changed identity: %+v", cfg.Profiles)
	}
	if err := cfg.SetServer("github", "office", "https://api.githubcopilot.com/mcp"); err != nil {
		t.Fatal(err)
	}
	if err := cfg.SetServer("github", "home", "https://api.githubcopilot.com/mcp"); err != nil {
		t.Fatal(err)
	}
	github := cfg.Server("github")
	removed, left, err := cfg.RemoveProfile("office")
	if err != nil || removed.ID != work.ID || len(left) != 2 || left[0] != server || left[1] != github {
		t.Fatalf("remove: %v %v", err, left)
	}
	// Deleting a profile never deletes a server: one only in office keeps its sign-in in the fallback.
	fallback := cfg.Profile(Fallback)
	if cfg.Server("linear") != server || len(server.Profiles) != 1 || server.Profiles[0] != (Membership{ID: fallback.ID, Credential: strings.Repeat("a", 32)}) {
		t.Fatalf("linear after remove: %+v", server.Profiles)
	}
	if len(github.Profiles) != 1 || github.Profiles[0].ID != cfg.Profile("home").ID {
		t.Fatalf("github after remove: %+v", github.Profiles)
	}
	if _, _, err := cfg.RemoveProfile("office"); err == nil {
		t.Fatal("removed a missing profile")
	}
	for _, ref := range []string{Fallback, fallback.ID} {
		if _, _, err := cfg.RemoveProfile(ref); err == nil || cfg.Profile(Fallback) != fallback {
			t.Fatalf("removed the fallback via %s: %v", ref, err)
		}
	}
	if _, err := cfg.SetProfile(Fallback, Profile{Name: "elsewhere"}); err == nil || cfg.Profile(Fallback) != fallback {
		t.Fatalf("renamed the fallback: %v", err)
	}
	if _, err := cfg.SetProfile(Fallback, Profile{Icon: "🏠"}); err != nil {
		t.Fatalf("fallback icon: %v", err)
	}
}

// A config without the fallback gets it on every read, with the same ID until it is saved.
func TestFallbackOnRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("[[profiles]]\nid = '"+defaultID+"'\nname = 'work'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	first, err := Read(path)
	if err != nil {
		t.Fatal(err)
	}
	second, err := Read(path)
	if err != nil {
		t.Fatal(err)
	}
	if first.Profile(Fallback) == nil || first.Profile(Fallback).ID != second.Profile(Fallback).ID || first.Profile("work") == nil {
		t.Fatalf("fallback: %+v then %+v", first.Profiles, second.Profiles)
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
	// Configs from before text icons: a colour or a built-in icon name.
	for _, old := range []string{"icon = \"rocket\"", "icon = \"🏢\"\ncolor = \"blue\""} {
		path := filepath.Join(t.TempDir(), "config.toml")
		if err := os.WriteFile(path, []byte("[[profiles]]\nid = '"+defaultID+"'\nname = 'work'\n"+old+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := Load(path)
		if err == nil || !strings.Contains(err.Error(), "[[profiles]] (id, name, icon = short text") || strings.Contains(err.Error(), "\n") {
			t.Errorf("Load %q: %v, want one line naming the new shape", old, err)
		}
	}
}
