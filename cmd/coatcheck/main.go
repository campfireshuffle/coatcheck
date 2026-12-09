// Command coatcheck serves MCP servers at a local URL per profile.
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
	"path/filepath"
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
  add       Add <server> <url> [-p profile]
  remove    Remove <server>[/<profile>]
  login     Sign in to <server>/<profile> (opens the browser)
  logout    Forget the sign-in for <server>/<profile>
  profile   Manage profiles: add, rename, remove, list
  ui        Open the web UI
  version   Print the version (-v, --version)

  -h, --help  Show help (or run coatcheck help <command>)

Config: ~/.config/coatcheck/config.toml (override with COATCHECK_CONFIG).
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
		// Profile is the only option that consumes a separate value.
		if arg == "-p" || arg == "--profile" {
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
	// Sessions live next to the config, so a throwaway COATCHECK_CONFIG never
	// touches the real ones.
	if err := vault.UseFiles(filepath.Join(filepath.Dir(path), "sessions")); err != nil {
		return err
	}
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
	var st statusOutput
	if err := call(cfg, http.MethodGet, "/v1/status", "", &st); err != nil {
		return err
	}
	if len(st.Servers) == 0 {
		fmt.Println("no servers")
		return nil
	}
	for _, s := range st.Servers {
		fmt.Println(s.Name)
		for _, a := range s.Profiles {
			state := "not signed in"
			if a.SignedIn {
				state = "signed in"
			}
			if a.Available {
				state = "ready"
			}
			if a.Unavailable != "" {
				state = a.Unavailable
			}
			fmt.Printf("  %-16s %-14s %s\n", shown(a.Name), state, a.Endpoint)
		}
	}
	return nil
}

type statusOutput struct {
	Servers []struct {
		Name     string
		Profiles []struct {
			Name, Endpoint, Unavailable string
			SignedIn, Available         bool
		}
	}
}

func add(args []string) error {
	fs := newFlags("add", "Add a server and profile.", "add linear https://mcp.linear.app/mcp -p work")
	fs.operands = 2
	profile := fs.String("profile", "", "`profile` to add (default: none)")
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
	// The daemon assigns IDs, so send existing memberships by ID and the new profile by name.
	var profiles []string
	if old := cfg.Server(name); old != nil {
		profiles = old.ProfileIDs()
	}
	known := cfg.Profile(*profile)
	if *profile != "" && (known == nil || !slices.Contains(profiles, known.ID)) {
		profiles = append(profiles, *profile)
	}
	if err := cfg.SetServer(name, *profile, rawURL); err != nil {
		return err
	}
	if len(profiles) == 0 {
		profiles = []string{config.Fallback}
	}
	target := name
	if *profile != "" {
		target += "/" + *profile
	}
	if *dry {
		fmt.Printf("would add %s → %s\n", target, rawURL)
		return nil
	}
	if *profile != "" && known == nil {
		if err := call(cfg, http.MethodPut, "/v1/profiles/"+*profile, "{}", nil); err != nil {
			return err
		}
	}
	body, err := json.Marshal(map[string]any{"url": rawURL, "profiles": profiles})
	if err != nil {
		return err
	}
	if err := call(cfg, http.MethodPut, "/v1/servers/"+name, string(body), nil); err != nil {
		return err
	}
	var st statusOutput
	if err := call(cfg, http.MethodGet, "/v1/status", "", &st); err != nil {
		return err
	}
	fmt.Printf("added %s\n", name)
	for _, s := range st.Servers {
		if s.Name != name {
			continue
		}
		for _, p := range s.Profiles {
			target := name + "/" + p.Name
			if len(s.Profiles) == 1 {
				target = name
			}
			fmt.Printf("  %s: %s\n", shown(p.Name), p.Endpoint)
			switch {
			case p.Unavailable != "":
				fmt.Printf("    %s\n", p.Unavailable)
			case !p.Available && !p.SignedIn:
				fmt.Printf("    next: coatcheck login %s\n", target)
			}
		}
	}
	return nil
}

func remove(args []string) error {
	fs := newFlags("remove", "Remove a server or profile and its sign-in.", "remove linear/work")
	fs.operands = 1
	dry := dryRunFlag(fs)
	if err := fs.parse(args); err != nil {
		return err
	}
	target := fs.Arg(0)
	_, cfg, err := loadConfig()
	if err != nil {
		return err
	}
	if strings.Contains(target, "/") {
		if _, _, err := cfg.Resolve(target); err != nil {
			return err
		}
	} else if cfg.Server(target) == nil {
		return fmt.Errorf("no server %q", target)
	}
	if *dry {
		fmt.Printf("would remove %s and its sign-in\n", target)
		return nil
	}
	if err := call(cfg, http.MethodDelete, "/v1/servers/"+strings.Replace(target, "/", "?profile=", 1), "", nil); err != nil {
		return err
	}
	fmt.Printf("removed %s\n", target)
	return nil
}
func login(args []string) error {
	fs := newFlags("login", "Sign in to a server in your browser.", "login linear/work")
	fs.operands = 1
	if err := fs.parse(args); err != nil {
		return err
	}
	_, cfg, err := loadConfig()
	if err != nil {
		return err
	}
	srv, profile, err := cfg.Resolve(fs.Arg(0))
	if err != nil {
		return err
	}
	target := srv.Name + "/" + profile.Name
	var st statusOutput
	if err := call(cfg, http.MethodGet, "/v1/status", "", &st); err != nil {
		return err
	}
	if needsSignIn(st, srv.Name, profile.Name) {
		fmt.Fprintf(os.Stderr, "Opening the browser to sign in to %s…\n", target)
	}
	var out struct{ Result string }
	if err := call(cfg, http.MethodPost, "/v1/sign-in/"+profile.Name+"/"+srv.Name, "", &out); err != nil {
		return err
	}
	fmt.Printf("%s: %s\n", target, out.Result)
	return nil
}
func needsSignIn(st statusOutput, server, profile string) bool {
	for _, s := range st.Servers {
		for _, p := range s.Profiles {
			if s.Name == server && p.Name == profile {
				return !p.Available && p.Unavailable == ""
			}
		}
	}
	return false
}

func logout(args []string) error {
	fs := newFlags("logout", "Forget the sign-in for a server profile.", "logout linear/work")
	fs.operands = 1
	if err := fs.parse(args); err != nil {
		return err
	}
	_, cfg, err := loadConfig()
	if err != nil {
		return err
	}
	srv, profile, err := cfg.Resolve(fs.Arg(0))
	if err != nil {
		return err
	}
	if err := call(cfg, http.MethodPost, "/v1/sign-out/"+profile.Name+"/"+srv.Name, "", nil); err != nil {
		return err
	}
	fmt.Printf("signed out of %s/%s\n", srv.Name, profile.Name)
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
		var profiles []struct {
			Name    string
			Servers []struct{ Name, Endpoint string }
		}
		if err := call(cfg, http.MethodGet, "/v1/profiles", "", &profiles); err != nil {
			return err
		}
		for _, p := range profiles {
			fmt.Println(shown(p.Name))
			for _, s := range p.Servers {
				fmt.Printf("  %-16s %s\n", s.Name, s.Endpoint)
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

// shown is how a profile name reads in output.
func shown(profile string) string {
	if profile == config.Fallback {
		return "(no profile)"
	}
	return profile
}
