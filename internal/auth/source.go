package auth

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/oauth2"

	"github.com/campfireshuffle/coatcheck/internal/vault"
)

// refreshing persists refreshed tokens so restarts keep the newest refresh
// token. The caller holds m.mu.
func (m *Manager) refreshing(id string, a *account, session *vault.Session, ctx context.Context, client *http.Client) Source {
	cfg := session.Config()
	ctx = context.WithValue(ctx, oauth2.HTTPClient, withResource(client, session.Resource))
	last, _ := json.Marshal(vault.NewSession(cfg, session.Token))
	s := &savingSource{manager: m, id: id, account: a, gen: a.gen, resource: session.Resource, issuer: session.Issuer, registered: session.RegisteredClientSecret, preregistered: session.Preregistered, cfg: cfg, ctx: ctx, tok: session.Token, last: string(last), health: a.health, renewable: session.Token.RefreshToken != ""}
	s.src = s.reuse(session.Token)
	s.working.Store(a.health.phase == working)
	return s
}

// reuse hands out tok until it expires, then refreshes it.
func (s *savingSource) reuse(tok *oauth2.Token) oauth2.TokenSource {
	return oauth2.ReuseTokenSource(tok, refresher{s})
}

// refresher refreshes s's newest token as s's client, with the client
// secret registration issued it, if any. Otherwise it sends the secret the
// secret store holds for it now: none when it was cleared, or is for
// another client or origin, or is bound to another authorization server.
// A secret not bound yet is bound to s's issuer before it is sent.
// The caller holds s.mu.
type refresher struct{ s *savingSource }

func (r refresher) Token() (*oauth2.Token, error) {
	s := r.s
	cfg := *s.cfg
	if s.registered != "" {
		cfg.ClientSecret = s.registered
		return cfg.TokenSource(s.ctx, &oauth2.Token{RefreshToken: s.tok.RefreshToken}).Token()
	}
	o := vault.Owner{Origin: s.account.origin, ClientID: cfg.ClientID}
	secret, bound, err := s.manager.store.ClientSecret(s.id, o)
	switch {
	case err != nil:
		return nil, storeUnavailable(err)
	case secret == "" || bound != "" && !sameIssuer(bound, s.issuer):
	default:
		if err := s.manager.store.BindIssuer(s.id, o, secret, s.issuer); err != nil {
			return nil, storeUnavailable(err)
		}
		cfg.ClientSecret = secret
	}
	return cfg.TokenSource(s.ctx, &oauth2.Token{RefreshToken: s.tok.RefreshToken}).Token()
}

// sameIssuer reports whether a and b name the same authorization server:
// an issuer's trailing slash is no other (RFC 8414 §3).
func sameIssuer(a, b string) bool {
	return strings.TrimSuffix(a, "/") == strings.TrimSuffix(b, "/")
}

type savingSource struct {
	manager  *Manager
	id       string
	account  *account
	gen      int
	resource string
	issuer   string
	cfg      *oauth2.Config  // with no client secret: refresher reads it
	ctx      context.Context // refreshes run in it
	mu       sync.Mutex
	src      oauth2.TokenSource
	tok      *oauth2.Token // the newest token
	last     string
	health   health
	working  atomic.Bool // health.phase is working
	// renewable says the sign-in has a refresh token, for status, which
	// must not wait on mu. A refresh never adds or drops one: an answer
	// without one keeps the old (RFC 6749 §6), so it is set once.
	renewable bool
	retryAt   time.Time // when a 401 may renew again
	wait      time.Duration
	// registered is the client secret registration issued, saved with the
	// sign-in; a typed one is never kept here.
	registered    string
	preregistered bool // the sign-in used the configured client_id
}

// session is what s saves with tok: the sign-in it was loaded or saved as,
// with tok.
func (s *savingSource) session(tok *oauth2.Token) *vault.Session {
	session := vault.NewSession(s.cfg, tok)
	session.ResourceOrigin, session.Resource, session.Issuer = s.account.origin, s.resource, s.issuer
	session.RegisteredClientSecret, session.Preregistered = s.registered, s.preregistered
	return session
}

func (s *savingSource) Token() (*oauth2.Token, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.token(refreshed)
}

func (s *savingSource) Renew(stale *oauth2.Token) (*oauth2.Token, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tok, err := s.token(refreshed)
	if err != nil || tok.AccessToken != stale.AccessToken {
		return tok, err // refreshed since, or ended
	}
	switch {
	case time.Now().Before(s.retryAt):
		return nil, ErrRenewLater
	case tok.RefreshToken == "":
		s.on(rejected, rejectedLast)
		return nil, ErrRenewLater
	}
	s.on(renewing, nil)
	expired := *tok
	expired.Expiry = time.Unix(1, 0)
	s.src = s.reuse(&expired)
	next, err := s.token(renewed)
	if err != nil && s.tok.AccessToken == tok.AccessToken {
		// Nothing was issued: keep the token, so the next call does not refresh.
		s.src = s.reuse(tok)
	}
	return next, err
}

func (s *savingSource) Reject(fresh *oauth2.Token) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tok.AccessToken == fresh.AccessToken {
		s.on(rejected, rejectedRenewed)
	}
}

func (s *savingSource) Accept(tok *oauth2.Token) {
	if s.working.Load() {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tok.AccessToken == tok.AccessToken {
		s.on(accepted, nil)
	}
}

// saveEnded marks the file, if this is still the account's source, with
// why the sign-in ended. The caller holds s.mu.
func (s *savingSource) saveEnded(why *Error) {
	m, a := s.manager, s.account
	a.mu.Lock()
	defer a.mu.Unlock()
	m.mu.Lock()
	kept := m.accounts[s.id] == a && a.gen == s.gen
	m.mu.Unlock()
	if !kept {
		return
	}
	session := s.session(s.tok)
	session.Refused = &vault.Refusal{Cause: why.Cause, Detail: why.Detail}
	if err := m.store.Save(s.id, session); err != nil {
		slog.Warn("credential store failed", "error", err)
	}
}

// token returns the newest token, refreshing it if it expired; a token the
// endpoint issues moves the sign-in on issued. The caller holds s.mu.
func (s *savingSource) token(issued event) (*oauth2.Token, error) {
	if s.health.phase == ended {
		return nil, &Ended{s.health.why}
	}
	if s.manager.closing.Load() {
		return nil, errClosing
	}
	tok, err := s.src.Token()
	if err != nil {
		why := refusal(err)
		if s.tok.RefreshToken == "" {
			why = noRefreshToken
		}
		if why == nil {
			s.on(unanswered, &Error{Cause: "sign-in renewal failed", Detail: RefreshDetail(err)})
			return nil, err
		}
		s.on(refused, why)
		return nil, &Ended{why}
	}
	if tok.AccessToken != s.tok.AccessToken {
		s.on(issued, nil)
	}
	s.tok = tok
	session := vault.NewSession(s.cfg, tok)
	raw, err := json.Marshal(session)
	if err != nil {
		return nil, err
	}
	if string(raw) == s.last {
		return tok, nil
	}
	m, a := s.manager, s.account
	a.mu.Lock()
	defer a.mu.Unlock()
	m.mu.Lock()
	current := m.accounts[s.id] == a && a.gen == s.gen
	m.mu.Unlock()
	if !current {
		// A request already in flight may finish, but cannot restore a session.
		return tok, nil
	}
	err = m.store.Save(s.id, s.session(tok))
	m.mu.Lock()
	defer m.mu.Unlock()
	if err != nil {
		// The token works: hand it out, and save it again on the next call.
		if !a.unsaved {
			slog.Warn("could not save the sign-in", "error", err)
		}
		a.unsaved = true
		return tok, nil
	}
	a.unsaved = false
	s.last = string(raw)
	return tok, nil
}
