package main

import (
	"cmp"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/oauth2"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/server"
	"github.com/campfireshuffle/coatcheck/internal/vault"
)

// find is the server ref names, by name or ID, or nil.
func find(st server.Status, ref string) *server.ServerStatus {
	for i, s := range st.Servers {
		if s.Name == ref || s.ID == ref {
			return &st.Servers[i]
		}
	}
	return nil
}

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
	if _, err := cfg.ReplaceServer("work", &config.Server{URL: "https://example.com/mcp"}, nil); err != nil {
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
	// An empty value clears each, in either spelling, as an empty --env does.
	for _, clear := range [][]string{{"--client-id", "", "--scope", "", "--authorization-server", ""}, {"--client-id=", "--scope=", "--authorization-server="}} {
		s.must(t, "", "server", "edit", "--server", "work", "--client-id", "app", "--scope", "read", "--authorization-server", "https://as.example.com")
		s.must(t, "", append([]string{"server", "edit", "--server", "work"}, clear...)...)
		if saved, _ = config.Load(path); saved.Server("work").ClientID != "" || saved.Server("work").Scopes != nil || saved.Server("work").AuthorizationServer != "" {
			t.Fatalf("%v left %+v", clear, saved.Server("work").SignIn)
		}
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
// --api-key-header picks the header, --api-key alone keeps the server's or
// takes Authorization, and --api-key-header= clears it with its key. No
// output and no config shows a secret.
func TestSecretFlags(t *testing.T) {
	cfg := &config.Config{Listen: config.DefaultListen}
	if _, err := cfg.ReplaceServer("work", &config.Server{URL: "https://example.com/mcp"}, nil); err != nil {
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
	// --client-id asks for the secret only on a terminal: piped in, it
	// leaves the stored one as it is.
	s.must(t, "not-a-secret", "server", "edit", "--server", "work", "--client-id", "app")
	if got, _, _ := secrets.ClientSecret(id, app); got != clientSecret {
		t.Fatalf("--client-id from a pipe stored %q", got)
	}
	s.must(t, "\n", "server", "edit", "--server", "work", "--client-secret")
	if got, _, _ := secrets.ClientSecret(id, app); got != "" {
		t.Fatalf("Enter kept the secret %q", got)
	}

	for args, want := range map[string]string{
		"--client-secret --api-key":              "--client-secret and --api-key can't be used together",
		"--api-key --client-id app":              `work: an API key needs the header that carries it; next: coatcheck server edit --server work --client-id="" --api-key`,
		"--api-key-header X-Key --client-id app": "work: api_key cannot be combined with client_id",
		"--api-key --api-key-header=":            `work: an API key needs the header that carries it; next: coatcheck server edit --server work --client-id="" --api-key`,
	} {
		if _, err := s.run(t, "x", append([]string{"server", "edit", "--server", "work"}, strings.Fields(args)...)...); err == nil || err.Error() != want {
			t.Errorf("%s: %v, want %q", args, err, want)
		}
	}
	if _, err := s.run(t, "x", "server", "add", "--name", "new", "--url", "https://example.com/new", "--client-secret"); err == nil || err.Error() != "new: client_secret needs client_id" {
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
	s.must(t, apiKey+"-2", "server", "edit", "--server", "work", "--api-key", "--api-key-header", "X-Api-Key")
	s.must(t, apiKey+"-3", "server", "edit", "--server", "work", "--api-key")
	if saved, _ := config.Load(path); saved.Server("work").APIKey != "X-Api-Key" || keyOf() != apiKey+"-3" {
		t.Fatalf("--api-key alone: %+v %q", saved.Server("work").SignIn, keyOf())
	}
	if out := s.must(t, "", "sign-in", "--server", "work"); out != "work: uses an API key\n" {
		t.Fatalf("sign-in = %q", out)
	}
	s.must(t, "", "server", "duplicate", "--server", "work")
	s.must(t, "", "server", "edit", "--server", "work", "--api-key-header=")
	if saved, _ := config.Load(path); saved.Server("work").APIKey != "" || keyOf() != "" {
		t.Fatalf("--api-key-header=: %+v %q", saved.Server("work").SignIn, keyOf())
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
	if _, err := cfg.ReplaceServer("work", &config.Server{URL: "https://example.com/mcp"}, nil); err != nil {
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
	if out := s.must(t, "ak-1", "server", "add", "--name", "keyed", "--url", "https://example.com/keyed", "--api-key", "--api-key-header", "X-Api-Key"); strings.Contains(out, "next:") {
		t.Fatalf("add with a key:\n%s", out)
	}
	if out := s.must(t, "", "server", "duplicate", "--server", "keyed"); !strings.HasSuffix(out, "\n    next: coatcheck server edit --server keyed-2 --api-key\n") {
		t.Fatalf("duplicate:\n%s", out)
	}
	if out := s.must(t, "", "server", "add", "--name", "offered", "--url", offering(t)); !strings.HasSuffix(out, "\n    next: coatcheck sign-in --server offered\n") {
		t.Fatalf("add a server that offers a sign-in:\n%s", out)
	}
	// Columns are as wide as their widest cell: compare words.
	out := strings.Join(strings.Fields(s.must(t, "", "status")), " ")
	for _, want := range []string{
		"keyed http - key set http",
		"keyed-2 http - needs an API key http",
		"work http - signed in (registered) http",
		"offered http - ready http",
		" keyed-2: needs an API key; next: coatcheck server edit --server keyed-2 --api-key offered: sign-in offered; next: coatcheck sign-in --server offered work: the sign-in lasts until its access token expires",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("status lacks %q:\n%s", want, out)
		}
	}
	if row := s.jsonStatus(t, "work"); row.SignInMethod != server.MethodRegistered || !row.NoRefreshToken {
		t.Fatalf("status --json: %+v", row)
	}
	// A sign-in to a server that offers one says it is signing in; one that
	// fails shows as it would on any server, not as ready.
	const next = "next: coatcheck server edit --server offered --client-id ID"
	if out, err := s.run(t, "", "sign-in", "--server", "offered"); out != "Signing in to offered…\n" || err == nil || err.Error() != "offered: server needs a client ID; "+next {
		t.Fatalf("sign-in to a server that offers one = %q %v", out, err)
	}
	out = strings.Join(strings.Fields(s.must(t, "", "status")), " ")
	if !strings.Contains(out, "offered http - needs client ID http") || !strings.Contains(out, " offered: needs client ID; "+next+" ") || strings.Contains(out, "sign-in offered") {
		t.Errorf("status after a failed sign-in to a server that offers one:\n%s", out)
	}
}

// A secret given as a flag value, as --client-secret=S, --api-key S or
// --api-key=S, is refused before anything is saved, and the refusal does
// not quote it.
func TestSecretFlagsTakeNoValue(t *testing.T) {
	cfg := &config.Config{Listen: config.DefaultListen}
	if _, err := cfg.ReplaceServer("work", &config.Server{URL: "https://example.com/mcp"}, nil); err != nil {
		t.Fatal(err)
	}
	path := daemon(t, cfg)
	const secret = "sk-live-hunter2"
	var s transcript
	for _, tc := range []struct {
		flag string
		args []string
	}{
		{"--client-secret", []string{"--client-id", "app", "--client-secret=" + secret}},
		{"--client-secret", []string{"--client-id", "app", "--client-secret", secret}},
		{"--api-key", []string{"--api-key=" + secret}},
		{"--api-key", []string{"--api-key", secret}},
		{"--api-key", []string{"--api-key", secret, "--api-key-header", "X-Api-Key"}},
	} {
		_, err := s.run(t, "piped", append([]string{"server", "edit", "--server", "work"}, tc.args...)...)
		if want := tc.flag + ": takes no value: type it at the prompt or pipe it in"; err == nil || err.Error() != want {
			t.Errorf("%v: %v, want %q", tc.args, err, want)
		}
	}
	if saved, _ := config.Load(path); !reflect.DeepEqual(saved.Server("work").SignIn, config.SignIn{}) {
		t.Fatalf("saved %+v", saved.Server("work").SignIn)
	}
	for _, out := range s {
		if strings.Contains(out, secret) {
			t.Fatalf("the secret shows in %q", out)
		}
	}
}

// challenging is a loopback server that asks for a sign-in and publishes
// no sign-in metadata.
func challenging(t *testing.T) string {
	t.Helper()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/.well-known/") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("WWW-Authenticate", "Bearer")
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(upstream.Close)
	return upstream.URL + "/mcp"
}

// offering is a loopback server that answers without a token but
// publishes protected resource metadata: it offers a sign-in. Its
// authorization server takes neither a client ID metadata document nor a
// registration: a sign-in to it needs a client ID.
func offering(t *testing.T) string {
	t.Helper()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base := "http://" + r.Host
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/.well-known/oauth-protected-resource/mcp":
			json.NewEncoder(w).Encode(map[string]any{"resource": base + "/mcp", "authorization_servers": []string{base}})
		case "/.well-known/oauth-authorization-server":
			json.NewEncoder(w).Encode(map[string]any{"issuer": base, "authorization_endpoint": base + "/authorize", "token_endpoint": base + "/token",
				"response_types_supported": []string{"code"}, "code_challenge_methods_supported": []string{"S256"}})
		case "/mcp":
			w.Write([]byte(`{"jsonrpc":"2.0","id":0,"result":{}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(upstream.Close)
	return upstream.URL + "/mcp"
}

// registrationless is a loopback server whose authorization server takes
// neither a client ID metadata document nor a registration: a sign-in to
// it needs a client ID.
func registrationless(t *testing.T) string {
	t.Helper()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base := "http://" + r.Host
		reply := func(v any) {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(v)
		}
		switch r.URL.Path {
		case "/.well-known/oauth-protected-resource/mcp":
			reply(map[string]any{"resource": base + "/mcp", "authorization_servers": []string{base}})
		case "/.well-known/oauth-authorization-server":
			reply(map[string]any{"issuer": base, "authorization_endpoint": base + "/authorize", "token_endpoint": base + "/token",
				"response_types_supported": []string{"code"}, "code_challenge_methods_supported": []string{"S256"}})
		case "/mcp":
			w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+base+`/.well-known/oauth-protected-resource/mcp"`)
			w.WriteHeader(http.StatusUnauthorized)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(upstream.Close)
	return upstream.URL + "/mcp"
}

// nexts are the commands after each "next: " in out, one to a line.
func nexts(out string) []string {
	var commands []string
	for line := range strings.SplitSeq(out, "\n") {
		if _, command, ok := strings.Cut(line, "next: "); ok {
			commands = append(commands, strings.TrimRight(command, `",`)) // also in a JSON string
		}
	}
	return commands
}

// Every next step that status, a change or a refusal prints is a command
// this CLI parses, for a server by the name it has now, also after a
// rename, and a change it names goes through. A refusal for a server
// without a URL, or of an add, names no next step.
func TestNextStepsAreCommands(t *testing.T) {
	cfg := &config.Config{Listen: config.DefaultListen}
	if _, err := cfg.ReplaceServer("bare", &config.Server{URL: challenging(t)}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.ReplaceServer("unregistered", &config.Server{URL: registrationless(t)}, nil); err != nil {
		t.Fatal(err)
	}
	daemon(t, cfg)
	var s transcript
	s.run(t, "", "sign-in", "--server", "bare")
	s.run(t, "", "sign-in", "--server", "unregistered")
	s.must(t, "", "server", "edit", "--server", "bare", "--name", "renamed")
	renamed := len(s) // what follows names the servers as they are now
	s.must(t, "", "status")
	s.must(t, "", "status", "--json")
	s.run(t, "", "sign-in", "--server", "renamed")
	s.must(t, "", "server", "add", "--name", "keyed", "--url", "https://example.com/keyed", "--api-key-header", "X-Api-Key")
	s.run(t, "", "sign-in", "--server", "keyed")
	s.must(t, "", "server", "duplicate", "--server", "keyed")
	s.must(t, "", "server", "add", "--name", "plain", "--url", "https://example.com/plain")
	s.run(t, "cs", "server", "edit", "--server", "plain", "--client-secret")
	s.must(t, "", "server", "add", "--name", "tool", "--command", "echo hi")
	s.run(t, "cs", "server", "edit", "--server", "tool", "--client-secret")
	s.run(t, "ak", "server", "edit", "--server", "tool", "--api-key")
	s.run(t, "cs", "server", "add", "--name", "nope", "--url", "https://example.com/nope", "--client-secret")
	// A secret whose field conflicts with the server's: a next step clears
	// it.
	s.must(t, "", "server", "add", "--name", "oauth", "--url", "https://example.com/oauth", "--client-id", "app", "--scope", "a", "--authorization-server", "https://as.example.com")
	s.run(t, "ak", "server", "edit", "--server", "oauth", "--api-key")
	s.run(t, "cs", "server", "edit", "--server", "keyed", "--client-secret")
	s.must(t, "", "status")
	s.must(t, "", "status", "--json")

	var st server.Status
	json.Unmarshal([]byte(s[len(s)-1]), &st)
	var commands, now []string
	for i, out := range s {
		commands = append(commands, nexts(out)...)
		if i >= renamed {
			now = append(now, nexts(out)...)
		}
	}
	for _, out := range []string{s[renamed+1], s[len(s)-1]} {
		var st server.Status
		json.Unmarshal([]byte(out), &st)
		for _, row := range st.Servers {
			if row.Next != "" {
				commands, now = append(commands, row.Next), append(now, row.Next)
			}
		}
	}
	for _, want := range []string{
		"coatcheck server edit --server renamed --authorization-server URL",
		"coatcheck server edit --server unregistered --client-id ID",
		"coatcheck server edit --server keyed --api-key",
		"coatcheck server edit --server keyed-2 --api-key",
		"coatcheck sign-in --server plain",
		"coatcheck server edit --server plain --client-id ID --client-secret",
		`coatcheck server edit --server keyed --api-key-header="" --client-id ID --client-secret`,
		`coatcheck server edit --server oauth --client-id="" --scope="" --authorization-server="" --api-key`,
	} {
		if !slices.Contains(commands, want) {
			t.Errorf("no next step %q in %q", want, commands)
		}
	}
	for _, command := range commands {
		args := strings.Fields(command)
		for i, arg := range args {
			args[i] = cmp.Or(map[string]string{"ID": "app", "URL": "https://as.example.com"}[arg], strings.TrimSuffix(arg, `""`))
		}
		if args[0] != "coatcheck" {
			t.Errorf("%q is not a coatcheck command", command)
			continue
		}
		parser, err := newParser()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := parser.Parse(args[1:]); err != nil {
			t.Errorf("%q: %v", command, err)
		}
	}
	for _, command := range now {
		args := strings.Fields(command)
		if i := slices.Index(args, "--server"); i < 0 || find(st, args[i+1]) == nil || find(st, args[i+1]).Name != args[i+1] {
			t.Errorf("%q names no server by its name", command)
		}
	}
	// Each change a next step names goes through, with any secret it asks
	// for piped in. A sign-in step is only parsed: it would leave loopback.
	slices.Sort(now)
	for _, command := range slices.Compact(now) {
		args := strings.Fields(command)[1:]
		if args[0] != "server" {
			continue
		}
		for i, arg := range args {
			// The shell reads an empty --flag="" as --flag=.
			args[i] = cmp.Or(map[string]string{"ID": "app", "URL": "https://as.example.com"}[arg], strings.TrimSuffix(arg, `""`))
		}
		if out, err := runPiped(t, "next-step-secret", args...); err != nil {
			t.Errorf("%q: %v\n%s", command, err, out)
		}
	}
}

// A piped secret of 64 KB is taken; one byte more is refused, and the
// refusal quotes none of it.
func TestLongPipedSecretIsRefused(t *testing.T) {
	cfg := &config.Config{Listen: config.DefaultListen}
	if _, err := cfg.ReplaceServer("keyed", &config.Server{URL: "https://example.com/keyed"}, nil); err != nil {
		t.Fatal(err)
	}
	daemon(t, cfg)
	keyed := func() *server.ServerStatus {
		var st server.Status
		out, _ := runCLI(t, "status", "--json")
		json.Unmarshal([]byte(out), &st)
		return find(st, "keyed")
	}
	secret := strings.Repeat("L", 64<<10+1)
	out, err := runPiped(t, secret, "server", "edit", "--server", "keyed", "--api-key")
	if err == nil || err.Error() != "the secret piped in is over 64 KB" {
		t.Fatalf("refusal: %v", err)
	}
	if strings.Contains(out, "LLLLLLLL") || strings.Contains(err.Error(), "LLLLLLLL") {
		t.Fatalf("the secret shows: %q %v", out, err)
	}
	if row := keyed(); row == nil || row.APIKeySet || row.APIKeyHeader != "" {
		t.Fatalf("the long key changed the server: %+v", row)
	}
	if out, err := runPiped(t, secret[1:], "server", "edit", "--server", "keyed", "--api-key"); err != nil {
		t.Fatalf("a 64 KB key: %v\n%s", err, out)
	}
	if row := keyed(); row == nil || !row.APIKeySet {
		t.Fatalf("the 64 KB key was not set: %+v", row)
	}
}

// Adding api_key to a signed-in server says that is what signed it out,
// and gives the server's own next step, which goes through, or none once
// the key is set: never a sign-in, which an API key server refuses.
func TestAPIKeySignOutSaysWhy(t *testing.T) {
	next := "coatcheck server edit --server keyed --api-key"
	for _, tc := range []struct {
		input string
		args  []string
		want  string
	}{
		{"", []string{"--api-key-header", "X-API-Key"}, "changed keyed\n  signed out: the server uses an API key\n    next: " + next + "\n"},
		{"AK-SECRET-1\n", []string{"--api-key-header", "X-API-Key", "--api-key"}, "changed keyed\n  signed out: the server uses an API key\n"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			cfg := &config.Config{Listen: config.DefaultListen}
			srv, err := cfg.ReplaceServer("keyed", &config.Server{URL: "https://example.com/mcp"}, nil)
			if err != nil {
				t.Fatal(err)
			}
			servedWith(t, cfg, func(path string) {
				session := &vault.Session{ResourceOrigin: vault.Origin(srv.URL), Token: &oauth2.Token{AccessToken: "session"}}
				if err := vault.NewStore(config.Sessions(path)).Save(srv.ID, session); err != nil {
					t.Fatal(err)
				}
			})
			var s transcript
			if out := s.must(t, tc.input, append([]string{"server", "edit", "--server", "keyed"}, tc.args...)...); out != tc.want {
				t.Errorf("got %q", out)
			}
			if strings.Contains(tc.want, "next: ") {
				s.must(t, "AK-SECRET-2\n", strings.Fields(next)[1:]...) // the next step goes through
			}
			for _, out := range s {
				if strings.Contains(out, "AK-SECRET") {
					t.Fatalf("a key shows: %q", out)
				}
			}
		})
	}
}
