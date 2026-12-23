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
// sign-in steps up. Any other challenge is kept from the harness too, and
// asks for nothing.
func TestInsufficientScopeStepsUp(t *testing.T) {
	for _, tc := range []struct {
		name, challenge string
		stepUp          bool
	}{
		{"insufficient_scope", `Bearer error="insufficient_scope", scope="more", resource_metadata="https://elsewhere.example/.well-known/oauth-protected-resource"`, true},
		{"another error", `Bearer error="invalid_request", resource_metadata="https://elsewhere.example/.well-known/oauth-protected-resource"`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newProvider(t, 3600, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("WWW-Authenticate", tc.challenge)
				w.WriteHeader(403)
				w.Write([]byte(`{"error":"forbidden"}`))
			})
			p.valid["good"] = true
			s := signIn(t, p, &oauth2.Token{AccessToken: "good", RefreshToken: "refresh-0", TokenType: "Bearer", Expiry: time.Now().Add(time.Hour)})
			w := s.call(`{}`, "")
			if w.Code != 403 || w.Header().Get("WWW-Authenticate") != "" || w.Body.String() != `{"error":"forbidden"}` {
				t.Fatalf("call = %d, challenge %q, body %q", w.Code, w.Header().Get("WWW-Authenticate"), w.Body)
			}
			signedIn, why, err := s.auth.State(s.id)
			if !signedIn || err != nil || (why != nil && why.Cause == auth.NeedsMoreAccess) != tc.stepUp {
				t.Fatalf("State = %v %#v %v, want step-up %v", signedIn, why, err, tc.stepUp)
			}
			if n := p.refreshed(); n != 0 {
				t.Fatalf("%d refreshes, want none", n)
			}
		})
	}
}
