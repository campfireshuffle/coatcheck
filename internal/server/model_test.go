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
	body := "[[profiles]]\nid = '" + defaultID + "'\nname = 'default'\n" +
		"[[profiles]]\nid = '" + workID + "'\nname = 'work'\n[[profiles]]\nid = '" + personalID + "'\nname = 'personal'\n" +
		"[[servers]]\nid = '" + alphaID + "'\nname = 'linear'\nurl = 'https://mcp.linear.app/mcp'\nprofiles = [{ id = '" + workID + "' }, { id = '" + personalID + "' }]\n"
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
			Name, URL string
			Profiles  []struct {
				Name, Endpoint string
				SignedIn       bool
			}
		}
	}
	if err := json.Unmarshal(w.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if w.Code != 200 || len(status.Servers) != 1 || status.Servers[0].Name != "linear" || len(status.Servers[0].Profiles) != 2 {
		t.Fatalf("server-first status: %d %s", w.Code, w.Body.String())
	}
	for _, a := range status.Servers[0].Profiles {
		if a.Endpoint != "http://"+cfg.Listen+endpointPath(cfg, "linear", a.Name) || !strings.HasSuffix(a.Endpoint, "-00000000b001") {
			t.Fatalf("endpoint = %s", a.Endpoint)
		}
	}
	for _, path := range []string{"/v1/sign-out/missing/linear", "/v1/servers/linear?profile=missing"} {
		method := "POST"
		if strings.Contains(path, "servers") {
			method = "DELETE"
		}
		if w := credentialRequest(h, method, path, ""); w.Code < 400 {
			t.Fatalf("unknown target succeeded: %s", path)
		}
	}
}

func TestProfileMutations(t *testing.T) {
	keyring.MockInit()
	path := filepath.Join(t.TempDir(), "config.toml")
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	h := New(path, cfg, nil).Handler()
	for _, profile := range []string{"home", "work"} {
		if w := credentialRequest(h, "PUT", "/v1/profiles/"+profile, `{}`); w.Code != 204 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	if w := credentialRequest(h, "PUT", "/v1/servers/linear", `{"url":"https://mcp.linear.app/mcp"}`); w.Code != 400 || !strings.Contains(w.Body.String(), "join at least one profile") {
		t.Fatal("server without a profile:", w.Code, w.Body.String())
	}
	if w := credentialRequest(h, "PUT", "/v1/servers/linear", `{"profiles":["home","work"],"url":"https://mcp.linear.app/mcp"}`); w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
	homeKey, workKey := signIn(t, path, "home", "linear", "session"), signIn(t, path, "work", "linear", "session")
	if w := credentialRequest(h, "DELETE", "/v1/servers/linear?profile=work", ""); w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
	cfg, err = config.Load(path)
	if err != nil || member(cfg, "linear", "home") == nil || member(cfg, "linear", "work") != nil {
		t.Fatalf("remove profile: %+v %v", cfg, err)
	}
	if _, err := keyring.Get("coatcheck", item(homeKey)); err != nil {
		t.Fatal("sibling sign-in deleted", err)
	}
	if _, err := keyring.Get("coatcheck", item(workKey)); err == nil {
		t.Fatal("removed profile sign-in retained")
	}
	if w := credentialRequest(h, "DELETE", "/v1/servers/linear", ""); w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
	cfg, err = config.Load(path)
	if err != nil || len(cfg.Servers) != 0 {
		t.Fatalf("remove server: %+v %v", cfg, err)
	}
	if _, err := keyring.Get("coatcheck", item(homeKey)); err == nil {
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
