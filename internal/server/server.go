// Package server wires the MCP endpoints, the admin MCP, the OAuth callback
// and the web UI onto one listener.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/campfireshuffle/coatcheck/internal/auth"
	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/icons"
	"github.com/campfireshuffle/coatcheck/internal/proxy"
	"github.com/campfireshuffle/coatcheck/internal/stdio"
	"github.com/campfireshuffle/coatcheck/internal/vault"
	"golang.org/x/text/collate"
	"golang.org/x/text/language"
)

type Server struct {
	configPath string
	ui         fs.FS

	commit sync.Mutex // serialises config changes and reloads
	mu     sync.RWMutex
	cfg    *config.Config
	// Why the config file could not be applied, until it can.
	configError string
	// Why the listen address the file sets is not in use yet.
	restart  string
	reloaded func() // runs after each reload by Watch; tests wait on it
	// By URL of a server in cfg: what an unauthenticated initialize got, as
	// auth.Manager.Check returns it, and the checks still running.
	upstreams map[string]error
	checking  map[string]chan struct{}
	// By server ID: why its last sign-in failed, until it signs in or out,
	// or the server's name, URL or sign-in fields change: only failures
	// signsIn keeps, for the server as cfg has it, are here.
	failed map[string]failedSignIn

	signInsMu sync.Mutex
	signIns   map[string]*context.CancelFunc // by server ID

	auth  *auth.Manager
	stdio *stdio.Host
	icons *icons.Cache // nil until ShowIcons

	// Ended by Stop, with stdio.ErrStopping as its cause.
	stopping context.Context
	stop     context.CancelCauseFunc
}

func New(configPath string, cfg *config.Config, ui fs.FS) *Server {
	s := &Server{
		configPath: configPath,
		ui:         ui,
		cfg:        cfg,
		upstreams:  map[string]error{},
		checking:   map[string]chan struct{}{},
		failed:     map[string]failedSignIn{},
		auth:       auth.NewManager(cfg.Base()+"/oauth/callback", vault.NewStore(config.Sessions(configPath))),
		signIns:    map[string]*context.CancelFunc{},
		stdio:      stdio.New(stdio.ShellEnv, commands(cfg)),
	}
	s.stopping, s.stop = context.WithCancelCause(context.Background())
	s.configureAuth(cfg)
	s.loadNeeds(cfg)
	return s
}

// commands is what each of cfg's stdio servers runs, by server ID.
func commands(cfg *config.Config) map[string]stdio.Spec {
	specs := map[string]stdio.Spec{}
	for _, srv := range cfg.Servers {
		if srv.Command != "" {
			specs[srv.ID] = stdio.Spec{Name: srv.Name, Command: srv.Command, Env: srv.Env, Cwd: srv.Cwd}
		}
	}
	return specs
}

// configureAuth keeps the sign-ins of cfg's URL servers, at their origins,
// and only the secrets set for each server as it is now, whoever edited it.
func (s *Server) configureAuth(cfg *config.Config) {
	targets := map[string]string{}
	for _, srv := range cfg.Servers {
		if srv.URL != "" {
			targets[srv.ID] = srv.URL
		}
		if err := s.auth.KeepSecrets(srv.ID, srv.URL, srv.SignIn); err != nil {
			slog.Warn("could not delete a server's old secrets", "server", srv.Name)
		}
	}
	s.auth.Configure(targets)
}

// Stop answers every call in flight, and any new one, with
// stdio.ErrStopping, without waiting: proxied and admin calls at once,
// stdio calls once their child stops. Run it before closing the
// connections, so each call gets its answer.
func (s *Server) Stop() {
	s.stop(stdio.ErrStopping)
	s.stdio.Stop()
}

// untilStop is ctx, also ended by Stop.
func (s *Server) untilStop(ctx context.Context) (context.Context, func()) {
	ctx, cancel := context.WithCancelCause(ctx)
	unhook := context.AfterFunc(s.stopping, func() { cancel(context.Cause(s.stopping)) })
	return ctx, func() {
		unhook()
		cancel(context.Canceled)
	}
}

// Close stops the stdio servers and lets the sign-in refreshes in flight
// save their tokens, until ctx ends.
func (s *Server) Close(ctx context.Context) error {
	stopped := make(chan error, 1)
	go func() { stopped <- s.stdio.Close(ctx) }()
	return errors.Join(s.auth.Close(ctx), <-stopped)
}

func (s *Server) config() *config.Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /oauth/callback", s.auth.Callback)
	mux.HandleFunc("GET /v1/icons/{host}", s.icon)
	mux.Handle("/v1/admin/mcp", s.adminMCP())
	mux.Handle("/v1/mcp/{server}", s.mcp(&proxy.Proxy{Config: s.config, Auth: s.auth, Refused: s.refused}))
	mux.HandleFunc("/v1/", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "coatcheck: no such endpoint; next: coatcheck status", http.StatusNotFound)
	})
	mux.Handle("/", spa(s.ui))
	return s.guard(mux)
}

// mcp serves dir servers from their skills snapshot, runs stdio servers and
// proxies the rest.
func (s *Server) mcp(upstream http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		srv := s.config().Route(r.PathValue("server"))
		if srv != nil && srv.Command != "" {
			s.stdio.ServeHTTP(w, r, srv.ID)
			return
		}
		if srv == nil || srv.Dir == "" {
			ctx, done := s.untilStop(r.Context())
			defer done()
			upstream.ServeHTTP(w, r.WithContext(ctx))
			return
		}
		if srv.Skills == nil {
			http.Error(w, "coatcheck: "+srv.Name+": "+srv.SkillsError, http.StatusServiceUnavailable)
			return
		}
		srv.Skills.ServeHTTP(w, r)
	})
}

// guard blocks DNS rebinding and drive-by requests from web pages. On a
// loopback listener the Host must name this machine; a browser's Origin
// must be the listener's own.
func (s *Server) guard(next http.Handler) http.Handler {
	listen := s.config().Listen
	_, port, _ := net.SplitHostPort(listen)
	origins := map[string]bool{listen: true, "127.0.0.1:" + port: true, "localhost:" + port: true}
	loopback := config.Loopback(listen)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if loopback && !localHost(r.Host) {
			http.Error(w, "coatcheck: forbidden host", http.StatusForbidden)
			return
		}
		if o := r.Header.Get("Origin"); o != "" && !origins[strings.TrimPrefix(o, "http://")] {
			http.Error(w, "coatcheck: forbidden origin", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// hostname is os.Hostname; tests replace it to name a machine no suffix rule
// covers.
var hostname = os.Hostname

// localHost reports whether a Host header names this machine or its local
// network: a loopback, private, unspecified or own IP, localhost, this
// machine's hostname, or a name under .localhost, .local or .internal.
func localHost(hostport string) bool {
	host, _, err := net.SplitHostPort(hostport)
	if err != nil {
		host = strings.TrimSuffix(strings.TrimPrefix(hostport, "["), "]")
	}
	host = strings.ToLower(host)
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() || config.Own(ip)
	}
	if name, err := hostname(); host == "" || host == "localhost" || err == nil && host == strings.ToLower(name) {
		return true
	}
	return strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal")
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
	SignInView
}

func (v ServerStatus) state() string {
	switch {
	case v.Available:
		return "available"
	case v.Unavailable != "":
		return "unavailable"
	case v.SignInState == StateKeySet:
		return "available"
	case v.SignedIn:
		return "signedIn"
	case v.Checking:
		return "checking"
	}
	return "signedOut"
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
	// The server is ready without a sign-in, and publishes protected
	// resource metadata: a sign-in is offered, not needed.
	SignInOffered bool `json:"signInOffered,omitempty"`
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

// held is what the credential store holds for a URL server's row: its
// OAuth sign-in, or its API key when it has an api_key, and its client
// secret when it has a client_id. err is a read that failed, which reads
// as nothing held; the row then shows the store as unavailable.
type held struct {
	signedIn  bool
	refused   *auth.Error
	keySet    bool
	secretSet bool
	err       error
}

// held reads what srv, a URL server, has in the credential store.
func (s *Server) held(srv *config.Server) held {
	var out held
	var errs [2]error
	if srv.APIKey != "" {
		// Its key, not an OAuth sign-in, says what it needs: an undeleted
		// sign-in and its error are not its own.
		out.keySet, errs[0] = s.auth.HasSecret(srv.ID, srv.URL, srv.ClientID, vault.APIKey)
	} else {
		out.signedIn, out.refused, errs[0] = s.auth.State(srv.ID)
	}
	if srv.ClientID != "" {
		out.secretSet, errs[1] = s.auth.HasSecret(srv.ID, srv.URL, srv.ClientID, vault.ClientSecret)
	}
	out.err = errors.Join(errs[:]...)
	return out
}

// signInView is how srv, a URL server with status view so far and what
// the store holds for it, signs in.
func (s *Server) signInView(srv *config.Server, view ServerStatus, held held) SignInView {
	out := SignInView{ClientID: srv.ClientID, Scopes: srv.Scopes, AuthorizationServer: srv.AuthorizationServer, APIKeyHeader: srv.APIKey,
		ClientSecretSet: held.secretSet, APIKeySet: held.keySet}
	switch {
	case srv.APIKey != "":
		out.SignInMethod = MethodAPIKey
	case srv.ClientID != "":
		out.SignInMethod = MethodPreregistered
	}
	if srv.AuthorizationServer != "" && s.auth.Published(srv.ID) {
		out.Note = unusedIssuerNote
	}
	switch why := view.SignInError; {
	case view.Unavailable != "":
		// The store or the upstream says more than any sign-in state.
	case srv.APIKey != "" && held.keySet:
		out.SignInState = StateKeySet
	case srv.APIKey != "":
		out.SignInState, out.Next = StateNeedsAPIKey, "coatcheck server edit --server "+srv.Name+" --api-key"
	case view.SignedIn:
		out.SignInState = StateSignedIn
		// The method its file records. A pre-registered sign-in whose
		// client_id changed or went since shows the next sign-in's, as a
		// signed-out server does: none until discovery says which.
		switch client, preregistered := s.auth.SignedInAs(srv.ID); {
		case preregistered:
		case client == auth.ClientMetadataURL:
			out.SignInMethod = MethodDocument
		case client != "":
			out.SignInMethod = MethodRegistered
		}
	case view.SignInOffered:
		out.SignInOffered = true
	case view.Available:
		out.SignInMethod = MethodNone
	case view.Checking:
	default:
		out.SignInState, out.Next = signInNext(srv, why)
	}
	return out
}

// The causes, as auth words them, of failed sign-ins that a client secret
// set again may fix.
const (
	causeIssuerChanged = "authorization server changed"
	causeTokenRefused  = "token request refused"
)

// signInNext is the state a failed sign-in, or none, leaves srv in, and
// the change to its config that the next sign-in needs, if any.
func signInNext(srv *config.Server, why *auth.Error) (state, next string) {
	edit := "coatcheck server edit --server " + srv.Name
	switch {
	case why == nil:
	case why.Cause == auth.NeedsClientID:
		return StateNeedsClientID, edit + " --client-id ID"
	case why.Cause == auth.NoSignInMetadata:
		return StateNeedsMetadata, edit + " --authorization-server URL"
	case secretFixes(srv.ClientID, why):
		return StateSignedOut, edit + " --client-secret"
	}
	return StateSignedOut, ""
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
	_, next := signInNext(srv, why)
	if next == "" || strings.Contains(why.Detail, "next: ") {
		return why
	}
	detail := why.Detail
	if refusedClient(why) {
		detail += ": the client secret may be missing or wrong"
	}
	return &auth.Error{Cause: why.Cause, Detail: detail + "; next: " + next}
}

// ServerChange is a server after set_server or duplicate_server, and what
// the change did.
type ServerChange struct {
	ServerStatus
	Changed   bool   `json:"changed"`             // anything differs, or a folder was read again
	SignedOut bool   `json:"signedOut,omitempty"` // it had a sign-in and has none now
	Warning   string `json:"warning,omitempty"`   // what a change that was saved left undone
}

// ProfileChange is a profile after set_profile, and whether anything differs.
type ProfileChange struct {
	config.Profile
	Changed bool `json:"changed"`
}

// Removed names what remove_server or remove_profile removed.
type Removed struct {
	Result  string `json:"result"` // removed
	ID      string `json:"id"`
	Name    string `json:"name"`
	Warning string `json:"warning,omitempty"` // what a change that was saved left undone
}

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

func (s *Server) statusData() Status {
	cfg := s.config()
	var recheck []string // upstreams that were unavailable
	s.mu.RLock()
	configError, restart := s.configError, s.restart
	s.mu.RUnlock()
	out := Status{Listen: cfg.Listen, Admin: cfg.Base() + "/v1/admin/mcp", Config: s.configPath, ConfigError: configError, Restart: restart, State: config.StateDir(s.configPath), Profiles: []config.Profile{}, Servers: []ServerStatus{}}
	for _, profile := range cfg.Profiles {
		out.Profiles = append(out.Profiles, *profile)
	}
	// Names sort as the UI sorts them, numbers by value: svc-2 before svc-10.
	order := collate.New(language.Und, collate.Numeric)
	sort.Slice(out.Profiles, func(i, j int) bool { return order.CompareString(out.Profiles[i].Name, out.Profiles[j].Name) < 0 })
	for _, srv := range cfg.Servers {
		view := ServerStatus{ID: srv.ID, Name: srv.Name, Transport: srv.Transport(), URL: srv.URL, Dir: srv.Dir, Command: srv.Command, Env: srv.Env, Cwd: srv.Cwd,
			Icon: srv.Icon, Profiles: cfg.ProfilesOf(srv), Endpoint: cfg.Endpoint(srv)}
		if host := icons.Host(srv.URL); host != "" && s.icons != nil && (srv.Icon == "" || srv.Icon == "auto") {
			if version := s.icons.Version(host); version != "" {
				view.Favicon = "/v1/icons/" + host + "?v=" + version
			}
		}
		s.mu.RLock()
		upstream, checked := s.upstreams[srv.URL]
		view.Checking = oauthChecked(srv) && !checked && s.checking[srv.URL] != nil
		if failed, ok := s.failed[srv.ID]; ok && srv.APIKey == "" {
			view.SignInError = failed.Err
		}
		s.mu.RUnlock()
		var held held
		if srv.URL != "" {
			held = s.held(srv)
		}
		if view.SignInError == nil {
			view.SignInError = held.refused
		}
		switch {
		case srv.Command != "":
			run := s.stdio.State(srv.ID)
			view.Checking, view.Stderr = run.Checking, run.Stderr
			if !run.Checking {
				view.Unavailable, view.Available = run.Trouble, run.Trouble == ""
			}
		case srv.Dir != "":
			view.Available = srv.Skills != nil
			view.Unavailable = srv.SkillsError
			if srv.Skills != nil {
				view.Skipped = srv.Skills.Skipped()
			}
		case cfg.Self(srv.URL):
			view.Unavailable = config.ErrSelf.Error()
		case held.err != nil:
			view.Unavailable = "credential store unavailable"
		case srv.APIKey != "":
			// Its key, not an OAuth check, says what it needs: signInView.
		case held.signedIn:
			view.SignedIn = true
			view.NoRefreshToken = s.auth.NoRefreshToken(srv.ID)
		case checked && upstream == nil:
			view.Available = true
		case checked && upstream == auth.ErrSignInOffered:
			// A sign-in that failed or was ended is a fact, not an
			// inference: it shows as on any server.
			view.Available = view.SignInError == nil
			view.SignInOffered = view.Available
		case checked && !errors.Is(upstream, auth.ErrSignedOut):
			view.Unavailable = upstream.Error()
			recheck = append(recheck, srv.URL)
		}
		if srv.URL != "" && !cfg.Self(srv.URL) {
			view.SignInView = s.signInView(srv, view, held)
		}
		view.State = view.state()
		out.Servers = append(out.Servers, view)
	}
	sort.Slice(out.Servers, func(i, j int) bool { return order.CompareString(out.Servers[i].Name, out.Servers[j].Name) < 0 })
	s.mu.Lock()
	for _, rawURL := range recheck {
		s.check(rawURL)
	}
	s.mu.Unlock()
	return out
}

// CheckUpstreams asks every upstream whether it needs a sign-in.
func (s *Server) CheckUpstreams() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, srv := range s.cfg.Servers {
		if oauthChecked(srv) {
			s.check(srv.URL)
		}
	}
}

// oauthChecked reports whether srv is a URL server whose upstream is asked
// whether it needs an OAuth sign-in: not one that sends an API key.
func oauthChecked(srv *config.Server) bool {
	return srv.URL != "" && srv.APIKey == ""
}

// swap switches to cfg and checks the URL of each server it adds, moves or
// stops sending an API key, whether or not another server is on that URL:
// a URL has one check result, which all its servers show.
func (s *Server) swap(cfg *config.Config) {
	s.mu.Lock()
	defer s.mu.Unlock()
	previous := s.cfg
	s.cfg = cfg
	for rawURL := range s.upstreams {
		if !proxied(cfg, rawURL) {
			delete(s.upstreams, rawURL)
		}
	}
	for _, srv := range cfg.Servers {
		if was := previous.Server(srv.ID); oauthChecked(srv) && (was == nil || was.URL != srv.URL || !oauthChecked(was)) {
			s.check(srv.URL)
		}
	}
	s.keepFailures(cfg)
}

// keepFailures drops the failures of servers that cfg no longer has as
// they were when their sign-in failed. The caller holds s.mu.
func (s *Server) keepFailures(cfg *config.Config) {
	kept := len(s.failed)
	for key, failed := range s.failed {
		if failed.Err == nil || !signsIn(cfg, key, failed) {
			delete(s.failed, key)
		}
	}
	if len(s.failed) != kept {
		s.saveNeeds()
	}
}

// saveNeeds writes the failures that only a change to a server's config
// fixes, needs client ID and needs sign-in metadata, to the state's
// needs.json, so a restart keeps them. The file mirrors s.failed, so they
// last as long there: until the server signs in or out, or its name, URL
// or sign-in fields change. The caller holds s.mu.
func (s *Server) saveNeeds() {
	needs := map[string]failedSignIn{}
	for id, failed := range s.failed {
		if failed.Err.Cause == auth.NeedsClientID || failed.Err.Cause == auth.NoSignInMetadata {
			needs[id] = failed
		}
	}
	data, err := json.Marshal(needs)
	if err == nil {
		err = config.WriteFile(needsFile(s.configPath), data)
	}
	if err != nil {
		slog.Warn("could not save what sign-ins need", "error", err)
	}
}

// loadNeeds reads what saveNeeds wrote, for the servers cfg still has as
// they were. The caller holds s.mu, or s is not yet shared.
func (s *Server) loadNeeds(cfg *config.Config) {
	if data, err := os.ReadFile(needsFile(s.configPath)); err == nil && json.Unmarshal(data, &s.failed) == nil {
		s.keepFailures(cfg)
	}
}

// needsFile is where saveNeeds writes, in the state of the config at path.
func needsFile(path string) string {
	return filepath.Join(config.StateDir(path), "needs.json")
}

// signsIn reports whether cfg still has the server with this ID as it was
// when its sign-in failed: by that name, on that URL, with those sign-in
// fields.
func signsIn(cfg *config.Config, id string, failed failedSignIn) bool {
	srv := cfg.Server(id)
	return srv != nil && srv.Name == failed.Name && srv.URL != "" && srv.URL == failed.URL && reflect.DeepEqual(srv.SignIn, failed.SignIn)
}

// check asks rawURL to initialize without credentials, unless that is
// already running, and returns a channel closed when the check ends. The
// caller holds s.mu.
func (s *Server) check(rawURL string) <-chan struct{} {
	if done := s.checking[rawURL]; done != nil {
		return done
	}
	done := make(chan struct{})
	s.checking[rawURL] = done
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		err := s.auth.Check(ctx, rawURL)
		cancel()
		s.mu.Lock()
		delete(s.checking, rawURL)
		if proxied(s.cfg, rawURL) {
			s.upstreams[rawURL] = err
		}
		s.mu.Unlock()
		close(done)
	}()
	return done
}

// refused takes rawURL's answer of 401 to a call made without a token. A
// URL that offered a sign-in needs one now, on every server on it, until
// it is checked again: when a server is added on it or moved to it, or at
// a restart.
func (s *Server) refused(rawURL string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.upstreams[rawURL] == auth.ErrSignInOffered {
		s.upstreams[rawURL] = auth.ErrSignedOut
	}
}

func proxied(cfg *config.Config, rawURL string) bool {
	return slices.ContainsFunc(cfg.Servers, func(srv *config.Server) bool { return srv.URL != "" && srv.URL == rawURL })
}

// mutate applies change to a copy of the config on disk and saves it, which
// commits the change; only then is it swapped in. What it signs out follows
// from the file as read and as saved, never from the running config. A
// config file that is missing or does not load refuses every change. A
// server the change removes, or moves to an origin its sign-in is not for,
// is signed out once the save succeeds, and loses its secrets; stranded says
// a sign-in could not be deleted, and is then never read again.
func (s *Server) mutate(change func(*config.Config) error) (stranded bool, err error) {
	return s.mutateFile(func(c *config.Config, _ *string) error { return change(c) }, noSecrets)
}

// noSecrets is the step of a change that writes no secrets.
func noSecrets() {}

// mutateThen is mutate with saved, the change's secrets, run once the file
// is saved and in the same commit: no other change lands between the
// config and the secrets that belong to it.
func (s *Server) mutateThen(change func(*config.Config) error, saved func()) (stranded bool, err error) {
	return s.mutateFile(func(c *config.Config, _ *string) error { return change(c) }, saved)
}

// mutateFile is mutateThen with the file's listen address to change, since
// the running config keeps the address the daemon listens on.
func (s *Server) mutateFile(change func(c *config.Config, listen *string) error, saved func()) (stranded bool, err error) {
	defer afterCommit()
	s.commit.Lock()
	defer s.commit.Unlock()
	current := s.config()
	cfg, err := config.Reread(s.configPath)
	if err != nil {
		return false, err
	}
	afterRead()
	listen := cfg.Listen
	cfg.Listen = current.Listen
	keepSkills(cfg, current)
	before := proxiedURLs(cfg)
	if err := change(cfg, &listen); err != nil {
		return false, err
	}
	cfg.Listen = listen // the file keeps its own, even while the listener cannot move
	err = cfg.Save(s.configPath)
	cfg.Listen = current.Listen
	if err != nil {
		return false, err
	}
	s.wantListen(listen, current.Listen)
	after := proxiedURLs(cfg)
	for id, was := range before {
		// A folder server may have a sign-in file left by a hand edit.
		switch now, ok := after[id]; {
		case !ok || was != "" && now == "":
			stranded = s.auth.SignOut(id) != nil || stranded
			stranded = s.auth.ForgetSecrets(id) != nil || stranded
		case was != "" && vault.Origin(now) != vault.Origin(was):
			stranded = s.auth.Moved(id, now) != nil || stranded
		}
	}
	saved()
	s.apply(cfg)
	return stranded, nil
}

// proxiedURLs is the URL of each server cfg proxies, by ID, and "" for
// each folder or stdio server.
func proxiedURLs(cfg *config.Config) map[string]string {
	urls := map[string]string{}
	for _, srv := range cfg.Servers {
		urls[srv.ID] = srv.URL
	}
	return urls
}

// afterRead runs between reading the config and saving a change; tests edit the file there.
var afterRead = func() {}

// afterCommit runs once a change's commit has ended, before its caller
// goes on; tests run another change there.
var afterCommit = func() {}

// afterSwap runs once a config is swapped in, before apply returns; tests
// call a server there.
var afterSwap = func() {}

// apply switches to cfg, which the config file holds. The caller holds s.commit.
func (s *Server) apply(cfg *config.Config) {
	s.configureAuth(cfg)
	s.stdio.Configure(commands(cfg))
	s.swap(cfg)
	afterSwap()
	s.mu.Lock()
	s.configError = ""
	s.mu.Unlock()
}

// keepSkills carries loaded skills over to folders that did not move and
// returns the servers of the others.
func keepSkills(cfg, current *config.Config) []*config.Server {
	var moved []*config.Server
	for _, srv := range cfg.Servers {
		if srv.Dir == "" {
			continue
		}
		if previous := current.Server(srv.ID); previous != nil && previous.Dir == srv.Dir {
			srv.Skills, srv.SkillsError = previous.Skills, previous.SkillsError
		} else {
			srv.SkillsError = "restart or save the server to read the folder"
			moved = append(moved, srv)
		}
	}
	return moved
}

// spa serves the embedded UI, falling back to index.html for client routes.
func spa(ui fs.FS) http.Handler {
	files := http.FileServerFS(ui)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
		path := strings.TrimPrefix(r.URL.Path, "/")
		if path != "" {
			if _, err := fs.Stat(ui, path); err == nil {
				files.ServeHTTP(w, r)
				return
			}
		}
		index, err := fs.ReadFile(ui, "index.html")
		if err != nil {
			http.Error(w, "coatcheck: web UI not built; next: make web", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(index)
	})
}

// icon serves the site icon of a configured HTTP server's host, and no other,
// to the daemon's own UI only: a page on another origin could otherwise tell
// configured hosts from the rest by whether the image loads.
func (s *Server) icon(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
		http.Error(w, "coatcheck: forbidden cross-origin request", http.StatusForbidden)
		return
	}
	host := r.PathValue("host")
	if s.icons == nil || !slices.ContainsFunc(s.config().Servers, func(srv *config.Server) bool { return icons.Host(srv.URL) == host }) {
		icons.NotFound(w)
		return
	}
	s.icons.Serve(w, r, host)
}

// ShowIcons fetches each HTTP server's site icon into the state folder, for
// rows whose icon is auto. In a test binary it does nothing, so no test that
// runs serve reaches a site; the icon tests give the cache a fake fetch.
func (s *Server) ShowIcons() {
	if testing.Testing() {
		return
	}
	s.icons = icons.New(filepath.Join(config.StateDir(s.configPath), "icons"))
}
