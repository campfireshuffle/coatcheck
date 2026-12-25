package server

import (
	"bytes"
	"os"
	"testing"
	"time"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/zalando/go-keyring"
)

// Signing out touches only the server's sign-in: the config file keeps its
// bytes, even when a hand edit has made it invalid.
func TestSignOutLeavesTheConfig(t *testing.T) {
	keyring.MockInit()
	cfg, path := credentialConfig(t, "https://example.com/mcp")
	credentialSession(t, path, "https://example.com", "", time.Now().Add(time.Hour))
	s := New(path, cfg, nil)
	edited := append(must(os.ReadFile(path)), "\n[[servers]]\nname = 'by-hand'\n"...)
	os.WriteFile(path, edited, 0o600)
	if _, err := s.signOut(t.Context(), ServerInput{Server: "work"}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(must(os.ReadFile(path)), edited) || signedIn(t, path, workSrvID) {
		t.Fatalf("sign-out rewrote the config:\n%s", must(os.ReadFile(path)))
	}
}

// The listener cannot move while running, but the file keeps the address it names.
func TestChangesKeepTheFilesListen(t *testing.T) {
	keyring.MockInit()
	cfg, path := credentialConfig(t, "https://example.com/mcp")
	cfg.Listen = "127.0.0.1:18602" // as after a restart with a file naming another
	s := New(path, cfg, nil)
	if _, err := s.setProfile(t.Context(), SetProfileInput{ProfileSpec: ProfileSpec{Name: "team"}}); err != nil {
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
