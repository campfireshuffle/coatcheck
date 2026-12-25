package auth

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	mcpauth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"golang.org/x/oauth2"

	"github.com/campfireshuffle/coatcheck/internal/vault"
)

// Login runs the browser sign-in flow for server id against serverURL, as
// client says. The sign-in counts once its file is saved, and only while id
// still signs in to serverURL's origin and ctx is live.
func (m *Manager) Login(ctx context.Context, id, serverURL string, client Client) error {
	done := make(chan error, 1) // read by the callback page, if the flow reached it
	err := m.login(ctx, id, serverURL, client, done)
	done <- err
	return err
}

func (m *Manager) login(ctx context.Context, id, serverURL string, client Client, done chan error) error {
	m.mu.Lock()
	a := m.accounts[id]
	var gen int // a sign-in or sign-out since ends this sign-in
	if a != nil {
		gen = a.gen
	}
	m.mu.Unlock()
	if a == nil || a.origin != vault.Origin(serverURL) {
		return errServerChanged
	}
	// Check that the Keychain works before opening a browser.
	if err := m.store.Ready(); err != nil {
		return storeError(err)
	}
	web := m.flow()
	req, resp, err := web.probe(ctx, serverURL)
	switch err {
	case nil:
		return ErrNoAuthNeeded
	case ErrSignedOut, ErrSignInOffered:
		defer resp.Body.Close()
	default:
		return err
	}
	challenges, _ := oauthex.ParseWWWAuthenticate(resp.Header.Values("WWW-Authenticate"))
	found, err := web.discover(ctx, serverURL, resourceMetadata(challenges), client)
	if err != nil {
		return failure(err, web.last)
	}
	m.mu.Lock()
	a.published = found.published
	stepUp := a.stepUp
	m.mu.Unlock()
	granted := m.session(id).Scopes // what the sign-in a step-up adds to asked for
	if client.ID == "" && !found.registers(m.documented()) {
		return needs(NeedsClientID, client, "--client-id ID")
	}
	var secret string
	var session *vault.Session
	config := &mcpauth.AuthorizationCodeHandlerConfig{
		RedirectURL: m.redirectURL,
		AuthorizationCodeFetcher: func(ctx context.Context, args *mcpauth.AuthorizationArgs) (*mcpauth.AuthorizationResult, error) {
			res, err := m.fetchCode(ctx, args.URL, found.openID, done)
			if err != nil {
				return nil, err
			}
			if err := m.unchanged(id, serverURL, client.ID, secret); err != nil {
				return nil, err
			}
			// The code exchange sends the secret next: from now on it goes
			// to this authorization server only, whatever the answer.
			if err := m.store.BindIssuer(id, owner(serverURL, client.ID), secret, found.server.Issuer); err != nil {
				return nil, storeError(err)
			}
			// What the SDK checks before its next request.
			web.last = "authorization response refused: issuer (iss) not accepted"
			return res, nil
		},
		ScopeFilter: func(discovered []string) []string {
			if resp.StatusCode == http.StatusForbidden {
				// The SDK starts from a 403 only for insufficient_scope.
				stepUp = union(stepUp, discovered)
			}
			return scopes(client.Scopes, granted, stepUp, discovered, found)
		},
		// Some servers send iss without advertising it. The SDK still
		// requires an exact match: local policy, as RFC 9207 §2.4 allows.
		AcceptUnadvertisedIss: true,
		Client:                &web.Client,
		// The session is saved once the whole flow succeeds. Until then the
		// SDK reads the issued token as it is, and never refreshes it.
		NewTokenSource: func(_ context.Context, cfg *oauth2.Config, tok *oauth2.Token) (oauth2.TokenSource, error) {
			session = vault.NewSession(cfg, tok)
			session.ResourceOrigin, session.Resource = a.origin, found.resource
			session.Issuer = found.server.Issuer
			session.Preregistered = client.ID != ""
			if client.ID == "" {
				session.RegisteredClientSecret = cfg.ClientSecret // registration issued it
			}
			return oauth2.StaticTokenSource(tok), nil
		},
	}
	secret, err = m.register(config, id, serverURL, client, found.server.Issuer)
	if err != nil {
		return err
	}
	h, err := mcpauth.NewAuthorizationCodeHandler(config)
	if err != nil {
		return err
	}
	err = h.Authorize(ctx, req, resp)
	switch {
	case web.refused != "":
		// The SDK looked for metadata discovery did not find, as it does
		// before its 2025-03-26 fallbacks: nothing was sent after.
		return &Error{Cause: "sign-in fallback refused", Detail: "GET " + web.refused + ": not the metadata discovery found"}
	case err != nil:
		return failure(err, web.last)
	case session == nil:
		return &Error{Cause: "authorization failed", Detail: "no token issued"}
	}
	if err := m.unchanged(id, serverURL, client.ID, secret); err != nil {
		return err // changed during the exchange
	}
	return m.signIn(ctx, id, a, gen, session)
}

// unchanged returns errServerChanged unless the store holds secret as the
// server's client secret for serverURL's origin and clientID. The code
// exchange reads it as it is then: a secret cleared, replaced or deleted
// (with its client_id or its server) since the sign-in began ends the
// sign-in, so its exchange never sends the old one, and one changed during
// the exchange is not saved.
func (m *Manager) unchanged(id, serverURL, clientID, secret string) error {
	if clientID == "" {
		return nil // registration's secret is the sign-in's own
	}
	now, _, err := m.store.ClientSecret(id, owner(serverURL, clientID))
	if err == nil && now != secret {
		return errServerChanged
	}
	return storeError(err)
}

// register sets how config's sign-in gets a client, in the spec's order:
// the user's own client, with its client secret if one is set, then a
// client metadata document that lists this daemon's redirect URL, then
// registration. The SDK tries a metadata document before a pre-registered
// client, so it gets one or the other. It returns the client secret it
// sends, which goes only to issuer: a secret bound to another
// authorization server is refused.
func (m *Manager) register(config *mcpauth.AuthorizationCodeHandlerConfig, id, serverURL string, client Client, issuer string) (string, error) {
	if client.ID != "" {
		secret, bound, err := m.store.ClientSecret(id, owner(serverURL, client.ID))
		switch {
		case err != nil:
			return "", storeError(err)
		case secret != "" && bound != "" && !sameIssuer(bound, issuer):
			return "", &Error{Cause: "authorization server changed", Detail: "the client secret is for " + bound + "; set it again to use " + issuer}
		}
		config.PreregisteredClient = &oauthex.ClientCredentials{ClientID: client.ID}
		if secret != "" {
			config.PreregisteredClient.ClientSecretAuth = &oauthex.ClientSecretAuth{ClientSecret: secret}
		}
		return secret, nil
	}
	if m.documented() {
		config.ClientIDMetadataDocumentConfig = &mcpauth.ClientIDMetadataDocumentConfig{URL: ClientMetadataURL}
	}
	registration := clientMetadata.ClientRegistrationMetadata
	registration.SoftwareID, registration.SoftwareVersion = "coatcheck", Version
	registration.RedirectURIs = []string{m.redirectURL}
	config.DynamicClientRegistrationConfig = &mcpauth.DynamicClientRegistrationConfig{Metadata: &registration}
	return "", nil
}

// documented reports whether CoatCheck's client metadata document lists
// this daemon's redirect URL, so an authorization server can take it.
func (m *Manager) documented() bool {
	return slices.Contains(clientMetadata.RedirectURIs, m.redirectURL)
}

// resourceMetadata is the challenges' resource_metadata URL, a Bearer
// challenge's first, as the SDK picks it.
func resourceMetadata(challenges []oauthex.Challenge) string {
	for _, bearer := range []bool{true, false} {
		for _, c := range challenges {
			if u := c.Params["resource_metadata"]; u != "" && (c.Scheme == "bearer") == bearer {
				return u
			}
		}
	}
	return ""
}

// signIn saves session as a's file, if a is still the server's sign-in,
// with no sign-in or sign-out since gen, and the flow's context is live.
func (m *Manager) signIn(ctx context.Context, id string, a *account, gen int, session *vault.Session) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	m.mu.Lock()
	current := m.accounts[id] == a && a.gen == gen
	m.mu.Unlock()
	switch {
	case ctx.Err() != nil:
		return errors.New("sign-in canceled")
	case !current:
		return errServerChanged
	}
	if err := m.store.Save(id, session); err != nil {
		return storeError(err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	a.gen++
	a.err, a.stepUp = nil, nil
	a.source = &Source{manager: m, id: id, account: a, session: session}
	return nil
}

// callback joins a sign-in to the browser tab it redirects to: the tab
// hands over the code, then shows how the sign-in ended.
type callback struct {
	code chan answer // takes the tab's answer, and the opener's error
	done chan error
}

// answer is the code the browser handed back, or why there is none.
type answer struct {
	*mcpauth.AuthorizationResult
	err error
}

// fetchCode opens the sign-in page and waits for the browser to hand back
// the code. done receives how the sign-in ended, for the callback page. An
// OpenID provider asked for offline_access gets prompt=consent, which OpenID
// Connect Core 1.0 §11 needs to issue a refresh token.
func (m *Manager) fetchCode(ctx context.Context, link string, openID bool, done chan error) (*mcpauth.AuthorizationResult, error) {
	u, err := url.Parse(link)
	if err != nil {
		return nil, err
	}
	q := u.Query()
	if openID && slices.Contains(strings.Fields(q.Get("scope")), offlineAccess) {
		q.Set("prompt", "consent")
		u.RawQuery = q.Encode()
	}
	state := q.Get("state")
	c := &callback{make(chan answer, 2), done}
	m.mu.Lock()
	m.pending[state] = c
	m.mu.Unlock()
	defer m.take(state)
	// The browser may hand back the code before the opener returns.
	go func() {
		if err := m.open(ctx, u.String()); err != nil && ctx.Err() == nil {
			c.code <- answer{err: &Error{Cause: "could not open the browser", Detail: err.Error()}}
		}
	}()
	select {
	case got := <-c.code:
		return got.AuthorizationResult, got.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// take ends the wait for state's callback, and returns it, or nil.
func (m *Manager) take(state string) *callback {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.pending[state]
	delete(m.pending, state)
	return c
}

// Callback receives the OAuth redirect and completes a pending sign-in. The
// page waits for the code exchange and the saved session, then says how the
// sign-in ended.
func (m *Manager) Callback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	state := q.Get("state")
	c := m.take(state)
	if c == nil {
		http.Error(w, "This sign-in link has expired. Start again from CoatCheck.", http.StatusBadRequest)
		return
	}
	if q.Get("error") != "" {
		c.code <- answer{err: &Error{Cause: "sign-in was refused"}}
		http.Error(w, "Sign-in was refused. Start again from CoatCheck.", http.StatusBadRequest)
		return
	}
	c.code <- answer{&mcpauth.AuthorizationResult{Code: q.Get("code"), State: state, Iss: q.Get("iss")}, nil}
	timeout := time.NewTimer(m.wait)
	defer timeout.Stop()
	select {
	case err := <-c.done:
		if err != nil {
			page(w, http.StatusBadGateway, "Couldn't sign in", "Couldn't sign in: "+err.Error()+". Try again from CoatCheck.")
			return
		}
		page(w, http.StatusOK, "Signed in", "Signed in. You can close this tab.")
	case <-timeout.C:
		page(w, http.StatusGatewayTimeout, "Still signing in", "CoatCheck is still signing in. Check CoatCheck for the result.")
	case <-r.Context().Done():
	}
}

func page(w http.ResponseWriter, status int, title, text string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	fmt.Fprintf(w, `<!doctype html><title>%s</title><body style="font:16px system-ui;padding:3rem">%s</body>`, html.EscapeString(title), html.EscapeString(text))
}
