package authcheck

import (
	"net/http"
	"strings"
	"testing"
)

func TestSameUpstreamProfileIsolation(t *testing.T) {
	r := newRig(t, 2, false)
	// Both servers really use the same MCP URL and OAuth issuer. The mock user's
	// selected browser identity, not a different server URL, distinguishes them.
	for _, p := range []string{"work", "personal"} {
		r.a.mu.Lock()
		r.a.loginProfile = p
		r.a.mu.Unlock()
		r.login(p)
	}
	r.a.mu.Lock()
	r.a.loginProfile = ""
	r.a.mu.Unlock()
	if status, body := r.tool("sign_out", `{"server":"typo"}`); status != http.StatusBadRequest || !strings.Contains(body, `no server \"typo\"`) {
		t.Fatalf("logout of mistyped target = %d %q, want no server", status, body)
	}
	for step := 0; step < 4; step++ {
		assertClean(t, "shared upstream concurrent sessions", r.requests([]string{"work", "personal", "personal", "work", "work", "personal"}))
		assertClean(t, "shared upstream persistence", r.check())
		r.restart()
	}
}
