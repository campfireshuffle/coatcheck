// Package server wires the MCP endpoints, the admin MCP, the OAuth callback
// and the web UI onto one loopback listener.
package server

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/campfireshuffle/coatcheck/internal/activity"
	"github.com/campfireshuffle/coatcheck/internal/auth"
	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/proxy"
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
	// By server ID: why its last sign-in to a URL failed, until it signs in
	// or out, or the server or its URL changes.
	failed map[string]failedSignIn

	signInsMu sync.Mutex
	signIns   map[string]*context.CancelFunc // by server ID

	auth *auth.Manager
	log  *activity.Log
	now  func() time.Time
}

func New(configPath string, cfg *config.Config, ui fs.FS) *Server {
	s := &Server{
		configPath: configPath,
		ui:         ui,
		cfg:        cfg,
		upstreams:  map[string]error{},
		checking:   map[string]chan struct{}{},
		failed:     map[string]failedSignIn{},
		auth:       auth.NewManager("http://"+cfg.Listen+"/v1/oauth/callback", vault.NewStore(config.Sessions(configPath))),
		log:        activity.NewLog(500),
		now:        time.Now,
		signIns:    map[string]*context.CancelFunc{},
	}
	s.configureAuth(cfg)
	return s
}

// configureAuth keeps the sign-ins of cfg's URL servers, at their origins.
func (s *Server) configureAuth(cfg *config.Config) {
	targets := map[string]string{}
	for _, srv := range cfg.Servers {
		if srv.Dir == "" {
			targets[srv.ID] = srv.URL
		}
	}
	s.auth.Configure(targets)
}

// Close lets the sign-in refreshes in flight save their tokens, until ctx ends.
func (s *Server) Close(ctx context.Context) error { return s.auth.Close(ctx) }

func (s *Server) config() *config.Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/oauth/callback", s.auth.Callback)
	mux.Handle("/v1/admin/mcp", s.adminMCP())
	mux.Handle("/v1/mcp/{server}", s.mcp(&proxy.Proxy{Config: s.config, Auth: s.auth, Log: s.log, Now: s.now}))
	mux.Handle("/v1/", http.NotFoundHandler())
	mux.Handle("/", spa(s.ui))
	return s.guard(mux)
}

// mcp serves dir servers from their skills snapshot and proxies the rest.
func (s *Server) mcp(upstream http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		srv := s.config().Route(r.PathValue("server"))
		if srv == nil || srv.Dir == "" {
			upstream.ServeHTTP(w, r)
			return
		}
		if srv.Skills == nil {
			http.Error(w, srv.SkillsError, http.StatusServiceUnavailable)
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		method, tool, client := activity.Peek(body)
		ev := activity.Event{Time: s.now(), Server: srv.Name, ServerID: srv.ID, HTTP: r.Method, Method: method, Tool: tool, Client: client}
		start := time.Now()
		rec := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		srv.Skills.ServeHTTP(rec, r)
		ev.Status, ev.Duration = rec.status, time.Since(start).Milliseconds()
		s.log.Add(ev)
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

// guard rejects requests that did not come from this machine's own origin,
// which blocks DNS rebinding and drive-by requests from web pages.
func (s *Server) guard(next http.Handler) http.Handler {
	listen := s.config().Listen
	_, port, _ := net.SplitHostPort(listen)
	hosts := map[string]bool{listen: true, "127.0.0.1:" + port: true, "localhost:" + port: true}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !hosts[r.Host] {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		if o := r.Header.Get("Origin"); o != "" && !hosts[strings.TrimPrefix(o, "http://")] {
			http.Error(w, "forbidden origin", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

type ServerStatus struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	URL         string   `json:"url,omitempty"`
	Dir         string   `json:"dir,omitempty"`
	Icon        string   `json:"icon"`
	Profiles    []string `json:"profiles"` // profile IDs
	Endpoint    string   `json:"endpoint"`
	SignedIn    bool     `json:"signedIn"`
	Available   bool     `json:"available,omitempty"` // usable without sign-in
	Unavailable string   `json:"unavailable,omitempty"`
	Checking    bool     `json:"checking,omitempty"` // asking the upstream whether it needs a sign-in
	// Skills the folder holds but does not serve, each as "folder: reason".
	Skipped []string `json:"skipped,omitempty"`
	// Why the last sign-in failed, or why the authorization server ended it.
	SignInError *auth.Error `json:"signInError,omitempty"`
	Clients     []string    `json:"clients,omitempty"`
	Warning     string      `json:"warning,omitempty"` // what a change that was saved left undone
}

type Status struct {
	Listen string `json:"listen"`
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
	clients := map[string][]string{}
	now := s.now()
	for _, ev := range s.log.Recent() {
		age := now.Sub(ev.Time)
		if ev.Method != "initialize" || ev.Client == "" || ev.Status < 200 || ev.Status >= 300 || age < 0 || age > 10*time.Minute {
			continue
		}
		if !slices.Contains(clients[ev.ServerID], ev.Client) {
			clients[ev.ServerID] = append(clients[ev.ServerID], ev.Client)
		}
	}
	var recheck []string // upstreams that were unavailable
	s.mu.RLock()
	configError, restart := s.configError, s.restart
	s.mu.RUnlock()
	out := Status{Listen: cfg.Listen, Config: s.configPath, ConfigError: configError, Restart: restart, State: config.StateDir(s.configPath), Profiles: []config.Profile{}, Servers: []ServerStatus{}}
	for _, profile := range cfg.Profiles {
		out.Profiles = append(out.Profiles, *profile)
	}
	// Names sort as the UI sorts them, numbers by value: svc-2 before svc-10.
	order := collate.New(language.Und, collate.Numeric)
	sort.Slice(out.Profiles, func(i, j int) bool { return order.CompareString(out.Profiles[i].Name, out.Profiles[j].Name) < 0 })
	for _, srv := range cfg.Servers {
		names := clients[srv.ID]
		sort.Strings(names)
		view := ServerStatus{ID: srv.ID, Name: srv.Name, URL: srv.URL, Dir: srv.Dir, Icon: srv.Icon, Profiles: cfg.ProfilesOf(srv), Endpoint: cfg.Endpoint(srv), Clients: names}
		s.mu.RLock()
		upstream, checked := s.upstreams[srv.URL]
		view.Checking = !checked && s.checking[srv.URL] != nil
		if failed, ok := s.failed[srv.ID]; ok && failed.url == srv.URL {
			view.SignInError = failed.err
		}
		s.mu.RUnlock()
		signedIn, refused, err := s.auth.State(srv.ID)
		if view.SignInError == nil {
			view.SignInError = refused
		}
		switch {
		case srv.Dir != "":
			view.Available = srv.Skills != nil
			view.Unavailable = srv.SkillsError
			if srv.Skills != nil {
				view.Skipped = srv.Skills.Skipped()
			}
		case cfg.Self(srv.URL):
			view.Unavailable = config.ErrSelf.Error()
		case err != nil:
			view.Unavailable = "credential store unavailable"
		case signedIn:
			view.SignedIn = true
		case checked && upstream == nil:
			view.Available = true
		case checked && !errors.Is(upstream, auth.ErrSignedOut):
			view.Unavailable = upstream.Error()
			recheck = append(recheck, srv.URL)
		}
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
		if srv.Dir == "" {
			s.check(srv.URL)
		}
	}
}

// swap switches to cfg and checks the upstreams it adds.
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
		if srv.Dir == "" && !proxied(previous, srv.URL) {
			s.check(srv.URL)
		}
	}
	for key, failed := range s.failed {
		if !signsIn(cfg, key, failed.url) {
			delete(s.failed, key)
		}
	}
}

// signsIn reports whether cfg still has the server with this ID on rawURL.
func signsIn(cfg *config.Config, id, rawURL string) bool {
	srv := cfg.Server(id)
	return srv != nil && srv.Dir == "" && srv.URL == rawURL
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

func proxied(cfg *config.Config, rawURL string) bool {
	return slices.ContainsFunc(cfg.Servers, func(srv *config.Server) bool { return srv.Dir == "" && srv.URL == rawURL })
}

// mutate applies change to a copy of the config on disk and saves it, which
// commits the change; only then is it swapped in. What it signs out follows
// from the file as read and as saved, never from the running config. A
// config file that is
// missing or does not load refuses every change. A server the change removes,
// or moves to an origin its sign-in is not for, is signed out once the save
// succeeds; stranded says a sign-in could not be deleted, and is then never
// read again.
func (s *Server) mutate(change func(*config.Config) error) (stranded bool, err error) {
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
	kept := map[string]bool{}
	for _, srv := range cfg.Servers {
		kept[srv.ID] = false
	}
	before := proxiedURLs(cfg)
	if err := change(cfg); err != nil {
		return false, err
	}
	cfg.Listen = listen // the file keeps its own, even while the listener cannot move
	err = cfg.Save(s.configPath)
	cfg.Listen = current.Listen
	if err != nil {
		return false, err
	}
	for _, srv := range cfg.Servers {
		kept[srv.ID] = true
	}
	after := proxiedURLs(cfg)
	for id, ok := range kept {
		// A server hand-edited to a folder may still have a sign-in file.
		now, proxied := after[id]
		was, wasProxied := before[id]
		switch {
		case !ok || wasProxied && !proxied:
			stranded = s.auth.SignOut(id) != nil || stranded
		case wasProxied && vault.Origin(now) != vault.Origin(was):
			stranded = s.auth.Moved(id, now) != nil || stranded
		}
	}
	s.apply(cfg)
	return stranded, nil
}

// proxiedURLs is the URL of each server cfg proxies, by ID: the servers that
// can have a sign-in.
func proxiedURLs(cfg *config.Config) map[string]string {
	urls := map[string]string{}
	for _, srv := range cfg.Servers {
		if srv.Dir == "" {
			urls[srv.ID] = srv.URL
		}
	}
	return urls
}

// afterRead runs between reading the config and saving a change; tests edit the file there.
var afterRead = func() {}

// apply switches to cfg, which the config file holds. The caller holds s.commit.
func (s *Server) apply(cfg *config.Config) {
	s.configureAuth(cfg)
	s.swap(cfg)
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
			http.Error(w, "web UI not built; run: make web", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(index)
	})
}
