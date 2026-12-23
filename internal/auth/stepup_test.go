package auth

import (
	"context"
	"net/http/httptest"
	"net/url"
	"testing"
)

// insufficient is an upstream's 403 to a call that needs scope.
func insufficient(scope string) []string {
	return []string{`Bearer error="insufficient_scope", scope="` + scope + `", resource_metadata="https://elsewhere.example/.well-known/oauth-protected-resource"`}
}

// deny gives m the server's 403 to a call with the sign-in's token now.
func deny(m *Manager, serverURL string, challenges []string) {
	src, _ := m.TokenSource(context.Background(), serverID, serverURL)
	m.StepUp(serverID, src, challenges)
}

// A signed-in call refused with 403 insufficient_scope asks for a step-up
// (MCP 2025-11-25, "Step-Up Authorization Flow"): the sign-in still works
// and says it needs more access, and the next sign-in asks for the
// challenge's scopes with the configured ones, or else the ones it asked
// for before. That sign-in ends the step-up.
func TestRuntimeStepUp(t *testing.T) {
	for _, tc := range []struct {
		name          string
		provider      *provider
		client        Client
		first, second string
	}{
		{"granted", &provider{challengeScope: "a"}, Client{}, "a", "a b"},
		{"granted from the resource", &provider{resourceScopes: []string{"r"}}, Client{}, "r", "b r"},
		{"configured", &provider{challengeScope: "a"}, Client{Scopes: []string{"mine"}}, "mine", "b mine"},
		{"configured offline_access", &provider{challengeScope: "a"}, Client{Scopes: []string{"offline_access"}}, "offline_access", "b offline_access"},
		{"granted with refresh", &provider{challengeScope: "a", serverScopes: []string{"offline_access"}}, Client{}, "a offline_access", "a b offline_access"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.provider.dcr = true
			p := newProvider(t, tc.provider)
			m, err := p.signIn(t, tc.client, "")
			if err != nil {
				t.Fatal(err)
			}
			if got := scopeSet(p.authorize); got != tc.first {
				t.Fatalf("first sign-in asked for %q, want %q", got, tc.first)
			}
			deny(m, p.URL+"/mcp", insufficient("b"))
			signedIn, why, _ := m.State(serverID)
			if !signedIn || why == nil || why.Cause != NeedsMoreAccess {
				t.Fatalf("State = %v %#v, want signed in and %q", signedIn, why, NeedsMoreAccess)
			}
			if err := p.login(t, m, tc.client); err != nil {
				t.Fatal(err)
			}
			if got := scopeSet(p.authorize); got != tc.second {
				t.Fatalf("step-up asked for %q, want %q", got, tc.second)
			}
			if signedIn, why, _ := m.State(serverID); !signedIn || why != nil {
				t.Fatalf("State after the step-up = %v %#v", signedIn, why)
			}
			if err := p.login(t, m, tc.client); err != nil || scopeSet(p.authorize) != tc.first {
				t.Fatalf("sign-in after the step-up = %v, asked for %q, want %q", err, scopeSet(p.authorize), tc.first)
			}
		})
	}
}

// Only a Bearer insufficient_scope challenge to a call with the current
// sign-in's token asks for a step-up: not one to a sign-in replaced since,
// nor one to a signed-out server.
func TestStepUpNeedsInsufficientScope(t *testing.T) {
	p := newProvider(t, &provider{dcr: true, challengeScope: "a"})
	m, err := p.signIn(t, Client{}, "")
	if err != nil {
		t.Fatal(err)
	}
	before, _ := m.TokenSource(context.Background(), serverID, p.URL+"/mcp")
	if err := p.login(t, m, Client{}); err != nil {
		t.Fatal(err)
	}
	for name, call := range map[string]func(){
		"another error":    func() { deny(m, p.URL+"/mcp", []string{`Bearer error="invalid_token", scope="b"`}) },
		"no challenge":     func() { deny(m, p.URL+"/mcp", nil) },
		"another scheme":   func() { deny(m, p.URL+"/mcp", []string{`DPoP error="insufficient_scope", scope="b"`}) },
		"a replaced token": func() { m.StepUp(serverID, before, insufficient("b")) },
		"another server":   func() { m.StepUp("another", before, insufficient("b")) },
		"no sign-in":       func() { m.StepUp(serverID, nil, insufficient("b")) },
	} {
		call()
		if signedIn, why, _ := m.State(serverID); !signedIn || why != nil {
			t.Fatalf("%s: State = %v %#v, want no step-up", name, signedIn, why)
		}
	}
	m.SignOut(serverID)
	deny(m, p.URL+"/mcp", insufficient("b"))
	if err := p.login(t, m, Client{}); err != nil || scopeSet(p.authorize) != "a" {
		t.Fatalf("signed out: Login = %v, asked for %q, want a", err, scopeSet(p.authorize))
	}
}

// A step-up lasts until a sign-in succeeds: one the user refuses keeps
// it. It is dropped with the server's sign-in state when the server is
// removed or moves to another origin.
func TestStepUpLifetime(t *testing.T) {
	p := newProvider(t, &provider{dcr: true, challengeScope: "a"})
	m, err := p.signIn(t, Client{}, "")
	if err != nil {
		t.Fatal(err)
	}
	for name, targets := range map[string]map[string]string{
		"removed": {},
		"moved":   {serverID: "https://elsewhere.example/mcp"},
	} {
		deny(m, p.URL+"/mcp", insufficient("b"))
		m.Configure(targets)
		m.Configure(map[string]string{serverID: p.URL + "/mcp"})
		if err := p.login(t, m, Client{}); err != nil || scopeSet(p.authorize) != "a" {
			t.Fatalf("%s: Login = %v, asked for %q, want a", name, err, scopeSet(p.authorize))
		}
	}
	deny(m, p.URL+"/mcp", insufficient("b"))
	m.open = func(ctx context.Context, link string) error {
		u, _ := url.Parse(link)
		q := url.Values{"error": {"access_denied"}, "state": {u.Query().Get("state")}}
		m.Callback(httptest.NewRecorder(), httptest.NewRequest("GET", m.redirectURL+"?"+q.Encode(), nil))
		return nil
	}
	if err := m.Login(context.Background(), serverID, p.URL+"/mcp", Client{}); err == nil {
		t.Fatal("refused sign-in succeeded")
	}
	if signedIn, why, _ := m.State(serverID); !signedIn || why == nil || why.Cause != NeedsMoreAccess {
		t.Fatalf("State after a refused sign-in = %v %#v", signedIn, why)
	}
	if err := p.login(t, m, Client{}); err != nil || scopeSet(p.authorize) != "a b" {
		t.Fatalf("Login = %v, asked for %q, want a b", err, scopeSet(p.authorize))
	}
}

// Step-ups add up: each asks for what the sign-in it adds to asked for,
// which may itself be a step-up's, and every challenge's scopes recorded
// since, not only the last one's.
func TestStepUpsAddUp(t *testing.T) {
	p := newProvider(t, &provider{dcr: true, challengeScope: "a"})
	m, err := p.signIn(t, Client{}, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		scopes []string
		want   string
	}{{[]string{"b"}, "a b"}, {[]string{"c"}, "a b c"}, {[]string{"d", "e"}, "a b c d e"}} {
		for _, scope := range step.scopes {
			deny(m, p.URL+"/mcp", insufficient(scope))
		}
		if err := p.login(t, m, Client{}); err != nil || scopeSet(p.authorize) != step.want {
			t.Fatalf("step-up for %v: Login = %v, asked for %q, want %q", step.scopes, err, scopeSet(p.authorize), step.want)
		}
	}
}

// An insufficient_scope challenge that names no scope still asks for a
// step-up: status says the sign-in needs more access, and the next
// sign-in asks again for what this one did.
func TestStepUpWithoutScope(t *testing.T) {
	p := newProvider(t, &provider{dcr: true, challengeScope: "a"})
	m, err := p.signIn(t, Client{}, "")
	if err != nil {
		t.Fatal(err)
	}
	deny(m, p.URL+"/mcp", []string{`Bearer error="insufficient_scope"`})
	if signedIn, why, _ := m.State(serverID); !signedIn || why == nil || why.Line() != NeedsMoreAccess+": sign in again" {
		t.Fatalf("State = %v %#v, want %q", signedIn, why, NeedsMoreAccess+": sign in again")
	}
	if err := p.login(t, m, Client{}); err != nil || scopeSet(p.authorize) != "a" {
		t.Fatalf("Login = %v, asked for %q, want a", err, scopeSet(p.authorize))
	}
	if signedIn, why, _ := m.State(serverID); !signedIn || why != nil {
		t.Fatalf("State after the step-up = %v %#v", signedIn, why)
	}
}

// A step-up adds to the scopes configured now, never to the ones the
// current sign-in asked for when the config named others: configured
// scopes are never replaced.
func TestStepUpAddsToTheConfiguredScopes(t *testing.T) {
	p := newProvider(t, &provider{dcr: true, challengeScope: "a"})
	m, err := p.signIn(t, Client{Scopes: []string{"old"}}, "")
	if err != nil {
		t.Fatal(err)
	}
	deny(m, p.URL+"/mcp", insufficient("b"))
	if err := p.login(t, m, Client{Scopes: []string{"new"}}); err != nil || scopeSet(p.authorize) != "b new" {
		t.Fatalf("Login = %v, asked for %q, want b new", err, scopeSet(p.authorize))
	}
}

// A sign-in whose own initialize gets 403 insufficient_scope asks for that
// challenge's scopes with the ones recorded at runtime, not instead of them.
func TestStepUpKeepsRecordedScopesOnAForbiddenProbe(t *testing.T) {
	p := newProvider(t, &provider{dcr: true, stepUp: "c"})
	m, err := p.signIn(t, Client{}, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := scopeSet(p.authorize); got != "c" {
		t.Fatalf("first sign-in asked for %q, want c", got)
	}
	deny(m, p.URL+"/mcp", insufficient("b"))
	if err := p.login(t, m, Client{}); err != nil || scopeSet(p.authorize) != "b c" {
		t.Fatalf("Login = %v, asked for %q, want b c", err, scopeSet(p.authorize))
	}
}

// Status says what a step-up needs, scopes included, and yields to states
// that say more: a renewal backing off, or a sign-in that could not be
// saved.
func TestStepUpYieldsToOtherStates(t *testing.T) {
	p := newProvider(t, &provider{dcr: true, challengeScope: "a"})
	m, err := p.signIn(t, Client{}, "")
	if err != nil {
		t.Fatal(err)
	}
	deny(m, p.URL+"/mcp", insufficient("b c"))
	if signedIn, why, _ := m.State(serverID); !signedIn || why == nil || why.Line() != NeedsMoreAccess+": sign in again for scope b c" {
		t.Fatalf("State = %v %#v, want %q", signedIn, why, NeedsMoreAccess+": sign in again for scope b c")
	}
	a := m.accounts[serverID]
	m.mu.Lock()
	a.health = health{phase: backingOff}
	m.mu.Unlock()
	if signedIn, why, _ := m.State(serverID); !signedIn || why == nil || why.Cause != "renewing" {
		t.Fatalf("backing off: State = %v %#v, want renewing", signedIn, why)
	}
	m.mu.Lock()
	a.health, a.unsaved = health{}, true
	m.mu.Unlock()
	if signedIn, why, _ := m.State(serverID); !signedIn || why == nil || why.Cause != "could not save the sign-in" {
		t.Fatalf("unsaved: State = %v %#v, want could not save the sign-in", signedIn, why)
	}
}
