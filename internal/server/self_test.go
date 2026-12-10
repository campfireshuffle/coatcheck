package server

import (
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/zalando/go-keyring"
)

// The API refuses to add a server, or point one, at coatcheck itself.
func TestSelfURLRefused(t *testing.T) {
	keyring.MockInit()
	cfg, path := credentialConfig(t, "https://example.com/mcp")
	h := New(path, cfg, nil).Handler()
	self := "http://localhost:7777" + xWorkPath
	for _, server := range []string{"loop", "work"} {
		args := `{"server":"work","url":"` + self + `"}`
		if server == "loop" {
			args = `{"name":"loop","url":"` + self + `"}`
		}
		if _, err := callTool(h, "set_server", args); err == nil || err.Error() != config.ErrSelf.Error() {
			t.Fatalf("%s: %v", server, err)
		}
	}
	saved, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Server("loop") != nil || saved.Server("work").URL != "https://example.com/mcp" {
		t.Fatalf("saved %+v", saved.Servers)
	}
}

// A hand-edited server URL naming coatcheck's listener is shown unavailable,
// and neither the check nor a client's call ever reaches the listener.
func TestHandEditedSelfURL(t *testing.T) {
	keyring.MockInit()
	var reached atomic.Int32
	own := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reached.Add(1) }))
	defer own.Close()
	_, port, _ := net.SplitHostPort(own.Listener.Addr().String())
	path := filepath.Join(t.TempDir(), "config.toml")
	body := "listen = '" + own.Listener.Addr().String() + "'\n" +
		"[[profiles]]\nid = '" + xID + "'\nname = 'x'\nservers = ['" + workSrvID + "']\n" +
		"[[servers]]\nid = '" + workSrvID + "'\nname = 'work'\nurl = 'http://localhost:" + port + "/mcp'\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	s := New(path, cfg, nil)
	for range 2 { // before and after the startup check
		if got := workServer(t, s); got.Unavailable != config.ErrSelf.Error() || got.Available || got.SignedIn {
			t.Fatalf("server = %+v", got)
		}
		s.CheckUpstreams()
		settle(s)
	}
	r := httptest.NewRequest("POST", "http://"+cfg.Listen+xWorkPath, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), config.ErrSelf.Error()) {
		t.Fatalf("proxy = %d %s", w.Code, w.Body.String())
	}
	if n := reached.Load(); n != 0 {
		t.Fatalf("coatcheck's listener got %d requests", n)
	}
}
