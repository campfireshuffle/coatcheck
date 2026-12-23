package auth

import (
	"testing"

	"github.com/campfireshuffle/coatcheck/internal/vault"
)

// A copy gets the client secret, which is the app's, and never an API
// key, which is an account's, even one stored for the same client.
func TestCopyClientSecretCopiesNoAPIKey(t *testing.T) {
	m, _ := newManager(t, "http://127.0.0.1/cb")
	const url, copyID = "https://example.com/mcp", "01900000-0000-7000-8000-0000000000e2"
	for kind, value := range map[vault.Secret]string{vault.ClientSecret: "cs-1", vault.APIKey: "ak-1"} {
		if err := m.SetSecret(serverID, url, "client", kind, value); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.CopyClientSecret(serverID, copyID, url, "client"); err != nil {
		t.Fatal(err)
	}
	if set, err := m.HasSecret(copyID, url, "client", vault.ClientSecret); err != nil || !set {
		t.Fatalf("client secret copied = %v %v", set, err)
	}
	if set, err := m.HasSecret(copyID, url, "client", vault.APIKey); err != nil || set {
		t.Fatalf("API key copied = %v %v", set, err)
	}
}
