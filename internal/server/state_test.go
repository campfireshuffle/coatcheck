package server

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/zalando/go-keyring"
)

// Signing in and out saves only the state: a hand edit of the config made
// while the change commits is never overwritten.
func TestSignInsLeaveHandEdits(t *testing.T) {
	keyring.MockInit()
	cfg, path := credentialConfig(t, "https://example.com/mcp")
	s := New(path, cfg, nil)
	edit := func() {
		raw, _ := os.ReadFile(path)
		os.WriteFile(path, append(raw, "\n[[servers]]\nid = '01900000-0000-7000-8000-0000000000e1'\nname = 'by-hand'\nurl = 'https://example.org/mcp'\n"...), 0o600)
	}
	t.Cleanup(func() { afterRead = func() {} })
	for name, change := range map[string]func() error{
		"sign-in":  func() error { return s.commitSignIn(context.Background(), cfg.Server("work"), strings.Repeat("e", 32)) },
		"sign-out": func() error { _, err := s.signOut(ServerInput{Server: "work"}); return err },
	} {
		os.WriteFile(path, []byte(strings.Split(string(must(os.ReadFile(path))), "\n[[servers]]\nid = '01900000-0000-7000-8000-0000000000e1'")[0]), 0o600)
		afterRead = edit
		if err := change(); err != nil {
			t.Fatal(name, err)
		}
		afterRead = func() {}
		if got, err := config.Read(path); err != nil || got.Server("by-hand") == nil {
			t.Fatalf("%s overwrote a hand edit: %v\n%s", name, err, must(os.ReadFile(path)))
		}
	}
}

// The listener cannot move while running, but the file keeps the address it names.
func TestChangesKeepTheFilesListen(t *testing.T) {
	keyring.MockInit()
	cfg, path := credentialConfig(t, "https://example.com/mcp")
	cfg.Listen = "127.0.0.1:18602" // as after a restart with a file naming another
	s := New(path, cfg, nil)
	if _, err := s.setProfile(SetProfileInput{ProfileSpec: ProfileSpec{Name: "team"}}); err != nil {
		t.Fatal(err)
	}
	if got, err := config.Read(path); err != nil || got.Listen != config.DefaultListen {
		t.Fatalf("listen = %v %v", got.Listen, err)
	}
	if s.config().Listen != "127.0.0.1:18602" {
		t.Fatalf("running listen = %s", s.config().Listen)
	}
}

func must(raw []byte, err error) []byte {
	if err != nil {
		panic(err)
	}
	return raw
}
