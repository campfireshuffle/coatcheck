package server

import (
	"cmp"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/stdio"
	"github.com/google/jsonschema-go/jsonschema"
)

// Each admin tool takes one of these. Their tags make the tool's input
// schema (json; help as each property's description, or description where the
// tool says more than the command; format, pattern and maxLength as written),
// the CLI's options (Kong), and Validate runs on both sides of the call.
// Validate also checks what a schema cannot say.
//
// An icon's pattern rules out control characters and line separators; its
// maxLength counts characters, ValidIcon the 64 bytes.

type StatusInput struct{}

// ServerSpec is what a server is. Fields left out keep what the server has.
type ServerSpec struct {
	Name     string            `json:"name,omitempty" pattern:"^[a-z0-9][a-z0-9-]*$" help:"Name: lowercase letters, digits and dashes."`
	URL      string            `json:"url,omitempty" xor:"source" format:"uri" pattern:"^https?://" help:"Upstream MCP server URL (https, or http on loopback)."`
	Dir      string            `json:"dir,omitempty" xor:"source" pattern:"^(/|~$|~/)" help:"Folder of skills to serve instead of a URL: absolute or under ~/. Setting it reads the folder again."`
	Command  string            `json:"command,omitempty" xor:"source" help:"Command of a stdio MCP server, such as \"npx -y pkg\". Runs without a shell."`
	Env      map[string]string `json:"env,omitempty" mapsep:"none" placeholder:"NAME=VALUE" help:"A variable for the command. Repeat for more; replaces the server's env." description:"Variables for the command, by name. Replaces the server's env; {} clears it."`
	Cwd      string            `json:"cwd,omitempty" pattern:"^(/|~$|~/)" help:"Folder the command runs in. Default: ~."`
	Icon     string            `json:"icon,omitempty" maxLength:"64" pattern:"^[^\\x00-\\x1f\\x7f-\\x9f\u2028\u2029]*$" help:"Icon: auto, or a short label such as one emoji."`
	Profiles []string          `json:"profiles,omitempty" name:"profile" sep:"none" help:"Profiles (names or ids) to put the server in; on a change, in place of the ones it has. Repeat for more." description:"Profiles (names or ids) to put the server in; on a change, in place of the ones it has."`
}

func (in ServerSpec) Validate() error {
	if in.Name != "" && !config.ValidName(in.Name) {
		return errors.New("server names: use lowercase letters, digits and dashes, not an ID")
	}
	if len(slices.DeleteFunc([]string{in.URL, in.Dir, in.Command}, func(v string) bool { return v == "" })) > 1 {
		return errors.New("set only one of url, dir or command")
	}
	if (in.URL != "" || in.Dir != "") && (in.Env != nil || in.Cwd != "") {
		return errors.New("env and cwd need a command")
	}
	if in.Command != "" {
		if _, err := stdio.Words(in.Command); err != nil {
			return fmt.Errorf("command: %w", err)
		}
	}
	for name := range in.Env {
		if !stdio.ValidEnvName(name) {
			return fmt.Errorf("env: %q is not a variable name", name)
		}
	}
	if in.URL != "" {
		return config.ValidateURL(in.URL)
	}
	return nil
}

// Canonical writes Dir and Cwd as the config keeps them, from the working
// directory for a relative one. The schema refuses relative paths, so only
// the CLI sends one, and it resolves it here first.
func (in *ServerSpec) Canonical() error {
	var err error
	for _, dir := range []*string{&in.Dir, &in.Cwd} {
		if *dir != "" && err == nil {
			*dir, err = config.CanonicalDir(*dir)
		}
	}
	return err
}

// SetServerInput adds a server, or changes the one Server names.
type SetServerInput struct {
	Server     string `json:"server,omitempty" required:"" help:"The server to change, by name or id." description:"The server to change, by name or id. Leave it out to add one."`
	ServerSpec `embed:""`
}

func (in SetServerInput) Validate() error {
	if in.Server == "" && (in.Name == "" || (in.URL == "" && in.Dir == "" && in.Command == "")) {
		return errors.New("a new server needs a name and a url, dir or command")
	}
	if err := config.IconError("server", cmp.Or(in.Name, in.Server), in.Icon); err != nil {
		return err
	}
	return in.ServerSpec.Validate()
}

type ServerInput struct {
	Server string `json:"server" required:"" help:"The server, by name or id."`
}

type DuplicateServerInput struct {
	Server string `json:"server" required:"" help:"The server to copy, by name or id."`
	Name   string `json:"name,omitempty" pattern:"^[a-z0-9][a-z0-9-]*$" help:"Name of the copy. Default: the next free name, such as linear-2."`
}

func (in DuplicateServerInput) Validate() error {
	return ServerSpec{Name: in.Name}.Validate()
}

// LinkInput puts a server in a profile, or with Unlink takes it out.
type LinkInput struct {
	Server  string `json:"server" required:"" help:"The server, by name or id."`
	Profile string `json:"profile" required:"" help:"The profile, by name or id."`
	Unlink  bool   `json:"unlink,omitempty" kong:"-" help:"Take the server out of the profile instead."`
}

// ProfileSpec is what a profile is. Fields left out keep what it has.
type ProfileSpec struct {
	Name string `json:"name,omitempty" pattern:"^[a-z0-9][a-z0-9-]*$" help:"Name: lowercase letters, digits and dashes."`
	Icon string `json:"icon,omitempty" maxLength:"64" pattern:"^[^\\x00-\\x1f\\x7f-\\x9f\u2028\u2029]*$" help:"A short label, usually one emoji."`
}

// SetProfileInput adds a profile, or changes the one Profile names.
type SetProfileInput struct {
	Profile     string `json:"profile,omitempty" required:"" help:"The profile to change, by name or id." description:"The profile to change, by name or id. Leave it out to add one."`
	ProfileSpec `embed:""`
}

func (in SetProfileInput) Validate() error {
	if in.Profile == "" && in.Name == "" {
		return errors.New("a new profile needs a name")
	}
	if in.Name != "" && !config.ValidName(in.Name) {
		return errors.New("profile names: use lowercase letters, digits and dashes, not an ID")
	}
	return config.IconError("profile", cmp.Or(in.Name, in.Profile), in.Icon)
}

type ProfileInput struct {
	Profile string `json:"profile" required:"" help:"The profile, by name or id."`
}

// SettingsInput changes the daemon's settings. Fields left out stay as they are.
type SettingsInput struct {
	Listen string `json:"listen,omitempty" placeholder:"ADDR" help:"Address and port to listen on, such as 127.0.0.1:7777, or 0.0.0.0:7777 for every network. Applies after a restart."`
}

func (in SettingsInput) Validate() error {
	if in.Listen == "" {
		return nil
	}
	return config.ValidateListen(in.Listen)
}

type ExportInput struct {
	Profiles []string `json:"profiles,omitempty" name:"profile" sep:"none" help:"Only servers in this profile. Repeat for more." description:"Only servers in these profiles (names or ids)."`
}

// ExportEntry is one server as harnesses read it from an mcpServers file.
type ExportEntry struct {
	Type string `json:"type"`
	URL  string `json:"url"`
}

type ExportResult struct {
	MCPServers map[string]ExportEntry `json:"mcpServers"`
}

type Result struct {
	Result string `json:"result"`
}

// inputSchema is In's schema with each property's help, format, pattern and maxLength tags.
func inputSchema[In any]() *jsonschema.Schema {
	schema, err := jsonschema.For[In](nil)
	if err != nil {
		panic(err)
	}
	annotate(schema, reflect.TypeFor[In]())
	return schema
}

func annotate(schema *jsonschema.Schema, t reflect.Type) {
	for i := range t.NumField() {
		field := t.Field(i)
		if field.Anonymous {
			annotate(schema, field.Type)
			continue
		}
		name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		property := schema.Properties[name]
		if property == nil {
			continue
		}
		property.Description = cmp.Or(field.Tag.Get("description"), field.Tag.Get("help"))
		property.Format = field.Tag.Get("format")
		property.Pattern = field.Tag.Get("pattern")
		if n, err := strconv.Atoi(field.Tag.Get("maxLength")); err == nil {
			property.MaxLength = &n
		}
	}
}

func (StatusInput) Validate() error  { return nil }
func (ServerInput) Validate() error  { return nil }
func (LinkInput) Validate() error    { return nil }
func (ProfileInput) Validate() error { return nil }
func (ExportInput) Validate() error  { return nil }
