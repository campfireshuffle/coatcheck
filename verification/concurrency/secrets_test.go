package concurrency

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/campfireshuffle/coatcheck/internal/vault"
)

// A server's secrets follow it: a copy gets the client secret but not the
// API key, a restart keeps them, clearing api_key or removing the server
// deletes them, and a secret that cannot be saved says so and leaves
// the stored one as it was.
func TestSecretsFollowTheServer(t *testing.T) {
	h := fixture(t)
	app := vault.Owner{Origin: vault.Origin(h.upstreams[0]), ClientID: "app"}
	keyed := vault.Owner{Origin: vault.Origin(h.upstreams[1])}
	secret := func(id string, owner vault.Owner, kind vault.Secret) string {
		t.Helper()
		value, err := h.store().Secret(id, owner, kind)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	h.expect(204, "set_server", `{"server":"work-x","client_id":"app","client_secret":"cs-1"}`)
	h.expect(204, "set_server", `{"server":"other","api_key":"X-Key","api_key_value":"ak-1"}`)
	h.expect(204, "duplicate_server", `{"server":"work-x","name":"copy-x"}`)
	h.expect(204, "duplicate_server", `{"server":"other","name":"copy-other"}`)
	h.reopen()
	workX, copyX, other, copyOther := h.id("work-x"), h.id("copy-x"), h.id("other"), h.id("copy-other")
	if secret(workX, app, vault.ClientSecret) != "cs-1" || secret(copyX, app, vault.ClientSecret) != "cs-1" {
		t.Fatal("the copy or a restart lost the client secret")
	}
	if secret(other, keyed, vault.APIKey) != "ak-1" || secret(copyOther, keyed, vault.APIKey) != "" {
		t.Fatal("the copy got the API key, or the original lost it")
	}

	h.expect(204, "set_server", `{"server":"other","api_key":""}`)
	if secret(other, keyed, vault.APIKey) != "" {
		t.Fatal("clearing api_key kept its key")
	}
	h.expect(204, "remove_server", `{"server":"work-x"}`)
	if secret(workX, app, vault.ClientSecret) != "" || secret(copyX, app, vault.ClientSecret) != "cs-1" {
		t.Fatal("removing a server kept its secret, or took its copy's")
	}

	folder := filepath.Join(filepath.Dir(h.sessions()), "secrets")
	if err := os.Chmod(folder, 0o500); err != nil {
		t.Fatal(err)
	}
	w := h.request("POST", "/v1/admin/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"set_server","arguments":{"server":"copy-x","client_secret":"cs-2"}}}`)
	os.Chmod(folder, 0o700)
	if !strings.Contains(w.Body.String(), `"warning":"the client secret could not be saved"`) {
		t.Fatalf("an unwritable folder: %s", w.Body)
	}
	if secret(copyX, app, vault.ClientSecret) != "cs-1" {
		t.Fatal("a failed save changed the secret")
	}
}
