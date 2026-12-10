package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/skills"
)

// pollEvery is how often the config file and its symlink chain are checked.
var pollEvery = 250 * time.Millisecond

// quietFor is how long a change must hold before it is applied, so a save in
// several writes is read once.
var quietFor = 100 * time.Millisecond

// Watch applies edits to the config file made outside CoatCheck, by hand, by
// an editor or by a pull, until ctx ends. It polls each link on the way to
// the file and the file itself, so a save that renames a new file over the
// old one and a link pointed somewhere else are both seen. On first run, with
// nothing at the path, it writes the running config there, so every change
// has a file to read.
func (s *Server) Watch(ctx context.Context) error {
	if _, err := os.Lstat(s.configPath); errors.Is(err, os.ErrNotExist) {
		if err := s.config().Save(s.configPath); err != nil {
			return err
		}
	}
	applied := snapshot(s.configPath)
	go func() {
		tick := time.NewTicker(pollEvery)
		defer tick.Stop()
		var seen string
		var quiet <-chan time.Time
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if now := snapshot(s.configPath); now != applied && quiet == nil {
					seen, quiet = now, time.After(quietFor)
				}
			case <-quiet:
				quiet = nil
				now := snapshot(s.configPath)
				if now != seen {
					seen, quiet = now, time.After(quietFor)
					continue
				}
				applied = now
				s.reload()
				if s.reloaded != nil {
					s.reloaded()
				}
			}
		}
	}()
	return nil
}

// snapshot describes each link on the way from path to the config file and
// the file itself, so that any change to them gives a different string. Each
// link is read in the real folder it sits in, the way the kernel follows it,
// so a relative link inside a linked folder points where the kernel goes.
func snapshot(path string) string {
	var b strings.Builder
	for range 40 { // the kernel's own limit on links followed
		dir, err := filepath.EvalSymlinks(filepath.Dir(path))
		if err != nil {
			fmt.Fprintln(&b, path, "missing")
			return b.String()
		}
		path = filepath.Join(dir, filepath.Base(path))
		info, err := os.Lstat(path)
		if err != nil {
			fmt.Fprintln(&b, path, "missing")
			return b.String()
		}
		fmt.Fprintln(&b, path, identity(info))
		if info.Mode()&os.ModeSymlink == 0 {
			return b.String()
		}
		link, err := os.Readlink(path)
		if err != nil {
			return b.String()
		}
		if !filepath.IsAbs(link) {
			link = filepath.Join(dir, link)
		}
		path = filepath.Clean(link)
	}
	return b.String()
}

func identity(info os.FileInfo) string {
	st := info.Sys().(*syscall.Stat_t)
	return fmt.Sprint(st.Dev, st.Ino, info.Size(), info.ModTime().UnixNano())
}

// wantListen records that the file sets listen while the daemon runs on
// running, and logs it once, since only a restart can move the listener.
func (s *Server) wantListen(listen, running string) {
	restart := ""
	if listen != running {
		restart = "listen " + listen + ": restart to apply"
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
