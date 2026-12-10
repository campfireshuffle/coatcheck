package vault

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/zalando/go-keyring"
	"golang.org/x/oauth2"
)

const serverID = "0190a4b2-7c3d-7e4f-8a5b-6c7d8e9f0a1b"

func newStore(t *testing.T) (*Store, string) {
	t.Helper()
	keyring.MockInit()
	sessions := filepath.Join(t.TempDir(), "sessions")
	return NewStore(sessions), sessions
}

func session(size int) *Session {
	return &Session{ClientID: "client", Token: &oauth2.Token{AccessToken: strings.Repeat("a", size)}}
}

func TestFilesHoldLargeSessions(t *testing.T) {
	s, sessions := newStore(t)
	if err := s.Save(serverID, session(64<<10)); err != nil {
		t.Fatal(err)
	}
	got, err := s.Load(serverID)
	if err != nil || got == nil || len(got.Token.AccessToken) != 64<<10 {
		t.Fatalf("Load=%v,%v", got != nil, err)
	}
	if _, err := keyring.Get(service, serverID); err != keyring.ErrNotFound {
		t.Errorf("session also written to the Keychain: %v", err)
	}
	info, err := os.Stat(filepath.Join(sessions, serverID))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("file mode %v, %v; want 0600", info.Mode().Perm(), err)
	}
	if dirInfo, _ := os.Stat(sessions); dirInfo.Mode().Perm() != 0o700 {
		t.Errorf("dir mode %v; want 0700", dirInfo.Mode().Perm())
	}
	raw, _ := os.ReadFile(filepath.Join(sessions, serverID))
	if strings.Contains(string(raw), "client") || strings.Contains(string(raw), "aaaa") {
		t.Error("session file is not encrypted")
	}
}

// A save never writes into the file a reader may have open: it renames a new one over it.
func TestSaveReplacesTheFile(t *testing.T) {
	s, sessions := newStore(t)
	s.Save(serverID, session(10))
	path := filepath.Join(sessions, serverID)
	before, _ := os.Stat(path)
	old, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	if err := s.Save(serverID, session(20)); err != nil {
		t.Fatal(err)
	}
	after, _ := os.Stat(path)
	if os.SameFile(before, after) {
		t.Fatal("the save wrote into the existing file")
	}
	if entries, _ := os.ReadDir(sessions); len(entries) != 1 {
		t.Errorf("left behind: %v", entries)
	}
}

func TestFilesUseOneKeychainItem(t *testing.T) {
	s, _ := newStore(t)
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() { s.Save(strings.Replace(serverID, "0a1b", "0a1"+string(rune('0'+i)), 1), session(10)) })
	}
	wg.Wait()
	first, err := keyring.Get(service, keyAccount)
	if err != nil {
		t.Fatal(err)
	}
	if err := NewStore(t.TempDir()).Save(serverID, session(10)); err != nil {
		t.Fatal(err)
	}
	if again, _ := keyring.Get(service, keyAccount); again != first {
		t.Error("the files' key changed")
	}
}

func TestFilesMissingAndDeleted(t *testing.T) {
	s, sessions := newStore(t)
	if got, err := s.Load(serverID); got != nil || err != nil {
		t.Fatalf("missing session: %v, %v", got, err)
	}
	if ids, err := s.IDs(); len(ids) != 0 || err != nil {
		t.Fatalf("IDs of a missing folder: %v, %v", ids, err)
	}
	s.Save(serverID, session(10))
	os.WriteFile(filepath.Join(sessions, "notes"), nil, 0o600)
	if ids, _ := s.IDs(); !slices.Equal(ids, []string{serverID}) {
		t.Errorf("IDs = %v", ids)
	}
	if err := s.Delete(serverID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(sessions, serverID)); !os.IsNotExist(err) {
		t.Error("file still there after Delete")
	}
	if err := s.Delete(serverID); err != nil {
		t.Errorf("second Delete: %v", err)
	}
}

func TestFilesRejectDamage(t *testing.T) {
	s, sessions := newStore(t)
	other := strings.Replace(serverID, "0a1b", "0a1c", 1)
	s.Save(serverID, session(10))
	s.Save(other, session(20))
	// A file renamed to another server's ID does not decrypt as that server's.
	os.Rename(filepath.Join(sessions, serverID), filepath.Join(sessions, other))
	if got, err := s.Load(other); err == nil || got != nil {
		t.Errorf("swapped file loaded: %v", err)
	}
	os.WriteFile(filepath.Join(sessions, other), []byte("junk"), 0o600)
	if got, err := s.Load(other); err == nil || got != nil {
		t.Errorf("junk file loaded: %v", err)
	}
	if err := s.Save("../escape", session(1)); err == nil {
		t.Error("saved under a path, not a server ID")
	}
}
