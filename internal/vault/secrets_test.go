package vault

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// mine is the owner the tests set secrets for.
var mine = Owner{Origin: "https://example.com:443", ClientID: "mine"}

func set(t *testing.T, s *Store, id string, owner Owner, kind Secret, value string) {
	t.Helper()
	if err := s.SetSecret(id, owner, kind, value); err != nil {
		t.Fatal(err)
	}
}

func keep(t *testing.T, s *Store, owner Owner, kind Secret) {
	t.Helper()
	if err := s.KeepSecrets(serverID, owner, kind); err != nil {
		t.Fatal(err)
	}
}

func want(t *testing.T, s *Store, id string, owner Owner, kind Secret, value string) {
	t.Helper()
	if got, err := s.Secret(id, owner, kind); err != nil || got != value {
		t.Fatalf("%s for %v = %q, %v; want %q", kind, owner, got, err, value)
	}
}

// wantClientSecret checks the client secret and the issuer it is bound to.
func wantClientSecret(t *testing.T, s *Store, owner Owner, value, issuer string) {
	t.Helper()
	if got, bound, err := s.ClientSecret(serverID, owner); err != nil || got != value || bound != issuer {
		t.Fatalf("client secret for %v = %q bound to %q, %v; want %q bound to %q", owner, got, bound, err, value, issuer)
	}
}

func bind(t *testing.T, s *Store, owner Owner, secret, issuer string) {
	t.Helper()
	if err := s.BindIssuer(serverID, owner, secret, issuer); err != nil {
		t.Fatal(err)
	}
}

func secretsFile(sessions string) string {
	return filepath.Join(filepath.Dir(sessions), "secrets", serverID)
}

func wantNoFile(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("%s is still there: %v", path, err)
	}
}

// Each secret is kept, encrypted, beside the sessions, until it is cleared.
func TestSecretsAreKeptEncrypted(t *testing.T) {
	s, sessions := newStore(t)
	path := secretsFile(sessions)
	set(t, s, serverID, mine, ClientSecret, "client-secret-value")
	set(t, s, serverID, mine, APIKey, "api-key-value")
	want(t, s, serverID, mine, ClientSecret, "client-secret-value")
	raw, err := os.ReadFile(path)
	if err != nil || strings.Contains(string(raw), "value") || strings.Contains(string(raw), "example") {
		t.Fatalf("secrets file is not encrypted: %v", err)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Errorf("file mode %v", info.Mode().Perm())
	}
	if entries, _ := os.ReadDir(sessions); len(entries) != 0 {
		t.Errorf("secrets written as a session: %v", entries)
	}
	// A secrets file never decrypts as a session.
	os.MkdirAll(sessions, 0o700)
	os.WriteFile(filepath.Join(sessions, serverID), raw, 0o600)
	if got, err := s.Load(serverID); !errors.Is(err, ErrDamaged) || got != nil {
		t.Errorf("secrets loaded as a session: %v", err)
	}
	set(t, s, serverID, mine, ClientSecret, "")
	want(t, s, serverID, mine, ClientSecret, "")
	want(t, s, serverID, mine, APIKey, "api-key-value")
	set(t, s, serverID, mine, APIKey, "")
	wantNoFile(t, path)
}

// Secrets are for the origin and client_id they were typed for: another
// owner reads none, setting one for another owner drops the rest, and
// keeping them for another owner deletes them.
func TestSecretsAreBoundToTheirOwner(t *testing.T) {
	for name, other := range map[string]Owner{
		"origin":    {Origin: "https://other.example:443", ClientID: mine.ClientID},
		"client":    {Origin: mine.Origin, ClientID: "other"},
		"no client": {Origin: mine.Origin},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := newStore(t)
			set(t, s, serverID, mine, ClientSecret, "first")
			want(t, s, serverID, other, ClientSecret, "")
			wantClientSecret(t, s, other, "", "")
			keep(t, s, mine, ClientSecret)
			want(t, s, serverID, mine, ClientSecret, "first")
			set(t, s, serverID, other, APIKey, "key")
			want(t, s, serverID, other, ClientSecret, "")
			want(t, s, serverID, mine, ClientSecret, "")
			keep(t, s, mine, APIKey)
			want(t, s, serverID, other, APIKey, "")
		})
	}
}

// KeepSecrets keeps only the kind of secret the server takes now: removing
// api_key deletes the API key, so adding it back needs a new one, and
// adding api_key deletes the client secret and its issuer. With nothing to
// delete it leaves the file alone.
func TestKeepSecretsKeepsTheKindInUse(t *testing.T) {
	s, sessions := newStore(t)
	path := secretsFile(sessions)
	set(t, s, serverID, mine, APIKey, "key")
	before, _ := os.Stat(path)
	keep(t, s, mine, APIKey)
	if after, err := os.Stat(path); err != nil || !os.SameFile(before, after) {
		t.Fatalf("an unchanged file was written again: %v", err)
	}
	want(t, s, serverID, mine, APIKey, "key")
	keep(t, s, mine, ClientSecret)
	wantNoFile(t, path)
	set(t, s, serverID, mine, ClientSecret, "client-secret")
	bind(t, s, mine, "client-secret", "https://as.example")
	set(t, s, serverID, mine, APIKey, "key")
	keep(t, s, mine, APIKey)
	wantClientSecret(t, s, mine, "", "")
	want(t, s, serverID, mine, APIKey, "key")
}

func TestDeleteSecrets(t *testing.T) {
	s, _ := newStore(t)
	other := strings.Replace(serverID, "0a1b", "0a1c", 1)
	set(t, s, serverID, mine, ClientSecret, "mine")
	set(t, s, other, mine, ClientSecret, "other")
	for range 2 {
		if err := s.DeleteSecrets(serverID); err != nil {
			t.Fatal(err)
		}
	}
	want(t, s, serverID, mine, ClientSecret, "")
	want(t, s, other, mine, ClientSecret, "other")
	if err := s.SetSecret("../escape", mine, ClientSecret, "x"); err == nil {
		t.Error("saved under a path, not a server ID")
	}
	if err := s.SetSecret(serverID, mine, "token", "x"); err == nil {
		t.Error("saved a secret of no known kind")
	}
}

// A secrets file that no longer decrypts is deleted by KeepSecrets, as a
// change of owner would, and a new secret replaces it.
func TestKeepSecretsClearsADamagedFile(t *testing.T) {
	s, sessions := newStore(t)
	path := secretsFile(sessions)
	os.MkdirAll(filepath.Dir(path), 0o700)
	os.WriteFile(path, []byte("not sealed by this key, though long enough"), 0o600)
	if _, err := s.Secret(serverID, mine, ClientSecret); !errors.Is(err, ErrDamaged) {
		t.Fatalf("damaged file read: %v", err)
	}
	keep(t, s, mine, ClientSecret)
	wantNoFile(t, path)
	os.WriteFile(path, []byte("damaged again"), 0o600)
	set(t, s, serverID, mine, APIKey, "key")
	want(t, s, serverID, mine, APIKey, "key")
}

// A client secret is bound to an authorization server only by BindIssuer:
// reading it binds nothing, a bound issuer stays until the secret is set
// again, and a secret changed since it was read is not bound.
func TestClientSecretIsBoundToItsIssuer(t *testing.T) {
	const as = "https://as.example"
	s, _ := newStore(t)
	set(t, s, serverID, mine, ClientSecret, "first")
	wantClientSecret(t, s, mine, "first", "")
	wantClientSecret(t, s, mine, "first", "")
	bind(t, s, mine, "stale", as)
	bind(t, s, Owner{Origin: mine.Origin, ClientID: "other"}, "first", as)
	wantClientSecret(t, s, mine, "first", "")
	bind(t, s, mine, "first", as)
	wantClientSecret(t, s, mine, "first", as)
	bind(t, s, mine, "first", "https://other.example")
	wantClientSecret(t, s, mine, "first", as)
	set(t, s, serverID, mine, APIKey, "key")
	wantClientSecret(t, s, mine, "first", as)
	set(t, s, serverID, mine, ClientSecret, "second")
	wantClientSecret(t, s, mine, "second", "")
	// A sign-in that sent no client secret binds nothing, even beside an API key.
	set(t, s, serverID, mine, ClientSecret, "")
	bind(t, s, mine, "", as)
	wantClientSecret(t, s, mine, "", "")
}
