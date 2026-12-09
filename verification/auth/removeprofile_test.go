package authcheck

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/server"
)

// Deleting a server's only profile keeps the server, now with no profile,
// and its sign-in still reaches the upstream, before and after a restart.
func TestRemoveProfileKeepsServer(t *testing.T) {
	r := newRig(t, 1, false)
	r.login("work")
	credential := r.key("work")
	if status, body := r.call(http.MethodDelete, "/v1/profiles/work"); status != http.StatusNoContent {
		t.Fatalf("delete profile: %d %s", status, body)
	}
	for _, restart := range []bool{false, true} {
		if restart {
			r.restart()
		}
		cfg, err := config.Load(r.path)
		if err != nil {
			t.Fatal(err)
		}
		s, p := cfg.Member("x", config.Fallback)
		if s == nil || len(s.Profiles) != 1 || s.Membership(p.ID).Credential != credential {
			t.Fatalf("server after profile delete (restart=%t): %+v", restart, cfg.Servers)
		}
		// The upstream still sees the identity that signed in under work.
		req, _ := http.NewRequest(http.MethodPost, r.local.URL+strings.TrimPrefix(cfg.Endpoint(s, p), "http://"+cfg.Listen), strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
		req.Header.Set(server.APIHeader, "1")
		req.Header.Set("Authorization", "Bearer "+harnessCredential)
		req.Header.Set("X-Expected-Profile", "work")
		req.Header.Set("Content-Type", "application/json")
		resp, err := r.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("moved server (restart=%t): %d %s", restart, resp.StatusCode, body)
		}
	}
}
