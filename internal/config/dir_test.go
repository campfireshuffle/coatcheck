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
	os.WriteFile(path, []byte(fixture(team+"dir = \"~/skills\"\nprofiles = [{ id = \""+workID+"\" }]\n")), 0o600)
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
		os.WriteFile(path, []byte(fixture(team+"dir = \""+dir+"\"\nprofiles = [{ id = \""+workID+"\" }]\n")), 0o600)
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
		"dir = \"~/skills\"\nurl = \"https://example.com/mcp\"": "server team: set exactly one of url or dir",
		"":                                  "server team: set exactly one of url or dir",
		"dir = \"~/skills\"\nprofiles = []": "server team: join at least one profile",
	} {
		if !strings.Contains(body, "profiles") {
			body += "\nprofiles = [{ id = \"" + workID + "\" }]"
		}
		os.WriteFile(path, []byte(fixture(team+body+"\n")), 0o600)
		_, err := Load(path)
		if err == nil || err.Error() != path+": "+want || strings.Contains(err.Error(), "\n") {
			t.Errorf("%q: Load = %v, want one line ending %q", body, err, want)
		}
	}
}
