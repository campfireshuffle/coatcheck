package authcheck

import (
	"os"
	"strings"
	"testing"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/server"
)

// After a live sign-in, status names the method it used: CoatCheck's client
// ID metadata document, a registered client, or the client set through
// set_server with its write-only secret, which no answer shows.
func TestStatusNamesTheMethodUsed(t *testing.T) {
	p := &provider{cimd: true}
	r, _, _ := daemonAs(t, config.DefaultListen, p, nil)
	r.signIn(p)
	if got := r.status(); got.SignInState != server.StateSignedIn || got.SignInMethod != server.MethodDocument {
		t.Fatalf("document: %+v", got.SignInView)
	}

	p = &provider{dcr: true}
	r, _, _ = daemon(t, p, nil)
	if got := r.status(); got.SignInState != server.StateSignedOut || got.SignInMethod != "" {
		t.Fatalf("before sign-in: %+v", got.SignInView)
	}
	r.signIn(p)
	if got := r.status(); got.SignInState != server.StateSignedIn || got.SignInMethod != server.MethodRegistered {
		t.Fatalf("registered: %+v", got.SignInView)
	}

	p = &provider{client: "pre-client", secret: "pre-secret-through-the-tool"}
	r, cfg, path := daemon(t, p, nil)
	var answers []string
	call := func(name, args string) {
		t.Helper()
		status, body := r.tool(name, args)
		answers = append(answers, body)
		if status != 200 {
			t.Fatalf("%s: %s", name, body)
		}
	}
	call("set_server", `{"server":"methods","client_id":"`+p.client+`","client_secret":"`+p.secret+`"}`)
	if q := r.signIn(p); q.Get("client_id") != p.client {
		t.Fatalf("authorized as %q", q.Get("client_id"))
	}
	r.calls(cfg, p)
	got := r.status()
	if got.SignInMethod != server.MethodPreregistered || !got.ClientSecretSet || got.ClientID != p.client {
		t.Fatalf("pre-registered: %+v", got.SignInView)
	}
	call("status", `{}`)
	call("duplicate_server", `{"server":"methods"}`)
	call("sign_out", `{"server":"methods"}`)
	call("status", `{}`)
	raw, _ := os.ReadFile(path)
	for _, answer := range append(answers, string(raw)) {
		if strings.Contains(answer, p.secret) {
			t.Fatalf("the client secret shows in %s", answer)
		}
	}
}

// What a live sign-in needs shows as the state with the command that gives
// it; giving it clears the state, and the sign-in then works.
func TestStatusNamesWhatASignInNeeds(t *testing.T) {
	p := &provider{dcr: true, noMetadata: true}
	r, cfg, _ := daemon(t, p, nil)
	r.tool("sign_in", `{"server":"methods"}`)
	if got := r.status(); got.SignInState != server.StateNeedsMetadata || got.Next != "coatcheck server edit --server methods --authorization-server URL" {
		t.Fatalf("no metadata: %+v", got.SignInView)
	}
	issuer := strings.TrimSuffix(cfg.Server("methods").URL, "/mcp")
	if status, body := r.tool("set_server", `{"server":"methods","authorization_server":"`+issuer+`"}`); status != 200 {
		t.Fatal(body)
	}
	if got := r.status(); got.SignInState != server.StateSignedOut || got.Next != "" || got.Note != "" {
		t.Fatalf("with authorization_server: %+v", got.SignInView)
	}
	r.signIn(p)
	if got := r.status(); got.SignInState != server.StateSignedIn || got.Note != "" {
		t.Fatalf("signed in: %+v", got.SignInView)
	}

	p = &provider{client: "pre-client"}
	r, _, _ = daemon(t, p, nil)
	r.tool("sign_in", `{"server":"methods"}`)
	if got := r.status(); got.SignInState != server.StateNeedsClientID || got.Next != "coatcheck server edit --server methods --client-id ID" {
		t.Fatalf("no registration: %+v", got.SignInView)
	}
	if status, body := r.tool("set_server", `{"server":"methods","client_id":"pre-client"}`); status != 200 {
		t.Fatal(body)
	}
	if got := r.status(); got.SignInState != server.StateSignedOut || got.SignInMethod != server.MethodPreregistered {
		t.Fatalf("with client_id: %+v", got.SignInView)
	}
}

// A configured authorization server that the sign-in did not use, because
// the server publishes its own metadata, shows as a note.
func TestUnusedAuthorizationServerIsNoted(t *testing.T) {
	p := &provider{dcr: true}
	r, _, _ := daemon(t, p, func(_ string, s *config.Server) {
		s.AuthorizationServer = "https://unused.example.com"
	})
	if got := r.status(); got.Note != "" {
		t.Fatalf("before a sign-in: %+v", got.SignInView)
	}
	r.signIn(p)
	if got := r.status(); got.SignInMethod != server.MethodRegistered || !strings.Contains(got.Note, "authorization_server is not used") {
		t.Fatalf("status: %+v", got.SignInView)
	}
	if status, body := r.tool("set_server", `{"server":"methods","authorization_server":""}`); status != 200 {
		t.Fatal(body)
	}
	if got := r.status(); got.Note != "" {
		t.Fatalf("after clearing it: %+v", got.SignInView)
	}
}
