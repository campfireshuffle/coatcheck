package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/campfireshuffle/coatcheck/internal/auth"
	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/skills"
	"github.com/campfireshuffle/coatcheck/internal/vault"
)

// signInError says why a sign-in failed; the sign_in tool sends it as structured content.
type signInError struct{ why *auth.Error }

func (e signInError) Error() string { return "sign-in failed: " + e.why.Cause }

// failedSignIn is why a server's last sign-in to url failed.
type failedSignIn struct {
	url string
	err *auth.Error
}

func (s *Server) setServer(in SetServerInput) (ServerStatus, error) {
	var id, rawURL string
	err := s.mutate(func(c *config.Config) error {
		ref, definition := in.Server, &config.Server{Name: in.Name}
		if ref == "" {
			if c.Server(in.Name) != nil {
				return fmt.Errorf("server %s: name already used", in.Name)
			}
			ref, definition.Name = in.Name, ""
		} else if previous := c.Server(ref); previous == nil {
			return fmt.Errorf("no server %q", ref)
		} else {
			definition.URL, definition.Dir, definition.Icon = previous.URL, previous.Dir, previous.Icon
			definition.Skills, definition.SkillsError = previous.Skills, previous.SkillsError
		}
		definition.Icon = cmp.Or(in.Icon, definition.Icon)
		if in.URL != "" {
			definition.URL, definition.Dir, definition.Skills, definition.SkillsError = in.URL, "", nil, ""
		}
		if in.Dir != "" {
			// Saving reads the folder again. A new folder must load; the one
			// the server has may stay unavailable.
			set, err := skills.Load(in.Dir)
			if err != nil && definition.Dir != in.Dir {
				return err
			}
			definition.URL, definition.Dir, definition.Skills, definition.SkillsError = "", in.Dir, set, ""
			if err != nil {
				definition.SkillsError = err.Error()
			}
		}
		srv, err := c.ReplaceServer(ref, definition, in.Profiles)
		if err == nil {
			id, rawURL = srv.ID, srv.URL
		}
		return err
	})
	if err != nil {
		return ServerStatus{}, err
	}
	// Status right after an add says whether the server needs a sign-in.
	s.mu.RLock()
	done := s.checking[rawURL]
	s.mu.RUnlock()
	if done != nil {
		<-done
	}
	return s.view(id), nil
}

// duplicateServer copies a server, signed out, into the same profiles.
func (s *Server) duplicateServer(in DuplicateServerInput) (ServerStatus, error) {
	var id string
	err := s.mutate(func(c *config.Config) error {
		from := c.Server(in.Server)
		if from == nil {
			return fmt.Errorf("no server %q", in.Server)
		}
		name := cmp.Or(in.Name, freeName(c, from.Name))
		if c.Server(name) != nil {
			return fmt.Errorf("server %s: name already used", name)
		}
		copied := &config.Server{URL: from.URL, Dir: from.Dir, Icon: from.Icon, Skills: from.Skills, SkillsError: from.SkillsError}
		srv, err := c.ReplaceServer(name, copied, c.ProfilesOf(from))
		if err == nil {
			id = srv.ID
		}
		return err
	})
	if err != nil {
		return ServerStatus{}, err
	}
	return s.view(id), nil
}

// freeName is name-2, name-3 and so on: the first name no server has.
func freeName(c *config.Config, name string) string {
	base := strings.TrimRightFunc(name, func(r rune) bool { return r >= '0' && r <= '9' })
	if base == name || !strings.HasSuffix(base, "-") {
		base = name + "-"
	}
	for n := 2; ; n++ {
		if candidate := base + strconv.Itoa(n); c.Server(candidate) == nil {
			return candidate
		}
	}
}

// view is the status of the server with this ID.
func (s *Server) view(id string) ServerStatus {
	for _, v := range s.statusData().Servers {
		if v.ID == id {
			return v
		}
	}
	return ServerStatus{}
}

func (s *Server) removeServer(in ServerInput) (Result, error) {
	return Result{"removed"}, s.mutate(func(c *config.Config) error { return c.RemoveServer(in.Server) })
}

// link puts a server in a profile or takes it out; nothing else about it changes.
func (s *Server) link(in LinkInput) (Result, error) {
	err := s.mutate(func(c *config.Config) error {
		srv, p := c.Server(in.Server), c.Profile(in.Profile)
		if srv == nil {
			return fmt.Errorf("no server %q", in.Server)
		}
		if p == nil {
			return fmt.Errorf("no profile %q", in.Profile)
		}
		c.Link(p, srv, !in.Unlink)
		return nil
	})
	if in.Unlink {
		return Result{"unlinked"}, err
	}
	return Result{"linked"}, err
}

func (s *Server) setProfile(in SetProfileInput) (config.Profile, error) {
	var out config.Profile
	err := s.mutate(func(c *config.Config) error {
		ref, definition := in.Profile, config.Profile{Name: in.Name, Icon: in.Icon}
		if ref == "" {
			if c.Profile(in.Name) != nil {
				return errors.New("profile names must be unique lowercase letters, digits and dashes, not an ID")
			}
			ref = in.Name
		} else if previous := c.Profile(ref); previous == nil {
			return fmt.Errorf("no profile %q", ref)
		} else {
			definition.Icon = cmp.Or(in.Icon, previous.Icon)
		}
		p, err := c.SetProfile(ref, definition)
		if err == nil {
			out = *p
		}
		return err
	})
	return out, err
}

// removeProfile deletes a profile; its servers stay, with their sign-ins.
func (s *Server) removeProfile(in ProfileInput) (Result, error) {
	return Result{"removed"}, s.mutate(func(c *config.Config) error {
		_, err := c.RemoveProfile(in.Profile)
		return err
	})
}

// export lists the servers in the chosen profiles, or all of them, as mcpServers entries.
func (s *Server) export(in ExportInput) (ExportResult, error) {
	cfg := s.config()
	var ids []string
	for _, ref := range in.Profiles {
		p := cfg.Profile(ref)
		if p == nil {
			return ExportResult{}, fmt.Errorf("no profile %q", ref)
		}
		ids = append(ids, p.ID)
	}
	out := ExportResult{MCPServers: map[string]ExportEntry{}}
	for _, srv := range cfg.Servers {
		if len(ids) == 0 || slices.ContainsFunc(cfg.ProfilesOf(srv), func(id string) bool { return slices.Contains(ids, id) }) {
			out.MCPServers[srv.Name] = ExportEntry{"http", cfg.Endpoint(srv)}
		}
	}
	return out, nil
}

func (s *Server) signIn(ctx context.Context, in ServerInput) (Result, error) {
	srv := s.config().Server(in.Server)
	if srv == nil {
		return Result{}, fmt.Errorf("no server %q", in.Server)
	}
	if srv.Dir != "" {
		return Result{"no sign-in needed"}, nil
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
		return Result{"no sign-in needed"}, nil
	}
	if err != nil {
		failed := &auth.Error{Cause: err.Error()}
		errors.As(err, &failed)
		slog.Warn("sign-in failed", "server", srv.Name, "cause", failed.Cause, "detail", failed.Detail)
		if ctx.Err() == nil {
			s.fail(srv.ID, srv.URL, failed) // a canceled sign-in is no failure to show
		}
		return Result{}, signInError{failed}
	}
	return Result{"signed in"}, nil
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

func (s *Server) signOut(in ServerInput) (Result, error) {
	srv := s.config().Server(in.Server)
	if srv == nil {
		return Result{}, fmt.Errorf("no server %q", in.Server)
	}
	if srv.Dir != "" {
		return Result{"no sign-in needed"}, nil
	}
	s.fail(srv.ID, srv.URL, nil)
	s.signInsMu.Lock()
	if cancel := s.signIns[srv.ID]; cancel != nil {
		(*cancel)()
	}
	s.signInsMu.Unlock()
	return Result{"signed out"}, s.mutateState(func(c *config.Config) error {
		if now := c.Server(srv.ID); now != nil {
			now.Credential = ""
		}
		return nil
	})
}
