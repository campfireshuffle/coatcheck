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
		`{"server":"missing","icon":"x"}`:                                       "server",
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
		{"set_profile", `{"profile":"y","icon":"a\u0007"}`}:      "icon",
		{"link", `{"server":"none","profile":"x"}`}:              "server",
		{"link", `{"server":"work","profile":"none"}`}:           "profile",
		{"duplicate_server", `{"server":"none"}`}:                "server",
		{"duplicate_server", `{"server":"work","name":"other"}`}: "name",
		{"set_settings", `{"listen":"0.0.0.0"}`}:                 "listen",
	} {
		out, err := callTool(h, call[0], call[1])
		var refusal struct{ Field string }
		json.Unmarshal(out, &refusal)
		if err == nil || refusal.Field != want {
			t.Errorf("%s %s: field %q (%v), want %q", call[0], call[1], refusal.Field, err, want)
		}
	}
}
