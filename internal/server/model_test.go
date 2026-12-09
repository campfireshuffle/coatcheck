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

func TestStatusShape(t *testing.T) {
	keyring.MockInit()
	path := filepath.Join(t.TempDir(), "config.toml")
	body := "[[profiles]]\nid = '" + defaultID + "'\nname = 'default'\n" +
		"[[profiles]]\nid = '" + workID + "'\nname = 'work'\n" +
		"[[servers]]\nid = '" + alphaID + "'\nname = 'alpha'\nurl = 'https://mcp.example.com/mcp'\nprofile = '" + workID + "'\n"
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	h := New(path, cfg, nil).Handler()
	w := credentialRequest(h, "GET", "/v1/status", "")
	var status struct {
		Servers []struct {
			Name, URL, Profile, Endpoint string
			SignedIn                     bool
		}
	}
	if err := json.Unmarshal(w.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if w.Code != 200 || len(status.Servers) != 1 || status.Servers[0].Name != "alpha" || status.Servers[0].Profile != workID ||
		status.Servers[0].Endpoint != "http://"+cfg.Listen+"/v1/mcp/work-00000000a001/alpha-00000000b001" {
		t.Fatalf("status: %d %s", w.Code, w.Body.String())
	}
	for _, path := range []string{"/v1/sign-out/missing", "/v1/servers/missing"} {
		method := "POST"
		if strings.Contains(path, "servers") {
			method = "DELETE"
		}
		if w := credentialRequest(h, method, path, ""); w.Code < 400 {
			t.Fatalf("unknown target succeeded: %s", path)
		}
	}
}

func TestServerMutations(t *testing.T) {
	keyring.MockInit()
	path := filepath.Join(t.TempDir(), "config.toml")
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	h := New(path, cfg, nil).Handler()
	if w := credentialRequest(h, "PUT", "/v1/profiles/work", `{}`); w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := credentialRequest(h, "PUT", "/v1/servers/alpha", `{"url":"https://mcp.example.com/mcp","profile":"work"}`); w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := credentialRequest(h, "PUT", "/v1/servers/beta", `{"url":"https://mcp.example.com/mcp"}`); w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
	alphaKey, betaKey := signIn(t, path, "alpha", "session"), signIn(t, path, "beta", "session")
	if w := credentialRequest(h, "DELETE", "/v1/servers/alpha", ""); w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
	cfg, err = config.Load(path)
	if err != nil || cfg.Server("alpha") != nil || member(cfg, "beta", config.Fallback) == nil {
		t.Fatalf("remove: %+v %v", cfg.Servers, err)
	}
	if _, err := keyring.Get("coatcheck", item(betaKey)); err != nil {
		t.Fatal("another server's sign-in deleted", err)
	}
	if _, err := keyring.Get("coatcheck", item(alphaKey)); err == nil {
		t.Fatal("removed server's sign-in retained")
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
		{config.DefaultListen, "", "", 200},
	} {
		r := httptest.NewRequest("GET", "http://"+config.DefaultListen+"/v1/status", nil)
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

func TestRejectProfilesFirstConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("[profiles.work.servers.linear]\nurl = 'https://mcp.linear.app/mcp'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err := config.Load(path)
	if err == nil || !strings.Contains(err.Error(), "[[servers]]") || strings.Contains(err.Error(), "\n") {
		t.Fatalf("want one-line new-shape error, got %v", err)
	}
}
