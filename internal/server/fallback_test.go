package server

import (
	"path/filepath"
	"testing"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/zalando/go-keyring"
)

// A server moves with its sign-in, keeps it when its profile is deleted, and loses it only when removed.
func TestSignInFollowsTheServer(t *testing.T) {
	keyring.MockInit()
	path := filepath.Join(t.TempDir(), "config.toml")
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	h := New(path, cfg, nil).Handler()
	if w := credentialRequest(h, "PUT", "/v1/profiles/work", `{}`); w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := credentialRequest(h, "PUT", "/v1/servers/alpha", `{"url":"https://mcp.example.com/mcp"}`); w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
	key := signIn(t, path, "alpha", "session")
	if w := credentialRequest(h, "PUT", "/v1/servers/alpha", `{"profile":"work","url":"https://mcp.example.com/mcp"}`); w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
	cfg, _ = config.Load(path)
	if s := member(cfg, "alpha", "work"); s == nil || s.Credential != item(key) {
		t.Fatalf("after the move: %+v", cfg.Server("alpha"))
	}
	if w := credentialRequest(h, "DELETE", "/v1/profiles/work", ""); w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
	cfg, _ = config.Load(path)
	if s := member(cfg, "alpha", config.Fallback); s == nil || s.Credential != item(key) {
		t.Fatalf("after deleting work: %+v", cfg.Server("alpha"))
	}
	if _, err := keyring.Get("coatcheck", item(key)); err != nil {
		t.Fatal("a move or a profile delete dropped the sign-in:", err)
	}
	if w := credentialRequest(h, "DELETE", "/v1/servers/alpha", ""); w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
	if cfg, _ = config.Load(path); cfg.Server("alpha") != nil {
		t.Fatal("remove kept the server")
	}
	if _, err := keyring.Get("coatcheck", item(key)); err == nil {
		t.Fatal("remove kept the sign-in")
	}
}
