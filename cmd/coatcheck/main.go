// Command coatcheck signs in to MCP servers once and serves each one, per
// profile, at its own local URL for every agent harness on this Mac.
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

Usage: coatcheck <command> [options]
Example: coatcheck status

Commands:
  serve     Run the router (brew services runs this for you)
  status    Show profiles, servers, endpoints and sign-in state
  add       Add a server to a profile
  remove    Remove a server from a profile
  login     Sign in to a server for a profile (opens the browser)
  logout    Forget the sign-in for a server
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
}

func newFlags(name, purpose, example string) *commandFlags {
	fs := &commandFlags{
		FlagSet: flag.NewFlagSet(name, flag.ContinueOnError),
		aliases: make(map[string]string),
	}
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
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	if *help {
		fs.showHelp()
		return flag.ErrHelp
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

func targetFlag(fs *commandFlags) *string {
	t := fs.String("target", "", "`profile/server` to use")
	fs.alias("target", "t")
	return t
}

func dryRunFlag(fs *commandFlags) *bool {
	dry := fs.Bool("dry-run", false, "Preview the change")
	fs.alias("dry-run", "d")
	return dry
}

func splitTarget(t string) (string, string, error) {
	profile, srv, ok := strings.Cut(t, "/")
	if !ok || profile == "" || srv == "" {
		return "", "", fmt.Errorf("--target must look like profile/server, got %q", t)
	}
	return profile, srv, nil
}

func status(args []string) error {
	fs := newFlags("status", "Show profiles, endpoints and sign-in state.", "status")
	if err := fs.parse(args); err != nil {
		return err
	}
	_, cfg, err := loadConfig()
	if err != nil {
		return err
	}
	var st struct {
		Profiles []struct {
			Name    string
			Servers []struct {
				Name, URL, Endpoint string
				SignedIn            bool
			}
		}
	}
	if err := call(cfg, http.MethodGet, "/api/status", "", &st); err != nil {
		return err
	}
	if len(st.Profiles) == 0 {
		fmt.Println("No servers yet. Add one: coatcheck add -t work/linear --url https://mcp.linear.app/mcp")
		return nil
	}
	for _, p := range st.Profiles {
		fmt.Println(p.Name)
		for _, s := range p.Servers {
			state := "not signed in"
			if s.SignedIn {
				state = "signed in"
			}
			fmt.Printf("  %-16s %-14s %s\n", s.Name, state, s.Endpoint)
		}
	}
	return nil
}

func add(args []string) error {
	fs := newFlags("add", "Add a server to a profile.", "add -t work/linear -u https://mcp.linear.app/mcp")
	target := targetFlag(fs)
	rawURL := fs.String("url", "", "Upstream MCP server `URL`")
	fs.alias("url", "u")
	dry := dryRunFlag(fs)
	if err := fs.parse(args); err != nil {
		return err
	}
	profile, name, err := splitTarget(*target)
	if err != nil {
		return err
	}
	if *rawURL == "" {
		return errors.New("--url is required")
	}
	path, cfg, err := loadConfig()
	if err != nil {
		return err
	}
	previous := cfg.Server(profile, name)
	if err := cfg.SetServer(profile, name, *rawURL); err != nil {
		return err
	}
	endpoint := "http://" + cfg.Listen + "/" + profile + "/" + name + "/mcp"
	if *dry {
		fmt.Printf("would add %s/%s → %s (served at %s)\n", profile, name, *rawURL, endpoint)
		return nil
	}
	if previous != nil && vault.Origin(previous.URL) != vault.Origin(*rawURL) {
		if err := vault.Delete(profile + "/" + name); err != nil {
			return fmt.Errorf("forget previous sign-in: %w", err)
		}
	}
	if err := cfg.Save(path); err != nil {
		return err
	}
	reload(cfg)
	fmt.Printf("added %s/%s\n  endpoint: %s\n  next: coatcheck login -t %s/%s\n", profile, name, endpoint, profile, name)
	return nil
}

func remove(args []string) error {
	fs := newFlags("remove", "Remove a server and its sign-in.", "remove -t work/linear")
	target := targetFlag(fs)
	dry := dryRunFlag(fs)
	if err := fs.parse(args); err != nil {
		return err
	}
	profile, name, err := splitTarget(*target)
	if err != nil {
		return err
	}
	_, cfg, err := loadConfig()
	if err != nil {
		return err
	}
	if cfg.Server(profile, name) == nil {
		return fmt.Errorf("no server %s/%s", profile, name)
	}
	if *dry {
		fmt.Printf("would remove %s/%s and its sign-in\n", profile, name)
		return nil
	}
	if err := call(cfg, http.MethodDelete, "/api/servers/"+profile+"/"+name, "", nil); err != nil {
		return err
	}
	fmt.Printf("removed %s/%s\n", profile, name)
	return nil
}

func login(args []string) error {
	fs := newFlags("login", "Sign in to a server in your browser.", "login -t work/linear")
	target := targetFlag(fs)
	if err := fs.parse(args); err != nil {
		return err
	}
	profile, name, err := splitTarget(*target)
	if err != nil {
		return err
	}
	_, cfg, err := loadConfig()
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "Opening the browser to sign in to %s/%s…\n", profile, name)
	var out struct{ Result string }
	if err := call(cfg, http.MethodPost, "/api/login/"+profile+"/"+name, "", &out); err != nil {
		return err
	}
	fmt.Printf("%s/%s: %s\n", profile, name, out.Result)
	return nil
}

func logout(args []string) error {
	fs := newFlags("logout", "Forget the sign-in for a server.", "logout -t work/linear")
	target := targetFlag(fs)
	if err := fs.parse(args); err != nil {
		return err
	}
	profile, name, err := splitTarget(*target)
	if err != nil {
		return err
	}
	_, cfg, err := loadConfig()
	if err != nil {
		return err
	}
	if err := call(cfg, http.MethodPost, "/api/logout/"+profile+"/"+name, "", nil); err != nil {
		return err
	}
	fmt.Printf("signed out of %s/%s\n", profile, name)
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
func reload(cfg *config.Config) {
	_ = call(cfg, http.MethodPost, "/api/reload", "", nil)
}

func call(cfg *config.Config, method, path, body string, out any) error {
	req, err := http.NewRequest(method, "http://"+cfg.Listen+path, strings.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set(server.APIHeader, "1")
	resp, err := (&http.Client{Timeout: 6 * time.Minute}).Do(req)
	if err != nil {
		return fmt.Errorf("coatcheck is not running (start it: brew services start coatcheck, or coatcheck serve)")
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
