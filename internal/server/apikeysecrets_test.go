package server

import (
	"os"
	"strings"
	"testing"

	"github.com/zalando/go-keyring"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/vault"
)

// An API key is for a server with api_key: an edit of the file that removes
// api_key deletes it, so adding api_key back needs a new key. One that moves
// the server to another origin deletes it too; one that keeps api_key, even
// in another header, keeps it.
func TestHandEditsDeleteStaleAPIKey(t *testing.T) {
	for _, tc := range []struct {
		name  string
		edits []string
		kept  bool
	}{
		{"unchanged", []string{"url = 'https://example.com/other'\napi_key = 'X-Api-Key'\n"}, true},
		{"other header", []string{"url = 'https://example.com/mcp'\napi_key = 'Authorization'\n"}, true},
		{"no api_key", []string{"url = 'https://example.com/mcp'\n"}, false},
		{"api_key removed and added back", []string{"url = 'https://example.com/mcp'\n", "url = 'https://example.com/mcp'\napi_key = 'X-Api-Key'\n"}, false},
		{"other origin", []string{"url = 'https://other.example/mcp'\napi_key = 'X-Api-Key'\n"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			keyring.MockInit()
			_, path := credentialConfig(t, "https://example.com/mcp")
			raw, _ := os.ReadFile(path)
			edit := func(server string) {
				t.Helper()
				body := strings.Replace(string(raw), "url = 'https://example.com/mcp'\n", server, 1)
				if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			edit("url = 'https://example.com/mcp'\napi_key = 'X-Api-Key'\n")
			cfg, err := config.Load(path)
			if err != nil {
				t.Fatal(err)
			}
			mine := vault.Owner{Origin: vault.Origin("https://example.com")}
			if err := store(path).SetSecret(workSrvID, mine, vault.APIKey, "typed"); err != nil {
				t.Fatal(err)
			}
			s := New(path, cfg, nil)
			for _, e := range tc.edits {
				edit(e)
				s.reload()
			}
			if got, err := store(path).Secret(workSrvID, mine, vault.APIKey); err != nil || (got == "typed") != tc.kept {
				t.Fatalf("API key %q %v, want kept=%v", got, err, tc.kept)
			}
		})
	}
}
