package concurrency

import (
	"bytes"
	"fmt"
	"log/slog"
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
	h.signedIn = map[string]string{}
	h.restart()
	return h
}

func (h *harness) endpoint(server string) string {
	cfg := h.load()
	return endpoint(cfg, cfg.Server(server))
}

// credential returns the credential the saved state names for a server.
func (h *harness) credential(server string) string {
	return h.load().Server(server).Credential
}

func (h *harness) refuse(id string) {
	h.keychain.mu.Lock()
	defer h.keychain.mu.Unlock()
	h.keychain.stuck = id
}

func (h *harness) expect(code int, tool, args string) {
	h.t.Helper()
	if got := h.tool(tool, args); got != code {
		h.t.Fatalf("%s %s = %d, want %d", tool, args, got, code)
	}
}

// Moving a server away and back never brings back a sign-in, even when the
// Keychain refuses to delete it, or a restart cannot read it.
func TestRetargetBackStaysSignedOut(t *testing.T) {
	for _, between := range []string{"nothing", "refused sign-out", "restart", "restart that cannot read"} {
		t.Run(between, func(t *testing.T) {
			h := fixture(t)
			y := h.credential("work-y")
			h.refuse(y)
			body := func(url string) string { return fmt.Sprintf(`{"server":"work-y","url":%q}`, url) }
			h.expect(204, "set_server", body(h.upstreams[1]))
			switch between {
			case "refused sign-out":
				h.expect(204, "sign_out", `{"server":"work-y"}`)
			case "restart":
				h.reopen()
			case "restart that cannot read":
				h.keychain.arm("Get", 1, "", 0)
				h.reopen()
				h.keychain.arm("", 0, "", 0)
			}
			h.expect(204, "set_server", body(h.upstreams[0]))
			h.check()
			h.reopen()
			h.check()
			if h.credential("work-y") != "" || h.keychain.snapshot()[y] == "" {
				t.Fatalf("setup: the refused sign-in must stay in the Keychain, unreferenced")
			}
			if code := h.ping(h.endpoint("work-y")); code == 200 {
				t.Fatal("the sign-in the first change signed out answers again")
			}
		})
	}
}

// One sign-in the Keychain refuses to delete does not fail unrelated changes,
// is logged once, and stays unreachable after a restart.
func TestUndeletableSignIn(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	h := fixture(t)
	y := h.credential("work-y")
	h.refuse(y)
	h.expect(204, "remove_server", `{"server":"work-y"}`)
	h.expect(204, "set_profile", `{"name":"q"}`)
	h.expect(204, "remove_server", `{"server":"other"}`)
	h.check()
	if n := strings.Count(logs.String(), y); n != 1 {
		t.Fatalf("the refused sign-in was logged %d times:\n%s", n, logs.String())
	}
	h.reopen()
	h.check()
	if h.keychain.snapshot()[y] == "" {
		t.Fatal("setup: the refused sign-in must stay in the Keychain")
	}
}

// A sign-out waits for a refresh already saving the sign-in, so it deletes
// the newest one and nothing is left behind.
func TestRefreshDuringSignOut(t *testing.T) {
	h := fixture(t)
	x := h.endpoint("work-x")
	id := h.credential("work-x")
	h.keychain.arm("Set", 0, "", 1) // the refresh's save
	pinged := make(chan int, 1)
	go func() { pinged <- h.ping(x) }()
	select {
	case <-h.keychain.held:
	case code := <-pinged:
		t.Fatalf("the request (%d) never reached the Keychain", code)
	}
	done := make(chan int, 1)
	go func() { done <- h.tool("sign_out", `{"server":"work-x"}`) }()
	// A sign-out waiting on the lock never finishes; this bounded wait only
	// decides when to release the held save, never what to assert.
	select {
	case code := <-done:
		done <- code
	case <-time.After(50 * time.Millisecond):
	}
	h.keychain.unhold()
	<-pinged
	if code := <-done; code != 204 {
		t.Fatalf("sign-out = %d", code)
	}
	h.keychain.arm("", 0, "", 0)
	h.check()
	if h.keychain.snapshot()[id] != "" {
		t.Fatal("the signed-out sign-in is left in the Keychain")
	}
}

// A change waiting on the Keychain never delays a request to another server.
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
			h.keychain.arm("", 0, "", 1)
			done := make(chan int, 1)
			go func() { done <- h.tool(c[0], strings.Replace(c[1], "UP", h.upstreams[1], 1)) }()
			select {
			case <-h.keychain.held:
			case code := <-done:
				t.Fatalf("the change (%d) never reached the Keychain", code)
			}
			start := time.Now()
			code := h.within("an unrelated request", func() int { return h.ping(other) })
			took := time.Since(start)
			h.within("status", func() int { return h.tool("status", "{}") })
			h.keychain.unhold()
			if code != 200 || took > 5*time.Millisecond {
				t.Fatalf("unrelated request = %d after %v", code, took)
			}
			if code := <-done; code != 204 {
				t.Fatalf("change = %d", code)
			}
		})
	}
}
