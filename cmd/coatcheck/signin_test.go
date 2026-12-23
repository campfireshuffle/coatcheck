package main

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/oauth2"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/server"
	"github.com/campfireshuffle/coatcheck/internal/vault"
)

// runPiped is runCLI with input piped to stdin, as `op read … | coatcheck …` does.
func runPiped(t *testing.T, input string, args ...string) (string, error) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		w.WriteString(input)
		w.Close()
	}()
	stdin := os.Stdin
	os.Stdin = r
	defer func() { os.Stdin = stdin; r.Close() }()
	return runCLI(t, args...)
}

// transcript is everything the commands of a test wrote, so the test can
// check that none shows a secret.
type transcript []string

func (s *transcript) run(t *testing.T, input string, args ...string) (string, error) {
	t.Helper()
	out, err := runPiped(t, input, args...)
	*s = append(*s, out)
	if err != nil {
		*s = append(*s, err.Error())
	}
	return out, err
}

func (s *transcript) must(t *testing.T, input string, args ...string) string {
	t.Helper()
	out, err := s.run(t, input, args...)
	if err != nil {
		t.Fatalf("%v: %v\n%s", args, err, out)
	}
	return out
}

// jsonStatus is the row of server name in status --json.
func (s *transcript) jsonStatus(t *testing.T, name string) server.ServerStatus {
	t.Helper()
	var st server.Status
	if err := json.Unmarshal([]byte(s.must(t, "", "status", "--json")), &st); err != nil {
		t.Fatal(err)
	}
	if row := find(st, name); row != nil {
		return *row
	}
	t.Fatalf("no server %s", name)
	return server.ServerStatus{}
}

// server edit sets and clears each sign-in field with its flag; an empty
// value clears one. Status shows them, and the method and state.
func TestSignInFlags(t *testing.T) {
	cfg := &config.Config{Listen: config.DefaultListen}
	if err := cfg.SetServer("work", "", "https://example.com/mcp"); err != nil {
		t.Fatal(err)
	}
	path := daemon(t, cfg)
	var s transcript
	if out := s.must(t, "", "server", "edit", "--server", "work", "--client-id", "app", "--scope", "read", "--scope", "write", "--authorization-server", "https://as.example.com"); out != "changed work\n" {
		t.Fatalf("edit = %q", out)
	}
	saved, _ := config.Load(path)
	if f := saved.Server("work").SignIn; f.ClientID != "app" || !slices.Equal(f.Scopes, []string{"read", "write"}) || f.AuthorizationServer != "https://as.example.com" {
		t.Fatalf("saved %+v", f)
	}
	if row := s.jsonStatus(t, "work"); row.ClientID != "app" || row.SignInMethod != server.MethodPreregistered || row.SignInState != server.StateSignedOut {
		t.Fatalf("status --json: %+v", row.SignInView)
	}
	if out := s.must(t, "", "status"); !strings.Contains(out, "work  http  -  not signed in (pre-registered)  http") {
		t.Fatalf("status:\n%s", out)
	}
	s.must(t, "", "server", "edit", "--server", "work", "--client-id", "", "--scope", "", "--authorization-server", "")
	if saved, _ = config.Load(path); saved.Server("work").ClientID != "" || saved.Server("work").Scopes != nil || saved.Server("work").AuthorizationServer != "" {
		t.Fatalf("cleared %+v", saved.Server("work").SignIn)
	}
	// A new server takes them too.
	s.must(t, "", "server", "add", "--name", "other", "--url", "https://example.com/other", "--scope", "files")
	if saved, _ = config.Load(path); !slices.Equal(saved.Server("other").Scopes, []string{"files"}) {
		t.Fatalf("add: %+v", saved.Server("other").SignIn)
	}
}

// Secrets are never flag values: --client-secret and --api-key read them
// from stdin when it is piped, less the final line break. Enter alone at
// the client secret is a public client; an API key cannot be empty.
// --api-key=HEADER picks the header, --api-key alone keeps the server's or
// takes Authorization, and --api-key= clears it with its key. No output
// and no config shows a secret.
func TestSecretFlags(t *testing.T) {
	cfg := &config.Config{Listen: config.DefaultListen}
	if err := cfg.SetServer("work", "", "https://example.com/mcp"); err != nil {
		t.Fatal(err)
	}
	path := daemon(t, cfg)
	id := cfg.Server("work").ID
	const clientSecret, apiKey = "cs-piped-secret", "ak-piped-key"
	var s transcript
	secrets := vault.NewStore(config.Sessions(path))
	app := vault.Owner{Origin: vault.Origin("https://example.com/mcp"), ClientID: "app"}

	if _, err := s.run(t, clientSecret, "server", "edit", "--server", "work", "--client-secret"); err == nil ||
		err.Error() != "work: a client secret needs a client ID; next: coatcheck server edit --server work --client-id ID --client-secret" {
		t.Fatalf("a client secret without a client ID: %v", err)
	}
	s.must(t, clientSecret+"\n", "server", "edit", "--server", "work", "--client-id", "app", "--client-secret")
	if got, _, err := secrets.ClientSecret(id, app); err != nil || got != clientSecret {
		t.Fatalf("stored %q %v", got, err)
	}
	if row := s.jsonStatus(t, "work"); !row.ClientSecretSet {
		t.Fatalf("status: %+v", row.SignInView)
	}
	s.must(t, "\n", "server", "edit", "--server", "work", "--client-secret")
	if got, _, _ := secrets.ClientSecret(id, app); got != "" {
		t.Fatalf("Enter kept the secret %q", got)
	}

	if _, err := s.run(t, "x", "server", "edit", "--server", "work", "--client-secret", "--api-key"); err == nil || !strings.Contains(err.Error(), "cannot be combined") {
		t.Fatalf("both secrets: %v", err)
	}
	if _, err := s.run(t, "x", "server", "add", "--name", "new", "--url", "https://example.com/new", "--client-secret"); err == nil || err.Error() != "server add: --client-secret needs --client-id" {
		t.Fatalf("add with a secret and no client: %v", err)
	}
	if _, err := s.run(t, "", "server", "edit", "--server", "work", "--client-id", "", "--api-key"); err == nil || !strings.Contains(err.Error(), "no API key") {
		t.Fatalf("an empty key: %v", err)
	}
	keyOf := func() string {
		t.Helper()
		got, err := secrets.Secret(id, vault.Owner{Origin: vault.Origin("https://example.com/mcp")}, vault.APIKey)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	s.must(t, apiKey+"\r\n", "server", "edit", "--server", "work", "--client-id", "", "--api-key")
	if saved, _ := config.Load(path); saved.Server("work").APIKey != "Authorization" || saved.Server("work").ClientID != "" || keyOf() != apiKey {
		t.Fatalf("api key: %+v %q", saved.Server("work").SignIn, keyOf())
	}
	if out := s.must(t, "", "status"); !strings.Contains(out, "work  http  -  key set  http") {
		t.Fatalf("status:\n%s", out)
	}
	s.must(t, apiKey+"-2", "server", "edit", "--server", "work", "--api-key=X-Api-Key")
	s.must(t, apiKey+"-3", "server", "edit", "--server", "work", "--api-key")
	if saved, _ := config.Load(path); saved.Server("work").APIKey != "X-Api-Key" || keyOf() != apiKey+"-3" {
		t.Fatalf("--api-key alone: %+v %q", saved.Server("work").SignIn, keyOf())
	}
	if out := s.must(t, "", "sign-in", "--server", "work"); out != "work: uses an API key\n" {
		t.Fatalf("sign-in = %q", out)
	}
	s.must(t, "", "server", "duplicate", "--server", "work")
	s.must(t, "", "server", "edit", "--server", "work", "--api-key=")
	if saved, _ := config.Load(path); saved.Server("work").APIKey != "" || keyOf() != "" {
		t.Fatalf("--api-key=: %+v %q", saved.Server("work").SignIn, keyOf())
	}
	s.must(t, "", "status", "--json")
	s.must(t, "", "export")
	raw, _ := os.ReadFile(path)
	for _, secret := range []string{clientSecret, apiKey} {
		for _, out := range append(s, string(raw)) {
			if strings.Contains(out, secret) {
				t.Fatalf("%q shows in %q", secret, out)
			}
		}
	}
}

// Status names what each server needs next under the table, and that a
// sign-in without a refresh token lasts until its access token expires;
// add and duplicate say what a new server needs.
func TestStatusNotes(t *testing.T) {
	cfg := &config.Config{Listen: config.DefaultListen}
	if err := cfg.SetServer("work", "", "https://example.com/mcp"); err != nil {
		t.Fatal(err)
	}
	id := cfg.Server("work").ID
	servedWith(t, cfg, func(path string) {
		session := vault.NewSession(&oauth2.Config{ClientID: "registered-1"}, &oauth2.Token{AccessToken: "a", TokenType: "Bearer", Expiry: time.Now().Add(time.Hour)})
		session.ResourceOrigin = vault.Origin("https://example.com/mcp")
		if err := vault.NewStore(config.Sessions(path)).Save(id, session); err != nil {
			t.Fatal(err)
		}
	})
	var s transcript
	if out := s.must(t, "ak-1", "server", "add", "--name", "keyed", "--url", "https://example.com/keyed", "--api-key=X-Api-Key"); strings.Contains(out, "next:") {
		t.Fatalf("add with a key:\n%s", out)
	}
	if out := s.must(t, "", "server", "duplicate", "--server", "keyed"); !strings.HasSuffix(out, "\n    next: coatcheck server edit --server keyed-2 --api-key\n") {
		t.Fatalf("duplicate:\n%s", out)
	}
	// Columns are as wide as their widest cell: compare words.
	out := strings.Join(strings.Fields(s.must(t, "", "status")), " ")
	for _, want := range []string{
		"keyed http - key set http",
		"keyed-2 http - needs an API key http",
		"work http - signed in (registered) http",
		" keyed-2: next: coatcheck server edit --server keyed-2 --api-key work: the sign-in lasts until its access token expires",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("status lacks %q:\n%s", want, out)
		}
	}
	if row := s.jsonStatus(t, "work"); row.SignInMethod != server.MethodRegistered || !row.NoRefreshToken {
		t.Fatalf("status --json: %+v", row)
	}
}
