package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/campfireshuffle/coatcheck/internal/vault"
	"github.com/zalando/go-keyring"
)

func TestCredentialErrorsNeverExposeTokens(t *testing.T) {
	for _, failure := range []string{"keychain", "refresh", "refresh-generic"} {
		t.Run(failure, func(t *testing.T) {
			keyring.MockInit()
			t.Cleanup(keyring.MockInit)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("resource reached after credential error") }))
			defer upstream.Close()
			token := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if failure == "refresh-generic" {
					w.WriteHeader(http.StatusBadRequest)
					w.Write([]byte(`{"error":"server_error","error_description":"only-for-first-origin private-refresh-secret"}`))
					return
				}
				w.WriteHeader(503)
				w.Write([]byte(`{"error":"temporarily_unavailable","error_description":"only-for-first-origin private-refresh-secret"}`))
			}))
			defer token.Close()
			if failure == "keychain" {
				keyring.MockInitWithError(errors.New("only-for-first-origin private-refresh-secret"))
			} else {
				credentialSession(t, upstream.URL, token.URL, time.Unix(1, 0))
				stored, err := vault.Load(item(sessionKey))
				if err != nil {
					t.Fatal(err)
				}
				stored.Token.RefreshToken = "private-refresh-secret"
				if err := vault.Save(item(sessionKey), stored); err != nil {
					t.Fatal(err)
				}
			}
			cfg, path := credentialConfig(t, upstream.URL+"/mcp")
			h := New(path, cfg, nil).Handler()
			safe := func(response any) {
				t.Helper()
				raw, _ := json.Marshal(response)
				for _, secret := range []string{"only-for-first-origin", "private-refresh-secret"} {
					if strings.Contains(string(raw), secret) {
						t.Fatalf("credential error leaked token: %s", raw)
					}
				}
			}
			// Do not sign in for refresh failures: this fixture deliberately has no browser flow.
			paths := []struct{ method, path string }{{"POST", xWorkPath}, {"GET", "/v1/status"}, {"GET", "/v1/activity"}}
			if failure == "keychain" {
				paths = append(paths, struct{ method, path string }{"POST", "/v1/sign-in/work"})
			}
			for _, route := range paths {
				w := credentialRequest(h, route.method, route.path, "")
				safe(map[string]any{"headers": w.Header(), "body": w.Body.String()})
				if failure == "refresh-generic" {
					if route.method == "POST" && w.Code != http.StatusBadGateway {
						t.Fatalf("refresh error status = %d, want 502", w.Code)
					}
					if route.path == "/v1/activity" && !strings.Contains(w.Body.String(), "refresh upstream token failed") {
						t.Fatalf("activity did not record redacted refresh failure: %s", w.Body.String())
					}
				}
			}
			safe(adminCall(t, h, "tools/call", `{"name":"status","arguments":{}}`))
			if failure == "keychain" {
				for _, name := range []string{"sign_in", "sign_out", "remove_server"} {
					safe(adminCall(t, h, "tools/call", `{"name":"`+name+`","arguments":{"server":"work","profiles":["x"]}}`))
				}
			}
		})
	}
}
