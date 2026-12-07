package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestServerAccounts(t *testing.T) {
	for _, tc := range []struct {
		name, accounts string
		ok             bool
	}{
		{"default", "", true}, {"empty", "accounts = []", false}, {"empty-name", "accounts = ['']", false},
		{"duplicate", "accounts = ['work','work']", false}, {"invalid", "accounts = ['Work']", false},
		{"reserved-account", "accounts = ['api','skills']", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.toml")
			if err := os.WriteFile(path, []byte("[servers.linear]\nurl = 'https://mcp.linear.app/mcp'\n"+tc.accounts+"\n"), 0600); err != nil {
				t.Fatal(err)
			}
			cfg, err := Load(path)
			if (err == nil) != tc.ok {
				t.Fatalf("Load: %v, want ok=%t", err, tc.ok)
			}
			if tc.name == "default" && cfg.Server("linear", "default") == nil {
				t.Fatal("missing default account")
			}
		})
	}
	cfg := &Config{}
	if err := cfg.SetServer("linear", "work", "https://mcp.linear.app/mcp"); err != nil {
		t.Fatal(err)
	}
	if name, account, err := cfg.Resolve("linear"); err != nil || name != "linear" || account != "work" {
		t.Fatalf("single account: %s/%s %v", name, account, err)
	}
	if err := cfg.SetServer("linear", "personal", "https://mcp.linear.app/mcp"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := cfg.Resolve("linear"); err == nil {
		t.Fatal("ambiguous bare server accepted")
	}
	if err := cfg.SetServer("linear", "personal", "https://mcp.linear.app/mcp"); err != nil {
		t.Fatal(err)
	}
	if len(cfg.Servers["linear"].Accounts) != 2 {
		t.Fatal("duplicate account added")
	}
	for _, target := range []string{"linear/", "linear/missing", "linear/work/extra", "missing"} {
		if _, _, err := cfg.Resolve(target); err == nil {
			t.Errorf("accepted %q", target)
		}
	}
}
