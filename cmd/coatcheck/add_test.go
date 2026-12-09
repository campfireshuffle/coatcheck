package main

import (
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/server"
	"github.com/campfireshuffle/coatcheck/internal/vault"
	"github.com/zalando/go-keyring"
)

func TestAddOriginCredentials(t *testing.T) {
	for _, tc := range []struct {
		name, url string
		dry, keep bool
	}{
		{"same origin", "https://example.com:443/new", false, true},
		{"new origin", "https://other.example/mcp", false, false},
		{"new scheme", "http://localhost/mcp", false, false},
		{"new port", "https://example.com:444/mcp", false, false},
		{"dry run", "https://other.example/mcp", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			keyring.MockInit()
			cfg := &config.Config{}
			keys := map[string]string{}
			for _, profile := range []string{"x", "y"} {
				if err := cfg.SetServer("work", profile, "https://example.com/mcp"); err != nil {
					t.Fatal(err)
				}
				keys[profile] = vault.NewID()
				cfg.Server("work").Membership(cfg.Profile(profile).ID).Credential = keys[profile]
				if err := keyring.Set("coatcheck", keys[profile], "session"); err != nil {
					t.Fatal(err)
				}
			}
			path := filepath.Join(t.TempDir(), "config.toml")
			if err := cfg.Save(path); err != nil {
				t.Fatal(err)
			}
			t.Setenv("COATCHECK_CONFIG", path)
			previous := http.DefaultTransport
			h := server.New(path, cfg, nil).Handler()
			http.DefaultTransport = served(h)
			t.Cleanup(func() { http.DefaultTransport = previous })
			args := []string{"work", tc.url, "-p", "x"}
			if tc.dry {
				args = append(args, "--dry-run")
			}
			if err := add(args); err != nil {
				t.Fatal(err)
			}
			for _, profile := range []string{"x", "y"} {
				raw, err := keyring.Get("coatcheck", keys[profile])
				if tc.keep {
					if err != nil || raw != "session" {
						t.Fatalf("%s session lost: %q %v", profile, raw, err)
					}
				} else if !errors.Is(err, keyring.ErrNotFound) {
					t.Fatalf("%s old-origin session retained: %q %v", profile, raw, err)
				}
			}
			got, err := config.Load(path)
			if err != nil {
				t.Fatal(err)
			}
			want := tc.url
			if tc.dry {
				want = "https://example.com/mcp"
			}
			if got.Server("work").URL != want {
				t.Fatalf("saved URL = %q, want %q", got.Server("work").URL, want)
			}
		})
	}
}

func TestAddPrintsRetainedMemberships(t *testing.T) {
	keyring.MockInit()
	cfg := &config.Config{}
	if err := cfg.SetServer("linear", "work", "https://example.com/mcp"); err != nil {
		t.Fatal(err)
	}
	if err := cfg.SetServer("linear", "home", "https://example.com/mcp"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	t.Setenv("COATCHECK_CONFIG", path)
	previous := http.DefaultTransport
	h := server.New(path, cfg, nil).Handler()
	http.DefaultTransport = served(h)
	t.Cleanup(func() { http.DefaultTransport = previous })
	out := captureStdout(t, func() error { return add([]string{"linear", "https://example.com/new"}) })
	for _, profile := range []string{"work", "home"} {
		want := "  " + profile + ": " + cfg.Endpoint(cfg.Server("linear"), cfg.Profile(profile)) + "\n    next: coatcheck login linear/" + profile + "\n"
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %s membership:\n%s", profile, out)
		}
	}
	if strings.Contains(out, "default") {
		t.Errorf("output names a profile linear is not in:\n%s", out)
	}
}

func TestAddWithoutProfile(t *testing.T) {
	keyring.MockInit()
	path := filepath.Join(t.TempDir(), "config.toml")
	cfg := &config.Config{}
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	t.Setenv("COATCHECK_CONFIG", path)
	previous := http.DefaultTransport
	h := server.New(path, cfg, nil).Handler()
	http.DefaultTransport = served(h)
	t.Cleanup(func() { http.DefaultTransport = previous })
	captureStdout(t, func() error { return add([]string{"linear", "https://example.com/mcp"}) })
	got, err := config.Load(path)
	if err != nil || len(got.Profiles) != 1 || got.Server("linear") == nil || got.Server("linear").Profiles[0].ID != got.Profiles[0].ID {
		t.Fatalf("add without -p must have no profile: %+v %v", got, err)
	}
	if err := profileCommand([]string{"add", "work"}); err != nil {
		t.Fatal(err)
	}
	out := captureStdout(t, func() error { return add([]string{"notion", "https://example.com/mcp"}) })
	got, err = config.Load(path)
	if err != nil || got.Server("notion").Profiles[0].ID != got.Profile(config.Fallback).ID {
		t.Fatalf("add without -p among two profiles: %+v %v", got, err)
	}
	if !strings.Contains(out, "  (no profile): http://") || !strings.Contains(out, "next: coatcheck login notion\n") || strings.Contains(out, "default:") {
		t.Errorf("output for a server with no profile:\n%s", out)
	}
}

func captureStdout(t *testing.T, run func() error) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	previous := os.Stdout
	os.Stdout = w
	runErr := run()
	os.Stdout = previous
	w.Close()
	out, err := io.ReadAll(r)
	if err != nil || runErr != nil {
		t.Fatal(err, runErr)
	}
	return string(out)
}

func TestFreshInstallHasFallback(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	t.Setenv("COATCHECK_CONFIG", path)
	if _, _, err := loadServeConfig(); err != nil {
		t.Fatal(err)
	}
	saved, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(saved.Profiles) != 1 || saved.Profiles[0].Name != config.Fallback {
		t.Fatalf("fresh install has %+v", saved.Profiles)
	}
	// A second start agrees on the profile instead of minting another.
	_, again, err := loadServeConfig()
	if err != nil || len(again.Profiles) != 1 || again.Profiles[0].ID != saved.Profiles[0].ID {
		t.Fatalf("restart: %v %+v", err, again)
	}
}

func TestAddSelfURL(t *testing.T) {
	keyring.MockInit()
	cfg := &config.Config{}
	if err := cfg.SetServer("linear", "work", "https://example.com/mcp"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	t.Setenv("COATCHECK_CONFIG", path)
	previous := http.DefaultTransport
	http.DefaultTransport = served(server.New(path, cfg, nil).Handler())
	t.Cleanup(func() { http.DefaultTransport = previous })
	endpoint := cfg.Endpoint(cfg.Server("linear"), cfg.Profile("work"))
	for _, name := range []string{"loop", "linear"} {
		if err := add([]string{name, endpoint, "-p", "work"}); !errors.Is(err, config.ErrSelf) {
			t.Fatalf("add %s: %v", name, err)
		}
	}
	saved, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Server("loop") != nil || saved.Server("linear").URL != "https://example.com/mcp" {
		t.Fatalf("saved %+v", saved.Servers)
	}
}
