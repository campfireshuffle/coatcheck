package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/zalando/go-keyring"
)

// Only /v1/mcp/<server> is an MCP route; nothing else under it falls back to the UI.
func TestMCPRoutes(t *testing.T) {
	keyring.MockInit()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{}}`))
	}))
	defer up.Close()
	cfg := &config.Config{Listen: config.DefaultListen}
	if _, err := cfg.SetProfile("work", config.Profile{}); err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.ReplaceServer("linear", &config.Server{URL: up.URL}, []string{"work"}); err != nil {
		t.Fatal(err)
	}
	h := New("", cfg, fstest.MapFS{"index.html": {Data: []byte("UI")}}).Handler()
	endpoint := endpointPath(cfg, "linear")
	work := "work-" + config.Suffix(cfg.Profile("work").ID)
	for path, want := range map[string]int{
		endpoint:          200,
		"/v1/mcp/linear":  404,
		"/v1/mcp/" + work: 404,
		"/v1/mcp/" + work + "/" + endpoint[len("/v1/mcp/"):]:   404,
		strings.Replace(endpoint, "/linear-", "/missing-0", 1): 404,
		endpoint + "/extra": 404,
		"/v1/profiles":      404,
		"/v1/profiles/work": 404,
		"/v1/status":        404,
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
