// Package config loads the profiles and servers that coatcheck routes to.
package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"

	"github.com/BurntSushi/toml"
)

const DefaultListen = "127.0.0.1:7777"

type Config struct {
	Listen   string              `toml:"listen"`
	Profiles map[string]*Profile `toml:"profiles"`
}

type Profile struct {
	Servers map[string]*Server `toml:"servers"`
}

type Server struct {
	URL string `toml:"url"`
}

var namePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// reserved profile names collide with the API, OAuth callback and UI assets.
var reserved = map[string]bool{"api": true, "oauth": true, "assets": true}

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
	cfg := &Config{Listen: DefaultListen, Profiles: map[string]*Profile{}}
	if _, err := toml.DecodeFile(path, cfg); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read %s: %w", path, err)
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

// Server returns the server for profile/name, or nil.
func (c *Config) Server(profile, name string) *Server {
	p := c.Profiles[profile]
	if p == nil {
		return nil
	}
	return p.Servers[name]
}

// SetServer adds or replaces a server in a profile, creating the profile.
func (c *Config) SetServer(profile, name, rawURL string) error {
	if c.Profiles == nil {
		c.Profiles = map[string]*Profile{}
	}
	p := c.Profiles[profile]
	if p == nil {
		p = &Profile{Servers: map[string]*Server{}}
		c.Profiles[profile] = p
	}
	if p.Servers == nil {
		p.Servers = map[string]*Server{}
	}
	p.Servers[name] = &Server{URL: rawURL}
	return c.validate()
}

func (c *Config) validate() error {
	if c.Listen == "" {
		c.Listen = DefaultListen
	}
	if c.Profiles == nil {
		c.Profiles = map[string]*Profile{}
	}
	for pname, p := range c.Profiles {
		if reserved[pname] {
			return fmt.Errorf("profile %q is reserved", pname)
		}
		if !namePattern.MatchString(pname) {
			return fmt.Errorf("profile %q: use lowercase letters, digits and dashes", pname)
		}
		for sname, s := range p.Servers {
			if !namePattern.MatchString(sname) {
				return fmt.Errorf("server %q: use lowercase letters, digits and dashes", sname)
			}
			u, err := url.Parse(s.URL)
			if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
				return fmt.Errorf("server %s/%s: url must be http(s)", pname, sname)
			}
		}
	}
	return nil
}
