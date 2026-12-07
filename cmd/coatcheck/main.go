// Command coatcheck serves MCP servers at a local URL per account.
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
	"strings"
	"time"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/server"
	"github.com/campfireshuffle/coatcheck/internal/vault"
	"github.com/campfireshuffle/coatcheck/web"
)

var version = "dev"

const usage = `coatcheck: sign in to MCP servers once, use them from every harness.

Usage: coatcheck <command> [arguments] [options]
Example: coatcheck add linear https://mcp.linear.app/mcp -a work

Commands:
  serve     Run the router
  status    Show servers, accounts, endpoints and sign-in state
  add       Add <server> <url> [-a account]
  remove    Remove <server>[/<account>]
  login     Sign in to <server>/<account> (opens the browser)
  logout    Forget the sign-in for <server>/<account>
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
		fmt.Fprintln(os.Stderr, "coatcheck:", err)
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
		// Account is the only option that consumes a separate value.
		if arg == "-a" || arg == "--account" {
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
	cfg, err := config.Load(path)
	return path, cfg, err
}
func serve(args []string) error {
	fs := newFlags("serve", "Run the router.", "serve")
	if err := fs.parse(args); err != nil {
		return err
	}
	path, cfg, err := loadConfig()
	if err != nil {
		return err
	}
	srv := server.New(path, cfg, web.Dist())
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
	fs := newFlags("status", "Show servers, accounts, endpoints and sign-in state.", "status")
	if err := fs.parse(args); err != nil {
		return err
	}
	_, cfg, err := loadConfig()
	if err != nil {
		return err
	}
	var st struct {
		Servers []struct {
			Name     string
			Accounts []struct {
				Name, Endpoint, Unavailable string
				SignedIn                    bool
			}
		}
	}
	if err := call(cfg, http.MethodGet, "/api/status", "", &st); err != nil {
		return err
	}
	if len(st.Servers) == 0 {
		fmt.Println("no servers")
		return nil
	}
	for _, s := range st.Servers {
		fmt.Println(s.Name)
		for _, a := range s.Accounts {
			state := "not signed in"
			if a.SignedIn {
				state = "signed in"
			}
			if a.Unavailable != "" {
				state = "unavailable"
			}
			fmt.Printf("  %-16s %-14s %s\n", a.Name, state, a.Endpoint)
		}
	}
	return nil
}
func add(args []string) error {
	fs := newFlags("add", "Add a server and account.", "add linear https://mcp.linear.app/mcp -a work")
	fs.operands = 2
	account := fs.String("account", "default", "`account` to add")
	fs.alias("account", "a")
	dry := dryRunFlag(fs)
	if err := fs.parse(args); err != nil {
		return err
	}
	name, rawURL := fs.Arg(0), fs.Arg(1)
	if *account == "" {
		return errors.New("account must not be empty")
	}
	path, cfg, err := loadConfig()
	if err != nil {
		return err
	}
	previous := cfg.Servers[name]
	if err := cfg.SetServer(name, *account, rawURL); err != nil {
		return err
	}
	endpoint := cfg.Endpoint(name, *account)
	if *dry {
		fmt.Printf("would add %s/%s → %s (served at %s)\n", name, *account, rawURL, endpoint)
		return nil
	}
	if previous != nil && vault.Origin(previous.URL) != vault.Origin(rawURL) {
		for _, a := range previous.Accounts {
			if err := vault.Delete(name + "/" + a); err != nil {
				return fmt.Errorf("forget previous sign-in: %w", err)
			}
		}
	}
	if err := cfg.Save(path); err != nil {
		return err
	}
	reload(cfg)
	fmt.Printf("added %s/%s\n  endpoint: %s\n  next: coatcheck login %s/%s\n", name, *account, endpoint, name, *account)
	return nil
}
func remove(args []string) error {
	fs := newFlags("remove", "Remove a server or account and its sign-in.", "remove linear/work")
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
	} else if cfg.Servers[target] == nil {
		return fmt.Errorf("no server %q", target)
	}
	if *dry {
		fmt.Printf("would remove %s and its sign-in\n", target)
		return nil
	}
	if err := call(cfg, http.MethodDelete, "/api/servers/"+target, "", nil); err != nil {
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
	name, account, err := cfg.Resolve(fs.Arg(0))
	if err != nil {
		return err
	}
	target := name + "/" + account
	fmt.Fprintf(os.Stderr, "Opening the browser to sign in to %s…\n", target)
	var out struct{ Result string }
	if err := call(cfg, http.MethodPost, "/api/login/"+target, "", &out); err != nil {
		return err
	}
	fmt.Printf("%s: %s\n", target, out.Result)
	return nil
}
func logout(args []string) error {
	fs := newFlags("logout", "Forget the sign-in for a server account.", "logout linear/work")
	fs.operands = 1
	if err := fs.parse(args); err != nil {
		return err
	}
	_, cfg, err := loadConfig()
	if err != nil {
		return err
	}
	name, account, err := cfg.Resolve(fs.Arg(0))
	if err != nil {
		return err
	}
	target := name + "/" + account
	if err := call(cfg, http.MethodPost, "/api/logout/"+target, "", nil); err != nil {
		return err
	}
	fmt.Printf("signed out of %s\n", target)
	return nil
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

// reload asks a running daemon to pick up config changes; it is fine if none runs.
func reload(cfg *config.Config) { _ = call(cfg, http.MethodPost, "/api/reload", "", nil) }
func call(cfg *config.Config, method, path, body string, out any) error {
	req, err := http.NewRequest(method, "http://"+cfg.Listen+path, strings.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set(server.APIHeader, "1")
	resp, err := (&http.Client{Timeout: 6 * time.Minute}).Do(req)
	if err != nil {
		return errors.New("coatcheck is not running (start it: brew services start coatcheck, or coatcheck serve)")
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(resp.Body)
		return errors.New(strings.TrimSpace(string(msg)))
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}
