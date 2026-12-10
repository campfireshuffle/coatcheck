package auth

import "testing"

// Only a refused refresh ends a sign-in, from any phase, and nothing leaves
// an ended one. Only a token that works makes it work again. Only a 401
// opens a wait, from every phase, and only a renewed token the server
// takes resets it.
func TestTransitions(t *testing.T) {
	for from, moves := range transitions {
		if from == ended {
			if len(moves) > 0 {
				t.Errorf("an ended sign-in moves on %v", moves)
			}
			continue
		}
		if moves[refused].to != ended {
			t.Errorf("phase %d does not end on a refused refresh", from)
		}
		if moves[renewing].window != opens {
			t.Errorf("phase %d renews without a wait", from)
		}
		for e, step := range moves {
			if step.to == ended && e != refused {
				t.Errorf("event %d ends a sign-in from phase %d", e, from)
			}
			if step.to == working && from != working && e != accepted && e != refreshed {
				t.Errorf("event %d makes phase %d work", e, from)
			}
			if (step.window == opens) != (e == renewing) {
				t.Errorf("event %d from phase %d: window %d", e, from, step.window)
			}
			if step.window == resets && (from != unproven || e != accepted) {
				t.Errorf("event %d from phase %d resets the wait", e, from)
			}
		}
	}
}
