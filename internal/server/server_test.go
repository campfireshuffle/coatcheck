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
	if _, err := cfg.ReplaceServer("work", &config.Server{URL: "https://example.com/mcp"}, nil); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	h := New(path, cfg, nil).Handler()
	_, remove := callTool(h, "remove_server", `{"server":"nope"}`)
	_, logout := callTool(h, "sign_out", `{"server":"nope"}`)
	if remove == nil || logout == nil || logout.Error() != remove.Error() {
		t.Errorf("unknown target: remove %v, logout %v; want the same error", remove, logout)
	}
	mustTool(t, h, "sign_out", `{"server":"work"}`)
}

// A row shows the first state that holds, as the UI ranks them.
func TestServerState(t *testing.T) {
	for want, view := range map[string]ServerStatus{
		"available":   {Available: true, Unavailable: "folder changed", Checking: true},
		"unavailable": {Unavailable: "server returned 500", SignedIn: true},
		"signedIn":    {SignedIn: true, Checking: true},
		"checking":    {Checking: true},
		"signedOut":   {},
	} {
		if got := view.state(); got != want {
			t.Errorf("%+v: %s, want %s", view, got, want)
		}
	}
	// An API key server needs no sign-in once its key is set; until then
	// it is signed out, and the sign-in names the key.
	for want, view := range map[string]ServerStatus{
		"available": {SignInView: SignInView{SignInMethod: MethodAPIKey, SignInState: StateKeySet, APIKeySet: true}},
		"signedOut": {SignInView: SignInView{SignInMethod: MethodAPIKey, SignInState: StateNeedsAPIKey}},
	} {
		if got := view.state(); got != want {
			t.Errorf("%+v: %s, want %s", view.SignInView, got, want)
		}
	}
	// A store that can't be read says more than the key it holds.
	for want, view := range map[string]ServerStatus{
		"unavailable": {Unavailable: "credential store unavailable", SignInView: SignInView{SignInMethod: MethodAPIKey, SignInState: StateKeySet}},
	} {
		if got := view.state(); got != want {
			t.Errorf("%+v: %s, want %s", view.SignInView, got, want)
		}
	}
}
