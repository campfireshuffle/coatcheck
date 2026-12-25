// Package server wires the MCP endpoints, the admin MCP, the OAuth callback
// and the web UI onto one listener.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"slices"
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
)

type Server struct {
	configPath string
	ui         fs.FS

	commit sync.Mutex // serialises config changes and reloads
	mu     sync.RWMutex
	cfg    *config.Config
	// Why the config file could not be applied, until it can.
	configError string
	// The listen address the file sets, in use after a restart.
	listen   string
	reloaded func() // runs after each reload by Watch; tests wait on it
	// By URL of a server in cfg: what an unauthenticated initialize got, as
	// auth.Manager.Check returns it, and the checks still running.
	upstreams map[string]error
	checking  map[string]chan struct{}
	// By server ID: why its last sign-in failed, until it signs in or out,
	// or the server's name, URL or sign-in fields change: only failures
	// signsIn keeps, for the server as cfg has it, are here.
	failed map[string]failedSignIn
	// The last name of each server and profile removed since the daemon
	// started, by ID, so a refusal can name it.
	gone map[string]string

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
		listen:     cfg.Listen,
		upstreams:  map[string]error{},
		checking:   map[string]chan struct{}{},
		failed:     map[string]failedSignIn{},
		gone:       map[string]string{},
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
		switch {
		case srv != nil && srv.Command != "":
			s.stdio.ServeHTTP(w, r, srv.ID)
		case srv == nil || srv.Dir == "":
			ctx, done := s.untilStop(r.Context())
			defer done()
			upstream.ServeHTTP(w, r.WithContext(ctx))
		case srv.Skills == nil:
			http.Error(w, "coatcheck: "+srv.Name+": "+srv.SkillsError, http.StatusServiceUnavailable)
		default:
			srv.Skills.ServeHTTP(w, r)
		}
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
//
// change gets the file's listen address apart, since the running config
// keeps the address the daemon listens on. saved, unless nil, writes the
// change's secrets once the file is saved and in the same commit: no other
// change lands between the config and the secrets that belong to it.
func (s *Server) mutate(change func(c *config.Config, listen *string) error, saved func()) (stranded bool, err error) {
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
	s.wantListen(listen)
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
	if saved != nil {
		saved()
	}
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

// apply switches to cfg, which the config file holds, and checks the URL of
// each server it adds, moves or stops sending an API key, whether or not
// another server is on that URL: a URL has one check result, which all its
// servers show. The caller holds s.commit.
func (s *Server) apply(cfg *config.Config) {
	s.configureAuth(cfg)
	s.stdio.Configure(commands(cfg))
	s.mu.Lock()
	previous := s.cfg
	s.cfg, s.configError = cfg, ""
	maps.DeleteFunc(s.upstreams, func(rawURL string, _ error) bool { return !proxied(cfg, rawURL) })
	for _, srv := range cfg.Servers {
		if was := previous.Server(srv.ID); oauthChecked(srv) && (was == nil || was.URL != srv.URL || !oauthChecked(was)) {
			s.check(srv.URL)
		}
	}
	for _, srv := range previous.Servers {
		if cfg.Server(srv.ID) == nil {
			s.gone[srv.ID] = srv.Name
		}
	}
	for _, p := range previous.Profiles {
		if cfg.Profile(p.ID) == nil {
			s.gone[p.ID] = p.Name
		}
	}
	s.keepFailures(cfg)
	s.mu.Unlock()
	afterSwap()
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
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
		name := strings.TrimPrefix(r.URL.Path, "/")
		if _, err := fs.Stat(ui, name); err != nil {
			name = "index.html"
		}
		if _, err := fs.Stat(ui, "index.html"); err != nil {
			http.Error(w, "coatcheck: web UI not built; next: make web", http.StatusNotFound)
			return
		}
		http.ServeFileFS(w, r, ui, name)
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
