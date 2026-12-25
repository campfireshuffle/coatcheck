package server

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/zalando/go-keyring"
)

// watched serves the config at path and applies its edits, signalling each reload.
func watched(t *testing.T, path string) (*Server, <-chan struct{}) {
	t.Helper()
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	s := New(path, cfg, nil)
	reloads := make(chan struct{}, 16)
	s.reloaded = func() { reloads <- struct{}{} }
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	if err := s.Watch(ctx); err != nil {
		t.Fatal(err)
	}
	return s, reloads
}

// save replaces path the way editors and git do: a new file renamed over it.
func save(t *testing.T, path, body string) {
	t.Helper()
	tmp := filepath.Join(filepath.Dir(path), ".edit")
	if err := os.WriteFile(tmp, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
}

func reload(t *testing.T, reloads <-chan struct{}) {
	t.Helper()
	select {
	case <-reloads:
	case <-time.After(5 * time.Second):
		t.Fatal("the edit was never applied")
	}
}

const byHand = "\n[[servers]]\nid = '01900000-0000-7000-8000-0000000000e1'\nname = 'by-hand'\nurl = 'https://example.org/mcp'\n"

// Edits saved by renaming a new file over the config apply, every time,
// also through a symlink into another folder.
func TestWatchAppliesEdits(t *testing.T) {
	keyring.MockInit()
	_, target := credentialConfig(t, "https://example.com/mcp")
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	original := string(must(os.ReadFile(target)))
	s, reloads := watched(t, path)
	for i, body := range []string{original + byHand, original, original + byHand} {
		save(t, target, body)
		reload(t, reloads)
		if got := s.config().Server("by-hand") != nil; got != (i%2 == 0) {
			t.Fatalf("save %d: by-hand present = %v", i, got)
		}
	}
}

// A file put back right after a CoatCheck change applies, though it holds
// what the watcher last applied, and even when it is the very same file.
func TestWatchSeesAFilePutBack(t *testing.T) {
	for how, putBack := range map[string]func(path, kept string) error{
		"in place":  func(path, kept string) error { return os.WriteFile(path, must(os.ReadFile(kept)), 0o600) },
		"same file": func(path, kept string) error { return os.Rename(kept, path) },
	} {
		t.Run(how, func(t *testing.T) {
			keyring.MockInit()
			_, path := credentialConfig(t, "https://example.com/mcp")
			kept := path + ".kept"
			if err := os.Link(path, kept); err != nil {
				t.Fatal(err)
			}
			s, reloads := watched(t, path)
			mustTool(t, s.Handler(), "remove_server", `{"server":"work"}`)
			if err := putBack(path, kept); err != nil {
				t.Fatal(err)
			}
			for s.config().Server("work") == nil { // a poll may also have seen the removal
				reload(t, reloads)
			}
		})
	}
}

// An edit that does not load keeps the running config; why shows in the
// status and is logged once, until a good edit applies.
func TestWatchKeepsConfigOnBadEdit(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	keyring.MockInit()
	_, path := credentialConfig(t, "https://example.com/mcp")
	original := string(must(os.ReadFile(path)))
	s, reloads := watched(t, path)
	for range 2 {
		save(t, path, original+"\n[[servers]]\nname = 'Bad'\n")
		reload(t, reloads)
	}
	if s.config().Server("work") == nil || s.statusData().ConfigError == "" {
		t.Fatalf("bad edit: running %v, error %q", s.config().Servers, s.statusData().ConfigError)
	}
	if n := strings.Count(logs.String(), "config not applied"); n != 1 {
		t.Fatalf("logged %d times:\n%s", n, logs.String())
	}
	save(t, path, original+byHand)
	reload(t, reloads)
	if s.config().Server("by-hand") == nil || s.statusData().ConfigError != "" {
		t.Fatalf("good edit: error %q", s.statusData().ConfigError)
	}
}

// A server removed or moved to another origin by hand is no longer signed
// in, but its file is kept: undoing the edit brings the sign-in back.
func TestWatchKeepsWhatAnEditDrops(t *testing.T) {
	for name, edit := range map[string]func(string) string{
		"removed": func(string) string { return "[[profiles]]\nid = '" + xID + "'\nname = 'x'\n" },
		"moved": func(body string) string {
			return strings.Replace(body, "https://example.com/mcp", "https://other.example/mcp", 1)
		},
	} {
		t.Run(name, func(t *testing.T) {
			keyring.MockInit()
			_, path := credentialConfig(t, "https://example.com/mcp")
			credentialSession(t, path, "https://example.com", "", time.Now().Add(time.Hour))
			s, reloads := watched(t, path)
			signedInNow := func() bool {
				servers := readStatus(t, s.Handler()).Servers
				return len(servers) == 1 && servers[0].SignedIn
			}
			if !signedInNow() {
				t.Fatal("setup: not signed in")
			}
			original := string(must(os.ReadFile(path)))
			save(t, path, edit(original))
			reload(t, reloads)
			if s.statusData().ConfigError != "" || signedInNow() || !signedIn(t, path, workSrvID) {
				t.Fatal("edit: still signed in, or the file is gone")
			}
			save(t, path, original)
			reload(t, reloads)
			if !signedInNow() {
				t.Fatal("undo: the sign-in did not come back")
			}
		})
	}
}

// A config file that goes away while the daemon runs, directly or through its
// symlink, keeps the running config and the sign-in; why shows in the status.
// When the file comes back, so does the server, still signed in.
func TestWatchKeepsConfigWhenTheFileGoes(t *testing.T) {
	for _, link := range []bool{false, true} {
		t.Run(map[bool]string{false: "file", true: "symlink"}[link], func(t *testing.T) {
			keyring.MockInit()
			_, target := credentialConfig(t, "https://example.com/mcp")
			path := target
			if link {
				path = filepath.Join(t.TempDir(), "config.toml")
				if err := os.Symlink(target, path); err != nil {
					t.Fatal(err)
				}
			}
			credentialSession(t, path, "https://example.com", "", time.Now().Add(time.Hour))
			s, reloads := watched(t, path)
			if err := os.Rename(target, target+".bak"); err != nil {
				t.Fatal(err)
			}
			reload(t, reloads)
			if s.config().Server("work") == nil || s.statusData().ConfigError != "config.toml is missing; restore it first" || !signedIn(t, path, workSrvID) {
				t.Fatalf("gone: running %v, error %q", s.config().Servers, s.statusData().ConfigError)
			}
			if err := os.Rename(target+".bak", target); err != nil {
				t.Fatal(err)
			}
			reload(t, reloads)
			if s.statusData().ConfigError != "" || !readStatus(t, s.Handler()).Servers[0].SignedIn {
				t.Fatalf("back: error %q, not signed in", s.statusData().ConfigError)
			}
		})
	}
}

// While the file is missing, a symlink to nothing or invalid, a change is
// refused and nothing is written: the running config, the file or link and
// the sign-in all stay.
func TestChangeRefusedWithoutAConfig(t *testing.T) {
	for name, tc := range map[string]struct {
		link bool
		edit func(target string)
		want string
	}{
		"missing":  {edit: func(target string) { os.Rename(target, target+".bak") }, want: "config.toml is missing; restore it first"},
		"dangling": {link: true, edit: func(target string) { os.Rename(target, target+".bak") }, want: "config.toml is missing; restore it first"},
		"invalid":  {edit: func(target string) { save(t, target, "[[servers]]\nname = 'Bad'\n") }, want: "config.toml"},
	} {
		t.Run(name, func(t *testing.T) {
			keyring.MockInit()
			_, target := credentialConfig(t, "https://example.com/mcp")
			path := target
			if tc.link {
				path = filepath.Join(t.TempDir(), "config.toml")
				if err := os.Symlink(target, path); err != nil {
					t.Fatal(err)
				}
			}
			credentialSession(t, path, "https://example.com", "", time.Now().Add(time.Hour))
			s, reloads := watched(t, path)
			tc.edit(target)
			reload(t, reloads)
			before, _ := os.ReadFile(target)
			_, err := callTool(s.Handler(), "set_server", `{"name":"other","url":"https://example.org/mcp"}`)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("change: %v, want %q", err, tc.want)
			}
			after, _ := os.ReadFile(target)
			info, lerr := os.Lstat(path)
			if s.config().Server("work") == nil || s.config().Server("other") != nil || !signedIn(t, path, workSrvID) ||
				string(after) != string(before) || (lerr == nil) != (name != "missing") || tc.link && info.Mode()&os.ModeSymlink == 0 {
				t.Fatalf("written: running %v, file %q, lstat %v", s.config().Servers, after, lerr)
			}
		})
	}
}

// servers writes a config with one server per name.
func servers(t *testing.T, path string, names ...string) {
	t.Helper()
	var body strings.Builder
	for i, name := range names {
		fmt.Fprintf(&body, "[[servers]]\nid = '01900000-0000-7000-8000-%012x'\nname = '%s'\nurl = 'https://example.com/%s'\n", i+1, name, name)
	}
	if err := os.WriteFile(path, []byte(body.String()), 0o600); err != nil {
		t.Fatal(err)
	}
}

func names(s *Server) string {
	var out []string
	for _, srv := range s.config().Servers {
		out = append(out, srv.Name)
	}
	return strings.Join(out, ",")
}

// link points path at target, replacing what is there.
func link(t *testing.T, how, target, path string) {
	t.Helper()
	switch how {
	case "ln -sfn": // remove the link and make a new one under the same name
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
	case "rename": // a new link renamed over the old one, as mv -h does
		tmp := filepath.Join(filepath.Dir(path), ".link")
		if err := os.Symlink(target, tmp); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(tmp, path); err != nil {
			t.Fatal(err)
		}
	}
}

// Pointing the config link, or any link in a chain, at another file applies
// that file, and so do later edits of it in place; edits of the old file don't.
func TestWatchFollowsARetargetedLink(t *testing.T) {
	for _, how := range []string{"ln -sfn", "rename"} {
		for _, middle := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s middle=%v", how, middle), func(t *testing.T) {
				keyring.MockInit()
				root := t.TempDir()
				for _, dir := range []string{"c", "x", "y"} {
					if err := os.Mkdir(filepath.Join(root, dir), 0o700); err != nil {
						t.Fatal(err)
					}
				}
				one, two := filepath.Join(root, "y", "one.toml"), filepath.Join(root, "y", "two.toml")
				servers(t, one, "a")
				servers(t, two, "a", "c")
				path, retarget := filepath.Join(root, "c", "config.toml"), filepath.Join(root, "c", "config.toml")
				if middle {
					retarget = filepath.Join(root, "x", "l2")
				}
				if err := os.Symlink(one, retarget); err != nil {
					t.Fatal(err)
				}
				if middle {
					if err := os.Symlink(retarget, path); err != nil {
						t.Fatal(err)
					}
				}
				s, reloads := watched(t, path)
				link(t, how, two, retarget)
				reload(t, reloads)
				if got := names(s); got != "a,c" {
					t.Fatalf("retargeted: %s", got)
				}
				servers(t, one, "z")
				servers(t, two, "a", "c", "h")
				reload(t, reloads)
				if got := names(s); got != "a,c,h" {
					t.Fatalf("edited in place: %s", got)
				}
			})
		}
	}
}

// A listen address edited by hand keeps the running listener; status and the
// log say a restart applies it, until the file is back to the running one.
func TestWatchListenNeedsARestart(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	keyring.MockInit()
	_, path := credentialConfig(t, "https://example.com/mcp")
	original := string(must(os.ReadFile(path)))
	s, reloads := watched(t, path)
	save(t, path, "listen = '127.0.0.1:7778'\n"+original)
	reload(t, reloads)
	if got := s.statusData(); got.Restart != "127.0.0.1:7778" || got.Listen != config.DefaultListen {
		t.Fatalf("edited: %+v", got)
	}
	if !strings.Contains(logs.String(), "restart to apply") {
		t.Fatalf("not logged:\n%s", logs.String())
	}
	save(t, path, original)
	reload(t, reloads)
	if got := s.statusData().Restart; got != "" {
		t.Fatalf("back: %q", got)
	}
}

// A relative link in a linked folder points from the folder's real place, as
// the kernel resolves it, so edits of its target apply, in place and by rename.
func TestWatchFollowsARelativeLinkInALinkedFolder(t *testing.T) {
	keyring.MockInit()
	root := t.TempDir()
	real := filepath.Join(root, "dotfiles", "a", "b")
	if err := os.MkdirAll(real, 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(root, "dotfiles", "a", "t.toml")
	servers(t, target, "a")
	if err := os.Symlink(filepath.Join("..", "t.toml"), filepath.Join(real, "config.toml")); err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(root, "conf")
	if err := os.Symlink(real, folder); err != nil {
		t.Fatal(err)
	}
	s, reloads := watched(t, filepath.Join(folder, "config.toml"))
	servers(t, target, "a", "b")
	reload(t, reloads)
	if got := names(s); got != "a,b" {
		t.Fatalf("edited in place: %s", got)
	}
	save(t, target, "[[servers]]\nid = '01900000-0000-7000-8000-000000000003'\nname = 'c'\nurl = 'https://example.com/c'\n")
	reload(t, reloads)
	if got := names(s); got != "c" {
		t.Fatalf("saved by rename: %s", got)
	}
}
