// Package config loads the profiles and servers that CoatCheck routes to.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"uuid"

	"github.com/BurntSushi/toml"

	"github.com/campfireshuffle/coatcheck/internal/skills"
	"github.com/campfireshuffle/coatcheck/internal/stdio"
)

const DefaultListen = "127.0.0.1:7777"

// The icons an entity has when the file sets none.
const (
	defaultServerIcon  = "auto"
	defaultProfileIcon = "•"
)

// ErrSelf refuses a server URL that would route coatcheck's requests back into itself.
var ErrSelf = errors.New("url is CoatCheck itself")

// FieldError is a refusal about one field, named as the config file and the
// admin tools name it, so a form can show the message beside it.
type FieldError struct {
	Field string `json:"field"`
	Err   error  `json:"-"`
}

func (e FieldError) Error() string { return e.Err.Error() }
func (e FieldError) Unwrap() error { return e.Err }

// Config is what the user declares. Sign-ins are state, kept apart so the
// config file can live in a dotfiles repo.
type Config struct {
	Listen   string     `toml:"listen,omitempty"`
	Servers  []*Server  `toml:"servers,omitempty"`
	Profiles []*Profile `toml:"profiles,omitempty"`
}

// Profile is a tag: it names a set of servers by ID. A server may be in any
// number of profiles, or none.
type Profile struct {
	ID      string   `toml:"id" json:"id"`
	Name    string   `toml:"name" json:"name"`
	Icon    string   `toml:"icon,omitempty" json:"icon"` // short text, usually one emoji
	Servers []string `toml:"servers,omitempty" json:"servers"`
}

// Server is one of an upstream (URL), a local skills folder (Dir) or a
// stdio server (Command, with Env and Cwd).
type Server struct {
	ID      string            `toml:"id"`
	Name    string            `toml:"name"`
	URL     string            `toml:"url,omitempty"`
	Dir     string            `toml:"dir,omitempty"`
	Command string            `toml:"command,omitempty"`
	Env     map[string]string `toml:"env,omitempty"`
	Cwd     string            `toml:"cwd,omitempty"`
	Icon    string            `toml:"icon,omitempty"`
	// SignIn is how a URL server signs in, when discovery is not enough.
	SignIn

	// Skills is the folder snapshot taken by Load; edits show after a restart or a save of the folder.
	Skills      *skills.Set `toml:"-"`
	SkillsError string      `toml:"-"`
}

// SignIn is how a URL server signs in, flat in its table (decision 004 A′).
// Secrets, the client secret and the API key, are state, never config.
type SignIn struct {
	// ClientID is a pre-registered OAuth client, signed in as instead of
	// registering one (MCP 2025-11-25, "Client Registration Approaches").
	ClientID string `toml:"client_id,omitempty"`
	// Scopes, when set, are what a sign-in asks for instead of the discovered ones.
	Scopes []string `toml:"scopes,omitempty"`
	// AuthorizationServer is the issuer to sign in at when the server
	// publishes no protected resource metadata, the spec's "pre-configured
	// values"; with metadata, it is not used.
	AuthorizationServer string `toml:"authorization_server,omitempty"`
	// APIKey is the header that carries the server's API key, instead of an OAuth sign-in.
	APIKey string `toml:"api_key,omitempty"`
}

// KeyValue is the APIKey header's value for key: "Bearer <key>" in
// Authorization, and key as it is in any other header.
func (s SignIn) KeyValue(key string) string {
	if strings.EqualFold(s.APIKey, "Authorization") {
		return "Bearer " + key
	}
	return key
}

const shapeError = "use [[servers]] (id, name, url, dir or command with env and cwd, icon, client_id, scopes, authorization_server, api_key) and [[profiles]] (id, name, icon, servers = server ids)"

var namePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)
var suffixPattern = regexp.MustCompile(`^[0-9a-f]{12}$`)
var uuidPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// ValidName rejects ID-shaped names so a reference never means two entities.
func ValidName(name string) bool {
	return namePattern.MatchString(name) && !suffixPattern.MatchString(name) && !uuidPattern.MatchString(name)
}

// hostPattern accepts ASCII DNS names with a letter-led final label. International hosts would need IDNA.
var hostPattern = regexp.MustCompile(`(?i)^([a-z0-9-]+\.)*[a-z][a-z0-9-]*\.?$`)

// newUUID is replaced in tests to force suffix clashes.
var newUUID = uuid.NewV7

// Path returns the config file location: COATCHECK_CONFIG, or
// $XDG_CONFIG_HOME/coatcheck/config.toml (~/.config/coatcheck/config.toml).
func Path() (string, error) {
	if p := os.Getenv("COATCHECK_CONFIG"); p != "" {
		return p, nil
	}
	return defaultPath()
}

func defaultPath() (string, error) {
	dir, err := xdg("XDG_CONFIG_HOME", ".config")
	return filepath.Join(dir, "config.toml"), err
}

// xdg is coatcheck's folder under an XDG base directory. Relative values
// are ignored, as the spec says.
func xdg(variable, fallback string) (string, error) {
	base := os.Getenv(variable)
	if !filepath.IsAbs(base) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(home, fallback)
	}
	return filepath.Join(base, "coatcheck"), nil
}

// CanonicalDir is a skills folder as the config writes it: absolute and
// clean, under ~/ when inside the home folder, so the file names no account.
// A relative folder is taken from the working directory.
func CanonicalDir(dir string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if dir == "~" || strings.HasPrefix(dir, "~/") {
		dir = filepath.Join(home, dir[1:])
	}
	dir, err = filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(home, dir)
	switch {
	case err != nil || rel == ".." || strings.HasPrefix(rel, "../"):
		return dir, nil
	case rel == ".":
		return "~", nil
	}
	return "~/" + rel, nil
}

// Load reads the config and snapshots each skills folder.
// Folder failures stay on the server so the rest of the config remains usable.
func Load(path string) (*Config, error) {
	cfg, err := Read(path)
	if err != nil {
		return nil, err
	}
	for _, s := range cfg.Servers {
		if s.Dir != "" {
			s.Skills, err = skills.Load(s.Dir)
			if err != nil {
				s.SkillsError = err.Error()
			}
		}
	}
	return cfg, nil
}

// Read reads the config without accessing skills folders or writing
// anything. A missing file yields an empty config. A file in another shape
// is refused with one line naming this one.
func Read(path string) (*Config, error) {
	cfg, err := Reread(path)
	if errors.Is(err, os.ErrNotExist) {
		return &Config{Listen: DefaultListen}, nil
	}
	return cfg, err
}

// missing is the refusal while the config file is missing or a symlink to
// nothing. It is an os.ErrNotExist.
type missing struct{ path string }

func (e missing) Error() string { return filepath.Base(e.path) + " is missing; restore it first" }
func (e missing) Unwrap() error { return os.ErrNotExist }

// Reread is Read for a running daemon: a missing file, or a symlink to one,
// is an error that says so, not an empty config.
func Reread(path string) (*Config, error) {
	cfg := &Config{Listen: DefaultListen}
	meta, err := toml.DecodeFile(path, cfg)
	var syntax toml.ParseError
	switch {
	case errors.Is(err, os.ErrNotExist):
		return nil, missing{path}
	case errors.As(err, &syntax):
		return nil, fmt.Errorf("read %s: %w", path, err)
	case err != nil:
		return nil, fmt.Errorf("%s: %s", path, shapeError)
	case meta.IsDefined("admin"):
		return nil, fmt.Errorf("%s: remove admin: the admin MCP is always on", path)
	case len(meta.Undecoded()) > 0:
		return nil, fmt.Errorf("%s: unknown key %s; %s", path, meta.Undecoded()[0], shapeError)
	}
	if err := cfg.validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return cfg, nil
}

// Save writes the config file, only when what it declares changed.
func (c *Config) Save(path string) error {
	if err := c.validate(); err != nil {
		return err
	}
	declared, err := c.encode()
	if err != nil {
		return err
	}
	rewrite := true
	_, missing := os.Stat(path)
	if current, err := Read(path); err == nil && missing == nil {
		saved, err := current.encode()
		rewrite = err != nil || !bytes.Equal(saved, declared)
	}
	if !rewrite {
		return nil
	}
	return WriteFile(path, declared)
}

// encode is the config file for c, without the values that are defaults.
// The same declarations always give the same bytes.
func (c *Config) encode() ([]byte, error) {
	file := Config{Listen: c.Listen}
	if file.Listen == DefaultListen {
		file.Listen = ""
	}
	for _, s := range c.Servers {
		s := *s
		if s.Icon == defaultServerIcon {
			s.Icon = ""
		}
		file.Servers = append(file.Servers, &s)
	}
	for _, p := range c.Profiles {
		p := *p
		if p.Icon == defaultProfileIcon {
			p.Icon = ""
		}
		file.Profiles = append(file.Profiles, &p)
	}
	var b bytes.Buffer
	err := toml.NewEncoder(&b).Encode(file)
	return b.Bytes(), err
}

// Transport is how CoatCheck reaches the server: http, stdio or skills.
func (s *Server) Transport() string {
	switch {
	case s.Dir != "":
		return "skills"
	case s.Command != "":
		return "stdio"
	}
	return "http"
}

// Suffix is the random tail of an ID that endpoints carry.
func Suffix(id string) string { return id[max(0, len(id)-12):] }

// Profile finds a profile by ID or name.
func (c *Config) Profile(ref string) *Profile {
	return find(c.Profiles, ref, func(p *Profile) (string, string) { return p.ID, p.Name })
}

// Server finds a server by ID or name.
func (c *Config) Server(ref string) *Server {
	return find(c.Servers, ref, func(s *Server) (string, string) { return s.ID, s.Name })
}

func find[T any](entities []*T, ref string, key func(*T) (id, name string)) *T {
	for _, e := range entities {
		if id, name := key(e); id == ref || name == ref {
			return e
		}
	}
	return nil
}

// Route resolves an endpoint path segment, "<name>-<sid12>", to the server
// whose ID ends in sid12. The name is there for people; only the suffix routes.
func (c *Config) Route(segment string) *Server {
	suffix := Suffix(segment)
	if !suffixPattern.MatchString(suffix) || (len(segment) > 12 && segment[len(segment)-13] != '-') {
		return nil
	}
	for _, s := range c.Servers {
		if Suffix(s.ID) == suffix {
			return s
		}
	}
	return nil
}

// Base is the listener's URL as this machine reaches it, for endpoints and
// the sign-in callback.
func (c *Config) Base() string {
	return "http://" + Local(c.Listen)
}

// Endpoint is the server's local URL. It never changes on a rename of
// anything else or a change of profiles.
func (c *Config) Endpoint(s *Server) string {
	return c.Base() + "/v1/mcp/" + s.Name + "-" + Suffix(s.ID)
}

// ProfilesOf lists the IDs of the profiles s is in, in config order.
func (c *Config) ProfilesOf(s *Server) []string {
	ids := []string{}
	for _, p := range c.Profiles {
		if slices.Contains(p.Servers, s.ID) {
			ids = append(ids, p.ID)
		}
	}
	return ids
}

// SetProfile creates or updates the profile found by ref; definition.Name
// renames it. Its servers stay as they are.
func (c *Config) SetProfile(ref string, definition Profile) (*Profile, error) {
	p := c.Profile(ref)
	if p == nil {
		p = &Profile{ID: c.newID(), Name: ref, Servers: []string{}}
		c.Profiles = append(c.Profiles, p)
	}
	if definition.Name != "" {
		p.Name = definition.Name
	}
	p.Icon = definition.Icon
	return p, c.validate()
}

// RemoveProfile deletes a profile. Its servers stay, in their other profiles or none.
func (c *Config) RemoveProfile(ref string) (*Profile, error) {
	p := c.Profile(ref)
	if p == nil {
		return nil, fmt.Errorf("no profile %q", ref)
	}
	c.Profiles = slices.DeleteFunc(c.Profiles, func(q *Profile) bool { return q == p })
	return p, c.validate()
}

// ReplaceServer sets the whole definition of the server found by ref;
// definition.Name renames it. Profiles, names or IDs, replace the server's
// profiles; nil keeps them.
func (c *Config) ReplaceServer(ref string, definition *Server, profiles []string) (*Server, error) {
	if definition.URL != "" && c.Self(definition.URL) {
		return nil, FieldError{"url", ErrSelf}
	}
	var tagged []*Profile
	for _, ref := range profiles {
		p := c.Profile(ref)
		if p == nil {
			return nil, FieldError{"profiles", fmt.Errorf("no profile %q", ref)}
		}
		tagged = append(tagged, p)
	}
	s := c.Server(ref)
	if s == nil {
		s = &Server{ID: c.newID(), Name: ref}
		c.Servers = append(c.Servers, s)
	}
	if profiles != nil {
		for _, p := range c.Profiles {
			c.Link(p, s, slices.Contains(tagged, p))
		}
	}
	if definition.Name != "" {
		s.Name = definition.Name
	}
	s.URL, s.Dir, s.Icon = definition.URL, definition.Dir, definition.Icon
	s.Command, s.Env, s.Cwd = definition.Command, definition.Env, definition.Cwd
	s.Skills, s.SkillsError, s.SignIn = definition.Skills, definition.SkillsError, definition.SignIn
	return s, c.validate()
}

// SetServer points name at rawURL, creating the server if needed, and adds it
// to profile, creating that too. An empty profile adds it to none.
func (c *Config) SetServer(name, profile, rawURL string) error {
	definition := &Server{URL: rawURL}
	if old := c.Server(name); old != nil {
		definition.Icon, definition.SignIn = old.Icon, old.SignIn
	}
	s, err := c.ReplaceServer(name, definition, nil)
	if err != nil || profile == "" {
		return err
	}
	p := c.Profile(profile)
	if p == nil {
		if p, err = c.SetProfile(profile, Profile{}); err != nil {
			return err
		}
	}
	c.Link(p, s, true)
	return c.validate()
}

// RemoveServer deletes the server found by ref and takes it out of every profile.
func (c *Config) RemoveServer(ref string) error {
	s := c.Server(ref)
	if s == nil {
		return fmt.Errorf("no server %q", ref)
	}
	for _, p := range c.Profiles {
		c.Link(p, s, false)
	}
	c.Servers = slices.DeleteFunc(c.Servers, func(other *Server) bool { return other == s })
	return nil
}

// Link puts s in p or takes it out. Other servers keep their place in p.
func (c *Config) Link(p *Profile, s *Server, in bool) {
	at := slices.Index(p.Servers, s.ID)
	switch {
	case in && at < 0:
		p.Servers = append(p.Servers, s.ID)
	case !in && at >= 0:
		p.Servers = slices.Delete(slices.Clone(p.Servers), at, at+1)
	}
}

// newID returns a UUIDv7 whose suffix no profile or server already uses.
func (c *Config) newID() string {
	for {
		id := newUUID().String()
		taken := false
		for _, p := range c.Profiles {
			taken = taken || Suffix(p.ID) == Suffix(id)
		}
		for _, s := range c.Servers {
			taken = taken || Suffix(s.ID) == Suffix(id)
		}
		if !taken {
			return id
		}
	}
}

func (c *Config) validate() error {
	if c.Listen == "" {
		c.Listen = DefaultListen
	}
	if err := ValidateListen(c.Listen); err != nil {
		return err
	}
	ids := map[string]bool{}
	names := map[string]bool{}
	for _, s := range c.Servers {
		if s == nil || !ValidName(s.Name) {
			return errors.New("server names: use lowercase letters, digits and dashes, not an ID")
		}
		if names[s.Name] {
			return FieldError{"name", fmt.Errorf("server names: %s is already used", s.Name)}
		}
		names[s.Name] = true
		if err := checkID(ids, "server", s.Name, s.ID); err != nil {
			return err
		}
		if s.Icon == "" {
			s.Icon = defaultServerIcon
		}
		if err := IconError("server", s.Name, s.Icon); err != nil {
			return err
		}
		if err := c.validateServer(s); err != nil {
			return err
		}
	}
	return c.validateLinks()
}

// validateLinks checks the profiles; each lists existing servers, once each.
func (c *Config) validateLinks() error {
	ids, names := map[string]bool{}, map[string]bool{}
	for _, p := range c.Profiles {
		if p == nil || !ValidName(p.Name) {
			return errors.New("profile names: use lowercase letters, digits and dashes, not an ID")
		}
		if names[p.Name] {
			return FieldError{"name", fmt.Errorf("profile names: %s is already used", p.Name)}
		}
		names[p.Name] = true
		if p.Icon == "" {
			p.Icon = defaultProfileIcon
		}
		if err := IconError("profile", p.Name, p.Icon); err != nil {
			return err
		}
		if err := checkID(ids, "profile", p.Name, p.ID); err != nil {
			return err
		}
		if p.Servers == nil {
			p.Servers = []string{}
		}
		for i, id := range p.Servers {
			if s := c.Server(id); s == nil || s.ID != id || slices.Contains(p.Servers[:i], id) {
				return fmt.Errorf("profile %s: servers must list server ids, each once; %q is not one", p.Name, id)
			}
		}
	}
	return nil
}

// checkID records id's suffix in ids, which is per kind of entity.
func checkID(ids map[string]bool, kind, name, id string) error {
	if id == "" {
		return fmt.Errorf("%s %s: id is missing", kind, name)
	}
	parsed, err := uuid.Parse(id)
	if err != nil || parsed.String() != id || id[14] != '7' {
		return fmt.Errorf("%s %s: id must be a lowercase UUIDv7", kind, name)
	}
	if ids[kind+Suffix(id)] {
		return fmt.Errorf("%s %s: id must end in a unique 12-hex suffix", kind, name)
	}
	ids[kind+Suffix(id)] = true
	return nil
}

func (c *Config) validateServer(s *Server) error {
	if set := len(slices.DeleteFunc([]string{s.URL, s.Dir, s.Command}, func(v string) bool { return v == "" })); set != 1 {
		return fmt.Errorf("server %s: set exactly one of url, dir or command", s.Name)
	}
	if s.Command == "" && (s.Env != nil || s.Cwd != "") {
		return fmt.Errorf("server %s: env and cwd need a command", s.Name)
	}
	if err := s.SignIn.validate(s.URL != ""); err != nil {
		return fmt.Errorf("server %s: %w", s.Name, err)
	}
	switch {
	case s.Dir != "":
		return nil
	case s.Command != "":
		return validateCommand(s)
	}
	if err := ValidateURL(s.URL); err != nil {
		return fmt.Errorf("server %s: %w", s.Name, err)
	}
	return nil
}

// scopeToken is a scope as RFC 6749 §3.3 defines it; clientID is a
// client_id's characters (RFC 6749 Appendix A.1); headerName is an HTTP
// field name (RFC 9110 §5.1).
var (
	scopeToken = regexp.MustCompile(`^[\x21\x23-\x5B\x5D-\x7E]+$`)
	clientID   = regexp.MustCompile(`^[\x20-\x7E]+$`)
	headerName = regexp.MustCompile("^[!#$%&'*+\\-.^_`|~0-9A-Za-z]+$")
)

// notForKeys are the headers an api_key cannot name: the ones HTTP sets
// from the message itself (Host, RFC 9110 §7.2; Content-Length, §8.6;
// Trailer, §6.6.2), the connection-specific ones (RFC 9110 §7.6.1), the
// ones a proxy consumes (§11.7), and the ones the MCP transport sets
// itself (MCP 2025-11-25, Transports: Mcp-Session-Id, MCP-Protocol-Version).
var notForKeys = []string{"Host", "Content-Length", "Transfer-Encoding", "Trailer", "Connection", "Te", "Upgrade", "Keep-Alive", "Proxy-Connection", "Proxy-Authorization", "Proxy-Authenticate", "Mcp-Session-Id", "MCP-Protocol-Version"}

// ErrNeedsURL refuses a sign-in field for a server without a URL.
var ErrNeedsURL = errors.New("client_id, scopes, authorization_server and api_key need a url")

// validate checks s for a server that has a URL, or not. Each refusal
// names the field it is about; scopes = [] is no scopes, as an empty
// value is everywhere else.
func (s *SignIn) validate(hasURL bool) error {
	if len(s.Scopes) == 0 {
		s.Scopes = nil
	}
	var set []string // the fields set, the OAuth ones first
	for _, field := range []struct {
		name string
		set  bool
	}{{"client_id", s.ClientID != ""}, {"scopes", s.Scopes != nil}, {"authorization_server", s.AuthorizationServer != ""}, {"api_key", s.APIKey != ""}} {
		if field.set {
			set = append(set, field.name)
		}
	}
	switch {
	case !hasURL && set != nil:
		return FieldError{set[0], ErrNeedsURL}
	case s.APIKey != "" && set[0] != "api_key":
		return FieldError{"api_key", fmt.Errorf("api_key cannot be combined with %s", set[0])}
	case s.APIKey != "" && !headerName.MatchString(s.APIKey):
		return FieldError{"api_key", errors.New("api_key must be an HTTP header name")}
	case slices.ContainsFunc(notForKeys, func(name string) bool { return strings.EqualFold(name, s.APIKey) }):
		return FieldError{"api_key", fmt.Errorf("api_key cannot be %s, a header that HTTP or MCP sets itself or that is dropped at the next hop", s.APIKey)}
	case s.ClientID != "" && !clientID.MatchString(s.ClientID):
		return FieldError{"client_id", errors.New("client_id must be printable ASCII")}
	case slices.ContainsFunc(s.Scopes, func(scope string) bool { return !scopeToken.MatchString(scope) }):
		return FieldError{"scopes", errors.New("scopes must each be without spaces, quotes or backslashes")}
	case s.AuthorizationServer != "" && !issuer(s.AuthorizationServer):
		return FieldError{"authorization_server", errors.New("authorization_server must be an https URL without a query or fragment")}
	}
	return nil
}

// issuer reports whether raw is an authorization server's issuer: an https
// URL with no query or fragment (RFC 8414 §2), or http on loopback, as the
// SDK takes for testing.
func issuer(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(raw, "#") {
		return false
	}
	ip, _ := netip.ParseAddr(u.Hostname())
	return u.Scheme == "https" || u.Scheme == "http" && (u.Hostname() == "localhost" || ip.IsLoopback())
}

func validateCommand(s *Server) error {
	if _, err := stdio.Words(s.Command); err != nil {
		return fmt.Errorf("server %s: command: %w", s.Name, err)
	}
	for name, value := range s.Env {
		if !stdio.ValidEnvName(name) || strings.ContainsRune(value, 0) {
			return fmt.Errorf("server %s: env: %q is not a variable name with a value", s.Name, name)
		}
	}
	if s.Cwd != "" && s.Cwd != "~" && !strings.HasPrefix(s.Cwd, "~/") && !filepath.IsAbs(s.Cwd) {
		return fmt.Errorf("server %s: cwd must be absolute or under ~/", s.Name)
	}
	return nil
}

// Self reports whether rawURL names this config's own listener.
func (c *Config) Self(rawURL string) bool {
	u, err := url.Parse(rawURL)
	return err == nil && Self(c.Listen, net.JoinHostPort(u.Hostname(), Port(u)))
}

// Port is u's port, or its scheme's default.
func Port(u *url.URL) string {
	if port := u.Port(); port != "" {
		return port
	}
	return map[string]string{"http": "80", "https": "443"}[u.Scheme]
}

// Self reports whether address, a host and port, may reach the listener at
// listen: a loopback, unspecified or own host on its port.
func Self(listen, address string) bool {
	_, own, _ := net.SplitHostPort(listen)
	host, port, err := net.SplitHostPort(address)
	if err != nil || port != own {
		return false
	}
	if strings.EqualFold(strings.TrimSuffix(host, "."), "localhost") {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && (ip.IsLoopback() || ip.IsUnspecified() || Own(ip))
}

// Own reports whether ip is one of this machine's interface addresses.
func Own(ip netip.Addr) bool {
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if prefix, err := netip.ParsePrefix(a.String()); err == nil && prefix.Addr().Unmap() == ip.Unmap() {
			return true
		}
	}
	return false
}

// Loopback reports whether listen binds only this machine's loopback.
func Loopback(listen string) bool {
	host, _, _ := net.SplitHostPort(listen)
	ip, err := netip.ParseAddr(host)
	return host == "localhost" || err == nil && ip.Unmap().IsLoopback()
}

// Local is listen as this machine reaches it: 127.0.0.1 for an unspecified host.
func Local(listen string) string {
	host, port, err := net.SplitHostPort(listen)
	if ip, ipErr := netip.ParseAddr(host); err == nil && ipErr == nil && ip.IsUnspecified() {
		return net.JoinHostPort("127.0.0.1", port)
	}
	return listen
}

// ValidateListen checks a listen address: localhost or an IP, and a port.
func ValidateListen(address string) error {
	host, port, err := net.SplitHostPort(address)
	number, portErr := strconv.ParseUint(port, 10, 16)
	_, ipErr := netip.ParseAddr(host)
	if err != nil || portErr != nil || number == 0 || strconv.FormatUint(number, 10) != port || (host != "localhost" && ipErr != nil) {
		return fmt.Errorf("listen must be localhost or an IP address, with port 1-65535")
	}
	return nil
}

// ValidateURL checks an upstream URL: http(s), a plain host, no query, https except on loopback.
func ValidateURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return fmt.Errorf("url must be http(s) with a host")
	}
	if u.User != nil || strings.Contains(raw, "#") {
		return fmt.Errorf("url must not contain a user, password or fragment")
	}
	if u.RawQuery != "" {
		return fmt.Errorf("url must not contain a query")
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

// iconRule is what ValidIcon asks of an icon.
const iconRule = "icon must be at most 64 bytes of text without control characters"

// IconError is why icon is not valid for the server or profile named, or nil.
func IconError(kind, name, icon string) error {
	if ValidIcon(icon) {
		return nil
	}
	return fmt.Errorf("%s %s: %s", kind, name, iconRule)
}

// ValidIcon bounds the bytes, not the characters: the UI hints at 8 characters,
// and 64 bytes leave room for the longest RGI emoji sequences.
func ValidIcon(icon string) bool {
	return len(icon) <= 64 && !strings.ContainsFunc(icon, func(r rune) bool {
		return unicode.IsControl(r) || unicode.In(r, unicode.Zl, unicode.Zp)
	})
}
