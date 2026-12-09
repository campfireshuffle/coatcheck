package server

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/campfireshuffle/coatcheck/internal/auth"
	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/skills"
	"github.com/campfireshuffle/coatcheck/internal/vault"
)

// Server names the target by name or ID; Name renames it. Profiles, names or
// IDs, replace the server's profiles; leaving it out keeps them.
type setServerInput struct {
	Server   string    `json:"server"`
	Name     string    `json:"name,omitempty"`
	URL      string    `json:"url,omitempty"`
	Dir      string    `json:"dir,omitempty"`
	Icon     string    `json:"icon,omitempty"`
	Profiles *[]string `json:"profiles,omitempty"`
}

type setProfileInput struct {
	Profile string `json:"profile"`
	Name    string `json:"name,omitempty"`
	Icon    string `json:"icon,omitempty"`
}

type profileInput struct {
	Profile string `json:"profile"`
}

type settingsInput struct {
	Admin bool `json:"admin"`
}

type targetInput struct {
	Server string `json:"server"`
}

type signInResult struct {
	Result string `json:"result"`
}

// Both transports resolve these functions at call time.
type adminOperations struct {
	status        func() statusView
	setServer     func(setServerInput) error
	removeServer  func(targetInput) error
	signIn        func(context.Context, targetInput) (*signInResult, error)
	signOut       func(targetInput) error
	setProfile    func(setProfileInput) error
	removeProfile func(profileInput) error
	setSettings   func(settingsInput) error
}

type operationError struct {
	status  int
	message string
}

func (e *operationError) Error() string { return e.message }

// signInError says why a sign-in failed; the REST API sends it as JSON.
type signInError struct{ why *auth.Error }

func (e signInError) Error() string { return "sign-in failed: " + e.why.Cause }

// failedSignIn is why a server's last sign-in to url failed.
type failedSignIn struct {
	url string
	err *auth.Error
}

func respond(w http.ResponseWriter, out any, err error) {
	if err != nil {
		status := http.StatusBadRequest
		var op *operationError
		if errors.As(err, &op) {
			status = op.status
		}
		var failed signInError
		if errors.As(err, &failed) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadGateway)
			json.NewEncoder(w).Encode(failed.why)
			return
		}
		http.Error(w, err.Error(), status)
		return
	}
	if out == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	writeJSON(w, out)
}

func (s *Server) setServer(in setServerInput) error {
	definition := &config.Server{Name: in.Name, URL: in.URL, Dir: in.Dir, Icon: in.Icon}
	var profiles []string
	if in.Profiles != nil {
		profiles = append([]string{}, *in.Profiles...)
	}
	err := s.mutate(func(c *config.Config) error {
		previous := c.Server(in.Server)
		if in.Dir != "" {
			if previous != nil && previous.Dir == in.Dir {
				definition.Skills, definition.SkillsError = previous.Skills, previous.SkillsError
			} else {
				var err error
				definition.Skills, err = skills.Load(in.Dir)
				if err != nil {
					return err
				}
			}
		}
		_, err := c.ReplaceServer(in.Server, definition, profiles)
		return err
	})
	if err != nil || in.URL == "" {
		return err
	}
	// Status right after an add says whether the server needs a sign-in.
	s.mu.RLock()
	done := s.checking[in.URL]
	s.mu.RUnlock()
	if done != nil {
		<-done
	}
	return nil
}

func (s *Server) deleteServer(in targetInput) error {
	return s.mutate(func(c *config.Config) error {
		if c.Server(in.Server) == nil {
			return errors.New("no such server")
		}
		return c.RemoveServer(in.Server)
	})
}

func (s *Server) setProfile(in setProfileInput) error {
	return s.mutate(func(c *config.Config) error {
		_, err := c.SetProfile(in.Profile, config.Profile{Name: in.Name, Icon: in.Icon})
		return err
	})
}

// removeProfile deletes a profile; its servers stay, with their sign-ins.
func (s *Server) removeProfile(in profileInput) error {
	return s.mutate(func(c *config.Config) error {
		_, err := c.RemoveProfile(in.Profile)
		return err
	})
}

// setSettings turns the admin MCP endpoint on or off; on is the default and is not written.
func (s *Server) setSettings(in settingsInput) error {
	return s.mutate(func(c *config.Config) error {
		c.Admin = nil
		if !in.Admin {
			c.Admin = &in.Admin
		}
		return nil
	})
}

func (s *Server) signIn(ctx context.Context, in targetInput) (*signInResult, error) {
	srv := s.config().Server(in.Server)
	if srv == nil {
		return nil, &operationError{http.StatusNotFound, "no such server"}
	}
	if srv.Dir != "" {
		return &signInResult{"no sign-in needed"}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	defer s.signingIn(srv.ID, cancel)()
	s.fail(srv.ID, srv.URL, nil)
	err := s.auth.Login(ctx, srv.URL, func(id string) error { return s.commitSignIn(ctx, srv, id) })
	if errors.Is(err, auth.ErrNoAuthNeeded) {
		s.mu.Lock()
		if proxied(s.cfg, srv.URL) {
			s.upstreams[srv.URL] = nil
		}
		s.mu.Unlock()
		return &signInResult{"no sign-in needed"}, nil
	}
	if err != nil {
		failed := &auth.Error{Cause: err.Error()}
		errors.As(err, &failed)
		slog.Warn("sign-in failed", "server", srv.Name, "cause", failed.Cause, "detail", failed.Detail)
		if ctx.Err() == nil {
			s.fail(srv.ID, srv.URL, failed) // a canceled sign-in is no failure to show
		}
		return nil, signInError{failed}
	}
	return &signInResult{"signed in"}, nil
}

// commitSignIn makes the saved state refer to credential id for srv, if srv
// still signs in to the same origin.
func (s *Server) commitSignIn(ctx context.Context, srv *config.Server, id string) error {
	return s.mutateState(func(c *config.Config) error {
		if ctx.Err() != nil {
			return errors.New("sign-in canceled")
		}
		now := c.Server(srv.ID)
		if now == nil || now.Dir != "" || vault.Origin(now.URL) != vault.Origin(srv.URL) {
			return errors.New("server changed during sign-in")
		}
		now.Credential = id
		return nil
	})
}

// fail records why key's sign-in to rawURL failed, or clears it when err is nil.
func (s *Server) fail(key, rawURL string, err *auth.Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err == nil {
		delete(s.failed, key)
		return
	}
	s.failed[key] = failedSignIn{rawURL, err}
}

// signingIn records a sign-in in progress until the returned function runs, so
// a sign-out can cancel it. A newer sign-in cancels an older one.
func (s *Server) signingIn(key string, cancel context.CancelFunc) func() {
	s.signInsMu.Lock()
	defer s.signInsMu.Unlock()
	if previous := s.signIns[key]; previous != nil {
		(*previous)()
	}
	own := &cancel
	s.signIns[key] = own
	return func() {
		s.signInsMu.Lock()
		defer s.signInsMu.Unlock()
		if s.signIns[key] == own {
			delete(s.signIns, key)
		}
	}
}

func (s *Server) signOut(in targetInput) error {
	srv := s.config().Server(in.Server)
	if srv == nil {
		return &operationError{http.StatusNotFound, "no such server"}
	}
	if srv.Dir != "" {
		return nil
	}
	s.fail(srv.ID, srv.URL, nil)
	s.signInsMu.Lock()
	if cancel := s.signIns[srv.ID]; cancel != nil {
		(*cancel)()
	}
	s.signInsMu.Unlock()
	return s.mutateState(func(c *config.Config) error {
		if now := c.Server(srv.ID); now != nil {
			now.Credential = ""
		}
		return nil
	})
}
