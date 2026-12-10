package config

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// StateDir is where CoatCheck keeps what it records for the config at path
// and never syncs: COATCHECK_STATE, or for the default config
// $XDG_STATE_HOME/coatcheck (~/.local/state/coatcheck), or for any other
// config a state folder beside it, so a throwaway config never touches the
// real sign-ins.
func StateDir(path string) string {
	if dir := os.Getenv("COATCHECK_STATE"); dir != "" {
		return dir
	}
	if standard, err := defaultPath(); err != nil || filepath.Clean(path) != standard {
		return filepath.Join(filepath.Dir(path), "state")
	}
	dir, _ := xdg("XDG_STATE_HOME", ".local/state") // the default path already found the home folder
	return dir
}

// Sessions is the folder of sign-ins for the config at path: one encrypted
// file per server, named by its ID.
func Sessions(path string) string {
	return filepath.Join(StateDir(path), "sessions")
}

// DaemonFile is where the daemon for the config at path holds its lock and
// writes the address it listens on.
func DaemonFile(path string) string {
	return filepath.Join(StateDir(path), "daemon")
}

// writeFile replaces path atomically, through a symlink to its target, keeping
// the file's mode. Unchanged contents are not written. A symlink to nothing is
// refused, never replaced. An error names path, never the temporary file.
func writeFile(path string, data []byte) error {
	if err := replace(path, data); err != nil {
		var failed *fs.PathError
		var renamed *os.LinkError
		switch {
		case errors.As(err, &failed):
			err = failed.Err
		case errors.As(err, &renamed):
			err = renamed.Err
		}
		return fmt.Errorf("save %s: %w", path, err)
	}
	return nil
}

func replace(path string, data []byte) error {
	target, err := filepath.EvalSymlinks(path)
	if err == nil {
		path = target
	} else if info, lerr := os.Lstat(path); lerr == nil && info.Mode()&fs.ModeSymlink != 0 {
		return err
	}
	mode := fs.FileMode(0o600)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
		if current, err := os.ReadFile(path); err == nil && bytes.Equal(current, data) {
			return nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
