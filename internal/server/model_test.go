package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/zalando/go-keyring"
)

func TestServerFirstModel(t *testing.T) {
	keyring.MockInit()
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("[servers.linear]\nurl = 'https://mcp.linear.app/mcp'\naccounts = ['work', 'personal']\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	h := New(path, cfg, nil).Handler()
	w := credentialRequest(h, "GET", "/api/status", "")
	var status struct {
		Servers []struct {
			Name, URL string
			Accounts  []struct {
				Name, Endpoint string
				SignedIn       bool
			}
		}
	}
	if err := json.Unmarshal(w.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if w.Code != 200 || len(status.Servers) != 1 || status.Servers[0].Name != "linear" || len(status.Servers[0].Accounts) != 2 {
		t.Fatalf("server-first status: %d %s", w.Code, w.Body.String())
	}
	for _, a := range status.Servers[0].Accounts {
		if a.Endpoint != "http://"+cfg.Listen+"/linear/"+a.Name+"/mcp" {
			t.Fatalf("endpoint = %s", a.Endpoint)
		}
	}
	for _, path := range []string{"/api/logout/linear/missing", "/api/servers/linear/missing"} {
		method := "POST"
		if strings.Contains(path, "servers") {
			method = "DELETE"
		}
		if w := credentialRequest(h, method, path, ""); w.Code < 400 {
			t.Fatalf("unknown target succeeded: %s", path)
		}
	}
}

func TestRejectProfilesConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("[profiles.work.servers.linear]\nurl = 'https://mcp.linear.app/mcp'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err := config.Load(path)
	if err == nil || !strings.Contains(err.Error(), "servers") || strings.Contains(err.Error(), "\n") {
		t.Fatalf("want one-line new-shape error, got %v", err)
	}
}
