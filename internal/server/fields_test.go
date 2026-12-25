package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/zalando/go-keyring"
)

// A refusal names the input field it is about, so a form can show it there.
func TestRefusalNamesTheField(t *testing.T) {
	keyring.MockInit()
	cfg, path := credentialConfig(t, "https://example.com/mcp")
	h := New(path, cfg, nil).Handler()
	mustTool(t, h, "set_server", `{"name":"other","url":"https://example.com/other"}`)
	bad := filepath.Join(t.TempDir(), "hello")
	if err := os.MkdirAll(bad, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bad, "SKILL.md"), []byte("---\nname: other\ndescription: d\n---\nx"), 0o600); err != nil {
		t.Fatal(err)
	}
	self := "http://" + config.DefaultListen + "/v1/mcp/work"
	for args, want := range map[string]string{
		`{"name":"Local","url":"https://example.com/a"}`:                        "name",
		`{"name":"01900000-0000-7000-8000-000000000001","url":"https://e.com"}`: "name",
		`{"name":"work","url":"https://example.com/a"}`:                         "name",
		`{"server":"other","name":"work"}`:                                      "name",
		`{"server":"work","dir":"` + filepath.Dir(bad) + `"}`:                   "dir",
		`{"server":"work","dir":"` + filepath.Join(bad, "missing") + `"}`:       "dir",
		`{"server":"work","dir":"relative"}`:                                    "dir",
		`{"server":"work","url":"ftp://example.com"}`:                           "url",
		`{"server":"work","url":"http://example.com/mcp"}`:                      "url",
		`{"server":"work","url":"https://example.com/mcp?a=1"}`:                 "url",
		`{"server":"work","url":"` + self + `"}`:                                "url",
		`{"server":"work","command":"a 'b"}`:                                    "command",
		`{"server":"work","command":"a","env":{"1A":"x"}}`:                      "env",
		`{"server":"work","command":"a","cwd":"relative"}`:                      "cwd",
		`{"server":"work","url":"https://example.com/a","cwd":"/tmp"}`:          "cwd",
		`{"server":"work","icon":"a\u0007"}`:                                    "icon",
		`{"server":"work","profiles":["nobody"]}`:                               "profiles",
		`{"server":"work","client_id":"c","api_key":"Authorization"}`:           "api_key",
		`{"server":"work","api_key":"Mcp-Session-Id"}`:                          "api_key",
		`{"server":"work","client_id":"a\u0001"}`:                               "client_id",
		`{"server":"work","scopes":["a b"]}`:                                    "scopes",
		`{"server":"work","authorization_server":"http://as.example.com"}`:      "authorization_server",
		`{"server":"missing","icon":"x"}`:                                       "server",
		`{"server":"","name":"ghost","url":"https://example.com/a"}`:            "server",
		`{"server":"work","name":""}`:                                           "name",
		`{"server":"work","url":""}`:                                            "url",
		`{"server":"work","dir":""}`:                                            "dir",
		`{"server":"work","command":""}`:                                        "command",
		`{"name":"","url":"https://example.com/a"}`:                             "name",
		`{"url":"https://example.com/a"}`:                                       "name",
		`{"name":"new"}`:                                                        "url",
		`{"name":"new","command":""}`:                                           "command",
		`{}`:                                                                    "name",
	} {
		out, err := callTool(h, "set_server", args)
		var refusal struct{ Field string }
		json.Unmarshal(out, &refusal)
		if err == nil || refusal.Field != want {
			t.Errorf("%s: field %q (%v), want %q", args, refusal.Field, err, want)
		}
	}
	mustTool(t, h, "set_profile", `{"name":"y"}`)
	for call, want := range map[[2]string]string{
		{"set_profile", `{"name":"x"}`}:                          "name",
		{"set_profile", `{"profile":"y","name":"x"}`}:            "name",
		{"set_profile", `{"name":"Bad"}`}:                        "name",
		{"set_profile", `{"profile":"none","icon":"x"}`}:         "profile",
		{"set_profile", `{"profile":"","name":"ghost"}`}:         "profile",
		{"set_profile", `{"profile":"y","icon":"a\u0007"}`}:      "icon",
		{"link", `{"server":"none","profile":"x"}`}:              "server",
		{"link", `{"server":"work","profile":"none"}`}:           "profile",
		{"duplicate_server", `{"server":"none"}`}:                "server",
		{"duplicate_server", `{"server":"work","name":"other"}`}: "name",
		{"set_settings", `{"listen":"0.0.0.0"}`}:                 "listen",
		{"remove_server", `{"server":"none"}`}:                   "server",
		{"sign_in", `{"server":"none"}`}:                         "server",
		{"sign_out", `{"server":"none"}`}:                        "server",
		{"remove_profile", `{"profile":"none"}`}:                 "profile",
		{"export", `{"profiles":["y","none"]}`}:                  "profiles",
	} {
		out, err := callTool(h, call[0], call[1])
		var refusal struct{ Field string }
		json.Unmarshal(out, &refusal)
		if err == nil || refusal.Field != want {
			t.Errorf("%s %s: field %q (%v), want %q", call[0], call[1], refusal.Field, err, want)
		}
	}
}

// Only a target left out adds: null is no way to leave one out.
func TestNullTargetIsRefused(t *testing.T) {
	keyring.MockInit()
	cfg, path := credentialConfig(t, "https://example.com/mcp")
	s := New(path, cfg, nil)
	for tool, args := range map[string]string{
		"set_server":  `{"server":null,"name":"ghost","url":"https://example.com/a"}`,
		"set_profile": `{"profile":null,"name":"ghost"}`,
	} {
		if _, err := callTool(s.Handler(), tool, args); err == nil || s.config().Server("ghost") != nil || s.config().Profile("ghost") != nil {
			t.Errorf("%s %s: %v", tool, args, err)
		}
	}
}

// A server or profile that was removed is named by its name when a call
// still has its ID, by hand edits too; an ID no one had is quoted.
func TestRemovedTargetsAreNamed(t *testing.T) {
	keyring.MockInit()
	cfg, path := credentialConfig(t, "https://example.com/mcp")
	s := New(path, cfg, nil)
	h := s.Handler()
	mustTool(t, h, "remove_server", `{"server":"work"}`)
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	s.reload() // the profile goes with a hand edit
	mustTool(t, h, "set_server", `{"name":"other","url":"https://example.com/other"}`)
	for call, want := range map[[2]string]string{
		{"set_server", `{"server":"` + workSrvID + `","icon":"x"}`}:     `no server "work": it was removed`,
		{"sign_in", `{"server":"` + workSrvID + `"}`}:                   `no server "work": it was removed`,
		{"set_server", `{"server":"other","profiles":["` + xID + `"]}`}: `no profile "x": it was removed`,
		{"link", `{"server":"other","profile":"` + xID + `"}`}:          `no profile "x": it was removed`,
		{"remove_server", `{"server":"` + xID + `0"}`}:                  `no server "` + xID + `0"`,
	} {
		if _, err := callTool(h, call[0], call[1]); err == nil || err.Error() != want {
			t.Errorf("%s %s: %v, want %q", call[0], call[1], err, want)
		}
	}
}

// set_server says what happened: whether anything changed, and whether the
// server was signed out, whatever moved it off its sign-in.
func TestSetServerOutcome(t *testing.T) {
	s, command := stdioServer(t)
	h := s.Handler()
	path := s.configPath
	signIn(t, path, workSrvID, "https://example.com/mcp")
	outcome := func(args string) (changed, signedOut bool, name string) {
		var out struct {
			Changed, SignedOut bool
			Name               string
		}
		if err := json.Unmarshal(mustTool(t, h, "set_server", args), &out); err != nil {
			t.Fatal(err)
		}
		return out.Changed, out.SignedOut, out.Name
	}
	if changed, signedOut, _ := outcome(`{"server":"work","url":"https://example.com/mcp"}`); changed || signedOut {
		t.Errorf("same url: changed %t, signed out %t", changed, signedOut)
	}
	if changed, signedOut, name := outcome(`{"server":"work","name":"job","icon":"J"}`); !changed || signedOut || name != "job" {
		t.Errorf("rename: changed %t, signed out %t, name %q", changed, signedOut, name)
	}
	cmd, _ := json.Marshal(command)
	if changed, signedOut, _ := outcome(`{"server":"job","command":` + string(cmd) + `}`); !changed || !signedOut {
		t.Errorf("to a command: changed %t, signed out %t", changed, signedOut)
	}
	if changed, signedOut, _ := outcome(`{"name":"fresh","url":"https://example.com/fresh"}`); !changed || signedOut {
		t.Errorf("add: changed %t, signed out %t", changed, signedOut)
	}
}
