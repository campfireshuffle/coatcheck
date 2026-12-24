package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/alecthomas/kong"
	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/server"
	"github.com/campfireshuffle/coatcheck/internal/stdio"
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
	path, _ := served(t, cfg)
	return path
}

// served is daemon, and gives the daemon too.
func served(t *testing.T, cfg *config.Config) (string, *server.Server) {
	t.Helper()
	return servedWith(t, cfg, func(string) {})
}

// servedWith is served, and runs prepare on the config's path before the daemon starts.
func servedWith(t *testing.T, cfg *config.Config, prepare func(path string)) (string, *server.Server) {
	t.Helper()
	keyring.MockInit()
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	prepare(path)
	t.Setenv("COATCHECK_CONFIG", path)
	// Like serve: hold the lock and write the bound address, which for
	// localhost is the loopback IP.
	bound := strings.Replace(cfg.Listen, "localhost:", "127.0.0.1:", 1)
	running(t, path, bound)
	srv := server.New(path, cfg, nil)
	h := srv.Handler()
	previous := http.DefaultTransport
	http.DefaultTransport = routeTransport(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		switch {
		case r.URL.Host == cfg.Listen || r.URL.Host == bound:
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
	return path, srv
}

// running holds the lock on path's daemon file, as a running daemon does,
// with address in it.
func running(t *testing.T, path, address string) {
	t.Helper()
	file := config.DaemonFile(path)
	f, err := lock(file)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	if err := os.WriteFile(file, []byte(address+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// runCLI runs a command line in process and returns what it wrote to stdout and stderr.
func runCLI(t *testing.T, args ...string) (string, error) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	// Read while the command runs: a macOS pipe holds only 16 KB, and a
	// command that writes more would block on it forever.
	output := make(chan []byte, 1)
	go func() {
		out, _ := io.ReadAll(r)
		output <- out
	}()
	stdout, stderr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = w, w
	runErr := run(args, kong.Exit(func(int) {}))
	os.Stdout, os.Stderr = stdout, stderr
	w.Close()
	return string(<-output), runErr
}

func mustCLI(t *testing.T, args ...string) string {
	t.Helper()
	out, err := runCLI(t, args...)
	if err != nil {
		t.Fatalf("%v: %v\n%s", args, err, out)
	}
	return out
}

// opened is the last page ui opened in this test binary, whose browser is a stub.
var opened string

func TestMain(m *testing.M) {
	openURL = func(url string) error { opened = url; return nil }
	// The daemon's own sign-in runs open from the PATH: here one that fails.
	folder := must(os.MkdirTemp("", "coatcheck-no-open-"))
	if err := os.WriteFile(filepath.Join(folder, "open"), []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
		panic(err)
	}
	os.Setenv("PATH", folder+":"+os.Getenv("PATH"))
	code := m.Run()
	os.RemoveAll(folder)
	os.Exit(code)
}

func TestCommands(t *testing.T) {
	path := daemon(t, &config.Config{Listen: config.DefaultListen})
	mustCLI(t, "profile", "add", "--name", "work")
	mustCLI(t, "profile", "add", "--name", "home", "--icon", "🏡")
	out := mustCLI(t, "server", "add", "--name", "linear", "--url", "https://example.com/mcp", "--profile", "work")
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
	if !strings.Contains(out, "linear  http  home  not signed in  http") || !strings.Contains(out, "second  http  home  not signed in  http") {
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
	if _, err := runCLI(t, "server", "add", "--name", "linear", "--url", "https://example.com/other"); err == nil || err.Error() != "server names: linear is already used" {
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

// A refusal says the problem in the one form, without the command's name,
// and changes nothing.
func TestRefusals(t *testing.T) {
	path := daemon(t, &config.Config{Listen: config.DefaultListen})
	before := must(os.ReadFile(path))
	for args, want := range map[string]string{
		"server add --name Linear --url https://example.com/mcp": "server names: use lowercase letters, digits and dashes, not an ID",
		"server add --name linear":                               "a new server needs a name and a url, dir or command",
		"server add --name linear --url ftp://example.com":       "url must be http(s) with a host",
		"server add --name a --url https://e.com --dir /tmp":     "--url and --dir can't be used together",
		"server add --name a --command x|y":                      "unquoted |: run it with sh -c '…'",
		"server add --name a --command x --env 1=2":              `"1" is not a variable name`,
		"server edit --url https://example.com/mcp":              "missing flags: --server=STRING",
		"profile add --icon x":                                   "a new profile needs a name",
		"settings --listen example.com":                          "listen must be localhost or an IP address, with port 1-65535",
		"export --dry-run":                                       "--dry-run needs --path",
	} {
		if _, err := runCLI(t, strings.Fields(args)...); err == nil || errorLine(err) != "coatcheck: "+want {
			t.Errorf("%s: %v, want %q", args, err, want)
		}
	}
	if after := must(os.ReadFile(path)); string(after) != string(before) {
		t.Errorf("config changed:\n%s", after)
	}
}

// ui opens the page of this state's daemon, at the address its status gives.
func TestUIOpensThePage(t *testing.T) {
	daemon(t, &config.Config{Listen: "127.0.0.1:19761"})
	mustCLI(t, "ui")
	if opened != "http://127.0.0.1:19761/" {
		t.Errorf("opened %q", opened)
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

// Every error prints with one coatcheck: prefix, and the next step where there is one.
func TestErrorLine(t *testing.T) {
	for err, want := range map[error]string{
		errDaemonNotRunning: "coatcheck: not running; next: coatcheck serve (or brew services start coatcheck)",
		errors.New("coatcheck: shutting down; try again once it restarts"): "coatcheck: shutting down; try again once it restarts",
		errors.New("no server \"x\""):                                      "coatcheck: no server \"x\"",
	} {
		if got := errorLine(err); got != want {
			t.Errorf("%v = %q, want %q", err, got, want)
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
		if strings.HasPrefix(r.URL.Path, "/.well-known/") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("WWW-Authenticate", "Bearer")
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer oauth.Close()
	cfg := &config.Config{Listen: config.DefaultListen}
	if _, err := cfg.ReplaceServer("oauth", &config.Server{URL: oauth.URL}, nil); err != nil {
		t.Fatal(err)
	}
	daemon(t, cfg)
	if out := mustCLI(t, "server", "add", "--name", "echo", "--url", upstream.URL); strings.Contains(out, "sign-in") {
		t.Errorf("add of a server without sign-in = %q", out)
	}
	if out := mustCLI(t, "sign-in", "--server", "echo"); out != "echo: no sign-in needed\n" {
		t.Errorf("sign-in = %q", out)
	}
	if out := mustCLI(t, "status"); !strings.Contains(out, "echo   http  -  ready          http") {
		t.Errorf("status = %q", out)
	}
	// It publishes no sign-in metadata: the error names the next step.
	if out, err := runCLI(t, "sign-in", "--server", "oauth"); out != "Signing in to oauth…\n" || err == nil ||
		err.Error() != "oauth: publishes no sign-in metadata; next: coatcheck server edit --server oauth --authorization-server URL" {
		t.Errorf("failed sign-in = %q %v", out, err)
	}
	if out := mustCLI(t, "status"); !strings.Contains(out, "oauth  http  -  needs sign-in metadata  http") ||
		!strings.HasSuffix(out, "\noauth: needs sign-in metadata; next: coatcheck server edit --server oauth --authorization-server URL\n") {
		t.Errorf("status after a failed sign-in = %q", out)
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
			if _, err := cfg.SetProfile("x", config.Profile{}); err != nil {
				t.Fatal(err)
			}
			if _, err := cfg.ReplaceServer("work", &config.Server{URL: "https://example.com/mcp"}, []string{"x"}); err != nil {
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
			mustCLI(t, "server", "edit", "--server", "work", "--url", tc.url, "--profile", "y")
			if saved, err := store.Load(id); tc.keep != (err == nil && saved != nil) {
				t.Fatalf("session: %v %v, want kept %t", saved, err, tc.keep)
			}
			got, _ := config.Load(path)
			if got.Server("work").URL != tc.url || !slices.Equal(got.ProfilesOf(got.Server("work")), []string{got.Profile("y").ID}) {
				t.Fatalf("saved %+v", got.Server("work"))
			}
			mustCLI(t, "server", "edit", "--server", "work", "--icon", "W")
			if got, _ := config.Load(path); len(got.ProfilesOf(got.Server("work"))) != 1 || got.Server("work").URL != tc.url {
				t.Fatalf("edit without --profile or --url changed them: %+v", got.Server("work"))
			}
		})
	}
}

func TestSelfURL(t *testing.T) {
	cfg := &config.Config{Listen: config.DefaultListen}
	if _, err := cfg.SetProfile("work", config.Profile{}); err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.ReplaceServer("linear", &config.Server{URL: "https://example.com/mcp"}, []string{"work"}); err != nil {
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
	for _, flag := range []string{"--name=STRING", "--url=STRING", "--dir=STRING", "--icon=STRING", "--profile=PROFILE"} {
		if !strings.Contains(out, flag) {
			t.Errorf("server add help lacks %s:\n%s", flag, out)
		}
	}
}

// Each command's help describes that command, not the tool behind it.
func TestEditHelp(t *testing.T) {
	out, _ := runCLI(t, "server", "edit", "--help")
	const want = `Usage: coatcheck server edit --server=STRING [flags]

Change a server. Options left out stay as they are.

Flags:
  --help                        Show help.
  --version                     Print the version.

  --server=STRING               The server to change, by name or id.
  --name=STRING                 Name: lowercase letters, digits and dashes.
  --url=STRING                  Upstream MCP server URL (https, or http on
                                loopback).
  --dir=STRING                  Folder of skills to serve instead of a URL:
                                absolute or under ~/. Setting it reads the
                                folder again.
  --command=STRING              Command of a stdio MCP server, such as "npx -y
                                pkg". Runs without a shell.
  --env=NAME=VALUE              A variable for the command. Repeat for more;
                                replaces the server's env. An empty --env=""
                                clears it.
  --cwd=STRING                  Folder the command runs in. Default: ~, which an
                                empty --cwd="" restores.
  --icon=STRING                 Icon: auto, or a short label such as one emoji.
  --profile=PROFILE             Profiles (names or ids) to put the server in;
                                on a change, in place of the ones it has.
                                Repeat for more.
  --client-id=ID                A pre-registered OAuth client to sign in as, for
                                a server whose authorization server registers no
                                clients. An empty --client-id="" clears it.
  --scope=SCOPE                 A scope to ask for instead of the ones the
                                server names. Repeat for more; replaces the
                                server's scopes. An empty --scope="" clears
                                them.
  --authorization-server=URL    The authorization server to sign in at,
                                for a server that publishes no sign-in
                                metadata; not used when it does. An empty
                                --authorization-server="" clears it.
  --client-secret               Type the client secret of the server's client
                                ID at a prompt, or pipe it in. Nothing: a public
                                client. --client-id asks for it on a terminal
                                too.
  --api-key                     Sign in with an API key instead of OAuth,
                                typed at a prompt or piped in. It goes in
                                --api-key-header, or the header the server has,
                                or Authorization.
  --api-key-header=HEADER       The header that carries the API key:
                                Authorization sends Bearer and the key;
                                any other header, the key as it is. An empty
                                --api-key-header="" clears it, and the key.
`
	if out != want {
		t.Errorf("server edit --help:\n%s", out)
	}
	if out, _ := runCLI(t, "profile", "edit", "--help"); strings.Contains(out, "Leave it out") {
		t.Errorf("profile edit --help:\n%s", out)
	}
}

// A bare command, or a group without its command, prints its help.
func TestBareCommandsShowHelp(t *testing.T) {
	for _, args := range [][]string{{}, {"--help"}, {"server"}, {"profile"}} {
		out, err := runCLI(t, args...)
		if err != nil || !strings.HasPrefix(out, "Usage: coatcheck ") || !strings.Contains(out, "Commands:") {
			t.Errorf("%v = %v:\n%s", args, err, out)
		}
	}
	if out, err := runCLI(t, "--version"); err != nil || !strings.HasPrefix(out, version+"\n") {
		t.Errorf("--version = %v %q", err, out)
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

func TestStatusListsSkippedSkills(t *testing.T) {
	folder := t.TempDir()
	for name, front := range map[string]string{"good": "", "old": "version: 1\n"} {
		os.Mkdir(filepath.Join(folder, name), 0o755)
		os.WriteFile(filepath.Join(folder, name, "SKILL.md"), []byte("---\nname: "+name+"\ndescription: d\n"+front+"---\n"), 0o644)
	}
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
	if out := mustCLI(t, "status"); !strings.Contains(out, "\nteam skipped old: unexpected frontmatter field version\n") {
		t.Errorf("status:\n%s", out)
	}
}

// Without a config file that loads, the CLI still reaches the daemon at the
// address it wrote: reads, export and sign-ins work, and changes are refused
// with the reason.
func TestConfigDoesNotLoad(t *testing.T) {
	reads := [][]string{{"status"}, {"export"}, {"sign-out", "--server", "linear"}}
	changes := [][]string{{"server", "add", "--name", "a", "--url", "https://a.example.com/mcp"}, {"server", "edit", "--server", "linear", "--name", "b"},
		{"server", "duplicate", "--server", "linear"}, {"server", "remove", "--server", "linear"},
		{"server", "link", "--server", "linear", "--profile", "work"}, {"server", "unlink", "--server", "linear", "--profile", "work"},
		{"profile", "add", "--name", "x"}, {"profile", "edit", "--profile", "work", "--name", "y"}, {"profile", "remove", "--profile", "work"}}
	for name, breakIt := range map[string]func(path string) string{
		"dangling": func(path string) string {
			os.Rename(path, path+".real")
			os.Symlink(path+".gone", path)
			return "config.toml is missing; restore it first"
		},
		"missing": func(path string) string {
			os.Remove(path)
			return "config.toml is missing; restore it first"
		},
		"invalid": func(path string) string {
			os.WriteFile(path, []byte("listen = ["), 0o600)
			return "read " + path
		},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := &config.Config{Listen: config.DefaultListen}
			if _, err := cfg.SetProfile("work", config.Profile{}); err != nil {
				t.Fatal(err)
			}
			if _, err := cfg.ReplaceServer("linear", &config.Server{URL: "https://linear.example.com/mcp"}, []string{"work"}); err != nil {
				t.Fatal(err)
			}
			want := breakIt(daemon(t, cfg))
			for _, args := range reads {
				mustCLI(t, args...)
			}
			for _, args := range changes {
				if out, err := runCLI(t, args...); err == nil || !strings.HasPrefix(err.Error(), want) || out != "" {
					t.Errorf("%v = %v %q, want %q", args, err, out, want)
				}
			}
		})
	}
}

// Status prints why the config is not applied to stderr, apart from the table.
func TestStatusProblemsToStderr(t *testing.T) {
	path, srv := served(t, &config.Config{Listen: config.DefaultListen})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := srv.Watch(ctx); err != nil {
		t.Fatal(err)
	}
	os.Remove(path)
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		var st server.Status
		json.Unmarshal([]byte(mustCLI(t, "status", "--json")), &st)
		if st.ConfigError != "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the missing config never showed")
		}
	}
	stdout, stderr := os.Stdout, os.Stderr
	out, outW := must2(os.Pipe())
	problems, problemsW := must2(os.Pipe())
	os.Stdout, os.Stderr = outW, problemsW
	err := run([]string{"status"})
	os.Stdout, os.Stderr = stdout, stderr
	outW.Close()
	problemsW.Close()
	if got, want := string(must(io.ReadAll(out))), "no servers\n"; err != nil || got != want {
		t.Errorf("status = %v, stdout %q", err, got)
	}
	if got := string(must(io.ReadAll(problems))); got != "coatcheck: config.toml is missing; restore it first\n" {
		t.Errorf("stderr %q", got)
	}
}

// Before the first serve there is no daemon file; after the daemon stops its
// address answers no more. Either way the CLI says to start it.
func TestDaemonNotRunningAnywhere(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	t.Setenv("COATCHECK_CONFIG", path)
	if _, err := runCLI(t, "status"); !errors.Is(err, errDaemonNotRunning) {
		t.Fatalf("no daemon file: %v", err)
	}
	os.MkdirAll(filepath.Dir(config.DaemonFile(path)), 0o700)
	os.WriteFile(config.DaemonFile(path), []byte("127.0.0.1:1\n"), 0o600)
	if _, err := runCLI(t, "status"); !errors.Is(err, errDaemonNotRunning) {
		t.Fatalf("stopped daemon: %v", err)
	}
}

// A second serve on the same state refuses before it binds or reads anything,
// and names the running daemon's address.
func TestOneDaemonPerState(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("listen = '"+busy.Addr().String()+"'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("COATCHECK_CONFIG", path)
	running(t, path, "127.0.0.1:7123")
	if _, err := runCLI(t, "serve"); err == nil || err.Error() != "already running at http://127.0.0.1:7123" {
		t.Fatalf("second serve: %v", err)
	}
}

// A daemon that takes the connection but never answers gives an error, not a hang.
func TestCallTimesOut(t *testing.T) {
	hung, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer hung.Close()
	path := filepath.Join(t.TempDir(), "config.toml")
	t.Setenv("COATCHECK_CONFIG", path)
	running(t, path, hung.Addr().String())
	previous := timeout[""]
	timeout[""] = 200 * time.Millisecond
	t.Cleanup(func() { timeout[""] = previous })
	want := "the daemon at http://" + hung.Addr().String() + " didn't answer within 200ms"
	done := make(chan error, 1)
	go func() {
		done <- run([]string{"status"})
	}()
	select {
	case err := <-done:
		if err == nil || err.Error() != want {
			t.Fatalf("status = %v, want %q", err, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("status still waiting")
	}
}

// Messages name what changed, whether it was given by name or ID, and say
// what happened to its sign-in.
func TestMessagesNameTheServer(t *testing.T) {
	cfg := &config.Config{Listen: config.DefaultListen}
	if _, err := cfg.SetProfile("work", config.Profile{}); err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.ReplaceServer("linear", &config.Server{URL: "https://example.com/mcp"}, []string{"work"}); err != nil {
		t.Fatal(err)
	}
	folder := t.TempDir()
	os.MkdirAll(filepath.Join(folder, "hello"), 0o700)
	os.WriteFile(filepath.Join(folder, "hello", "SKILL.md"), []byte("---\nname: hello\ndescription: Says hello.\n---\nHello.\n"), 0o600)
	path := daemon(t, cfg)
	mustCLI(t, "server", "add", "--name", "skills", "--dir", folder)
	id, profile := cfg.Server("linear").ID, cfg.Profile("work").ID
	store := vault.NewStore(config.Sessions(path))
	if err := store.Save(id, &vault.Session{ResourceOrigin: "https://example.com:443", Token: &oauth2.Token{AccessToken: "session"}}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ args, want string }{
		{"server unlink --server " + id + " --profile " + profile, "took linear out of work\n"},
		{"server link --server " + id + " --profile " + profile, "put linear in work\n"},
		{"sign-out --server skills", "skills: no sign-in needed\n"},
		{"server edit --server " + id + " --url https://other.example/mcp", "changed linear\n  signed out: the URL is on another origin\n    next: coatcheck sign-in --server linear\n"},
		{"server edit --server " + id + " --icon L", "changed linear\n"},
		{"server edit --server " + id + " --icon L", "nothing to change\n"},
		{"server edit --server " + id + " --name lin", "changed lin\n  http://127.0.0.1:7777/v1/mcp/lin-" + config.Suffix(id) + "\n"},
		{"server edit --server " + id + " --name linear", "changed linear\n  http://127.0.0.1:7777/v1/mcp/linear-" + config.Suffix(id) + "\n"},
		{"profile edit --profile " + profile, "nothing to change\n"},
		{"sign-out --server " + id, "signed out of linear\n"},
		{"server remove --server " + id, "removed linear\n"},
		{"profile remove --profile " + profile, "removed work\n"},
	} {
		if out := mustCLI(t, strings.Fields(tc.args)...); out != tc.want {
			t.Errorf("%s = %q, want %q", tc.args, out, tc.want)
		}
	}
	// Saving a folder that lost its skills says it is unavailable.
	os.RemoveAll(filepath.Join(folder, "hello"))
	if out := mustCLI(t, "server", "edit", "--server", "skills", "--dir", folder); !strings.HasPrefix(out, "changed skills\n    no valid skill in ") {
		t.Errorf("edit to an emptied folder = %q", out)
	}
}

// A folder lands in the config as ~/ inside the home folder however it was
// typed, and saving the folder a server has keeps how the file writes it,
// reading it again.
func TestDirAsWritten(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	skillsDir := filepath.Join(home, "skills")
	os.MkdirAll(filepath.Join(skillsDir, "hello"), 0o700)
	os.WriteFile(filepath.Join(skillsDir, "hello", "SKILL.md"), []byte("---\nname: hello\ndescription: Says hello.\n---\nHello.\n"), 0o600)
	t.Chdir(home)
	path := daemon(t, &config.Config{Listen: config.DefaultListen})
	line := func(name string) string {
		raw, _ := os.ReadFile(path)
		_, after, _ := strings.Cut(string(raw), "name = \""+name+"\"\n")
		for l := range strings.Lines(after) {
			if l = strings.TrimSpace(l); strings.HasPrefix(l, "dir = ") {
				return l
			}
		}
		return ""
	}
	for name, args := range map[string][]string{
		"tilde":    {"--dir", "~/skills"},
		"equals":   {"--dir=~/skills"},
		"home":     {"--dir", skillsDir},
		"relative": {"--dir", "skills"},
	} {
		mustCLI(t, append([]string{"server", "add", "--name", name}, args...)...)
		if got := line(name); got != `dir = "~/skills"` {
			t.Errorf("%s: %q", name, got)
		}
	}

	// The documented way (docs/profiles-and-skills.md) to read a folder again, on a file that writes it
	// absolute and on one that writes it under ~/.
	raw, _ := os.ReadFile(path)
	os.WriteFile(path, []byte(strings.Replace(string(raw), "dir = \"~/skills\"", "dir = \""+skillsDir+"\"", 1)), 0o600)
	before, _ := os.ReadFile(path)
	os.Remove(filepath.Join(skillsDir, "hello", "SKILL.md"))
	for _, name := range []string{"equals", "home", "relative", "tilde"} {
		mustCLI(t, "server", "edit", "--server", name, "--dir", skillsDir)
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Errorf("re-saving rewrote the file:\n%s\nwas\n%s", after, before)
	}
	var st server.Status
	json.Unmarshal([]byte(mustCLI(t, "status", "--json")), &st)
	for _, s := range st.Servers {
		if s.Available || !strings.HasPrefix(s.Unavailable, "no valid skill in ") {
			t.Errorf("%s was not read again: %+v", s.Name, s)
		}
	}
}

// An icon the config would refuse gets the rule, before the call.
func TestServerIconChecked(t *testing.T) {
	daemon(t, &config.Config{Listen: config.DefaultListen})
	want := "x: icon must be at most 64 bytes of text without control characters"
	for _, icon := range []string{"a\tb", strings.Repeat("x", 65)} {
		if _, err := runCLI(t, "server", "add", "--name", "x", "--url", "https://example.com/mcp", "--icon", icon); err == nil || err.Error() != want {
			t.Errorf("icon %q: %v", icon, err)
		}
	}
}

// A daemon file left by a daemon that stopped leads nowhere, even when
// another state's daemon now listens at its address: this state's CLI
// changes nothing there.
func TestStoppedDaemonFile(t *testing.T) {
	other := &config.Config{Listen: config.DefaultListen}
	if _, err := other.ReplaceServer("linear", &config.Server{URL: "https://example.com/mcp"}, nil); err != nil {
		t.Fatal(err)
	}
	otherPath := daemon(t, other)
	session := filepath.Join(config.StateDir(otherPath), "sessions", other.Servers[0].ID)
	if err := os.MkdirAll(filepath.Dir(session), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(session, []byte("sealed"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := must(os.ReadFile(otherPath))

	path := filepath.Join(t.TempDir(), "config.toml")
	t.Setenv("COATCHECK_CONFIG", path)
	stopped, err := lock(config.DaemonFile(path))
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(config.DaemonFile(path), []byte(other.Listen+"\n"), 0o600)
	stopped.Close()
	for _, args := range [][]string{{"profile", "add", "--name", "work"}, {"server", "remove", "--server", "linear"}, {"status"}} {
		if _, err := runCLI(t, args...); !errors.Is(err, errDaemonNotRunning) {
			t.Errorf("%v: %v", args, err)
		}
	}
	if after := must(os.ReadFile(otherPath)); string(after) != string(before) {
		t.Errorf("other config changed:\n%s", after)
	}
	if _, err := os.Stat(session); err != nil {
		t.Errorf("other sign-in: %v", err)
	}
}

// A daemon that answers at this state's address but serves another state is
// refused before any change.
func TestDaemonOfAnotherState(t *testing.T) {
	other := &config.Config{Listen: config.DefaultListen}
	otherPath := daemon(t, other)
	before := must(os.ReadFile(otherPath))
	path := filepath.Join(t.TempDir(), "config.toml")
	t.Setenv("COATCHECK_CONFIG", path)
	running(t, path, other.Listen)
	want := "the daemon at http://" + other.Listen + " uses the state in " + config.StateDir(otherPath) + ", not " + config.StateDir(path)
	if _, err := runCLI(t, "profile", "add", "--name", "work"); err == nil || err.Error() != want {
		t.Errorf("profile add = %v, want %q", err, want)
	}
	opened = ""
	if _, err := runCLI(t, "ui"); err == nil || err.Error() != want || opened != "" {
		t.Errorf("ui = %v, opened %q, want %q", err, opened, want)
	}
	if after := must(os.ReadFile(otherPath)); string(after) != string(before) {
		t.Errorf("other config changed:\n%s", after)
	}
}

// otherVersionLine is the refusal of a development daemon whose answers a
// development CLI can't read, at the default address: the daemon is restarted
// on this CLI's build, by brew or, run in a terminal, by hand.
const otherVersionLine = "coatcheck: the daemon at http://127.0.0.1:7777 runs coatcheck dev and this CLI dev; restart the daemon; next: brew services restart coatcheck (or stop and rerun coatcheck serve)"

// without makes the daemon's tools/list say that tool's result has none of
// fields, as a daemon of an older version does.
func without(t *testing.T, tool string, fields ...string) {
	t.Helper()
	served := http.DefaultTransport
	http.DefaultTransport = routeTransport(func(r *http.Request) (*http.Response, error) {
		var call struct{ Method string }
		if r.Body != nil {
			body := must(io.ReadAll(r.Body))
			json.Unmarshal(body, &call)
			r.Body = io.NopCloser(bytes.NewReader(body))
		}
		res, err := served.RoundTrip(r)
		if err != nil || call.Method != "tools/list" {
			return res, err
		}
		var list struct {
			ID     json.RawMessage `json:"id"`
			Result struct {
				Tools []map[string]any `json:"tools"`
			} `json:"result"`
		}
		if err := json.Unmarshal(must(io.ReadAll(res.Body)), &list); err != nil {
			t.Fatal(err)
		}
		for _, each := range list.Result.Tools {
			if each["name"] == tool {
				drop(each["outputSchema"], fields)
			}
		}
		body := must(json.Marshal(map[string]any{"jsonrpc": "2.0", "id": list.ID, "result": list.Result}))
		res.Body, res.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
		res.Header.Del("Content-Length")
		return res, nil
	})
	t.Cleanup(func() { http.DefaultTransport = served })
}

// drop takes each field out of a JSON schema's properties and required. A
// field such as servers.state is state in the items of servers.
func drop(schema any, fields []string) {
	for _, field := range fields {
		path := strings.Split(field, ".")
		s := schema.(map[string]any)
		for _, name := range path[:len(path)-1] {
			s = s["properties"].(map[string]any)[name].(map[string]any)
			if items, ok := s["items"].(map[string]any); ok {
				s = items
			}
		}
		name := path[len(path)-1]
		s["required"] = slices.DeleteFunc(s["required"].([]any), func(each any) bool { return each == name })
		delete(s["properties"].(map[string]any), name)
	}
}

// everyCommand is a command line of each command, on exportConfig's
// servers and profiles, with an export into file.
func everyCommand(file string) [][]string {
	return [][]string{
		{"ui"}, {"status"}, {"status", "--json"}, {"settings"}, {"settings", "--listen", "127.0.0.1:7778"},
		{"server", "add", "--name", "zed", "--url", "https://zed.example.com/mcp"}, {"server", "edit", "--server", "solo", "--name", "lone"},
		{"server", "duplicate", "--server", "solo"}, {"server", "remove", "--server", "solo"},
		{"server", "link", "--server", "solo", "--profile", "home"}, {"server", "unlink", "--server", "linear", "--profile", "home"},
		{"sign-in", "--server", "solo"}, {"sign-out", "--server", "solo"},
		{"profile", "add", "--name", "play"}, {"profile", "edit", "--profile", "home", "--name", "house"}, {"profile", "remove", "--profile", "work"},
		{"export"}, {"export", "--path", file},
	}
}

// refusesBeforeActing runs every command and wants each refused as from
// another version, with nothing printed, the config as it was and no
// export file.
func refusesBeforeActing(t *testing.T, label, want string) {
	t.Helper()
	path := must(config.Path())
	before := must(os.ReadFile(path))
	file := filepath.Join(t.TempDir(), "mcp.json")
	for _, args := range everyCommand(file) {
		refused(t, label, want, args...)
	}
	if after := must(os.ReadFile(path)); string(after) != string(before) {
		t.Errorf("%s: config changed:\n%s", label, after)
	}
	if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("%s: export wrote %s", label, file)
	}
}

// refused runs a command line and wants it refused as from another
// version, with nothing printed.
func refused(t *testing.T, label, want string, args ...string) {
	t.Helper()
	if out, err := runCLI(t, args...); err == nil || errorLine(err) != want || out != "" {
		t.Errorf("%s: %v = %v %q, want %q", label, args, err, out, want)
	}
}

// Against a daemon whose tools don't return a field the CLI reads, as an
// older version's don't, each command is refused before it changes anything,
// whether the daemon has servers or none.
func TestOlderDaemonRefused(t *testing.T) {
	exportConfig(t)
	without(t, "status", "servers.state") // the daemon's own state, its folder, stays
	refusesBeforeActing(t, "status without servers.state", otherVersionLine)
	for _, older := range []struct {
		tool   string
		fields []string
		args   []string
	}{
		{"set_server", []string{"message"}, []string{"server", "add", "--name", "zed", "--url", "https://zed.example.com/mcp"}},
		{"set_server", []string{"message"}, []string{"server", "edit", "--server", "solo", "--name", "lone"}},
		{"set_settings", []string{"result"}, []string{"settings", "--listen", "127.0.0.1:7778"}},
		{"duplicate_server", []string{"message"}, []string{"server", "duplicate", "--server", "solo"}},
		{"set_profile", []string{"message"}, []string{"profile", "add", "--name", "play"}},
		{"set_profile", []string{"message"}, []string{"profile", "edit", "--profile", "home", "--name", "house"}},
		{"remove_server", []string{"message"}, []string{"server", "remove", "--server", "linear"}},
		{"remove_profile", []string{"message"}, []string{"profile", "remove", "--profile", "work"}},
		{"export", []string{"order"}, []string{"export"}},
	} {
		for _, servers := range []bool{true, false} {
			if servers {
				exportConfig(t)
			} else {
				daemon(t, &config.Config{Listen: config.DefaultListen})
			}
			before := must(os.ReadFile(must(config.Path())))
			without(t, older.tool, older.fields...)
			label := fmt.Sprintf("%s without %v, servers %v", older.tool, older.fields, servers)
			refused(t, label, otherVersionLine, older.args...)
			if after := must(os.ReadFile(must(config.Path()))); string(after) != string(before) {
				t.Errorf("%s: config changed:\n%s", label, after)
			}
		}
	}
}

// A field the CLI reads only when it is there, such as a site icon, may be
// missing from what the daemon returns.
func TestOptionalFieldsMayBeMissing(t *testing.T) {
	exportConfig(t)
	without(t, "status", "servers.stderr", "servers.signInError")
	if out := mustCLI(t, "status"); !strings.Contains(out, "solo ") {
		t.Errorf("status = %q", out)
	}
}

// Released builds of two versions refuse each other before any call. The
// refusal names both versions and updates the older side: an older daemon is
// restarted on this CLI's version (by brew, or by hand in a terminal), an
// older CLI is upgraded.
func TestDaemonOfAnotherVersion(t *testing.T) {
	const at = "coatcheck: the daemon at http://127.0.0.1:7777 runs coatcheck "
	for _, build := range []struct{ cli, daemon, want string }{
		{"0.4.0", "0.3.0", at + "0.3.0 and this CLI 0.4.0; restart the daemon; next: brew services restart coatcheck (or stop and rerun coatcheck serve)"},
		{"0.3.0", "0.4.0", at + "0.4.0 and this CLI 0.3.0; upgrade this CLI; next: brew upgrade coatcheck"},
		{"0.9.0", "0.10.0", at + "0.10.0 and this CLI 0.9.0; upgrade this CLI; next: brew upgrade coatcheck"},
		{"0.10.0", "0.9.0", at + "0.9.0 and this CLI 0.10.0; restart the daemon; next: brew services restart coatcheck (or stop and rerun coatcheck serve)"},
	} {
		cli, daemonVersion := version, server.Version
		version, server.Version = build.cli, build.daemon
		t.Cleanup(func() { version, server.Version = cli, daemonVersion })
		exportConfig(t)
		refusesBeforeActing(t, build.cli+" against "+build.daemon, build.want)
	}
}

// Builds of one version work together. A development build, whose version
// is dev, is not compared: what it reads is checked instead.
func TestDaemonOfThisVersion(t *testing.T) {
	for _, build := range []struct{ cli, daemon string }{{"0.4.0", "0.4.0"}, {"dev", "dev"}, {"dev", ""}, {"dev", "0.4.0"}, {"0.4.0", "dev"}} {
		cli, daemonVersion := version, server.Version
		version, server.Version = build.cli, build.daemon
		t.Cleanup(func() { version, server.Version = cli, daemonVersion })
		daemon(t, &config.Config{Listen: config.DefaultListen})
		if out, err := runCLI(t, "profile", "add", "--name", "work"); err != nil || out != "added work\n" {
			t.Errorf("%q against %q: profile add = %v %q", build.cli, build.daemon, err, out)
		}
	}
}

// Something else listening at the address is not CoatCheck.
func TestNotCoatCheck(t *testing.T) {
	other := httptest.NewServer(http.NotFoundHandler())
	defer other.Close()
	path := filepath.Join(t.TempDir(), "config.toml")
	t.Setenv("COATCHECK_CONFIG", path)
	running(t, path, strings.TrimPrefix(other.URL, "http://"))
	if _, err := runCLI(t, "status"); !errors.Is(err, errDaemonNotRunning) {
		t.Errorf("status = %v", err)
	}
}

// A stopped daemon leaves an empty daemon file.
func TestServeEmptiesTheDaemonFile(t *testing.T) {
	keyring.MockInit()
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	free.Close()
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("listen = '"+free.Addr().String()+"'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("COATCHECK_CONFIG", path)
	listening := make(chan struct{}, 1)
	previous := slog.Default()
	slog.SetDefault(slog.New(logged{"coatcheck listening", listening}))
	t.Cleanup(func() { slog.SetDefault(previous) })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serve(ctx) }()
	select {
	case <-listening:
	case err := <-done:
		t.Fatal(err)
	}
	mustCLI(t, "status")
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if raw := must(os.ReadFile(config.DaemonFile(path))); len(raw) != 0 {
		t.Errorf("daemon file = %q", raw)
	}
	if _, err := runCLI(t, "status"); !errors.Is(err, errDaemonNotRunning) {
		t.Errorf("status = %v", err)
	}
}

// logged signals each record with message.
type logged struct {
	message string
	seen    chan<- struct{}
}

func (h logged) Enabled(context.Context, slog.Level) bool { return true }
func (h logged) WithAttrs([]slog.Attr) slog.Handler       { return h }
func (h logged) WithGroup(string) slog.Handler            { return h }
func (h logged) Handle(_ context.Context, r slog.Record) error {
	if r.Message == h.message {
		h.seen <- struct{}{}
	}
	return nil
}

func must2[T, U any](a T, b U, err error) (T, U) {
	if err != nil {
		panic(err)
	}
	return a, b
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// A stdio server takes its command, env and cwd from the flags, and adding
// one that can't start says why.
func TestCommandServer(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	os.MkdirAll(filepath.Join(home, "work"), 0o700)
	t.Chdir(filepath.Join(home, "work"))
	shellEnv := stdio.ShellEnv
	stdio.ShellEnv = func() []string { return []string{"PATH=/usr/bin:/bin"} }
	t.Cleanup(func() { stdio.ShellEnv = shellEnv })
	path, srv := served(t, &config.Config{Listen: config.DefaultListen})
	t.Cleanup(func() { srv.Close(context.Background()) })

	out := mustCLI(t, "server", "add", "--name", "local", "--command", "no-such-command --flag", "--env", "A=1", "--env", "B=two words;x", "--cwd", ".")
	if !strings.Contains(out, "command not found: no-such-command") {
		t.Fatalf("add:\n%s", out)
	}
	cfg, err := config.Read(path)
	if err != nil {
		t.Fatal(err)
	}
	local := cfg.Server("local")
	if local.Command != "no-such-command --flag" || local.Cwd != "~/work" || !maps.Equal(local.Env, map[string]string{"A": "1", "B": "two words;x"}) {
		t.Fatalf("saved %+v", local)
	}
	if out := mustCLI(t, "server", "edit", "--server", "local", "--env", "A=1", "--env", "B=two words;x"); out != "nothing to change\n" {
		t.Fatalf("same env: %q", out)
	}
	if _, err := runCLI(t, "server", "edit", "--server", "local", "--env", "1A=x"); err == nil || !strings.Contains(err.Error(), `"1A" is not a variable name`) {
		t.Fatalf("bad env name: %v", err)
	}
	if out := mustCLI(t, "status"); !strings.Contains(out, "local  stdio  -  command not found: no-such-command") {
		t.Fatalf("status:\n%s", out)
	}
	// The default folder leaves cwd out of the file.
	mustCLI(t, "server", "edit", "--server", "local", "--cwd", "~")
	if cfg, err = config.Read(path); err != nil {
		t.Fatal(err)
	}
	if local := cfg.Server("local"); local.Cwd != "" {
		t.Fatalf("cleared %+v", local)
	}
	// An empty --cwd goes back to home and an empty --env clears the
	// variables, in either spelling; edits without them keep both.
	for i, args := range [][]string{{"--cwd", "", "--env", ""}, {"--cwd=", "--env="}} {
		mustCLI(t, "server", "edit", "--server", "local", "--cwd", ".", "--env", "A=1")
		if out := mustCLI(t, "server", "edit", "--server", "local", "--icon", strconv.Itoa(i)); !strings.HasPrefix(out, "changed local\n") {
			t.Fatalf("icon: %q", out)
		}
		if local := must(config.Read(path)).Server("local"); local.Cwd != "~/work" || !maps.Equal(local.Env, map[string]string{"A": "1"}) {
			t.Fatalf("an edit without --cwd or --env changed them: %+v", local)
		}
		if out := mustCLI(t, append([]string{"server", "edit", "--server", "local"}, args...)...); !strings.HasPrefix(out, "changed local\n") {
			t.Fatalf("%v: %q", args, out)
		}
		if local := must(config.Read(path)).Server("local"); local.Cwd != "" || local.Env != nil {
			t.Fatalf("%v saved %+v", args, local)
		}
		if out := mustCLI(t, append([]string{"server", "edit", "--server", "local"}, args...)...); out != "nothing to change\n" {
			t.Fatalf("%v again: %q", args, out)
		}
	}
}

// settings reads the listen address from status, and with --listen writes it
// to the config, to apply after a restart.
func TestSettings(t *testing.T) {
	path := daemon(t, &config.Config{Listen: config.DefaultListen})
	var tools []string
	served := http.DefaultTransport
	http.DefaultTransport = routeTransport(func(r *http.Request) (*http.Response, error) {
		var call struct {
			Params struct{ Name string } `json:"params"`
		}
		body, _ := io.ReadAll(r.Body)
		if json.Unmarshal(body, &call) == nil && call.Params.Name != "" {
			tools = append(tools, call.Params.Name)
		}
		r.Body = io.NopCloser(strings.NewReader(string(body)))
		return served.RoundTrip(r)
	})
	t.Cleanup(func() { http.DefaultTransport = served })
	if out := mustCLI(t, "settings"); out != "listen "+config.DefaultListen+"\n" || slices.Contains(tools, "set_settings") {
		t.Errorf("settings = %q, calling %v", out, tools)
	}
	// The address in use, then the saved one.
	pending := "listen " + config.DefaultListen + "\nlisten 0.0.0.0:7777: restart to apply\n"
	if out := mustCLI(t, "settings", "--listen", "0.0.0.0:7777"); out != pending {
		t.Errorf("settings --listen = %q", out)
	}
	if out := mustCLI(t, "settings"); out != pending {
		t.Errorf("settings after --listen = %q", out)
	}
	if cfg, err := config.Load(path); err != nil || cfg.Listen != "0.0.0.0:7777" {
		t.Fatalf("config listen %v %v", cfg, err)
	}
	// An empty --listen goes back to the default, in either spelling.
	for _, args := range [][]string{{"--listen", ""}, {"--listen="}} {
		mustCLI(t, "settings", "--listen", "0.0.0.0:7777")
		if out := mustCLI(t, append([]string{"settings"}, args...)...); out != "listen "+config.DefaultListen+"\n" {
			t.Errorf("settings %v = %q", args, out)
		}
		if cfg, err := config.Load(path); err != nil || cfg.Listen != config.DefaultListen {
			t.Fatalf("config listen after %v: %v %v", args, cfg, err)
		}
	}
	if _, err := runCLI(t, "settings", "--listen", "0.0.0.0"); err == nil || !strings.Contains(err.Error(), "listen must be") {
		t.Errorf("bad listen: %v", err)
	}
	if out, _ := runCLI(t, "settings", "--help"); !strings.Contains(out, "--listen=ADDR") || !strings.Contains(out, "0.0.0.0:7777") {
		t.Errorf("settings --help:\n%s", out)
	}
}

// A server the daemon is still checking reads as checking, not ready or signed out.
func TestStatusShowsChecking(t *testing.T) {
	_, srv := served(t, &config.Config{Listen: config.DefaultListen})
	shellEnv := stdio.ShellEnv
	stdio.ShellEnv = func() []string { return []string{"PATH=/usr/bin:/bin"} }
	t.Cleanup(func() { stdio.ShellEnv = shellEnv; srv.Close(context.Background()) })
	mustCLI(t, "server", "add", "--name", "slow", "--command", "sleep 60")
	if out := mustCLI(t, "status"); !strings.Contains(out, "slow  stdio  -  checking") {
		t.Fatalf("status:\n%s", out)
	}
}

// The export help says what docs/harnesses.md says: only a foreign key with a
// CoatCheck server's name is an error.
func TestExportHelp(t *testing.T) {
	out, _ := runCLI(t, "export", "--help")
	if !strings.Contains(strings.Join(strings.Fields(out), " "), "Other keys stay; one with a CoatCheck server's name is an error.") {
		t.Errorf("export --help:\n%s", out)
	}
}

// A change that was saved but left something undone says what, after the change.
func TestWarningPrinted(t *testing.T) {
	cfg := &config.Config{Listen: config.DefaultListen}
	if _, err := cfg.ReplaceServer("work", &config.Server{URL: "https://example.com/mcp"}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.ReplaceServer("other", &config.Server{URL: "https://example.com/other"}, nil); err != nil {
		t.Fatal(err)
	}
	path := daemon(t, cfg)
	store := vault.NewStore(config.Sessions(path))
	for _, name := range []string{"work", "other"} {
		if err := store.Save(cfg.Server(name).ID, &vault.Session{ResourceOrigin: "https://example.com:443", Token: &oauth2.Token{AccessToken: "session"}}); err != nil {
			t.Fatal(err)
		}
	}
	os.Chmod(config.Sessions(path), 0o500)
	t.Cleanup(func() { os.Chmod(config.Sessions(path), 0o700) })
	if out := mustCLI(t, "server", "remove", "--server", "work"); out != "removed work\n  the old sign-in could not be removed\n" {
		t.Errorf("remove = %q", out)
	}
	if out := mustCLI(t, "server", "edit", "--server", "other", "--url", "https://other.example/mcp"); !strings.HasPrefix(out, "changed other\n") || !strings.HasSuffix(out, "\n  the old sign-in could not be removed\n") {
		t.Errorf("edit = %q", out)
	}
}

// A signed-in server moved to a command is signed out, and edit says so.
func TestEditToCommandSignsOut(t *testing.T) {
	shellEnv := stdio.ShellEnv
	stdio.ShellEnv = func() []string { return []string{"PATH=/usr/bin:/bin"} }
	t.Cleanup(func() { stdio.ShellEnv = shellEnv })
	cfg := &config.Config{Listen: config.DefaultListen}
	if _, err := cfg.ReplaceServer("work", &config.Server{URL: "https://example.com/mcp"}, nil); err != nil {
		t.Fatal(err)
	}
	_, srv := servedWith(t, cfg, func(path string) {
		session := vault.NewSession(&oauth2.Config{}, &oauth2.Token{AccessToken: "session", TokenType: "Bearer", Expiry: time.Now().Add(time.Hour)})
		session.ResourceOrigin = vault.Origin("https://example.com/mcp")
		if err := vault.NewStore(config.Sessions(path)).Save(cfg.Server("work").ID, session); err != nil {
			t.Fatal(err)
		}
	})
	t.Cleanup(func() { srv.Close(context.Background()) })
	if out := mustCLI(t, "status"); !strings.Contains(out, "  signed in") {
		t.Fatalf("status before:\n%s", out)
	}
	if out := mustCLI(t, "server", "edit", "--server", "work", "--command", "no-such-command"); !strings.HasPrefix(out, "changed work\n  signed out\n") {
		t.Errorf("edit = %q", out)
	}
}

// A server's own icon shows in status; auto shows nothing.
func TestStatusShowsIcon(t *testing.T) {
	daemon(t, &config.Config{Listen: config.DefaultListen})
	mustCLI(t, "server", "add", "--name", "kb", "--url", "https://example.com/mcp", "--icon", "🐙")
	mustCLI(t, "server", "add", "--name", "plain", "--url", "https://example.com/other")
	out := mustCLI(t, "status")
	for line := range strings.Lines(out) {
		if strings.HasPrefix(line, "kb ") != strings.HasSuffix(line, "  🐙\n") || strings.Contains(line, "auto") {
			t.Errorf("status line %q", line)
		}
	}
	var st server.Status
	if err := json.Unmarshal([]byte(mustCLI(t, "status", "--json")), &st); err != nil || st.Servers[0].Icon != "🐙" || st.Servers[1].Icon != "auto" {
		t.Errorf("status --json = %+v %v", st.Servers, err)
	}
}
