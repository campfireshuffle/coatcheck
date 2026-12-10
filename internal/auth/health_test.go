package auth

import "testing"

// Only a refused refresh ends a sign-in, from any phase, and nothing leaves
// an ended one. Only a token that works makes it work again.
func TestOnlyTheTokenEndpointEndsASignIn(t *testing.T) {
	for from, moves := range transitions {
		if from == ended {
			if len(moves) > 0 {
				t.Errorf("an ended sign-in moves on %v", moves)
			}
			continue
		}
		if moves[refused] != ended {
			t.Errorf("phase %d does not end on a refused refresh", from)
		}
		for e, to := range moves {
			if to == ended && e != refused {
				t.Errorf("event %d ends a sign-in from phase %d", e, from)
			}
			if to == working && e != accepted && e != refreshed {
				t.Errorf("event %d makes phase %d work", e, from)
			}
		}
	}
}
