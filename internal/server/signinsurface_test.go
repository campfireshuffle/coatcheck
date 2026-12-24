package server

import (
	"cmp"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zalando/go-keyring"
	"golang.org/x/oauth2"

	"github.com/campfireshuffle/coatcheck/internal/auth"
	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/vault"
)

// challenging is a loopback upstream that asks every call for a sign-in
// and publishes no metadata.
func challenging(t *testing.T) string {
	t.Helper()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/.well-known/") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("WWW-Authenticate", "Bearer")
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(upstream.Close)
	return upstream.URL + "/mcp"
}

// recorder calls tools and keeps every answer, so a test can check that
// none holds a secret.
type recorder struct {
	t       *testing.T
	h       http.Handler
	answers []string
}

func (r *recorder) call(name, args string) (json.RawMessage, error) {
	out, err := callTool(r.h, name, args)
	r.answers = append(r.answers, string(out))
	if err != nil {
		r.answers = append(r.answers, err.Error())
	}
	return out, err
}

func (r *recorder) must(name, args string) json.RawMessage {
	r.t.Helper()
	out, err := r.call(name, args)
	if err != nil {
		r.t.Fatalf("%s %s: %v", name, args, err)
	}
	return out
}

// server is the status of the server with this name.
func (r *recorder) server(name string) ServerStatus {
	r.t.Helper()
	var st Status
	if err := json.Unmarshal(r.must("status", `{}`), &st); err != nil {
		r.t.Fatal(err)
	}
	for _, s := range st.Servers {
		if s.Name == name {
			return s
		}
	}
	r.t.Fatalf("no server %s", name)
	return ServerStatus{}
}

// leaks fails if an answer, or the config file at path, holds a secret.
func (r *recorder) leaks(path string, secrets ...string) {
	r.t.Helper()
	raw, _ := os.ReadFile(path)
	for _, secret := range secrets {
		for _, answer := range append(slices.Clone(r.answers), string(raw)) {
			if strings.Contains(answer, secret) {
				r.t.Fatalf("%q shows in %s", secret, answer)
			}
		}
	}
}

// changeOf decodes a set_server or duplicate_server answer.
func changeOf(t *testing.T, raw json.RawMessage) ServerChange {
	t.Helper()
	var out ServerChange
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// set_server sets, shows and clears each sign-in field of decision 004 A′;
// an empty value clears one, and status shows them as the config has them.
func TestSignInFieldsSetShowAndClear(t *testing.T) {
	keyring.MockInit()
	cfg, path := credentialConfig(t, challenging(t))
	r := &recorder{t: t, h: New(path, cfg, nil).Handler()}
	var change ServerChange
	change = changeOf(t, r.must("set_server", `{"server":"work","client_id":"app","scopes":["read","write"],"authorization_server":"https://as.example.com"}`))
	if !change.Changed || change.ClientID != "app" || !slices.Equal(change.Scopes, []string{"read", "write"}) || change.AuthorizationServer != "https://as.example.com" {
		t.Fatalf("set: %+v", change)
	}
	saved, _ := config.Load(path)
	if s := saved.Server("work").SignIn; s.ClientID != "app" || !slices.Equal(s.Scopes, []string{"read", "write"}) || s.AuthorizationServer != "https://as.example.com" {
		t.Fatalf("saved: %+v", s)
	}
	if got := r.server("work"); got.SignInMethod != MethodPreregistered || got.SignInState != StateSignedOut || got.ClientSecretSet {
		t.Fatalf("status: %+v", got.SignInView)
	}
	change = changeOf(t, r.must("set_server", `{"server":"work","client_id":"app","scopes":["read","write"]}`))
	if change.Changed {
		t.Fatal("the same fields changed the server")
	}
	// [] and the command line's one empty scope both clear the scopes.
	for _, scopes := range []string{`[]`, `[""]`} {
		r.must("set_server", `{"server":"work","scopes":["read"]}`)
		change = changeOf(t, r.must("set_server", `{"server":"work","scopes":`+scopes+`}`))
		if !change.Changed || change.Scopes != nil {
			t.Fatalf("scopes %s: %+v", scopes, change)
		}
	}
	change = changeOf(t, r.must("set_server", `{"server":"work","client_id":"","authorization_server":""}`))
	if change.ClientID != "" || change.AuthorizationServer != "" || change.SignInMethod != "" {
		t.Fatalf("cleared: %+v", change.SignInView)
	}
	if saved, _ = config.Load(path); saved.Server("work").SignIn.ClientID != "" || saved.Server("work").Scopes != nil || saved.Server("work").AuthorizationServer != "" {
		t.Fatalf("saved after clearing: %+v", saved.Server("work").SignIn)
	}
	// An API key server, and a client ID beside it, which the config refuses naming both.
	change = changeOf(t, r.must("set_server", `{"server":"work","api_key":"X-Api-Key"}`))
	if change.APIKeyHeader != "X-Api-Key" || change.SignInMethod != MethodAPIKey || change.SignInState != StateNeedsAPIKey ||
		change.Next != "coatcheck server edit --server work --api-key" {
		t.Fatalf("api key: %+v", change.SignInView)
	}
	if _, err := r.call("set_server", `{"server":"work","client_id":"app"}`); err == nil || !strings.Contains(err.Error(), "api_key") || !strings.Contains(err.Error(), "client_id") {
		t.Fatalf("api_key with client_id: %v", err)
	}
	change = changeOf(t, r.must("set_server", `{"server":"work","api_key":"","client_id":"app"}`))
	if change.APIKeyHeader != "" || change.ClientID != "app" {
		t.Fatalf("switched to a client: %+v", change.SignInView)
	}
}

// The client secret and the API key go in through set_server and never come
// out: status says only whether each is set, and no answer, refusal or the
// config holds one. Each needs the field that uses it, and an empty value,
// or clearing api_key, deletes it.
func TestSecretsAreWriteOnly(t *testing.T) {
	keyring.MockInit()
	upstream := challenging(t)
	cfg, path := credentialConfig(t, upstream)
	r := &recorder{t: t, h: New(path, cfg, nil).Handler()}
	const clientSecret, apiKey = "cs-written-only-1", "ak-written-only-2"

	if _, err := r.call("set_server", `{"server":"work","client_secret":"`+clientSecret+`"}`); err == nil ||
		err.Error() != "work: a client secret needs a client ID; next: coatcheck server edit --server work --client-id ID --client-secret" {
		t.Fatalf("a client secret without a client ID: %v", err)
	}
	if out, _ := r.call("set_server", `{"server":"work","client_secret":"`+clientSecret+`"}`); !strings.Contains(string(out), `"field":"client_secret"`) {
		t.Fatalf("refusal names %s", out)
	}
	var change ServerChange
	change = changeOf(t, r.must("set_server", `{"server":"work","client_id":"app","client_secret":"`+clientSecret+`"}`))
	if !change.ClientSecretSet || change.APIKeySet {
		t.Fatalf("client secret set: %+v", change.SignInView)
	}
	got, _, err := store(path).ClientSecret(workSrvID, vault.Owner{Origin: vault.Origin(upstream), ClientID: "app"})
	if err != nil || got != clientSecret {
		t.Fatalf("stored %q %v", got, err)
	}
	change = changeOf(t, r.must("set_server", `{"server":"work","client_secret":""}`))
	if !change.Changed || change.ClientSecretSet {
		t.Fatalf("cleared client secret: %+v", change.SignInView)
	}

	r.must("set_server", `{"name":"keyed","url":"`+upstream+`"}`)
	// A key alone goes in the Authorization header.
	if change := changeOf(t, r.must("set_server", `{"server":"keyed","api_key_value":"`+apiKey+`"}`)); change.APIKeyHeader != "Authorization" || !change.APIKeySet {
		t.Fatalf("a key without api_key: %+v", change.SignInView)
	}
	r.must("set_server", `{"server":"keyed","api_key_value":""}`)
	if _, err := r.call("sign_in", `{"server":"keyed"}`); err == nil || err.Error() != "keyed: needs an API key; next: coatcheck server edit --server keyed --api-key" {
		t.Fatalf("sign_in without a key: %v", err)
	}
	change = changeOf(t, r.must("set_server", `{"server":"keyed","api_key_value":"`+apiKey+`"}`))
	if !change.Changed || !change.APIKeySet || change.SignInState != StateKeySet || change.Next != "" {
		t.Fatalf("key set: %+v", change.SignInView)
	}
	if out := r.must("sign_in", `{"server":"keyed"}`); !strings.Contains(string(out), "uses an API key") {
		t.Fatalf("sign_in with a key = %s", out)
	}
	r.must("duplicate_server", `{"server":"keyed"}`)
	r.must("export", `{}`)
	r.leaks(path, clientSecret, apiKey)

	// Clearing api_key deletes the key: setting the header again finds none.
	r.must("set_server", `{"server":"keyed","api_key":""}`)
	change = changeOf(t, r.must("set_server", `{"server":"keyed","api_key":"Authorization"}`))
	if change.APIKeySet {
		t.Fatal("clearing api_key kept its key")
	}
	change = changeOf(t, r.must("set_server", `{"server":"keyed","api_key_value":"`+apiKey+`"}`))
	change = changeOf(t, r.must("set_server", `{"server":"keyed","api_key_value":""}`))
	if change.APIKeySet || change.SignInState != StateNeedsAPIKey || change.SignInNeeds != "api_key_value" {
		t.Fatalf("cleared key: %+v", change.SignInView)
	}
}

// A copy signs in as the same app, so it keeps the client secret and the
// authorization server it is bound to; an API key is an account's, and the
// copy, for a second account, has none.
func TestDuplicateCopiesTheClientSecretNotTheAPIKey(t *testing.T) {
	keyring.MockInit()
	upstream := challenging(t)
	cfg, path := credentialConfig(t, upstream)
	r := &recorder{t: t, h: New(path, cfg, nil).Handler()}
	r.must("set_server", `{"server":"work","client_id":"app","client_secret":"cs-copied"}`)
	app := vault.Owner{Origin: vault.Origin(upstream), ClientID: "app"}
	if err := store(path).BindIssuer(workSrvID, app, "cs-copied", "https://as.example.com"); err != nil {
		t.Fatal(err)
	}
	var copied ServerChange
	copied = changeOf(t, r.must("duplicate_server", `{"server":"work","name":"work-2"}`))
	if copied.ClientID != "app" || !copied.ClientSecretSet || copied.Warning != "" {
		t.Fatalf("copy: %+v %q", copied.SignInView, copied.Warning)
	}
	if secret, issuer, err := store(path).ClientSecret(copied.ID, app); err != nil || secret != "cs-copied" || issuer != "https://as.example.com" {
		t.Fatalf("copy's secret %q bound to %q, %v", secret, issuer, err)
	}

	r.must("set_server", `{"name":"keyed","url":"`+upstream+`","api_key":"X-Api-Key","api_key_value":"ak-not-copied"}`)
	copied = changeOf(t, r.must("duplicate_server", `{"server":"keyed","name":"keyed-2"}`))
	if copied.APIKeyHeader != "X-Api-Key" || copied.APIKeySet || copied.SignInState != StateNeedsAPIKey {
		t.Fatalf("copy of a key server: %+v", copied.SignInView)
	}
	if key, err := store(path).Secret(copied.ID, vault.Owner{Origin: vault.Origin(upstream)}, vault.APIKey); err != nil || key != "" {
		t.Fatalf("copy's key %q %v", key, err)
	}
	if !r.server("keyed").APIKeySet {
		t.Fatal("the original lost its key")
	}
}

// What a failed sign-in needs shows as the state with the command that
// gives it, until the server's name or sign-in fields change.
func TestSignInStatesNameTheNextStep(t *testing.T) {
	keyring.MockInit()
	cfg, path := credentialConfig(t, challenging(t))
	s := New(path, cfg, nil)
	r := &recorder{t: t, h: s.Handler()}
	// A real sign-in: the upstream publishes no sign-in metadata.
	if _, err := r.call("sign_in", `{"server":"work"}`); err == nil {
		t.Fatal("signed in")
	}
	if got := r.server("work"); got.SignInState != StateNeedsMetadata || got.Next != "coatcheck server edit --server work --authorization-server URL" || got.SignedIn {
		t.Fatalf("no metadata: %+v %+v", got.SignInView, got.SignInError)
	}
	r.must("set_server", `{"server":"work","authorization_server":"https://as.example.com"}`)
	if got := r.server("work"); got.SignInState != StateSignedOut || got.Next != "" || got.SignInError != nil {
		t.Fatalf("after authorization_server: %+v %+v", got.SignInView, got.SignInError)
	}
	s.fail(s.config().Server("work"), &auth.Error{Cause: auth.NeedsClientID, Detail: "next: coatcheck server edit --server work --client-id ID"})
	if got := r.server("work"); got.SignInState != StateNeedsClientID || got.Next != "coatcheck server edit --server work --client-id ID" {
		t.Fatalf("needs a client ID: %+v", got.SignInView)
	}
	r.must("set_server", `{"server":"work","client_id":"app"}`)
	if got := r.server("work"); got.SignInState != StateSignedOut || got.SignInMethod != MethodPreregistered || got.Next != "" {
		t.Fatalf("after client_id: %+v", got.SignInView)
	}
	// An edit that changes no sign-in field keeps the failure.
	s.fail(s.config().Server("work"), &auth.Error{Cause: auth.NeedsClientID, Detail: "next: x"})
	r.must("set_server", `{"server":"work","icon":"W"}`)
	if got := r.server("work"); got.SignInState != StateNeedsClientID {
		t.Fatalf("an icon change cleared the failure: %+v", got.SignInView)
	}
	// While the upstream is checked, or unavailable, that says more than the failure.
	url := s.config().Server("work").URL
	for name, state := range map[string]func(){
		"checking":    func() { s.checking[url] = make(chan struct{}) },
		"unavailable": func() { s.upstreams[url], s.checking[url] = errors.New("down"), make(chan struct{}) },
	} {
		s.mu.Lock()
		state()
		s.mu.Unlock()
		if got := r.server("work"); got.SignInState != "" || got.Next != "" || !got.Checking && got.Unavailable == "" {
			t.Fatalf("%s: %+v", name, got)
		}
		s.mu.Lock()
		delete(s.upstreams, url)
		delete(s.checking, url)
		s.mu.Unlock()
	}
	// The failure names the server: a rename ends it, so no next step names the old name.
	r.must("set_server", `{"server":"work","client_id":"","authorization_server":""}`)
	if _, err := r.call("sign_in", `{"server":"work"}`); err == nil {
		t.Fatal("signed in")
	}
	if got := r.server("work"); got.SignInState != StateNeedsMetadata {
		t.Fatalf("before the rename: %+v", got.SignInView)
	}
	r.must("set_server", `{"server":"work","name":"renamed"}`)
	if got := r.server("renamed"); got.SignInState != StateSignedOut || got.Next != "" || got.SignInError != nil {
		t.Fatalf("after a rename: %+v %+v", got.SignInView, got.SignInError)
	}
}

// A signed-in server's method is how its sign-in got its client, as its
// file records it: the configured client, CoatCheck's client ID metadata
// document, or one registered for it. A pre-registered sign-in whose
// client_id has since changed or gone shows the method the next sign-in
// uses, once known. A server that needs no sign-in uses none.
func TestStatusNamesTheMethodInUse(t *testing.T) {
	for _, tc := range []struct {
		configured, issued string
		preregistered      bool
		want               string
	}{
		{"app", "app", true, MethodPreregistered},
		{"", auth.ClientMetadataURL, false, MethodDocument},
		{"", "registered-123", false, MethodRegistered},
		{"app", "registered-123", false, MethodRegistered}, // signed in before the client ID was set
		{"app", "app", false, MethodRegistered},            // registration issued the ID set since
		{"other", "app", true, MethodPreregistered},        // the next sign-in uses "other"
		{"", "app", true, ""},                              // the next sign-in's method is not known yet
		{"", "registered-123", true, ""},
	} {
		t.Run(cmp.Or(tc.want, "unknown")+tc.configured, func(t *testing.T) {
			keyring.MockInit()
			upstream := challenging(t)
			cfg, path := credentialConfig(t, upstream)
			cfg.Server("work").ClientID = tc.configured
			if err := cfg.Save(path); err != nil {
				t.Fatal(err)
			}
			session := vault.NewSession(&oauth2.Config{ClientID: tc.issued}, &oauth2.Token{AccessToken: "a", TokenType: "Bearer", Expiry: time.Now().Add(time.Hour)})
			session.ResourceOrigin, session.Preregistered = vault.Origin(upstream), tc.preregistered
			if err := store(path).Save(workSrvID, session); err != nil {
				t.Fatal(err)
			}
			got := workServer(t, New(path, cfg, nil))
			if !got.SignedIn || got.SignInState != StateSignedIn || got.SignInMethod != tc.want || !got.NoRefreshToken {
				t.Fatalf("status: %+v", got)
			}
		})
	}
	keyring.MockInit()
	upstream := mcpUpstream(t, new(atomic.Int32))
	cfg, path := credentialConfig(t, upstream.URL+"/mcp")
	s := New(path, cfg, nil)
	s.CheckUpstreams()
	settle(s)
	if got := workServer(t, s); !got.Available || got.SignInMethod != MethodNone || got.SignInState != "" {
		t.Fatalf("no sign-in needed: %+v", got.SignInView)
	}
}

// Folder and stdio servers have no sign-in view.
func TestOnlyURLServersShowSignIn(t *testing.T) {
	s, _ := stdioServer(t)
	var view ServerStatus
	json.Unmarshal(mustTool(t, s.Handler(), "set_server", `{"name":"local","command":"no-such-command"}`), &view)
	if !reflect.DeepEqual(view.SignInView, SignInView{}) {
		t.Fatalf("stdio: %+v", view.SignInView)
	}
}

// An API key server is never checked for an OAuth sign-in, at start, on an
// add or on an edit, and its status is only "needs an API key" or "key
// set", even with an old OAuth sign-in file. Without the key, it is checked.
func TestAPIKeyServerSkipsTheOAuthCheck(t *testing.T) {
	keyring.MockInit()
	var probes atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		probes.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"jsonrpc":"2.0","id":0,"result":{}}`)) // answers without a token
	}))
	t.Cleanup(upstream.Close)
	cfg, path := credentialConfig(t, upstream.URL+"/mcp")
	cfg.Server("work").APIKey = "X-Api-Key"
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	// Left from before it used a key, and since refused.
	left := vault.NewSession(&oauth2.Config{}, &oauth2.Token{AccessToken: "a", TokenType: "Bearer", Expiry: time.Now().Add(time.Hour)})
	left.ResourceOrigin, left.Refused = vault.Origin(upstream.URL+"/mcp"), &vault.Refusal{Cause: "refresh refused"}
	if err := store(path).Save(workSrvID, left); err != nil {
		t.Fatal(err)
	}
	s := New(path, cfg, nil)
	s.CheckUpstreams()
	settle(s)
	r := &recorder{t: t, h: s.Handler()}
	r.must("set_server", `{"name":"keyed","url":"`+upstream.URL+`/other","api_key":"Authorization"}`)
	settle(s)
	for _, name := range []string{"work", "keyed"} {
		got := r.server(name)
		if got.SignInState != StateNeedsAPIKey || got.SignedIn || got.Available || got.Checking || got.Unavailable != "" || got.SignInError != nil {
			t.Fatalf("%s without a key: %+v", name, got)
		}
	}
	r.must("set_server", `{"server":"work","api_key_value":"ak-1"}`)
	settle(s)
	if got := r.server("work"); got.SignInState != StateKeySet || got.SignedIn || got.Available {
		t.Fatalf("with a key: %+v", got)
	}
	if n := probes.Load(); n != 0 {
		t.Fatalf("the upstream was probed %d times", n)
	}
	r.must("set_server", `{"server":"keyed","api_key":""}`)
	settle(s)
	if got := r.server("keyed"); !got.Available || got.SignInMethod != MethodNone || probes.Load() == 0 {
		t.Fatalf("without api_key: %+v, %d probes", got, probes.Load())
	}
}

// An API key server whose old, refused sign-in file could not be deleted
// (its folder is read-only) still shows no OAuth error.
func TestAPIKeyServerHidesAnUndeletedSignIn(t *testing.T) {
	keyring.MockInit()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	t.Cleanup(upstream.Close)
	cfg, path := credentialConfig(t, upstream.URL+"/mcp")
	cfg.Server("work").APIKey = "X-Api-Key"
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	left := vault.NewSession(&oauth2.Config{}, &oauth2.Token{AccessToken: "a", TokenType: "Bearer", Expiry: time.Now().Add(time.Hour)})
	left.ResourceOrigin, left.Refused = vault.Origin(upstream.URL+"/mcp"), &vault.Refusal{Cause: "refresh refused"}
	if err := store(path).Save(workSrvID, left); err != nil {
		t.Fatal(err)
	}
	dir := config.Sessions(path)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o700) })
	s := New(path, cfg, nil)
	if saved, _ := store(path).Load(workSrvID); saved == nil {
		t.Fatal("setup: the file was deleted, so the read-only folder did not hold")
	}
	r := &recorder{t: t, h: s.Handler()}
	if got := r.server("work"); got.SignInError != nil {
		t.Fatalf("an api_key server shows an OAuth error: %+v", got.SignInError)
	}
}

// A refused secret names no next step that would fail too: a server
// without a URL takes no sign-in field, and a refused add leaves no server
// to edit, so its refusal says what goes in the same call.
func TestSecretRefusalsNameNoDeadEnd(t *testing.T) {
	keyring.MockInit()
	cfg, path := credentialConfig(t, challenging(t))
	r := &recorder{t: t, h: New(path, cfg, nil).Handler()}
	r.must("set_server", `{"name":"tool","command":"echo hi"}`)
	for _, tc := range []struct{ args, want string }{
		{`{"server":"tool","client_secret":"cs-1"}`, "tool: client_id, scopes, authorization_server and api_key need a url"},
		{`{"server":"tool","api_key_value":"ak-1"}`, "tool: client_id, scopes, authorization_server and api_key need a url"},
		{`{"name":"nope","url":"https://example.com/nope","client_secret":"cs-2"}`, "nope: client_secret needs client_id"},
		{`{"name":"nope","url":"https://example.com/nope","client_id":"app","api_key_value":"ak-2"}`, "nope: api_key_value needs api_key"},
	} {
		if _, err := r.call("set_server", tc.args); err == nil || err.Error() != tc.want {
			t.Errorf("%s: %v, want %q", tc.args, err, tc.want)
		}
	}
	r.leaks(path, "cs-1", "ak-1", "cs-2", "ak-2")
}

// A next step names the server as it is now: a sign-in that started
// before a rename and fails after it leaves no failure, whose detail would
// name the old name, as a restart would not show it (docs/sign-in.md).
func TestNextStepNamesTheServerAsItIsNow(t *testing.T) {
	keyring.MockInit()
	cfg, path := credentialConfig(t, challenging(t))
	s := New(path, cfg, nil)
	r := &recorder{t: t, h: s.Handler()}
	before := *s.config().Server("work")
	r.must("set_server", `{"server":"work","name":"renamed"}`)
	for _, failed := range []*auth.Error{
		{Cause: auth.NeedsClientID, Detail: "next: coatcheck server edit --server work --client-id ID"},
		{Cause: auth.NoSignInMetadata, Detail: "next: coatcheck server edit --server work --authorization-server URL"},
	} {
		s.fail(&before, failed) // the sign-in that started before the rename ends after it
		if got := r.server("renamed"); got.Next != "" || got.SignInError != nil {
			t.Errorf("%s: %+v %+v", failed.Cause, got.SignInView, got.SignInError)
		}
	}
}

// go-sdk quotes a value of the wrong type in its schema error (#44), so a
// secret of the wrong type is refused first, with a message that quotes
// nothing.
func TestSecretsOfTheWrongTypeAreNotQuoted(t *testing.T) {
	keyring.MockInit()
	cfg, path := credentialConfig(t, challenging(t))
	r := &recorder{t: t, h: New(path, cfg, nil).Handler()}
	for _, field := range []string{"client_secret", "api_key_value"} {
		for _, value := range []string{`["SECRET-IN-ARRAY"]`, `{"v":"SECRET-IN-OBJECT"}`, `42424242`, `true`} {
			for _, target := range []string{`"server":"work"`, `"name":"new","url":"https://example.com/new"`} {
				args := `{` + target + `,"` + field + `":` + value + `}`
				if _, err := r.call("set_server", args); err == nil || err.Error() != field+" must be a string" {
					t.Errorf("%s: %v", args, err)
				}
			}
		}
	}
	r.leaks(path, "SECRET-IN-ARRAY", "SECRET-IN-OBJECT", "42424242")
	// null is not a wrong type: it leaves the secret as it is.
	for _, field := range []string{"client_secret", "api_key_value"} {
		r.must("set_server", `{"server":"work","`+field+`":null}`)
	}
}
