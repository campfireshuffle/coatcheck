package auth

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"

	"github.com/campfireshuffle/coatcheck/internal/vault"
)

// Source is one sign-in: it hands out its access token, refreshing it when
// it expires or the server rejects it, and saves every token it gets.
//
// A sign-in ends, for good, only when the token endpoint refuses its refresh
// token, or its token expires with none: its session then says why it was
// refused, in the file too, so a restart keeps it. Whatever the upstream
// answers, a sign-in that holds a refresh token stays: a token that does not
// work, or a refresh that got no answer, is trouble until a token works.
type Source struct {
	manager *Manager
	id      string
	account *account

	// mu is held for a whole refresh and its save, so calls that need one
	// share it. The next four change only under both mu and manager.mu, so
	// either is enough to read them; the last two are mu's alone.
	mu      sync.Mutex
	session *vault.Session // with the newest token; replaced, never changed
	unsaved bool           // the session is not in the file yet
	trouble *Error         // why the token does not work, or could not be refreshed
	// unproven says the token was renewed after a 401, and the server has
	// not taken it yet.
	unproven bool
	// A 401 renews at most once per wait, whatever other calls answer
	// meanwhile: not before retryAt. The wait doubles until the server takes
	// a renewed token.
	retryAt time.Time
	wait    time.Duration
}

// ErrRenewLater is Renew's answer while renewals are backed off.
var ErrRenewLater = errors.New("renewal backed off")

var errClosing = errors.New("coatcheck is stopping")

// firstWait and lastWait bound the wait between renewals.
const firstWait, lastWait = 30 * time.Second, 30 * time.Minute

var (
	noRefreshToken  = &Error{Cause: "sign-in expired", Detail: "no refresh token"}
	rejectedRenewed = &Error{Cause: "server rejected a renewed token"}
	rejectedLast    = &Error{Cause: "server rejected the token", Detail: "no refresh token"}
)

// set makes a change to s's state. The caller holds s.mu.
func (s *Source) set(change func()) {
	s.manager.mu.Lock()
	defer s.manager.mu.Unlock()
	change()
}

// Token returns the access token, refreshed if it expired. One that could
// not be saved is saved again.
func (s *Source) Token() (*oauth2.Token, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.token()
}

func (s *Source) token() (*oauth2.Token, error) {
	switch {
	case s.session.Refused != nil:
		return nil, &Ended{(*Error)(s.session.Refused)}
	case !s.session.Token.Valid():
		return s.refresh(false)
	case s.unsaved:
		s.save()
	}
	return s.session.Token, nil
}

// Renew refreshes stale, a token the server rejected before it expired.
// Calls for the same stale token refresh once, and a 401 renews at most
// once per wait. ErrRenewLater means the server's answer stands.
func (s *Source) Renew(stale *oauth2.Token) (*oauth2.Token, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tok, err := s.token()
	switch {
	case err != nil || tok.AccessToken != stale.AccessToken:
		return tok, err // refreshed since, or ended
	case time.Now().Before(s.retryAt):
		return nil, ErrRenewLater
	case tok.RefreshToken == "":
		s.reject(rejectedLast)
		return nil, ErrRenewLater
	}
	s.wait = min(max(2*s.wait, firstWait), lastWait)
	s.retryAt = time.Now().Add(s.wait)
	return s.refresh(true)
}

// Reject says the server rejected fresh, a token just renewed, so each
// wait keeps doubling until the server takes a token just renewed.
func (s *Source) Reject(fresh *oauth2.Token) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.session.Token.AccessToken == fresh.AccessToken {
		s.reject(rejectedRenewed)
	}
}

func (s *Source) reject(why *Error) {
	if s.trouble == nil {
		s.set(func() { s.trouble, s.unproven = why, false })
	}
}

// Accept says the server took tok. It waits for no refresh when that is no news.
func (s *Source) Accept(tok *oauth2.Token) {
	s.manager.mu.Lock()
	news := s.trouble != nil || s.unproven
	s.manager.mu.Unlock()
	if !news {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.session.Token.AccessToken != tok.AccessToken {
		return
	}
	if s.unproven {
		s.wait = 0
	}
	s.set(func() { s.trouble, s.unproven = nil, false })
}

// refresh gets and saves a new token; renewed says the server rejected the
// old one. The caller holds s.mu.
func (s *Source) refresh(renewed bool) (*oauth2.Token, error) {
	if !s.manager.refreshing.TryRLock() {
		return nil, errClosing
	}
	defer s.manager.refreshing.RUnlock()
	next, why := *s.session, noRefreshToken
	if next.Token.RefreshToken != "" {
		tok, err := s.request()
		if err == nil {
			s.set(func() {
				if tok.AccessToken != next.Token.AccessToken {
					s.trouble, s.unproven = nil, renewed
				}
				next.Token = tok
				s.session = &next
			})
			// A token that could not be saved works: hand it out anyway.
			s.save()
			return tok, nil
		}
		if why = refusal(err); why == nil {
			s.set(func() {
				s.trouble, s.unproven = &Error{Cause: "sign-in renewal failed", Detail: RefreshDetail(err)}, false
			})
			return nil, err
		}
	}
	next.Refused = (*vault.Refusal)(why)
	s.set(func() { s.session = &next })
	s.save()
	return nil, &Ended{why}
}

// request asks the token endpoint for a new token as the session's client,
// with the client secret registration issued it, if any. Otherwise it sends
// the secret the secret store holds for it now: none when it was cleared, or
// is for another client or origin, or is bound to another authorization
// server. A secret not bound yet is bound to the session's issuer before it
// is sent.
func (s *Source) request() (*oauth2.Token, error) {
	cfg, store := s.session.Config(), s.manager.store
	cfg.ClientSecret = s.session.RegisteredClientSecret
	if cfg.ClientSecret == "" {
		o := vault.Owner{Origin: s.account.origin, ClientID: cfg.ClientID}
		secret, bound, err := store.ClientSecret(s.id, o)
		if err == nil && (bound == "" || sameIssuer(bound, s.session.Issuer)) {
			err = store.BindIssuer(s.id, o, secret, s.session.Issuer)
			cfg.ClientSecret = secret
		}
		if err != nil {
			return nil, storeError(err)
		}
	}
	client := &http.Client{
		Timeout:       s.manager.client.Timeout,
		Transport:     withResource{s.manager.client.Transport, s.session.Resource},
		CheckRedirect: WithinOrigin,
	}
	ctx := context.WithValue(context.Background(), oauth2.HTTPClient, client)
	return cfg.TokenSource(ctx, &oauth2.Token{RefreshToken: s.session.Token.RefreshToken}).Token()
}

// save writes the session over the server's file, if s is still its
// sign-in: a refresh in flight when it ended may finish, but restores
// nothing. The caller holds s.mu.
func (s *Source) save() {
	m, a := s.manager, s.account
	a.mu.Lock()
	defer a.mu.Unlock()
	m.mu.Lock()
	current := m.accounts[s.id] == a && a.source == s
	m.mu.Unlock()
	if !current {
		return
	}
	err := m.store.Save(s.id, s.session)
	if err != nil && !s.unsaved {
		slog.Warn("could not save the sign-in", "error", err)
	}
	s.set(func() { s.unsaved = err != nil })
}

// sameIssuer reports whether a and b name the same authorization server:
// an issuer's trailing slash is no other (RFC 8414 §3).
func sameIssuer(a, b string) bool {
	return strings.TrimSuffix(a, "/") == strings.TrimSuffix(b, "/")
}

// WithinOrigin is an http.Client's CheckRedirect that follows a redirect
// only within the first request's origin, and only when the method is kept:
// a 301, 302 or 303 turns a POST into a GET and drops the body.
func WithinOrigin(req *http.Request, via []*http.Request) error {
	first := via[0]
	if req.URL.Scheme != first.URL.Scheme || req.URL.Host != first.URL.Host || req.Method != first.Method {
		return http.ErrUseLastResponse
	}
	if len(via) >= 10 {
		return errors.New("too many redirects")
	}
	return nil
}

// withResource adds the resource parameter (RFC 8707) to each request, a
// refresh, as the MCP authorization spec asks. Some servers refuse one
// without it.
type withResource struct {
	http.RoundTripper
	resource string
}

func (t withResource) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.resource == "" {
		return t.RoundTripper.RoundTrip(req)
	}
	form, err := io.ReadAll(req.Body)
	req.Body.Close()
	if err != nil {
		return nil, err
	}
	form = append(form, "&resource="+url.QueryEscape(t.resource)...)
	next, err := http.NewRequestWithContext(req.Context(), req.Method, req.URL.String(), bytes.NewReader(form))
	if err != nil {
		return nil, err
	}
	next.Header = req.Header
	return t.RoundTripper.RoundTrip(next)
}

// RefreshDetail describes a failed refresh without its token values or the
// authorization server's own text, which may quote them.
func RefreshDetail(err error) string {
	var ended *Ended
	if errors.As(err, &ended) {
		return ended.Why.Line()
	}
	var re *oauth2.RetrieveError
	if errors.As(err, &re) && re.Response != nil {
		return strings.TrimSpace(re.Response.Status + " " + re.ErrorCode)
	}
	return err.Error()
}

// refusal says why the authorization server turned a refresh down, or is nil
// if it failed to answer it. Only an OAuth error response (RFC 6749 §5.2)
// refuses: any other answer, as a proxy's 403 page, is retried.
func refusal(err error) *Error {
	var re *oauth2.RetrieveError
	if !errors.As(err, &re) || re.Response == nil || re.ErrorCode == "" || re.ErrorCode == "temporarily_unavailable" {
		return nil
	}
	if code := re.Response.StatusCode; code != http.StatusBadRequest && code != http.StatusUnauthorized {
		return nil
	}
	return &Error{Cause: "sign-in expired", Detail: re.ErrorCode}
}
