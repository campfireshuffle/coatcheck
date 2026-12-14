package server

import (
	"net/http"
	"strings"
	"testing"

	"github.com/zalando/go-keyring"
)

// The sign-in callback lives outside /v1; the old path is gone.
func TestCallbackRoute(t *testing.T) {
	keyring.MockInit()
	cfg, path := credentialConfig(t, "https://example.com/mcp")
	h := New(path, cfg, nil).Handler()
	if w := credentialRequest(h, "GET", "/oauth/callback?state=missing", ""); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "expired") {
		t.Fatalf("/oauth/callback = %d %s", w.Code, w.Body)
	}
	if w := credentialRequest(h, "GET", "/v1/oauth/callback?state=missing", ""); w.Code != http.StatusNotFound {
		t.Fatalf("/v1/oauth/callback = %d", w.Code)
	}
}
