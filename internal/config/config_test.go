package config

import (
	"strings"
	"testing"
)

// setServer points name at rawURL, creating the server if needed, and tags
// it with profile, creating that too. An empty profile tags it with none.
func setServer(c *Config, name, profile, rawURL string) error {
	s, err := c.ReplaceServer(name, &Server{URL: rawURL}, nil)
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

func TestUpstreamQueryRejected(t *testing.T) {
	for query, ok := range map[string]bool{"": true, "?": true, "?key=value": false, "?&": false, "?;": false, "?%": false, "?=value": false, "?%FF=value": false} {
		err := setServer(&Config{}, "work", "x", "https://example.com/mcp"+query)
		if (err == nil) != ok || err != nil && !strings.Contains(err.Error(), "query") {
			t.Errorf("%q: %v, want ok=%v", query, err, ok)
		}
	}
}
