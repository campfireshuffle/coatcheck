package auth

import (
	"context"
	"errors"
	"net"

	"golang.org/x/oauth2"
)

// ErrNoAuthNeeded means the upstream server answered without asking for a token.
var ErrNoAuthNeeded = errors.New("server does not require sign-in")

var ErrSignedOut = errors.New("sign-in needed")

// ErrSignInOffered means the upstream server answered without asking for a
// token, but publishes protected resource metadata (RFC 9728): it is ready,
// and offers a sign-in.
var ErrSignInOffered = errors.New("sign-in offered")

var errServerChanged = errors.New("server changed during sign-in")

// Ended is ErrSignedOut for a sign-in that ended, with why.
type Ended struct{ Why *Error }

func (e *Ended) Error() string        { return "sign-in needed: " + e.Why.Cause }
func (e *Ended) Is(target error) bool { return target == ErrSignedOut }

// Error says why an upstream or a sign-in failed. Cause is one plain line to
// show. Detail is safe to show: it never holds a body, a query or a token.
type Error struct {
	Cause  string `json:"cause"`
	Detail string `json:"detail,omitempty"`
}

func (e *Error) Error() string { return e.Cause }

// Line is the cause and its detail, as one line.
func (e *Error) Line() string {
	if e.Detail == "" {
		return e.Cause
	}
	return e.Cause + ": " + e.Detail
}

// The causes of a sign-in that needs a field of the server's config first,
// which status names.
const (
	// NeedsClientID is a sign-in that no registration method the spec names
	// can start: no client_id in the config, and an authorization server that
	// takes neither a client metadata document nor a registration.
	NeedsClientID = "server needs a client ID"
	// NoSignInMetadata is a server that publishes no protected resource
	// metadata, with no authorization_server configured: the spec's other
	// choice is to abort.
	NoSignInMetadata = "publishes no sign-in metadata"
)

// needs is cause, with the edit of client's server that sets flag as its next step.
func needs(cause string, client Client, flag string) *Error {
	return &Error{Cause: cause, Detail: "next: coatcheck server edit --server " + client.Server + " " + flag}
}

// failure says why a request failed, from the error's type. last is the
// last request and its answer, for errors the SDK reports only as text.
func failure(err error, last string) error {
	var known *Error
	var op *net.OpError
	var rejected *oauth2.RetrieveError
	var network net.Error
	detail := last
	if errors.As(err, &op) {
		detail = op.Error()
	}
	switch {
	case errors.As(err, &known):
		return known
	case errors.Is(err, errServerChanged):
		return errServerChanged
	case errors.Is(err, context.Canceled):
		return &Error{Cause: "canceled"}
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &network) && network.Timeout():
		return &Error{Cause: "timed out", Detail: detail}
	case errors.As(err, &rejected):
		return &Error{Cause: "token request refused", Detail: rejected.ErrorCode}
	case op != nil:
		return &Error{Cause: "server unreachable", Detail: detail}
	}
	return &Error{Cause: "authorization failed", Detail: detail}
}
