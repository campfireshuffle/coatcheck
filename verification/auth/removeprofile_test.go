package authcheck

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/server"
)

// Deleting a server's profile keeps the server, now with no profile, and its
// sign-in still reaches the upstream through the new and the pasted endpoint,
// before and after a restart.
func TestRemoveProfileKeepsServer(t *testing.T) {
	r := newRig(t, 1, false)
	r.login("work")
	credential := r.key("work")
	pasted := r.endpoint("work")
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
		s := cfg.Server(serverName("work"))
		if s == nil || s.Profile != cfg.Profile(config.Fallback).ID || s.Credential != credential {
			t.Fatalf("server after profile delete (restart=%t): %+v", restart, cfg.Servers)
		}
		for _, endpoint := range []string{strings.TrimPrefix(cfg.Endpoint(s), "http://"+cfg.Listen), pasted} {
			// The upstream still sees the identity that signed in under work.
			req, _ := http.NewRequest(http.MethodPost, r.local.URL+endpoint, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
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
				t.Fatalf("moved server %s (restart=%t): %d %s", endpoint, restart, resp.StatusCode, body)
			}
		}
	}
}
