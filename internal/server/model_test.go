package server

import (
	"encoding/json"
	"net/http/httptest"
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

func TestAccountMutations(t *testing.T) {
	keyring.MockInit()
	path := filepath.Join(t.TempDir(), "config.toml")
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	h := New(path, cfg, nil).Handler()
	for _, body := range []string{
		`{"name":"linear","url":"https://mcp.linear.app/mcp"}`,
		`{"name":"linear","account":"work","url":"https://mcp.linear.app/mcp"}`,
	} {
		if w := credentialRequest(h, "POST", "/api/servers", body); w.Code != 204 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	for _, account := range []string{"default", "work"} {
		if err := keyring.Set("coatcheck", "linear/"+account, "session"); err != nil {
			t.Fatal(err)
		}
	}
	if w := credentialRequest(h, "DELETE", "/api/servers/linear/work", ""); w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
	cfg, err = config.Load(path)
	if err != nil || cfg.Server("linear", "default") == nil || cfg.Server("linear", "work") != nil {
		t.Fatalf("remove account: %+v %v", cfg, err)
	}
	if _, err := keyring.Get("coatcheck", "linear/default"); err != nil {
		t.Fatal("sibling sign-in deleted", err)
	}
	if _, err := keyring.Get("coatcheck", "linear/work"); err == nil {
		t.Fatal("removed account sign-in retained")
	}
	if w := credentialRequest(h, "DELETE", "/api/servers/linear", ""); w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
	cfg, err = config.Load(path)
	if err != nil || len(cfg.Servers) != 0 {
		t.Fatalf("remove server: %+v %v", cfg, err)
	}
	if _, err := keyring.Get("coatcheck", "linear/default"); err == nil {
		t.Fatal("removed server sign-in retained")
	}
}

func TestRequestGuards(t *testing.T) {
	h := New("", &config.Config{Listen: config.DefaultListen}, nil).Handler()
	for _, tc := range []struct {
		host, origin, header string
		want                 int
	}{
		{config.DefaultListen, "", "1", 200},
		{"evil.example:7777", "", "1", 403},
		{config.DefaultListen, "https://evil.example", "1", 403},
		{config.DefaultListen, "http://" + config.DefaultListen, "1", 200},
		{config.DefaultListen, "", "", 403},
	} {
		r := httptest.NewRequest("GET", "http://"+config.DefaultListen+"/api/status", nil)
		r.Host = tc.host
		r.Header.Set("Origin", tc.origin)
		r.Header.Set(APIHeader, tc.header)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Fatalf("%+v: %d %s", tc, w.Code, w.Body.String())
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
