package concurrency

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/campfireshuffle/coatcheck/internal/config"
)

// fixture has servers work-x, work-y and work-z on one upstream in profiles
// x, y and z, and server other in x, all signed in.
func fixture(t *testing.T) *harness {
	h := newHarness(t, 1)
	cfg := h.load()
	cfg.Servers, cfg.Profiles = nil, nil
	for _, name := range []string{"x", "y", "z"} {
		cfg.SetProfile(name, config.Profile{})
	}
	for _, name := range []string{"x", "y", "z"} {
		if _, err := cfg.ReplaceServer("work-"+name, &config.Server{URL: h.upstreams[0]}, []string{name}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := cfg.ReplaceServer("other", &config.Server{URL: h.upstreams[1]}, []string{"x"}); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Save(h.path); err != nil {
		t.Fatal(err)
	}
	for id := range h.signedIn {
		h.kept[id] = true // the files of the servers dropped above stay
	}
	h.signedIn = map[string]string{}
	h.restart()
	return h
}

func (h *harness) endpoint(server string) string {
	cfg := h.load()
	return endpoint(cfg, cfg.Server(server))
}

func (h *harness) id(server string) string { return h.load().Server(server).ID }

func (h *harness) expect(code int, tool, args string) {
	h.t.Helper()
	if got := h.tool(tool, args); got != code {
		h.t.Fatalf("%s %s = %d, want %d", tool, args, got, code)
	}
}

// Moving a server away and back never brings back its sign-in, also across
// a restart, or one that cannot read the files.
func TestRetargetBackStaysSignedOut(t *testing.T) {
	for _, between := range []string{"nothing", "restart", "restart that cannot read"} {
		t.Run(between, func(t *testing.T) {
			h := fixture(t)
			y := h.id("work-y")
			body := func(url string) string { return fmt.Sprintf(`{"server":"work-y","url":%q}`, url) }
			h.expect(204, "set_server", body(h.upstreams[1]))
			delete(h.signedIn, y)
			switch between {
			case "restart":
				h.reopen()
			case "restart that cannot read":
				h.keychain.lock(true)
				h.reopen()
				h.keychain.lock(false)
			}
			h.expect(204, "set_server", body(h.upstreams[0]))
			h.check()
			h.reopen()
			h.check()
			if code := h.ping(h.endpoint("work-y")); code == 200 {
				t.Fatal("the sign-in the first change signed out answers again")
			}
		})
	}
}

// A server whose sign-in cannot be deleted is not removed or moved: nothing
// changes until it can be. Other changes go on.
func TestUndeletableSignIn(t *testing.T) {
	h := fixture(t)
	os.Chmod(h.sessions(), 0o500)
	before := h.configFile()
	h.expect(400, "remove_server", `{"server":"work-y"}`)
	h.expect(400, "set_server", fmt.Sprintf(`{"server":"work-y","url":%q}`, h.upstreams[1]))
	if h.configFile() != before {
		t.Fatal("a refused change saved the config")
	}
	h.expect(204, "set_profile", `{"name":"q"}`)
	os.Chmod(h.sessions(), 0o700)
	h.check()
	y := h.id("work-y")
	h.expect(204, "remove_server", `{"server":"work-y"}`)
	delete(h.signedIn, y)
	h.check()
}

// A refresh in flight when its server signs out finishes, but never writes the file back.
func TestRefreshDuringSignOut(t *testing.T) {
	h := fixture(t)
	x := h.endpoint("work-x")
	held := h.authority.hold()
	defer held.open()
	pinged := make(chan int, 1)
	go func() { pinged <- h.ping(x) }()
	select {
	case <-held.held:
	case code := <-pinged:
		t.Fatalf("the request (%d) never refreshed", code)
	}
	h.expect(204, "sign_out", `{"server":"work-x"}`)
	held.open()
	<-pinged
	delete(h.signedIn, h.id("work-x"))
	h.check()
}

// A refresh held on one server never delays a request to another or a change to it.
func TestUnrelatedRequestNeverWaits(t *testing.T) {
	for _, c := range [][2]string{
		{"remove_server", `{"server":"work-y"}`},
		{"set_server", `{"server":"work-y","url":"UP"}`},
		{"sign_out", `{"server":"work-y"}`},
	} {
		t.Run(c[0], func(t *testing.T) {
			h := fixture(t)
			other := h.endpoint("other")
			h.ping(other) // warm the connection
			held := h.authority.hold()
			defer held.open()
			pinged := make(chan int, 1)
			go func() { pinged <- h.ping(h.endpoint("work-y")) }()
			<-held.held
			start := time.Now()
			code := h.within("an unrelated request", func() int { return h.ping(other) })
			took := time.Since(start)
			h.within("status", func() int { return h.tool("status", "{}") })
			if code != 200 || took > 50*time.Millisecond {
				t.Fatalf("unrelated request = %d after %v", code, took)
			}
			if code := h.within("the change", func() int { return h.tool(c[0], strings.Replace(c[1], "UP", h.upstreams[1], 1)) }); code != 204 {
				t.Fatalf("change = %d", code)
			}
			held.open()
			<-pinged
		})
	}
}
