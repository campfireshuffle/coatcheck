package server

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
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
	if method == "POST" {
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// The credential fixture is server "work" in profile "x", with fixed IDs.
const (
	xID       = "01900000-0000-7000-8000-0000000000c1"
	workSrvID = "01900000-0000-7000-8000-0000000000d1"
	xWorkPath = "/v1/mcp/work-0000000000d1"
)

func credentialConfig(t *testing.T, upstream string) (*config.Config, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	body := "[[profiles]]\nid = '" + xID + "'\nname = 'x'\nservers = ['" + workSrvID + "']\n" +
		"[[servers]]\nid = '" + workSrvID + "'\nname = 'work'\nurl = '" + upstream + "'\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return cfg, path
}

// store is the sign-ins of the config at path.
func store(path string) *vault.Store { return vault.NewStore(config.Sessions(path)) }

// credentialSession signs server work in to upstream, as sign-in does.
func credentialSession(t *testing.T, path, upstream, tokenURL string, expiry time.Time) {
	t.Helper()
	session := vault.NewSession(&oauth2.Config{Endpoint: oauth2.Endpoint{TokenURL: tokenURL, AuthStyle: oauth2.AuthStyleInParams}}, &oauth2.Token{AccessToken: "only-for-first-origin", RefreshToken: "refresh", TokenType: "Bearer", Expiry: expiry})
	session.ResourceOrigin = vault.Origin(upstream)
	if err := store(path).Save(workSrvID, session); err != nil {
		t.Fatal(err)
	}
}

// signIn gives a server of the config at path a session, as sign-in does.
func signIn(t *testing.T, path, id, upstream string) {
	t.Helper()
	session := vault.NewSession(&oauth2.Config{}, &oauth2.Token{AccessToken: "only-for-first-origin", TokenType: "Bearer", Expiry: time.Now().Add(time.Hour)})
	session.ResourceOrigin = vault.Origin(upstream)
	if err := store(path).Save(id, session); err != nil {
		t.Fatal(err)
	}
}

// signedIn reports whether a server of the config at path has a session file.
func signedIn(t *testing.T, path, id string) bool {
	t.Helper()
	_, err := os.Stat(filepath.Join(config.Sessions(path), id))
	return err == nil
}

// sign_out and remove_server delete the server's file.
func TestSignOutAndRemoveDeleteTheFile(t *testing.T) {
	for _, tool := range []string{"sign_out", "remove_server"} {
		t.Run(tool, func(t *testing.T) {
			keyring.MockInit()
			cfg, path := credentialConfig(t, "https://example.com/mcp")
			credentialSession(t, path, "https://example.com", "", time.Now().Add(time.Hour))
			mustTool(t, New(path, cfg, nil).Handler(), tool, `{"server":"work"}`)
			if signedIn(t, path, workSrvID) {
				t.Fatal("the file is kept")
			}
		})
	}
}

// A server hand-edited from a URL to a folder loses its sign-in file on
// sign_out and remove_server.
func TestHandEditedFolderLosesTheSignIn(t *testing.T) {
	for _, tool := range []string{"sign_out", "remove_server"} {
		t.Run(tool, func(t *testing.T) {
			keyring.MockInit()
			_, path := credentialConfig(t, "https://example.com/mcp")
			credentialSession(t, path, "https://example.com", "", time.Now().Add(time.Hour))
			body := "[[servers]]\nid = '" + workSrvID + "'\nname = 'work'\ndir = '" + t.TempDir() + "'\n"
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			cfg, err := config.Load(path)
			if err != nil {
				t.Fatal(err)
			}
			mustTool(t, New(path, cfg, nil).Handler(), tool, `{"server":"work"}`)
			if signedIn(t, path, workSrvID) {
				t.Fatal("the file is kept")
			}
		})
	}
}

// A change that would sign out but cannot be saved keeps the sign-in.
func TestRefusedChangeKeepsTheSignIn(t *testing.T) {
	for _, tc := range []struct{ tool, args string }{
		{"remove_server", `{"server":"work"}`},
		{"set_server", `{"server":"work","url":"https://other.example.com/mcp"}`},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			keyring.MockInit()
			upstream := signedInUpstream(t)
			cfg, path := credentialConfig(t, upstream.URL+"/mcp")
			credentialSession(t, path, upstream.URL, "", time.Now().Add(time.Hour))
			h := New(path, cfg, nil).Handler()
			os.Chmod(filepath.Dir(path), 0o555)
			t.Cleanup(func() { os.Chmod(filepath.Dir(path), 0o755) })
			if _, err := callTool(h, tc.tool, tc.args); err == nil || !strings.Contains(err.Error(), "config.toml") {
				t.Fatalf("change saved or not named: %v", err)
			}
			if !signedIn(t, path, workSrvID) || !readStatus(t, h).Servers[0].SignedIn || mcpCall(h, xWorkPath) != http.StatusOK {
				t.Fatal("a refused change signed out")
			}
		})
	}
}

// A saved change whose sign-in file cannot be deleted says so. The file is
// never read again.
func TestUndeletableSignInIsReported(t *testing.T) {
	for _, tc := range []struct{ tool, args string }{
		{"remove_server", `{"server":"work"}`},
		{"set_server", `{"server":"work","url":"https://other.example.com/mcp"}`},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			keyring.MockInit()
			cfg, path := credentialConfig(t, "https://example.com/mcp")
			credentialSession(t, path, "https://example.com", "", time.Now().Add(time.Hour))
			h := New(path, cfg, nil).Handler()
			os.Chmod(config.Sessions(path), 0o500)
			t.Cleanup(func() { os.Chmod(config.Sessions(path), 0o700) })
			out := mustTool(t, h, tc.tool, tc.args)
			var result struct{ Result, Warning string }
			if json.Unmarshal(out, &result) != nil || result.Warning != oldSignIn || strings.Contains(result.Result, oldSignIn) {
				t.Fatalf("result does not give the left sign-in as its warning: %s", out)
			}
			if !signedIn(t, path, workSrvID) {
				t.Fatal("the file was deleted")
			}
			saved, err := config.Load(path)
			if err != nil {
				t.Fatal(err)
			}
			if srv := saved.Server(workSrvID); srv != nil && srv.URL == "https://example.com/mcp" {
				t.Fatal("the change was not saved")
			}
			for _, srv := range readStatus(t, h).Servers {
				if srv.SignedIn {
					t.Fatal("the left sign-in is used")
				}
			}
		})
	}
}

func TestRetargetOrigin(t *testing.T) {
	for _, route := range []string{"api", "change", "restart"} {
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
			cfg, path := credentialConfig(t, first.URL+"/mcp")
			credentialSession(t, path, first.URL, "", time.Now().Add(time.Hour))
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
					body, _ := json.Marshal(map[string]any{"server": "work", "url": rawURL})
					mustTool(t, h, "set_server", string(body))
				} else {
					// A hand edit to another origin signs out too.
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
					} else {
						// Any change reads the file, hand edits included.
						mustTool(t, h, "set_profile", `{"name":"p`+strconv.Itoa(len(current))+`"}`)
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
			// A change through CoatCheck signs out; a hand edit leaves the file, unused.
			if signedIn(t, path, workSrvID) != (route != "api") {
				t.Fatalf("old session kept = %v", signedIn(t, path, workSrvID))
			}
		})
	}
}

func TestCredentialStoreUnavailable(t *testing.T) {
	keyring.MockInit()
	cfg, path := credentialConfig(t, "https://example.com/mcp")
	credentialSession(t, path, "https://example.com", "", time.Now().Add(time.Hour))
	key, _ := keyring.Get("coatcheck", "key")
	keyring.MockInitWithError(errors.New("keychain locked"))
	defer keyring.MockInit()
	h := New(path, cfg, nil).Handler()
	if out := mustTool(t, h, "status", `{}`); !strings.Contains(string(out), "unavailable") {
		t.Fatalf("status hid store failure: %s", out)
	}
	keyring.MockInit() // unlocked
	keyring.Set("coatcheck", "key", key)
	mustTool(t, h, "set_profile", `{"name":"team"}`)
	if out := mustTool(t, h, "status", `{}`); strings.Contains(string(out), "unavailable") {
		t.Fatalf("a change did not retry the unavailable store: %s", out)
	}
}

func TestStatusUsesLoadedState(t *testing.T) {
	keyring.MockInit()
	cfg, path := credentialConfig(t, "https://example.com/mcp")
	credentialSession(t, path, "https://example.com:443", "", time.Now().Add(time.Hour))
	h := New(path, cfg, nil).Handler()
	// Status is the last-known state: it reads no file.
	os.RemoveAll(config.Sessions(path))
	for range 2 {
		if out := mustTool(t, h, "status", `{}`); !strings.Contains(string(out), `"signedIn":true`) {
			t.Fatalf("status reread store: %s", out)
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
			cfg, path := credentialConfig(t, resource.URL+"/mcp")
			credentialSession(t, path, resource.URL, token.URL, time.Unix(1, 0))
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

// A change that moves a server back to the origin its sign-in is for keeps
// the sign-in, after a hand edit moved it away. A move anywhere else deletes it.
func TestMoveBackKeepsTheSignIn(t *testing.T) {
	keyring.MockInit()
	var origins [3]string
	for i := range origins {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(401) }))
		defer upstream.Close()
		origins[i] = upstream.URL
	}
	signedTo, movedTo, elsewhere := origins[0], origins[1], origins[2]
	cfg, path := credentialConfig(t, movedTo+"/mcp")
	credentialSession(t, path, signedTo, "", time.Now().Add(time.Hour))
	h := New(path, cfg, nil).Handler()
	mustTool(t, h, "set_server", `{"server":"work","url":"`+signedTo+`/mcp"}`)
	if !signedIn(t, path, workSrvID) || !readStatus(t, h).Servers[0].SignedIn {
		t.Fatal("moving back signed out")
	}
	mustTool(t, h, "set_server", `{"server":"work","url":"`+elsewhere+`/mcp"}`)
	if signedIn(t, path, workSrvID) {
		t.Fatal("moving away kept the sign-in")
	}
}

// A move while the credential store cannot read the file keeps the file.
func TestMoveWithLockedStoreKeepsTheSignIn(t *testing.T) {
	keyring.MockInit()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(401) }))
	defer upstream.Close()
	cfg, path := credentialConfig(t, "https://example.com/mcp")
	credentialSession(t, path, upstream.URL, "", time.Now().Add(time.Hour))
	key, _ := keyring.Get("coatcheck", "key")
	keyring.MockInitWithError(errors.New("keychain locked"))
	defer keyring.MockInit()
	h := New(path, cfg, nil).Handler()
	mustTool(t, h, "set_server", `{"server":"work","url":"`+upstream.URL+`/mcp"}`)
	keyring.MockInit()
	keyring.Set("coatcheck", "key", key)
	if !signedIn(t, path, workSrvID) || !readStatus(t, h).Servers[0].SignedIn {
		t.Fatal("a move with a locked store signed out")
	}
}

// A credential store that fails at start gives out the sign-in once it
// works again, with no change or restart, and the failure is logged once.
func TestCredentialStoreComesBack(t *testing.T) {
	keyring.MockInit()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" {
			w.WriteHeader(401)
		}
	}))
	defer upstream.Close()
	cfg, path := credentialConfig(t, upstream.URL+"/mcp")
	credentialSession(t, path, upstream.URL, "", time.Now().Add(time.Hour))
	key, _ := keyring.Get("coatcheck", "key")
	var logged strings.Builder
	defer slog.SetDefault(slog.Default())
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	keyring.MockInitWithError(errors.New("keychain locked"))
	defer keyring.MockInit()
	h := New(path, cfg, nil).Handler()
	for range 2 {
		if w := credentialRequest(h, "POST", xWorkPath, ""); w.Code != 502 {
			t.Fatalf("call while locked = %d %s", w.Code, w.Body)
		}
		readStatus(t, h)
	}
	if n := strings.Count(logged.String(), "credential store failed"); n != 1 {
		t.Fatalf("logged %d times:\n%s", n, logged.String())
	}
	keyring.MockInit()
	keyring.Set("coatcheck", "key", key)
	if w := credentialRequest(h, "POST", xWorkPath, ""); w.Code != 200 {
		t.Fatalf("call once unlocked = %d %s", w.Code, w.Body)
	}
	if !readStatus(t, h).Servers[0].SignedIn {
		t.Fatal("status not signed in")
	}
}
