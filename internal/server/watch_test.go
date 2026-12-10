package server

import (
	"bytes"
	"context"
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

// A server removed or moved to another origin by hand is signed out.
func TestWatchSignsOutWhatAnEditDrops(t *testing.T) {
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
			if !readStatus(t, s.Handler()).Servers[0].SignedIn {
				t.Fatal("setup: not signed in")
			}
			save(t, path, edit(string(must(os.ReadFile(path)))))
			reload(t, reloads)
			if s.statusData().ConfigError != "" || signedIn(t, path, workSrvID) {
				t.Fatal("the dropped sign-in is kept")
			}
		})
	}
}
