package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDirServers(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	os.MkdirAll(filepath.Join(home, "skills", "review"), 0o755)
	os.WriteFile(filepath.Join(home, "skills", "review", "SKILL.md"), []byte("---\nname: review\ndescription: d\n---\n"), 0o644)
	os.MkdirAll(filepath.Join(home, "empty"), 0o755)
	path := filepath.Join(t.TempDir(), "config.toml")

	team := "[[servers]]\nid = '" + serverID + "'\nname = 'team'\n"
	os.WriteFile(path, []byte(fixture(team+"dir = \"~/skills\"\n")), 0o600)
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server("team").Skills == nil {
		t.Fatal("dir server has no skills snapshot")
	}
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	saved, _ := os.ReadFile(path)
	if !strings.Contains(string(saved), `dir = "~/skills"`) || strings.Contains(string(saved), "url") {
		t.Errorf("saved config = %s", saved)
	}

	for dir, want := range map[string]string{
		"~/missing": "folder ~/missing not found",
		"~/empty":   "no valid skill in ~/empty",
	} {
		os.WriteFile(path, []byte(fixture(team+"dir = \""+dir+"\"\n")), 0o600)
		cfg, err := Load(path)
		if err != nil {
			t.Fatal(err)
		}
		srv := cfg.Server("team")
		if srv.Skills != nil || srv.SkillsError != want {
			t.Errorf("%s: snapshot = %v, reason = %q, want %q", dir, srv.Skills, srv.SkillsError, want)
		}
		if err := cfg.Save(path); err != nil {
			t.Fatal(err)
		}
		cfg, err = Read(path)
		if err != nil || cfg.Server("team").SkillsError != "" {
			t.Fatalf("folder error was persisted: %v, %v", cfg, err)
		}
	}

	for body, want := range map[string]string{
		"dir = \"~/skills\"\nurl = \"https://example.com/mcp\"": "server team: set exactly one of url, dir or command",
		"": "server team: set exactly one of url, dir or command",
	} {
		os.WriteFile(path, []byte(fixture(team+body+"\n")), 0o600)
		_, err := Load(path)
		if err == nil || err.Error() != path+": "+want || strings.Contains(err.Error(), "\n") {
			t.Errorf("%q: Load = %v, want one line ending %q", body, err, want)
		}
	}
}

// A folder is written absolute and clean, under ~/ inside the home folder.
func TestCanonicalDir(t *testing.T) {
	home := filepath.Join(t.TempDir(), "me")
	os.MkdirAll(filepath.Join(home, "work"), 0o755)
	t.Setenv("HOME", home)
	t.Chdir(filepath.Join(home, "work"))
	for dir, want := range map[string]string{
		"~/skills":                  "~/skills",
		"~/skills/":                 "~/skills",
		"~":                         "~",
		home + "/skills":            "~/skills",
		home + "/a/../skills":       "~/skills",
		home:                        "~",
		"skills":                    "~/work/skills",
		"./skills":                  "~/work/skills",
		"../../outside":             filepath.Dir(home) + "/outside",
		"/opt/skills":               "/opt/skills",
		home + "2/skills":           home + "2/skills",
		filepath.Dir(home) + "/x/y": filepath.Dir(home) + "/x/y",
	} {
		if got, err := CanonicalDir(dir); err != nil || got != want {
			t.Errorf("CanonicalDir(%q) = %q, %v, want %q", dir, got, err, want)
		}
	}
}

// Server icons follow the profile icon rule when the file is read.
func TestServerIconRule(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	body := "[[servers]]\nid = '" + serverID + "'\nname = 'team'\nurl = 'https://example.com/mcp'\nicon = '" + strings.Repeat("x", 300) + "'\n"
	os.WriteFile(path, []byte(fixture(body)), 0o600)
	if _, err := Load(path); err == nil || err.Error() != path+": server team: icon must be at most 64 bytes of text without control characters" {
		t.Fatalf("Load = %v", err)
	}
}
