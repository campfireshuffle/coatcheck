package server

import (
	"encoding/json"
	"errors"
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
	credentialSession(t, "https://example.com:443", "", time.Now().Add(time.Hour))
	cfg, path := credentialConfig(t, "https://example.com/mcp")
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
	for _, transport := range []string{"REST", "MCP"} {
		t.Run(transport, func(t *testing.T) {
			h, path := replacementServer(t)
			put := func(body string) {
				t.Helper()
				if transport == "REST" {
					if w := credentialRequest(h, "PUT", "/v1/servers/work", body); w.Code != 204 {
						t.Fatal(w.Code, w.Body)
					}
					return
				}
				var args map[string]any
				json.Unmarshal([]byte(body), &args)
				args["server"] = "work"
				raw, _ := json.Marshal(map[string]any{"name": "set_server", "arguments": args})
				if result := adminCall(t, h, "tools/call", string(raw)); result["isError"] == true {
					t.Fatal(result)
				}
			}
			if w := credentialRequest(h, "PUT", "/v1/servers/work", `{"profiles":["y"]}`); w.Code != 400 {
				t.Fatalf("invalid replacement = %d", w.Code)
			}
			put(`{"url":"https://example.com/mcp","profiles":["y"]}`)
			cfg, err := config.Load(path)
			if err != nil || member(cfg, "work", "y") == nil || cfg.Server("work").Credential != sessionKey {
				t.Fatalf("tag: %+v %v", cfg.Server("work"), err)
			}
			if _, err := keyring.Get("coatcheck", item(sessionKey)); err != nil {
				t.Fatal("a tag change dropped the sign-in", err)
			}
			var status statusView
			json.Unmarshal(credentialRequest(h, "GET", "/v1/status", "").Body.Bytes(), &status)
			if len(status.Servers) != 1 || !status.Servers[0].SignedIn {
				t.Fatalf("status after the tag change: %+v", status.Servers)
			}
			put(`{"url":"https://other.example/mcp"}`)
			cfg, _ = config.Load(path)
			if s := member(cfg, "work", "y"); s == nil || s.Credential != "" {
				t.Fatalf("new origin: %+v", cfg.Server("work"))
			}
			if _, err := keyring.Get("coatcheck", item(sessionKey)); !errors.Is(err, keyring.ErrNotFound) {
				t.Fatal("dropped sign-in remains", err)
			}
		})
	}
}
