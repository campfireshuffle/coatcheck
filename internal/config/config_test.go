package config

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestSetServerValidates(t *testing.T) {
	for _, tt := range []struct {
		profile, name, url string
		ok                 bool
	}{
		{"work", "linear", "https://mcp.linear.app/mcp", true},
		{"api", "x", "https://example.com", true},
		{"Work", "x", "https://example.com", false},
		{"work", "x", "ftp://example.com", false},
	} {
		c := &Config{}
		err := c.SetServer(tt.profile, tt.name, tt.url)
		if (err == nil) != tt.ok {
			t.Errorf("SetServer(%q, %q, %q) error = %v, want ok=%v", tt.profile, tt.name, tt.url, err, tt.ok)
		}
	}
}

func TestUpstreamQueryRejected(t *testing.T) {
	for _, query := range []string{"key=value", "&", ";", "%", "=value", "%FF=value"} {
		t.Run(query, func(t *testing.T) {
			c := &Config{}
			err := c.SetServer("work", "x", "https://example.com/mcp?"+query)
			if err == nil || !strings.Contains(err.Error(), "query") {
				t.Fatalf("expected a query error, got %v", err)
			}
		})
	}
	for _, rawURL := range []string{"https://example.com/mcp", "https://example.com/mcp?"} {
		c := &Config{}
		if err := c.SetServer("work", "x", rawURL); err != nil {
			t.Fatalf("empty query rejected: %v", err)
		}
	}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	c := &Config{}
	if err := c.SetServer("personal", "slack", "https://mcp.slack.com/mcp"); err != nil {
		t.Fatal(err)
	}
	if err := c.Save(path); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if s := got.Server("personal"); s == nil || len(got.ProfilesOf(s)) != 1 || got.ProfilesOf(s)[0] != got.Profile("slack").ID || s.URL != "https://mcp.slack.com/mcp" {
		t.Fatalf("round trip lost the server: %+v", got.Servers)
	}
	if got.Listen != DefaultListen {
		t.Fatalf("Listen = %q, want default", got.Listen)
	}
}
