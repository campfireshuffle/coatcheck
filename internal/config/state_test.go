package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestStateDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("COATCHECK_STATE", "")
	standard := filepath.Join(home, ".config", "coatcheck", "config.toml")
	for _, tt := range []struct{ config, xdgConfig, xdgState, override, want string }{
		{config: standard, want: filepath.Join(home, ".local", "state", "coatcheck")},
		{config: standard, xdgState: "/state", want: "/state/coatcheck"},
		{config: standard, xdgState: "relative", want: filepath.Join(home, ".local", "state", "coatcheck")},
		{config: "/x/config.toml", xdgConfig: "/x", xdgState: "/state", want: "/state/coatcheck"},
		{config: "/tmp/try/config.toml", want: "/tmp/try/state"},
		{config: "/tmp/try/config.toml", override: "/elsewhere", want: "/elsewhere"},
	} {
		if tt.xdgConfig != "" {
			tt.config = filepath.Join(tt.xdgConfig, "coatcheck", "config.toml")
		}
		t.Setenv("XDG_CONFIG_HOME", tt.xdgConfig)
		t.Setenv("XDG_STATE_HOME", tt.xdgState)
		t.Setenv("COATCHECK_STATE", tt.override)
		if got := StateDir(tt.config); got != tt.want {
			t.Errorf("%+v: %q", tt, got)
		}
	}
	t.Setenv("XDG_CONFIG_HOME", "/x")
	t.Setenv("COATCHECK_CONFIG", "")
	if got, _ := Path(); got != "/x/coatcheck/config.toml" {
		t.Errorf("Path = %q", got)
	}
}

// A dotfiles repo sees only what changed: the same declarations give the same
// bytes, an added server only adds lines, and a symlinked file stays a symlink
// with its mode.
func TestConfigWrites(t *testing.T) {
	repo := t.TempDir()
	target := filepath.Join(repo, "coatcheck.toml")
	os.WriteFile(target, []byte(team(exampleURL)), 0o640)
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	cfg, _ := Read(path)
	if err := setServer(cfg, "beta", "home", "https://example.com/beta"); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	first, _ := os.ReadFile(target)
	cfg, _ = Read(path)
	if err := setServer(cfg, "gamma", "", "https://example.com/gamma"); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	second, _ := os.ReadFile(target)
	if !onlyAdds(string(first), string(second)) || !strings.Contains(string(second), `name = "gamma"`) {
		t.Fatalf("adding a server changed other lines:\n%s\n---\n%s", first, second)
	}
	if info, err := os.Lstat(path); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("symlink replaced: %v", err)
	}
	if info, _ := os.Stat(target); info.Mode().Perm() != 0o640 {
		t.Errorf("mode = %v", info.Mode())
	}
	if again, _ := Read(path); again.Save(path) != nil {
		t.Fatal("save")
	}
	if third, _ := os.ReadFile(target); string(third) != string(second) {
		t.Fatalf("saving the same config changed it:\n%s", third)
	}
}

// A save through a symlink whose target is gone is refused: the link stays
// and nothing is written on either side of it.
func TestSaveKeepsADanglingSymlink(t *testing.T) {
	target := filepath.Join(t.TempDir(), "coatcheck.toml")
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{Listen: DefaultListen}
	if err := setServer(cfg, "beta", "", "https://example.com/beta"); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Save(path); err == nil {
		t.Fatal("saved through a dangling symlink")
	}
	if info, err := os.Lstat(path); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("symlink replaced: %v", err)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("target written: %v", err)
	}
}

// onlyAdds reports whether after is before with lines inserted.
func onlyAdds(before, after string) bool {
	rest := strings.Split(after, "\n")
	for _, line := range strings.Split(before, "\n") {
		at := slices.Index(rest, line)
		if at < 0 {
			return false
		}
		rest = rest[at+1:]
	}
	return true
}

// A save writes what the file declares and nothing more: no defaults.
func TestSaveWritesNoDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	declared := "[[servers]]\n  id = \"01a25ff8-5c2e-75ef-89e8-6cc2e9327217\"\n  name = \"up\"\n  url = \"https://example.com/mcp\"\n"
	os.WriteFile(path, []byte(declared), 0o600)
	cfg, err := Read(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.SetProfile("work", Profile{}); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	saved, _ := os.ReadFile(path)
	for _, value := range []string{"listen", "icon", "servers = []"} {
		if strings.Contains(string(saved), value) {
			t.Errorf("wrote a default %s:\n%s", value, saved)
		}
	}
	if !onlyAdds(declared, string(saved)) {
		t.Errorf("changed what was declared:\n%s", saved)
	}
}

// A save that fails names the config file, not a temporary one.
func TestSaveErrorNamesTheFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	os.WriteFile(path, nil, 0o600)
	os.Chmod(dir, 0o555)
	t.Cleanup(func() { os.Chmod(dir, 0o755) })
	cfg := &Config{}
	setServer(cfg, "up", "", "https://example.com/mcp")
	err := cfg.Save(path)
	if err == nil || !strings.Contains(err.Error(), path+":") || strings.Contains(err.Error(), ".config.toml-") {
		t.Fatalf("Save = %v", err)
	}
}
