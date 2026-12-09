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

// fixture has server work in profiles x, y and z, and server other in x, all signed in.
func fixture(t *testing.T) *harness {
	h := newHarness(t, 1)
	cfg := h.load()
	cfg.Servers = nil
	for _, name := range []string{"x", "y", "z"} {
		cfg.SetProfile(name, config.Profile{})
	}
	if _, err := cfg.ReplaceServer("work", &config.Server{URL: h.upstreams[0]}, []string{"x", "y", "z"}); err != nil {
		t.Fatal(err)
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

func (h *harness) endpoint(server, profile string) string {
	cfg := h.load()
	srv, p := cfg.Member(server, profile)
	return endpoint(cfg, srv, p.ID)
}

// credential returns the credential the saved config names for a membership.
func (h *harness) credential(server, profile string) string {
	srv, p := h.load().Member(server, profile)
	return srv.Membership(p.ID).Credential
}

func (h *harness) refuse(id string) {
	h.keychain.mu.Lock()
	defer h.keychain.mu.Unlock()
	h.keychain.stuck = id
}

func (h *harness) expect(code int, method, path, body string) {
	h.t.Helper()
	if got := h.request(method, path, body); got.Code != code {
		h.t.Fatalf("%s %s = %d %s, want %d", method, path, got.Code, got.Body, code)
	}
}

// Moving a server away and back never brings back a sign-in, even when the
// Keychain refuses to delete it, or a restart cannot read it.
func TestRetargetBackStaysSignedOut(t *testing.T) {
	for _, between := range []string{"nothing", "refused sign-out", "restart", "restart that cannot read"} {
		t.Run(between, func(t *testing.T) {
			h := fixture(t)
			y := h.credential("work", "y")
			h.refuse(y)
			body := func(url string) string { return fmt.Sprintf(`{"url":%q,"profiles":["x","y","z"]}`, url) }
			h.expect(204, "PUT", "/v1/servers/work", body(h.upstreams[1]))
			switch between {
			case "refused sign-out":
				h.expect(204, "POST", "/v1/sign-out/y/work", "")
			case "restart":
				h.reopen()
			case "restart that cannot read":
				h.keychain.arm("Get", 1, "", 0)
				h.reopen()
				h.keychain.arm("", 0, "", 0)
			}
			h.expect(204, "PUT", "/v1/servers/work", body(h.upstreams[0]))
			h.check()
			h.reopen()
			h.check()
			if h.credential("work", "y") != "" || h.keychain.snapshot()[y] == "" {
				t.Fatalf("setup: the refused sign-in must stay in the Keychain, unreferenced")
			}
			if code := h.ping(h.endpoint("work", "y")); code == 200 {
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
	y := h.credential("work", "y")
	h.refuse(y)
	h.expect(204, "DELETE", "/v1/servers/work?profile=y", "")
	h.expect(204, "PUT", "/v1/profiles/q", "{}")
	h.expect(204, "DELETE", "/v1/servers/other", "")
	h.expect(204, "POST", "/v1/reload", "")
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
	x := h.endpoint("work", "x")
	id := h.credential("work", "x")
	h.keychain.arm("Set", 0, "", 1) // the refresh's save
	pinged := make(chan int, 1)
	go func() { pinged <- h.ping(x) }()
	select {
	case <-h.keychain.held:
	case code := <-pinged:
		t.Fatalf("the request (%d) never reached the Keychain", code)
	}
	done := make(chan int, 1)
	go func() { done <- h.request("POST", "/v1/sign-out/x/work", "").Code }()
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

// A change waiting on the Keychain never delays a request to another membership.
func TestUnrelatedRequestNeverWaits(t *testing.T) {
	for _, c := range [][3]string{
		{"DELETE", "/v1/servers/work", ""},
		{"PUT", "/v1/servers/work", `{"url":"UP","profiles":["y"]}`},
		{"DELETE", "/v1/profiles/y", ""},
		{"POST", "/v1/sign-out/y/work", ""},
		{"POST", "/v1/reload", ""},
	} {
		t.Run(c[0]+c[1], func(t *testing.T) {
			h := fixture(t)
			other := h.endpoint("other", "x")
			if c[0] == "POST" && c[1] == "/v1/reload" {
				cfg := h.load()
				cfg.Server("work").URL = h.upstreams[1] // reload reads work's sign-ins again
				cfg.Save(h.path)
			}
			h.ping(other) // warm the connection
			h.keychain.arm("", 0, "", 1)
			done := make(chan int, 1)
			go func() {
				body := c[2]
				if body != "" {
					body = fmt.Sprintf(`{"url":%q,"profiles":["y"]}`, h.upstreams[0])
				}
				done <- h.request(c[0], c[1], body).Code
			}()
			select {
			case <-h.keychain.held:
			case code := <-done:
				t.Fatalf("the change (%d) never reached the Keychain", code)
			}
			start := time.Now()
			code := h.within("an unrelated request", func() int { return h.ping(other) })
			took := time.Since(start)
			h.within("status", func() int { return h.request("GET", "/v1/status", "").Code })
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
