// Command coatcheck serves MCP servers at a local URL each.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/campfireshuffle/coatcheck/internal/auth"
	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/server"
	"github.com/campfireshuffle/coatcheck/internal/vault"
	"github.com/campfireshuffle/coatcheck/web"
)

var version = "dev"

var errDaemonNotRunning = errors.New("CoatCheck isn't running — start it with: coatcheck serve  (or: brew services start coatcheck)")

const usage = `CoatCheck: sign in to MCP servers once, use them from every harness.

Usage: coatcheck <command> [arguments] [options]
Example: coatcheck add linear https://mcp.linear.app/mcp -p work

Commands:
  serve     Run the router
  status    Show servers, profiles, endpoints and sign-in state
  add       Add <server> <url> [-p profile]...
  remove    Remove <server> and its sign-in
  login     Sign in to <server> (opens the browser)
  logout    Forget the sign-in for <server>
  profile   Manage profiles: add, rename, remove, list
  export    Print MCP JSON for your servers, or write it into a file
  ui        Open the web UI
  version   Print the version (-v, --version)

  -h, --help  Show help (or run coatcheck help <command>)

Config: ~/.config/coatcheck/config.toml (override with COATCHECK_CONFIG).
State:  ~/.local/state/coatcheck (override with COATCHECK_STATE).
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	cmd, args := os.Args[1], os.Args[2:]
	if cmd == "help" && len(args) == 1 && !strings.HasPrefix(args[0], "-") {
		cmd, args = args[0], []string{"--help"}
	}
	var err error
	switch cmd {
	case "serve":
		err = serve(args)
	case "status":
		err = status(args)
	case "add":
		err = add(args)
	case "remove", "rm":
		err = remove(args)
	case "login":
		err = login(args)
	case "logout":
		err = logout(args)
	case "profile":
		err = profileCommand(args)
	case "export":
		err = export(args)
	case "ui":
		err = openUI(args)
	case "version", "--version", "-v":
		fs := newFlags("version", "Print the version.", "version")
		if err = fs.parse(args); err == nil {
			fmt.Println(version)
		}
	case "help", "--help", "-h":
		fs := newFlags("help", "", "")
		fs.showHelp = func() { fmt.Print(usage) }
		if err = fs.parse(args); err == nil {
			fs.showHelp()
		}
	default:
		fmt.Fprintf(os.Stderr, "coatcheck: unknown command %q\n\n%s", cmd, usage)
		os.Exit(2)
	}
	if err != nil && !errors.Is(err, flag.ErrHelp) {
		if errors.Is(err, errDaemonNotRunning) {
			fmt.Fprintln(os.Stderr, err)
		} else {
			fmt.Fprintln(os.Stderr, "coatcheck:", err)
		}
		os.Exit(1)
	}
}

type commandFlags struct {
	*flag.FlagSet
	aliases  map[string]string
	showHelp func()
	operands int
}

func newFlags(name, purpose, example string) *commandFlags {
	fs := &commandFlags{FlagSet: flag.NewFlagSet(name, flag.ContinueOnError), aliases: map[string]string{}}
	fs.SetOutput(io.Discard)
	fs.showHelp = func() {
		fmt.Printf("%s\nExample: coatcheck %s\n\n", purpose, example)
		fs.VisitAll(func(f *flag.Flag) {
			short, ok := fs.aliases[f.Name]
			if !ok {
				return
			}
			label := "-" + short + ", --" + f.Name
			value, description := flag.UnquoteUsage(f)
			if value != "" {
				label += " " + value
			}
			fmt.Printf("  %-27s  %s\n", label, description)
		})
	}
	return fs
}
func (fs *commandFlags) alias(name, short string) {
	fs.Var(fs.Lookup(name).Value, short, "")
	fs.aliases[name] = short
}
func (fs *commandFlags) parse(args []string) error {
	help := fs.Bool("help", false, "Show help")
	fs.alias("help", "h")
	var flags, operands []string
	// flag stops at the first operand; move options ahead of positional targets.
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			operands = append(operands, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			operands = append(operands, arg)
			continue
		}
		flags = append(flags, arg)
		if fs.takesValue(arg) {
			i++
			if i == len(args) {
				return fs.Parse(flags)
			}
			flags = append(flags, args[i])
		}
	}
	if err := fs.Parse(append(append(flags, "--"), operands...)); err != nil {
		return err
	}
	if fs.NArg() > fs.operands {
		return fmt.Errorf("unexpected argument %q", fs.Arg(fs.operands))
	}
	if *help {
		fs.showHelp()
		return flag.ErrHelp
	}
	if fs.NArg() != fs.operands {
		return fmt.Errorf("%s needs %d argument(s)", fs.Name(), fs.operands)
	}
	return nil
}

// takesValue reports an option, given without =value, that consumes the next argument.
func (fs *commandFlags) takesValue(arg string) bool {
	f := fs.Lookup(strings.TrimLeft(arg, "-"))
	if f == nil || strings.Contains(arg, "=") {
		return false
	}
	b, ok := f.Value.(interface{ IsBoolFlag() bool })
	return !ok || !b.IsBoolFlag()
}

func loadConfig() (string, *config.Config, error) {
	path, err := config.Path()
	if err != nil {
		return "", nil, err
	}
	cfg, err := config.Read(path)
	return path, cfg, err
}

func loadServeConfig() (string, *config.Config, error) {
	path, err := config.Path()
	if err != nil {
		return "", nil, err
	}
	cfg, err := config.Load(path)
	return path, cfg, err
}
func serve(args []string) error {
	fs := newFlags("serve", "Run the router.", "serve")
	if err := fs.parse(args); err != nil {
		return err
	}
	path, cfg, err := loadServeConfig()
	if err != nil {
		return err
	}
	sessions, err := config.Sessions(path)
	if err != nil {
		return err
	}
	if err := vault.UseFiles(sessions); err != nil {
		return err
	}
	auth.Version = version
	srv := server.New(path, cfg, web.Dist())
	srv.CheckUpstreams()
	slog.Info("coatcheck listening", "addr", "http://"+cfg.Listen, "version", version)
	hs := &http.Server{Addr: cfg.Listen, Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second}
	return hs.ListenAndServe()
}
func dryRunFlag(fs *commandFlags) *bool {
	dry := fs.Bool("dry-run", false, "Preview the change")
	fs.alias("dry-run", "d")
	return dry
}
func status(args []string) error {
	fs := newFlags("status", "Show servers, profiles, endpoints and sign-in state.", "status")
	if err := fs.parse(args); err != nil {
		return err
	}
	_, cfg, err := loadConfig()
	if err != nil {
		return err
	}
	st, err := readStatus(cfg)
	if err != nil {
		return err
	}
	if len(st.Servers) == 0 {
		fmt.Println("no servers")
		return nil
	}
	for _, s := range st.Servers {
		fmt.Printf("%-16s %-16s %-14s %s\n", s.Name, st.profileNames(s.Profiles), s.state(), s.Endpoint)
	}
	return nil
}

type statusOutput struct {
	Profiles []struct {
		ID, Name string
		Servers  []string
	}
	Servers []serverOutput
}

type serverOutput struct {
	ID, Name, Endpoint, Unavailable string
	Profiles                        []string
	SignedIn, Available             bool
}

func readStatus(cfg *config.Config) (*statusOutput, error) {
	var st statusOutput
	return &st, call(cfg, http.MethodGet, "/v1/status", "", &st)
}

// profileNames lists the named profiles, or a dash for none.
func (st *statusOutput) profileNames(ids []string) string {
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

func (st *statusOutput) server(name string) *serverOutput {
	for i := range st.Servers {
		if st.Servers[i].Name == name {
			return &st.Servers[i]
		}
	}
	return nil
}

func (s serverOutput) state() string {
	switch {
	case s.Unavailable != "":
		return s.Unavailable
	case s.Available:
		return "ready"
	case s.SignedIn:
		return "signed in"
	}
	return "not signed in"
}

func add(args []string) error {
	fs := newFlags("add", "Add a server, or set its URL and profiles.", "add linear https://mcp.linear.app/mcp -p work")
	fs.operands = 2
	var profiles listFlag
	fs.Var(&profiles, "profile", "Set its profiles to `profile`, replacing the ones it has; repeat for more (default: keep them)")
	fs.alias("profile", "p")
	dry := dryRunFlag(fs)
	if err := fs.parse(args); err != nil {
		return err
	}
	name, rawURL := fs.Arg(0), fs.Arg(1)
	_, cfg, err := loadConfig()
	if err != nil {
		return err
	}
	var missing []string
	for _, p := range profiles {
		if cfg.Profile(p) == nil {
			missing = append(missing, p)
			if _, err := cfg.SetProfile(p, config.Profile{}); err != nil {
				return err
			}
		}
	}
	icon := ""
	if old := cfg.Server(name); old != nil {
		icon = old.Icon
	}
	if _, err := cfg.ReplaceServer(name, &config.Server{URL: rawURL, Icon: icon}, profiles); err != nil {
		return err
	}
	if *dry {
		fmt.Printf("would add %s → %s\n", name, rawURL)
		return nil
	}
	for _, p := range missing {
		if err := call(cfg, http.MethodPut, "/v1/profiles/"+p, "{}", nil); err != nil {
			return err
		}
	}
	spec := map[string]any{"url": rawURL, "icon": icon}
	if profiles != nil {
		spec["profiles"] = profiles
	}
	body, err := json.Marshal(spec)
	if err != nil {
		return err
	}
	if err := call(cfg, http.MethodPut, "/v1/servers/"+name, string(body), nil); err != nil {
		return err
	}
	st, err := readStatus(cfg)
	if err != nil {
		return err
	}
	fmt.Printf("added %s\n", name)
	if s := st.server(name); s != nil {
		fmt.Printf("  %s\n", s.Endpoint)
		switch {
		case s.Unavailable != "":
			fmt.Printf("    %s\n", s.Unavailable)
		case !s.Available && !s.SignedIn:
			fmt.Printf("    next: coatcheck login %s\n", name)
		}
	}
	return nil
}

func remove(args []string) error {
	fs := newFlags("remove", "Remove a server and its sign-in.", "remove linear")
	fs.operands = 1
	dry := dryRunFlag(fs)
	if err := fs.parse(args); err != nil {
		return err
	}
	name := fs.Arg(0)
	_, cfg, err := loadConfig()
	if err != nil {
		return err
	}
	if cfg.Server(name) == nil {
		return fmt.Errorf("no server %q", name)
	}
	if *dry {
		fmt.Printf("would remove %s and its sign-in\n", name)
		return nil
	}
	if err := call(cfg, http.MethodDelete, "/v1/servers/"+name, "", nil); err != nil {
		return err
	}
	fmt.Printf("removed %s\n", name)
	return nil
}

// target finds the server named by a command's one argument.
func target(fs *commandFlags, args []string) (*config.Config, *config.Server, error) {
	fs.operands = 1
	if err := fs.parse(args); err != nil {
		return nil, nil, err
	}
	_, cfg, err := loadConfig()
	if err != nil {
		return nil, nil, err
	}
	srv := cfg.Server(fs.Arg(0))
	if srv == nil {
		return nil, nil, fmt.Errorf("no server %q", fs.Arg(0))
	}
	return cfg, srv, nil
}

func login(args []string) error {
	cfg, srv, err := target(newFlags("login", "Sign in to a server in your browser.", "login linear"), args)
	if err != nil {
		return err
	}
	st, err := readStatus(cfg)
	if err != nil {
		return err
	}
	if s := st.server(srv.Name); s != nil && !s.Available && s.Unavailable == "" {
		fmt.Fprintf(os.Stderr, "Opening the browser to sign in to %s…\n", srv.Name)
	}
	var out struct{ Result string }
	if err := call(cfg, http.MethodPost, "/v1/sign-in/"+srv.Name, "", &out); err != nil {
		return err
	}
	fmt.Printf("%s: %s\n", srv.Name, out.Result)
	return nil
}

func logout(args []string) error {
	cfg, srv, err := target(newFlags("logout", "Forget the sign-in for a server.", "logout linear"), args)
	if err != nil {
		return err
	}
	if err := call(cfg, http.MethodPost, "/v1/sign-out/"+srv.Name, "", nil); err != nil {
		return err
	}
	fmt.Printf("signed out of %s\n", srv.Name)
	return nil
}
func profileCommand(args []string) error {
	sub := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub, args = args[0], args[1:]
	}
	fs := newFlags("profile "+sub, "Manage profiles: add <name>, rename <name> <new-name>, remove <name>, list.", "profile rename work office")
	fs.operands = map[string]int{"add": 1, "rename": 2, "remove": 1, "rm": 1, "list": 0, "ls": 0}[sub]
	if err := fs.parse(args); err != nil {
		return err
	}
	_, cfg, err := loadConfig()
	if err != nil {
		return err
	}
	name := fs.Arg(0)
	switch sub {
	case "add":
		if cfg.Profile(name) != nil {
			return fmt.Errorf("profile %q exists", name)
		}
		err = call(cfg, http.MethodPut, "/v1/profiles/"+name, "{}", nil)
	case "rename":
		p := cfg.Profile(name)
		if p == nil {
			return fmt.Errorf("no profile %q", name)
		}
		body, _ := json.Marshal(map[string]string{"name": fs.Arg(1), "icon": p.Icon})
		err = call(cfg, http.MethodPut, "/v1/profiles/"+p.ID, string(body), nil)
	case "remove", "rm":
		err = call(cfg, http.MethodDelete, "/v1/profiles/"+name, "", nil)
	case "list", "ls":
		st, err := readStatus(cfg)
		if err != nil {
			return err
		}
		for _, p := range st.Profiles {
			fmt.Println(p.Name)
			for _, s := range st.Servers {
				if slices.Contains(p.Servers, s.ID) {
					fmt.Printf("  %-16s %s\n", s.Name, s.Endpoint)
				}
			}
		}
		return nil
	default:
		return errors.New("use: coatcheck profile add|rename|remove|list")
	}
	if err == nil {
		fmt.Printf("%s %s\n", map[string]string{"add": "added", "rename": "renamed", "remove": "removed", "rm": "removed"}[sub], strings.Join(fs.Args(), " → "))
	}
	return err
}
func openUI(args []string) error {
	fs := newFlags("ui", "Open the web UI.", "ui")
	if err := fs.parse(args); err != nil {
		return err
	}
	_, cfg, err := loadConfig()
	if err != nil {
		return err
	}
	return exec.Command("open", "http://"+cfg.Listen+"/").Run()
}

func call(cfg *config.Config, method, path, body string, out any) error {
	req, err := http.NewRequest(method, "http://"+cfg.Listen+path, strings.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set(server.APIHeader, "1")
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := (&http.Client{Timeout: 6 * time.Minute}).Do(req)
	if err != nil {
		return errDaemonNotRunning
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(resp.Body)
		var failed auth.Error // a failed sign-in says why as JSON
		if json.Unmarshal(msg, &failed) == nil && failed.Cause != "" {
			if failed.Detail != "" {
				return fmt.Errorf("sign-in failed: %s (%s)", failed.Cause, failed.Detail)
			}
			return errors.New("sign-in failed: " + failed.Cause)
		}
		return errors.New(strings.TrimSpace(string(msg)))
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}
