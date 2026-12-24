// Command coatcheck serves MCP servers at a local URL each.
package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/alecthomas/kong"
	"github.com/campfireshuffle/coatcheck/internal/auth"
	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/server"
	"github.com/campfireshuffle/coatcheck/internal/stdio"
	"github.com/campfireshuffle/coatcheck/web"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

var version = "dev"

var errDaemonNotRunning = errors.New("not running; next: coatcheck serve (or brew services start coatcheck)")

const description = "Sign in to MCP servers once, use them from every harness."

type cli struct {
	Help    helpFlag         `help:"Show help."`
	Version kong.VersionFlag `help:"Print the version."`

	Serve    serveCmd    `cmd:"" help:"Run the daemon."`
	Status   statusCmd   `cmd:"" help:"Show servers, profiles, endpoints and sign-in state."`
	Server   serverCmd   `cmd:"" help:"Add, change, copy and remove servers."`
	SignIn   signInCmd   `cmd:"" help:"Sign in to a server in your browser."`
	SignOut  signOutCmd  `cmd:"" help:"Forget the sign-in for a server."`
	Profile  profileCmd  `cmd:"" help:"Add, change and remove profiles."`
	Export   exportCmd   `cmd:"" help:"Print MCP JSON for your servers, or write it into a harness's file."`
	Settings settingsCmd `cmd:"" help:"Show or change settings, such as the address to listen on."`
	UI       uiCmd       `cmd:"" name:"ui" help:"Open the web UI."`
}

type serverCmd struct {
	Add       serverAddCmd       `cmd:"" help:"Add a server. It needs --name, and --url, --dir or --command."`
	Edit      serverEditCmd      `cmd:"" help:"Change a server. Options left out stay as they are."`
	Duplicate serverDuplicateCmd `cmd:"" help:"Copy a server into the same profiles. A copy of a sign-in server starts signed out, for a second account."`
	Remove    serverRemoveCmd    `cmd:"" help:"Remove a server and its sign-in."`
	Link      serverLinkCmd      `cmd:"" help:"Put a server in a profile."`
	Unlink    serverUnlinkCmd    `cmd:"" help:"Take a server out of a profile."`
}

type profileCmd struct {
	Add    profileAddCmd    `cmd:"" help:"Add a profile."`
	Edit   profileEditCmd   `cmd:"" help:"Rename a profile or change its icon."`
	Remove profileRemoveCmd `cmd:"" help:"Remove a profile. Its servers stay."`
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, errorLine(err))
		os.Exit(1)
	}
}

// errorLine is how the CLI prints err: with one coatcheck: prefix, even on a
// message that came with its own.
func errorLine(err error) string {
	return "coatcheck: " + strings.TrimPrefix(err.Error(), "coatcheck: ")
}

// newParser is the parser of coatcheck's command line.
func newParser(options ...kong.Option) (*kong.Kong, error) {
	return kong.New(&cli{}, append([]kong.Option{kong.Name("coatcheck"), kong.Description(description),
		kong.Vars{"version": version}, kong.ConfigureHelp(kong.HelpOptions{Compact: true}), kong.NoDefaultHelp(), kong.TypeMapper(reflect.TypeFor[map[string]string](), kong.MapperFunc(envMapper))}, options...)...)
}

func run(args []string, options ...kong.Option) error {
	parser, err := newParser(options...)
	if err != nil {
		return err
	}
	ctx, err := parser.Parse(args)
	if group, printed := usage(err); group {
		return printed
	}
	if err != nil {
		return unprefixed(err)
	}
	d := &admin{}
	if err := ctx.Run(d, parser); err != nil {
		return err
	}
	for _, warning := range d.warnings {
		fmt.Printf("  %s\n", warning)
	}
	return nil
}

// unprefixed is err without the command that Kong puts before a refusal
// of a command's Validate, such as "server add: ": errors name only a server.
func unprefixed(err error) error {
	var parseErr *kong.ParseError
	if !errors.As(err, &parseErr) {
		return err
	}
	for _, p := range parseErr.Context.Path {
		if p.Command != nil {
			if problem, cut := strings.CutPrefix(err.Error(), p.Command.Path()+": "); cut {
				return errors.New(problem)
			}
		}
	}
	return err
}

// helpFlag is --help. Options are only ever spelled out, so it has no -h.
type helpFlag bool

func (helpFlag) IgnoreDefault() {}

func (helpFlag) BeforeReset(ctx *kong.Context) error {
	if err := ctx.PrintUsage(false); err != nil {
		return err
	}
	ctx.Kong.Exit(0)
	return nil
}

// usage prints the help of a group run without its command, such as
// coatcheck or coatcheck server, when err says one is missing.
func usage(err error) (group bool, printed error) {
	var parseErr *kong.ParseError
	if !errors.As(err, &parseErr) || !strings.HasPrefix(err.Error(), "expected ") {
		return false, nil
	}
	if node := parseErr.Context.Selected(); node != nil && len(node.Children) == 0 {
		return false, nil
	}
	return true, parseErr.Context.PrintUsage(false)
}

type serveCmd struct{}

func (serveCmd) Run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return serve(ctx)
}

// serve runs the daemon until ctx ends, then empties the daemon file.
func serve(ctx context.Context) error {
	path, err := config.Path()
	if err != nil {
		return err
	}
	daemon, err := lock(config.DaemonFile(path))
	if err != nil {
		return err
	}
	defer daemon.Close()
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	l, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return err
	}
	address := config.Local(l.Addr().String())
	if err := daemon.Truncate(0); err != nil {
		return err
	}
	if _, err := daemon.WriteAt([]byte(address+"\n"), 0); err != nil {
		return err
	}
	auth.Version, server.Version = version, version
	defer daemon.Truncate(0)
	go stdio.ShellEnv() // read once, before the first command needs it
	srv := server.New(path, cfg, web.Dist())
	srv.ShowIcons()
	if err := srv.Watch(ctx); err != nil {
		return err
	}
	srv.CheckUpstreams()
	slog.Info("coatcheck listening", "addr", "http://"+address, "version", version)
	hs := &http.Server{Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second}
	served := make(chan error, 1)
	go func() { served <- hs.Serve(l) }()
	select {
	case err := <-served:
		return err
	case <-ctx.Done():
	}
	// Answer the calls in flight before closing their connections.
	closing, cancel := context.WithTimeout(context.Background(), closeWait)
	defer cancel()
	srv.Stop()
	answering, stopAnswering := context.WithTimeout(closing, answerWait)
	defer stopAnswering()
	hs.Shutdown(answering)
	hs.Close()
	if err := <-served; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	// Stop the stdio servers. A refresh in flight may have retired the old
	// refresh token: save the new one.
	return srv.Close(closing)
}

// closeWait bounds how long a stopping daemon waits for the answers to the
// calls in flight, refreshes in flight and stdio servers to stop.
// launchd kills a service 20 seconds after asking it to stop, so the wait
// ends well before that.
var closeWait = 15 * time.Second

// answerWait bounds the part of closeWait spent answering the calls in
// flight; a stdio call's answer waits for its child to stop.
var answerWait = 5 * time.Second

// lock opens the daemon file and locks it for as long as this process runs,
// so only one daemon uses a state. The running one's address is in the file.
func lock(path string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		f.Close()
		if !errors.Is(err, unix.EWOULDBLOCK) {
			return nil, err
		}
		raw, _ := os.ReadFile(path)
		if address := strings.TrimSpace(string(raw)); address != "" {
			return nil, fmt.Errorf("already running at http://%s", address)
		}
		return nil, errors.New("already running")
	}
	return f, nil
}

// admin calls the running daemon's admin tools.
type admin struct {
	listen  string
	session *mcp.ClientSession
	checked bool // the daemon there serves this state
	// What each tool of the session's daemon returns, as its output schema.
	schemas map[string]any
	// The version the session's daemon says it runs.
	daemonVersion string
	// What the changes made left undone, to print after the command's own lines.
	warnings []string
}

// timeout bounds each call to the daemon; a sign-in waits for the browser.
var timeout = map[string]time.Duration{"": 10 * time.Second, "sign_in": 6 * time.Minute}

// call runs one tool on this state's daemon and decodes its structured
// result into out.
func (d *admin) call(name string, in, out any) error {
	if !d.checked {
		if err := d.check(); err != nil {
			return err
		}
		d.checked = true
	}
	return d.send(name, in, out)
}

// check finds the daemon and makes sure it serves this state, so a call
// never reaches another state's daemon that took over the address.
func (d *admin) check() error {
	path, err := config.Path()
	if err != nil {
		return err
	}
	if d.listen, err = listen(); err != nil {
		return err
	}
	var st server.Status
	if err := d.send("status", server.StatusInput{}, &st); err != nil {
		return err
	}
	if !sameDir(st.State, config.StateDir(path)) {
		return fmt.Errorf("the daemon at http://%s uses the state in %s, not %s", d.listen, st.State, config.StateDir(path))
	}
	return nil
}

func sameDir(a, b string) bool {
	x, err := os.Stat(a)
	if err != nil {
		return false
	}
	y, err := os.Stat(b)
	return err == nil && os.SameFile(x, y)
}

// send runs one tool and decodes its structured result into out.
func (d *admin) send(name string, in, out any) error {
	wait := cmp.Or(timeout[name], timeout[""])
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	// Closing a session can wait for the request still in flight, so the
	// call ends at the deadline even while the SDK is cleaning up.
	done := make(chan error, 1)
	go func() { done <- d.run(ctx, name, in, out) }()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			return err
		}
	case <-ctx.Done():
	}
	return fmt.Errorf("the daemon at http://%s didn't answer within %s", d.listen, wait)
}

func (d *admin) run(ctx context.Context, name string, in, out any) error {
	if d.session == nil {
		client := mcp.NewClient(&mcp.Implementation{Name: "coatcheck", Version: version}, nil)
		transport := &mcp.StreamableClientTransport{Endpoint: "http://" + d.listen + "/v1/admin/mcp", MaxRetries: -1, DisableStandaloneSSE: true}
		session, err := client.Connect(ctx, transport, nil)
		// Whatever else answers there is not CoatCheck.
		if err != nil && ctx.Err() == nil {
			return errDaemonNotRunning
		}
		if err != nil {
			return err
		}
		// Two releases of other versions are refused before any call. A
		// development build says only dev: what it reads is checked instead.
		theirs := session.InitializeResult().ServerInfo
		if theirs != nil {
			d.daemonVersion = theirs.Version
		}
		if theirs != nil && released(theirs.Version) && released(version) && theirs.Version != version {
			session.Close()
			return d.otherVersion("")
		}
		d.schemas = map[string]any{}
		for tool, err := range session.Tools(ctx, nil) {
			if err != nil {
				session.Close()
				return err
			}
			d.schemas[tool.Name] = tool.OutputSchema
		}
		d.session = session
	}
	// A daemon of another version may answer in another shape, which this
	// CLI would misread: it is refused before the call, from what the daemon
	// says the tool returns.
	if out != nil && !publishes(d.schemas[name], reflect.TypeOf(out).Elem()) {
		return d.otherVersion("")
	}
	res, err := d.session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: in})
	if err != nil {
		return err
	}
	raw, err := json.Marshal(res.StructuredContent)
	if err != nil {
		return err
	}
	if res.IsError {
		var failed auth.Error // a failed sign-in says why
		if json.Unmarshal(raw, &failed) == nil && failed.Cause != "" {
			return signInFailed{failed}
		}
		var text []string
		for _, c := range res.Content {
			if t, ok := c.(*mcp.TextContent); ok {
				text = append(text, t.Text)
			}
		}
		return errors.New(strings.Join(text, " "))
	}
	var result struct{ Warning string }
	if json.Unmarshal(raw, &result) == nil && result.Warning != "" {
		d.warnings = append(d.warnings, result.Warning)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(raw, out)
}

// signInFailed is why a sign-in failed. A next step in its detail goes
// last, outside the detail's parentheses.
type signInFailed struct{ why auth.Error }

func (e signInFailed) Error() string {
	detail, next, _ := strings.Cut(e.why.Detail, "next: ")
	line := "sign-in failed: " + e.why.Cause
	if detail = strings.TrimSuffix(detail, "; "); detail != "" {
		line += " (" + detail + ")"
	}
	if next != "" {
		line += "; next: " + next
	}
	return line
}

// otherVersion refuses the answer of a daemon of another version, which
// this CLI may misread. It names both versions and updates the older side:
// a newer daemon's CLI is upgraded, else the daemon is restarted, which runs
// it on the version brew installed, this CLI's: by brew, or by hand when it
// runs in a terminal. done says what the command did not do, before the
// advice.
func (d *admin) otherVersion(done string) error {
	side, next := "restart the daemon", "brew services restart coatcheck (or stop and rerun coatcheck serve)"
	if newer(d.daemonVersion, version) {
		side, next = "upgrade this CLI", "brew upgrade coatcheck"
	}
	return fmt.Errorf("the daemon at http://%s runs coatcheck %s and this CLI %s; %s%s; next: %s",
		d.listen, cmp.Or(d.daemonVersion, "(unknown version)"), version, done, side, next)
}

// newer reports whether release a is newer than release b, read as dotted
// numbers; never for a development build.
func newer(a, b string) bool {
	numbers := func(v string) []int {
		var n []int
		for field := range strings.SplitSeq(v, ".") {
			i, err := strconv.Atoi(field)
			if err != nil {
				return nil
			}
			n = append(n, i)
		}
		return n
	}
	ours, theirs := numbers(a), numbers(b)
	return ours != nil && theirs != nil && slices.Compare(ours, theirs) > 0
}

func released(version string) bool { return version != "" && version != "dev" }

// publishes reports whether schema, a tool's output schema, has the daemon
// always send every field of t this CLI reads: those without omitempty, at
// every depth. A daemon of another version publishes the fields it has.
func publishes(schema any, t reflect.Type) bool {
	if reflect.PointerTo(t).Implements(reflect.TypeFor[json.Unmarshaler]()) {
		return true
	}
	s, ok := schema.(map[string]any)
	if !ok {
		return false
	}
	switch t.Kind() {
	case reflect.Pointer:
		return publishes(schema, t.Elem())
	case reflect.Slice:
		return publishes(s["items"], t.Elem())
	case reflect.Map:
		return publishes(s["additionalProperties"], t.Elem())
	case reflect.Struct:
		properties, _ := s["properties"].(map[string]any)
		required, _ := s["required"].([]any)
		for _, f := range reflect.VisibleFields(t) {
			name, options, _ := strings.Cut(f.Tag.Get("json"), ",")
			if !f.IsExported() || name == "-" || f.Anonymous && name == "" {
				continue
			}
			name = cmp.Or(name, f.Name)
			property, found := properties[name]
			if !strings.Contains(options, "omitempty") && !slices.Contains(required, any(name)) || found && !publishes(property, f.Type) {
				return false
			}
		}
	}
	return true
}

// listen is the running daemon's address, which it writes into its state,
// so the CLI finds it whatever the config file holds. A daemon file nobody
// holds locked was left by a daemon that stopped: its address may now be
// another daemon's.
func listen() (string, error) {
	path, err := config.Path()
	if err != nil {
		return "", err
	}
	f, err := os.Open(config.DaemonFile(path))
	if errors.Is(err, os.ErrNotExist) {
		return "", errDaemonNotRunning
	}
	if err != nil {
		return "", err
	}
	defer f.Close()
	err = unix.Flock(int(f.Fd()), unix.LOCK_SH|unix.LOCK_NB)
	if err == nil {
		return "", errDaemonNotRunning
	}
	if !errors.Is(err, unix.EWOULDBLOCK) {
		return "", err
	}
	raw, err := io.ReadAll(f)
	if err != nil {
		return "", err
	}
	if address := strings.TrimSpace(string(raw)); address != "" {
		return address, nil
	}
	return "", errDaemonNotRunning
}

type statusCmd struct {
	JSON bool `help:"Print the status as JSON."`
}

func (c statusCmd) Run(d *admin) error {
	var st server.Status
	if err := d.call("status", server.StatusInput{}, &st); err != nil {
		return err
	}
	if c.JSON {
		return printJSON(os.Stdout, st)
	}
	if st.ConfigError != "" {
		fmt.Fprintln(os.Stderr, "coatcheck: "+st.ConfigError)
	}
	if note := restartNote(st); note != "" {
		fmt.Fprintln(os.Stderr, note)
	}
	if len(st.Servers) == 0 {
		fmt.Println("no servers")
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	for _, s := range st.Servers {
		row := []string{s.Name, s.Transport, profileNames(st, s.Profiles), state(s), s.Endpoint}
		if s.Icon != "auto" && s.Icon != "" {
			row = append(row, s.Icon) // last, since tabwriter counts an emoji as one column
		}
		fmt.Fprintln(w, strings.Join(row, "\t"))
	}
	if err := w.Flush(); err != nil {
		return err
	}
	// Skipped skills and notes follow the table so its columns stay aligned.
	for _, s := range st.Servers {
		for _, skip := range s.Skipped {
			fmt.Printf("%s skipped %s\n", s.Name, skip)
		}
		for _, note := range notes(s) {
			fmt.Printf("%s: %s\n", s.Name, note)
		}
	}
	return nil
}

func printJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

// profileNames lists the named profiles, or a dash for none.
func profileNames(st server.Status, ids []string) string {
	var names []string
	for _, p := range st.Profiles {
		if slices.Contains(ids, p.ID) {
			names = append(names, p.Name)
		}
	}
	if len(names) == 0 {
		return "-"
	}
	return strings.Join(names, ",")
}

func state(s server.ServerStatus) string {
	switch {
	case s.Unavailable != "":
		return s.Unavailable
	case s.Available:
		return "ready"
	case s.SignedIn && s.SignInError != nil:
		return s.SignInError.Line()
	case s.SignedIn:
		return withMethod(server.StateSignedIn, s.SignInMethod)
	case s.Checking:
		return "checking"
	case s.SignInState != "" && s.SignInState != server.StateSignedOut:
		return s.SignInState
	case s.SignInError != nil:
		return "sign-in failed: " + s.SignInError.Cause
	}
	return withMethod(server.StateSignedOut, s.SignInMethod)
}

// withMethod is a sign-in state and, once known, the method it uses.
func withMethod(state, method string) string {
	if method == "" {
		return state
	}
	return state + " (" + method + ")"
}

// notes are what status says about a server under the table: what it
// needs next, and how its sign-in works where that is not what it seems.
func notes(s server.ServerStatus) []string {
	var lines []string
	if s.Next != "" {
		lines = append(lines, s.SignInState+"; next: "+s.Next)
	}
	if s.SignInOffered {
		lines = append(lines, "sign-in offered; next: coatcheck sign-in --server "+s.Name)
	}
	if s.SignedIn && s.NoRefreshToken {
		lines = append(lines, "the sign-in lasts until its access token expires")
	}
	if s.Note != "" {
		lines = append(lines, s.Note)
	}
	return lines
}

// printServer shows where a new server is and what it needs next.
func printServer(verb string, s server.ServerStatus) {
	fmt.Printf("%s %s\n  %s\n", verb, s.Name, s.Endpoint)
	switch {
	case s.Unavailable != "":
		fmt.Printf("    %s\n", s.Unavailable)
	case s.Checking:
		fmt.Printf("    checking the server; see coatcheck status\n")
	case s.Next != "":
		fmt.Printf("    next: %s\n", s.Next)
	case s.SignInMethod == server.MethodAPIKey:
	case s.SignInOffered || !s.Available && !s.SignedIn:
		fmt.Printf("    next: coatcheck sign-in --server %s\n", s.Name)
	}
}

// secretFlags ask for a server's secrets, which are never flag values: each
// is typed at a prompt that does not echo it, or piped in.
type secretFlags struct {
	ClientSecret secretFlag `help:"Type the client secret of the server's client ID at a prompt, or pipe it in. Nothing: a public client. --client-id asks for it on a terminal too."`
	APIKey       secretFlag `name:"api-key" help:"Sign in with an API key instead of OAuth, typed at a prompt or piped in. It goes in --api-key-header, or the header the server has, or Authorization."`
	APIKeyHeader *string    `name:"api-key-header" placeholder:"HEADER" help:"The header that carries the API key: Authorization sends Bearer and the key; any other header, the key as it is. An empty --api-key-header=\"\" clears it, and the key."`
}

// secretFlag asks for a secret. It takes no value, so a secret typed after
// it is refused, and not quoted, instead of being kept as a value or
// echoed back as an unexpected argument. No command takes a positional
// argument, so a word right after it can only be such a secret.
type secretFlag bool

func (f *secretFlag) Decode(ctx *kong.DecodeContext) error {
	if ctx.Scan.Peek().IsValue() {
		ctx.Scan.Pop()
		return errors.New("takes no value: type it at the prompt or pipe it in")
	}
	*f = true
	return nil
}

func (*secretFlag) IsBool() bool { return true }

func (f secretFlags) check(clientID *string) error {
	secret, key := bool(f.ClientSecret), bool(f.APIKey)
	header := f.APIKeyHeader != nil && *f.APIKeyHeader != ""
	client := clientID != nil && *clientID != ""
	switch {
	case secret && key:
		return errors.New("--client-secret and --api-key cannot be combined")
	case key && client:
		return errors.New("--api-key and --client-id cannot be combined")
	case header && client:
		return errors.New("--api-key-header and --client-id cannot be combined")
	case key && f.APIKeyHeader != nil && !header:
		return errors.New("--api-key and an empty --api-key-header cannot be combined")
	}
	return nil
}

// read reads the secrets the flags ask for into spec. header is the
// server's api_key now, kept by an --api-key without --api-key-header.
func (f secretFlags) read(spec *server.SignInSpec, header string) error {
	spec.APIKey = f.APIKeyHeader
	if f.APIKey {
		if spec.APIKey == nil && header == "" {
			spec.APIKey = new("Authorization")
		}
		key, err := readSecret("API key: ")
		if err != nil {
			return err
		}
		if key == "" {
			return errors.New("no API key: type it at the prompt or pipe it in")
		}
		spec.APIKeyValue = &key
	}
	if bool(f.ClientSecret) || spec.ClientID != nil && *spec.ClientID != "" && term.IsTerminal(int(os.Stdin.Fd())) {
		secret, err := readSecret("Client secret (Enter for a public client): ")
		if err != nil {
			return err
		}
		spec.ClientSecret = &secret
	}
	return nil
}

// maxSecret bounds a piped secret.
const maxSecret = 64 << 10

// readSecret reads one secret: from a terminal, at prompt and without
// echo, or else all of stdin, less its final line break.
func readSecret(prompt string) (string, error) {
	if fd := int(os.Stdin.Fd()); term.IsTerminal(fd) {
		fmt.Fprint(os.Stderr, prompt)
		raw, err := term.ReadPassword(fd)
		fmt.Fprintln(os.Stderr)
		return string(raw), err
	}
	raw, err := io.ReadAll(io.LimitReader(os.Stdin, maxSecret+1))
	if len(raw) > maxSecret {
		return "", errors.New("the secret piped in is over 64 KB")
	}
	return strings.TrimSuffix(strings.TrimSuffix(string(raw), "\n"), "\r"), err
}

type serverAddCmd struct {
	server.ServerSpec `embed:""`
	secretFlags       `embed:""`
}

func (c serverAddCmd) Validate() error {
	if c.ClientSecret && (c.ServerSpec.ClientID == nil || *c.ServerSpec.ClientID == "") {
		return errors.New("--client-secret needs --client-id")
	}
	if err := c.secretFlags.check(c.ServerSpec.ClientID); err != nil {
		return err
	}
	return server.SetServerInput{ServerSpec: c.ServerSpec}.Validate()
}

func (c serverAddCmd) Run(d *admin) error {
	if err := c.ServerSpec.Canonical(); err != nil {
		return err
	}
	if err := c.secretFlags.read(&c.SignInSpec, ""); err != nil {
		return err
	}
	var s server.ServerStatus
	if err := d.call("set_server", server.SetServerInput{ServerSpec: c.ServerSpec}, &s); err != nil {
		return err
	}
	printServer("added", s)
	return nil
}

type serverEditCmd struct {
	server.SetServerInput `embed:""`
	secretFlags           `embed:""`
}

func (c serverEditCmd) Validate() error {
	if c.Server == "" {
		return errors.New("missing flags: --server=STRING")
	}
	if err := c.secretFlags.check(c.ServerSpec.ClientID); err != nil {
		return err
	}
	return c.SetServerInput.Validate()
}

func (c serverEditCmd) Run(d *admin, kctx *kong.Context) error {
	// An empty --cwd goes back to the default folder, home; an empty --env clears the variables.
	if flag(kctx, "cwd") && c.Cwd == "" {
		c.Cwd = "~"
	}
	if err := c.ServerSpec.Canonical(); err != nil {
		return err
	}
	header := ""
	if c.APIKey && c.APIKeyHeader == nil {
		// --api-key alone keeps the header the server has.
		var st server.Status
		if err := d.call("status", server.StatusInput{}, &st); err != nil {
			return err
		}
		if s := find(st, c.Server); s != nil {
			header = s.APIKeyHeader
		}
	}
	if err := c.secretFlags.read(&c.SignInSpec, header); err != nil {
		return err
	}
	in := any(c.SetServerInput)
	if c.Env != nil && len(c.Env) == 0 {
		// omitempty would drop an empty env; {} is what clears it.
		in = struct {
			server.SetServerInput
			Env map[string]string `json:"env"`
		}{c.SetServerInput, map[string]string{}}
	}
	var s server.ServerChange
	if err := d.call("set_server", in, &s); err != nil {
		return err
	}
	if !s.Changed {
		fmt.Println("nothing to change")
		return nil
	}
	fmt.Printf("changed %s\n", s.Name)
	if c.Name != "" {
		fmt.Printf("  %s\n", s.Endpoint) // the endpoint follows the name
	}
	// What ended the sign-in: api_key, which needs no sign-in, or a URL on
	// another origin.
	switch {
	case s.SignedOut && s.APIKeyHeader != "":
		fmt.Println("  signed out: the server uses an API key")
		if s.Next != "" {
			fmt.Printf("    next: %s\n", s.Next)
		}
	case s.SignedOut && s.URL != "":
		fmt.Printf("  signed out: the URL is on another origin\n    next: coatcheck sign-in --server %s\n", s.Name)
	case s.SignedOut:
		fmt.Println("  signed out")
	}
	if s.Unavailable != "" {
		fmt.Printf("    %s\n", s.Unavailable)
	}
	return nil
}

// flag reports whether the command line gave the flag with this name, even empty.
func flag(kctx *kong.Context, name string) bool {
	return slices.ContainsFunc(kctx.Path, func(p *kong.Path) bool { return p.Flag != nil && p.Flag.Name == name })
}

// find is the server ref names, by name or ID, or nil.
func find(st server.Status, ref string) *server.ServerStatus {
	for i, s := range st.Servers {
		if s.Name == ref || s.ID == ref {
			return &st.Servers[i]
		}
	}
	return nil
}

// names are the names of the server and the profile the refs point at, by
// name or ID, before a change. A ref that points at nothing stays as typed;
// the change then says so.
func (d *admin) names(serverRef, profileRef string) (string, string, error) {
	var st server.Status
	if err := d.call("status", server.StatusInput{}, &st); err != nil {
		return "", "", err
	}
	if s := find(st, serverRef); s != nil {
		serverRef = s.Name
	}
	for _, p := range st.Profiles {
		if p.Name == profileRef || p.ID == profileRef {
			profileRef = p.Name
		}
	}
	return serverRef, profileRef, nil
}

type serverDuplicateCmd struct {
	server.DuplicateServerInput `embed:""`
}

func (c serverDuplicateCmd) Run(d *admin) error {
	var s server.ServerStatus
	if err := d.call("duplicate_server", c.DuplicateServerInput, &s); err != nil {
		return err
	}
	printServer("added", s)
	return nil
}

type serverRemoveCmd struct {
	server.ServerInput `embed:""`
}

func (c serverRemoveCmd) Run(d *admin) error {
	var out server.Removed
	if err := d.call("remove_server", c.ServerInput, &out); err != nil {
		return err
	}
	fmt.Printf("removed %s\n", out.Name)
	return nil
}

type serverLinkCmd struct {
	server.LinkInput `embed:""`
}

func (c serverLinkCmd) Run(d *admin) error {
	server, profile, err := d.names(c.Server, c.Profile)
	if err != nil {
		return err
	}
	if err := d.call("link", c.LinkInput, nil); err != nil {
		return err
	}
	fmt.Printf("put %s in %s\n", server, profile)
	return nil
}

type serverUnlinkCmd struct {
	server.LinkInput `embed:""`
}

func (c serverUnlinkCmd) Run(d *admin) error {
	c.Unlink = true
	server, profile, err := d.names(c.Server, c.Profile)
	if err != nil {
		return err
	}
	if err := d.call("link", c.LinkInput, nil); err != nil {
		return err
	}
	fmt.Printf("took %s out of %s\n", server, profile)
	return nil
}

type signInCmd struct {
	server.ServerInput `embed:""`
}

func (c signInCmd) Run(d *admin) error {
	var st server.Status
	if err := d.call("status", server.StatusInput{}, &st); err != nil {
		return err
	}
	name := c.Server
	if s := find(st, c.Server); s != nil {
		name = s.Name
		if s.URL != "" && (!s.Available || s.SignInOffered) && s.SignInMethod != server.MethodAPIKey {
			fmt.Printf("Signing in to %s…\n", s.Name)
		}
	}
	var out server.Result
	err := d.call("sign_in", c.ServerInput, &out)
	// One that needs the server's config first names the change, and the
	// server it changes.
	var failed signInFailed
	switch {
	case !errors.As(err, &failed):
	case strings.HasPrefix(failed.why.Detail, "next: "):
		return fmt.Errorf("%s: %s; %s", name, failed.why.Cause, failed.why.Detail)
	case strings.Contains(failed.why.Detail, "next: "):
		return fmt.Errorf("%s: %w", name, err)
	}
	if err != nil {
		return err
	}
	fmt.Printf("%s: %s\n", name, out.Result)
	return nil
}

type signOutCmd struct {
	server.ServerInput `embed:""`
}

func (c signOutCmd) Run(d *admin) error {
	name, _, err := d.names(c.Server, "")
	if err != nil {
		return err
	}
	var out server.Result
	if err := d.call("sign_out", c.ServerInput, &out); err != nil {
		return err
	}
	if out.Result == "signed out" {
		fmt.Printf("signed out of %s\n", name)
	} else {
		fmt.Printf("%s: %s\n", name, out.Result)
	}
	return nil
}

type profileAddCmd struct {
	server.ProfileSpec `embed:""`
}

func (c profileAddCmd) Validate() error {
	return server.SetProfileInput{ProfileSpec: c.ProfileSpec}.Validate()
}

func (c profileAddCmd) Run(d *admin) error {
	var p server.ProfileChange
	if err := d.call("set_profile", server.SetProfileInput{ProfileSpec: c.ProfileSpec}, &p); err != nil {
		return err
	}
	fmt.Printf("added %s\n", p.Name)
	return nil
}

type profileEditCmd struct {
	server.SetProfileInput `embed:""`
}

func (c profileEditCmd) Validate() error {
	if c.Profile == "" {
		return errors.New("missing flags: --profile=STRING")
	}
	return c.SetProfileInput.Validate()
}

func (c profileEditCmd) Run(d *admin) error {
	var p server.ProfileChange
	if err := d.call("set_profile", c.SetProfileInput, &p); err != nil {
		return err
	}
	if !p.Changed {
		fmt.Println("nothing to change")
		return nil
	}
	fmt.Printf("changed %s\n", p.Name)
	return nil
}

type profileRemoveCmd struct {
	server.ProfileInput `embed:""`
}

func (c profileRemoveCmd) Run(d *admin) error {
	var out server.Removed
	if err := d.call("remove_profile", c.ProfileInput, &out); err != nil {
		return err
	}
	fmt.Printf("removed %s\n", out.Name)
	return nil
}

type settingsCmd struct {
	server.SettingsInput `embed:""`
}

func (c settingsCmd) Run(d *admin, kctx *kong.Context) error {
	given := c.Listen != ""
	if flag(kctx, "listen") && !given {
		c.Listen, given = config.DefaultListen, true // an empty --listen goes back to the default
	}
	if given {
		if err := d.call("set_settings", c.SettingsInput, nil); err != nil {
			return err
		}
	}
	var st server.Status
	if err := d.call("status", server.StatusInput{}, &st); err != nil {
		return err
	}
	fmt.Printf("listen %s\n", st.Listen)
	if note := restartNote(st); note != "" {
		fmt.Fprintln(os.Stderr, note)
	}
	return nil
}

// restartNote says which listen address waits for a restart, if any.
func restartNote(st server.Status) string {
	if st.Restart == "" {
		return ""
	}
	return "listen " + st.Restart + ": restart to apply"
}

type uiCmd struct{}

// Run opens the page of this state's daemon, at the address its status gives.
func (uiCmd) Run(d *admin) error {
	var st server.Status
	if err := d.call("status", server.StatusInput{}, &st); err != nil {
		return err
	}
	return exec.Command("open", strings.TrimSuffix(st.Admin, "v1/admin/mcp")).Run()
}

// envMapper reads --env NAME=VALUE into the map, and an empty --env as an
// empty map, which clears the server's variables.
func envMapper(ctx *kong.DecodeContext, target reflect.Value) error {
	var value string
	if err := ctx.Scan.PopValueInto("env", &value); err != nil {
		return err
	}
	if target.IsNil() {
		target.Set(reflect.MakeMap(target.Type()))
	}
	if value == "" {
		return nil
	}
	name, val, ok := strings.Cut(value, "=")
	if !ok {
		return fmt.Errorf("expected \"<key>=<value>\" but got %q", value)
	}
	target.SetMapIndex(reflect.ValueOf(name), reflect.ValueOf(val))
	return nil
}
