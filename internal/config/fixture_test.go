package config

import (
	"os"
	"path/filepath"
	"testing"
)

const (
	workID   = "01900000-0000-7000-8000-00000000a001"
	homeID   = "01900000-0000-7000-8000-00000000a002"
	serverID = "01900000-0000-7000-8000-00000000b001"
	otherID  = "01900000-0000-7000-8000-00000000b002"
)

const exampleURL = "url = 'https://example.com/mcp'\n"

// fixture prefixes servers with an empty work and home profile.
func fixture(servers string) string {
	return "[[profiles]]\nid = '" + workID + "'\nname = 'work'\n" +
		"[[profiles]]\nid = '" + homeID + "'\nname = 'home'\n" + servers
}

// team is a config whose one server, team, has these fields.
func team(fields string) string {
	return fixture("[[servers]]\nid = '" + serverID + "'\nname = 'team'\n" + fields + "\n")
}

// load loads a config file holding body.
func load(t *testing.T, body string) (*Config, string, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	return cfg, path, err
}
