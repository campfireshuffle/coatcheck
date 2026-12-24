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
	"github.com/gofrs/flock"
	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/mod/semver"
	"golang.org/x/term"
)

var version = "dev"

var errDaemonNotRunning = errors.New("not running; next: coatcheck serve (or brew services start coatcheck)")

const description = "Sign in to MCP servers once, use them from every harness."

type cli struct {
	Version kong.VersionFlag `help:"Print the version."`

	Serve    serveCmd                    `cmd:"" help:"Run the daemon."`
	Status   statusCmd                   `cmd:"" help:"Show servers, profiles, endpoints and sign-in state."`
	Server   serverCmd                   `cmd:"" help:"Add, change, copy and remove servers."`
	SignIn   signInCmd                   `cmd:"" help:"Sign in to a server in your browser."`
	SignOut  toolCmd[server.ServerInput] `cmd:"" tool:"sign_out" help:"Forget the sign-in for a server."`
	Profile  profileCmd                  `cmd:"" help:"Add, change and remove profiles."`
	Export   exportCmd                   `cmd:"" help:"Print MCP JSON for your servers, or write it into a harness's file."`
	Settings settingsCmd                 `cmd:"" help:"Show or change settings, such as the address to listen on."`
	UI       uiCmd                       `cmd:"" name:"ui" help:"Open the web UI."`
}

type serverCmd struct {
	Add       toolCmd[server.ServerSpec]           `cmd:"" tool:"set_server" help:"Add a server. It needs --name, and --url, --dir or --command."`
	Edit      toolCmd[server.SetServerInput]       `cmd:"" tool:"set_server" help:"Change a server. Options left out stay as they are."`
	Duplicate toolCmd[server.DuplicateServerInput] `cmd:"" tool:"duplicate_server" help:"Copy a server into the same profiles. A copy of a sign-in server starts signed out, for a second account."`
	Remove    toolCmd[server.ServerInput]          `cmd:"" tool:"remove_server" help:"Remove a server and its sign-in."`
	Link      toolCmd[server.LinkInput]            `cmd:"" tool:"link" help:"Put a server in a profile."`
	Unlink    unlinkCmd                            `cmd:"" help:"Take a server out of a profile."`
}

type profileCmd struct {
	Add    toolCmd[server.ProfileSpec]     `cmd:"" tool:"set_profile" help:"Add a profile."`
	Edit   toolCmd[server.SetProfileInput] `cmd:"" tool:"set_profile" help:"Rename a profile or change its icon."`
	Remove toolCmd[server.ProfileInput]    `cmd:"" tool:"remove_profile" help:"Remove a profile. Its servers stay."`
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

// newParser is the parser of coatcheck's command line. Options are only ever
// spelled out, so --help has no -h.
func newParser(options ...kong.Option) (*kong.Kong, error) {
	return kong.New(&cli{}, append([]kong.Option{kong.Name("coatcheck"), kong.Description(description),
		kong.Vars{"version": version}, kong.ConfigureHelp(kong.HelpOptions{Compact: true}),
		kong.PostBuild(func(k *kong.Kong) error {
			k.Model.HelpFlag.Short, k.Model.HelpFlag.Help = 0, "Show help."
			return nil
		}),
		kong.TypeMapper(reflect.TypeFor[map[string]string](), kong.MapperFunc(envMapper)), kong.NamedMapper("secret", secretMapper{})}, options...)...)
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
		return err
	}
	return ctx.Run(&admin{})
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
	file := config.DaemonFile(path)
	daemon, err := lock(file)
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
	if err := os.WriteFile(file, []byte(address+"\n"), 0o600); err != nil {
		return err
	}
	defer os.Truncate(file, 0)
	auth.Version, server.Version = version, version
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

// lock locks the daemon file for as long as this process runs, so only one
// daemon uses a state. The running one's address is in the file.
func lock(path string) (*flock.Flock, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	daemon := flock.New(path, flock.SetPermissions(0o600))
	if locked, err := daemon.TryLock(); locked || err != nil {
		return daemon, err
	}
	if address, err := os.ReadFile(path); err == nil && len(address) > 0 {
		return nil, fmt.Errorf("already running at http://%s", strings.TrimSpace(string(address)))
	}
	return nil, errors.New("already running")
}

// listen is the running daemon's address, which it writes into its state,
// so the CLI finds it whatever the config file holds. A daemon file nobody
// holds locked was left by a daemon that stopped: its address may now be
// another daemon's.
func listen(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", errDaemonNotRunning
	}
	if err != nil {
		return "", err
	}
	daemon := flock.New(path)
	defer daemon.Close()
	free, err := daemon.TryRLock()
	address := strings.TrimSpace(string(raw))
	if err == nil && (free || address == "") {
		err = errDaemonNotRunning
	}
	return address, err
}

// admin calls the running daemon's admin tools.
type admin struct {
	listen  string
	session *mcp.ClientSession
	tools   map[string]*mcp.Tool
	version string // the daemon's
}

// timeout bounds each call to the daemon; a sign-in waits for the browser.
var timeout = map[string]time.Duration{"": 10 * time.Second, "sign_in": 6 * time.Minute}

// call runs one tool on this state's daemon and decodes its structured
// result into out.
func (d *admin) call(tool string, in, out any) error {
	if d.session == nil {
		if err := d.within("", d.connect); err != nil {
			return err
		}
	}
	return d.within(tool, func(ctx context.Context) error { return d.send(ctx, tool, in, out) })
}

// change runs one tool that changes something and prints what it did.
func (d *admin) change(tool string, in any) error {
	var did server.Outcome
	if err := d.call(tool, in, &did); err != nil {
		return err
	}
	fmt.Println(did.Message)
	if did.Warning != "" {
		fmt.Println("  " + did.Warning)
	}
	return nil
}

// within runs do for up to tool's timeout. Closing a session can wait for
// the request still in flight, so it ends at the deadline even while the
// SDK is cleaning up.
func (d *admin) within(tool string, do func(context.Context) error) error {
	wait := cmp.Or(timeout[tool], timeout[""])
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- do(ctx) }()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			return err
		}
	case <-ctx.Done():
	}
	return fmt.Errorf("the daemon at http://%s didn't answer within %s", d.listen, wait)
}

// connect finds the daemon and makes sure that this CLI can read its
// answers and that it serves this state, so a call never reaches another
// state's daemon that took over the address.
func (d *admin) connect(ctx context.Context) error {
	path, err := config.Path()
	if err != nil {
		return err
	}
	if d.listen, err = listen(config.DaemonFile(path)); err != nil {
		return err
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "coatcheck", Version: version}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: "http://" + d.listen + "/v1/admin/mcp", MaxRetries: -1, DisableStandaloneSSE: true}, nil)
	if err != nil {
		// Whatever else answers there is not CoatCheck.
		return cmp.Or(ctx.Err(), errDaemonNotRunning)
	}
	if theirs := session.InitializeResult().ServerInfo; theirs != nil {
		d.version = theirs.Version
	}
	// Two releases of other versions are refused before any call. A
	// development build says only dev: what it reads is checked instead.
	if released(d.version) && released(version) && d.version != version {
		return d.otherVersion("")
	}
	d.tools = map[string]*mcp.Tool{}
	for tool, err := range session.Tools(ctx, nil) {
		if err != nil {
			return err
		}
		d.tools[tool.Name] = tool
	}
	d.session = session
	var st server.Status
	if err := d.send(ctx, "status", server.StatusInput{}, &st); err != nil {
		return err
	}
	state := config.StateDir(path)
	theirs, theirErr := os.Stat(st.State)
	if ours, err := os.Stat(state); err != nil || theirErr != nil || !os.SameFile(ours, theirs) {
		return fmt.Errorf("the daemon at http://%s uses the state in %s, not %s", d.listen, st.State, state)
	}
	return nil
}

func (d *admin) send(ctx context.Context, tool string, in, out any) error {
	// A daemon of another version may answer in another shape, which this
	// CLI would misread: it is refused before the call, from what the daemon
	// says the tool returns.
	reads, err := jsonschema.ForType(reflect.TypeOf(out).Elem(), nil)
	if err != nil {
		return err
	}
	var returns *jsonschema.Schema
	if t := d.tools[tool]; t == nil || recode(t.OutputSchema, &returns) != nil || !covers(returns, reads) {
		return d.otherVersion("")
	}
	arguments, err := json.Marshal(in)
	if err != nil {
		return err
	}
	res, err := d.session.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: json.RawMessage(arguments)})
	if err != nil {
		return err
	}
	if res.IsError {
		var text []string
		for _, c := range res.Content {
			if t, ok := c.(*mcp.TextContent); ok {
				text = append(text, t.Text)
			}
		}
		return errors.New(strings.Join(text, " "))
	}
	return recode(res.StructuredContent, out)
}

// recode decodes into out what from, a decoded JSON value, was.
func recode(from, out any) error {
	raw, err := json.Marshal(from)
	return cmp.Or(err, json.Unmarshal(raw, out))
}

// covers reports whether returns, a tool's output schema, always sends every
// field that reads requires, at every depth.
func covers(returns, reads *jsonschema.Schema) bool {
	if returns == nil || reads == nil {
		return reads == nil
	}
	for _, name := range reads.Required {
		if !slices.Contains(returns.Required, name) {
			return false
		}
	}
	for name, field := range reads.Properties {
		if sent := returns.Properties[name]; sent != nil && !covers(sent, field) {
			return false
		}
	}
	return covers(returns.Items, reads.Items) && covers(returns.AdditionalProperties, reads.AdditionalProperties)
}

// otherVersion refuses the answer of a daemon of another version, which
// this CLI may misread. It names both versions and updates the older side:
// a newer daemon's CLI is upgraded, else the daemon is restarted, which runs
// it on the version brew installed, this CLI's: by brew, or by hand when it
// runs in a terminal. done says what the command did not do, before the
// advice.
func (d *admin) otherVersion(done string) error {
	side, next := "restart the daemon", "brew services restart coatcheck (or stop and rerun coatcheck serve)"
	if released(d.version) && released(version) && semver.Compare("v"+d.version, "v"+version) > 0 {
		side, next = "upgrade this CLI", "brew upgrade coatcheck"
	}
	return fmt.Errorf("the daemon at http://%s runs coatcheck %s and this CLI %s; %s%s; next: %s",
		d.listen, cmp.Or(d.version, "(unknown version)"), version, done, side, next)
}

func released(version string) bool { return semver.IsValid("v" + version) }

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
		row := []string{s.Name, s.Transport, profileNames(st, s.Profiles), s.Label, s.Endpoint}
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
		for _, note := range s.Notes {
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

// toolCmd is one call of the admin tool its tag names: its flags are the
// tool's input, and it prints what the tool says it did.
type toolCmd[In any] struct {
	In In `embed:""`
}

func (c *toolCmd[In]) Run(d *admin, kctx *kong.Context) error {
	var spec *server.ServerSpec
	switch in := any(&c.In).(type) {
	case *server.ServerSpec:
		spec = in
	case *server.SetServerInput:
		spec = &in.ServerSpec
	}
	if spec != nil {
		if err := complete(spec); err != nil {
			return err
		}
	}
	return d.change(kctx.Selected().Tag.Get("tool"), c.In)
}

// complete fills in what only this side of the call has: the folder a
// relative path is in, and the secrets that flags ask for.
func complete(spec *server.ServerSpec) error {
	for _, dir := range []*string{spec.Dir, spec.Cwd} {
		if dir != nil && *dir != "" {
			full, err := config.CanonicalDir(*dir)
			if err != nil {
				return err
			}
			*dir = full
		}
	}
	client := spec.ClientID != nil && *spec.ClientID != ""
	switch {
	case spec.APIKeyValue != nil:
		key, err := readSecret("API key: ")
		if err == nil && key == "" {
			err = errors.New("no API key: type it at the prompt or pipe it in")
		}
		spec.APIKeyValue = &key
		return err
	case spec.ClientSecret != nil || client && term.IsTerminal(int(os.Stdin.Fd())):
		secret, err := readSecret("Client secret (Enter for a public client): ")
		spec.ClientSecret = &secret
		return err
	}
	return nil
}

// secretMapper is a flag that asks for a secret, which is never a flag
// value: it is typed at a prompt that does not echo it, or piped in. A
// secret typed after the flag is refused, and not quoted, instead of being
// kept as a value or echoed back as an unexpected argument. No command
// takes a positional argument, so a word right after it can only be such a
// secret.
type secretMapper struct{}

func (secretMapper) IsBool() bool { return true }

func (secretMapper) Decode(ctx *kong.DecodeContext, target reflect.Value) error {
	if ctx.Scan.Peek().IsValue() {
		ctx.Scan.Pop()
		return errors.New("takes no value: type it at the prompt or pipe it in")
	}
	target.Set(reflect.ValueOf(new(string)))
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

type unlinkCmd struct {
	server.LinkInput `embed:""`
}

func (c unlinkCmd) Run(d *admin) error {
	c.Unlink = true
	return d.change("link", c.LinkInput)
}

type signInCmd struct {
	server.ServerInput `embed:""`
}

func (c signInCmd) Run(d *admin) error {
	var st server.Status
	if err := d.call("status", server.StatusInput{}, &st); err != nil {
		return err
	}
	for _, s := range st.Servers {
		if (s.Name == c.Server || s.ID == c.Server) && s.SignInStarts {
			fmt.Printf("Signing in to %s…\n", s.Name)
		}
	}
	return d.change("sign_in", c.ServerInput)
}

type settingsCmd struct {
	server.SettingsInput `embed:""`
}

func (c settingsCmd) Run(d *admin) error {
	if c.Listen != nil {
		var saved server.Result
		if err := d.call("set_settings", c.SettingsInput, &saved); err != nil {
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

// openURL opens url in the browser; tests replace it.
var openURL = func(url string) error { return exec.Command("open", url).Run() }

// Run opens the page of this state's daemon, at the address its status gives.
func (uiCmd) Run(d *admin) error {
	var st server.Status
	if err := d.call("status", server.StatusInput{}, &st); err != nil {
		return err
	}
	return openURL(strings.TrimSuffix(st.Admin, "v1/admin/mcp"))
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
