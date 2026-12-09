// Package config loads the profiles and servers that CoatCheck routes to.
package config

import (
	"bytes"
	"crypto/sha256"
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

// Config is what the user declares. Which sign-in each server uses is state,
// kept apart so the config file can live in a dotfiles repo.
type Config struct {
	Listen   string     `toml:"listen"`
	Admin    *bool      `toml:"admin,omitempty"`
	Profiles []*Profile `toml:"profiles"`
	Servers  []*Server  `toml:"servers"`
}

// Profile groups servers. The profile named Fallback always exists and holds
// servers given no other profile.
type Profile struct {
	ID   string `toml:"id" json:"id"`
	Name string `toml:"name" json:"name"`
	Icon string `toml:"icon" json:"icon"` // short text, usually one emoji
}

// Server is an upstream (URL) or a local skills folder (Dir), never both, in
// one profile. Credential names the stored sign-in; none means signed out.
// It lives in the state, never in the config file.
type Server struct {
	ID         string `toml:"id"`
	Name       string `toml:"name"`
	URL        string `toml:"url,omitempty"`
	Dir        string `toml:"dir,omitempty"`
	Icon       string `toml:"icon"`
	Profile    string `toml:"profile"`
	Credential string `toml:"-"`

	// Aliases are earlier (profile, server) ID pairs whose endpoints still reach this server.
	Aliases []Alias `toml:"aliases,omitempty"`

	// Memberships is the older shape, one entry per profile; Read splits it into servers.
	Memberships []membership `toml:"profiles,omitempty"`

	// Skills is the folder snapshot taken by Load; edits show after a reload.
	Skills      *skills.Set `toml:"-"`
	SkillsError string      `toml:"-"`
}

// Alias is a profile and server ID pair that an endpoint once named.
type Alias struct {
	Profile string `toml:"profile"`
	Server  string `toml:"server"`
}

func (a Alias) matches(pid, sid string) bool {
	return Suffix(a.Profile) == pid && Suffix(a.Server) == sid
}

type membership struct {
	ID string `toml:"id"`
}

const shapeError = "use [[profiles]] (id, name, icon = short text such as an emoji) and [[servers]] (id, name, url or dir, profile = profile id)"

const credentialError = "sign-ins live in the state folder now, not the config: delete the credential lines, then sign in again"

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

// readFile reads only the config file.
func readFile(path string) (*Config, error) {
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
	if namesSignIn(shape) {
		return nil, fmt.Errorf("%s: %s", path, credentialError)
	}
	meta, err := toml.DecodeFile(path, cfg)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	if keys := meta.Undecoded(); len(keys) > 0 {
		return nil, fmt.Errorf("%s: unknown key %s; %s", path, keys[0], shapeError)
	}
	cfg.ensureFallback()
	if err := cfg.split(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := cfg.validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return cfg, nil
}

// namesSignIn reports a server naming its sign-in, which lives in the state.
func namesSignIn(shape map[string]any) bool {
	servers, _ := shape["servers"].([]map[string]any)
	for _, s := range servers {
		profiles, _ := s["profiles"].([]any)
		if s["credential"] != nil || slices.ContainsFunc(profiles, func(p any) bool { m, _ := p.(map[string]any); return m["credential"] != nil }) {
			return true
		}
	}
	return false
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

// Save commits c: the config file, rewritten only when what it declares
// changed, then the state, which drops the sign-ins of servers c no longer has.
func (c *Config) Save(path string) error {
	c.ensureFallback()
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

// encode is the config file for c, without sign-ins. The same declarations
// always give the same bytes.
func (c *Config) encode() ([]byte, error) {
	out := *c
	out.Servers = make([]*Server, len(c.Servers))
	for i, s := range c.Servers {
		declared := *s
		declared.Memberships = nil
		out.Servers[i] = &declared
	}
	var b bytes.Buffer
	err := toml.NewEncoder(&b).Encode(out)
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

// Route resolves endpoint path segments to the server whose profile and
// server ID suffixes match, or that holds the pair as an alias.
func (c *Config) Route(profileSegment, serverSegment string) (*Server, *Profile) {
	pid, sid := segmentSuffix(profileSegment), segmentSuffix(serverSegment)
	if pid == "" || sid == "" {
		return nil, nil
	}
	for _, s := range c.Servers {
		if (Alias{s.Profile, s.ID}).matches(pid, sid) {
			return s, c.Profile(s.Profile)
		}
	}
	for _, s := range c.Servers {
		if slices.ContainsFunc(s.Aliases, func(a Alias) bool { return a.matches(pid, sid) }) {
			return s, c.Profile(s.Profile)
		}
	}
	return nil, nil
}

// move puts s in profileID and keeps its previous endpoint as an alias. An
// alias never changes hands: if another server holds the new pair, s takes a
// fresh id, so a pasted endpoint never reaches another sign-in.
func (c *Config) move(s *Server, profileID string) {
	if s.Profile == profileID {
		return
	}
	old := Alias{s.Profile, s.ID}
	if c.aliased(s, profileID) {
		s.ID = c.newID()
	}
	s.Profile = profileID
	s.Aliases = slices.DeleteFunc(append(s.Aliases, old), func(a Alias) bool { return a.matches(Suffix(profileID), Suffix(s.ID)) })
}

// aliased reports whether a server other than s holds (profileID, s.ID) as an alias.
func (c *Config) aliased(s *Server, profileID string) bool {
	return slices.ContainsFunc(c.Servers, func(other *Server) bool {
		return other != s && slices.ContainsFunc(other.Aliases, func(a Alias) bool { return a.matches(Suffix(profileID), Suffix(s.ID)) })
	})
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
func (c *Config) Endpoint(s *Server) string {
	p := c.Profile(s.Profile)
	return "http://" + c.Listen + "/v1/mcp/" + p.Name + "-" + Suffix(p.ID) + "/" + s.Name + "-" + Suffix(s.ID)
}

// InProfile reports whether s is linked to the profile with id profileID.
func (s *Server) InProfile(profileID string) bool { return s.Profile == profileID }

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

// RemoveProfile deletes a profile; its servers move to the fallback with their sign-ins.
func (c *Config) RemoveProfile(ref string) (*Profile, error) {
	c.ensureFallback()
	p := c.Profile(ref)
	if p == nil {
		return nil, fmt.Errorf("no profile %q", ref)
	}
	fallback := c.Profile(Fallback)
	if p == fallback {
		return nil, errors.New("this profile cannot be removed")
	}
	for _, s := range c.Servers {
		if s.Profile == p.ID {
			c.move(s, fallback.ID)
		}
	}
	c.Profiles = slices.DeleteFunc(c.Profiles, func(q *Profile) bool { return q == p })
	return p, c.validate()
}

// ReplaceServer sets the whole definition of the server found by ref;
// definition.Name renames it and definition.Profile, a profile name or ID,
// moves it. An empty profile keeps the server's own, or picks the fallback.
// The sign-in moves with the server and stays while its origin stays the same.
func (c *Config) ReplaceServer(ref string, definition *Server) (*Server, error) {
	if definition.Dir == "" && c.Self(definition.URL) {
		return nil, ErrSelf
	}
	c.ensureFallback()
	s := c.Server(ref)
	if s == nil {
		s = &Server{ID: c.newID(), Name: ref, Profile: c.Profile(Fallback).ID}
		c.Servers = append(c.Servers, s)
	}
	if definition.Profile != "" {
		p := c.Profile(definition.Profile)
		if p == nil {
			return nil, fmt.Errorf("no profile %q", definition.Profile)
		}
		c.move(s, p.ID)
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

// SetServer points name at rawURL in profile, creating either if needed. An
// empty profile keeps an existing server's profile or picks the fallback.
func (c *Config) SetServer(name, profile, rawURL string) error {
	if profile != "" && c.Profile(profile) == nil {
		if _, err := c.SetProfile(profile, Profile{}); err != nil {
			return err
		}
	}
	icon := ""
	if old := c.Server(name); old != nil {
		icon = old.Icon
	}
	_, err := c.ReplaceServer(name, &Server{URL: rawURL, Icon: icon, Profile: profile})
	return err
}

// split turns each server listing several profiles into one server per
// profile. The first keeps the server's ID and
// name; the others get an ID derived from both IDs, so every read agrees,
// and keep the old endpoint as an alias.
func (c *Config) split() error {
	var out []*Server
	for _, s := range c.Servers {
		if s == nil || len(s.Memberships) == 0 {
			if s != nil && s.Profile == "" {
				s.Profile = c.Profile(Fallback).ID
			}
			out = append(out, s)
			continue
		}
		if s.Profile != "" {
			return fmt.Errorf("server %s: use profile, not profiles", s.Name)
		}
		for i, m := range s.Memberships {
			one := *s
			one.Memberships, one.Profile = nil, m.ID
			if i > 0 {
				one.ID = splitID(s.ID, m.ID)
				one.Name = c.freeName(s.Name + "-" + c.profileName(m.ID))
				one.Aliases = []Alias{{m.ID, s.ID}}
			}
			out = append(out, &one)
			c.Servers = append(c.Servers, &one) // later names see this one as taken
		}
	}
	c.Servers = out
	return nil
}

func (c *Config) profileName(id string) string {
	if p := c.Profile(id); p != nil && p.ID == id {
		return p.Name
	}
	return "copy"
}

// freeName returns name, or name-2, name-3 and so on, whichever no server uses.
func (c *Config) freeName(name string) string {
	for n := 2; c.Server(name) != nil; n++ {
		name = strings.TrimSuffix(name, "-"+strconv.Itoa(n-1)) + "-" + strconv.Itoa(n)
	}
	return name
}

// splitID derives a UUIDv7-shaped ID from a server and a profile ID.
func splitID(serverID, profileID string) string {
	sum := sha256.Sum256([]byte(serverID + "/" + profileID))
	sum[6] = 0x70 | sum[6]&0x0f
	sum[8] = 0x80 | sum[8]&0x3f
	return fmt.Sprintf("%x-%x-%x-%x-%x", sum[0:4], sum[4:6], sum[6:8], sum[8:10], sum[10:16])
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
		if err := c.validateServer(s, credentials); err != nil {
			return err
		}
	}
	return c.validateAliases()
}

// validateAliases keeps every endpoint pair on at most one server.
func (c *Config) validateAliases() error {
	pairs := map[string]bool{}
	for _, s := range c.Servers {
		pairs[Suffix(s.Profile)+"/"+Suffix(s.ID)] = true
	}
	for _, s := range c.Servers {
		for _, a := range s.Aliases {
			key := Suffix(a.Profile) + "/" + Suffix(a.Server)
			if !suffixPattern.MatchString(Suffix(a.Profile)) || !suffixPattern.MatchString(Suffix(a.Server)) || pairs[key] {
				return fmt.Errorf("server %s: each alias must be a profile and server id no other endpoint uses", s.Name)
			}
			pairs[key] = true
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
	if p := c.Profile(s.Profile); p == nil || p.ID != s.Profile {
		return fmt.Errorf("server %s: unknown profile id %q", s.Name, s.Profile)
	}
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
