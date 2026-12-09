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
	h := server.New(other, cfg, fstest.MapFS{"index.html": {Data: []byte("test")}}).Handler()
	for _, change := range []struct{ method, path, body string }{
		{"PUT", "/v1/profiles/default", `{}`},
		{"PUT", "/v1/servers/work", `{"profiles":["default"],"url":"https://example.com/mcp"}`},
		{"POST", "/v1/sign-out/default/work", ""},
		{"DELETE", "/v1/servers/work", ""},
	} {
		req := httptest.NewRequest(change.method, "http://"+cfg.Listen+change.path, strings.NewReader(change.body))
		req.Header.Set(server.APIHeader, "1")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusNoContent {
			t.Fatal(change.path, w.Code, w.Body.String())
		}
	}
	r.restart()
	assertClean(t, "after another config", r.check())
	assertClean(t, "after another config", r.requests([]string{"work"}))
}
