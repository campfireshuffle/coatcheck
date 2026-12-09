package main

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRejectUnexpectedOperand(t *testing.T) {
	const config = "[servers.test]\nurl = 'https://example.com/mcp'\nprofiles = ['victim']\n"
	for _, args := range [][]string{
		{"remove", "test/victim", "unexpected", "--dry-run"},
		{"add", "test", "https://example.com/mcp", "-p", "new", "unexpected", "--dry-run"},
		{"status", "unexpected"},
		{"login", "test/victim", "--", "unexpected"},
		{"logout", "test/victim", "unexpected"},
		{"rm", "test/victim", "unexpected"},
		{"version", "unexpected"},
		{"--version", "unexpected"},
		{"-v", "unexpected"},
		{"remove", "--help", "test/victim", "unexpected"},
		{"--help", "unexpected"},
		{"help", "unexpected", "remove"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.toml")
			if err := os.WriteFile(path, []byte(config), 0600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("COATCHECK_CONFIG", path)
			out, err := runCLI(args...)
			if err == nil || !strings.Contains(out, `unexpected argument "unexpected"`) || strings.Contains(out, "daemon request:") {
				t.Errorf("want operand error without a daemon request; got %v, %q", err, out)
			}
			got, err := os.ReadFile(path)
			if err != nil || string(got) != config {
				t.Errorf("config changed: %v, %q", err, got)
			}
		})
	}

	useInvalidCLIConfig(t)
	out, err := runCLI("status", "--help", "--unknown")
	if err == nil || !strings.Contains(out, "flag provided but not defined: -unknown") {
		t.Errorf("want unknown flag error before help; got %v, %q", err, out)
	}
	for _, name := range []string{"serve", "ui"} {
		out, err := runCLI(name, "unexpected")
		if err == nil || !strings.Contains(out, `unexpected argument "unexpected"`) {
			t.Errorf("%s: want operand error before reading config; got %v, %q", name, err, out)
		}
	}
}

func TestCLIDaemonNotRunning(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	t.Setenv("COATCHECK_CONFIG", path)
	t.Setenv("COATCHECK_CLI_OFFLINE", "1")
	for _, args := range [][]string{{"add", "example", "https://example.com/mcp"}, {"status"}} {
		out, err := runCLI(args...)
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 {
			t.Fatalf("%v: want exit 1, got %v", args, err)
		}
		const want = "CoatCheck isn't running — start it with: coatcheck serve  (or: brew services start coatcheck)\n"
		if out != want {
			t.Errorf("%v: output = %q, want %q", args, out, want)
		}
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("offline add wrote config: %v", err)
	}
}

func TestCLIHelp(t *testing.T) {
	useInvalidCLIConfig(t)
	for _, tc := range []struct {
		name    string
		purpose string
		flags   []string
	}{
		{"serve", "Run the router", nil},
		{"status", "Show servers", nil},
		{"add", "Add a server", []string{"-p, --profile profile", "-d, --dry-run"}},
		{"remove", "Remove a server", []string{"-d, --dry-run"}},
		{"rm", "Remove a server", []string{"-d, --dry-run"}},
		{"login", "Sign in to a server", nil},
		{"logout", "Forget the sign-in", nil},
		{"export", "Print MCP JSON", []string{"-p, --profile profile", "-f, --file path", "-o, --overwrite", "-d, --dry-run"}},
		{"ui", "Open the web UI", nil},
		{"version", "Print the version", nil},
	} {
		for _, args := range [][]string{{tc.name, "--help"}, {tc.name, "-h"}, {"help", tc.name}} {
			t.Run(strings.Join(args, " "), func(t *testing.T) {
				out, err := runCLI(args...)
				if err != nil || !strings.HasPrefix(out, tc.purpose) || strings.Count(out, "Example: coatcheck ") != 1 {
					t.Errorf("want successful help with purpose and example; got %v, %q", err, out)
				}
				for _, option := range append(tc.flags, "-h, --help") {
					if strings.Count(out, "  "+option) != 1 {
						t.Errorf("want one entry for %q; got %q", option, out)
					}
				}
				if strings.Count(out, "\n  -") != len(tc.flags)+1 {
					t.Errorf("unexpected flag entries: %q", out)
				}
			})
		}
	}
	for _, arg := range []string{"help", "--help", "-h"} {
		out, err := runCLI(arg)
		if err != nil || !strings.Contains(out, "Commands:") {
			t.Errorf("%s: want successful root help; got %v, %q", arg, err, out)
		}
	}
}

func TestCLIFlagOrder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new.toml")
	t.Setenv("COATCHECK_CONFIG", path)
	for _, args := range [][]string{
		{"add", "--dry-run", "test", "https://example.com/mcp", "--profile=new"},
		{"add", "test", "https://example.com/mcp", "-p", "new", "-d"},
	} {
		out, err := runCLI(args...)
		if err != nil || !strings.HasPrefix(out, "would add test → ") {
			t.Errorf("want dry-run success for %v; got %v, %q", args, err, out)
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("want no saved config after dry-run, stat got %v", err)
		}
	}
}

func useInvalidCLIConfig(t *testing.T) {
	t.Helper()
	// Prevent a parser regression from opening a browser or binding a port.
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("invalid config"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("COATCHECK_CONFIG", path)
}

func runCLI(args ...string) (string, error) {
	cmd := exec.Command(os.Args[0], append([]string{"-test.run=^TestCLIProcess$", "--"}, args...)...)
	cmd.Env = append(os.Environ(), "COATCHECK_CLI_TEST=1", "GORACE=atexit_sleep_ms=0")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestCLIProcess(t *testing.T) {
	if os.Getenv("COATCHECK_CLI_TEST") != "1" {
		return
	}
	os.Args = os.Args[2:]
	os.Args[0] = "coatcheck"
	http.DefaultTransport = daemonRecorder{}
	if os.Getenv("COATCHECK_CLI_OFFLINE") == "1" {
		http.DefaultTransport = routeTransport(func(*http.Request) (*http.Response, error) {
			return nil, errors.New("connection refused")
		})
	}
	main()
	os.Exit(0)
}

type daemonRecorder struct{}

func (daemonRecorder) RoundTrip(req *http.Request) (*http.Response, error) {
	fmt.Fprintln(os.Stderr, "daemon request:", req.Method, req.URL.Path)
	return &http.Response{StatusCode: http.StatusNoContent, Body: http.NoBody}, nil
}
