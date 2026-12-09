package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/zalando/go-keyring"
)

func folderConfig(t *testing.T, folder string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	body := "[[profiles]]\nid = '" + workID + "'\nname = 'work'\n[[servers]]\nid = '" + alphaID + "'\nname = 'team'\ndir = '" + folder + "'\nprofiles = [{ id = '" + workID + "' }]\n"
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func writeFolderSkill(t *testing.T, folder, description string) {
	t.Helper()
	path := filepath.Join(folder, "review", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("---\nname: review\ndescription: "+description+"\n---\n"), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestUnavailableFolderDoesNotBlockManagement(t *testing.T) {
	for _, kind := range []string{"missing", "empty", "invalid", "file"} {
		t.Run(kind, func(t *testing.T) {
			keyring.MockInitWithError(errors.New("keychain used"))
			defer keyring.MockInit()
			folder := filepath.Join(t.TempDir(), kind)
			if kind == "empty" {
				if err := os.Mkdir(folder, 0700); err != nil {
					t.Fatal(err)
				}
			}
			if kind == "invalid" {
				writeFolderSkill(t, folder, "")
			}
			if kind == "file" {
				if err := os.WriteFile(folder, []byte("not a folder"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			path := folderConfig(t, folder)
			cfg, err := config.Load(path)
			if err != nil {
				t.Fatal(err)
			}
			s := New(path, cfg, nil)
			if _, err := s.auth.State(workID + "/" + alphaID); err != nil {
				t.Fatalf("folder accessed credential store: %v", err)
			}
			h := s.Handler()
			checkUnavailable := func() {
				t.Helper()
				var st statusView
				w := credentialRequest(h, "GET", "/v1/status", "")
				if err := json.Unmarshal(w.Body.Bytes(), &st); err != nil {
					t.Fatal(err)
				}
				p := st.Servers[0].Profiles[0]
				if p.Available || p.SignedIn || p.Unavailable == "" || strings.Contains(p.Unavailable, "credential") {
					t.Fatalf("status = %+v", p)
				}
				w = credentialRequest(h, "POST", endpointPath(s.config(), "team", "work"), `{"jsonrpc":"2.0","id":1,"method":"skills/list"}`)
				if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), p.Unavailable) {
					t.Fatalf("MCP = %d %s", w.Code, w.Body)
				}
			}
			checkUnavailable()
			replacement, _ := json.Marshal(map[string]any{"dir": folder, "profiles": []string{"work"}, "icon": "S"})
			for _, request := range []struct{ method, path, body string }{
				{"PUT", "/v1/servers/team", string(replacement)},
				{"PUT", "/v1/profiles/other", `{"icon":"O"}`},
				{"POST", "/v1/sign-in/work/team", ""},
				{"POST", "/v1/sign-out/work/team", ""},
				{"POST", "/v1/reload", ""},
			} {
				w := credentialRequest(h, request.method, request.path, request.body)
				if w.Code < 200 || w.Code >= 300 {
					t.Fatalf("%s = %d %s", request.path, w.Code, w.Body)
				}
				checkUnavailable()
			}
			good := t.TempDir()
			writeFolderSkill(t, good, "Ready.")
			body, _ := json.Marshal(map[string]any{"dir": good, "profiles": []string{"work"}})
			if w := credentialRequest(h, "PUT", "/v1/servers/team", string(body)); w.Code != 204 {
				t.Fatalf("repoint = %d %s", w.Code, w.Body)
			}
			if p := s.statusData().Servers[0].Profiles[0]; !p.Available || p.Unavailable != "" {
				t.Fatalf("repoint did not recover folder: %+v", p)
			}
			if err := os.RemoveAll(good); err != nil {
				t.Fatal(err)
			}
			if w := credentialRequest(h, "POST", "/v1/reload", ""); w.Code != 204 {
				t.Fatalf("reload = %d %s", w.Code, w.Body)
			}
			if kind == "empty" {
				body, _ = json.Marshal(map[string]any{"dir": good, "profiles": []string{"other"}})
				if w := credentialRequest(h, "PUT", "/v1/servers/team", string(body)); w.Code != 204 {
					t.Fatalf("change membership = %d %s", w.Code, w.Body)
				}
				if w := credentialRequest(h, "DELETE", "/v1/profiles/other", ""); w.Code != 204 {
					t.Fatalf("remove profile = %d %s", w.Code, w.Body)
				}
			} else if w := credentialRequest(h, "DELETE", "/v1/servers/team", ""); w.Code != 204 {
				t.Fatalf("remove = %d %s", w.Code, w.Body)
			}
		})
	}
}

func TestMutationsKeepFolderSnapshot(t *testing.T) {
	keyring.MockInitWithError(errors.New("keychain used"))
	defer keyring.MockInit()
	folder := t.TempDir()
	writeFolderSkill(t, folder, "Old.")
	path := folderConfig(t, folder)
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	s := New(path, cfg, nil)
	h := s.Handler()
	snapshot := cfg.Server("team").Skills
	writeFolderSkill(t, folder, "New.")
	replacement, _ := json.Marshal(map[string]any{"dir": folder, "profiles": []string{"work"}, "icon": "S"})
	for _, request := range []struct{ method, path, body string }{
		{"PUT", "/v1/profiles/other", `{"icon":"O"}`},
		{"PUT", "/v1/servers/team", string(replacement)},
		{"DELETE", "/v1/profiles/other", ""},
	} {
		if w := credentialRequest(h, request.method, request.path, request.body); w.Code != 204 {
			t.Fatalf("%s = %d %s", request.path, w.Code, w.Body)
		}
		if s.config().Server("team").Skills != snapshot {
			t.Fatal("mutation refreshed the snapshot")
		}
		w := credentialRequest(h, "POST", endpointPath(s.config(), "team", "work"), `{"jsonrpc":"2.0","id":1,"method":"skills/list"}`)
		if w.Code != 200 || !strings.Contains(w.Body.String(), "Old.") || strings.Contains(w.Body.String(), "New.") {
			t.Fatalf("snapshot = %d %s", w.Code, w.Body)
		}
	}
	if err := os.RemoveAll(folder); err != nil {
		t.Fatal(err)
	}
	if w := credentialRequest(h, "PUT", "/v1/servers/team", string(replacement)); w.Code != 204 {
		t.Fatalf("edit deleted folder = %d %s", w.Code, w.Body)
	}
	if s.config().Server("team").Skills != snapshot {
		t.Fatal("deleted folder lost snapshot before reload")
	}
	if w := credentialRequest(h, "POST", "/v1/reload", ""); w.Code != 204 {
		t.Fatalf("reload = %d %s", w.Code, w.Body)
	}
	if s.config().Server("team").Skills != nil || s.statusData().Servers[0].Profiles[0].Unavailable == "" {
		t.Fatal("reload did not mark missing folder unavailable")
	}
	writeFolderSkill(t, folder, "Recovered.")
	if w := credentialRequest(h, "PUT", "/v1/profiles/other", `{"icon":"O"}`); w.Code != 204 {
		t.Fatalf("profile = %d %s", w.Code, w.Body)
	}
	if s.statusData().Servers[0].Profiles[0].Available {
		t.Fatal("mutation recovered folder without reload")
	}
	if w := credentialRequest(h, "POST", "/v1/reload", ""); w.Code != 204 {
		t.Fatalf("reload = %d %s", w.Code, w.Body)
	}
	if !s.statusData().Servers[0].Profiles[0].Available {
		t.Fatal("reload did not recover folder")
	}
}
