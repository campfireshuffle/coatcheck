// Package config loads the profiles and servers that CoatCheck routes to.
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
	"unicode"
	"uuid"

	"github.com/BurntSushi/toml"

	"github.com/campfireshuffle/coatcheck/internal/skills"
	"github.com/campfireshuffle/coatcheck/internal/vault"
)

const DefaultListen = "127.0.0.1:7777"

// ErrSelf refuses a server URL that would route coatcheck's requests back into itself.
var ErrSelf = errors.New("That URL is CoatCheck itself.")

// Fallback names the profile that cannot be removed or renamed. People see it as no profile.
const Fallback = "default"

// fallbackID is fixed so every read of a config without the fallback agrees on its endpoints.
const fallbackID = "00000000-0000-7000-8000-000000000000"

type Config struct {
	Listen   string     `toml:"listen"`
	Admin    *bool      `toml:"admin,omitempty"`
	Profiles []*Profile `toml:"profiles"`
	Servers  []*Server  `toml:"servers"`
}

// Profile groups server sign-ins. Every server joins at least one profile.
// The profile named Fallback always exists and holds servers with no other profile.
type Profile struct {
	ID   string `toml:"id" json:"id"`
	Name string `toml:"name" json:"name"`
	Icon string `toml:"icon" json:"icon"` // short text, usually one emoji
}

// Server is an upstream (URL) or a local skills folder (Dir), never both.
type Server struct {
	ID       string       `toml:"id"`
	Name     string       `toml:"name"`
	URL      string       `toml:"url,omitempty"`
	Dir      string       `toml:"dir,omitempty"`
	Icon     string       `toml:"icon"`
	Profiles []Membership `toml:"profiles"`

	// Skills is the folder snapshot taken by Load; edits show after a reload.
	Skills      *skills.Set `toml:"-"`
	SkillsError string      `toml:"-"`
}

// Membership puts a server in a profile. Credential names the Keychain item
// holding its sign-in; none means signed out.
type Membership struct {
	ID         string `toml:"id"`
	Credential string `toml:"credential,omitempty"`
}

// MarshalTOML writes an inline table, so a server's profiles stay on one line.
func (m Membership) MarshalTOML() ([]byte, error) {
	out := "{ id = " + strconv.Quote(m.ID)
	if m.Credential != "" {
		out += ", credential = " + strconv.Quote(m.Credential)
	}
	return []byte(out + " }"), nil
}

// Membership returns s's membership in the profile with this ID, or nil.
func (s *Server) Membership(profileID string) *Membership {
	for i := range s.Profiles {
		if s.Profiles[i].ID == profileID {
			return &s.Profiles[i]
		}
	}
	return nil
}

// ProfileIDs lists the IDs of the profiles s is in.
func (s *Server) ProfileIDs() []string {
	ids := make([]string, len(s.Profiles))
	for i, m := range s.Profiles {
		ids[i] = m.ID
	}
	return ids
}

const shapeError = "use [[profiles]] (id, name, icon = short text such as an emoji) and [[servers]] (id, name, url or dir, profiles = [{ id = profile id }])"

var namePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)
var suffixPattern = regexp.MustCompile(`^[0-9a-f]{12}$`)
var uuidPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
var credentialPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

// validName rejects ID-shaped names so a reference never means two entities.
func validName(name string) bool {
	return namePattern.MatchString(name) && !suffixPattern.MatchString(name) && !uuidPattern.MatchString(name)
}

// hostPattern accepts ASCII DNS names with a letter-led final label. International hosts would need IDNA.
var hostPattern = regexp.MustCompile(`(?i)^([a-z0-9-]+\.)*[a-z][a-z0-9-]*\.?$`)

// newUUID is replaced in tests to force suffix clashes.
var newUUID = uuid.NewV7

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

// Load reads the config and snapshots each skills folder. Folder failures stay
// on the server so the rest of the config remains usable.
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

// Read reads only the config file, without accessing skills folders.
// A missing file yields an empty config.
func Read(path string) (*Config, error) {
	cfg := &Config{Listen: DefaultListen}
	var shape map[string]any
	if _, err := toml.DecodeFile(path, &shape); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	_, servers := shape["servers"].(map[string]any)
	_, profiles := shape["profiles"].(map[string]any)
	if servers || profiles || shape["accounts"] != nil || bareProfileIDs(shape) {
		return nil, fmt.Errorf("%s: %s", path, shapeError)
	}
	meta, err := toml.DecodeFile(path, cfg)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	if keys := meta.Undecoded(); len(keys) > 0 {
		return nil, fmt.Errorf("%s: unknown key %s; %s", path, keys[0], shapeError)
	}
	cfg.ensureFallback()
	for _, s := range cfg.Servers {
		cfg.settle(s)
	}
	if err := cfg.validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return cfg, nil
}

// bareProfileIDs reports a server listing its profiles as plain IDs.
func bareProfileIDs(shape map[string]any) bool {
	servers, _ := shape["servers"].([]map[string]any)
	for _, s := range servers {
		profiles, _ := s["profiles"].([]any)
		for _, p := range profiles {
			if _, ok := p.(string); ok {
				return true
			}
		}
	}
	return false
}

// Save writes the config atomically.
func (c *Config) Save(path string) error {
	c.ensureFallback()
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

// Member returns the server and profile only when the server is in the profile.
func (c *Config) Member(serverRef, profileRef string) (*Server, *Profile) {
	s, p := c.Server(serverRef), c.Profile(profileRef)
	if s == nil || p == nil || s.Membership(p.ID) == nil {
		return nil, nil
	}
	return s, p
}

// Route resolves endpoint path segments by their 12-hex ID suffixes alone.
func (c *Config) Route(profileSegment, serverSegment string) (*Server, *Profile) {
	pid, sid := segmentSuffix(profileSegment), segmentSuffix(serverSegment)
	if pid == "" || sid == "" {
		return nil, nil
	}
	var p *Profile
	for _, candidate := range c.Profiles {
		if Suffix(candidate.ID) == pid {
			p = candidate
		}
	}
	for _, s := range c.Servers {
		if p != nil && Suffix(s.ID) == sid && s.Membership(p.ID) != nil {
			return s, p
		}
	}
	return nil, nil
}

// segmentSuffix accepts "<suffix>" or "<anything>-<suffix>".
func segmentSuffix(segment string) string {
	suffix := Suffix(segment)
	if !suffixPattern.MatchString(suffix) || (len(segment) > 12 && segment[len(segment)-13] != '-') {
		return ""
	}
	return suffix
}

// Endpoint derives the canonical local route.
func (c *Config) Endpoint(s *Server, p *Profile) string {
	return "http://" + c.Listen + "/v1/mcp/" + p.Name + "-" + Suffix(p.ID) + "/" + s.Name + "-" + Suffix(s.ID)
}

// SetProfile creates or updates the profile found by ref; definition.Name renames it.
func (c *Config) SetProfile(ref string, definition Profile) (*Profile, error) {
	p := c.Profile(ref)
	if p == nil {
		p = &Profile{ID: c.newID(), Name: ref}
		c.Profiles = append(c.Profiles, p)
	}
	if definition.Name != "" {
		if p.Name == Fallback && definition.Name != Fallback {
			return nil, errors.New("this profile cannot be renamed")
		}
		p.Name = definition.Name
	}
	p.Icon = definition.Icon
	return p, c.validate()
}

// RemoveProfile deletes a profile, returning the servers that left it. A server
// in no other profile moves to the fallback with its sign-in; the others lose theirs.
func (c *Config) RemoveProfile(ref string) (*Profile, []*Server, error) {
	c.ensureFallback()
	p := c.Profile(ref)
	if p == nil {
		return nil, nil, fmt.Errorf("no profile %q", ref)
	}
	if p == c.Profile(Fallback) {
		return nil, nil, errors.New("this profile cannot be removed")
	}
	var left []*Server
	for _, s := range c.Servers {
		if m := s.Membership(p.ID); m != nil {
			c.leave(s, p.ID, m.Credential)
			left = append(left, s)
		}
	}
	c.Profiles = slices.DeleteFunc(c.Profiles, func(q *Profile) bool { return q == p })
	return p, left, c.validate()
}

// leave drops one membership; a server left in no profile joins the fallback with credential.
func (c *Config) leave(s *Server, profileID, credential string) {
	s.Profiles = slices.DeleteFunc(s.Profiles, func(m Membership) bool { return m.ID == profileID })
	if len(s.Profiles) == 0 {
		s.Profiles = []Membership{{ID: c.Profile(Fallback).ID, Credential: credential}}
	}
}

// settle keeps the fallback exclusive: a server joining another profile leaves
// it, and the fallback's sign-in moves to the first profile without one.
func (c *Config) settle(s *Server) {
	fallback := c.Profile(Fallback)
	i := slices.IndexFunc(s.Profiles, func(m Membership) bool { return m.ID == fallback.ID })
	if i < 0 || len(s.Profiles) == 1 {
		return
	}
	credential := s.Profiles[i].Credential
	s.Profiles = slices.Delete(s.Profiles, i, i+1)
	if s.Profiles[0].Credential == "" {
		s.Profiles[0].Credential = credential
	}
}

// ReplaceServer sets the whole definition of the server found by ref, in the
// profiles named by name or ID; definition.Name renames an existing server.
// A membership keeps its sign-in only while the server's origin stays the same.
func (c *Config) ReplaceServer(ref string, definition *Server, profiles []string) (*Server, error) {
	if definition.Dir == "" && c.Self(definition.URL) {
		return nil, ErrSelf
	}
	c.ensureFallback()
	s := c.Server(ref)
	if s == nil {
		s = &Server{ID: c.newID(), Name: ref}
		c.Servers = append(c.Servers, s)
	}
	fallback := c.Profile(Fallback)
	if len(s.Profiles) == 1 && s.Profiles[0].ID == fallback.ID && len(profiles) > 0 &&
		!slices.ContainsFunc(profiles, func(ref string) bool { return c.Profile(ref) == fallback }) {
		// A server in no profile that joins one takes its sign-in along.
		profiles = append(slices.Clone(profiles), fallback.ID)
	}
	members := []Membership{}
	for _, profile := range profiles {
		p := c.Profile(profile)
		if p == nil {
			return nil, fmt.Errorf("no profile %q", profile)
		}
		m := Membership{ID: p.ID}
		if old := s.Membership(p.ID); old != nil && definition.Dir == "" && vault.Origin(definition.URL) == vault.Origin(s.URL) {
			m.Credential = old.Credential
		}
		members = append(members, m)
	}
	if definition.Name != "" {
		s.Name = definition.Name
	}
	s.URL, s.Dir, s.Icon, s.Profiles = definition.URL, definition.Dir, definition.Icon, members
	c.settle(s)
	s.Skills, s.SkillsError = definition.Skills, definition.SkillsError
	return s, c.validate()
}

// SetServer points name at rawURL and adds it to profile, creating either if
// needed. An empty profile keeps an existing server's profiles or picks the fallback.
func (c *Config) SetServer(name, profile, rawURL string) error {
	c.ensureFallback()
	var profiles []string
	if old := c.Server(name); old != nil {
		profiles = old.ProfileIDs()
	}
	if profile == "" && profiles == nil {
		profile = Fallback
	}
	if profile != "" {
		p := c.Profile(profile)
		if p == nil {
			var err error
			if p, err = c.SetProfile(profile, Profile{}); err != nil {
				return err
			}
		}
		if !slices.Contains(profiles, p.ID) {
			profiles = append(profiles, p.ID)
		}
	}
	_, err := c.ReplaceServer(name, &Server{URL: rawURL}, profiles)
	return err
}

// Resolve accepts "server/profile", or a bare server when it has one profile.
func (c *Config) Resolve(target string) (*Server, *Profile, error) {
	name, profile, explicit := strings.Cut(target, "/")
	s := c.Server(name)
	if s == nil {
		return nil, nil, fmt.Errorf("no server %q", name)
	}
	if !explicit && len(s.Profiles) == 1 {
		profile = s.Profiles[0].ID
	}
	if s, p := c.Member(name, profile); s != nil {
		return s, p, nil
	}
	return nil, nil, fmt.Errorf("use %s/<profile>", name)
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

// ensureFallback creates the fallback profile when it is missing.
func (c *Config) ensureFallback() {
	if c.Profile(Fallback) != nil {
		return
	}
	id := fallbackID
	if slices.ContainsFunc(c.Profiles, func(p *Profile) bool { return Suffix(p.ID) == Suffix(id) }) {
		id = c.newID()
	}
	c.Profiles = append([]*Profile{{ID: id, Name: Fallback}}, c.Profiles...)
}

func (c *Config) validate() error {
	if c.Listen == "" {
		c.Listen = DefaultListen
	}
	if err := validateListen(c.Listen); err != nil {
		return err
	}
	ids := map[string]bool{}
	if err := c.validateProfiles(ids); err != nil {
		return err
	}
	names, credentials := map[string]bool{}, map[string]bool{}
	for _, s := range c.Servers {
		if s == nil || !validName(s.Name) {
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
		if len(s.Profiles) == 0 {
			return fmt.Errorf("server %s: join at least one profile", s.Name)
		}
		if err := c.validateServer(s, credentials); err != nil {
			return err
		}
	}
	return nil
}

func (c *Config) validateProfiles(ids map[string]bool) error {
	names := map[string]bool{}
	for _, p := range c.Profiles {
		if p == nil || !validName(p.Name) || names[p.Name] {
			return errors.New("profile names must be unique lowercase letters, digits and dashes, not an ID")
		}
		names[p.Name] = true
		if p.Icon == "" {
			p.Icon = "•"
		}
		if slices.Contains(retiredIcons, p.Icon) {
			return fmt.Errorf("profile %s: icon %q is a retired icon name; %s", p.Name, p.Icon, shapeError)
		}
		if !validIcon(p.Icon) {
			return fmt.Errorf("profile %s: icon must be at most 64 bytes of text without control characters", p.Name)
		}
		if err := checkID(ids, "profile", p.Name, p.ID); err != nil {
			return err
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
	seen := map[string]bool{}
	for _, m := range s.Profiles {
		p := c.Profile(m.ID)
		if p == nil || p.ID != m.ID || seen[m.ID] {
			return fmt.Errorf("server %s: unknown or duplicate profile id %q", s.Name, m.ID)
		}
		seen[m.ID] = true
		if m.Credential == "" {
			continue
		}
		if !credentialPattern.MatchString(m.Credential) || credentials[m.Credential] || s.Dir != "" {
			return fmt.Errorf("server %s: credential must be a unique id from sign-in, and only on url servers", s.Name)
		}
		credentials[m.Credential] = true
	}
	if (s.URL == "") == (s.Dir == "") {
		return fmt.Errorf("server %s: set exactly one of url or dir", s.Name)
	}
	if s.Dir != "" {
		return nil
	}
	if err := validateUpstream(s.URL); err != nil {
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

func validateUpstream(raw string) error {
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

// retiredIcons were built-in icon names; a config still naming one predates text icons.
var retiredIcons = []string{"user", "briefcase", "house", "code", "flask", "book", "rocket"}

// validIcon bounds the bytes, not the characters: the UI hints at 8 characters,
// and 64 bytes leave room for the longest RGI emoji sequences.
func validIcon(icon string) bool {
	return len(icon) <= 64 && !strings.ContainsFunc(icon, func(r rune) bool {
		return unicode.IsControl(r) || unicode.In(r, unicode.Zl, unicode.Zp)
	})
}
