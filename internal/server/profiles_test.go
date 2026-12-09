package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/zalando/go-keyring"
)

func TestVersionedProfileRoutes(t *testing.T) {
	keyring.MockInit()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{}}`))
	}))
	defer up.Close()
	cfg := &config.Config{Listen: config.DefaultListen}
	if err := cfg.SetServer("linear", "work", up.URL); err != nil {
		t.Fatal(err)
	}
	h := New("", cfg, fstest.MapFS{"index.html": {Data: []byte("UI")}}).Handler()
	endpoint := endpointPath(cfg, "linear", "work")
	for path, want := range map[string]int{
		endpoint:              200,
		"/v1/mcp/work/linear": 404,
		"/linear/work/mcp":    404,
		"/v1/mcp/work":        404,
		strings.Replace(endpoint, "/linear-", "/missing-0", 1): 404,
		endpoint + "/extra": 404,
	} {
		w := credentialRequest(h, "POST", path, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
		if w.Code != want {
			t.Errorf("%s = %d %s; want %d", path, w.Code, w.Body.String(), want)
		}
		if want == 200 && w.Body.String() != `{"jsonrpc":"2.0","id":1,"result":{}}` {
			t.Errorf("MCP route fell back to UI: %s", w.Body.String())
		}
	}
}

func TestProfileJSON(t *testing.T) {
	keyring.MockInit()
	cfg := &config.Config{Listen: config.DefaultListen}
	for _, name := range []string{"zulu", "alpha"} {
		if err := cfg.SetServer(name, "work", "https://example.com/mcp"); err != nil {
			t.Fatal(err)
		}
	}
	if err := cfg.SetServer("other", "personal", "https://other.example/mcp"); err != nil {
		t.Fatal(err)
	}
	h := New("", cfg, fstest.MapFS{"index.html": {Data: []byte("UI")}}).Handler()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "http://"+cfg.Listen+"/v1/profiles/work", nil))
	work, alpha, zulu := cfg.Profile("work"), cfg.Server("alpha"), cfg.Server("zulu")
	want := `{"id":"` + work.ID + `","name":"work","icon":"•","servers":[{"id":"` + alpha.ID + `","name":"alpha","endpoint":"` + cfg.Endpoint(alpha, work) + `"},{"id":"` + zulu.ID + `","name":"zulu","endpoint":"` + cfg.Endpoint(zulu, work) + `"}]}`
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != want || w.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("profile JSON = %d %s; want %s", w.Code, w.Body.String(), want)
	}
	for _, tc := range []struct{ host, origin string }{
		{"evil.example:7777", ""}, {cfg.Listen, "https://evil.example"},
	} {
		r := httptest.NewRequest("GET", "http://"+cfg.Listen+"/v1/profiles/work", nil)
		r.Host = tc.host
		r.Header.Set("Origin", tc.origin)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 403 {
			t.Fatalf("profile guard %+v: %d", tc, w.Code)
		}
	}
	for _, path := range []string{"/v1/profiles/missing", "/v1/profiles/work/extra"} {
		if w := credentialRequest(h, "GET", path, ""); w.Code != 404 {
			t.Fatalf("%s = %d", path, w.Code)
		}
	}
	w = credentialRequest(h, "GET", "/v1/status", "")
	var status map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	for _, raw := range status["servers"].([]any) {
		srv := raw.(map[string]any)
		if _, old := srv["accounts"]; old || srv["profiles"] == nil {
			t.Fatalf("status uses old shape: %s", w.Body.String())
		}
	}
}
