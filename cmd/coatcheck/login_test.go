package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/server"
	"github.com/zalando/go-keyring"
)

// daemon serves cfg's API in process; other requests reach the network.
func daemon(t *testing.T, cfg *config.Config) {
	t.Helper()
	keyring.MockInit()
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	t.Setenv("COATCHECK_CONFIG", path)
	h := server.New(path, cfg, nil).Handler()
	previous := http.DefaultTransport
	http.DefaultTransport = routeTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != cfg.Listen {
			return previous.RoundTrip(r)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Result(), nil
	})
	t.Cleanup(func() { http.DefaultTransport = previous })
}

// output runs a command and returns what it wrote to stdout and stderr.
func output(t *testing.T, run func() error) (string, error) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, stderr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = w, w
	runErr := run()
	os.Stdout, os.Stderr = stdout, stderr
	w.Close()
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(out), runErr
}

func TestServerWithoutSignIn(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"jsonrpc":"2.0","id":0,"result":{}}`))
	}))
	defer upstream.Close()
	cfg := &config.Config{Listen: config.DefaultListen}
	if _, err := cfg.SetProfile("work", config.Profile{}); err != nil {
		t.Fatal(err)
	}
	daemon(t, cfg)
	if out, err := output(t, func() error { return add([]string{"echo", upstream.URL, "-p", "work"}) }); err != nil || strings.Contains(out, "login") {
		t.Fatalf("add = %q %v", out, err)
	}
	if out, err := output(t, func() error { return login([]string{"echo/work"}) }); err != nil || out != "echo/work: no sign-in needed\n" {
		t.Fatalf("login = %q %v", out, err)
	}
	if out, err := output(t, func() error { return status(nil) }); err != nil || !strings.Contains(out, "ready") || strings.Contains(out, "not signed in") {
		t.Fatalf("status = %q %v", out, err)
	}
}

func TestLoginSaysWhenBrowserOpens(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("WWW-Authenticate", "Bearer")
		http.Error(w, "", http.StatusUnauthorized)
	}))
	defer upstream.Close()
	cfg := &config.Config{Listen: config.DefaultListen}
	if err := cfg.SetServer("oauth", "work", upstream.URL); err != nil {
		t.Fatal(err)
	}
	daemon(t, cfg)
	out, err := output(t, func() error { return login([]string{"oauth/work"}) })
	if err == nil || !strings.HasPrefix(err.Error(), "sign-in failed: authorization failed (") || !strings.HasPrefix(out, "Opening the browser to sign in to oauth/work") {
		t.Fatalf("login = %q %v", out, err)
	}
}
