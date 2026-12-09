package server

import (
	"path/filepath"
	"testing"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/zalando/go-keyring"
)

// A server is in no profile only when it is in no other: the admin API never shows it twice.
func TestNoProfileIsExclusive(t *testing.T) {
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
	if w := credentialRequest(h, "PUT", "/v1/servers/linear", `{"profiles":["default"],"url":"https://mcp.linear.app/mcp"}`); w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
	key := signIn(t, path, "default", "linear", "session")
	if w := credentialRequest(h, "PUT", "/v1/servers/linear", `{"profiles":["default","work"],"url":"https://mcp.linear.app/mcp"}`); w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
	cfg, _ = config.Load(path)
	if s := cfg.Server("linear"); len(s.Profiles) != 1 || member(cfg, "linear", "work") == nil || s.Profiles[0].Credential != item(key) {
		t.Fatalf("after joining work: %+v", s.Profiles)
	}
	if _, err := keyring.Get("coatcheck", item(key)); err != nil {
		t.Fatal("joining work dropped the sign-in:", err)
	}
	// Deleting work keeps the server and its sign-in.
	if w := credentialRequest(h, "DELETE", "/v1/profiles/work", ""); w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
	cfg, _ = config.Load(path)
	if s := member(cfg, "linear", "default"); s == nil || len(s.Profiles) != 1 || s.Profiles[0].Credential != item(key) {
		t.Fatalf("after deleting work: %+v", cfg.Server("linear"))
	}
	if _, err := keyring.Get("coatcheck", item(key)); err != nil {
		t.Fatal("deleting work dropped the sign-in:", err)
	}
	// Remove on a server's last profile deletes it, and its sign-in; so does Remove on no profile.
	credentialRequest(h, "PUT", "/v1/profiles/home", `{}`)
	if w := credentialRequest(h, "PUT", "/v1/servers/linear", `{"profiles":["home"],"url":"https://mcp.linear.app/mcp"}`); w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
	homeKey := signIn(t, path, "home", "linear", "session")
	if w := credentialRequest(h, "DELETE", "/v1/servers/linear?profile=home", ""); w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
	if cfg, _ = config.Load(path); cfg.Server("linear") != nil {
		t.Fatalf("leaving the last profile kept the server: %+v", cfg.Server("linear").Profiles)
	}
	if _, err := keyring.Get("coatcheck", item(homeKey)); err == nil {
		t.Fatal("leaving the last profile kept the sign-in")
	}
	if w := credentialRequest(h, "PUT", "/v1/servers/linear", `{"profiles":["default"],"url":"https://mcp.linear.app/mcp"}`); w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := credentialRequest(h, "DELETE", "/v1/servers/linear?profile=default", ""); w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
	if cfg, _ = config.Load(path); cfg.Server("linear") != nil {
		t.Fatal("leaving no profile kept the server")
	}
}
