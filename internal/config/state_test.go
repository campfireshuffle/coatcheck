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
	os.WriteFile(target, []byte(alpha("")), 0o640)
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	cfg, _ := Read(path)
	if err := cfg.SetServer("beta", "home", "https://example.com/beta"); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	first, _ := os.ReadFile(target)
	cfg, _ = Read(path)
	if err := cfg.SetServer("gamma", "", "https://example.com/gamma"); err != nil {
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
	if err := cfg.SetServer("beta", "", "https://example.com/beta"); err != nil {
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
