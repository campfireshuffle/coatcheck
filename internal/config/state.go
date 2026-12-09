package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// State is what CoatCheck records for itself and never syncs: which sign-in
// each server uses, by server ID. The session files live next to it.
type State struct {
	Credentials map[string]string `json:"credentials"`
}

// StateDir is where the state for the config at path lives: COATCHECK_STATE,
// or for the default config $XDG_STATE_HOME/coatcheck (~/.local/state/coatcheck),
// or for any other config a state folder beside it, so a throwaway config
// never touches the real sign-ins.
func StateDir(path string) (string, error) {
	if dir := os.Getenv("COATCHECK_STATE"); dir != "" {
		return dir, nil
	}
	standard, err := defaultPath()
	if err != nil {
		return "", err
	}
	if filepath.Clean(path) != standard {
		return filepath.Join(filepath.Dir(path), "state"), nil
	}
	return xdg("XDG_STATE_HOME", ".local/state")
}

// Sessions is the folder of encrypted session files for the config at path.
func Sessions(path string) (string, error) {
	dir, err := StateDir(path)
	return filepath.Join(dir, "sessions"), err
}

// ReadState reads the state in dir. A missing file is an empty state.
func ReadState(dir string) (*State, error) {
	st := &State{Credentials: map[string]string{}}
	path := filepath.Join(dir, "state.json")
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, st); err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	if st.Credentials == nil {
		st.Credentials = map[string]string{}
	}
	for _, id := range st.Credentials {
		if !credentialPattern.MatchString(id) {
			return nil, fmt.Errorf("%s: credential %q is not an id from sign-in", path, id)
		}
	}
	return st, nil
}

func (st *State) save(dir string) error {
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(filepath.Join(dir, "state.json"), append(raw, '\n'))
}

// state is the sign-in each server in c uses. Entries of servers c no longer
// has are left out, so saving it prunes them.
func (c *Config) state() *State {
	st := &State{Credentials: map[string]string{}}
	for _, s := range c.Servers {
		if s.Credential != "" {
			st.Credentials[s.ID] = s.Credential
		}
	}
	return st
}

// attach gives each URL server its sign-in from st.
func (c *Config) attach(st *State) {
	for _, s := range c.Servers {
		if id, ok := st.Credentials[s.ID]; ok && s.Dir == "" {
			s.Credential = id
		}
	}
}

// writeFile replaces path atomically, through a symlink to its target, keeping
// the file's mode. Unchanged contents are not written.
func writeFile(path string, data []byte) error {
	if target, err := filepath.EvalSymlinks(path); err == nil {
		path = target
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
