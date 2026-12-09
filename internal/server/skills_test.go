package server

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/zalando/go-keyring"
)

func TestDirServer(t *testing.T) {
	// Any credential-store access fails, so a dir server must never reach it.
	keyring.MockInitWithError(errors.New("keychain used"))
	folder := t.TempDir()
	skill := filepath.Join(folder, "review", "SKILL.md")
	os.MkdirAll(filepath.Dir(skill), 0o755)
	os.WriteFile(skill, []byte("---\nname: review\ndescription: Old.\n---\n"), 0o644)
	path := filepath.Join(t.TempDir(), "config.toml")
	os.WriteFile(path, []byte("[[profiles]]\nid = '"+defaultID+"'\nname = 'default'\n"+
		"[[profiles]]\nid = '"+workID+"'\nname = 'work'\n[[profiles]]\nid = '"+personalID+"'\nname = 'home'\n"+
		"[[servers]]\nid = '"+alphaID+"'\nname = 'team'\ndir = \""+folder+"\"\nprofiles = [{ id = '"+workID+"' }, { id = '"+personalID+"' }]\n"), 0o600)
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	s := New(path, cfg, nil)
	if _, err := s.auth.State(workID + "/" + alphaID); err != nil {
		t.Fatalf("auth loaded a dir server's sign-in: %v", err)
	}
	h := s.Handler()
	mcp := func(profile, body string) string {
		r := httptest.NewRequest("POST", "http://"+config.DefaultListen+endpointPath(cfg, "team", profile), strings.NewReader(body))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatalf("%s: %d %s", body, w.Code, w.Body)
		}
		return w.Body.String()
	}
	list := `{"jsonrpc":"2.0","id":2,"method":"skills/list"}`
	init := mcp("work", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","clientInfo":{"name":"claude-code"}}}`)
	if !strings.Contains(init, `"io.modelcontextprotocol/skills":{}`) {
		t.Fatalf("initialize: %s", init)
	}
	if work, home := mcp("work", list), mcp("home", list); work != home || !strings.Contains(work, "skill://review/SKILL.md") {
		t.Fatalf("profiles differ or lack the skill:\nwork %s\nhome %s", work, home)
	}

	var status struct {
		Servers []struct {
			Dir      string
			Profiles []struct {
				Name, Unavailable   string
				SignedIn, Available bool
				Clients             []string
			}
		}
	}
	json.Unmarshal(credentialRequest(h, "GET", "/v1/status", "").Body.Bytes(), &status)
	for _, p := range status.Servers[0].Profiles {
		if !p.Available || p.SignedIn || p.Unavailable != "" {
			t.Errorf("profile %s: %+v, want available without sign-in", p.Name, p)
		}
	}
	if status.Servers[0].Dir != folder || status.Servers[0].Profiles[1].Clients[0] != "claude-code" {
		t.Errorf("status = %+v", status)
	}
	var events []struct{ Server, Profile, Method string }
	json.Unmarshal(credentialRequest(h, "GET", "/v1/activity", "").Body.Bytes(), &events)
	if len(events) != 3 || events[0].Method != "skills/list" || events[0].Profile != "home" || events[2].Method != "initialize" {
		t.Errorf("activity = %+v", events)
	}
	if w := credentialRequest(h, "POST", "/v1/sign-in/work/team", ""); !strings.Contains(w.Body.String(), "no sign-in needed") {
		t.Errorf("login = %d %s", w.Code, w.Body)
	}
	if w := credentialRequest(h, "POST", "/v1/sign-out/work/team", ""); w.Code != 204 {
		t.Errorf("logout = %d %s", w.Code, w.Body)
	}

	os.WriteFile(skill, []byte("---\nname: review\ndescription: New.\n---\n"), 0o644)
	if !strings.Contains(mcp("work", list), "Old.") {
		t.Fatal("folder edits must not show before a reload")
	}
	if w := credentialRequest(h, "POST", "/v1/reload", ""); w.Code != 204 {
		t.Fatalf("reload = %d %s", w.Code, w.Body)
	}
	if !strings.Contains(mcp("work", list), "New.") {
		t.Fatal("reload did not reread the folder")
	}
	if w := credentialRequest(h, "DELETE", "/v1/servers/team?profile=home", ""); w.Code != 204 {
		t.Errorf("remove = %d %s", w.Code, w.Body)
	}
}
