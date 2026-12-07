package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/vault"
	"github.com/zalando/go-keyring"
	"golang.org/x/oauth2"
)

func credentialRequest(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://"+config.DefaultListen+path, strings.NewReader(body))
	r.Header.Set(APIHeader, "1")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func credentialConfig(t *testing.T, upstream string) (*config.Config, string) {
	t.Helper()
	cfg := &config.Config{Listen: config.DefaultListen}
	if err := cfg.SetServer("work", "x", upstream); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	return cfg, path
}

func credentialSession(t *testing.T, upstream, tokenURL string, expiry time.Time) {
	t.Helper()
	session := vault.NewSession(&oauth2.Config{Endpoint: oauth2.Endpoint{TokenURL: tokenURL, AuthStyle: oauth2.AuthStyleInParams}}, &oauth2.Token{AccessToken: "only-for-first-origin", RefreshToken: "refresh", TokenType: "Bearer", Expiry: expiry})
	// Keep the fixture readable by both the pre-fix and origin-bound session schema.
	raw, err := json.Marshal(session)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	fields["resource_origin"] = upstream
	raw, err = json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	if err := keyring.Set("coatcheck", "work/x", string(raw)); err != nil {
		t.Fatal(err)
	}
}

func TestRetargetOrigin(t *testing.T) {
	for _, route := range []string{"api", "reload", "restart"} {
		t.Run(route, func(t *testing.T) {
			keyring.MockInit()
			seen := make(chan string, 4)
			upstream := func(w http.ResponseWriter, r *http.Request) {
				seen <- r.Header.Get("Authorization")
				w.WriteHeader(200)
			}
			first := httptest.NewServer(http.HandlerFunc(upstream))
			defer first.Close()
			second := httptest.NewServer(http.HandlerFunc(upstream))
			defer second.Close()
			credentialSession(t, first.URL, "", time.Now().Add(time.Hour))
			cfg, path := credentialConfig(t, first.URL+"/mcp")
			h := New(path, cfg, nil).Handler()
			if w := credentialRequest(h, "POST", "/work/x/mcp", ""); w.Code != 200 {
				t.Fatal(w.Code, w.Body.String())
			}
			if got := <-seen; got != "Bearer only-for-first-origin" {
				t.Fatalf("initial credential = %q", got)
			}
			replace := func(rawURL string) {
				t.Helper()
				if route == "api" {
					body, _ := json.Marshal(map[string]string{"Name": "work", "Account": "x", "URL": rawURL})
					if w := credentialRequest(h, "POST", "/api/servers", string(body)); w.Code != 204 {
						t.Fatal(w.Code, w.Body.String())
					}
				} else {
					if err := cfg.SetServer("work", "x", rawURL); err != nil {
						t.Fatal(err)
					}
					if err := cfg.Save(path); err != nil {
						t.Fatal(err)
					}
					if route == "restart" {
						h = New(path, cfg, nil).Handler()
					} else if w := credentialRequest(h, "POST", "/api/reload", ""); w.Code != 204 {
						t.Fatal(w.Code, w.Body.String())
					}
				}
			}
			replace(first.URL + "/different")
			if w := credentialRequest(h, "POST", "/work/x/mcp", ""); w.Code != 200 {
				t.Fatal(w.Code, w.Body.String())
			}
			if got := <-seen; got != "Bearer only-for-first-origin" {
				t.Fatalf("same-origin edit lost credential: %q", got)
			}
			replace(second.URL + "/mcp")
			if w := credentialRequest(h, "POST", "/work/x/mcp", ""); w.Code != 200 {
				t.Fatal(w.Code, w.Body.String())
			}
			if got := <-seen; got != "" {
				t.Fatalf("credential escaped to new origin: %q", got)
			}
			if session, err := vault.Load("work/x"); err != nil || session != nil {
				t.Fatalf("old session not deleted: %v %v", session, err)
			}
		})
	}
}

func TestCredentialStoreUnavailable(t *testing.T) {
	keyring.MockInitWithError(errors.New("keychain locked"))
	defer keyring.MockInit()
	cfg, path := credentialConfig(t, "https://example.com/mcp")
	h := New(path, cfg, nil).Handler()
	w := credentialRequest(h, "GET", "/api/status", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "unavailable") || !strings.Contains(w.Body.String(), "keychain locked") {
		t.Fatalf("status hid store failure: %d %s", w.Code, w.Body.String())
	}
	keyring.MockInit()
	if w := credentialRequest(h, "POST", "/api/reload", ""); w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := credentialRequest(h, "GET", "/api/status", ""); w.Code != 200 || strings.Contains(w.Body.String(), "unavailable") {
		t.Fatalf("reload did not retry unavailable store: %d %s", w.Code, w.Body.String())
	}
}

func TestStatusUsesLoadedState(t *testing.T) {
	keyring.MockInit()
	credentialSession(t, "https://example.com:443", "", time.Now().Add(time.Hour))
	cfg, path := credentialConfig(t, "https://example.com/mcp")
	h := New(path, cfg, nil).Handler()
	// No credential operation observed this external change. Status is last-known state.
	keyring.MockInitWithError(errors.New("status must not access keychain"))
	defer keyring.MockInit()
	for range 2 {
		if w := credentialRequest(h, "GET", "/api/status", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"signedIn":true`) {
			t.Fatalf("status reread store: %d %s", w.Code, w.Body.String())
		}
	}
}

func TestRefreshFailureCause(t *testing.T) {
	for _, tc := range []struct {
		name, body   string
		status, want int
	}{
		{"transient", `{"error":"temporarily_unavailable"}`, 503, 502},
		{"rejected", `{"error":"invalid_grant"}`, 400, 503},
	} {
		t.Run(tc.name, func(t *testing.T) {
			keyring.MockInit()
			token := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				w.Write([]byte(tc.body))
			}))
			defer token.Close()
			resource := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("resource reached after failed refresh") }))
			defer resource.Close()
			credentialSession(t, resource.URL, token.URL, time.Unix(1, 0))
			cfg, path := credentialConfig(t, resource.URL+"/mcp")
			w := credentialRequest(New(path, cfg, nil).Handler(), "POST", "/work/x/mcp", "")
			if w.Code != tc.want {
				t.Fatalf("refresh failure = %d %s, want %d", w.Code, w.Body.String(), tc.want)
			}
			if tc.name == "transient" && (!strings.Contains(w.Body.String(), "temporarily_unavailable") || strings.Contains(w.Body.String(), "sign in")) {
				t.Fatalf("transient cause lost: %s", w.Body.String())
			}
		})
	}
}
