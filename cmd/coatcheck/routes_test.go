package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/server"
	"github.com/zalando/go-keyring"
)

type routeTransport func(*http.Request) (*http.Response, error)

func (f routeTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// served sends requests for the daemon to h. Every upstream asks for a sign-in.
func served(h http.Handler) routeTransport {
	return func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		if r.URL.Host == config.DefaultListen {
			h.ServeHTTP(w, r)
		} else {
			w.Header().Set("WWW-Authenticate", "Bearer")
			w.WriteHeader(http.StatusUnauthorized)
		}
		return w.Result(), nil
	}
}

func TestCLIVersionedRoutes(t *testing.T) {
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
	t.Cleanup(func() { http.DefaultTransport = previous })
	for _, tc := range []struct {
		name, method, path string
		run                func() error
		then               []string // follow-up requests
	}{
		{"status", "GET", "/v1/status", func() error { return status(nil) }, nil},
		{"login", "GET", "/v1/status", func() error { return login([]string{"linear/work"}) }, []string{"POST /v1/sign-in/work/linear"}},
		{"logout", "POST", "/v1/sign-out/work/linear", func() error { return logout([]string{"linear/work"}) }, nil},
		{"remove profile", "DELETE", "/v1/servers/linear?profile=work", func() error { return remove([]string{"linear/work"}) }, nil},
		{"remove server", "DELETE", "/v1/servers/linear", func() error { return remove([]string{"linear"}) }, nil},
		{"add", "PUT", "/v1/servers/linear", func() error { return add([]string{"linear", "https://example.com/mcp", "-p", "work"}) }, []string{"GET /v1/status"}},
		{"add new profile", "PUT", "/v1/profiles/home", func() error { return add([]string{"linear", "https://example.com/mcp", "-p", "home"}) }, []string{"PUT /v1/servers/linear", "GET /v1/status"}},
		{"profile add", "PUT", "/v1/profiles/home", func() error { return profileCommand([]string{"add", "home"}) }, nil},
		{"profile rename", "PUT", "/v1/profiles/" + cfg.Profile("work").ID, func() error { return profileCommand([]string{"rename", "work", "office"}) }, nil},
		{"profile remove", "DELETE", "/v1/profiles/work", func() error { return profileCommand([]string{"remove", "work"}) }, nil},
		{"profile list", "GET", "/v1/profiles", func() error { return profileCommand([]string{"list"}) }, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := append([]string{tc.method + " " + tc.path}, tc.then...)
			calls := 0
			http.DefaultTransport = routeTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				if got := r.Method + " " + r.URL.RequestURI(); calls > len(want) || got != want[calls-1] {
					t.Errorf("request %d = %s, want %v", calls, got, want)
				}
				if r.URL.Path == "/v1/profiles" {
					return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`[]`))}, nil
				}
				if r.Header.Get(server.APIHeader) != "1" {
					t.Error("missing mutation header")
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"servers":[],"result":"signed in"}`))}, nil
			})
			if err := tc.run(); err != nil {
				t.Fatal(err)
			}
			if calls != len(want) {
				t.Errorf("calls = %d", calls)
			}
		})
	}
}
