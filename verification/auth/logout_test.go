package authcheck

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/campfireshuffle/coatcheck/internal/vault"
)

// A token exchange already in flight must not recreate a logged-out session.
func TestLogoutDuringLogin(t *testing.T) {
	r := newRig(t, 1, false)
	gate := &refreshGate{entered: make(chan struct{}), release: make(chan struct{})}
	r.a.mu.Lock()
	r.a.loginGate = gate
	r.a.mu.Unlock()
	var release sync.Once
	unblock := func() { release.Do(func() { close(gate.release) }) }
	defer unblock()
	done := make(chan int, 1)
	go func() { status, _ := r.tool("sign_in", `{"server":"`+serverName("work")+`"}`); done <- status }()
	select {
	case <-gate.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("setup: login did not reach token exchange gate")
	}
	r.logout("work")
	unblock()
	select {
	case status := <-done:
		if status != 400 {
			t.Fatalf("cancelled login = %d, want a failure", status)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("setup: login did not finish after release")
	}
	if id := r.key("work"); id != "" {
		t.Fatalf("login restored session after logout: %s", id)
	}
}

// The request acquired its token source before logout. The endpoint gate makes
// the refresh response arrive only after logout has deleted the saved session.
func TestLogoutDuringRefresh(t *testing.T) {
	r := newRig(t, 1, false)
	r.login("work")
	gate := &refreshGate{entered: make(chan struct{}), release: make(chan struct{})}
	r.a.mu.Lock()
	r.a.refreshGate = gate
	r.a.mu.Unlock()
	var release sync.Once
	unblock := func() { release.Do(func() { close(gate.release) }) }
	defer unblock()
	done := make(chan int, 1)
	go func() { status, _ := r.call("POST", r.endpoint("work")); done <- status }()
	select {
	case <-gate.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("setup: request did not reach refresh gate")
	}
	id := r.key("work")
	r.logout("work")
	stored, err := vault.Load(id)
	if err != nil || stored != nil || r.key("work") != "" {
		t.Fatalf("setup: logout failed to delete session: %v", err)
	}
	unblock()
	select {
	case status := <-done:
		if status != 200 {
			t.Fatalf("setup: request already in flight failed: %d", status)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("setup: refresh did not finish after release")
	}
	stored, err = vault.Load(id)
	if err != nil {
		t.Fatal(err)
	}
	if stored != nil {
		t.Errorf("logout durability: in-flight refresh resurrected the deleted session")
	}
	r.restart()
	issues := r.requests([]string{"work"})
	if len(issues) > 0 {
		t.Errorf("logout durability after restart: %s", strings.Join(issues, "; "))
	}
}
