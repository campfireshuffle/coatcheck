package config

import (
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCommandServers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	team := "[[servers]]\nid = '" + serverID + "'\nname = 'team'\n"
	os.WriteFile(path, []byte(fixture(team+"command = \"npx -y 'some pkg'\"\nenv = { LOG_LEVEL = \"debug\", EMPTY = \"\" }\ncwd = \"~/work\"\n")), 0o600)
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	srv := cfg.Server("team")
	if srv.Transport() != "stdio" || srv.Command != "npx -y 'some pkg'" || srv.Cwd != "~/work" || !maps.Equal(srv.Env, map[string]string{"LOG_LEVEL": "debug", "EMPTY": ""}) {
		t.Fatalf("server = %+v", srv)
	}
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	again, err := Read(path)
	if err != nil || !maps.Equal(again.Server("team").Env, srv.Env) || again.Server("team").Command != srv.Command {
		t.Fatalf("round trip: %+v, %v", again, err)
	}

	for body, want := range map[string]string{
		"command = \"npx x\"\nurl = \"https://example.com/mcp\"": "set exactly one of url, dir or command",
		"command = \"npx x\"\ndir = \"~/skills\"":                "set exactly one of url, dir or command",
		"url = \"https://example.com/mcp\"\nenv = { A = \"1\" }": "env and cwd need a command",
		"dir = \"~/skills\"\ncwd = \"/tmp\"":                     "env and cwd need a command",
		"command = \"  \"":                                       "command: command is empty",
		"command = \"sh -c 'echo\"":                              "command: invalid command line string",
		"command = \"x\"\nenv = { \"1A\" = \"1\" }":              `env: "1A" is not a variable name with a value`,
		"command = \"x\"\ncwd = \"relative\"":                    "cwd must be absolute or under ~/",
		"command = \"npx pkg | tee log\"":                        "command: unquoted |: run it with sh -c '…'",
	} {
		os.WriteFile(path, []byte(fixture(team+body+"\n")), 0o600)
		_, err := Load(path)
		if err == nil || err.Error() != path+": server team: "+want {
			t.Errorf("%q: Load = %v, want %q", body, err, want)
		}
	}
	if !strings.Contains(shapeError, "command") {
		t.Error("the shape error doesn't name command")
	}
}
