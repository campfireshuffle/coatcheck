package server

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/campfireshuffle/coatcheck/internal/auth"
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

// A row shows the first state that holds, as the UI ranks them, and its
// label in the CLI. An API key server needs no sign-in once its key is set;
// a store that can't be read says more than the key it holds.
func TestServerState(t *testing.T) {
	failed := &auth.Error{Cause: "token request refused", Detail: "invalid_grant"}
	keyed := func(state string) SignInView { return SignInView{SignInMethod: MethodAPIKey, SignInState: state} }
	for _, tc := range []struct {
		state, label string
		view         ServerStatus
	}{
		{"available", "ready", ServerStatus{Available: true, Unavailable: "folder changed", Checking: true}},
		{"unavailable", "server returned 500", ServerStatus{Unavailable: "server returned 500", SignedIn: true}},
		{"unavailable", "credential store unavailable", ServerStatus{Unavailable: "credential store unavailable", SignInView: keyed(StateKeySet)}},
		{"available", "key set", ServerStatus{SignInView: keyed(StateKeySet)}},
		{"signedIn", "signed in (registered)", ServerStatus{SignedIn: true, Checking: true, SignInView: SignInView{SignInMethod: MethodRegistered}}},
		{"signedIn", "token request refused: invalid_grant", ServerStatus{SignedIn: true, SignInError: failed}},
		{"checking", "checking", ServerStatus{Checking: true}},
		{"signedOut", "needs an API key", ServerStatus{SignInView: keyed(StateNeedsAPIKey)}},
		{"signedOut", "sign-in failed: token request refused", ServerStatus{SignInError: failed, SignInView: SignInView{SignInState: StateSignedOut}}},
		{"signedOut", "not signed in", ServerStatus{SignInView: SignInView{SignInState: StateSignedOut}}},
	} {
		if tc.view.describe(); tc.view.State != tc.state || tc.view.Label != tc.label {
			t.Errorf("%s, %q; want %s, %q", tc.view.State, tc.view.Label, tc.state, tc.label)
		}
	}
}
