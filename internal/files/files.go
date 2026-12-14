// Package files holds the file and path handling several packages share.
package files

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Replace swaps path for data in one rename, so readers see the old file or
// the new one, never part of either. See ReplaceWith.
func Replace(path string, mode fs.FileMode, data []byte) error {
	return ReplaceWith(path, mode, func(f *os.File) error {
		_, err := f.Write(data)
		return err
	})
}

// ReplaceWith writes a new file beside path with write, gives it mode, syncs
// it and renames it over path. Path's folder must exist. A failure leaves
// path as it was and no new file. The error is a *fs.PathError on path, so
// it never names the temporary file.
func ReplaceWith(path string, mode fs.FileMode, write func(*os.File) error) error {
	err := replace(path, mode, write)
	var failed *fs.PathError
	var renamed *os.LinkError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &failed):
		err = failed.Err
	case errors.As(err, &renamed):
		err = renamed.Err
	}
	return &fs.PathError{Op: "replace", Path: path, Err: err}
}

func replace(path string, mode fs.FileMode, write func(*os.File) error) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := write(tmp); err != nil {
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

// ExpandHome turns ~ and a leading ~/ into the home folder. Any other path,
// relative or not, comes back as it is.
func ExpandHome(path string) (string, error) {
	if path != "~" && !strings.HasPrefix(path, "~/") {
		return path, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, path[1:]), nil
}
