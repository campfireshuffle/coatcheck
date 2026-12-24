// Package files holds the file and path handling several packages share.
package files

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/renameio/v2"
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
	tmp, err := renameio.NewPendingFile(path, renameio.WithTempDir(filepath.Dir(path)), renameio.WithStaticPermissions(mode))
	if err == nil {
		defer tmp.Cleanup()
		if err = write(tmp.File); err == nil {
			err = tmp.CloseAtomicallyReplace()
		}
	}
	if err == nil {
		return nil
	}
	var failed *fs.PathError
	var renamed *os.LinkError
	if errors.As(err, &failed) {
		err = failed.Err
	} else if errors.As(err, &renamed) {
		err = renamed.Err
	}
	return &fs.PathError{Op: "replace", Path: path, Err: err}
}

// ExpandHome turns ~ and a leading ~/ into the home folder. Any other path,
// relative or not, comes back as it is.
func ExpandHome(path string) (string, error) {
	if path != "~" && !strings.HasPrefix(path, "~/") {
		return path, nil
	}
	home, err := os.UserHomeDir()
	return filepath.Join(home, path[1:]), err
}
