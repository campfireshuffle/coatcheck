package server

import (
	"cmp"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/files"
	"github.com/campfireshuffle/coatcheck/internal/stdio"
	"github.com/google/jsonschema-go/jsonschema"
)

// Each admin tool takes one of these. Their tags make the tool's input
// schema (json; help as each property's description, or description where the
// tool says more than the command; format, pattern and maxLength as written)
// and the CLI's options (Kong). validate checks what a schema cannot say.
//
// An icon's pattern rules out control characters and line separators; its
// maxLength counts characters, ValidIcon the 64 bytes.

type StatusInput struct{}

// ServerSpec is what a server is. Fields left out keep what the server has;
// an empty cwd or env clears it.
type ServerSpec struct {
	Name       *string           `json:"name,omitempty" placeholder:"STRING" pattern:"^[a-z0-9][a-z0-9-]*$" help:"Name: lowercase letters, digits and dashes."`
	URL        *string           `json:"url,omitempty" placeholder:"STRING" xor:"source" format:"uri" pattern:"^https?://" help:"Upstream MCP server URL (https, or http on loopback)."`
	Dir        *string           `json:"dir,omitempty" placeholder:"STRING" xor:"source" pattern:"^(/|~$|~/)" help:"Folder of skills to serve instead of a URL: absolute or under ~/. Setting it reads the folder again."`
	Command    *string           `json:"command,omitempty" placeholder:"STRING" xor:"source" help:"Command of a stdio MCP server, such as \"npx -y pkg\". Runs without a shell."`
	Env        map[string]string `json:"env,omitzero" mapsep:"none" placeholder:"NAME=VALUE" help:"A variable for the command. Repeat for more; replaces the server's env. An empty --env=\"\" clears it." description:"Variables for the command, by name. Replaces the server's env; {} clears it."`
	Cwd        *string           `json:"cwd,omitempty" placeholder:"STRING" pattern:"^(/|~$|~/|$)" help:"Folder the command runs in. Default: ~, which an empty --cwd=\"\" restores." description:"Folder the command runs in. Default: ~, which an empty value restores."`
	Icon       string            `json:"icon,omitempty" maxLength:"64" pattern:"^[^\\x00-\\x1f\\x7f-\\x9f\u2028\u2029]*$" help:"Icon: auto, or a short label such as one emoji."`
	Profiles   []string          `json:"profiles,omitempty" name:"profile" sep:"none" help:"Profiles (names or ids) to put the server in; on a change, in place of the ones it has. Repeat for more." description:"Profiles (names or ids) to put the server in; on a change, in place of the ones it has."`
	SignInSpec `embed:""`
}

// SignInSpec is how a URL server signs in, when discovery is not enough
// (decision 004 A′). An empty value clears a field. The secrets are
// write-only: stored encrypted, never in a result; status says only
// whether one is set.
type SignInSpec struct {
	ClientID            *string  `json:"client_id,omitempty" placeholder:"ID" help:"A pre-registered OAuth client to sign in as, for a server whose authorization server registers no clients. An empty --client-id=\"\" clears it." description:"A pre-registered OAuth client to sign in as, for a server whose authorization server registers no clients. Empty clears it."`
	Scopes              []string `json:"scopes,omitzero" name:"scope" sep:"none" help:"A scope to ask for instead of the ones the server names. Repeat for more; replaces the server's scopes. An empty --scope=\"\" clears them." description:"Scopes to ask for instead of the ones the server names; replaces the server's scopes. [] clears them."`
	AuthorizationServer *string  `json:"authorization_server,omitempty" placeholder:"URL" help:"The authorization server to sign in at, for a server that publishes no sign-in metadata; not used when it does. An empty --authorization-server=\"\" clears it." description:"The authorization server to sign in at, for a server that publishes no sign-in metadata; not used when it does. Empty clears it."`
	ClientSecret        *string  `json:"client_secret,omitempty" type:"secret" xor:"secret" help:"Type the client secret of the server's client ID at a prompt, or pipe it in. Nothing: a public client. --client-id asks for it on a terminal too." description:"Write-only: the pre-registered client's secret, stored encrypted and never returned. Empty clears it, for a public client."`
	APIKeyValue         *string  `json:"api_key_value,omitempty" name:"api-key" type:"secret" xor:"secret" help:"Sign in with an API key instead of OAuth, typed at a prompt or piped in. It goes in --api-key-header, or the header the server has, or Authorization." description:"Write-only: the API key that api_key's header carries (Authorization when the server has none), stored encrypted and never returned. Empty clears it."`
	APIKey              *string  `json:"api_key,omitempty" name:"api-key-header" placeholder:"HEADER" help:"The header that carries the API key: Authorization sends Bearer and the key; any other header, the key as it is. An empty --api-key-header=\"\" clears it, and the key." description:"Sign in with an API key instead of OAuth: the header that carries it. Authorization sends Bearer and the key; any other header, the key as it is. Empty clears it, and the stored key."`
}

// apply sets srv's fields to those in; the others stay. An API key alone
// goes in the Authorization header, unless the server signs in with OAuth. A
// new server, with no ID yet, has no sign-in to keep: its config then names
// the OAuth field the key cannot go with.
func (in SignInSpec) apply(srv *config.Server) {
	for _, field := range []struct{ value, to *string }{{in.ClientID, &srv.ClientID}, {in.AuthorizationServer, &srv.AuthorizationServer}, {in.APIKey, &srv.APIKey}} {
		if field.value != nil {
			*field.to = *field.value
		}
	}
	if in.Scopes != nil {
		srv.Scopes = slices.DeleteFunc(in.Scopes, func(scope string) bool { return scope == "" && len(in.Scopes) == 1 })
	}
	if len(srv.Scopes) == 0 {
		srv.Scopes = nil // cleared by [], or the command line's one empty --scope
	}
	if in.APIKey == nil && val(in.APIKeyValue) != "" && srv.URL != "" && (srv.ID == "" || reflect.DeepEqual(srv.SignIn, config.SignIn{})) {
		srv.APIKey = "Authorization"
	}
}

// val is what p points at, or "".
func val(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// SetServerInput adds a server, or changes the one Server names. Only a
// Server left out adds: an empty one names none.
type SetServerInput struct {
	Server     *string `json:"server,omitempty" required:"" placeholder:"STRING" help:"The server to change, by name or id." description:"The server to change, by name or id. Leave it out to add one."`
	ServerSpec `embed:""`
}

func (in SetServerInput) validate() error {
	missing := errors.New("a server needs a name and a url, dir or command")
	if in.Server == nil {
		missing = errors.New("a new server needs a name and a url, dir or command")
	}
	var source, empty string // the source with a value, and the first without
	for _, field := range []struct {
		name  string
		value *string
	}{{"url", in.URL}, {"dir", in.Dir}, {"command", in.Command}} {
		switch {
		case field.value == nil:
		case *field.value == "":
			empty = cmp.Or(empty, field.name)
		case source != "":
			return errors.New("set only one of url, dir or command")
		default:
			source = field.name
		}
	}
	name := val(in.Name)
	switch {
	case name == "" && (in.Name != nil || in.Server == nil):
		return refuse("name", missing)
	case source == "" && (empty != "" || in.Server == nil):
		return refuse(cmp.Or(empty, "url"), missing)
	case name != "" && !config.ValidName(name):
		return refuse("name", errors.New("server names: use lowercase letters, digits and dashes, not an ID"))
	case source != "" && source != "command" && in.Env != nil:
		return refuse("env", errors.New("env and cwd need a command"))
	case source != "" && source != "command" && in.Cwd != nil:
		return refuse("cwd", errors.New("env and cwd need a command"))
	case source == "url":
		if err := config.ValidateURL(*in.URL); err != nil {
			return refuse("url", err)
		}
	case source == "command":
		if _, err := stdio.Words(*in.Command); err != nil {
			return refuse("command", err)
		}
	}
	for variable := range in.Env {
		if !stdio.ValidEnvName(variable) {
			return refuse("env", fmt.Errorf("%q is not a variable name", variable))
		}
	}
	// The daemon cannot resolve a relative path.
	for field, dir := range map[string]string{"dir": val(in.Dir), "cwd": val(in.Cwd)} {
		if expanded, err := files.ExpandHome(dir); dir != "" && (err != nil || !filepath.IsAbs(expanded)) {
			return refuse(field, fmt.Errorf("%s must be absolute or under ~/", field))
		}
	}
	return refuse("icon", config.IconError(cmp.Or(name, val(in.Server)), in.Icon))
}

type ServerInput struct {
	Server string `json:"server" required:"" help:"The server, by name or id."`
}

type DuplicateServerInput struct {
	Server string `json:"server" required:"" help:"The server to copy, by name or id."`
	Name   string `json:"name,omitempty" pattern:"^[a-z0-9][a-z0-9-]*$" help:"Name of the copy. Default: the next free name, such as linear-2."`
}

func (in DuplicateServerInput) validate() error {
	if in.Name != "" && !config.ValidName(in.Name) {
		return refuse("name", errors.New("server names: use lowercase letters, digits and dashes, not an ID"))
	}
	return nil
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

// SetProfileInput adds a profile, or changes the one Profile names. Only a
// Profile left out adds: an empty one names none.
type SetProfileInput struct {
	Profile     *string `json:"profile,omitempty" required:"" placeholder:"STRING" help:"The profile to change, by name or id." description:"The profile to change, by name or id. Leave it out to add one."`
	ProfileSpec `embed:""`
}

func (in SetProfileInput) validate() error {
	if in.Profile == nil && in.Name == "" {
		return refuse("name", errors.New("a new profile needs a name"))
	}
	if in.Name != "" && !config.ValidName(in.Name) {
		return refuse("name", errors.New("profile names: use lowercase letters, digits and dashes, not an ID"))
	}
	return refuse("icon", config.IconError("profile "+cmp.Or(in.Name, val(in.Profile)), in.Icon))
}

type ProfileInput struct {
	Profile string `json:"profile" required:"" help:"The profile, by name or id."`
}

// SettingsInput changes the daemon's settings. Fields left out stay as they
// are; an empty one goes back to its default.
type SettingsInput struct {
	Listen *string `json:"listen,omitempty" placeholder:"ADDR" help:"Address and port to listen on, such as 127.0.0.1:7777, or 0.0.0.0:7777 for every network; an empty --listen=\"\" restores the default. Applies after a restart." description:"Address and port to listen on, such as 127.0.0.1:7777, or 0.0.0.0:7777 for every network. Empty restores the default. Applies after a restart."`
}

func (in SettingsInput) validate() error {
	if val(in.Listen) == "" {
		return nil
	}
	return refuse("listen", config.ValidateListen(*in.Listen))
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
	// The keys of MCPServers in the order to list them, as status sorts
	// names. A JSON object keeps no order of its own.
	Order []string `json:"order"`
}

// Outcome says what a change did, in words. Every changing tool's result has it.
type Outcome struct {
	Message string `json:"message"`
	Warning string `json:"warning,omitempty"` // what a change that was saved left undone
}

// Result is what a change that has no more to show did.
type Result struct {
	Result string `json:"result"`
	Outcome
}

// ServerChange is a server after set_server or duplicate_server, and what
// the change did.
type ServerChange struct {
	ServerStatus
	Changed   bool `json:"changed"`             // anything differs, or a folder was read again
	SignedOut bool `json:"signedOut,omitempty"` // it had a sign-in and has none now
	Outcome
}

// ProfileChange is a profile after set_profile, and whether anything differs.
type ProfileChange struct {
	config.Profile
	Changed bool `json:"changed"`
	Outcome
}

// Removed names what remove_server or remove_profile removed.
type Removed struct {
	Result string `json:"result"` // removed
	ID     string `json:"id"`
	Name   string `json:"name"`
	Outcome
}

// refuse is err about field, or nil when err is.
func refuse(field string, err error) error {
	if err == nil {
		return nil
	}
	return config.FieldError{Field: field, Err: err}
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
		if _, target := field.Tag.Lookup("required"); target {
			property.Type, property.Types = "string", nil // null is no way to leave it out
		}
		if n, err := strconv.Atoi(field.Tag.Get("maxLength")); err == nil {
			property.MaxLength = &n
		}
	}
}
