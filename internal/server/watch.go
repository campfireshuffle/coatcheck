package server

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/skills"
	"github.com/fsnotify/fsnotify"
)

// quietFor is how long the config file must stay quiet before an edit is applied,
// so a save in several writes is read once.
var quietFor = 100 * time.Millisecond

// Watch applies edits to the config file made outside CoatCheck, by hand, by
// an editor or by a pull, until ctx ends. It watches the folders of the file
// and of its symlink target, so a save that renames a new file over the old
// one is seen too. On first run, with nothing at the path, it writes the
// running config there, so every change has a file to read.
func (s *Server) Watch(ctx context.Context) error {
	if _, err := os.Lstat(s.configPath); errors.Is(err, os.ErrNotExist) {
		if err := s.config().Save(s.configPath); err != nil {
			return err
		}
	}
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}
	files := s.watch(w, map[string]bool{})
	go func() {
		defer w.Close()
		var quiet <-chan time.Time
		for {
			select {
			case <-ctx.Done():
				return
			case ev := <-w.Events:
				if files[filepath.Clean(ev.Name)] {
					quiet = time.After(quietFor)
				}
			case err := <-w.Errors:
				slog.Warn("watching the config failed", "error", err)
			case <-quiet:
				quiet = nil
				s.reload()
				files = s.watch(w, files)
				if s.reloaded != nil {
					s.reloaded()
				}
			}
		}
	}()
	return nil
}

// watch adds the config file and its symlink target, which may have moved, to
// files and watches their folders. A target stays in files after it goes, so
// its return is seen.
func (s *Server) watch(w *fsnotify.Watcher, files map[string]bool) map[string]bool {
	files[filepath.Clean(s.configPath)] = true
	if target, err := filepath.EvalSymlinks(s.configPath); err == nil {
		files[target] = true
	}
	for path := range files {
		if err := w.Add(filepath.Dir(path)); err != nil {
			slog.Warn("could not watch the config", "path", path, "error", err)
		}
	}
	return files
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
