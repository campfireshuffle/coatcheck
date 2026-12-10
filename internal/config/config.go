// Package config loads the profiles and servers that CoatCheck routes to.
package config

import (
	"bytes"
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
	"unicode"
	"uuid"

	"github.com/BurntSushi/toml"

	"github.com/campfireshuffle/coatcheck/internal/skills"
	"github.com/campfireshuffle/coatcheck/internal/vault"
)

const DefaultListen = "127.0.0.1:7777"

// ErrSelf refuses a server URL that would route coatcheck's requests back into itself.
var ErrSelf = errors.New("That URL is CoatCheck itself.")

// Config is what the user declares. Which sign-in each server uses is state,
// kept apart so the config file can live in a dotfiles repo.
type Config struct {
	Listen   string     `toml:"listen"`
	Servers  []*Server  `toml:"servers"`
	Profiles []*Profile `toml:"profiles"`
}

// Profile is a tag: it names a set of servers by ID. A server may be in any
// number of profiles, or none.
type Profile struct {
	ID      string   `toml:"id" json:"id"`
	Name    string   `toml:"name" json:"name"`
	Icon    string   `toml:"icon" json:"icon"` // short text, usually one emoji
	Servers []string `toml:"servers" json:"servers"`
}

// Server is an upstream (URL) or a local skills folder (Dir), never both.
// Credential names the stored sign-in; none means signed out. It lives in the
// state, never in the config file.
type Server struct {
	ID         string `toml:"id"`
	Name       string `toml:"name"`
	URL        string `toml:"url,omitempty"`
	Dir        string `toml:"dir,omitempty"`
	Icon       string `toml:"icon"`
	Credential string `toml:"-"`

	// Skills is the folder snapshot taken by Load; edits show after a restart or a save of the folder.
	Skills      *skills.Set `toml:"-"`
	SkillsError string      `toml:"-"`
}

const shapeError = "use [[servers]] (id, name, url or dir, icon) and [[profiles]] (id, name, icon, servers = server ids)"

var namePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)
var suffixPattern = regexp.MustCompile(`^[0-9a-f]{12}$`)
var uuidPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
var credentialPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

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

// Load reads the config and its state and snapshots each skills folder.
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

// Read reads the config and its state, without accessing skills folders or
// writing anything. A missing file yields an empty config.
func Read(path string) (*Config, error) {
	cfg, err := readFile(path)
	if err != nil {
		return nil, err
	}
	dir, err := StateDir(path)
	if err != nil {
		return nil, err
	}
	st, err := ReadState(dir)
	if err != nil {
		return nil, err
	}
	cfg.attach(st)
	if err := cfg.validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Join(dir, "state.json"), err)
	}
	return cfg, nil
}

// readFile reads only the config file. A file in another shape is refused
// with one line naming this one.
func readFile(path string) (*Config, error) {
	cfg := &Config{Listen: DefaultListen}
	meta, err := toml.DecodeFile(path, cfg)
	var syntax toml.ParseError
	switch {
	case errors.Is(err, os.ErrNotExist):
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

// Save commits c: the config file, rewritten only when what it declares
// changed, then the state, which drops the sign-ins of servers c no longer has.
func (c *Config) Save(path string) error {
	if err := c.validate(); err != nil {
		return err
	}
	dir, err := StateDir(path)
	if err != nil {
		return err
	}
	declared, err := c.encode()
	if err != nil {
		return err
	}
	rewrite := true
	_, missing := os.Stat(path)
	if current, err := readFile(path); err == nil && missing == nil {
		saved, err := current.encode()
		rewrite = err != nil || !bytes.Equal(saved, declared)
	}
	if rewrite {
		if err := writeFile(path, declared); err != nil {
			return err
		}
	}
	return c.state().save(dir)
}

// SaveState saves only the state: which sign-in each of c's servers uses.
// The config file is never read back or written.
func (c *Config) SaveState(path string) error {
	if err := c.validate(); err != nil {
		return err
	}
	dir, err := StateDir(path)
	if err != nil {
		return err
	}
	return c.state().save(dir)
}

// encode is the config file for c, without sign-ins. The same declarations
// always give the same bytes.
func (c *Config) encode() ([]byte, error) {
	var b bytes.Buffer
	err := toml.NewEncoder(&b).Encode(c)
	return b.Bytes(), err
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

// Endpoint is the server's local URL. It never changes on a rename of
// anything else or a change of profiles.
func (c *Config) Endpoint(s *Server) string {
	return "http://" + c.Listen + "/v1/mcp/" + s.Name + "-" + Suffix(s.ID)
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
// profiles; nil keeps them. The sign-in stays while the origin stays the same.
func (c *Config) ReplaceServer(ref string, definition *Server, profiles []string) (*Server, error) {
	if definition.Dir == "" && c.Self(definition.URL) {
		return nil, ErrSelf
	}
	var tagged []*Profile
	for _, ref := range profiles {
		p := c.Profile(ref)
		if p == nil {
			return nil, fmt.Errorf("no profile %q", ref)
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
	if definition.Dir != "" || vault.Origin(definition.URL) != vault.Origin(s.URL) {
		s.Credential = ""
	}
	if definition.Name != "" {
		s.Name = definition.Name
	}
	s.URL, s.Dir, s.Icon = definition.URL, definition.Dir, definition.Icon
	s.Skills, s.SkillsError = definition.Skills, definition.SkillsError
	return s, c.validate()
}

// SetServer points name at rawURL, creating the server if needed, and adds it
// to profile, creating that too. An empty profile adds it to none.
func (c *Config) SetServer(name, profile, rawURL string) error {
	icon := ""
	if old := c.Server(name); old != nil {
		icon = old.Icon
	}
	s, err := c.ReplaceServer(name, &Server{URL: rawURL, Icon: icon}, nil)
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
	if err := validateListen(c.Listen); err != nil {
		return err
	}
	ids := map[string]bool{}
	names, credentials := map[string]bool{}, map[string]bool{}
	for _, s := range c.Servers {
		if s == nil || !ValidName(s.Name) {
			return errors.New("server names: use lowercase letters, digits and dashes, not an ID")
		}
		if names[s.Name] {
			return fmt.Errorf("server %s: name already used", s.Name)
		}
		names[s.Name] = true
		if err := checkID(ids, "server", s.Name, s.ID); err != nil {
			return err
		}
		if s.Icon == "" {
			s.Icon = "auto"
		}
		if err := c.validateServer(s, credentials); err != nil {
			return err
		}
	}
	return c.validateLinks()
}

// validateLinks checks the profiles; each lists existing servers, once each.
func (c *Config) validateLinks() error {
	ids, names := map[string]bool{}, map[string]bool{}
	for _, p := range c.Profiles {
		if p == nil || !ValidName(p.Name) || names[p.Name] {
			return errors.New("profile names must be unique lowercase letters, digits and dashes, not an ID")
		}
		names[p.Name] = true
		if p.Icon == "" {
			p.Icon = "•"
		}
		if !ValidIcon(p.Icon) {
			return fmt.Errorf("profile %s: icon must be at most 64 bytes of text without control characters", p.Name)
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

func (c *Config) validateServer(s *Server, credentials map[string]bool) error {
	if s.Credential != "" {
		if !credentialPattern.MatchString(s.Credential) || credentials[s.Credential] || s.Dir != "" {
			return fmt.Errorf("server %s: credential must be a unique id from sign-in, and only on url servers", s.Name)
		}
		credentials[s.Credential] = true
	}
	if (s.URL == "") == (s.Dir == "") {
		return fmt.Errorf("server %s: set exactly one of url or dir", s.Name)
	}
	if s.Dir != "" {
		return nil
	}
	if err := ValidateURL(s.URL); err != nil {
		return fmt.Errorf("server %s: %w", s.Name, err)
	}
	if u, _ := url.Parse(s.URL); u.RawQuery != "" {
		return fmt.Errorf("server %s: url must not contain a query", s.Name)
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

// Self reports whether address, a host and port, reaches the loopback
// listener at listen: any loopback or unspecified host on its port.
func Self(listen, address string) bool {
	_, own, _ := net.SplitHostPort(listen)
	host, port, err := net.SplitHostPort(address)
	if err != nil || port != own {
		return false
	}
	ip := net.ParseIP(host)
	return strings.EqualFold(strings.TrimSuffix(host, "."), "localhost") || ip != nil && (ip.IsLoopback() || ip.IsUnspecified())
}

func validateListen(address string) error {
	host, port, err := net.SplitHostPort(address)
	number, portErr := strconv.ParseUint(port, 10, 16)
	if err != nil || portErr != nil || number == 0 || strconv.FormatUint(number, 10) != port || (host != "localhost" && !net.ParseIP(host).IsLoopback()) {
		return fmt.Errorf("listen must be a loopback address with port 1-65535")
	}
	return nil
}

// ValidateURL checks an upstream URL: http(s), a plain host, https except on loopback.
func ValidateURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return fmt.Errorf("url must be http(s) with a host")
	}
	if u.User != nil || strings.Contains(raw, "#") {
		return fmt.Errorf("url must not contain a user, password or fragment")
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

// ValidIcon bounds the bytes, not the characters: the UI hints at 8 characters,
// and 64 bytes leave room for the longest RGI emoji sequences.
func ValidIcon(icon string) bool {
	return len(icon) <= 64 && !strings.ContainsFunc(icon, func(r rune) bool {
		return unicode.IsControl(r) || unicode.In(r, unicode.Zl, unicode.Zp)
	})
}
