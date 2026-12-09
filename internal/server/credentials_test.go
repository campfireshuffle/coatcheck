package server

import (
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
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

// The credential fixture is server "work" in profile "x", with fixed IDs.
const (
	xID        = "01900000-0000-7000-8000-0000000000c1"
	workSrvID  = "01900000-0000-7000-8000-0000000000d1"
	sessionKey = "000000000000000000000000000000c1" // x's credential for work
	xWorkPath  = "/v1/mcp/x-0000000000c1/work-0000000000d1"
)

func credentialConfig(t *testing.T, upstream string) (*config.Config, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	body := "[[profiles]]\nid = '" + defaultID + "'\nname = 'default'\n" +
		"[[profiles]]\nid = '" + xID + "'\nname = 'x'\n" +
		"[[servers]]\nid = '" + workSrvID + "'\nname = 'work'\nurl = '" + upstream + "'\nprofile = '" + xID + "'\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return signedIn(t, path, map[string]string{"work": sessionKey}), path
}

// signedIn records credentials, by server name, in the state of the config at
// path, as sign-in does, and loads the result.
func signedIn(t *testing.T, path string, credentials map[string]string) *config.Config {
	t.Helper()
	cfg, err := config.Read(path)
	if err != nil {
		t.Fatal(err)
	}
	for name, id := range credentials {
		cfg.Server(name).Credential = id
	}
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	if cfg, err = config.Load(path); err != nil {
		t.Fatal(err)
	}
	return cfg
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
	if err := seed(sessionKey, string(raw)); err != nil {
		t.Fatal(err)
	}
}

func TestRetargetOrigin(t *testing.T) {
	for _, route := range []string{"api", "reload", "restart"} {
		t.Run(route, func(t *testing.T) {
			keyring.MockInit()
			seen := make(chan string, 4)
			upstream := func(w http.ResponseWriter, r *http.Request) {
				if r.ContentLength > 0 {
					return // coatcheck checking the new upstream, not a proxied call
				}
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
			if w := credentialRequest(h, "POST", xWorkPath, ""); w.Code != 200 {
				t.Fatal(w.Code, w.Body.String())
			}
			if got := <-seen; got != "Bearer only-for-first-origin" {
				t.Fatalf("initial credential = %q", got)
			}
			current := first.URL + "/mcp"
			replace := func(rawURL string) {
				t.Helper()
				if route == "api" {
					body, _ := json.Marshal(map[string]any{"profile": "x", "url": rawURL})
					if w := credentialRequest(h, "PUT", "/v1/servers/work", string(body)); w.Code != 204 {
						t.Fatal(w.Code, w.Body.String())
					}
				} else {
					// A hand edit keeps the credential; only its origin binding stops it.
					raw, err := os.ReadFile(path)
					if err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(path, []byte(strings.Replace(string(raw), current, rawURL, 1)), 0o600); err != nil {
						t.Fatal(err)
					}
					if route == "restart" {
						cfg, err := config.Load(path)
						if err != nil {
							t.Fatal(err)
						}
						h = New(path, cfg, nil).Handler()
					} else if w := credentialRequest(h, "POST", "/v1/reload", ""); w.Code != 204 {
						t.Fatal(w.Code, w.Body.String())
					}
				}
				current = rawURL
			}
			replace(first.URL + "/different")
			if w := credentialRequest(h, "POST", xWorkPath, ""); w.Code != 200 {
				t.Fatal(w.Code, w.Body.String())
			}
			if got := <-seen; got != "Bearer only-for-first-origin" {
				t.Fatalf("same-origin edit lost credential: %q", got)
			}
			replace(second.URL + "/mcp")
			if w := credentialRequest(h, "POST", xWorkPath, ""); w.Code != 200 {
				t.Fatal(w.Code, w.Body.String())
			}
			if got := <-seen; got != "" {
				t.Fatalf("credential escaped to new origin: %q", got)
			}
			if session, err := vault.Load(sessionKey); route == "api" && (err != nil || session != nil) {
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
	w := credentialRequest(h, "GET", "/v1/status", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "unavailable") {
		t.Fatalf("status hid store failure: %d %s", w.Code, w.Body.String())
	}
	keyring.MockInit()
	if w := credentialRequest(h, "POST", "/v1/reload", ""); w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := credentialRequest(h, "GET", "/v1/status", ""); w.Code != 200 || strings.Contains(w.Body.String(), "unavailable") {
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
		if w := credentialRequest(h, "GET", "/v1/status", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"signedIn":true`) {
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
			w := credentialRequest(New(path, cfg, nil).Handler(), "POST", xWorkPath, "")
			if w.Code != tc.want {
				t.Fatalf("refresh failure = %d %s, want %d", w.Code, w.Body.String(), tc.want)
			}
			if tc.name == "transient" && (!strings.Contains(w.Body.String(), "temporarily_unavailable") || strings.Contains(w.Body.String(), "sign in")) {
				t.Fatalf("transient cause lost: %s", w.Body.String())
			}
		})
	}
}

// item names the Keychain item fixtures use for a server.
func item(key string) string {
	if len(key) == 32 {
		return key
	}
	sum := md5.Sum([]byte(key))
	return hex.EncodeToString(sum[:])
}

// seed stores a server's sign-in as sign-in would, before the config refers to it.
func seed(key, raw string) error {
	return keyring.Set("coatcheck", item(key), raw)
}

// signIn makes the saved state refer to a server's seeded sign-in.
func signIn(t *testing.T, path, server, raw string) string {
	t.Helper()
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	srv := cfg.Server(server)
	key := srv.ID
	srv.Credential = item(key)
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	if err := seed(key, raw); err != nil {
		t.Fatal(err)
	}
	return key
}
