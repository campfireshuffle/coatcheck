package server

import (
	"os"
	"strings"
	"testing"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/zalando/go-keyring"
)

func TestMutationDoesNotLoadExternallyChangedFolder(t *testing.T) {
	keyring.MockInit()
	folder := t.TempDir()
	writeFolderSkill(t, folder, "Old.")
	path := folderConfig(t, folder)
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	s := New(path, cfg, nil)
	h := s.Handler()
	other := t.TempDir()
	writeFolderSkill(t, other, "New.")
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(body), folder, other, 1)), 0600); err != nil {
		t.Fatal(err)
	}
	mustTool(t, h, "set_profile", `{"name":"other","icon":"O"}`)
	srv := s.config().Server("team")
	if srv.Dir != other || srv.Skills != nil || srv.SkillsError != "restart or save the server to read the folder" {
		t.Fatalf("changed folder = %+v", srv)
	}
	mustTool(t, h, "set_server", `{"server":"team","dir":"`+other+`"}`)
	w := credentialRequest(h, "POST", endpointPath(s.config(), "team"), `{"jsonrpc":"2.0","id":1,"method":"skills/list"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "New.") {
		t.Fatalf("reloaded folder = %d %s", w.Code, w.Body)
	}
}
