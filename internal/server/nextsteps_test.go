package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/zalando/go-keyring"

	"github.com/campfireshuffle/coatcheck/internal/auth"
	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/vault"
)

// A secret refused for a field the server lacks names a next step that
// also clears the fields its own field cannot go with, so the step goes
// through: an API key's header excludes the OAuth fields, and a client ID
// excludes api_key.
func TestConflictingSecretNamesAWayThrough(t *testing.T) {
	keyring.MockInit()
	cfg, path := credentialConfig(t, challenging(t))
	r := &recorder{t: t, h: New(path, cfg, nil).Handler()}
	r.must("set_server", `{"server":"work","client_id":"app","scopes":["a"]}`)
	r.must("set_server", `{"name":"keyed","url":"https://example.com/keyed","api_key":"X-Key"}`)
	for _, tc := range []struct{ refused, want, next string }{
		{`{"server":"work","api_key_value":"ak-1"}`,
			"work: an API key needs the header that carries it; next: coatcheck server edit --server work --client-id=\"\" --scope=\"\" --api-key",
			`{"server":"work","client_id":"","scopes":[],"api_key":"Authorization","api_key_value":"ak-1"}`},
		{`{"server":"keyed","client_secret":"cs-1"}`,
			"keyed: a client secret needs a client ID; next: coatcheck server edit --server keyed --api-key-header=\"\" --client-id ID --client-secret",
			`{"server":"keyed","api_key":"","client_id":"app","client_secret":"cs-1"}`},
	} {
		if _, err := r.call("set_server", tc.refused); err == nil || err.Error() != tc.want {
			t.Errorf("%s: %v, want %q", tc.refused, err, tc.want)
		}
		r.must("set_server", tc.next) // the next step, as the admin MCP takes it
	}
	r.leaks(path, "ak-1", "cs-1")
}

// A refusal of a sign-in field names the field, as structured content.
func TestSignInFieldRefusalsNameTheField(t *testing.T) {
	keyring.MockInit()
	cfg, path := credentialConfig(t, challenging(t))
	r := &recorder{t: t, h: New(path, cfg, nil).Handler()}
	for _, tc := range []struct{ args, field string }{
		{`{"server":"work","client_id":"c","api_key":"Authorization"}`, "api_key"},
		{`{"server":"work","api_key":"Mcp-Session-Id"}`, "api_key"},
		{`{"server":"work","client_id":"a\u0001"}`, "client_id"},
		{`{"server":"work","scopes":["a b"]}`, "scopes"},
		{`{"server":"work","authorization_server":"http://as.example.com"}`, "authorization_server"},
	} {
		out, err := r.call("set_server", tc.args)
		if err == nil || !strings.Contains(string(out), `"field":"`+tc.field+`"`) {
			t.Errorf("%s: %v %s, want field %s", tc.args, err, out, tc.field)
		}
	}
}

// metadataAS is a loopback authorization server that publishes its
// metadata (RFC 8414) and nothing else.
func metadataAS(t *testing.T) string {
	t.Helper()
	var as *httptest.Server
	as = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/.well-known/oauth-authorization-server" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"issuer": as.URL, "authorization_endpoint": as.URL + "/authorize", "token_endpoint": as.URL + "/token",
			"response_types_supported": []string{"code"}, "code_challenge_methods_supported": []string{"S256"},
		})
	}))
	t.Cleanup(as.Close)
	return as.URL
}

// A client secret bound to another authorization server stops a sign-in
// with a next step that sets it again, which unbinds it: the step ends the
// failure, so following it does not lead back to it.
func TestChangedAuthorizationServerNamesTheSecret(t *testing.T) {
	keyring.MockInit()
	cfg, path := credentialConfig(t, challenging(t))
	s := New(path, cfg, nil)
	r := &recorder{t: t, h: s.Handler()}
	r.must("set_server", `{"server":"work","client_id":"app","authorization_server":"`+metadataAS(t)+`","client_secret":"cs-old"}`)
	url := s.config().Server("work").URL
	if err := store(path).BindIssuer(workSrvID, vault.Owner{Origin: vault.Origin(url), ClientID: "app"}, "cs-old", "https://other.example.com"); err != nil {
		t.Fatal(err)
	}
	next := "coatcheck server edit --server work --client-secret"
	out, err := r.call("sign_in", `{"server":"work"}`)
	var failed auth.Error
	json.Unmarshal(out, &failed)
	if err == nil || failed.Cause != "authorization server changed" || !strings.HasSuffix(failed.Detail, "; next: "+next) {
		t.Fatalf("sign_in: %v %+v", err, failed)
	}
	if got := r.server("work"); got.Next != next {
		t.Fatalf("status: %+v", got.SignInView)
	}
	r.must("set_server", `{"server":"work","client_secret":"cs-new"}`)
	if got := r.server("work"); got.Next != "" || got.SignInError != nil {
		t.Fatalf("after the secret is set again: %+v %+v", got.SignInView, got.SignInError)
	}
	r.leaks(path, "cs-old", "cs-new")
}

// A pre-registered client the token endpoint refuses (invalid_client) may
// lack its secret, as on a machine the config was synced to, or have a
// wrong one: the failure says so and names the step that sets it. A
// client CoatCheck registered gets no such hint.
func TestRefusedClientNamesTheSecret(t *testing.T) {
	keyring.MockInit()
	cfg, path := credentialConfig(t, challenging(t))
	s := New(path, cfg, nil)
	r := &recorder{t: t, h: s.Handler()}
	refused := &auth.Error{Cause: "token request refused", Detail: "invalid_client"}
	if got := explained(s.config().Server("work"), refused); got != refused {
		t.Fatalf("a registered client: %+v", got)
	}
	r.must("set_server", `{"server":"work","client_id":"app"}`)
	srv := s.config().Server("work")
	grant := &auth.Error{Cause: "token request refused", Detail: "invalid_grant"}
	if got := explained(srv, grant); got != grant {
		t.Fatalf("another refusal: %+v", got)
	}
	s.fail(srv, explained(srv, refused))
	got := r.server("work")
	if got.Next != "coatcheck server edit --server work --client-secret" || got.SignInError == nil ||
		got.SignInError.Detail != "invalid_client: the client secret may be missing or wrong; next: coatcheck server edit --server work --client-secret" {
		t.Fatalf("status: %+v %+v", got.SignInView, got.SignInError)
	}
}

// needs client ID and needs sign-in metadata survive a restart, for as
// long as they would have lasted: a sign-out ends them.
func TestSignInNeedsSurviveARestart(t *testing.T) {
	keyring.MockInit()
	cfg, path := credentialConfig(t, challenging(t))
	r := &recorder{t: t, h: New(path, cfg, nil).Handler()}
	if _, err := r.call("sign_in", `{"server":"work"}`); err == nil {
		t.Fatal("signed in")
	}
	r = startAgain(t, path)
	if got := r.server("work"); got.SignInState != StateNeedsMetadata || got.SignInNeeds != "authorization_server" || got.Next != "coatcheck server edit --server work --authorization-server URL" {
		t.Fatalf("after a restart: %+v", got.SignInView)
	}
	r.must("sign_out", `{"server":"work"}`)
	if got := startAgain(t, path).server("work"); got.SignInState != StateSignedOut || got.Next != "" {
		t.Fatalf("after a sign-out and a restart: %+v", got.SignInView)
	}
}

// startAgain starts the config at path again, as after a stop.
func startAgain(t *testing.T, path string) *recorder {
	t.Helper()
	loaded, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return &recorder{t: t, h: New(path, loaded, nil).Handler()}
}

// A client secret set or cleared ends only the failures a secret may fix:
// needs sign-in metadata stays, also across a restart.
func TestASecretKeepsWhatItCannotFix(t *testing.T) {
	keyring.MockInit()
	cfg, path := credentialConfig(t, challenging(t))
	r := &recorder{t: t, h: New(path, cfg, nil).Handler()}
	r.must("set_server", `{"server":"work","client_id":"app"}`)
	if _, err := r.call("sign_in", `{"server":"work"}`); err == nil {
		t.Fatal("signed in")
	}
	for _, secret := range []string{`"cs-1"`, `""`} {
		r.must("set_server", `{"server":"work","client_secret":`+secret+`}`)
		if got := r.server("work"); got.SignInState != StateNeedsMetadata {
			t.Fatalf("after client_secret %s: %+v", secret, got.SignInView)
		}
	}
	if got := startAgain(t, path).server("work"); got.SignInState != StateNeedsMetadata {
		t.Fatalf("after a restart: %+v", got.SignInView)
	}
	r.leaks(path, "cs-1")
}

// A pre-registered client the token endpoint refused (invalid_client)
// signs in again once its secret is set, and once it is cleared, as for a
// public client.
func TestARefusedClientEndsWithItsSecret(t *testing.T) {
	for _, secret := range []string{`"cs-1"`, `""`} {
		keyring.MockInit()
		cfg, path := credentialConfig(t, challenging(t))
		s := New(path, cfg, nil)
		r := &recorder{t: t, h: s.Handler()}
		r.must("set_server", `{"server":"work","client_id":"app"}`)
		srv := s.config().Server("work")
		s.fail(srv, explained(srv, &auth.Error{Cause: "token request refused", Detail: "invalid_client"}))
		r.must("set_server", `{"server":"work","client_secret":`+secret+`}`)
		if got := r.server("work"); got.SignInError != nil {
			t.Fatalf("after client_secret %s: %+v", secret, got.SignInError)
		}
		r.leaks(path, "cs-1")
	}
}

// A cleared secret fixes neither needs client ID nor a changed
// authorization server on a client CoatCheck registered (no client ID).
func TestASecretClearKeepsWhatItCannotFix(t *testing.T) {
	for _, cause := range []string{auth.NeedsClientID, "authorization server changed"} {
		keyring.MockInit()
		cfg, path := credentialConfig(t, challenging(t))
		s := New(path, cfg, nil)
		r := &recorder{t: t, h: s.Handler()}
		s.fail(s.config().Server("work"), &auth.Error{Cause: cause})
		r.must("set_server", `{"server":"work","client_secret":""}`)
		if got := r.server("work"); got.SignInError == nil {
			t.Fatalf("%s ended by a cleared secret: %+v", cause, got.SignInView)
		}
	}
}

// An edit that leaves the secret alone, such as a new icon, keeps an
// invalid_client failure.
func TestAnotherEditKeepsARefusedClient(t *testing.T) {
	keyring.MockInit()
	cfg, path := credentialConfig(t, challenging(t))
	s := New(path, cfg, nil)
	r := &recorder{t: t, h: s.Handler()}
	r.must("set_server", `{"server":"work","client_id":"app"}`)
	srv := s.config().Server("work")
	s.fail(srv, explained(srv, &auth.Error{Cause: "token request refused", Detail: "invalid_client"}))
	r.must("set_server", `{"server":"work","icon":"https://example.com/i.png"}`)
	if got := r.server("work"); got.SignInError == nil {
		t.Fatalf("an icon edit ended the failure: %+v", got.SignInView)
	}
}

// A need saved before a stop ends at the next start when config.toml
// changed the server's sign-in fields meanwhile.
func TestSignInNeedsEndWithAHandEdit(t *testing.T) {
	keyring.MockInit()
	cfg, path := credentialConfig(t, challenging(t))
	r := &recorder{t: t, h: New(path, cfg, nil).Handler()}
	if _, err := r.call("sign_in", `{"server":"work"}`); err == nil {
		t.Fatal("signed in")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(raw, "authorization_server = 'https://as.example.com'\n"...), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := startAgain(t, path).server("work"); got.SignInState == StateNeedsMetadata || got.SignInError != nil {
		t.Fatalf("a need outlived its config: %+v %+v", got.SignInView, got.SignInError)
	}
}

// Only the needs last across a restart: another failure does not.
func TestOtherSignInFailuresEndWithARestart(t *testing.T) {
	keyring.MockInit()
	cfg, path := credentialConfig(t, challenging(t))
	s := New(path, cfg, nil)
	s.fail(s.config().Server("work"), &auth.Error{Cause: "token request refused", Detail: "invalid_grant"})
	if got := startAgain(t, path).server("work"); got.SignInError != nil {
		t.Fatalf("after a restart: %+v", got.SignInError)
	}
}

// A damaged needs.json, with an entry that has no error, is dropped at
// start, so no later save trips on it.
func TestNeedsWithoutAnErrorAreDropped(t *testing.T) {
	keyring.MockInit()
	upstream := challenging(t)
	cfg, path := credentialConfig(t, upstream)
	damaged := `{"` + workSrvID + `":{"name":"work","url":"` + upstream + `","signIn":{},"error":null}}`
	if err := config.WriteFile(needsFile(path), []byte(damaged)); err != nil {
		t.Fatal(err)
	}
	New(path, cfg, nil)
	if raw, err := os.ReadFile(needsFile(path)); err != nil || string(raw) != "{}" {
		t.Fatalf("needs.json: %s %v", raw, err)
	}
}

// The check of an upstream initializes as the MCP version CoatCheck
// follows, 2025-11-25.
func TestCheckSendsTheCurrentProtocolVersion(t *testing.T) {
	keyring.MockInit()
	var version atomic.Value
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var msg struct {
			Params struct {
				ProtocolVersion string `json:"protocolVersion"`
			} `json:"params"`
		}
		if json.NewDecoder(r.Body).Decode(&msg) == nil && msg.Params.ProtocolVersion != "" {
			version.Store(msg.Params.ProtocolVersion)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"jsonrpc":"2.0","id":0,"result":{}}`))
	}))
	t.Cleanup(upstream.Close)
	cfg, path := credentialConfig(t, upstream.URL+"/mcp")
	s := New(path, cfg, nil)
	s.CheckUpstreams()
	settle(s)
	if got := version.Load(); got != "2025-11-25" {
		t.Fatalf("protocolVersion %v", got)
	}
}

// A sign-in that fails after the server's sign-in fields or name changed
// under it leaves no need behind: what it needed was asked of the server
// as it was. Status then says what it says after a restart (docs/sign-in.md).
func TestAFailureOfAnEarlierConfigIsNotShown(t *testing.T) {
	for _, change := range []string{
		`{"server":"work","authorization_server":"https://as.example.com"}`,
		`{"server":"work","client_id":"app"}`,
		`{"server":"work","name":"renamed"}`,
	} {
		t.Run(change, func(t *testing.T) {
			keyring.MockInit()
			arrived, release := make(chan struct{}), make(chan struct{})
			var once sync.Once
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasPrefix(r.URL.Path, "/.well-known/") {
					once.Do(func() { close(arrived); <-release })
					http.NotFound(w, r)
					return
				}
				w.Header().Set("WWW-Authenticate", "Bearer")
				w.WriteHeader(http.StatusUnauthorized)
			}))
			t.Cleanup(upstream.Close)
			cfg, path := credentialConfig(t, upstream.URL+"/mcp")
			r := &recorder{t: t, h: New(path, cfg, nil).Handler()}
			ended := make(chan error)
			go func() {
				_, err := callTool(r.h, "sign_in", `{"server":"work"}`)
				ended <- err
			}()
			<-arrived // the sign-in is discovering, with the server as it was
			r.must("set_server", change)
			close(release)
			if err := <-ended; err == nil {
				t.Fatal("signed in")
			}
			name := "work"
			if strings.Contains(change, "renamed") {
				name = "renamed"
			}
			live := r.server(name)
			if live.SignInState != StateSignedOut || live.Next != "" || live.SignInError != nil {
				t.Fatalf("live: %+v %+v", live.SignInView, live.SignInError)
			}
			if restarted := startAgain(t, path).server(name); restarted.SignInState != live.SignInState || restarted.Next != live.Next || restarted.SignInError != nil {
				t.Fatalf("after a restart: %+v, live: %+v", restarted.SignInView, live.SignInView)
			}
		})
	}
}

// A client secret that could not be saved fixes nothing: the
// invalid_client failure stays, with its next step.
func TestAnUnsavedSecretKeepsARefusedClient(t *testing.T) {
	keyring.MockInit()
	cfg, path := credentialConfig(t, challenging(t))
	s := New(path, cfg, nil)
	r := &recorder{t: t, h: s.Handler()}
	r.must("set_server", `{"server":"work","client_id":"app","client_secret":"cs-1"}`)
	srv := s.config().Server("work")
	s.fail(srv, explained(srv, &auth.Error{Cause: "token request refused", Detail: "invalid_client"}))
	folder := filepath.Join(filepath.Dir(config.Sessions(path)), "secrets")
	if err := os.Chmod(folder, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(folder, 0o700) })
	if change := changeOf(t, r.must("set_server", `{"server":"work","client_secret":"cs-2"}`)); change.Warning != "the client secret could not be saved" {
		t.Fatalf("setup: the secret was saved: %+v", change)
	}
	if got := r.server("work"); got.SignInError == nil || got.Next != "coatcheck server edit --server work --client-secret" {
		t.Fatalf("an unsaved secret ended the failure: %+v %+v", got.SignInView, got.SignInError)
	}
	r.leaks(path, "cs-1", "cs-2")
}
