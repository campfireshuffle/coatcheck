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
	"golang.org/x/sys/unix"
)

// quietFor is how long the config file must stay quiet before an edit is applied,
// so a save in several writes is read once.
var quietFor = 100 * time.Millisecond

// Watch applies edits to the config file made outside CoatCheck, by hand, by
// an editor or by a pull, until ctx ends. It watches the file and every folder
// along its symlink chain with kqueue, so a save that renames a new file over
// the old one and a link pointed somewhere else are both seen. After each
// event it resolves the chain again and applies the file if the chain or the
// file changed. On first run, with nothing at the path, it writes the running
// config there, so every change has a file to read.
func (s *Server) Watch(ctx context.Context) error {
	if _, err := os.Lstat(s.configPath); errors.Is(err, os.ErrNotExist) {
		if err := s.config().Save(s.configPath); err != nil {
			return err
		}
	}
	kq, err := unix.Kqueue()
	if err != nil {
		return err
	}
	// The user event wakes the reader when ctx ends.
	wake := unix.Kevent_t{Filter: unix.EVFILT_USER, Flags: unix.EV_ADD | unix.EV_CLEAR}
	if _, err := unix.Kevent(kq, []unix.Kevent_t{wake}, nil, nil); err != nil {
		unix.Close(kq)
		return err
	}
	changed := make(chan struct{}, 1)
	go readEvents(kq, changed)
	w := &watches{kq: kq, fds: map[string]int{}}
	last := s.arm(w)
	go func() {
		var quiet <-chan time.Time
		for {
			select {
			case <-ctx.Done():
				w.close()
				wake.Flags, wake.Fflags = 0, unix.NOTE_TRIGGER
				unix.Kevent(kq, []unix.Kevent_t{wake}, nil, nil)
				return
			case <-changed:
				quiet = time.After(quietFor)
			case <-quiet:
				quiet = nil
				if now := s.arm(w); now != last {
					last = now
					s.reload()
					if s.reloaded != nil {
						s.reloaded()
					}
				}
			}
		}
	}()
	return nil
}

// readEvents signals changed for each kqueue event until the user event, then
// closes the queue.
func readEvents(kq int, changed chan<- struct{}) {
	defer unix.Close(kq)
	events := make([]unix.Kevent_t, 16)
	for {
		n, err := unix.Kevent(kq, nil, events, nil)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			slog.Warn("watching the config failed", "error", err)
			return
		}
		for _, ev := range events[:n] {
			if ev.Filter == unix.EVFILT_USER {
				return
			}
		}
		select {
		case changed <- struct{}{}:
		default:
		}
	}
}

// arm watches the config file and the folder of each link on its way there,
// dropping the watches of the last chain, and returns what to compare: the
// chain and the identity and size of the file it reaches.
func (s *Server) arm(w *watches) string {
	w.close()
	links := chain(s.configPath)
	file := links[len(links)-1]
	if real, err := filepath.EvalSymlinks(s.configPath); err == nil {
		file = real
	}
	for _, path := range append(links, file) {
		w.add(filepath.Dir(path))
	}
	w.add(file)
	info, err := os.Stat(s.configPath)
	if err != nil {
		return strings.Join(links, "\n")
	}
	st := info.Sys().(*syscall.Stat_t)
	return fmt.Sprint(strings.Join(links, "\n"), file, st.Dev, st.Ino, info.Size(), info.ModTime().UnixNano())
}

// chain lists path and each symlink target it leads to, in order.
func chain(path string) []string {
	out := []string{filepath.Clean(path)}
	for range 40 { // the kernel's own limit on links followed
		link, err := os.Readlink(path)
		if err != nil {
			break
		}
		if !filepath.IsAbs(link) {
			link = filepath.Join(filepath.Dir(path), link)
		}
		path = filepath.Clean(link)
		out = append(out, path)
	}
	return out
}

// watches holds one open file per watched path, by path.
type watches struct {
	kq  int
	fds map[string]int
}

// add watches path, or the nearest folder above it that exists, so a folder
// that is removed and made again is seen.
func (w *watches) add(path string) {
	for {
		if _, ok := w.fds[path]; ok {
			return
		}
		fd, err := unix.Open(path, unix.O_EVTONLY|unix.O_CLOEXEC, 0)
		if err == nil {
			ev := unix.Kevent_t{Ident: uint64(fd), Filter: unix.EVFILT_VNODE, Flags: unix.EV_ADD | unix.EV_CLEAR,
				Fflags: unix.NOTE_WRITE | unix.NOTE_EXTEND | unix.NOTE_ATTRIB | unix.NOTE_DELETE | unix.NOTE_RENAME | unix.NOTE_REVOKE}
			if _, err := unix.Kevent(w.kq, []unix.Kevent_t{ev}, nil, nil); err != nil {
				slog.Warn("could not watch the config", "path", path, "error", err)
			}
			w.fds[path] = fd
			return
		}
		parent := filepath.Dir(path)
		if parent == path {
			return
		}
		path = parent
	}
}

func (w *watches) close() {
	for path, fd := range w.fds {
		unix.Close(fd)
		delete(w.fds, path)
	}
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
