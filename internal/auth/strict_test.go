package auth

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
)

// A refresh names the resource the authorization and the code exchange named,
// here the origin, not the server's URL. A sign-in is saved only once it
// succeeds: the SDK's own read of the new token never refreshes it.
func TestRefreshNamesTheGrantedResource(t *testing.T) {
	p := newProvider(t, &provider{dcr: true, atRoot: true, expiresIn: 1}) // inside oauth2's expiry margin: every Token refreshes
	m, err := p.signIn(t, Client{}, "")
	if err != nil {
		t.Fatal(err)
	}
	if signedIn, _, _ := m.State(serverID); !signedIn || len(p.sent) != 1 {
		t.Fatalf("signed in %v after %q, want one code exchange only", signedIn, p.sent)
	}
	src, _ := m.TokenSource(context.Background(), serverID, p.URL+"/mcp")
	for range 2 {
		if _, err := src.Token(); err != nil {
			t.Fatalf("refresh: %v (sent %q)", err, p.sent)
		}
	}
	want := []string{"authorization_code " + p.URL, "refresh_token " + p.URL, "refresh_token " + p.URL}
	if p.authorize.Get("resource") != p.URL || !slices.Equal(p.sent, want) {
		t.Fatalf("authorized %q, sent %q, want %q", p.authorize.Get("resource"), p.sent, want)
	}
}

func TestMatchingUnadvertisedIssuer(t *testing.T) {
	p := newProvider(t, &provider{dcr: true})
	p.iss = p.URL
	if _, err := p.signIn(t, Client{}, ""); err != nil {
		t.Fatal(err)
	}
}

// What the SDK refuses without a request is named as such, never as a
// discovery request it recovered from: here the path-aware metadata's 404.
func TestRefusalsAreNamed(t *testing.T) {
	for name, tc := range map[string]struct {
		p      *provider
		detail string
	}{
		"issuer":            {&provider{iss: "https://different.example"}, "issuer (iss) not accepted"},
		"advertised issuer": {&provider{issParam: true}, "issuer (iss) not accepted"},
		"pkce":              {&provider{pkce: "plain"}, "/.well-known/oauth-authorization-server: answer refused"},
	} {
		t.Run(name, func(t *testing.T) {
			tc.p.dcr, tc.p.atRoot = true, true
			p := newProvider(t, tc.p)
			m, err := p.signIn(t, Client{}, "")
			if got := (*Error)(nil); !errors.As(err, &got) || !strings.HasSuffix(got.Detail, tc.detail) {
				t.Fatalf("Login = %#v, want a detail ending %q", err, tc.detail)
			}
			if signedIn, _, _ := m.State(serverID); signedIn {
				t.Fatal("signed in after a failed sign-in")
			}
		})
	}
}

// A refresh the authorization server refuses needs a sign-in, says why, keeps
// the file, and is not sent again. The server's own text is not logged.
func TestRefusedRefreshNeedsSignIn(t *testing.T) {
	var logged bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	p := newProvider(t, &provider{dcr: true, expiresIn: 1, refuseRefresh: "invalid_target"})
	m, err := p.signIn(t, Client{}, "")
	if err != nil {
		t.Fatal(err)
	}
	src, _ := m.TokenSource(context.Background(), serverID, p.URL+"/mcp")
	for range 3 {
		if _, err := src.Token(); !errors.Is(err, ErrSignedOut) {
			t.Fatalf("Token = %v, want a sign-in needed", err)
		}
	}
	if len(p.sent) != 2 {
		t.Fatalf("token endpoint got %q, want one refresh", p.sent)
	}
	signedIn, refused, err := m.State(serverID)
	if signedIn || err != nil || refused == nil || refused.Detail != "invalid_target" {
		t.Fatalf("State = %v %#v %v", signedIn, refused, err)
	}
	if again, err := m.TokenSource(context.Background(), serverID, p.URL+"/mcp"); again != nil || !errors.Is(err, ErrSignedOut) {
		t.Fatalf("TokenSource after refusal = %v %v", again, err)
	}
	if saved, _ := m.store.Load(serverID); saved == nil {
		t.Fatal("the refused sign-in's file is gone")
	}
	if strings.Contains(logged.String(), "private-provider-secret") {
		t.Fatalf("log: %s", logged.String())
	}
	if err := p.login(t, m, Client{}); err != nil {
		t.Fatal(err)
	}
	if signedIn, refused, _ := m.State(serverID); !signedIn || refused != nil {
		t.Fatalf("after a new sign-in: %v %#v", signedIn, refused)
	}
}
