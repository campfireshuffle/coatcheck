package authcheck

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/server"
)

// Another config shares the Keychain: starting it and changing it never
// signs this config out.
func TestOtherConfigKeepsSignIns(t *testing.T) {
	r := newRig(t, 1, false)
	r.login("work")
	other := filepath.Join(t.TempDir(), "config.toml")
	cfg, err := config.Load(other)
	if err != nil {
		t.Fatal(err)
	}
	s := server.New(other, cfg, fstest.MapFS{"index.html": {Data: []byte("test")}})
	if err := s.Watch(t.Context()); err != nil {
		t.Fatal(err)
	}
	h := s.Handler()
	for _, change := range [][2]string{
		{"set_profile", `{"name":"default"}`},
		{"set_server", `{"name":"work","url":"https://example.com/mcp"}`},
		{"sign_out", `{"server":"work"}`},
		{"remove_server", `{"server":"work"}`},
	} {
		body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + change[0] + `","arguments":` + change[1] + `}}`
		req := httptest.NewRequest("POST", "http://"+cfg.Listen+"/v1/admin/mcp", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusOK || strings.Contains(w.Body.String(), `"isError":true`) {
			t.Fatal(change[0], w.Code, w.Body.String())
		}
	}
	r.restart()
	assertClean(t, "after another config", r.check())
	assertClean(t, "after another config", r.requests([]string{"work"}))
}
