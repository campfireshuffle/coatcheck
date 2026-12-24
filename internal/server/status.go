package server

import (
	"cmp"
	"errors"
	"slices"
	"strings"

	"github.com/campfireshuffle/coatcheck/internal/auth"
	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/icons"
	"github.com/campfireshuffle/coatcheck/internal/vault"
	"golang.org/x/text/collate"
	"golang.org/x/text/language"
)

type Status struct {
	Listen string `json:"listen"`
	// The admin MCP's URL as this machine reaches it.
	Admin  string `json:"admin"`
	Config string `json:"config"`
	// Why edits to the config file are not applied; the last good config runs.
	ConfigError string `json:"configError,omitempty"`
	// A listen address in the file that applies only after a restart.
	Restart  string           `json:"restart,omitempty"`
	State    string           `json:"state"`
	Profiles []config.Profile `json:"profiles"`
	Servers  []ServerStatus   `json:"servers"`
}

type ServerStatus struct {
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	Transport string            `json:"transport"` // http, stdio or skills
	URL       string            `json:"url,omitempty"`
	Dir       string            `json:"dir,omitempty"`
	Command   string            `json:"command,omitempty"`
	Env       map[string]string `json:"env,omitempty"`
	Cwd       string            `json:"cwd,omitempty"`
	Icon      string            `json:"icon"`
	// The site icon an auto icon shows, as a URL on this daemon, when one was found.
	Favicon     string   `json:"favicon,omitempty"`
	Profiles    []string `json:"profiles"` // profile IDs
	Endpoint    string   `json:"endpoint"`
	SignedIn    bool     `json:"signedIn"`
	Available   bool     `json:"available,omitempty"` // usable without sign-in
	Unavailable string   `json:"unavailable,omitempty"`
	Checking    bool     `json:"checking,omitempty"` // asking the upstream whether it needs a sign-in, or starting the command once; not available yet
	// The last lines a stdio server's processes wrote to stderr.
	Stderr []string `json:"stderr,omitempty"`
	// Skills the folder holds but does not serve, each as "folder: reason".
	Skipped []string `json:"skipped,omitempty"`
	// Why the last sign-in failed, or why the authorization server ended it.
	SignInError *auth.Error `json:"signInError,omitempty"`
	// Signed in with no refresh token: a sign-in is needed once the token expires.
	NoRefreshToken bool `json:"noRefreshToken,omitempty"`
	// What the server's row shows: available, unavailable, signedIn,
	// checking or signedOut, the first that holds. An API key server with
	// its key set is available: it needs no sign-in. A credential store
	// that can't be read makes a URL server unavailable, whatever it holds.
	State string `json:"state"`
	// State in words, with the reason or the sign-in method.
	Label string `json:"label"`
	// What it needs next, and how its sign-in works where that is not what it seems.
	Notes []string `json:"notes,omitempty"`
	SignInView
}

// SignInView is how a URL server signs in: its sign-in fields, whether
// each secret is set, never the secret, and the method and state.
type SignInView struct {
	ClientID            string   `json:"clientId,omitempty"`
	Scopes              []string `json:"scopes,omitempty"`
	AuthorizationServer string   `json:"authorizationServer,omitempty"`
	APIKeyHeader        string   `json:"apiKeyHeader,omitempty"` // the config's api_key
	ClientSecretSet     bool     `json:"clientSecretSet,omitempty"`
	APIKeySet           bool     `json:"apiKeySet,omitempty"`
	// The method in use or needed, once known: one of the Method constants.
	SignInMethod string `json:"signInMethod,omitempty"`
	// One of the state constants; none for a server that needs no sign-in.
	SignInState string `json:"signInState,omitempty"`
	// The set_server field to fill in before a sign-in can start.
	SignInNeeds string `json:"signInNeeds,omitempty"`
	// The server is ready without a sign-in, and publishes protected
	// resource metadata: a sign-in is offered, not needed.
	SignInOffered bool `json:"signInOffered,omitempty"`
	// sign_in would sign in, rather than say that none is needed.
	SignInStarts bool `json:"signInStarts,omitempty"`
	// The command that gives the server what its state says it needs.
	Next string `json:"next,omitempty"`
	// A sign-in field that is set but not used.
	Note string `json:"note,omitempty"`
}

// How a server signs in (MCP 2025-11-25, "Client Registration Approaches"),
// or none for a server that needs no sign-in.
const (
	MethodPreregistered = "pre-registered"
	MethodDocument      = "client ID document"
	MethodRegistered    = "registered"
	MethodAPIKey        = "API key"
	MethodNone          = "none"
)

// The sign-in states of decision 004.
const (
	StateSignedIn      = "signed in"
	StateSignedOut     = "not signed in"
	StateNeedsClientID = "needs client ID"
	StateNeedsMetadata = "needs sign-in metadata"
	StateNeedsAPIKey   = "needs an API key"
	StateKeySet        = "key set"
	unusedIssuerNote   = "authorization_server is not used: the server publishes its own sign-in metadata"
)

// byName orders entities by name, numbers by value: svc-2 before svc-10.
func byName[T any](entities []T, name func(T) string) {
	order := collate.New(language.Und, collate.Numeric)
	slices.SortFunc(entities, func(a, b T) int { return order.CompareString(name(a), name(b)) })
}

func (s *Server) statusData() Status {
	cfg := s.config()
	s.mu.RLock()
	out := Status{Listen: cfg.Listen, Admin: cfg.Base() + "/v1/admin/mcp", Config: s.configPath, ConfigError: s.configError,
		State: config.StateDir(s.configPath), Profiles: []config.Profile{}, Servers: []ServerStatus{}}
	if s.listen != cfg.Listen {
		out.Restart = s.listen
	}
	s.mu.RUnlock()
	for _, profile := range cfg.Profiles {
		out.Profiles = append(out.Profiles, *profile)
	}
	for _, srv := range cfg.Servers {
		out.Servers = append(out.Servers, s.row(cfg, srv))
	}
	byName(out.Profiles, func(p config.Profile) string { return p.Name })
	byName(out.Servers, func(v ServerStatus) string { return v.Name })
	return out
}

// view is the status of the server with this ID.
func (s *Server) view(id string) ServerStatus {
	cfg := s.config()
	if srv := cfg.Server(id); srv != nil {
		return s.row(cfg, srv)
	}
	return ServerStatus{}
}

// row is srv's status: the one place that decides what state a server is
// in, what that is called and what it needs next.
func (s *Server) row(cfg *config.Config, srv *config.Server) ServerStatus {
	v := ServerStatus{ID: srv.ID, Name: srv.Name, Transport: srv.Transport(), URL: srv.URL, Dir: srv.Dir, Command: srv.Command, Env: srv.Env, Cwd: srv.Cwd,
		Icon: srv.Icon, Profiles: cfg.ProfilesOf(srv), Endpoint: cfg.Endpoint(srv)}
	if host := icons.Host(srv.URL); host != "" && s.icons != nil && (srv.Icon == "" || srv.Icon == "auto") {
		if version := s.icons.Version(host); version != "" {
			v.Favicon = "/v1/icons/" + host + "?v=" + version
		}
	}
	switch {
	case srv.Command != "":
		run := s.stdio.State(srv.ID)
		v.Checking, v.Stderr = run.Checking, run.Stderr
		if !run.Checking {
			v.Unavailable, v.Available = run.Trouble, run.Trouble == ""
		}
	case srv.Dir != "":
		v.Available, v.Unavailable = srv.Skills != nil, srv.SkillsError
		if srv.Skills != nil {
			v.Skipped = srv.Skills.Skipped()
		}
	case cfg.Self(srv.URL):
		v.Unavailable = config.ErrSelf.Error()
	default:
		s.signInRow(srv, &v)
	}
	v.describe()
	return v
}

// signInRow adds to v how srv, a URL server, signs in, and whether it can be used.
func (s *Server) signInRow(srv *config.Server, v *ServerStatus) {
	s.mu.RLock()
	upstream, checked := s.upstreams[srv.URL]
	v.Checking = oauthChecked(srv) && !checked && s.checking[srv.URL] != nil
	v.SignInError = s.failed[srv.ID].Err
	s.mu.RUnlock()
	v.SignInView = SignInView{ClientID: srv.ClientID, Scopes: srv.Scopes, AuthorizationServer: srv.AuthorizationServer, APIKeyHeader: srv.APIKey}
	var signedIn bool
	var storeErr, secretErr error
	if srv.APIKey != "" {
		// Its key, not an OAuth sign-in, says what it needs: an undeleted
		// sign-in and its error are not its own.
		v.SignInMethod = MethodAPIKey
		v.APIKeySet, storeErr = s.auth.HasSecret(srv.ID, srv.URL, srv.ClientID, vault.APIKey)
	} else {
		var refused *auth.Error
		signedIn, refused, storeErr = s.auth.State(srv.ID)
		v.SignInError = cmp.Or(v.SignInError, refused)
	}
	if srv.ClientID != "" {
		v.SignInMethod = MethodPreregistered
		v.ClientSecretSet, secretErr = s.auth.HasSecret(srv.ID, srv.URL, srv.ClientID, vault.ClientSecret)
	}
	if srv.AuthorizationServer != "" && s.auth.Published(srv.ID) {
		v.Note = unusedIssuerNote
	}
	offered := checked && upstream == auth.ErrSignInOffered
	switch {
	case storeErr != nil || secretErr != nil:
		v.Unavailable = "credential store unavailable"
	case v.APIKeySet:
		v.SignInState = StateKeySet
	case srv.APIKey != "":
		v.SignInState, v.SignInNeeds, v.Next = StateNeedsAPIKey, "api_key_value", "coatcheck server edit --server "+srv.Name+" --api-key"
	case signedIn:
		v.SignedIn, v.SignInState, v.NoRefreshToken = true, StateSignedIn, s.auth.NoRefreshToken(srv.ID)
		// The method its file records. A pre-registered sign-in whose
		// client_id changed or went since shows the next sign-in's, as a
		// signed-out server does: none until discovery says which.
		switch client, preregistered := s.auth.SignedInAs(srv.ID); {
		case preregistered:
		case client == auth.ClientMetadataURL:
			v.SignInMethod = MethodDocument
		case client != "":
			v.SignInMethod = MethodRegistered
		}
	case checked && upstream == nil:
		v.Available, v.SignInMethod = true, MethodNone
	case offered && v.SignInError == nil:
		// A sign-in that failed or was ended is a fact, not an inference:
		// it shows as on any server.
		v.Available, v.SignInOffered = true, true
	case checked && !offered && !errors.Is(upstream, auth.ErrSignedOut):
		v.Unavailable = upstream.Error()
		s.mu.Lock()
		s.check(srv.URL)
		s.mu.Unlock()
	case v.Checking:
	default:
		v.SignInState, v.SignInNeeds, v.Next = signInNext(srv, v.SignInError)
	}
	v.SignInStarts = srv.APIKey == "" && (!v.Available || v.SignInOffered)
}

// describe puts v's state in words.
func (v *ServerStatus) describe() {
	withMethod := func(state string) string {
		if v.SignInMethod == "" {
			return state
		}
		return state + " (" + v.SignInMethod + ")"
	}
	switch {
	case v.Available:
		v.State, v.Label = "available", "ready"
	case v.Unavailable != "":
		v.State, v.Label = "unavailable", v.Unavailable
	case v.SignInState == StateKeySet:
		v.State, v.Label = "available", StateKeySet
	case v.SignedIn && v.SignInError != nil:
		v.State, v.Label = "signedIn", v.SignInError.Line()
	case v.SignedIn:
		v.State, v.Label = "signedIn", withMethod(StateSignedIn)
	case v.Checking:
		v.State, v.Label = "checking", "checking"
	case v.SignInState != StateSignedOut:
		v.State, v.Label = "signedOut", v.SignInState
	case v.SignInError != nil:
		v.State, v.Label = "signedOut", "sign-in failed: "+v.SignInError.Cause
	default:
		v.State, v.Label = "signedOut", withMethod(StateSignedOut)
	}
	if v.Next != "" {
		v.Notes = append(v.Notes, v.SignInState+"; next: "+v.Next)
	}
	if v.SignInOffered {
		v.Notes = append(v.Notes, "sign-in offered; next: "+v.signIn())
	}
	if v.NoRefreshToken {
		v.Notes = append(v.Notes, "the sign-in lasts until its access token expires")
	}
	if v.Note != "" {
		v.Notes = append(v.Notes, v.Note)
	}
}

// signIn is the command that signs in to the server.
func (v *ServerStatus) signIn() string { return "coatcheck sign-in --server " + v.Name }

// added says that a new server was added, where it is and what it needs next.
func (v *ServerStatus) added() string {
	message := "added " + v.Name + "\n  " + v.Endpoint
	switch {
	case v.Unavailable != "":
		message += "\n    " + v.Unavailable
	case v.Checking:
		message += "\n    checking the server; see coatcheck status"
	case v.Next != "":
		message += "\n    next: " + v.Next
	case v.SignInStarts && !v.SignedIn:
		message += "\n    next: " + v.signIn()
	}
	return message
}

// The causes, as auth words them, of failed sign-ins that a client secret
// set again may fix.
const (
	causeIssuerChanged = "authorization server changed"
	causeTokenRefused  = "token request refused"
)

// signInNext is the state a failed sign-in, or none, leaves srv in, and
// what the next sign-in needs, if anything: the set_server field to fill
// in first, and the command that changes the config.
func signInNext(srv *config.Server, why *auth.Error) (state, needs, next string) {
	edit := "coatcheck server edit --server " + srv.Name
	switch {
	case why == nil:
	case why.Cause == auth.NeedsClientID:
		return StateNeedsClientID, "client_id", edit + " --client-id ID"
	case why.Cause == auth.NoSignInMetadata:
		return StateNeedsMetadata, "authorization_server", edit + " --authorization-server URL"
	case secretFixes(srv.ClientID, why):
		return StateSignedOut, "", edit + " --client-secret"
	}
	return StateSignedOut, "", ""
}

// secretFixes reports whether setting the client secret of a server with
// this client ID again may fix why its sign-in failed.
func secretFixes(clientID string, why *auth.Error) bool {
	return clientID != "" && (why.Cause == causeIssuerChanged || refusedClient(why))
}

// refusedClient reports a token request refused with invalid_client (RFC
// 6749 §5.2), explained or not: the client failed to authenticate.
func refusedClient(why *auth.Error) bool {
	code, _, _ := strings.Cut(why.Detail, ":")
	return why.Cause == causeTokenRefused && code == "invalid_client"
}

// explained is why srv's sign-in failed, with the change that may fix it
// when that is a client secret set again: one bound to another
// authorization server, or a pre-registered client the token endpoint
// refuses, whose secret may be missing, as on a machine its config was
// synced to, or wrong.
func explained(srv *config.Server, why *auth.Error) *auth.Error {
	_, _, next := signInNext(srv, why)
	if next == "" || strings.Contains(why.Detail, "next: ") {
		return why
	}
	detail := why.Detail
	if refusedClient(why) {
		detail += ": the client secret may be missing or wrong"
	}
	return &auth.Error{Cause: why.Cause, Detail: detail + "; next: " + next}
}
