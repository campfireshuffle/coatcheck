// Package server wires the proxy, OAuth callback, JSON API and web UI onto
// one loopback listener.
package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"maps"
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
)

// APIHeader must be sent on mutating REST requests. Browsers cannot add it cross-origin
// without a CORS preflight, which CoatCheck never grants.
const APIHeader = "X-Coatcheck"

type Server struct {
	configPath string
	ui         fs.FS

	commit sync.Mutex // serialises config changes, sign-ins and reloads
	mu     sync.RWMutex
	cfg    *config.Config
	// By URL of a server in cfg: what an unauthenticated initialize got, as
	// auth.Manager.Check returns it, and the checks still running.
	upstreams map[string]error
	checking  map[string]chan struct{}
	// By membership: why its last sign-in to a URL failed, until it signs in
	// or out, or the membership or its URL changes.
	failed map[string]failedSignIn

	signInsMu sync.Mutex
	signIns   map[string]*context.CancelFunc // by membership

	auth       *auth.Manager
	log        *activity.Log
	now        func() time.Time
	operations adminOperations
}

func New(configPath string, cfg *config.Config, ui fs.FS) *Server {
	s := &Server{
		configPath: configPath,
		ui:         ui,
		cfg:        cfg,
		upstreams:  map[string]error{},
		checking:   map[string]chan struct{}{},
		failed:     map[string]failedSignIn{},
		auth:       auth.NewManager("http://" + cfg.Listen + "/v1/oauth/callback"),
		log:        activity.NewLog(500),
		now:        time.Now,
		signIns:    map[string]*context.CancelFunc{},
	}
	s.configureAuth(cfg)
	s.operations = adminOperations{status: s.statusData, setServer: s.setServer, removeServer: s.deleteServer, signIn: s.signIn, signOut: s.signOut, setProfile: s.setProfile, removeProfile: s.removeProfile}
	return s
}

// configureAuth points sign-ins at the credentials cfg refers to.
func (s *Server) configureAuth(cfg *config.Config) {
	s.auth.Configure(credentials(cfg))
}

// credentials maps each credential cfg refers to to its server URL.
func credentials(cfg *config.Config) map[string]string {
	targets := map[string]string{}
	for _, srv := range cfg.Servers {
		for _, m := range srv.Profiles {
			if m.Credential != "" && srv.Dir == "" {
				targets[m.Credential] = srv.URL
			}
		}
	}
	return targets
}

func (s *Server) config() *config.Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/oauth/callback", s.auth.Callback)
	mux.HandleFunc("GET /v1/status", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, s.operations.status()) })
	mux.HandleFunc("GET /v1/activity", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, s.log.Recent()) })
	mux.Handle("POST /v1/reload", requireHeader(http.HandlerFunc(s.reload)))
	mux.Handle("PUT /v1/servers/{server}", requireHeader(http.HandlerFunc(s.addServer)))
	mux.Handle("DELETE /v1/servers/{server}", requireHeader(http.HandlerFunc(s.removeServer)))
	mux.Handle("POST /v1/sign-in/{profile}/{server}", requireHeader(http.HandlerFunc(s.login)))
	mux.Handle("POST /v1/sign-out/{profile}/{server}", requireHeader(http.HandlerFunc(s.logout)))
	admin := s.adminMCP()
	mux.Handle("/v1/admin/mcp", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if enabled := s.config().Admin; enabled != nil && !*enabled {
			http.NotFound(w, r)
			return
		}
		admin.ServeHTTP(w, r)
	}))
	mux.Handle("/api/", http.NotFoundHandler())
	mux.Handle("/oauth/callback", http.NotFoundHandler())

	mux.Handle("/v1/mcp/{profile}/{server}", s.mcp(&proxy.Proxy{Config: s.config, Auth: s.auth, Log: s.log, Now: s.now}))
	// Read-only discovery exposes endpoints, never credentials. Host/Origin guards
	// suffice; unlike mutations it needs no custom request header.
	mux.HandleFunc("GET /v1/profiles", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, s.operations.status().Profiles) })
	mux.HandleFunc("GET /v1/profiles/{profile}", s.profile)
	mux.Handle("PUT /v1/profiles/{profile}", requireHeader(http.HandlerFunc(s.putProfile)))
	mux.Handle("DELETE /v1/profiles/{profile}", requireHeader(http.HandlerFunc(s.deleteProfile)))
	mux.Handle("/v1/", http.NotFoundHandler())
	mux.Handle("/", root(spa(s.ui)))
	return s.guard(mux)
}

// mcp serves dir servers from their skills snapshot and proxies the rest.
func (s *Server) mcp(upstream http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		srv, profile := s.config().Route(r.PathValue("profile"), r.PathValue("server"))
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
		ev := activity.Event{Time: s.now(), Profile: profile.Name, Server: srv.Name, ProfileID: profile.ID, ServerID: srv.ID, HTTP: r.Method, Method: method, Tool: tool, Client: client}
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

// Old MCP routes must not fall back to the UI.
func root(ui http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		if len(parts) == 3 && parts[2] == "mcp" {
			http.NotFound(w, r)
			return
		}
		ui.ServeHTTP(w, r)
	})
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

func requireHeader(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(APIHeader) != "1" {
			http.Error(w, "missing "+APIHeader+" header", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// profileView is one server's membership in a profile.
type profileView struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Endpoint    string `json:"endpoint"`
	SignedIn    bool   `json:"signedIn"`
	Available   bool   `json:"available,omitempty"` // usable without sign-in
	Unavailable string `json:"unavailable,omitempty"`
	// Why the last sign-in failed.
	SignInError *auth.Error `json:"signInError,omitempty"`
	Clients     []string    `json:"clients,omitempty"`
}
type serverView struct {
	ID       string        `json:"id"`
	Name     string        `json:"name"`
	URL      string        `json:"url,omitempty"`
	Dir      string        `json:"dir,omitempty"`
	Icon     string        `json:"icon"`
	Profiles []profileView `json:"profiles"`
}

type endpointView struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Endpoint string `json:"endpoint"`
}
type profileEntityView struct {
	config.Profile
	Servers []endpointView `json:"servers"`
}

type statusView struct {
	Listen   string              `json:"listen"`
	Config   string              `json:"config"`
	Profiles []profileEntityView `json:"profiles"`
	Servers  []serverView        `json:"servers"`
}

func (s *Server) statusData() statusView {
	cfg := s.config()
	clients := map[string][]string{}
	now := s.now()
	for _, ev := range s.log.Recent() {
		age := now.Sub(ev.Time)
		if ev.Method != "initialize" || ev.Client == "" || ev.Status < 200 || ev.Status >= 300 || age < 0 || age > 10*time.Minute {
			continue
		}
		key := proxy.Key(ev.ProfileID, ev.ServerID)
		if !slices.Contains(clients[key], ev.Client) {
			clients[key] = append(clients[key], ev.Client)
		}
	}
	var recheck []string // upstreams that were unavailable
	out := statusView{Listen: cfg.Listen, Config: s.configPath, Profiles: []profileEntityView{}, Servers: []serverView{}}
	for _, profile := range cfg.Profiles {
		view := profileEntityView{Profile: *profile, Servers: []endpointView{}}
		for _, srv := range cfg.Servers {
			if srv.Membership(profile.ID) != nil {
				view.Servers = append(view.Servers, endpointView{ID: srv.ID, Name: srv.Name, Endpoint: cfg.Endpoint(srv, profile)})
			}
		}
		sort.Slice(view.Servers, func(i, j int) bool { return view.Servers[i].Name < view.Servers[j].Name })
		out.Profiles = append(out.Profiles, view)
	}
	// The fallback comes first, as the UI shows its servers before any group.
	sort.Slice(out.Profiles, func(i, j int) bool {
		a, b := out.Profiles[i].Name, out.Profiles[j].Name
		return b != config.Fallback && (a == config.Fallback || a < b)
	})
	for _, srv := range cfg.Servers {
		view := serverView{ID: srv.ID, Name: srv.Name, URL: srv.URL, Dir: srv.Dir, Icon: srv.Icon, Profiles: []profileView{}}
		for _, m := range srv.Profiles {
			profile := cfg.Profile(m.ID)
			key := proxy.Key(profile.ID, srv.ID)
			names := clients[key]
			sort.Strings(names)
			membership := profileView{ID: profile.ID, Name: profile.Name, Endpoint: cfg.Endpoint(srv, profile), Clients: names}
			s.mu.RLock()
			upstream, checked := s.upstreams[srv.URL]
			if failed, ok := s.failed[key]; ok && failed.url == srv.URL {
				membership.SignInError = failed.err
			}
			s.mu.RUnlock()
			signedIn, err := s.auth.State(m.Credential)
			switch {
			case srv.Dir != "":
				membership.Available = srv.Skills != nil
				membership.Unavailable = srv.SkillsError
			case cfg.Self(srv.URL):
				membership.Unavailable = config.ErrSelf.Error()
			case err != nil:
				membership.Unavailable = "credential store unavailable"
			case signedIn:
				membership.SignedIn = true
			case checked && upstream == nil:
				membership.Available = true
			case checked && !errors.Is(upstream, auth.ErrSignedOut):
				membership.Unavailable = upstream.Error()
				recheck = append(recheck, srv.URL)
			}
			view.Profiles = append(view.Profiles, membership)
		}
		sort.Slice(view.Profiles, func(i, j int) bool { return view.Profiles[i].Name < view.Profiles[j].Name })
		out.Servers = append(out.Servers, view)
	}
	sort.Slice(out.Servers, func(i, j int) bool { return out.Servers[i].Name < out.Servers[j].Name })
	s.mu.Lock()
	for _, rawURL := range recheck {
		s.check(rawURL)
	}
	s.mu.Unlock()
	return out
}

func (s *Server) profile(w http.ResponseWriter, r *http.Request) {
	profile := s.config().Profile(r.PathValue("profile"))
	if profile == nil {
		http.NotFound(w, r)
		return
	}
	for _, view := range s.operations.status().Profiles {
		if view.ID == profile.ID {
			writeJSON(w, view)
			return
		}
	}
	http.NotFound(w, r)
}

func (s *Server) putProfile(w http.ResponseWriter, r *http.Request) {
	var in setProfileInput
	if !decodeOne(w, r, &in) {
		return
	}
	in.Profile = r.PathValue("profile")
	respond(w, nil, s.operations.setProfile(in))
}

func (s *Server) deleteProfile(w http.ResponseWriter, r *http.Request) {
	respond(w, nil, s.operations.removeProfile(profileInput{Profile: r.PathValue("profile")}))
}

// decodeOne reads exactly one JSON object with known fields.
func decodeOne(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return false
	}
	var extra any
	if dec.Decode(&extra) != io.EOF {
		http.Error(w, "expected one JSON object", http.StatusBadRequest)
		return false
	}
	return true
}

func (s *Server) reload(w http.ResponseWriter, r *http.Request) {
	s.commit.Lock()
	defer s.commit.Unlock()
	cfg, err := config.Load(s.configPath)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	cfg.Listen = s.config().Listen // the listener cannot move while running
	s.configureAuth(cfg)
	s.swap(cfg)
	w.WriteHeader(http.StatusNoContent)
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

// signsIn reports whether cfg still has the membership key on rawURL.
func signsIn(cfg *config.Config, key, rawURL string) bool {
	for _, srv := range cfg.Servers {
		if srv.URL != rawURL || srv.Dir != "" {
			continue
		}
		for _, m := range srv.Profiles {
			if proxy.Key(m.ID, srv.ID) == key {
				return true
			}
		}
	}
	return false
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

func (s *Server) addServer(w http.ResponseWriter, r *http.Request) {
	var in setServerInput
	if !decodeOne(w, r, &in) {
		return
	}
	in.Server = r.PathValue("server")
	respond(w, nil, s.operations.setServer(in))
}

func (s *Server) removeServer(w http.ResponseWriter, r *http.Request) {
	respond(w, nil, s.operations.removeServer(targetInput{Server: r.PathValue("server"), Profile: r.URL.Query().Get("profile")}))
}

// mutate applies change to a copy of the on-disk config and saves it, which
// commits the change. Only then is it swapped in and are the sign-ins it
// dropped deleted.
func (s *Server) mutate(change func(*config.Config) error) error {
	s.commit.Lock()
	defer s.commit.Unlock()
	current := s.config()
	var before map[string]string
	cfg, err := config.Read(s.configPath)
	if err == nil {
		before = credentials(cfg)
		cfg.Listen = current.Listen
		keepSkills(cfg, current)
		err = change(cfg)
	}
	if err == nil {
		err = cfg.Save(s.configPath)
	}
	if err != nil {
		return err
	}
	s.configureAuth(cfg)
	s.swap(cfg)
	s.auth.Forget(slices.Collect(maps.Keys(before)))
	return nil
}

// keepSkills carries loaded skills over to folders that did not move.
func keepSkills(cfg, current *config.Config) {
	for _, srv := range cfg.Servers {
		if srv.Dir == "" {
			continue
		}
		if previous := current.Server(srv.ID); previous != nil && previous.Dir == srv.Dir {
			srv.Skills, srv.SkillsError = previous.Skills, previous.SkillsError
		} else {
			srv.SkillsError = "reload to load folder"
		}
	}
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	out, err := s.operations.signIn(r.Context(), targetInput{Server: r.PathValue("server"), Profile: r.PathValue("profile")})
	respond(w, out, err)
}
func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	respond(w, nil, s.operations.signOut(targetInput{Server: r.PathValue("server"), Profile: r.PathValue("profile")}))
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

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}
