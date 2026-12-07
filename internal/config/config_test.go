package config

import (
	"path/filepath"
	"testing"
)

func TestSetServerValidates(t *testing.T) {
	for _, tt := range []struct {
		profile, name, url string
		ok                 bool
	}{
		{"work", "linear", "https://mcp.linear.app/mcp", true},
		{"api", "x", "https://example.com", false},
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
	if s := got.Server("personal", "slack"); s == nil || s.URL != "https://mcp.slack.com/mcp" {
		t.Fatalf("round trip lost the server: %+v", got.Profiles)
	}
	if got.Listen != DefaultListen {
		t.Fatalf("Listen = %q, want default", got.Listen)
	}
}
