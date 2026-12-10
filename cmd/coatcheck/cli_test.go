package main

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/alecthomas/kong"
	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/server"
	"github.com/campfireshuffle/coatcheck/internal/vault"
	"github.com/zalando/go-keyring"
	"golang.org/x/oauth2"
)

type routeTransport func(*http.Request) (*http.Response, error)

func (f routeTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// daemon saves cfg and serves its admin MCP in process. Upstreams other than
// local test servers ask for a sign-in.
func daemon(t *testing.T, cfg *config.Config) string {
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
		w := httptest.NewRecorder()
		switch {
		case r.URL.Host == cfg.Listen:
			h.ServeHTTP(w, r)
		case strings.HasPrefix(r.URL.Host, "127.0.0.1:"):
			return previous.RoundTrip(r)
		default:
			w.Header().Set("WWW-Authenticate", "Bearer")
			w.WriteHeader(http.StatusUnauthorized)
		}
		return w.Result(), nil
	})
	t.Cleanup(func() { http.DefaultTransport = previous })
	return path
}

// runCLI runs a command line in process and returns what it wrote to stdout and stderr.
func runCLI(t *testing.T, args ...string) (string, error) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, stderr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = w, w
	runErr := run(args, kong.Exit(func(int) {}))
	os.Stdout, os.Stderr = stdout, stderr
	w.Close()
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(out), runErr
}

func mustCLI(t *testing.T, args ...string) string {
	t.Helper()
	out, err := runCLI(t, args...)
	if err != nil {
		t.Fatalf("%v: %v\n%s", args, err, out)
	}
	return out
}

func TestCommands(t *testing.T) {
	path := daemon(t, &config.Config{Listen: config.DefaultListen})
	mustCLI(t, "profile", "add", "--name", "work")
	mustCLI(t, "profile", "add", "--name", "home", "--icon", "🏡")
	out := mustCLI(t, "server", "add", "--name", "linear", "--url", "https://example.com/mcp", "-p", "work")
	cfg, _ := config.Load(path)
	if want := "added linear\n  " + cfg.Endpoint(cfg.Server("linear")) + "\n    next: coatcheck sign-in --server linear\n"; out != want {
		t.Errorf("add = %q, want %q", out, want)
	}
	mustCLI(t, "server", "link", "--server", "linear", "--profile", "home")
	mustCLI(t, "server", "unlink", "--server", "linear", "--profile", "work")
	if out := mustCLI(t, "server", "duplicate", "--server", "linear"); !strings.HasPrefix(out, "added linear-2\n") {
		t.Errorf("duplicate = %q", out)
	}
	mustCLI(t, "server", "edit", "--server", "linear-2", "--name", "second", "--icon", "2")
	out = mustCLI(t, "status")
	if !strings.Contains(out, "linear           home             not signed in") || !strings.Contains(out, "second           home") {
		t.Errorf("status:\n%s", out)
	}
	var st server.Status
	if err := json.Unmarshal([]byte(mustCLI(t, "status", "--json")), &st); err != nil || len(st.Servers) != 2 || st.Servers[1].Icon != "2" {
		t.Errorf("status --json = %+v %v", st, err)
	}
	mustCLI(t, "profile", "edit", "--profile", "home", "--name", "house")
	mustCLI(t, "sign-out", "--server", "linear")
	mustCLI(t, "server", "remove", "--server", "second")
	mustCLI(t, "profile", "remove", "--profile", "work")
	cfg, err := config.Load(path)
	if err != nil || len(cfg.Servers) != 1 || len(cfg.Profiles) != 1 || cfg.Profile("house").Icon != "🏡" || !slices.Equal(cfg.ProfilesOf(cfg.Server("linear")), []string{cfg.Profile("house").ID}) {
		t.Fatalf("saved %+v %v", cfg, err)
	}
	if _, err := runCLI(t, "server", "add", "--name", "linear", "--url", "https://example.com/other"); err == nil || err.Error() != "server linear: name already used" {
		t.Errorf("add over a taken name = %v", err)
	}
}

// Every option is named; commands take no positional arguments.
func TestNoPositionalArguments(t *testing.T) {
	daemon(t, &config.Config{Listen: config.DefaultListen})
	for _, args := range [][]string{
		{"server", "add", "linear", "https://example.com/mcp"},
		{"server", "remove", "linear"},
		{"sign-in", "linear"},
		{"status", "extra"},
		{"export", "work"},
	} {
		if _, err := runCLI(t, args...); err == nil || !strings.Contains(err.Error(), "unexpected argument") {
			t.Errorf("%v: %v", args, err)
		}
	}
}

// The CLI checks its input before it calls the daemon, which checks it again.
// Nothing listens on the config's address, so a check left to the daemon fails.
func TestValidatesBeforeSending(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	l.Close()
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("listen = '"+l.Addr().String()+"'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("COATCHECK_CONFIG", path)
	for args, want := range map[string]string{
		"server add --name Linear --url https://example.com/mcp": "server names",
		"server add --name linear":                               "needs a name and a url or dir",
		"server add --name linear --url ftp://example.com":       "url must be http(s)",
		"server add --name a --url https://e.com --dir /tmp":     "not both",
		"server edit --url https://example.com/mcp":              "missing flags: --server",
		"profile add --icon x":                                   "a new profile needs a name",
		"export --dry-run":                                       "need --file",
	} {
		if _, err := runCLI(t, strings.Fields(args)...); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", args, err, want)
		}
	}
}

func TestDaemonNotRunning(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("listen = '127.0.0.1:1'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("COATCHECK_CONFIG", path)
	for _, args := range [][]string{{"status"}, {"server", "add", "--name", "linear", "--url", "https://example.com/mcp"}} {
		if _, err := runCLI(t, args...); !errors.Is(err, errDaemonNotRunning) {
			t.Errorf("%v: %v", args, err)
		}
	}
}

func TestSignIn(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"jsonrpc":"2.0","id":0,"result":{}}`))
	}))
	defer upstream.Close()
	oauth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("WWW-Authenticate", "Bearer")
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer oauth.Close()
	cfg := &config.Config{Listen: config.DefaultListen}
	if err := cfg.SetServer("oauth", "", oauth.URL); err != nil {
		t.Fatal(err)
	}
	daemon(t, cfg)
	if out := mustCLI(t, "server", "add", "--name", "echo", "--url", upstream.URL); strings.Contains(out, "sign-in") {
		t.Errorf("add of a server without sign-in = %q", out)
	}
	if out := mustCLI(t, "sign-in", "--server", "echo"); out != "echo: no sign-in needed\n" {
		t.Errorf("sign-in = %q", out)
	}
	if out := mustCLI(t, "status"); !strings.Contains(out, "echo             -                ready") {
		t.Errorf("status = %q", out)
	}
	if out, err := runCLI(t, "sign-in", "--server", "oauth"); out != "Opening your browser to sign in to oauth…\n" || err == nil || !strings.HasPrefix(err.Error(), "sign-in failed: authorization failed (") {
		t.Errorf("failed sign-in = %q %v", out, err)
	}
}

// Changing a server's URL keeps its sign-in unless the origin changes.
func TestEditKeepsTheSignIn(t *testing.T) {
	for _, tc := range []struct {
		url  string
		keep bool
	}{
		{"https://example.com:443/new", true},
		{"https://other.example/mcp", false},
		{"http://localhost/mcp", false},
		{"https://example.com:444/mcp", false},
	} {
		t.Run(tc.url, func(t *testing.T) {
			cfg := &config.Config{Listen: config.DefaultListen}
			if err := cfg.SetServer("work", "x", "https://example.com/mcp"); err != nil {
				t.Fatal(err)
			}
			if _, err := cfg.SetProfile("y", config.Profile{}); err != nil {
				t.Fatal(err)
			}
			path := daemon(t, cfg)
			id := cfg.Server("work").ID
			store := vault.NewStore(config.Sessions(path))
			session := &vault.Session{ResourceOrigin: "https://example.com:443", Token: &oauth2.Token{AccessToken: "session"}}
			if err := store.Save(id, session); err != nil {
				t.Fatal(err)
			}
			mustCLI(t, "server", "edit", "--server", "work", "--url", tc.url, "-p", "y")
			if saved, err := store.Load(id); tc.keep != (err == nil && saved != nil) {
				t.Fatalf("session: %v %v, want kept %t", saved, err, tc.keep)
			}
			got, _ := config.Load(path)
			if got.Server("work").URL != tc.url || !slices.Equal(got.ProfilesOf(got.Server("work")), []string{got.Profile("y").ID}) {
				t.Fatalf("saved %+v", got.Server("work"))
			}
			mustCLI(t, "server", "edit", "--server", "work", "--icon", "W")
			if got, _ := config.Load(path); len(got.ProfilesOf(got.Server("work"))) != 1 || got.Server("work").URL != tc.url {
				t.Fatalf("edit without -p or --url changed them: %+v", got.Server("work"))
			}
		})
	}
}

func TestSelfURL(t *testing.T) {
	cfg := &config.Config{Listen: config.DefaultListen}
	if err := cfg.SetServer("linear", "work", "https://example.com/mcp"); err != nil {
		t.Fatal(err)
	}
	daemon(t, cfg)
	endpoint := cfg.Endpoint(cfg.Server("linear"))
	for _, args := range [][]string{{"server", "add", "--name", "loop", "--url", endpoint}, {"server", "edit", "--server", "linear", "--url", endpoint}} {
		if _, err := runCLI(t, args...); err == nil || err.Error() != config.ErrSelf.Error() {
			t.Fatalf("%v: %v", args, err)
		}
	}
}

func TestHelp(t *testing.T) {
	out, _ := runCLI(t, "--help")
	if !strings.Contains(out, "server add") || !strings.Contains(out, "sign-in") {
		t.Fatalf("help = %q", out)
	}
	out, _ = runCLI(t, "server", "add", "--help")
	for _, flag := range []string{"--name=STRING", "--url=STRING", "--dir=STRING", "--icon=STRING", "-p, --profile=PROFILE"} {
		if !strings.Contains(out, flag) {
			t.Errorf("server add help lacks %s:\n%s", flag, out)
		}
	}
}

func TestStatusShowsUnavailableReason(t *testing.T) {
	folder := filepath.Join(t.TempDir(), "missing")
	path := filepath.Join(t.TempDir(), "config.toml")
	body := "[[servers]]\nid = '01938a6e-4c2d-7e5f-a011-9a8b7c6d5e4f'\nname = 'team'\ndir = '" + folder + "'\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	daemon(t, cfg)
	if out := mustCLI(t, "status"); !strings.Contains(out, "team ") || !strings.Contains(out, "folder "+folder+" not found") {
		t.Errorf("status:\n%s", out)
	}
}

// Without its config file the CLI reaches no daemon: the default address may be another one's.
func TestConfigMissing(t *testing.T) {
	cfg := &config.Config{Listen: config.DefaultListen}
	if err := cfg.SetServer("linear", "work", "https://linear.example.com/mcp"); err != nil {
		t.Fatal(err)
	}
	path := daemon(t, cfg)
	other, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	previous := defaultListen
	t.Cleanup(func() { defaultListen = previous })
	commands := [][]string{{"status"}, {"export"}, {"ui"}, {"sign-in", "--server", "linear"}, {"sign-out", "--server", "linear"},
		{"server", "add", "--name", "a", "--url", "https://a.example.com/mcp"}, {"server", "edit", "--server", "linear", "--name", "b"},
		{"server", "duplicate", "--server", "linear"}, {"server", "remove", "--server", "linear"},
		{"server", "link", "--server", "linear", "--profile", "work"}, {"server", "unlink", "--server", "linear", "--profile", "work"},
		{"profile", "add", "--name", "x"}, {"profile", "edit", "--profile", "work", "--name", "y"}, {"profile", "remove", "--profile", "work"}}
	expect := func(want error) {
		t.Helper()
		for _, args := range commands {
			if out, err := runCLI(t, args...); err == nil || err.Error() != want.Error() || out != "" {
				t.Errorf("%v = %v %q, want %v", args, err, out, want)
			}
		}
	}
	if err := os.Rename(path, path+".real"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path+".gone", path); err != nil {
		t.Fatal(err)
	}
	defaultListen = "127.0.0.1:1"
	expect(errors.New("config.toml is missing; restore it first"))

	os.Remove(path)
	defaultListen = other.Addr().String()
	expect(errors.New("config.toml is missing; restore it first"))
	defaultListen = "127.0.0.1:1"
	expect(errDaemonNotRunning)
}
