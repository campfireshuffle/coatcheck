package authcheck

import (
	"net/http"
	"testing"
)

func TestSameUpstreamProfileIsolation(t *testing.T) {
	r := newRig(t, 2, false)
	// Both accounts really use the same MCP URL and OAuth issuer. The mock user's
	// selected browser identity, not a different server URL, distinguishes them.
	for _, p := range []string{"work", "personal"} {
		r.cfg.Profiles[p].Servers["x"].URL = r.up.URL + "/shared/mcp"
	}
	r.restart()
	for _, p := range []string{"work", "personal"} {
		r.a.mu.Lock()
		r.a.loginAccount = p
		r.a.mu.Unlock()
		r.login(p)
	}
	r.a.mu.Lock()
	r.a.loginAccount = ""
	r.a.mu.Unlock()
	if status, body := r.call(http.MethodPost, "/api/logout/work/typo"); status != http.StatusNotFound {
		t.Fatalf("logout of mistyped target = %d %q, want 404", status, body)
	}
	for step := 0; step < 4; step++ {
		assertClean(t, "shared upstream concurrent sessions", r.requests([]string{"work", "personal", "personal", "work", "work", "personal"}))
		assertClean(t, "shared upstream persistence", r.check())
		r.restart()
	}
}
