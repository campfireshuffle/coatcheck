package config

import (
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
)

// The sign-in fields round-trip through config.toml, flat in the server's table.
func TestSignInFieldsRoundTrip(t *testing.T) {
	for _, fields := range []string{
		"client_id = \"my-client\"\nscopes = [\"read\", \"write\"]\n",
		"authorization_server = \"https://login.example.com/tenant\"\n",
		"api_key = \"Authorization\"\n",
		"api_key = \"X-Api-Key\"\n",
	} {
		cfg, path, err := load(t, team(exampleURL+fields))
		if err != nil {
			t.Fatal(err)
		}
		cfg.Servers[0].Icon = "x" // a change, so Save writes
		if err := cfg.Save(path); err != nil {
			t.Fatal(err)
		}
		saved, _ := os.ReadFile(path)
		if text := strings.ReplaceAll(string(saved), "\n  ", "\n"); !strings.Contains(text, fields) || strings.Contains(text, "[servers.") {
			t.Fatalf("saved:\n%s\nwant it to hold, flat:\n%s", saved, fields)
		}
		if again, err := Load(path); err != nil || !reflect.DeepEqual(again.Servers[0].SignIn, cfg.Servers[0].SignIn) {
			t.Fatalf("round trip: got %+v, %v, want %+v", again, err, cfg.Servers[0].SignIn)
		}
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

// Each refusal names the server and carries the field it is about, as a form
// shows it: api_key for one of api_key with an OAuth field.
func TestSignInFieldsValidation(t *testing.T) {
	const needsURL = "client_id, scopes, authorization_server and api_key need a url"
	for _, tc := range []struct{ fields, field, refusal string }{
		{"dir = '/tmp'\nclient_id = 'c'", "client_id", needsURL},
		{"command = 'echo'\nscopes = ['a']", "scopes", needsURL},
		{"dir = '/tmp'\nauthorization_server = 'https://as.example.com'", "authorization_server", needsURL},
		{"dir = '/tmp'\napi_key = 'Authorization'", "api_key", needsURL},
		{exampleURL + "client_id = 'c'\napi_key = 'Authorization'", "api_key", "api_key cannot be combined with client_id"},
		{exampleURL + "scopes = ['a']\napi_key = 'Authorization'", "api_key", "api_key cannot be combined with scopes"},
		{exampleURL + "authorization_server = 'https://as.example.com'\napi_key = 'X-Key'", "api_key", "api_key cannot be combined with authorization_server"},
		{exampleURL + "client_id = \"a\\u0001\"", "client_id", "client_id must"},
		{exampleURL + "scopes = ['a', '']", "scopes", "scopes must"},
		{exampleURL + "scopes = ['a b']", "scopes", "scopes must"},
		{exampleURL + "scopes = ['a\"']", "scopes", "scopes must"},
		{exampleURL + "api_key = 'X Key'", "api_key", "api_key must"},
		{exampleURL + "api_key = 'X-Key:'", "api_key", "api_key must"},
	} {
		refused(t, tc.fields, tc.field, tc.refusal)
	}
	for _, server := range []string{"http://as.example.com", "https://as.example.com/?tenant=a", "https://as.example.com/#a", "https:///a", "as.example.com"} {
		refused(t, exampleURL+"authorization_server = '"+server+"'", "authorization_server", "authorization_server must")
	}
	for _, server := range []string{"https://as.example.com", "https://as.example.com/tenant/", "http://127.0.0.1:8080", "http://localhost:8080/as"} {
		if _, _, err := load(t, team(exampleURL+"authorization_server = '"+server+"'")); err != nil {
			t.Errorf("authorization_server %s: %v", server, err)
		}
	}
	// Every proxied request carries the api_key header, so it can't be one
	// the transport sets itself or drops at the next hop (RFC 9110 §7.6.1,
	// RFC 9112 §6, §9.6), nor one the MCP transport sets itself (MCP
	// 2025-11-25, Transports).
	for _, header := range []string{"Host", "content-length", "Transfer-Encoding", "Trailer", "Connection", "TE", "Upgrade", "Keep-Alive", "Proxy-Connection", "Proxy-Authorization", "proxy-authenticate", "Mcp-Session-Id", "mcp-protocol-version"} {
		refused(t, exampleURL+"api_key = '"+header+"'", "api_key", "api_key cannot be "+header)
	}
}

// refused loads a server with these fields and wants a refusal about field.
func refused(t *testing.T, fields, field, refusal string) {
	t.Helper()
	_, path, err := load(t, team(fields))
	var named FieldError
	if !errors.As(err, &named) || named.Field != field || !strings.HasPrefix(err.Error(), path+": team: "+refusal) {
		t.Errorf("%s: Load = %v (field %q), want %q about %s", fields, err, named.Field, refusal, field)
	}
}

// Replacing a server sets its sign-in fields with the rest of its definition.
func TestServerKeepsSignInFields(t *testing.T) {
	cfg := &Config{}
	if err := setServer(cfg, "work", "", "https://example.com/mcp"); err != nil {
		t.Fatal(err)
	}
	fields := SignIn{ClientID: "c", Scopes: []string{"a"}, AuthorizationServer: "https://as.example.com"}
	s, err := cfg.ReplaceServer("work", &Server{URL: "https://example.com/mcp", SignIn: fields}, nil)
	if err != nil || !reflect.DeepEqual(s.SignIn, fields) {
		t.Fatalf("replace lost the fields: %+v, %v", s, err)
	}
}

// By hand, scopes = [] is no scopes, as an empty value is on the other
// surfaces: the field is unset, so api_key may go with it.
func TestEmptyScopesAreUnset(t *testing.T) {
	cfg, _, err := load(t, team(exampleURL+"scopes = []\napi_key = 'X-Key'"))
	if err != nil || cfg.Servers[0].Scopes != nil {
		t.Fatalf("Load = %+v, %v, want scopes unset", cfg, err)
	}
}
