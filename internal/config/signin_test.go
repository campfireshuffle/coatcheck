package config

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The sign-in fields round-trip through config.toml, flat in the server's table.
func TestSignInFieldsRoundTrip(t *testing.T) {
	for _, tc := range []struct{ name, fields, want string }{
		{"client", "client_id = 'my-client'\nscopes = ['read', 'write']\n", "client_id = \"my-client\"\nscopes = [\"read\", \"write\"]\n"},
		{"authorization server", "authorization_server = 'https://login.example.com/tenant'\n", "authorization_server = \"https://login.example.com/tenant\"\n"},
		{"key", "api_key = 'Authorization'\n", "api_key = \"Authorization\"\n"},
		{"raw key", "api_key = 'X-Api-Key'\n", "api_key = \"X-Api-Key\"\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.toml")
			raw := fixture("[[servers]]\nid = '" + serverID + "'\nname = 'gmail'\nurl = 'https://example.com/mcp'\n" + tc.fields)
			if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
				t.Fatal(err)
			}
			cfg, err := Load(path)
			if err != nil {
				t.Fatal(err)
			}
			cfg.Servers[0].Icon = "x" // a change, so Save writes
			if err := cfg.Save(path); err != nil {
				t.Fatal(err)
			}
			saved, _ := os.ReadFile(path)
			lines := strings.Split(string(saved), "\n")
			for i := range lines {
				lines[i] = strings.TrimSpace(lines[i])
			}
			if text := strings.Join(lines, "\n"); !strings.Contains(text, tc.want) || strings.Contains(text, "[servers.") {
				t.Fatalf("saved:\n%s\nwant it to hold, flat:\n%s", saved, tc.want)
			}
			again, err := Load(path)
			if err != nil {
				t.Fatal(err)
			}
			got, want := again.Servers[0].SignIn, cfg.Servers[0].SignIn
			if got.ClientID != want.ClientID || !slices.Equal(got.Scopes, want.Scopes) || got.AuthorizationServer != want.AuthorizationServer || got.APIKey != want.APIKey {
				t.Fatalf("round trip: got %+v, want %+v", got, want)
			}
		})
	}
}

// An API key goes in its header: after "Bearer " in Authorization, as it
// is in any other (decision 004 A′).
func TestAPIKeyDefaults(t *testing.T) {
	for _, tc := range []struct{ header, want string }{
		{"Authorization", "Bearer key"},
		{"authorization", "Bearer key"},
		{"X-Api-Key", "key"},
	} {
		if got := (SignIn{APIKey: tc.header}).KeyValue("key"); got != tc.want {
			t.Errorf("api_key = %q: header value %q, want %q", tc.header, got, tc.want)
		}
	}
}

func TestSignInFieldsValidation(t *testing.T) {
	url := "url = 'https://example.com/mcp'\n"
	for _, tc := range []struct{ name, fields, refusal string }{
		{"client on a folder", "dir = '/tmp'\nclient_id = 'c'\n", "client_id, scopes, authorization_server and api_key need a url"},
		{"scopes on a command", "command = 'echo'\nscopes = ['a']\n", "client_id, scopes, authorization_server and api_key need a url"},
		{"authorization server on a folder", "dir = '/tmp'\nauthorization_server = 'https://as.example.com'\n", "need a url"},
		{"key on a folder", "dir = '/tmp'\napi_key = 'Authorization'\n", "need a url"},
		{"key and client", url + "client_id = 'c'\napi_key = 'Authorization'\n", "api_key cannot be combined with client_id"},
		{"key and scopes", url + "scopes = ['a']\napi_key = 'Authorization'\n", "api_key cannot be combined with scopes"},
		{"key and authorization server", url + "authorization_server = 'https://as.example.com'\napi_key = 'X-Key'\n", "api_key cannot be combined with authorization_server"},
		{"client with a control", url + "client_id = \"a\\u0001\"\n", "client_id"},
		{"empty scope", url + "scopes = ['a', '']\n", "scopes"},
		{"scope with a space", url + "scopes = ['a b']\n", "scopes"},
		{"scope with a quote", url + "scopes = ['a\"']\n", "scopes"},
		{"header with a space", url + "api_key = 'X Key'\n", "api_key"},
		{"header with a colon", url + "api_key = 'X-Key:'\n", "api_key"},
		{"authorization server over http", url + "authorization_server = 'http://as.example.com'\n", "authorization_server"},
		{"authorization server with a query", url + "authorization_server = 'https://as.example.com/?tenant=a'\n", "authorization_server"},
		{"authorization server with a fragment", url + "authorization_server = 'https://as.example.com/#a'\n", "authorization_server"},
		{"authorization server without a host", url + "authorization_server = 'https:///a'\n", "authorization_server"},
		{"authorization server relative", url + "authorization_server = 'as.example.com'\n", "authorization_server"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.toml")
			raw := fixture("[[servers]]\nid = '" + serverID + "'\nname = 'work'\n" + tc.fields)
			if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := Read(path); err == nil || !strings.Contains(err.Error(), "server work:") || !strings.Contains(err.Error(), tc.refusal) {
				t.Fatalf("Read = %v, want a refusal naming %q", err, tc.refusal)
			}
		})
	}
	// Every proxied request carries the api_key header, so it can't be one
	// the transport sets itself or drops at the next hop (RFC 9110 §7.6.1,
	// RFC 9112 §6, §9.6).
	// Nor one the MCP transport sets itself (MCP 2025-11-25, Transports).
	for _, header := range []string{"Host", "content-length", "Transfer-Encoding", "Trailer", "Connection", "TE", "Upgrade", "Keep-Alive", "Proxy-Connection", "Proxy-Authorization", "proxy-authenticate", "Mcp-Session-Id", "mcp-protocol-version"} {
		path := filepath.Join(t.TempDir(), "config.toml")
		raw := fixture("[[servers]]\nid = '" + serverID + "'\nname = 'work'\n" + url + "api_key = '" + header + "'\n")
		if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Read(path); err == nil || !strings.Contains(err.Error(), "server work: api_key") {
			t.Errorf("api_key = %q: Read = %v, want a refusal naming api_key", header, err)
		}
	}
	for _, server := range []string{"https://as.example.com", "https://as.example.com/tenant/", "http://127.0.0.1:8080", "http://localhost:8080/as"} {
		path := filepath.Join(t.TempDir(), "config.toml")
		raw := fixture("[[servers]]\nid = '" + serverID + "'\nname = 'work'\n" + url + "authorization_server = '" + server + "'\n")
		if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Read(path); err != nil {
			t.Errorf("authorization_server %s: %v", server, err)
		}
	}
}

// Replacing a server sets its sign-in fields with the rest of its definition,
// and pointing a name at a URL keeps them, as it keeps the icon.
func TestServerKeepsSignInFields(t *testing.T) {
	cfg := &Config{}
	if err := cfg.SetServer("work", "", "https://example.com/mcp"); err != nil {
		t.Fatal(err)
	}
	fields := SignIn{ClientID: "c", Scopes: []string{"a"}, AuthorizationServer: "https://as.example.com"}
	if _, err := cfg.ReplaceServer("work", &Server{URL: "https://example.com/mcp", SignIn: fields}, nil); err != nil {
		t.Fatal(err)
	}
	same := func(s *Server) bool {
		return s.ClientID == fields.ClientID && slices.Equal(s.Scopes, fields.Scopes) && s.AuthorizationServer == fields.AuthorizationServer
	}
	if s := cfg.Server("work"); !same(s) {
		t.Fatalf("replace lost the fields: %+v", s)
	}
	if err := cfg.SetServer("work", "", "https://example.com/other"); err != nil {
		t.Fatal(err)
	}
	if s := cfg.Server("work"); !same(s) {
		t.Fatalf("set lost the fields: %+v", s)
	}
}

// Each refusal of a sign-in field names that field, as a form shows it;
// one of api_key with an OAuth field names api_key, and one of a field on
// a server without a URL names the field.
func TestSignInRefusalsNameTheirField(t *testing.T) {
	url := "url = 'https://example.com/mcp'\n"
	for _, tc := range []struct{ fields, field string }{
		{"dir = '/tmp'\nclient_id = 'c'\n", "client_id"},
		{"command = 'echo'\nscopes = ['a']\n", "scopes"},
		{"dir = '/tmp'\nauthorization_server = 'https://as.example.com'\n", "authorization_server"},
		{"dir = '/tmp'\napi_key = 'Authorization'\n", "api_key"},
		{url + "client_id = 'c'\napi_key = 'Authorization'\n", "api_key"},
		{url + "api_key = 'X Key'\n", "api_key"},
		{url + "api_key = 'Host'\n", "api_key"},
		{url + "client_id = \"a\\u0001\"\n", "client_id"},
		{url + "scopes = ['a b']\n", "scopes"},
		{url + "authorization_server = 'http://as.example.com'\n", "authorization_server"},
	} {
		path := filepath.Join(t.TempDir(), "config.toml")
		raw := fixture("[[servers]]\nid = '" + serverID + "'\nname = 'work'\n" + tc.fields)
		if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		var field FieldError
		if _, err := Read(path); !errors.As(err, &field) || field.Field != tc.field {
			t.Errorf("%s: Read = %v (field %q), want a refusal naming %s", tc.fields, err, field.Field, tc.field)
		}
	}
}

// By hand, scopes = [] is no scopes, as an empty value is on the other
// surfaces: the field is unset, so api_key may go with it.
func TestEmptyScopesAreUnset(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	raw := fixture("[[servers]]\nid = '" + serverID + "'\nname = 'work'\nurl = 'https://example.com/mcp'\nscopes = []\napi_key = 'X-Key'\n")
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Read(path)
	if err != nil {
		t.Fatal(err)
	}
	if scopes := cfg.Servers[0].Scopes; scopes != nil {
		t.Fatalf("scopes = %q, want unset", scopes)
	}
}
