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
	body := "[[profiles]]\nid = '" + workID + "'\nname = 'work'\nservers = ['" + alphaID + "']\n[[servers]]\nid = '" + alphaID + "'\nname = 'team'\ndir = '" + folder + "'\n"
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
			if _, _, err := s.auth.State(workID + "/" + alphaID); err != nil {
				t.Fatalf("folder accessed credential store: %v", err)
			}
			h := s.Handler()
			checkUnavailable := func() {
				t.Helper()
				p := readStatus(t, h).Servers[0]
				if p.Available || p.SignedIn || p.Unavailable == "" || strings.Contains(p.Unavailable, "credential") {
					t.Fatalf("status = %+v", p)
				}
				w := credentialRequest(h, "POST", endpointPath(s.config(), "team"), `{"jsonrpc":"2.0","id":1,"method":"skills/list"}`)
				if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), p.Unavailable) {
					t.Fatalf("MCP = %d %s", w.Code, w.Body)
				}
			}
			checkUnavailable()
			replacement, _ := json.Marshal(map[string]any{"server": "team", "dir": folder, "profiles": []string{"work"}, "icon": "S"})
			for _, call := range [][2]string{
				{"set_server", string(replacement)},
				{"set_server", `{"server":"team","icon":"T"}`},
				{"set_profile", `{"name":"other","icon":"O"}`},
				{"sign_in", `{"server":"team"}`},
				{"sign_out", `{"server":"team"}`},
			} {
				mustTool(t, h, call[0], call[1])
				checkUnavailable()
			}
			good := t.TempDir()
			writeFolderSkill(t, good, "Ready.")
			body, _ := json.Marshal(map[string]any{"server": "team", "dir": good, "profiles": []string{"work"}})
			mustTool(t, h, "set_server", string(body))
			if p := s.statusData().Servers[0]; !p.Available || p.Unavailable != "" {
				t.Fatalf("repoint did not recover folder: %+v", p)
			}
			if err := os.RemoveAll(good); err != nil {
				t.Fatal(err)
			}
			mustTool(t, h, "set_server", string(body)) // the folder it has may go missing
			if p := s.statusData().Servers[0]; p.Available || p.Unavailable == "" {
				t.Fatalf("saving did not read the folder again: %+v", p)
			}
			if kind == "empty" {
				mustTool(t, h, "set_server", `{"server":"team","profiles":["other"]}`)
				mustTool(t, h, "remove_profile", `{"profile":"other"}`)
			} else {
				mustTool(t, h, "remove_server", `{"server":"team"}`)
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
	for _, call := range [][2]string{
		{"set_profile", `{"name":"other","icon":"O"}`},
		{"set_server", `{"server":"team","profiles":["work"],"icon":"S"}`},
		{"link", `{"server":"team","profile":"other"}`},
		{"remove_profile", `{"profile":"other"}`},
	} {
		mustTool(t, h, call[0], call[1])
		if s.config().Server("team").Skills != snapshot {
			t.Fatal("mutation refreshed the snapshot")
		}
		w := credentialRequest(h, "POST", endpointPath(s.config(), "team"), `{"jsonrpc":"2.0","id":1,"method":"skills/list"}`)
		if w.Code != 200 || !strings.Contains(w.Body.String(), "Old.") || strings.Contains(w.Body.String(), "New.") {
			t.Fatalf("snapshot = %d %s", w.Code, w.Body)
		}
	}
	if err := os.RemoveAll(folder); err != nil {
		t.Fatal(err)
	}
	mustTool(t, h, "set_server", `{"server":"team","icon":"T"}`)
	if s.config().Server("team").Skills != snapshot {
		t.Fatal("deleted folder lost snapshot before the folder was saved")
	}
	replacement, _ := json.Marshal(map[string]any{"server": "team", "dir": folder})
	mustTool(t, h, "set_server", string(replacement))
	if s.config().Server("team").Skills != nil || s.statusData().Servers[0].Unavailable == "" {
		t.Fatal("saving the folder did not mark it unavailable")
	}
	writeFolderSkill(t, folder, "Recovered.")
	mustTool(t, h, "set_profile", `{"name":"other","icon":"O"}`)
	if s.statusData().Servers[0].Available {
		t.Fatal("another change read the folder")
	}
	mustTool(t, h, "set_server", string(replacement))
	if !s.statusData().Servers[0].Available {
		t.Fatal("saving the folder did not recover it")
	}
}
