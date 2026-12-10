package server

import (
	"net/http"
	"testing"
	"time"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/zalando/go-keyring"
)

// replacementServer serves the credential fixture, signed in, with an empty profile y.
func replacementServer(t *testing.T) (http.Handler, string) {
	t.Helper()
	keyring.MockInit()
	cfg, path := credentialConfig(t, "https://example.com/mcp")
	credentialSession(t, path, "https://example.com:443", "", time.Now().Add(time.Hour))
	if _, err := cfg.SetProfile("y", config.Profile{}); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return New(path, cfg, nil).Handler(), path
}

// Changing a server's profiles keeps its sign-in; a new origin drops it.
func TestReplaceServerKeepsTheSignIn(t *testing.T) {
	h, path := replacementServer(t)
	put := func(args string) {
		t.Helper()
		mustTool(t, h, "set_server", `{"server":"work",`+args[1:])
	}
	if _, err := callTool(h, "set_server", `{"server":"work","profiles":["nobody"]}`); err == nil {
		t.Fatal("unknown profile accepted")
	}
	put(`{"url":"https://example.com/mcp","profiles":["y"]}`)
	cfg, err := config.Load(path)
	if err != nil || member(cfg, "work", "y") == nil {
		t.Fatalf("tag: %+v %v", cfg.Server("work"), err)
	}
	if !signedIn(t, path, workSrvID) {
		t.Fatal("a tag change dropped the sign-in")
	}
	status := readStatus(t, h)
	if len(status.Servers) != 1 || !status.Servers[0].SignedIn {
		t.Fatalf("status after the tag change: %+v", status.Servers)
	}
	put(`{"url":"https://other.example/mcp"}`)
	cfg, _ = config.Load(path)
	if member(cfg, "work", "y") == nil || signedIn(t, path, workSrvID) || readStatus(t, h).Servers[0].SignedIn {
		t.Fatalf("new origin kept the sign-in: %+v", cfg.Server("work"))
	}
}
