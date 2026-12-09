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
		"[[servers]]\nid = '"+alphaID+"'\nname = 'team'\ndir = \""+folder+"\"\nprofile = '"+personalID+"'\n"), 0o600)
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	s := New(path, cfg, nil)
	if _, err := s.auth.State(item(alphaID)); err != nil {
		t.Fatalf("auth loaded a dir server's sign-in: %v", err)
	}
	h := s.Handler()
	mcp := func(body string) string {
		r := httptest.NewRequest("POST", "http://"+config.DefaultListen+endpointPath(cfg, "team"), strings.NewReader(body))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatalf("%s: %d %s", body, w.Code, w.Body)
		}
		return w.Body.String()
	}
	list := `{"jsonrpc":"2.0","id":2,"method":"skills/list"}`
	init := mcp(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","clientInfo":{"name":"claude-code"}}}`)
	if !strings.Contains(init, `"io.modelcontextprotocol/skills":{}`) {
		t.Fatalf("initialize: %s", init)
	}
	if got := mcp(list); !strings.Contains(got, "skill://review/SKILL.md") {
		t.Fatalf("lacks the skill: %s", got)
	}

	var status struct {
		Servers []struct {
			Dir, Unavailable    string
			SignedIn, Available bool
			Clients             []string
		}
	}
	json.Unmarshal(credentialRequest(h, "GET", "/v1/status", "").Body.Bytes(), &status)
	if p := status.Servers[0]; !p.Available || p.SignedIn || p.Unavailable != "" {
		t.Errorf("%+v, want available without sign-in", p)
	}
	if status.Servers[0].Dir != folder || len(status.Servers[0].Clients) != 1 || status.Servers[0].Clients[0] != "claude-code" {
		t.Errorf("status = %+v", status)
	}
	var events []struct{ Server, Profile, Method string }
	json.Unmarshal(credentialRequest(h, "GET", "/v1/activity", "").Body.Bytes(), &events)
	if len(events) != 2 || events[0].Method != "skills/list" || events[0].Profile != "home" || events[1].Method != "initialize" {
		t.Errorf("activity = %+v", events)
	}
	if w := credentialRequest(h, "POST", "/v1/sign-in/team", ""); !strings.Contains(w.Body.String(), "no sign-in needed") {
		t.Errorf("login = %d %s", w.Code, w.Body)
	}
	if w := credentialRequest(h, "POST", "/v1/sign-out/team", ""); w.Code != 204 {
		t.Errorf("logout = %d %s", w.Code, w.Body)
	}

	os.WriteFile(skill, []byte("---\nname: review\ndescription: New.\n---\n"), 0o644)
	if !strings.Contains(mcp(list), "Old.") {
		t.Fatal("folder edits must not show before a reload")
	}
	if w := credentialRequest(h, "POST", "/v1/reload", ""); w.Code != 204 {
		t.Fatalf("reload = %d %s", w.Code, w.Body)
	}
	if !strings.Contains(mcp(list), "New.") {
		t.Fatal("reload did not reread the folder")
	}
	if w := credentialRequest(h, "DELETE", "/v1/servers/team", ""); w.Code != 204 {
		t.Errorf("remove = %d %s", w.Code, w.Body)
	}
}
