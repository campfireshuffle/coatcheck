package main

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLIWithUnavailableFolder(t *testing.T) {
	folder := filepath.Join(t.TempDir(), "missing")
	path := filepath.Join(t.TempDir(), "config.toml")
	body := "[[profiles]]\nid = '01938a6e-2b1c-7d4e-9f00-3f2a9c1d8e7b'\nname = 'work'\n[[servers]]\nid = '01938a6e-4c2d-7e5f-a011-9a8b7c6d5e4f'\nname = 'team'\ndir = '" + folder + "'\nprofiles = [{ id = '01938a6e-2b1c-7d4e-9f00-3f2a9c1d8e7b' }]\n"
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("COATCHECK_CONFIG", path)
	_, cfg, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server("team").Skills != nil || cfg.Server("team").SkillsError != "" {
		t.Fatal("CLI tried to load a skills folder")
	}
	_, cfg, err = loadServeConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server("team").Skills != nil || !strings.Contains(cfg.Server("team").SkillsError, "not found") {
		t.Fatal("startup did not retain folder failure")
	}
	for _, args := range [][]string{{"remove", "team"}, {"profile", "add", "other"}} {
		out, err := runCLI(args...)
		if err != nil || !strings.Contains(out, "daemon request:") {
			t.Errorf("%v = %q, %v", args, out, err)
		}
	}
}

func TestStatusShowsUnavailableReason(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	t.Setenv("COATCHECK_CONFIG", path)
	previous := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = previous })
	http.DefaultTransport = routeTransport(func(*http.Request) (*http.Response, error) {
		body := `{"servers":[{"name":"team","profiles":[{"name":"work","endpoint":"http://e","unavailable":"folder ~/team not found"}]}]}`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	stdout := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	err = status(nil)
	os.Stdout = stdout
	w.Close()
	out, _ := io.ReadAll(r)
	if err != nil || !strings.Contains(string(out), "folder ~/team not found") {
		t.Fatalf("status = %q, %v", out, err)
	}
}
