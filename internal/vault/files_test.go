package vault

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/zalando/go-keyring"
	"golang.org/x/oauth2"
)

func useFiles(t *testing.T) string {
	t.Helper()
	keyring.MockInit()
	sessions := filepath.Join(t.TempDir(), "sessions")
	if err := UseFiles(sessions); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		mu.Lock()
		dir, aead = "", nil
		mu.Unlock()
	})
	return sessions
}

func session(size int) *Session {
	return &Session{ClientID: "client", Token: &oauth2.Token{AccessToken: strings.Repeat("a", size)}}
}

func TestFilesHoldLargeSessions(t *testing.T) {
	sessions := useFiles(t)
	id := NewID()
	if err := Save(id, session(64<<10)); err != nil {
		t.Fatal(err)
	}
	got, err := Load(id)
	if err != nil || got == nil || len(got.Token.AccessToken) != 64<<10 {
		t.Fatalf("Load=%v,%v", got != nil, err)
	}
	if _, err := keyring.Get(service, id); err != keyring.ErrNotFound {
		t.Errorf("session also written to the Keychain: %v", err)
	}
	info, err := os.Stat(filepath.Join(sessions, id))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("file mode %v, %v; want 0600", info.Mode().Perm(), err)
	}
	if dirInfo, _ := os.Stat(sessions); dirInfo.Mode().Perm() != 0o700 {
		t.Errorf("dir mode %v; want 0700", dirInfo.Mode().Perm())
	}
	raw, _ := os.ReadFile(filepath.Join(sessions, id))
	if strings.Contains(string(raw), "client") || strings.Contains(string(raw), "aaaa") {
		t.Error("session file is not encrypted")
	}
}

func TestFilesUseOneKeychainItem(t *testing.T) {
	useFiles(t)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() { defer wg.Done(); Save(NewID(), session(10)) }()
	}
	wg.Wait()
	first, err := keyring.Get(service, keyAccount)
	if err != nil {
		t.Fatal(err)
	}
	id := NewID()
	if err := Save(id, session(10)); err != nil {
		t.Fatal(err)
	}
	if again, _ := keyring.Get(service, keyAccount); again != first {
		t.Error("the files' key changed")
	}
}

func TestFilesMissingAndDeleted(t *testing.T) {
	sessions := useFiles(t)
	if got, err := Load(NewID()); got != nil || err != nil {
		t.Fatalf("missing session: %v, %v", got, err)
	}
	id := NewID()
	Save(id, session(10))
	if err := Delete(id); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(sessions, id)); !os.IsNotExist(err) {
		t.Error("file still there after Delete")
	}
	if err := Delete(id); err != nil {
		t.Errorf("second Delete: %v", err)
	}
	entries, _ := os.ReadDir(sessions)
	if len(entries) != 0 {
		t.Errorf("left behind: %v", entries)
	}
}

func TestFilesRejectDamage(t *testing.T) {
	sessions := useFiles(t)
	a, b := NewID(), NewID()
	Save(a, session(10))
	Save(b, session(20))
	// A file renamed to another session's ID does not decrypt as that session.
	os.Rename(filepath.Join(sessions, a), filepath.Join(sessions, b))
	if got, err := Load(b); err == nil || got != nil {
		t.Errorf("swapped file loaded: %v", err)
	}
	os.WriteFile(filepath.Join(sessions, b), []byte("junk"), 0o600)
	if got, err := Load(b); err == nil || got != nil {
		t.Errorf("junk file loaded: %v", err)
	}
	if err := Save("../escape", session(1)); err == nil {
		t.Error("saved under a path, not a session ID")
	}
}

func TestFilesMoveKeychainSessions(t *testing.T) {
	keyring.MockInit()
	id := NewID()
	if err := Save(id, session(10)); err != nil {
		t.Fatal(err)
	}
	sessions := useFiles(t)
	// useFiles reset the mock; put the old item back.
	keyring.Set(service, id, `{"client_id":"client","token":{"access_token":"old"}}`)
	got, err := Load(id)
	if err != nil || got == nil || got.Token.AccessToken != "old" {
		t.Fatalf("Load=%+v,%v", got, err)
	}
	if _, err := keyring.Get(service, id); err != keyring.ErrNotFound {
		t.Error("Keychain item kept after moving to a file")
	}
	if _, err := os.Stat(filepath.Join(sessions, id)); err != nil {
		t.Error("no file after moving")
	}
}
