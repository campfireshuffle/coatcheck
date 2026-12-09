package authcheck

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/campfireshuffle/coatcheck/internal/config"
)

// Sign-ins live in the state: signing in, refreshing, signing out and
// restarting never change a byte of the config file.
func TestSignInsNeverWriteConfig(t *testing.T) {
	r := newRig(t, 1, false)
	saved, err := os.ReadFile(r.path)
	if err != nil {
		t.Fatal(err)
	}
	// A comment by hand shows any rewrite, even one with the same declarations.
	before := append([]byte("# by hand\n"), saved...)
	if err := os.WriteFile(r.path, before, 0o600); err != nil {
		t.Fatal(err)
	}
	dir, err := config.StateDir(r.path)
	if err != nil {
		t.Fatal(err)
	}
	same := func(when string) {
		t.Helper()
		if after, _ := os.ReadFile(r.path); string(after) != string(before) {
			t.Fatalf("%s rewrote the config:\n%s", when, after)
		}
	}
	signedIn := func(when string, want bool) {
		t.Helper()
		st, err := config.ReadState(dir)
		if err != nil {
			t.Fatal(err)
		}
		if id := st.Credentials[r.cfg.Server(serverName("work")).ID]; (id != "") != want || id != r.key("work") {
			t.Fatalf("%s: state = %v", when, st.Credentials)
		}
	}
	r.login("work")
	same("sign-in")
	signedIn("sign-in", true)
	assertClean(t, "refresh", r.requests([]string{"work"}))
	r.a.mu.Lock()
	refreshes := 0
	for _, uses := range r.a.uses {
		refreshes += uses
	}
	r.a.mu.Unlock()
	if refreshes == 0 {
		t.Fatal("setup: no refresh happened")
	}
	same("refresh")
	r.restart()
	same("restart")
	signedIn("restart", true)
	r.logout("work")
	same("sign-out")
	signedIn("sign-out", false)
	r.restart()
	same("restart after sign-out")
	if _, err := os.Stat(filepath.Join(dir, "state.json")); err != nil {
		t.Fatal(err)
	}
}
