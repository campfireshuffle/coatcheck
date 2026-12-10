package auth

import "time"

// phase is where a sign-in stands. Only the token endpoint ends a sign-in:
// by refusing its refresh token, or when the token expires with none.
// Whatever the upstream answers, a sign-in that holds a refresh token stays.
type phase int

const (
	working    phase = iota // the token works, as far as CoatCheck knows
	unproven                // renewed after a 401; the upstream has not taken it yet
	backingOff              // a renewal did not help; the next one waits
	ended                   // a sign-in is needed
)

// event is what happened to a sign-in's current token.
type event int

const (
	refreshed  event = iota // the token endpoint issued a token for one that expired
	renewed                 // the token endpoint issued a token for one the upstream rejected
	unanswered              // the token endpoint failed to answer a refresh
	refused                 // the token endpoint refused the refresh token, or there is none
	accepted                // the upstream took the token
	rejected                // the upstream rejected a token that renewing did not or cannot help
)

// transitions is every way a phase changes. An event a phase does not list
// leaves it as it is.
var transitions = map[phase]map[event]phase{
	working:    {refreshed: working, renewed: unproven, unanswered: backingOff, refused: ended, rejected: backingOff},
	unproven:   {refreshed: working, unanswered: backingOff, refused: ended, accepted: working, rejected: backingOff},
	backingOff: {refreshed: working, renewed: unproven, unanswered: backingOff, refused: ended, accepted: working},
	ended:      {},
}

// health is a sign-in's phase and, while backing off or ended, why.
type health struct {
	phase phase
	why   *Error
}

// signedIn reports whether status shows the sign-in as working.
func (h health) signedIn() bool { return h.phase == working || h.phase == unproven }

// firstWait and lastWait bound the wait between renewals that do not help.
var firstWait, lastWait = 30 * time.Second, 30 * time.Minute

var rejectedRenewed = &Error{Cause: "server rejected a renewed token"}

// on moves the sign-in on e. Each wait to renew doubles the last, until a
// token works. An ended sign-in is saved as ended, so a restart keeps it;
// nothing else is saved. The caller holds s.mu.
func (s *savingSource) on(e event, why *Error) {
	next, ok := transitions[s.health.phase][e]
	if !ok {
		return
	}
	switch next {
	case working:
		why, s.wait = nil, 0
	case unproven:
		why = nil
	case backingOff:
		s.wait = min(max(2*s.wait, firstWait), lastWait)
		s.retryAt = time.Now().Add(s.wait)
	case ended:
		s.saveEnded(why)
	}
	s.health = health{next, why}
	s.working.Store(next == working)
	m, a := s.manager, s.account
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.accounts[s.id] == a && a.gen == s.gen {
		a.health = s.health
	}
}
