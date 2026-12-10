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
	os.MkdirAll(filepath.Join(folder, "old"), 0o755)
	os.WriteFile(filepath.Join(folder, "old", "SKILL.md"), []byte("---\nname: old\ndescription: d\nversion: 1\n---\n"), 0o644)
	path := filepath.Join(t.TempDir(), "config.toml")
	os.WriteFile(path, []byte("[[profiles]]\nid = '"+workID+"'\nname = 'work'\n[[profiles]]\nid = '"+personalID+"'\nname = 'home'\nservers = ['"+alphaID+"']\n"+
		"[[servers]]\nid = '"+alphaID+"'\nname = 'team'\ndir = \""+folder+"\"\n"), 0o600)
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	s := New(path, cfg, nil)
	if _, _, err := s.auth.State(alphaID); err != nil {
		t.Fatalf("auth loaded a dir server's sign-in: %v", err)
	}
	h := s.Handler()
	mcp := func(body string) string {
		r := httptest.NewRequest("POST", "http://"+config.DefaultListen+endpointPath(cfg, "team"), strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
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
			Clients, Skipped    []string
		}
	}
	json.Unmarshal(mustTool(t, h, "status", `{}`), &status)
	if p := status.Servers[0]; !p.Available || p.SignedIn || p.Unavailable != "" {
		t.Errorf("%+v, want available without sign-in", p)
	}
	if p := status.Servers[0]; len(p.Skipped) != 1 || p.Skipped[0] != "old: unexpected frontmatter field version" {
		t.Errorf("skipped = %q", p.Skipped)
	}
	if status.Servers[0].Dir != folder || len(status.Servers[0].Clients) != 1 || status.Servers[0].Clients[0] != "claude-code" {
		t.Errorf("status = %+v", status)
	}
	events := s.log.Recent()
	if len(events) != 2 || events[0].Method != "skills/list" || events[0].Server != "team" || events[1].Method != "initialize" {
		t.Errorf("activity = %+v", events)
	}
	if out := mustTool(t, h, "sign_in", `{"server":"team"}`); !strings.Contains(string(out), "no sign-in needed") {
		t.Errorf("sign-in = %s", out)
	}
	mustTool(t, h, "sign_out", `{"server":"team"}`)

	os.WriteFile(skill, []byte("---\nname: review\ndescription: New.\n---\n"), 0o644)
	if !strings.Contains(mcp(list), "Old.") {
		t.Fatal("folder edits must not show before the server is saved")
	}
	mustTool(t, h, "set_server", `{"server":"team","dir":"`+folder+`"}`)
	if !strings.Contains(mcp(list), "New.") {
		t.Fatal("saving did not reread the folder")
	}
	mustTool(t, h, "remove_server", `{"server":"team"}`)
}

// A folder an agent names by its absolute path inside the home folder is
// written under ~/, so the file carries no account name.
func TestDirWrittenUnderHome(t *testing.T) {
	keyring.MockInit()
	home := t.TempDir()
	t.Setenv("HOME", home)
	skill := filepath.Join(home, "skills", "review", "SKILL.md")
	os.MkdirAll(filepath.Dir(skill), 0o755)
	os.WriteFile(skill, []byte("---\nname: review\ndescription: Reviews.\n---\n"), 0o644)
	path := filepath.Join(t.TempDir(), "config.toml")
	os.WriteFile(path, nil, 0o600)
	s := New(path, &config.Config{Listen: config.DefaultListen}, nil)
	if _, err := callTool(s.Handler(), "set_server", `{"name":"team","dir":"`+home+`/skills"}`); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(path); !strings.Contains(string(raw), `dir = "~/skills"`) {
		t.Fatalf("saved:\n%s", raw)
	}
}
