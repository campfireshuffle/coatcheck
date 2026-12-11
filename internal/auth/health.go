package auth

import "time"

// phase is where a sign-in stands. Only the token endpoint ends a sign-in:
// by refusing its refresh token, or when the token expires with none.
// Whatever the upstream answers, a sign-in that holds a refresh token stays.
type phase int

const (
	working    phase = iota // the token works, as far as CoatCheck knows
	unproven                // renewed after a 401; the upstream has not taken it yet
	backingOff              // a renewal did not help
	ended                   // a sign-in is needed
)

// event is what happened to a sign-in's current token.
type event int

const (
	refreshed  event = iota // the token endpoint issued a token for one that expired
	renewing                // a 401 asks the token endpoint for a new token
	renewed                 // the token endpoint issued a token for one the upstream rejected
	unanswered              // the token endpoint failed to answer a refresh
	refused                 // the token endpoint refused the refresh token, or there is none
	accepted                // the upstream took the token
	rejected                // the upstream rejected a token that renewing did not or cannot help
)

// window is what a step does to the wait before a 401 may renew again.
type window int

const (
	same   window = iota
	opens         // no 401 renews until the wait, doubled, is over
	resets        // the renewal helped: the next wait is the first
)

type step struct {
	to     phase
	window window
}

// transitions is every way a sign-in moves. An event a phase does not list
// leaves it as it is. A 401 renews at most once per wait, whatever other
// calls answer meanwhile: only a renewed token the upstream takes resets
// the wait, and only once it is over.
var transitions = map[phase]map[event]step{
	working: {
		refreshed: {working, same}, renewing: {working, opens}, renewed: {unproven, same},
		unanswered: {backingOff, same}, refused: {ended, same}, rejected: {backingOff, same},
	},
	unproven: {
		refreshed: {working, same}, renewing: {unproven, opens}, renewed: {unproven, same},
		unanswered: {backingOff, same}, refused: {ended, same}, accepted: {working, resets}, rejected: {backingOff, same},
	},
	backingOff: {
		refreshed: {working, same}, renewing: {backingOff, opens}, renewed: {unproven, same},
		unanswered: {backingOff, same}, refused: {ended, same}, accepted: {working, same},
	},
	ended: {},
}

// health is a sign-in's phase and, while backing off or ended, why.
type health struct {
	phase phase
	why   *Error
}

// shown is how status shows the sign-in: signed in until it ends, and
// while backing off, renewing and why.
func (h health) shown() (signedIn bool, why *Error) {
	switch {
	case h.phase == ended:
		return false, h.why
	case h.phase == backingOff && h.why != nil:
		return true, &Error{Cause: "renewing", Detail: h.why.Line()}
	case h.phase == backingOff:
		return true, &Error{Cause: "renewing"}
	}
	return true, nil
}

// firstWait and lastWait bound the wait between renewals.
var firstWait, lastWait = 30 * time.Second, 30 * time.Minute

var (
	rejectedRenewed = &Error{Cause: "server rejected a renewed token"}
	rejectedLast    = &Error{Cause: "server rejected the token", Detail: "no refresh token"}
)

// on moves the sign-in on e. An ended sign-in is saved as ended, so a
// restart keeps it; nothing else is saved. The caller holds s.mu.
func (s *savingSource) on(e event, why *Error) {
	step, ok := transitions[s.health.phase][e]
	if !ok {
		return
	}
	switch step.window {
	case opens:
		s.wait = min(max(2*s.wait, firstWait), lastWait)
		s.retryAt = time.Now().Add(s.wait)
	case resets:
		s.wait = 0
	}
	switch {
	case step.to == working || step.to == unproven:
		why = nil
	case step.to == s.health.phase && why == nil:
		why = s.health.why
	case step.to == ended:
		s.saveEnded(why)
	}
	s.health = health{step.to, why}
	s.working.Store(step.to == working)
	m, a := s.manager, s.account
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.accounts[s.id] == a && a.gen == s.gen {
		a.health = s.health
	}
}
