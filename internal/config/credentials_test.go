package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const credential = "0123456789abcdef0123456789abcdef"

func linear(profiles string) string {
	return fixture("[[servers]]\nid = '" + serverID + "'\nname = 'linear'\nurl = 'https://example.com/mcp'\nprofiles = " + profiles + "\n")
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

func TestBareProfileIDsNameTheNewShape(t *testing.T) {
	_, _, err := load(t, linear("['"+workID+"']"))
	if err == nil || strings.Contains(err.Error(), "\n") || !strings.Contains(err.Error(), "profiles = [{ id = profile id }]") {
		t.Fatalf("old shape = %v", err)
	}
}

func TestCredentialRoundTrip(t *testing.T) {
	cfg, path, err := load(t, linear("[{ id = '"+workID+"', credential = '"+credential+"' }, { id = '"+homeID+"' }]"))
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	if !strings.Contains(string(raw), `profiles = [{ id = "`+workID+`", credential = "`+credential+`" }, { id = "`+homeID+`" }]`) {
		t.Fatalf("saved:\n%s", raw)
	}
}

func TestInvalidCredentials(t *testing.T) {
	for _, profiles := range []string{
		"[{ id = '" + workID + "', credential = 'work/linear' }]",
		"[{ id = '" + workID + "', credential = '" + credential + "' }, { id = '" + homeID + "', credential = '" + credential + "' }]",
	} {
		if _, _, err := load(t, linear(profiles)); err == nil || !strings.Contains(err.Error(), "credential") {
			t.Errorf("%s: %v", profiles, err)
		}
	}
	dir := fixture("[[servers]]\nid = '" + serverID + "'\nname = 'team'\ndir = '/tmp'\nprofiles = [{ id = '" + workID + "', credential = '" + credential + "' }]\n")
	if _, _, err := load(t, dir); err == nil || !strings.Contains(err.Error(), "credential") {
		t.Errorf("folder with a credential: %v", err)
	}
}

// A server keeps a membership's sign-in only while its origin stays the same.
func TestReplaceServerKeepsCredentialsOnlyForTheSameOrigin(t *testing.T) {
	for url, kept := range map[string]bool{
		"https://example.com:443/other": true,
		"https://other.example/mcp":     false,
		"https://example.com:8443/mcp":  false,
	} {
		cfg, _, err := load(t, linear("[{ id = '"+workID+"', credential = '"+credential+"' }]"))
		if err != nil {
			t.Fatal(err)
		}
		srv, err := cfg.ReplaceServer("linear", &Server{URL: url}, []string{"work", "home"})
		if err != nil {
			t.Fatal(err)
		}
		if (srv.Membership(workID).Credential == credential) != kept || srv.Membership(homeID).Credential != "" {
			t.Errorf("%s: %+v", url, srv.Profiles)
		}
	}
}
