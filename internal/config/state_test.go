package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func readState(t *testing.T, path string) map[string]string {
	t.Helper()
	dir, err := StateDir(path)
	if err != nil {
		t.Fatal(err)
	}
	st, err := ReadState(dir)
	if err != nil {
		t.Fatal(err)
	}
	return st.Credentials
}

// A config file never names a sign-in; one that does is refused in one line.
func TestCredentialLinesRefused(t *testing.T) {
	for _, fields := range []string{
		"credential = '" + credential + "'",
	} {
		_, _, err := load(t, alpha(fields))
		if err == nil || strings.Contains(err.Error(), "\n") || !strings.Contains(err.Error(), "[[servers]]") {
			t.Errorf("%s: %v", fields, err)
		}
	}
}

// Signing in and out writes the state only: a hand-written config keeps its bytes.
func TestSignInLeavesConfigBytes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	body := "# my servers\n" + alpha("")
	os.WriteFile(path, []byte(body), 0o644)
	for _, id := range []string{credential, ""} {
		cfg, err := Read(path)
		if err != nil {
			t.Fatal(err)
		}
		cfg.Server("alpha").Credential = id
		if err := cfg.Save(path); err != nil {
			t.Fatal(err)
		}
		if raw, _ := os.ReadFile(path); string(raw) != body {
			t.Fatalf("config rewritten:\n%s", raw)
		}
		if got := readState(t, path); got[serverID] != id {
			t.Fatalf("state = %v, want %q", got, id)
		}
		if cfg, _ := Read(path); cfg.Server("alpha").Credential != id {
			t.Fatalf("read back %q, want %q", cfg.Server("alpha").Credential, id)
		}
	}
}

// A server the config file no longer has, after a hand edit or a pull, keeps
// no sign-in: the next save drops it from this state.
func TestDroppedServerIsPruned(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	os.WriteFile(path, []byte(alpha("")), 0o600)
	cfg, _ := Read(path)
	cfg.Server("alpha").Credential = credential
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(path, []byte(fixture("")), 0o600)
	cfg, err := Read(path)
	if err != nil || len(cfg.Servers) != 0 {
		t.Fatalf("read = %v, %v", cfg, err)
	}
	if got := readState(t, path); got[serverID] != credential {
		t.Fatalf("reading pruned the state: %v", got)
	}
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	if got := readState(t, path); len(got) != 0 {
		t.Fatalf("state = %v", got)
	}
}

// The state of a folder server is ignored rather than refusing the config.
func TestStateOfFolderServerIgnored(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	os.WriteFile(path, []byte(fixture("[[servers]]\nid = '"+serverID+"'\nname = 'team'\ndir = '/tmp'\n")), 0o600)
	dir, _ := StateDir(path)
	(&State{Credentials: map[string]string{serverID: credential}}).save(dir)
	cfg, err := Read(path)
	if err != nil || cfg.Server("team").Credential != "" {
		t.Fatalf("read = %v", err)
	}
}

func TestBrokenStateNamesTheFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	dir, _ := StateDir(path)
	os.MkdirAll(dir, 0o700)
	for _, body := range []string{"{", `{"credentials":{"x":"work/alpha"}}`} {
		os.WriteFile(filepath.Join(dir, "state.json"), []byte(body), 0o600)
		if _, err := Read(path); err == nil || !strings.Contains(err.Error(), "state.json") {
			t.Errorf("%s: %v", body, err)
		}
	}
}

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
		if got, err := StateDir(tt.config); err != nil || got != tt.want {
			t.Errorf("%+v: %q, %v", tt, got, err)
		}
	}
	t.Setenv("XDG_CONFIG_HOME", "/x")
	t.Setenv("COATCHECK_CONFIG", "")
	if got, _ := Path(); got != "/x/coatcheck/config.toml" {
		t.Errorf("Path = %q", got)
	}
}

func TestStateFileShape(t *testing.T) {
	dir := t.TempDir()
	(&State{Credentials: map[string]string{serverID: credential}}).save(dir)
	raw, _ := os.ReadFile(filepath.Join(dir, "state.json"))
	var shape map[string]map[string]string
	if json.Unmarshal(raw, &shape) != nil || shape["credentials"][serverID] != credential || !strings.HasSuffix(string(raw), "}\n") {
		t.Fatalf("state.json = %s", raw)
	}
	if info, _ := os.Stat(filepath.Join(dir, "state.json")); info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v", info.Mode())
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
