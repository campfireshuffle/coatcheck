package main

import (
	"errors"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/zalando/go-keyring"
)

func TestAddOriginCredentials(t *testing.T) {
	for _, tc := range []struct {
		name, url string
		dry, keep bool
	}{
		{"same origin", "https://example.com:443/new?query=1", false, true},
		{"new origin", "https://other.example/mcp", false, false},
		{"new scheme", "http://localhost/mcp", false, false},
		{"new port", "https://example.com:444/mcp", false, false},
		{"dry run", "https://other.example/mcp", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			keyring.MockInit()
			if err := keyring.Set("coatcheck", "work/x", "session"); err != nil {
				t.Fatal(err)
			}
			cfg := &config.Config{}
			if err := cfg.SetServer("work", "x", "https://example.com/mcp"); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(t.TempDir(), "config.toml")
			if err := cfg.Save(path); err != nil {
				t.Fatal(err)
			}
			t.Setenv("COATCHECK_CONFIG", path)
			previous := http.DefaultTransport
			http.DefaultTransport = daemonRecorder{}
			t.Cleanup(func() { http.DefaultTransport = previous })
			args := []string{"-t", "work/x", "-u", tc.url}
			if tc.dry {
				args = append(args, "--dry-run")
			}
			if err := add(args); err != nil {
				t.Fatal(err)
			}
			raw, err := keyring.Get("coatcheck", "work/x")
			if tc.keep {
				if err != nil || raw != "session" {
					t.Fatalf("session lost: %q %v", raw, err)
				}
			} else if !errors.Is(err, keyring.ErrNotFound) {
				t.Fatalf("old-origin session retained: %q %v", raw, err)
			}
			got, err := config.Load(path)
			if err != nil {
				t.Fatal(err)
			}
			want := tc.url
			if tc.dry {
				want = "https://example.com/mcp"
			}
			if got.Server("work", "x").URL != want {
				t.Fatalf("saved URL = %q, want %q", got.Server("work", "x").URL, want)
			}
		})
	}
}
