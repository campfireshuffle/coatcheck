package proxy_test

import (
	"net/http"
	"testing"
	"time"

	"golang.org/x/oauth2"

	"github.com/campfireshuffle/coatcheck/internal/auth"
)

// A 403 insufficient_scope to a signed-in call reaches the harness without
// the upstream's challenge, which would lead it to sign in around
// CoatCheck, and the sign-in says it needs more access: CoatCheck's own
// sign-in steps up, also when the 403 answers a token just renewed after
// a 401. Any other challenge, or insufficient_scope with another status,
// is kept from the harness too, and asks for nothing.
func TestInsufficientScopeStepsUp(t *testing.T) {
	const insufficient = `Bearer error="insufficient_scope", scope="more", resource_metadata="https://elsewhere.example/.well-known/oauth-protected-resource"`
	for _, tc := range []struct {
		name, challenge string
		status          int
		token           string // "revoked" is renewed after a 401
		stepUp          bool
	}{
		{"insufficient_scope", insufficient, 403, "good", true},
		{"insufficient_scope to a renewed token", insufficient, 403, "revoked", true},
		{"another error", `Bearer error="invalid_request", resource_metadata="https://elsewhere.example/.well-known/oauth-protected-resource"`, 403, "good", false},
		{"another status", insufficient, 400, "good", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newProvider(t, 3600, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("WWW-Authenticate", tc.challenge)
				w.WriteHeader(tc.status)
				w.Write([]byte(`{"error":"forbidden"}`))
			})
			p.valid["good"] = true
			s := signIn(t, p, &oauth2.Token{AccessToken: tc.token, RefreshToken: "refresh-0", TokenType: "Bearer", Expiry: time.Now().Add(time.Hour)})
			w := s.call(`{}`, "")
			if w.Code != tc.status || w.Header().Get("WWW-Authenticate") != "" || w.Body.String() != `{"error":"forbidden"}` {
				t.Fatalf("call = %d, challenge %q, body %q", w.Code, w.Header().Get("WWW-Authenticate"), w.Body)
			}
			signedIn, why, err := s.auth.State(s.id)
			if !signedIn || err != nil || (why != nil && why.Cause == auth.NeedsMoreAccess) != tc.stepUp {
				t.Fatalf("State = %v %#v %v, want step-up %v", signedIn, why, err, tc.stepUp)
			}
			if n, want := p.refreshed(), map[string]int{"good": 0, "revoked": 1}[tc.token]; n != want {
				t.Fatalf("%d refreshes, want %d", n, want)
			}
		})
	}
}
