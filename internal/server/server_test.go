package server

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/zalando/go-keyring"
)

func TestUIRejectsFraming(t *testing.T) {
	ui := fstest.MapFS{
		"index.html": {Data: []byte("<html>UI</html>")},
		"page.html":  {Data: []byte("<html>Page</html>")},
	}
	h := New("", &config.Config{Listen: config.DefaultListen}, ui).Handler()
	for name, tt := range map[string]struct{ path, body string }{
		"home":     {"/", "<html>UI</html>"},
		"fallback": {"/settings", "<html>UI</html>"},
		"embedded": {"/page.html", "<html>Page</html>"},
	} {
		t.Run(name, func(t *testing.T) {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://"+config.DefaultListen+tt.path, nil))
			if w.Code != http.StatusOK {
				t.Fatalf("GET %s = %d, want 200", tt.path, w.Code)
			}
			if got := w.Body.String(); got != tt.body {
				t.Errorf("GET %s body = %q, want %q", tt.path, got, tt.body)
			}
			if got := w.Result().Header.Get("Content-Security-Policy"); got != "frame-ancestors 'none'" {
				t.Errorf("Content-Security-Policy = %q, want frame-ancestors 'none'", got)
			}
		})
	}
}

func TestLogoutTargets(t *testing.T) {
	keyring.MockInit()
	cfg := &config.Config{Listen: config.DefaultListen}
	if err := cfg.SetServer("work", "echo", "https://example.com/mcp"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	h := New(path, cfg, nil).Handler()
	request := func(method, path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://"+config.DefaultListen+path, nil)
		r.Header.Set(APIHeader, "1")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	remove := request(http.MethodDelete, "/v1/servers/work?profile=nope")
	if remove.Code != http.StatusBadRequest {
		t.Fatalf("remove unknown target = %d, want 400", remove.Code)
	}
	logout := request(http.MethodPost, "/v1/sign-out/nope/work")
	if logout.Code != http.StatusNotFound || logout.Body.String() != remove.Body.String() {
		t.Errorf("logout unknown target = %d %q, want 404 %q", logout.Code, logout.Body.String(), remove.Body.String())
	}
	if w := request(http.MethodPost, "/v1/sign-out/echo/work"); w.Code != http.StatusNoContent {
		t.Errorf("logout configured target = %d %q, want 204", w.Code, w.Body.String())
	}
}
