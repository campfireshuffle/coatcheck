// Package server wires the proxy, OAuth callback, JSON API and web UI onto
// one loopback listener.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/campfireshuffle/coatcheck/internal/activity"
	"github.com/campfireshuffle/coatcheck/internal/auth"
	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/proxy"
)

// APIHeader must be sent on API calls. Browsers cannot add it cross-origin
// without a CORS preflight, which coatcheck never grants.
const APIHeader = "X-Coatcheck"

type Server struct {
	configPath string
	ui         fs.FS

	mu  sync.RWMutex
	cfg *config.Config

	auth *auth.Manager
	log  *activity.Log
}

func New(configPath string, cfg *config.Config, ui fs.FS) *Server {
	s := &Server{
		configPath: configPath,
		ui:         ui,
		cfg:        cfg,
		auth:       auth.NewManager("http://" + cfg.Listen + "/oauth/callback"),
		log:        activity.NewLog(500),
	}
	s.configureAuth(cfg)
	return s
}

func (s *Server) configureAuth(cfg *config.Config) {
	targets := map[string]string{}
	for profile, p := range cfg.Profiles {
		for name, srv := range p.Servers {
			targets[proxy.Key(profile, name)] = srv.URL
		}
	}
	s.auth.Configure(targets)
}

func (s *Server) config() *config.Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /oauth/callback", s.auth.Callback)

	api := http.NewServeMux()
	api.HandleFunc("GET /api/status", s.status)
	api.HandleFunc("GET /api/activity", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, s.log.Recent()) })
	api.HandleFunc("POST /api/reload", s.reload)
	api.HandleFunc("POST /api/servers", s.addServer)
	api.HandleFunc("DELETE /api/servers/{profile}/{server}", s.removeServer)
	api.HandleFunc("POST /api/login/{profile}/{server}", s.login)
	api.HandleFunc("POST /api/logout/{profile}/{server}", s.logout)
	mux.Handle("/api/", requireHeader(api))

	mux.Handle("/", root(&proxy.Proxy{Config: s.config, Auth: s.auth, Log: s.log}, spa(s.ui)))
	return s.guard(mux)
}

// root sends /{profile}/{server}/mcp to the proxy and everything else to the UI.
// It is matched by hand because the pattern would overlap /api/ in ServeMux.
func root(mcp, ui http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		if len(parts) == 3 && parts[2] == "mcp" {
			r.SetPathValue("profile", parts[0])
			r.SetPathValue("server", parts[1])
			mcp.ServeHTTP(w, r)
			return
		}
		ui.ServeHTTP(w, r)
	})
}

// guard rejects requests that did not come from this machine's own origin,
// which blocks DNS rebinding and drive-by requests from web pages.
func (s *Server) guard(next http.Handler) http.Handler {
	_, port, _ := net.SplitHostPort(s.config().Listen)
	hosts := map[string]bool{"127.0.0.1:" + port: true, "localhost:" + port: true}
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

type serverView struct {
	Name     string `json:"name"`
	URL      string `json:"url"`
	Endpoint string `json:"endpoint"`
	SignedIn bool   `json:"signedIn"`
}

type profileView struct {
	Name    string       `json:"name"`
	Servers []serverView `json:"servers"`
}

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	cfg := s.config()
	out := struct {
		Listen   string        `json:"listen"`
		Profiles []profileView `json:"profiles"`
	}{Listen: cfg.Listen, Profiles: []profileView{}}
	for pname, p := range cfg.Profiles {
		pv := profileView{Name: pname, Servers: []serverView{}}
		for sname, srv := range p.Servers {
			signedIn, err := s.auth.State(proxy.Key(pname, sname))
			if err != nil {
				http.Error(w, "credential store unavailable: "+err.Error(), http.StatusServiceUnavailable)
				return
			}
			pv.Servers = append(pv.Servers, serverView{
				Name:     sname,
				URL:      srv.URL,
				Endpoint: "http://" + cfg.Listen + "/" + pname + "/" + sname + "/mcp",
				SignedIn: signedIn,
			})
		}
		sort.Slice(pv.Servers, func(i, j int) bool { return pv.Servers[i].Name < pv.Servers[j].Name })
		out.Profiles = append(out.Profiles, pv)
	}
	sort.Slice(out.Profiles, func(i, j int) bool { return out.Profiles[i].Name < out.Profiles[j].Name })
	writeJSON(w, out)
}

func (s *Server) reload(w http.ResponseWriter, r *http.Request) {
	cfg, err := config.Load(s.configPath)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	cfg.Listen = s.cfg.Listen // the listener cannot move while running
	s.configureAuth(cfg)
	s.cfg = cfg
	s.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) addServer(w http.ResponseWriter, r *http.Request) {
	var in struct{ Profile, Name, URL string }
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.mutate(w, func(c *config.Config) error { return c.SetServer(in.Profile, in.Name, in.URL) })
}

func (s *Server) removeServer(w http.ResponseWriter, r *http.Request) {
	profile, name := r.PathValue("profile"), r.PathValue("server")
	s.mutate(w, func(c *config.Config) error {
		if c.Server(profile, name) == nil {
			return errors.New("no such server")
		}
		delete(c.Profiles[profile].Servers, name)
		if len(c.Profiles[profile].Servers) == 0 {
			delete(c.Profiles, profile)
		}
		return s.auth.Logout(proxy.Key(profile, name))
	})
}

// mutate applies change to a copy of the on-disk config, saves it, and swaps it in.
func (s *Server) mutate(w http.ResponseWriter, change func(*config.Config) error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cfg, err := config.Load(s.configPath)
	if err == nil {
		cfg.Listen = s.cfg.Listen
		err = change(cfg)
	}
	if err == nil {
		err = cfg.Save(s.configPath)
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.configureAuth(cfg)
	s.cfg = cfg
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	profile, name := r.PathValue("profile"), r.PathValue("server")
	srv := s.config().Server(profile, name)
	if srv == nil {
		http.Error(w, "no such server", http.StatusNotFound)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	err := s.auth.Login(ctx, proxy.Key(profile, name), srv.URL)
	switch {
	case errors.Is(err, auth.ErrNoAuthNeeded):
		writeJSON(w, map[string]string{"result": "no sign-in needed"})
	case err != nil:
		http.Error(w, err.Error(), http.StatusBadGateway)
	default:
		writeJSON(w, map[string]string{"result": "signed in"})
	}
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	profile, name := r.PathValue("profile"), r.PathValue("server")
	if s.config().Server(profile, name) == nil {
		http.Error(w, "no such server", http.StatusNotFound)
		return
	}
	if err := s.auth.Logout(proxy.Key(profile, name)); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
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
