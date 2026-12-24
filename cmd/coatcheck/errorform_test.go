package main

// The error-form check: see verification/errorform/README.md.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/alecthomas/kong"
	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/server"
	"github.com/campfireshuffle/coatcheck/internal/skills"
	"github.com/campfireshuffle/coatcheck/internal/vault"
	"github.com/mattn/go-shellwords"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// formListen is the address the check's configs name. Nothing binds it:
// the harness answers it in process.
const formListen = "127.0.0.1:19760"

// sample is one message CoatCheck answered, with where it came from.
type sample struct {
	source string // the file that builds the message
	input  string // what the user did, in their words
	line   string // the message as the user sees it
}

// formRun collects every sample of one run.
type formRun struct {
	samples []sample
	servers []string // the configured server names, which may lead a message
}

func (r *formRun) add(source, input, line string) {
	r.samples = append(r.samples, sample{source, input, strings.TrimRight(line, "\n")})
}

// cli runs a command line and records the line main prints for its error.
func (r *formRun) cli(t *testing.T, source string, args ...string) {
	t.Helper()
	_, err := runCLI(t, args...)
	if err == nil {
		t.Errorf("errorform: %q was not refused; the table is out of date", strings.Join(args, " "))
		return
	}
	r.add(source, "coatcheck "+strings.Join(args, " "), errorLine(err))
}

// knownTags are today's violations, each tagged with its finding. A tagged
// line still prints on every run; ERRORFORM_UNTAG=1 fails on them too.
var knownTags = map[string]func(line string) bool{}

// tagOf is the tag that excuses line, or "".
func tagOf(line string) string {
	for tag, matches := range knownTags {
		if matches(line) {
			return tag
		}
	}
	return ""
}

// The rules. Each returns what is wrong with line, or "".
var (
	serverWord = regexp.MustCompile(`^server [a-z0-9][a-z0-9-]*$`)
	// brewCommands are the brew commands a next: may name.
	brewCommands = []string{"brew services start coatcheck", "brew services restart coatcheck", "brew upgrade coatcheck"}
	// byHand is the one "(or …)" that is not a command: restarting the
	// daemon by hand, for one run in a terminal rather than by brew.
	byHand = map[string]string{"brew services restart coatcheck": "stop and rerun coatcheck serve"}
)

// cliParser is the CLI's own Kong model, the one run uses, that prints
// nothing and never exits.
func cliParser() (*kong.Kong, error) {
	return newParser(kong.Writers(io.Discard, io.Discard), kong.Exit(func(int) {}))
}

// commandError says why command is not one a user can run: a brew command
// from brewCommands, or coatcheck with a command path and flags the CLI
// parses, as the shell reads them (an empty --env="" is empty), and nothing
// after them. "" when it is.
func commandError(command string) string {
	words, err := shellwords.NewParser().Parse(command)
	switch {
	case err != nil:
		return fmt.Sprintf("%q does not read as a shell command: %v", command, err)
	case strings.Join(strings.Fields(command), " ") != command || len(words) == 0:
		return fmt.Sprintf("%q is not spaced as a command", command)
	case words[0] == "brew":
		if !slices.Contains(brewCommands, command) {
			return fmt.Sprintf("%q is not one of %q", command, brewCommands)
		}
		return ""
	case words[0] != "coatcheck":
		return fmt.Sprintf("%q starts with neither coatcheck nor brew", command)
	}
	parser, err := cliParser()
	if err != nil {
		return err.Error()
	}
	ctx, err := parser.Parse(words[1:])
	switch {
	case err != nil:
		return fmt.Sprintf("%q does not parse: %v", command, err)
	case ctx.Selected() == nil:
		return fmt.Sprintf("%q names no command", command)
	}
	return ""
}

// nextError says what is wrong with the text after "next: ": one command,
// or one command and "(or <command>)", or brew's restart and "(or stop and
// rerun coatcheck serve)" (byHand).
func nextError(next string) string {
	commands := []string{next}
	if first, alt, found := strings.Cut(next, " (or "); found {
		alt, closed := strings.CutSuffix(alt, ")")
		if !closed {
			return fmt.Sprintf("%q has an unclosed (or", next)
		}
		commands = []string{first, alt}
		if hand, ok := byHand[first]; ok && alt == hand {
			commands = []string{first}
		}
	}
	for _, c := range commands {
		if e := commandError(c); e != "" {
			return e
		}
	}
	return ""
}

// libraryTexts are dependency errors CoatCheck can reach; none may stand
// alone as the problem.
func libraryTexts() []string {
	_, shellErr := shellwords.NewParser().Parse(`"`)
	return []string{shellErr.Error(), fs.ErrNotExist.Error(), fs.ErrPermission.Error(), io.EOF.Error(), io.ErrUnexpectedEOF.Error(),
		context.DeadlineExceeded.Error(), context.Canceled.Error(), "invalid character", "unexpected end of JSON input", "toml: ",
		"open ", "dial tcp", "Post \"", "Get \"", "parse \""}
}

// commandPaths are Kong's command paths, such as "server add", which Kong
// puts before a refusal.
func commandPaths(t *testing.T) []string {
	parser, err := cliParser()
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	var walk func(n *kong.Node)
	walk = func(n *kong.Node) {
		for _, c := range n.Children {
			paths = append(paths, c.Path())
			walk(c)
		}
	}
	walk(parser.Model.Node)
	return paths
}

func formViolations(line string, servers, commands, library []string) []string {
	var v []string
	if strings.ContainsAny(line, "\n\r") {
		v = append(v, "more than one line")
	}
	rest, prefixed := strings.CutPrefix(line, "coatcheck: ")
	if !prefixed {
		v = append(v, "no coatcheck: prefix")
	}
	if strings.Contains(rest, "coatcheck: ") {
		v = append(v, "more than one coatcheck: prefix")
	}
	problem := rest
	if strings.TrimSpace(strings.TrimSuffix(rest, ":")) == "" {
		v = append(v, "no problem")
	}
	if segment, after, found := strings.Cut(rest, ": "); found {
		switch {
		case slices.Contains(servers, segment):
			problem = after
			if strings.TrimSpace(after) == "" {
				v = append(v, "no problem")
			}
		case slices.Contains(commands, segment):
			v = append(v, "command prefix "+segment+":")
		}
	}
	for _, segment := range strings.Split(rest, ": ") {
		// "server names: …" is the rule for names, not a server.
		if serverWord.MatchString(segment) && segment != "server names" {
			v = append(v, "\"server <name>:\" wording")
			break
		}
	}
	for _, s := range []string{rest, problem} {
		if first, _ := utf8.DecodeRuneInString(s); unicode.IsUpper(first) {
			v = append(v, "capital start")
			break
		}
	}
	for _, lib := range library {
		if strings.HasPrefix(problem, lib) {
			v = append(v, "bare library error "+fmt.Sprintf("%q", lib))
			break
		}
	}
	if i := strings.Index(rest, "next:"); i >= 0 {
		if !strings.HasSuffix(rest[:i], "; ") {
			v = append(v, "next: not after \"; \"")
		}
		if e := nextError(strings.TrimPrefix(rest[i:], "next: ")); e != "" {
			v = append(v, "next: not followed by a coatcheck or brew command ("+e+")")
		}
	}
	return v
}

// TestErrorForm drives every refusal path in its table and checks each
// message's form.
func TestErrorForm(t *testing.T) {
	r := &formRun{servers: []string{"notes", "skills", "local", "broken", "solo", "keyed", "bare", "unregistered"}}
	t.Run("cli", func(t *testing.T) { formCLI(t, r) })
	t.Run("sign-in", func(t *testing.T) { formSignIn(t, r) })
	t.Run("daemon", func(t *testing.T) { formDaemon(t, r) })
	t.Run("export", func(t *testing.T) { formExport(t, r) })
	t.Run("admin", func(t *testing.T) { formAdmin(t, r) })
	t.Run("http", func(t *testing.T) { formHTTP(t, r) })

	commands, library := commandPaths(t), libraryTexts()
	untag := os.Getenv("ERRORFORM_UNTAG") != ""
	reach := map[string]map[string]bool{}
	failed, tagged := 0, 0
	for _, s := range r.samples {
		if reach[s.source] == nil {
			reach[s.source] = map[string]bool{}
		}
		reach[s.source][s.line] = true
		v := formViolations(s.line, r.servers, commands, library)
		if len(v) == 0 {
			continue
		}
		if tag := tagOf(s.line); tag != "" && !untag {
			tagged++
			t.Logf("TAGGED %s: %q\n    input: %s\n    source: %s\n    breaks: %s", tag, s.line, s.input, s.source, strings.Join(v, ", "))
			continue
		}
		failed++
		t.Errorf("VIOLATION %q\n    input: %s\n    source: %s\n    breaks: %s", s.line, s.input, s.source, strings.Join(v, ", "))
	}
	var sources []string
	total := 0
	for source := range reach {
		sources = append(sources, source)
		total += len(reach[source])
	}
	sort.Strings(sources)
	var b strings.Builder
	fmt.Fprintf(&b, "reach: %d samples, %d distinct messages, %d violations, %d tagged\n", len(r.samples), total, failed, tagged)
	for _, source := range sources {
		fmt.Fprintf(&b, "  %-34s %d\n", source, len(reach[source]))
	}
	if os.Getenv("ERRORFORM_LIST") != "" {
		for _, s := range r.samples {
			fmt.Fprintf(&b, "  [%s] %s\n      %s\n", s.source, s.input, s.line)
		}
	}
	fmt.Print(b.String())
}

// formConfig has one server of each kind and a profile.
func formConfig(t *testing.T) *config.Config {
	t.Helper()
	cfg := &config.Config{Listen: formListen}
	if _, err := cfg.SetProfile("work", config.Profile{}); err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.ReplaceServer("notes", &config.Server{URL: "https://example.com/mcp"}, []string{"work"}); err != nil {
		t.Fatal(err)
	}
	empty := t.TempDir()
	if _, err := cfg.ReplaceServer("skills", &config.Server{Dir: empty}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.ReplaceServer("local", &config.Server{Command: "/nonexistent/example-mcp"}, nil); err != nil {
		t.Fatal(err)
	}
	return cfg
}

// formCLI covers how a command line's own mistakes are refused: by Kong's
// parse and the env mapper, or by the daemon's checks of a tool's input.
func formCLI(t *testing.T, r *formRun) {
	daemon(t, formConfig(t))
	long := strings.Repeat("x", 65)
	kongCases := [][]string{
		{"status", "extra"},
		{"nosuch"},
		{"server", "add", "--bogus"},
		{"server", "remove"},
		{"server", "link", "--server", "notes"},
		{"sign-in"},
		{"sign-out"},
		{"profile", "remove"},
		{"server", "add", "--name", "a", "--command", "x", "--env"},
		{"server", "add", "--name", "a", "--url", "https://example.com/mcp", "--profile"},
		{"server", "add", "--name", "a", "--url", "https://example.com/mcp", "--dir", "/tmp"},
		{"status", "--json=maybe"},
	}
	for _, args := range kongCases {
		r.cli(t, "kong (via cmd/coatcheck/main.go run)", args...)
	}
	for _, args := range [][]string{
		{"server", "add", "--name", "a", "--command", "x", "--env", "novalue"},
		{"server", "edit", "--url", "https://example.com/mcp"},
		{"profile", "edit", "--name", "x"},
	} {
		r.cli(t, "cmd/coatcheck/main.go", args...)
	}
	r.cli(t, "cmd/coatcheck/export.go", "export", "--dry-run")
	for _, args := range [][]string{
		{"server", "add", "--name", "Notes", "--url", "https://example.com/mcp"},
		{"server", "add", "--name", "notes"},
		{"server", "add", "--url", "https://example.com/mcp"},
		{"server", "add", "--name", "a", "--url", "https://example.com/mcp", "--env", "A=1"},
		{"server", "add", "--name", "a", "--dir", "/tmp", "--cwd", "/tmp"},
		{"server", "add", "--name", "a", "--command", "x", "--env", "1=2"},
		{"server", "add", "--name", "a", "--url", "https://example.com/mcp", "--icon", long},
		{"server", "duplicate", "--server", "notes", "--name", "Copy"},
		{"profile", "add", "--icon", "x"},
		{"profile", "add", "--name", "Work"},
		{"profile", "add", "--name", "play", "--icon", long},
		{"profile", "edit", "--profile", "work", "--icon", long},
	} {
		r.cli(t, "internal/server/tools.go", args...)
	}
	for _, command := range []string{`x "y`, "x|y", "x > y", "   ", "A=1 x", "x &&y", `x \`} {
		r.cli(t, "internal/stdio/stdio.go (Words)", "server", "add", "--name", "a", "--command", command)
	}
	for _, url := range []string{"ftp://example.com", "https://u:p@example.com/mcp", "https://example.com/mcp?q=1", "https://example.com/mcp#f",
		"http://example.com/mcp", "https://example.com:0/mcp", "https://exa_mple.com/mcp", "https://[::1/mcp"} {
		r.cli(t, "internal/config/config.go (ValidateURL)", "server", "add", "--name", "a", "--url", url)
	}
	r.cli(t, "internal/config/config.go (listen)", "settings", "--listen", "example.com")
	r.cli(t, "internal/config/config.go (listen)", "settings", "--listen", "127.0.0.1:99999")
}

// formDaemon covers what the daemon refuses, and finding the daemon.
func formDaemon(t *testing.T, r *formRun) {
	daemon(t, formConfig(t))
	for _, args := range [][]string{
		{"server", "edit", "--server", "nosuch", "--name", "b"},
		{"server", "remove", "--server", "nosuch"},
		{"server", "duplicate", "--server", "nosuch"},
		{"server", "duplicate", "--server", "notes", "--name", "skills"},
		{"server", "link", "--server", "nosuch", "--profile", "work"},
		{"server", "link", "--server", "notes", "--profile", "nosuch"},
		{"server", "unlink", "--server", "notes", "--profile", "nosuch"},
		{"server", "add", "--name", "notes", "--url", "https://example.com/other"},
		{"server", "add", "--name", "a", "--url", "https://example.com/mcp", "--profile", "nosuch"},
		{"server", "add", "--name", "a", "--url", "http://" + formListen + "/v1/mcp/x"},
		{"server", "edit", "--server", "skills", "--name", "notes"},
		{"sign-in", "--server", "nosuch"},
		{"sign-out", "--server", "nosuch"},
		{"profile", "edit", "--profile", "nosuch", "--name", "x"},
		{"profile", "remove", "--profile", "nosuch"},
		{"profile", "add", "--name", "work"},
		{"export", "--profile", "nosuch"},
	} {
		r.cli(t, "internal/server/operations.go", args...)
	}

	// No daemon, a stopped one, another state's, another version's.
	path := filepath.Join(t.TempDir(), "config.toml")
	t.Setenv("COATCHECK_CONFIG", path)
	r.cli(t, "cmd/coatcheck/main.go", "status")
	os.MkdirAll(filepath.Dir(config.DaemonFile(path)), 0o700)
	os.WriteFile(config.DaemonFile(path), []byte("127.0.0.1:1\n"), 0o600)
	r.cli(t, "cmd/coatcheck/main.go", "profile", "add", "--name", "work")
	running(t, path, "127.0.0.1:7123")
	r.cli(t, "cmd/coatcheck/main.go", "serve")

	other := daemon(t, formConfig(t))
	mine := filepath.Join(t.TempDir(), "config.toml")
	t.Setenv("COATCHECK_CONFIG", mine)
	running(t, mine, formListen)
	r.cli(t, "cmd/coatcheck/main.go", "status")
	_ = other

	cliVersion, daemonVersion := version, server.Version
	version, server.Version = "0.4.0", "0.3.0"
	t.Cleanup(func() { version, server.Version = cliVersion, daemonVersion })
	daemon(t, formConfig(t))
	r.cli(t, "cmd/coatcheck/main.go", "status")
	version, server.Version = "0.3.0", "0.4.0"
	daemon(t, formConfig(t))
	r.cli(t, "cmd/coatcheck/main.go", "status")
	version, server.Version = cliVersion, daemonVersion

	// A daemon that takes the connection and never answers.
	hung, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer hung.Close()
	slow := filepath.Join(t.TempDir(), "config.toml")
	t.Setenv("COATCHECK_CONFIG", slow)
	running(t, slow, hung.Addr().String())
	previous := timeout[""]
	timeout[""] = 200 * time.Millisecond
	r.cli(t, "cmd/coatcheck/main.go", "status")
	timeout[""] = previous

	// A config that doesn't load.
	for name, breakIt := range map[string]func(path string){
		"missing": func(path string) { os.Remove(path) },
		"invalid": func(path string) { os.WriteFile(path, []byte("listen = ["), 0o600) },
		"admin":   func(path string) { os.WriteFile(path, []byte("[admin]\n"), 0o600) },
		"unknown": func(path string) { os.WriteFile(path, []byte("colour = 'red'\n"), 0o600) },
		"shape":   func(path string) { os.WriteFile(path, []byte("servers = 3\n"), 0o600) },
	} {
		breakIt(daemon(t, formConfig(t)))
		_, err := runCLI(t, "profile", "add", "--name", "x")
		if err == nil {
			t.Errorf("errorform: a %s config was not refused", name)
			continue
		}
		r.add("internal/config/config.go (load)", "coatcheck profile add with a "+name+" config.toml", errorLine(err))
	}
	// A hand-edited config that breaks a rule.
	const id1, id2 = "01890a5d-ac96-774b-bcce-b302099a8057", "01890a5d-ac96-774b-acce-b302099a8057"
	for name, body := range map[string]string{
		"two sources":      "[[servers]]\nid = '" + id1 + "'\nname = 'notes'\nurl = 'https://example.com/mcp'\ndir = '/tmp'\n",
		"no source":        "[[servers]]\nid = '" + id1 + "'\nname = 'notes'\n",
		"env on a url":     "[[servers]]\nid = '" + id1 + "'\nname = 'notes'\nurl = 'https://example.com/mcp'\nenv = {A = '1'}\n",
		"bad command":      "[[servers]]\nid = '" + id1 + "'\nname = 'notes'\ncommand = 'x|y'\n",
		"bad quote":        "[[servers]]\nid = '" + id1 + "'\nname = 'notes'\ncommand = 'x \"y'\n",
		"bad env":          "[[servers]]\nid = '" + id1 + "'\nname = 'notes'\ncommand = 'x'\nenv = {1 = '2'}\n",
		"relative cwd":     "[[servers]]\nid = '" + id1 + "'\nname = 'notes'\ncommand = 'x'\ncwd = 'rel'\n",
		"bad url":          "[[servers]]\nid = '" + id1 + "'\nname = 'notes'\nurl = 'ftp://example.com'\n",
		"no id":            "[[servers]]\nname = 'notes'\nurl = 'https://example.com/mcp'\n",
		"bad id":           "[[servers]]\nid = 'x'\nname = 'notes'\nurl = 'https://example.com/mcp'\n",
		"same suffix":      "[[servers]]\nid = '" + id1 + "'\nname = 'notes'\nurl = 'https://example.com/mcp'\n[[servers]]\nid = '" + id2 + "'\nname = 'solo'\nurl = 'https://example.com/mcp'\n",
		"bad name":         "[[servers]]\nid = '" + id1 + "'\nname = 'Notes'\nurl = 'https://example.com/mcp'\n",
		"same name":        "[[servers]]\nid = '" + id1 + "'\nname = 'notes'\nurl = 'https://example.com/mcp'\n[[servers]]\nid = '01890a5d-ac96-774b-bcce-b302099a8058'\nname = 'notes'\nurl = 'https://example.com/mcp'\n",
		"long icon":        "[[servers]]\nid = '" + id1 + "'\nname = 'notes'\nurl = 'https://example.com/mcp'\nicon = '" + strings.Repeat("x", 65) + "'\n",
		"profile no id":    "[[profiles]]\nname = 'work'\n",
		"profile bad name": "[[profiles]]\nid = '" + id1 + "'\nname = 'Work'\n",
		"profile bad icon": "[[profiles]]\nid = '" + id1 + "'\nname = 'work'\nicon = '" + strings.Repeat("x", 65) + "'\n",
		"profile stranger": "[[profiles]]\nid = '" + id1 + "'\nname = 'work'\nservers = ['" + id2 + "']\n",
		"bad listen":       "listen = 'example.com'\n",
	} {
		path := daemon(t, formConfig(t))
		os.WriteFile(path, []byte(body), 0o600)
		_, err := runCLI(t, "profile", "add", "--name", "x")
		if err == nil {
			t.Errorf("errorform: a config with %s was not refused", name)
			continue
		}
		r.add("internal/config/config.go (validate)", "coatcheck profile add with a config.toml with "+name, errorLine(err))
	}

	// status prints the config's problem to stderr, apart from the table.
	for name, content := range map[string]string{"invalid": "listen = [", "missing": ""} {
		cfgPath, srv := served(t, formConfig(t))
		ctx, cancel := context.WithCancel(context.Background())
		if err := srv.Watch(ctx); err != nil {
			t.Fatal(err)
		}
		if content == "" {
			os.Remove(cfgPath)
		} else {
			os.WriteFile(cfgPath, []byte(content), 0o600)
		}
		// Wait for the daemon to see the change, an event status reports.
		for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			var st server.Status
			json.Unmarshal([]byte(mustCLI(t, "status", "--json")), &st)
			if st.ConfigError != "" {
				for _, line := range stderrLines(t, "status") {
					r.add("cmd/coatcheck/main.go (status stderr)", "coatcheck status with a "+name+" config.toml", line)
				}
				break
			}
			if time.Now().After(deadline) {
				t.Errorf("errorform: the %s config never showed in status", name)
				break
			}
		}
		cancel()
	}
}

// stderrLines runs the CLI and returns the lines it printed to stderr,
// what the user reads apart from the output.
func stderrLines(t *testing.T, args ...string) []string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	devNull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer devNull.Close()
	stdout, stderr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = devNull, w
	runErr := run(args, kong.Exit(func(int) {}))
	os.Stdout, os.Stderr = stdout, stderr
	w.Close()
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	if runErr != nil {
		t.Fatalf("%v: %v", args, runErr)
	}
	if len(out) == 0 {
		t.Fatalf("%v printed nothing to stderr", args)
	}
	return strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
}

// formExport covers the export guards on the harness's file.
func formExport(t *testing.T, r *formRun) {
	daemon(t, formConfig(t))
	dir := t.TempDir()
	for name, content := range map[string]string{
		"invalid.json":    "{",
		"array.json":      "[]",
		"twice.json":      `{"a": 1, "a": 2}`,
		"servers.json":    `{"mcpServers": []}`,
		"foreign.json":    `{"mcpServers": {"notes": {"url": "https://example.com/mcp"}}}`,
		"innertwice.json": `{"mcpServers": {"x": {}, "x": {}}}`,
	} {
		path := filepath.Join(dir, name)
		os.WriteFile(path, []byte(content), 0o600)
		r.cli(t, "cmd/coatcheck/export.go", "export", "--path", path)
	}
	link := filepath.Join(dir, "link.json")
	os.Symlink(filepath.Join(dir, "gone.json"), link)
	r.cli(t, "cmd/coatcheck/export.go", "export", "--path", link)
	r.cli(t, "cmd/coatcheck/export.go", "export", "--path", filepath.Join(dir, "no", "such", "mcp.json"))
	folder := filepath.Join(dir, "folder.json")
	os.Mkdir(folder, 0o700)
	r.cli(t, "cmd/coatcheck/export.go", "export", "--path", folder)
	// A daemon whose export carries no order.
	olderDaemon(t, "")
	r.cli(t, "cmd/coatcheck/export.go", "export", "--path", filepath.Join(dir, "mcp.json"))
}

// piped runs a command line with input on stdin, as a secret is piped in,
// and records the line main prints for its error.
func (r *formRun) piped(t *testing.T, source, input string, args ...string) {
	t.Helper()
	_, err := runPiped(t, input, args...)
	if err == nil {
		t.Errorf("errorform: %q was not refused; the table is out of date", strings.Join(args, " "))
		return
	}
	r.add(source, "coatcheck "+strings.Join(args, " ")+" (stdin "+fmt.Sprintf("%d", len(input))+" bytes)", errorLine(err))
}

// formSignIn covers the refusals of the sign-in fields and secrets: the
// secret flags, a sign-in that needs a field set first, a hand-edited
// sign-in field, the admin tool's secret fields, and an API key server
// with no key.
func formSignIn(t *testing.T, r *formRun) {
	cfg := formConfig(t)
	for name, url := range map[string]string{"bare": challenging(t), "unregistered": registrationless(t)} {
		if _, err := cfg.ReplaceServer(name, &config.Server{URL: url}, nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := cfg.ReplaceServer("keyed", &config.Server{URL: "https://example.com/keyed", SignIn: config.SignIn{APIKey: "X-Api-Key"}}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.ReplaceServer("oauth", &config.Server{URL: "https://example.com/oauth", SignIn: config.SignIn{ClientID: "app"}}, nil); err != nil {
		t.Fatal(err)
	}
	// A client secret bound to another authorization server than the one
	// the sign-in finds: the sign-in stops before the browser.
	as := strings.TrimSuffix(registrationless(t), "/mcp")
	rebound := &config.Server{URL: challenging(t), SignIn: config.SignIn{ClientID: "app", AuthorizationServer: as}}
	if _, err := cfg.ReplaceServer("rebound", rebound, nil); err != nil {
		t.Fatal(err)
	}
	path := daemon(t, cfg)
	if out, err := runPiped(t, "cs", "server", "edit", "--server", "rebound", "--client-secret"); err != nil {
		t.Fatalf("set the client secret: %v\n%s", err, out)
	}
	owner := vault.Owner{Origin: vault.Origin(rebound.URL), ClientID: "app"}
	if err := vault.NewStore(config.Sessions(path)).BindIssuer(cfg.Server("rebound").ID, owner, "cs", "https://other.example.com"); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"server", "edit", "--server", "notes", "--client-secret", "--api-key"},
		{"server", "edit", "--server", "notes", "--api-key", "--client-id", "app"},
		{"server", "edit", "--server", "notes", "--api-key-header", "X-Key", "--client-id", "app"},
		{"server", "edit", "--server", "notes", "--api-key", "--api-key-header="},
	} {
		r.piped(t, "internal/server/operations.go (secrets)", "k", args...)
	}
	r.piped(t, "internal/server/operations.go (secrets)", "cs", "server", "add", "--name", "a", "--url", "https://example.com/mcp", "--client-secret")
	r.cli(t, "kong (via cmd/coatcheck/main.go run)", "server", "edit", "--server", "notes", "--client-secret", "value")
	r.piped(t, "cmd/coatcheck/main.go (secret flags)", "", "server", "edit", "--server", "keyed", "--api-key")
	r.piped(t, "cmd/coatcheck/main.go (secret flags)", strings.Repeat("x", 64<<10+1), "server", "edit", "--server", "keyed", "--api-key")
	r.piped(t, "internal/server/operations.go (secrets)", "cs", "server", "edit", "--server", "notes", "--client-secret")
	r.piped(t, "internal/server/operations.go (secrets)", "cs", "server", "edit", "--server", "local", "--client-secret")
	r.cli(t, "internal/server/operations.go (secrets)", "sign-in", "--server", "keyed")
	r.cli(t, "cmd/coatcheck/main.go (sign-in)", "sign-in", "--server", "bare")
	r.cli(t, "cmd/coatcheck/main.go (sign-in)", "sign-in", "--server", "unregistered")
	r.cli(t, "cmd/coatcheck/main.go (sign-in)", "sign-in", "--server", "rebound")
	// A secret whose field the server's own field excludes: the next step
	// clears that field too.
	r.piped(t, "internal/server/operations.go (secrets)", "cs", "server", "edit", "--server", "keyed", "--client-secret")

	// A hand-edited config with a sign-in field that breaks a rule.
	const id = "01890a5d-ac96-774b-bcce-b302099a8057"
	server := "[[servers]]\nid = '" + id + "'\nname = 'notes'\n"
	url := "url = 'https://example.com/mcp'\n"
	for name, body := range map[string]string{
		"a client on a folder":            server + "dir = '/tmp'\nclient_id = 'c'\n",
		"a key and a client":              server + url + "api_key = 'Authorization'\nclient_id = 'c'\n",
		"a key header with a space":       server + url + "api_key = 'X Key'\n",
		"a key header HTTP sets":          server + url + "api_key = 'Host'\n",
		"a client with a control":         server + url + "client_id = \"a\\u0001\"\n",
		"a scope with a space":            server + url + "scopes = ['a b']\n",
		"a key header MCP sets":           server + url + "api_key = 'Mcp-Session-Id'\n",
		"an authorization server on http": server + url + "authorization_server = 'http://as.example.com'\n",
	} {
		path := daemon(t, formConfig(t))
		os.WriteFile(path, []byte(body), 0o600)
		_, err := runCLI(t, "profile", "add", "--name", "x")
		if err == nil {
			t.Errorf("errorform: a config with %s was not refused", name)
			continue
		}
		r.add("internal/config/config.go (sign-in fields)", "coatcheck profile add with a config.toml with "+name, errorLine(err))
	}

	// The admin tool's secret fields.
	daemon(t, cfg)
	client := mcp.NewClient(&mcp.Implementation{Name: "errorform", Version: "dev"}, nil)
	session, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: "http://" + formListen + "/v1/admin/mcp", MaxRetries: -1, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	for _, args := range []any{
		map[string]any{"server": "local", "client_secret": "cs"},
		map[string]any{"name": "a", "url": "https://example.com/mcp", "client_secret": "cs"},
		map[string]any{"name": "a", "url": "https://example.com/mcp", "client_id": "app", "api_key_value": "k"},
		map[string]any{"server": "oauth", "api_key_value": "k"},
		map[string]any{"server": "notes", "client_secret": 3},
		[]any{"notes"},
	} {
		input := fmt.Sprintf("admin MCP set_server %v", args)
		res, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "set_server", Arguments: args})
		if err != nil {
			r.add("admin MCP (JSON-RPC error)", input, "coatcheck: "+err.Error())
			continue
		}
		if !res.IsError {
			t.Errorf("errorform: %s was not refused", input)
			continue
		}
		var text []string
		for _, content := range res.Content {
			if tc, ok := content.(*mcp.TextContent); ok {
				text = append(text, tc.Text)
			}
		}
		r.add("internal/server (admin tool error, secrets)", input, "coatcheck: "+strings.Join(text, " "))
	}

	// An API key server with no key stored answers the harness itself.
	_, srv := served(t, cfg)
	req := httptest.NewRequest("POST", "/v1/mcp/keyed-"+config.Suffix(cfg.Server("keyed").ID), strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"x","version":"1"}}}`))
	req.Host = formListen
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)
	if w.Code < 400 {
		t.Errorf("errorform: an API key server with no key answered %d; the table is out of date", w.Code)
	}
	r.add("internal/proxy/proxy.go", fmt.Sprintf("POST to an API key server with no key (%d)", w.Code), w.Body.String())
}

// formAdmin calls the admin tools directly, as a harness does: a tool error
// is the line without coatcheck:, which the CLI adds.
func formAdmin(t *testing.T, r *formRun) {
	daemon(t, formConfig(t))
	client := mcp.NewClient(&mcp.Implementation{Name: "errorform", Version: "dev"}, nil)
	session, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: "http://" + formListen + "/v1/admin/mcp", MaxRetries: -1, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"set_server", map[string]any{"server": "nosuch", "name": "b"}},
		{"set_server", map[string]any{"name": "a"}},
		{"set_server", map[string]any{"name": "a", "dir": "relative/folder"}},
		{"set_server", map[string]any{"name": "a", "command": "x", "cwd": "relative"}},
		{"set_server", map[string]any{"name": "a", "url": "https://example.com/mcp", "dir": "/tmp"}},
		{"set_server", map[string]any{"name": "notes", "url": "https://example.com/other"}},
		{"set_server", map[string]any{"name": "a", "command": "x|y"}},
		{"set_server", map[string]any{"name": "a", "command": "x", "env": map[string]string{"1": "2"}}},
		{"set_server", map[string]any{"name": "a", "url": "https://example.com/mcp", "icon": strings.Repeat("🙂", 20)}},
		{"duplicate_server", map[string]any{"server": "nosuch"}},
		{"remove_server", map[string]any{"server": "nosuch"}},
		{"link", map[string]any{"server": "notes", "profile": "nosuch"}},
		{"link", map[string]any{"server": "nosuch", "profile": "work"}},
		{"set_profile", map[string]any{"profile": "nosuch", "name": "x"}},
		{"set_profile", map[string]any{"name": "work"}},
		{"set_profile", map[string]any{}},
		{"remove_profile", map[string]any{"profile": "nosuch"}},
		{"sign_in", map[string]any{"server": "nosuch"}},
		{"sign_out", map[string]any{"server": "nosuch"}},
		{"export", map[string]any{"profiles": []string{"nosuch"}}},
		{"set_settings", map[string]any{"listen": "example.com"}},
	} {
		input := fmt.Sprintf("admin MCP %s %v", c.tool, c.args)
		res, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: c.tool, Arguments: c.args})
		if err != nil {
			// A JSON-RPC error, which the CLI prints after coatcheck: too.
			r.add("admin MCP (JSON-RPC error)", input, "coatcheck: "+err.Error())
			continue
		}
		if !res.IsError {
			t.Errorf("errorform: %s was not refused", input)
			continue
		}
		var text []string
		for _, content := range res.Content {
			if tc, ok := content.(*mcp.TextContent); ok {
				text = append(text, tc.Text)
			}
		}
		// A tool error has no prefix of its own; one it has shows twice.
		r.add("internal/server (admin tool error)", input, "coatcheck: "+strings.Join(text, " "))
	}
}

// formHTTP covers the plain-text answers under /v1/. The MCP SDK's own
// answers on MCP endpoints are the documented exception and not sampled.
func formHTTP(t *testing.T, r *formRun) {
	// Local upstreams only: one that wants a sign-in, one that moved
	// elsewhere, and a closed port.
	unauthorized := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("WWW-Authenticate", "Bearer")
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer unauthorized.Close()
	moved := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://example.com/elsewhere", http.StatusTemporaryRedirect)
	}))
	defer moved.Close()
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	cfg := formConfig(t)
	for name, url := range map[string]string{"notes": unauthorized.URL + "/mcp", "solo": moved.URL + "/mcp", "broken": closed.URL + "/mcp"} {
		if _, err := cfg.ReplaceServer(name, &config.Server{URL: url}, nil); err != nil {
			t.Fatal(err)
		}
	}
	// serve loads each skills folder with the config, as config.Load does.
	for _, s := range cfg.Servers {
		if s.Dir != "" {
			var err error
			if s.Skills, err = skills.Load(s.Dir); err != nil {
				s.SkillsError = err.Error()
			}
		}
	}
	_, srv := served(t, cfg)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := srv.Watch(ctx); err != nil { // loads the skills folder, as serve does
		t.Fatal(err)
	}
	h := srv.Handler()
	endpoint := func(name string) string { return "/v1/mcp/" + name + "-" + config.Suffix(cfg.Server(name).ID) }
	initialize := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"x","version":"1"}}}`
	for _, c := range []struct {
		source, input, method, path, body string
		header                            map[string]string
	}{
		{"internal/server/server.go", "GET /v1/nope", "GET", "/v1/nope", "", nil},
		{"internal/server/server.go", "GET /v1/mcp/", "GET", "/v1/mcp/", "", nil},
		{"internal/server/server.go", "GET /v1/mcp/a/b", "GET", "/v1/mcp/a/b", "", nil},
		{"internal/server/server.go", "DELETE /v1/icons/example.com", "DELETE", "/v1/icons/example.com", "", nil},
		{"internal/server/server.go", "a request with Host: evil.example.com", "GET", "/v1/nope", "", map[string]string{"Host": "evil.example.com"}},
		{"internal/server/server.go", "a request with Origin: https://evil.example.com", "POST", "/v1/admin/mcp", "{}", map[string]string{"Origin": "https://evil.example.com"}},
		{"internal/server/server.go", "an icon fetched cross-site", "GET", "/v1/icons/example.com", "", map[string]string{"Sec-Fetch-Site": "cross-site"}},
		{"internal/icons/icons.go", "an icon of an unknown host", "GET", "/v1/icons/unknown.example.com", "", nil},
		{"internal/server/admin.go", "a page's tools/call without X-Coatcheck", "POST", "/v1/admin/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"status"}}`, map[string]string{"Origin": "http://" + formListen, "Content-Type": "application/json", "Accept": "application/json, text/event-stream"}},
		{"internal/proxy/proxy.go", "POST to an endpoint whose suffix routes nowhere", "POST", "/v1/mcp/gone-000000000000", initialize, nil},
		{"internal/proxy/proxy.go", "POST to a URL server before signing in", "POST", endpoint("notes"), initialize, nil},
		{"internal/proxy/proxy.go", "POST to a URL server whose upstream moved to another origin", "POST", endpoint("solo"), initialize, nil},
		{"internal/proxy/proxy.go", "POST to a URL server whose upstream is down", "POST", endpoint("broken"), initialize, nil},
		{"internal/server/server.go", "POST to a skills folder with no skill", "POST", endpoint("skills"), initialize, nil},
		{"internal/stdio/stdio.go", "POST tools/list to a stdio server without a session", "POST", endpoint("local"), `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, nil},
		{"internal/stdio/stdio.go", "GET a stdio server without a session", "GET", endpoint("local"), "", nil},
		{"internal/stdio/stdio.go", "a stale Mcp-Session-Id on a stdio server", "POST", endpoint("local"), initialize, map[string]string{"Mcp-Session-Id": "stale"}},
		{"internal/stdio/stdio.go", "initialize a stdio server whose command is missing", "POST", endpoint("local"), initialize, nil},
	} {
		req := httptest.NewRequest(c.method, c.path, strings.NewReader(c.body))
		req.Host = formListen
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		for k, v := range c.header {
			if k == "Host" {
				req.Host = v
				continue
			}
			req.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code < 400 {
			t.Errorf("errorform: %s answered %d; the table is out of date", c.input, w.Code)
			continue
		}
		r.add(c.source, c.input+fmt.Sprintf(" (%d)", w.Code), w.Body.String())
	}
	// A request body over the limit, to a URL server and to a stdio server.
	big := bytes.Repeat([]byte(" "), 16<<20+1)
	for _, name := range []string{"notes", "local"} {
		req := httptest.NewRequest("POST", endpoint(name), bytes.NewReader(big))
		req.Host = formListen
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		source := map[string]string{"notes": "internal/proxy/proxy.go", "local": "internal/stdio/stdio.go"}[name]
		r.add(source, fmt.Sprintf("a body over 16 MB to %s (%d)", name, w.Code), w.Body.String())
	}
}
