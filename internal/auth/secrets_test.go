package auth

import "testing"

// A secret is set and cleared, and only whether it is set is ever told.
func TestSecretIsWriteOnly(t *testing.T) {
	m, _ := newManager(t, "http://127.0.0.1/cb")
	const url = "https://example.com/mcp"
	if err := m.SetSecret(serverID, url, "client", "client_secret", "typed"); err != nil {
		t.Fatal(err)
	}
	if set, err := m.HasSecret(serverID, url, "client", "client_secret"); err != nil || !set {
		t.Fatalf("HasSecret = %v %v", set, err)
	}
	if set, _ := m.HasSecret(serverID, "https://other.example/mcp", "client", "client_secret"); set {
		t.Fatal("another origin has the secret")
	}
	if set, _ := m.HasSecret(serverID, url, "other", "client_secret"); set {
		t.Fatal("another client has the secret")
	}
	if err := m.ForgetSecrets(serverID); err != nil {
		t.Fatal(err)
	}
	if set, _ := m.HasSecret(serverID, url, "client", "client_secret"); set {
		t.Fatal("a forgotten secret is set")
	}
}
