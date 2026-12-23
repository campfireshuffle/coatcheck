package vault

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const origin = "https://example.com:443"

// mine is the owner the tests set secrets for.
var mine = Owner{Origin: origin}

func secret(t *testing.T, s *Store, id string, owner Owner, kind Secret) string {
	t.Helper()
	value, err := s.Secret(id, owner, kind)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

// Each secret is kept, encrypted, beside the sessions, until it is cleared.
func TestSecretsAreKeptEncrypted(t *testing.T) {
	s, sessions := newStore(t)
	if err := s.SetSecret(serverID, mine, ClientSecret, "client-secret-value"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSecret(serverID, mine, APIKey, "api-key-value"); err != nil {
		t.Fatal(err)
	}
	if got := secret(t, s, serverID, mine, ClientSecret); got != "client-secret-value" {
		t.Fatalf("client secret = %q", got)
	}
	path := filepath.Join(filepath.Dir(sessions), "secrets", serverID)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "value") || strings.Contains(string(raw), "example") {
		t.Fatal("secrets file is not encrypted")
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Errorf("file mode %v", info.Mode().Perm())
	}
	if entries, _ := os.ReadDir(sessions); len(entries) != 0 {
		t.Errorf("secrets written as a session: %v", entries)
	}
	// A secrets file never decrypts as a session.
	os.MkdirAll(sessions, 0o700)
	if err := os.WriteFile(filepath.Join(sessions, serverID), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Load(serverID); err == nil || got != nil {
		t.Errorf("secrets loaded as a session: %v", err)
	}
	if err := s.SetSecret(serverID, mine, ClientSecret, ""); err != nil {
		t.Fatal(err)
	}
	if got := secret(t, s, serverID, mine, ClientSecret); got != "" {
		t.Fatalf("cleared client secret = %q", got)
	}
	if got := secret(t, s, serverID, mine, APIKey); got != "api-key-value" {
		t.Fatalf("clearing one secret lost the other: %q", got)
	}
	if err := s.SetSecret(serverID, mine, APIKey, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Error("a file with no secrets is kept")
	}
}

// Secrets are for the origin they were typed for: another origin reads
// none, setting one for another origin drops the rest, and a move to
// another origin deletes them.
func TestSecretsAreBoundToTheirOrigin(t *testing.T) {
	s, _ := newStore(t)
	s.SetSecret(serverID, mine, ClientSecret, "first")
	s.SetSecret(serverID, mine, APIKey, "key")
	if got := secret(t, s, serverID, Owner{Origin: "https://other.example:443"}, ClientSecret); got != "" {
		t.Fatalf("another origin read %q", got)
	}
	if got, _, _ := s.ClientSecret(serverID, Owner{Origin: "https://other.example:443"}); got != "" {
		t.Fatalf("another origin was sent %q", got)
	}
	if err := s.KeepSecrets(serverID, mine, APIKey); err != nil {
		t.Fatal(err)
	}
	if got := secret(t, s, serverID, mine, APIKey); got != "key" {
		t.Fatalf("a move to the same origin lost the secret: %q", got)
	}
	s.SetSecret(serverID, Owner{Origin: "https://other.example:443"}, ClientSecret, "second")
	if got := secret(t, s, serverID, Owner{Origin: "https://other.example:443"}, APIKey); got != "" {
		t.Fatalf("a secret followed the server to another origin: %q", got)
	}
	if err := s.KeepSecrets(serverID, mine, ClientSecret); err != nil {
		t.Fatal(err)
	}
	if got := secret(t, s, serverID, Owner{Origin: "https://other.example:443"}, ClientSecret); got != "" {
		t.Fatalf("a move kept the other origin's secret: %q", got)
	}
}

// KeepSecrets keeps only the kind of secret the server takes now: removing
// api_key deletes the API key, so adding it back needs a new one, and
// adding api_key deletes the client secret and its issuer.
func TestKeepSecretsKeepsTheKindInUse(t *testing.T) {
	s, sessions := newStore(t)
	path := filepath.Join(filepath.Dir(sessions), "secrets", serverID)
	s.SetSecret(serverID, mine, APIKey, "key")
	if err := s.KeepSecrets(serverID, mine, APIKey); err != nil {
		t.Fatal(err)
	}
	if got := secret(t, s, serverID, mine, APIKey); got != "key" {
		t.Fatalf("keeping api_key lost the key: %q", got)
	}
	if err := s.KeepSecrets(serverID, mine, ClientSecret); err != nil {
		t.Fatal(err)
	}
	if got := secret(t, s, serverID, mine, APIKey); got != "" {
		t.Fatalf("removing api_key kept the key: %q", got)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Error("a file with no secrets is kept")
	}
	s.SetSecret(serverID, mine, ClientSecret, "client-secret")
	s.BindIssuer(serverID, mine, "client-secret", "https://as.example")
	s.SetSecret(serverID, mine, APIKey, "key")
	if err := s.KeepSecrets(serverID, mine, APIKey); err != nil {
		t.Fatal(err)
	}
	if got, issuer, _ := s.ClientSecret(serverID, mine); got != "" || issuer != "" {
		t.Fatalf("adding api_key kept the client secret %q bound to %q", got, issuer)
	}
	if got := secret(t, s, serverID, mine, APIKey); got != "key" {
		t.Fatalf("adding api_key lost the key: %q", got)
	}
}

func TestDeleteSecrets(t *testing.T) {
	s, _ := newStore(t)
	other := strings.Replace(serverID, "0a1b", "0a1c", 1)
	s.SetSecret(serverID, mine, ClientSecret, "mine")
	s.SetSecret(other, mine, ClientSecret, "other")
	if err := s.DeleteSecrets(serverID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteSecrets(serverID); err != nil {
		t.Errorf("second delete: %v", err)
	}
	if got := secret(t, s, serverID, mine, ClientSecret); got != "" {
		t.Fatalf("deleted secret = %q", got)
	}
	if got := secret(t, s, other, mine, ClientSecret); got != "other" {
		t.Fatalf("another server's secret = %q", got)
	}
	if err := s.SetSecret("../escape", mine, ClientSecret, "x"); err == nil {
		t.Error("saved under a path, not a server ID")
	}
	if err := s.SetSecret(serverID, mine, "token", "x"); err == nil {
		t.Error("saved a secret of no known kind")
	}
}

// Secrets are for the client_id they were typed for: another client reads
// none, setting one for another client drops the rest, and keeping them for
// another client, or none, deletes them.
func TestSecretsAreBoundToTheirClient(t *testing.T) {
	s, _ := newStore(t)
	old, other := Owner{Origin: origin, ClientID: "old"}, Owner{Origin: origin, ClientID: "new"}
	s.SetSecret(serverID, old, ClientSecret, "old-secret")
	for _, owner := range []Owner{other, mine} {
		if got := secret(t, s, serverID, owner, ClientSecret); got != "" {
			t.Fatalf("client %q read %q", owner.ClientID, got)
		}
		if got, _, _ := s.ClientSecret(serverID, owner); got != "" {
			t.Fatalf("client %q was sent %q", owner.ClientID, got)
		}
	}
	if err := s.KeepSecrets(serverID, old, ClientSecret); err != nil {
		t.Fatal(err)
	}
	if got := secret(t, s, serverID, old, ClientSecret); got != "old-secret" {
		t.Fatalf("keeping the same client lost the secret: %q", got)
	}
	s.SetSecret(serverID, other, APIKey, "key")
	if got := secret(t, s, serverID, old, ClientSecret); got != "" {
		t.Fatalf("a secret for another client kept the old one: %q", got)
	}
	s.SetSecret(serverID, old, ClientSecret, "old-secret")
	for _, owner := range []Owner{other, mine} {
		if err := s.KeepSecrets(serverID, owner, ClientSecret); err != nil {
			t.Fatal(err)
		}
		if got := secret(t, s, serverID, old, ClientSecret); got != "" {
			t.Fatalf("a change to client %q kept the secret: %q", owner.ClientID, got)
		}
		s.SetSecret(serverID, old, ClientSecret, "old-secret")
	}
}

// A secrets file that no longer decrypts is deleted by KeepSecrets, as a
// change of owner would, and a new secret replaces it.
func TestKeepSecretsClearsADamagedFile(t *testing.T) {
	s, sessions := newStore(t)
	path := filepath.Join(filepath.Dir(sessions), "secrets", serverID)
	os.MkdirAll(filepath.Dir(path), 0o700)
	if err := os.WriteFile(path, []byte("not sealed by this key, nor long enough"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Secret(serverID, mine, ClientSecret); !errors.Is(err, ErrDamaged) {
		t.Fatalf("damaged file read: %v", err)
	}
	if err := s.KeepSecrets(serverID, mine, ClientSecret); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("KeepSecrets kept a damaged file")
	}
	if err := os.WriteFile(path, []byte("damaged again"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSecret(serverID, mine, APIKey, "key"); err != nil {
		t.Fatal(err)
	}
	if got := secret(t, s, serverID, mine, APIKey); got != "key" {
		t.Fatalf("after a damaged file: %q", got)
	}
}

// A client secret is bound to an authorization server only by BindIssuer,
// which sign-in calls after a code exchange with it succeeded: reading it
// binds nothing, a bound issuer stays until the secret is set again, and a
// secret changed since the exchange is not bound to it.
func TestClientSecretIsBoundToItsIssuer(t *testing.T) {
	s, _ := newStore(t)
	s.SetSecret(serverID, mine, ClientSecret, "first")
	read := func() (string, string) {
		t.Helper()
		secret, issuer, err := s.ClientSecret(serverID, mine)
		if err != nil {
			t.Fatal(err)
		}
		return secret, issuer
	}
	for range 2 {
		if got, issuer := read(); got != "first" || issuer != "" {
			t.Fatalf("ClientSecret = %q bound to %q, want first and unbound", got, issuer)
		}
	}
	if err := s.BindIssuer(serverID, mine, "stale", "https://as.example"); err != nil {
		t.Fatal(err)
	}
	if _, issuer := read(); issuer != "" {
		t.Fatalf("a secret changed since the exchange was bound to %q", issuer)
	}
	if err := s.BindIssuer(serverID, Owner{Origin: origin, ClientID: "other"}, "first", "https://as.example"); err != nil {
		t.Fatal(err)
	}
	if _, issuer := read(); issuer != "" {
		t.Fatalf("another client's exchange bound the secret to %q", issuer)
	}
	if err := s.BindIssuer(serverID, mine, "first", "https://as.example"); err != nil {
		t.Fatal(err)
	}
	if got, issuer := read(); got != "first" || issuer != "https://as.example" {
		t.Fatalf("ClientSecret = %q bound to %q", got, issuer)
	}
	s.BindIssuer(serverID, mine, "first", "https://other.example")
	if _, issuer := read(); issuer != "https://as.example" {
		t.Fatalf("a bound secret was bound again, to %q", issuer)
	}
	s.SetSecret(serverID, mine, APIKey, "key")
	if _, issuer := read(); issuer != "https://as.example" {
		t.Fatalf("setting the API key unbound the client secret: %q", issuer)
	}
	s.SetSecret(serverID, mine, ClientSecret, "second")
	if got, issuer := read(); got != "second" || issuer != "" {
		t.Fatalf("a new secret: %q bound to %q, want unbound", got, issuer)
	}
	// A sign-in that sent no client secret binds nothing, even beside an API key.
	s.SetSecret(serverID, mine, ClientSecret, "")
	if err := s.BindIssuer(serverID, mine, "", "https://as.example"); err != nil {
		t.Fatal(err)
	}
	if _, issuer := read(); issuer != "" {
		t.Fatalf("a sign-in without a secret bound %q", issuer)
	}
}
