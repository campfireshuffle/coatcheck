package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/skills"
)

// pollEvery is how often the config file is read.
var pollEvery = 250 * time.Millisecond

// quietFor is how long a change must hold before it is applied, so a save in
// several writes is read once.
var quietFor = 100 * time.Millisecond

// Watch applies edits to the config file made outside CoatCheck, by hand, by
// an editor or by a pull, until ctx ends. It compares what the path reads
// as, so a save that renames a new file over the old one and a link pointed
// somewhere else are both seen. On first run, with nothing at the path, it
// writes the running config there, so every change has a file to read.
func (s *Server) Watch(ctx context.Context) error {
	if _, err := os.Lstat(s.configPath); errors.Is(err, os.ErrNotExist) {
		if err := s.config().Save(s.configPath); err != nil {
			return err
		}
	}
	read := func() string {
		data, err := os.ReadFile(s.configPath)
		return fmt.Sprint(string(data), err)
	}
	applied := read()
	go func() {
		wait := pollEvery
		for seen := applied; ; {
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
			now := read()
			switch {
			case now == applied:
				wait = pollEvery
			case now != seen:
				wait = quietFor
			default: // it held for quietFor
				applied, wait = now, pollEvery
				s.reload()
				if s.reloaded != nil {
					s.reloaded()
				}
			}
			seen = now
		}
	}()
	return nil
}

// wantListen records that the file sets listen while the daemon runs on
// running, and logs it once, since only a restart can move the listener.
func (s *Server) wantListen(listen, running string) {
	restart := ""
	if listen != running {
		restart = listen
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if restart != "" && restart != s.restart {
		slog.Warn("restart to apply", "listen", listen)
	}
	s.restart = restart
}

// reload applies the config file. One that is missing or does not load leaves
// the running config as it is; why is logged once and shown in the status.
func (s *Server) reload() {
	s.commit.Lock()
	defer s.commit.Unlock()
	current := s.config()
	cfg, err := config.Reread(s.configPath)
	if err != nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.configError != err.Error() {
			slog.Warn("config not applied", "error", err)
			s.configError = err.Error()
		}
		return
	}
	s.wantListen(cfg.Listen, current.Listen)
	cfg.Listen = current.Listen // the listener cannot move
	for _, srv := range keepSkills(cfg, current) {
		srv.Skills, err = skills.Load(srv.Dir)
		srv.SkillsError = ""
		if err != nil {
			srv.SkillsError = err.Error()
		}
	}
	s.apply(cfg)
}
