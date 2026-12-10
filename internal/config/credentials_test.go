package config

import (
	"os"
	"path/filepath"
	"testing"
)

func alpha(fields string) string {
	return fixture("[[servers]]\nid = '" + serverID + "'\nname = 'alpha'\nurl = 'https://example.com/mcp'\n" + fields + "\n")
}

func load(t *testing.T, body string) (*Config, string, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	return cfg, path, err
}
