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

func replacementServer(t *testing.T) (http.Handler, string) {
	t.Helper()
	keyring.MockInit()
	credentialSession(t, "https://example.com:443", "", time.Now().Add(time.Hour))
	raw, err := keyring.Get("coatcheck", item(sessionKey))
	if err != nil {
		t.Fatal(err)
	}
	cfg, path := credentialConfig(t, "https://example.com/mcp")
	if err := cfg.SetServer("work", "y", "https://example.com/mcp"); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	signIn(t, path, "y", "work", raw)
	cfg, err = config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return New(path, cfg, nil).Handler(), path
}

func TestReplaceServerSignsOutDroppedProfiles(t *testing.T) {
	for _, transport := range []string{"REST", "MCP"} {
		t.Run(transport, func(t *testing.T) {
			h, path := replacementServer(t)
			if w := credentialRequest(h, "PUT", "/v1/servers/work", `{"profiles":["y"]}`); w.Code != 400 {
				t.Fatalf("invalid replacement = %d", w.Code)
			}
			if _, err := keyring.Get("coatcheck", item(sessionKey)); err != nil {
				t.Fatal("invalid definition signed out a profile", err)
			}
			if transport == "REST" {
				if w := credentialRequest(h, "PUT", "/v1/servers/work", `{"url":"https://example.com/mcp","profiles":["y"]}`); w.Code != 204 {
					t.Fatal(w.Code, w.Body)
				}
			} else {
				result := adminCall(t, h, "tools/call", `{"name":"set_server","arguments":{"server":"work","url":"https://example.com/mcp","profiles":["y"]}}`)
				if result["isError"] == true {
					t.Fatal(result)
				}
			}
			cfg, err := config.Load(path)
			yKey := cfg.Profile("y").ID + "/" + workSrvID
			if err != nil || member(cfg, "work", "x") != nil || member(cfg, "work", "y") == nil {
				t.Fatalf("definition not replaced: %+v %v", cfg, err)
			}
			if _, err := keyring.Get("coatcheck", item(sessionKey)); !errors.Is(err, keyring.ErrNotFound) {
				t.Fatal("dropped sign-in remains", err)
			}
			if _, err := keyring.Get("coatcheck", item(yKey)); err != nil {
				t.Fatal("retained sign-in removed", err)
			}
			w := credentialRequest(h, "GET", "/v1/status", "")
			var status statusView
			if err := json.Unmarshal(w.Body.Bytes(), &status); err != nil {
				t.Fatal(err)
			}
			if status.Config != path || len(status.Servers) != 1 || len(status.Servers[0].Profiles) != 1 || !status.Servers[0].Profiles[0].SignedIn {
				t.Fatalf("status/config mismatch: %s", w.Body)
			}
			// A server needs a profile; omitting them changes nothing.
			if w := credentialRequest(h, "PUT", "/v1/servers/work", `{"url":"https://example.com/mcp"}`); w.Code != 400 {
				t.Fatal(w.Code, w.Body)
			}
			cfg, err = config.Load(path)
			if err != nil || member(cfg, "work", "y") == nil || len(cfg.Server("work").Profiles) != 1 {
				t.Fatalf("profiles after a rejected replacement: %+v %v", cfg, err)
			}
			if _, err := keyring.Get("coatcheck", item(yKey)); err != nil {
				t.Fatal("rejected replacement dropped a sign-in", err)
			}
		})
	}
}

// A Keychain that cannot delete a dropped sign-in does not undo the change.
func TestReplaceServerCommitsWhenSignOutFails(t *testing.T) {
	h, path := replacementServer(t)
	keyring.MockInitWithError(errors.New("private-credential"))
	defer keyring.MockInit()
	if w := credentialRequest(h, "PUT", "/v1/servers/work", `{"url":"https://example.com/mcp","profiles":["y"]}`); w.Code != 204 {
		t.Fatalf("replacement with a failing Keychain = %d %s", w.Code, w.Body)
	}
	cfg, err := config.Load(path)
	if err != nil || member(cfg, "work", "x") != nil {
		t.Fatalf("replacement not committed: %+v %v", cfg, err)
	}
}
