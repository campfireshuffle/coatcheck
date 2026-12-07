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
	for name, srv := range cfg.Servers {
		for _, account := range srv.Accounts {
			targets[proxy.Key(name, account)] = srv.URL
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
	api.HandleFunc("DELETE /api/servers/{server}", s.removeServer)
	api.HandleFunc("DELETE /api/servers/{server}/{account}", s.removeServer)
	api.HandleFunc("POST /api/login/{server}", s.login)
	api.HandleFunc("POST /api/login/{server}/{account}", s.login)
	api.HandleFunc("POST /api/logout/{server}", s.logout)
	api.HandleFunc("POST /api/logout/{server}/{account}", s.logout)
	mux.Handle("/api/", requireHeader(api))

	mux.Handle("/", root(&proxy.Proxy{Config: s.config, Auth: s.auth, Log: s.log}, spa(s.ui)))
	return s.guard(mux)
}

// root sends /{server}/{account}/mcp to the proxy and everything else to the UI.
// It is matched by hand because the pattern would overlap /api/ in ServeMux.
func root(mcp, ui http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		if len(parts) == 3 && parts[2] == "mcp" {
			r.SetPathValue("server", parts[0])
			r.SetPathValue("account", parts[1])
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

type accountView struct {
	Name        string `json:"name"`
	Endpoint    string `json:"endpoint"`
	SignedIn    bool   `json:"signedIn"`
	Unavailable string `json:"unavailable,omitempty"`
}
type serverView struct {
	Name     string        `json:"name"`
	URL      string        `json:"url"`
	Accounts []accountView `json:"accounts"`
}

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	cfg := s.config()
	out := struct {
		Listen  string       `json:"listen"`
		Servers []serverView `json:"servers"`
	}{Listen: cfg.Listen, Servers: []serverView{}}
	for name, srv := range cfg.Servers {
		view := serverView{Name: name, URL: srv.URL, Accounts: []accountView{}}
		for _, account := range srv.Accounts {
			signedIn, err := s.auth.State(proxy.Key(name, account))
			a := accountView{Name: account, Endpoint: cfg.Endpoint(name, account), SignedIn: signedIn}
			if err != nil {
				a.SignedIn = false
				a.Unavailable = "credential store unavailable: " + err.Error()
			}
			view.Accounts = append(view.Accounts, a)
		}
		sort.Slice(view.Accounts, func(i, j int) bool { return view.Accounts[i].Name < view.Accounts[j].Name })
		out.Servers = append(out.Servers, view)
	}
	sort.Slice(out.Servers, func(i, j int) bool { return out.Servers[i].Name < out.Servers[j].Name })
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
	var in struct{ Name, Account, URL string }
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if in.Account == "" {
		in.Account = "default"
	}
	s.mutate(w, func(c *config.Config) error { return c.SetServer(in.Name, in.Account, in.URL) })
}

func (s *Server) removeServer(w http.ResponseWriter, r *http.Request) {
	name, account := r.PathValue("server"), r.PathValue("account")
	s.mutate(w, func(c *config.Config) error {
		srv := c.Servers[name]
		if srv == nil || (account != "" && c.Server(name, account) == nil) {
			return errors.New("no such server/account")
		}
		remaining := []string{}
		for _, a := range srv.Accounts {
			if account == "" || a == account {
				if err := s.auth.Logout(proxy.Key(name, a)); err != nil {
					return err
				}
			} else {
				remaining = append(remaining, a)
			}
		}
		if len(remaining) == 0 {
			delete(c.Servers, name)
		} else {
			srv.Accounts = remaining
		}
		return nil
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

func requestTarget(r *http.Request) string {
	target := r.PathValue("server")
	if a := r.PathValue("account"); a != "" {
		target += "/" + a
	}
	return target
}
func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	cfg := s.config()
	name, account, err := cfg.Resolve(requestTarget(r))
	if err != nil {
		http.Error(w, "no such server/account", http.StatusNotFound)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	err = s.auth.Login(ctx, proxy.Key(name, account), cfg.Server(name, account).URL)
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
	name, account, err := s.config().Resolve(requestTarget(r))
	if err != nil {
		http.Error(w, "no such server/account", http.StatusNotFound)
		return
	}
	if err := s.auth.Logout(proxy.Key(name, account)); err != nil {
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
