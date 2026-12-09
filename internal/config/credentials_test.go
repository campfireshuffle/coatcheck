package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const credential = "0123456789abcdef0123456789abcdef"

func alpha(fields string) string {
	return fixture("[[servers]]\nid = '" + serverID + "'\nname = 'alpha'\nurl = 'https://example.com/mcp'\n" + fields + "\n")
}

func load(t *testing.T, body string) (*Config, string, error) {
	return loadSignedIn(t, body, nil)
}

// loadSignedIn loads body with state holding signedIn, server ID to credential.
func loadSignedIn(t *testing.T, body string, signedIn map[string]string) (*Config, string, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	dir, _ := StateDir(path)
	if err := (&State{Credentials: signedIn}).save(dir); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	return cfg, path, err
}

func TestInvalidCredentials(t *testing.T) {
	twice := alpha("") +
		"[[servers]]\nid = '" + otherID + "'\nname = 'beta'\nurl = 'https://example.com/mcp'\n"
	if _, _, err := loadSignedIn(t, twice, map[string]string{serverID: credential, otherID: credential}); err == nil || !strings.Contains(err.Error(), "credential") {
		t.Errorf("one sign-in on two servers: %v", err)
	}
}

// The sign-in stays while the origin stays the same, whatever the profiles.
func TestReplaceServerKeepsTheCredentialOnlyForTheSameOrigin(t *testing.T) {
	for url, kept := range map[string]bool{
		"https://example.com:443/other": true,
		"https://other.example/mcp":     false,
		"https://example.com:8443/mcp":  false,
	} {
		cfg, _, err := loadSignedIn(t, alpha(""), map[string]string{serverID: credential})
		if err != nil {
			t.Fatal(err)
		}
		srv, err := cfg.ReplaceServer("alpha", &Server{URL: url}, []string{"home"})
		if err != nil {
			t.Fatal(err)
		}
		if (srv.Credential == credential) != kept || !slices.Equal(cfg.ProfilesOf(srv), []string{homeID}) {
			t.Errorf("%s: %+v", url, srv)
		}
	}
}
