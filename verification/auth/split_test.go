package authcheck

import (
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/campfireshuffle/coatcheck/internal/config"
)

// An older config lists one server in two profiles, each copy signed in as itself.
// After the split, the personal endpoint pasted before the upgrade keeps
// reaching the personal copy's sign-in, also once that profile is deleted.
func TestSplitEndpointSurvivesProfileDelete(t *testing.T) {
	r := newRig(t, 2, false)
	r.login("work")
	r.login("personal")
	cfg, err := config.Load(r.path)
	if err != nil {
		t.Fatal(err)
	}
	work, personal := cfg.Server(serverName("work")), cfg.Server(serverName("personal"))
	var old strings.Builder
	fmt.Fprintf(&old, "listen = %q\n", cfg.Listen)
	for _, p := range cfg.Profiles {
		fmt.Fprintf(&old, "[[profiles]]\nid = %q\nname = %q\n", p.ID, p.Name)
	}
	fmt.Fprintf(&old, "[[servers]]\nid = %q\nname = %q\nurl = %q\nprofiles = [{ id = %q }, { id = %q }]\n",
		work.ID, work.Name, work.URL, work.Profile, personal.Profile)
	if err := os.WriteFile(r.path, []byte(old.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	// Each copy keeps the sign-in it had, now under its split id.
	split, err := config.Read(r.path)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range split.Servers {
		s.Credential = map[string]string{work.Profile: work.Credential, personal.Profile: personal.Credential}[s.Profile]
	}
	if err := split.Save(r.path); err != nil {
		t.Fatal(err)
	}
	r.restart()
	pasted := "/v1/mcp/personal-" + config.Suffix(personal.Profile) + "/" + work.Name + "-" + config.Suffix(work.ID)
	reach := func(when string) {
		t.Helper()
		if status, body := r.call(http.MethodPost, pasted); status != http.StatusOK {
			t.Fatalf("%s: %d %s", when, status, body)
		}
		r.a.mu.Lock()
		defer r.a.mu.Unlock()
		assertClean(t, when, r.a.issues)
	}
	reach("after the split")
	if status, body := r.call(http.MethodDelete, "/v1/profiles/personal"); status != http.StatusNoContent {
		t.Fatalf("delete profile: %d %s", status, body)
	}
	reach("after deleting the profile")
	r.restart()
	reach("after a restart")
}
