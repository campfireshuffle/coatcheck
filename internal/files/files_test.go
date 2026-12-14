package files

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReplace(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "file")
	os.WriteFile(path, []byte("old"), 0o600)
	before, _ := os.Stat(path)
	if err := Replace(path, 0o640, []byte("new")); err != nil {
		t.Fatal(err)
	}
	after, _ := os.Stat(path)
	if raw, _ := os.ReadFile(path); string(raw) != "new" || after.Mode().Perm() != 0o640 || os.SameFile(before, after) {
		t.Errorf("replaced: %q %v, same file %v", raw, after.Mode(), os.SameFile(before, after))
	}

	// A failed write leaves the file, no temporary one, and an error on path alone.
	err := ReplaceWith(path, 0o600, func(f *os.File) error {
		f.Write([]byte("ha"))
		return errors.New("disk full")
	})
	var failed *fs.PathError
	if !errors.As(err, &failed) || failed.Path != path || failed.Err.Error() != "disk full" {
		t.Errorf("error = %#v", err)
	}
	if raw, _ := os.ReadFile(path); string(raw) != "new" {
		t.Errorf("file after a failure: %q", raw)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("left behind: %v", entries)
	}

	missing := filepath.Join(dir, "none", "file")
	if err := Replace(missing, 0o600, nil); !errors.Is(err, fs.ErrNotExist) || strings.Contains(err.Error(), ".file-") {
		t.Errorf("missing folder: %v", err)
	}
}

func TestExpandHome(t *testing.T) {
	t.Setenv("HOME", "/home/me")
	for in, want := range map[string]string{"~": "/home/me", "~/a/b": "/home/me/a/b", "~/": "/home/me", "/abs": "/abs", "rel": "rel", "~other": "~other", "": ""} {
		if got, err := ExpandHome(in); err != nil || got != want {
			t.Errorf("ExpandHome(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}
