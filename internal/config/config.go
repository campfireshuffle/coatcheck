// Package config loads the servers and accounts that coatcheck routes to.
package config

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
)

const DefaultListen = "127.0.0.1:7777"

type Config struct {
	Listen  string             `toml:"listen"`
	Servers map[string]*Server `toml:"servers"`
}

type Server struct {
	URL      string   `toml:"url"`
	Accounts []string `toml:"accounts"`
}

var namePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// shortcut: accept ASCII DNS names with letter-led final labels; use IDNA if international hosts are needed.
var hostPattern = regexp.MustCompile(`(?i)^([a-z0-9-]+\.)*[a-z][a-z0-9-]*\.?$`)

// Reserved server names collide with local routes.
var reserved = map[string]bool{"api": true, "oauth": true, "assets": true, "skills": true}

// Path returns the config file location, honouring COATCHECK_CONFIG.
func Path() (string, error) {
	if p := os.Getenv("COATCHECK_CONFIG"); p != "" {
		return p, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "coatcheck", "config.toml"), nil
}

// Load reads the config file. A missing file yields an empty config.
func Load(path string) (*Config, error) {
	cfg := &Config{Listen: DefaultListen, Servers: map[string]*Server{}}
	meta, err := toml.DecodeFile(path, cfg)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	if meta.IsDefined("profiles") {
		return nil, errors.New("use [servers.<name>] with url and accounts, not profiles")
	}
	if err := cfg.validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return cfg, nil
}

// Save writes the config atomically.
func (c *Config) Save(path string) error {
	if err := c.validate(); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".config-*.toml")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := toml.NewEncoder(tmp).Encode(c); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// Server returns the server only when its account exists.
func (c *Config) Server(name, account string) *Server {
	s := c.Servers[name]
	if s != nil && slices.Contains(s.Accounts, account) {
		return s
	}
	return nil
}

// SetServer updates the shared URL and adds an account if needed.
func (c *Config) SetServer(name, account, rawURL string) error {
	if c.Servers == nil {
		c.Servers = map[string]*Server{}
	}
	s := &Server{URL: rawURL}
	if old := c.Servers[name]; old != nil {
		s.Accounts = append([]string{}, old.Accounts...)
	}
	if !slices.Contains(s.Accounts, account) {
		s.Accounts = append(s.Accounts, account)
	}
	c.Servers[name] = s
	return c.validate()
}

// Resolve accepts a bare server only when it has one account.
func (c *Config) Resolve(target string) (string, string, error) {
	name, account, explicit := strings.Cut(target, "/")
	s := c.Servers[name]
	if s == nil {
		return "", "", fmt.Errorf("no server %q", name)
	}
	if !explicit && len(s.Accounts) == 1 {
		account = s.Accounts[0]
	}
	if c.Server(name, account) == nil {
		return "", "", fmt.Errorf("use %s/<account>", name)
	}
	return name, account, nil
}

// Endpoint derives the one local route shape.
func (c *Config) Endpoint(name, account string) string {
	return "http://" + c.Listen + "/" + name + "/" + account + "/mcp"
}

func (c *Config) validate() error {
	if c.Listen == "" {
		c.Listen = DefaultListen
	}
	if err := validateListen(c.Listen); err != nil {
		return err
	}
	for name, s := range c.Servers {
		if reserved[name] {
			return fmt.Errorf("server %q is reserved", name)
		}
		if !namePattern.MatchString(name) {
			return fmt.Errorf("server %q: use lowercase letters, digits and dashes", name)
		}
		if s == nil {
			return fmt.Errorf("server %q is empty", name)
		}
		if s.Accounts == nil {
			s.Accounts = []string{"default"}
		}
		if len(s.Accounts) == 0 {
			return fmt.Errorf("server %q needs at least one account", name)
		}
		seen := map[string]bool{}
		for _, account := range s.Accounts {
			if !namePattern.MatchString(account) || seen[account] {
				return fmt.Errorf("server %s: invalid or duplicate account %q", name, account)
			}
			seen[account] = true
		}
		if err := validateUpstream(s.URL); err != nil {
			return fmt.Errorf("server %s/%s: %w", name, strings.Join(s.Accounts, ","), err)
		}
		u, _ := url.Parse(s.URL)
		if u.RawQuery != "" {
			return fmt.Errorf("server %s: url must not contain a query", name)
		}
	}
	return nil
}

func validateListen(address string) error {
	host, port, err := net.SplitHostPort(address)
	number, portErr := strconv.ParseUint(port, 10, 16)
	if err != nil || portErr != nil || number == 0 || strconv.FormatUint(number, 10) != port || (host != "localhost" && !net.ParseIP(host).IsLoopback()) {
		return fmt.Errorf("listen must be a loopback address with port 1-65535")
	}
	return nil
}

func validateUpstream(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return fmt.Errorf("url must be http(s) with a host")
	}
	host, port := u.Hostname(), u.Port()
	ip := net.ParseIP(host)
	if ip == nil && (!hostPattern.MatchString(host) || strings.Contains("."+strings.ToLower(host), ".xn--")) {
		return fmt.Errorf("url must have an IP literal or ASCII hostname")
	}
	authority := host
	if strings.Contains(host, ":") {
		authority = "[" + host + "]"
	}
	if port != "" {
		number, err := strconv.ParseUint(port, 10, 16)
		if err != nil || number == 0 {
			return fmt.Errorf("url port must be 1-65535")
		}
		authority += ":" + port
	}
	if u.Host != authority {
		return fmt.Errorf("url has an invalid authority")
	}
	if u.Scheme == "http" && host != "localhost" && !ip.IsLoopback() {
		return fmt.Errorf("url must use https except on loopback")
	}
	return nil
}
