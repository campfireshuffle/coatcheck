package server

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zalando/go-keyring"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/vault"
)

// The admin tools keep a URL server's sign-in fields through an edit and a
// duplicate, and drop them when the server stops being a URL.
func TestEditsKeepSignInFields(t *testing.T) {
	keyring.MockInit()
	path := filepath.Join(t.TempDir(), "config.toml")
	cfg := &config.Config{Listen: config.DefaultListen}
	if _, err := cfg.ReplaceServer("work", &config.Server{URL: "https://example.com/mcp"}, nil); err != nil {
		t.Fatal(err)
	}
	fields := config.SignIn{ClientID: "client", Scopes: []string{"read"}, AuthorizationServer: "https://as.example.com"}
	cfg.Server("work").SignIn = fields
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	h := New(path, cfg, nil).Handler()
	mustTool(t, h, "set_server", `{"server":"work","icon":"W","url":"https://example.com/other"}`)
	mustTool(t, h, "duplicate_server", `{"server":"work","name":"copy"}`)
	saved, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"work", "copy"} {
		if s := saved.Server(name).SignIn; s.ClientID != fields.ClientID || !slices.Equal(s.Scopes, fields.Scopes) || s.AuthorizationServer != fields.AuthorizationServer {
			t.Fatalf("%s lost its sign-in fields: %+v", name, s)
		}
	}
	mustTool(t, h, "set_server", `{"server":"work","command":"echo"}`)
	if saved, err = config.Load(path); err != nil || saved.Server("work").SignIn.ClientID != "" || saved.Server("work").Scopes != nil || saved.Server("work").AuthorizationServer != "" {
		t.Fatalf("a command kept the sign-in fields: %+v %v", saved.Server("work"), err)
	}
	// An API key server keeps its header too, and a folder drops it.
	cfg, _ = config.Load(path)
	cfg.Server("copy").SignIn = config.SignIn{APIKey: "X-Api-Key"}
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	h = New(path, cfg, nil).Handler()
	mustTool(t, h, "set_server", `{"server":"copy","icon":"C"}`)
	if saved, _ = config.Load(path); saved.Server("copy").APIKey != "X-Api-Key" {
		t.Fatalf("an edit dropped api_key: %+v", saved.Server("copy"))
	}
	dir := t.TempDir()
	os.Mkdir(filepath.Join(dir, "review"), 0o700)
	if err := os.WriteFile(filepath.Join(dir, "review", "SKILL.md"), []byte("---\nname: review\ndescription: Review code.\n---\nReview."), 0o600); err != nil {
		t.Fatal(err)
	}
	mustTool(t, h, "set_server", `{"server":"copy","dir":"`+dir+`"}`)
	if saved, _ = config.Load(path); saved.Server("copy").APIKey != "" {
		t.Fatalf("a folder kept api_key: %+v", saved.Server("copy"))
	}
}

// A server's secrets outlive a sign-out, and go with the server: when it is
// removed, stops being a URL, or moves to another origin.
func TestSecretsGoWithTheServer(t *testing.T) {
	for _, tc := range []struct {
		tool, args string
		kept       bool
	}{
		{"sign_out", `{"server":"work"}`, true},
		{"set_server", `{"server":"work","url":"https://example.com/elsewhere"}`, true},
		{"set_server", `{"server":"work","url":"https://other.example/mcp"}`, false},
		{"set_server", `{"server":"work","command":"echo"}`, false},
		{"remove_server", `{"server":"work"}`, false},
	} {
		t.Run(tc.tool+tc.args, func(t *testing.T) {
			keyring.MockInit()
			cfg, path := credentialConfig(t, "https://example.com/mcp")
			if err := store(path).SetSecret(workSrvID, vault.Owner{Origin: vault.Origin("https://example.com")}, vault.ClientSecret, "typed"); err != nil {
				t.Fatal(err)
			}
			h := New(path, cfg, nil).Handler()
			mustTool(t, h, tc.tool, tc.args)
			got, err := store(path).Secret(workSrvID, vault.Owner{Origin: vault.Origin("https://example.com")}, vault.ClientSecret)
			if err != nil || (got == "typed") != tc.kept {
				t.Fatalf("secret %q %v, want kept=%v", got, err, tc.kept)
			}
		})
	}
}

// A client secret is for the client_id it was set for: an edit of the
// file that changes or removes client_id, moves the server to another
// origin, or makes it a command or folder server, deletes it; one that
// changes none of these keeps it.
func TestHandEditsDeleteStaleSecrets(t *testing.T) {
	for _, tc := range []struct {
		name, edit string
		kept       bool
	}{
		{"unchanged", "url = 'https://example.com/other'\nclient_id = 'mine'\n", true},
		{"other client", "url = 'https://example.com/mcp'\nclient_id = 'other'\n", false},
		{"no client", "url = 'https://example.com/mcp'\n", false},
		{"other origin", "url = 'https://other.example/mcp'\nclient_id = 'mine'\n", false},
		{"command", "command = 'true'\n", false},
		{"folder", "dir = 'FOLDER'\n", false},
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
			edit("url = 'https://example.com/mcp'\nclient_id = 'mine'\n")
			cfg, err := config.Load(path)
			if err != nil {
				t.Fatal(err)
			}
			mine := vault.Owner{Origin: vault.Origin("https://example.com"), ClientID: "mine"}
			if err := store(path).SetSecret(workSrvID, mine, vault.ClientSecret, "typed"); err != nil {
				t.Fatal(err)
			}
			s := New(path, cfg, nil)
			edit(strings.ReplaceAll(tc.edit, "FOLDER", t.TempDir()))
			s.reload()
			if got, err := store(path).Secret(workSrvID, mine, vault.ClientSecret); err != nil || (got == "typed") != tc.kept {
				t.Fatalf("secret %q %v, want kept=%v", got, err, tc.kept)
			}
		})
	}
}
