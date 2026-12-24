package server

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"io"
	"io/fs"
	"net/http"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/skills"
	"github.com/campfireshuffle/coatcheck/internal/stdio"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/segmentio/encoding/json"
)

// BrowserHeader must be on every tool call that carries an Origin. A page
// on another origin cannot add it without a CORS preflight, which CoatCheck
// never grants.
const BrowserHeader = "X-Coatcheck"

//go:embed admin/coatcheck/SKILL.md
var adminSkill embed.FS

// Version is CoatCheck's version, as the admin MCP reports it.
var Version = "dev"

// adminMCP is the control plane: the CLI, the web UI and agents all call these tools.
func (s *Server) adminMCP() http.Handler {
	// The SDK answers prompts/list (with none) whatever is declared, so prompts is declared too.
	caps := &mcp.ServerCapabilities{
		Tools:     &mcp.ToolCapabilities{},
		Resources: &mcp.ResourceCapabilities{},
		Prompts:   &mcp.PromptCapabilities{},
	}
	caps.AddExtension(skills.Extension, map[string]any{})
	server := mcp.NewServer(&mcp.Implementation{Name: "coatcheck", Version: Version}, &mcp.ServerOptions{Capabilities: caps})
	// Each tool's input is checked before its schema, so a refusal names its field.
	checks := map[string]func(json.RawMessage) error{}
	server.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			call, ok := req.(*mcp.CallToolRequest)
			if !ok {
				return next(ctx, method, req)
			}
			if checks[call.Params.Name] != nil {
				if err := checks[call.Params.Name](call.Params.Arguments); err != nil {
					return refusal(err), nil
				}
			}
			// A call still running when the daemon stops, such as a sign-in
			// waiting for the browser, ends with why. The request's own
			// context stays, so the answer still goes out.
			ctx, done := s.untilStop(ctx)
			defer done()
			res, err := next(ctx, method, req)
			failed, _ := res.(*mcp.CallToolResult)
			if cause := context.Cause(ctx); (err != nil || failed != nil && failed.IsError) && errors.Is(cause, stdio.ErrStopping) {
				return refusal(cause), nil
			}
			return res, err
		}
	})
	yes, no := true, false
	readOnly := &mcp.ToolAnnotations{ReadOnlyHint: true}
	destructive := &mcp.ToolAnnotations{DestructiveHint: &yes}
	additive := &mcp.ToolAnnotations{DestructiveHint: &no}
	status := func(context.Context, StatusInput) (Status, error) { return s.statusData(), nil }
	tool(server, checks, "status", readOnly, status,
		"List servers, profiles, endpoints and sign-in state.")
	tool(server, checks, "set_server", destructive, s.setServer,
		"Add a server, or change the one named by server: its name, URL, skills folder or command with env and cwd, icon, profiles, and how a URL server signs in. Fields left out stay as they are; an empty sign-in field clears it. client_secret and api_key_value are write-only: no result returns them. A new URL origin, or api_key, signs the server out.")
	tool(server, checks, "duplicate_server", additive, s.duplicateServer,
		"Copy a server into the same profiles, with its sign-in fields and client secret. A copy of a sign-in server starts signed out and without the API key, for a second account.")
	tool(server, checks, "remove_server", destructive, s.removeServer,
		"Remove a server and its sign-in.")
	tool(server, checks, "link", additive, s.link,
		"Put a server in a profile, or take it out with unlink. Its endpoint and sign-in stay.")
	tool(server, checks, "sign_in", additive, s.signIn,
		"Sign in to a server. May open the user's browser.")
	tool(server, checks, "sign_out", destructive, s.signOut,
		"Forget the sign-in for a server.")
	tool(server, checks, "set_profile", destructive, s.setProfile,
		"Add a profile, or change the one named by profile: its name or icon. A profile tags servers; link and set_server choose which.")
	tool(server, checks, "remove_profile", destructive, s.removeProfile,
		"Remove a profile. Its servers stay, with their sign-ins and endpoints.")
	tool(server, checks, "set_settings", destructive, s.setSettings,
		"Change settings: the address to listen on. Fields left out stay as they are. A new address applies after a restart; status shows it until then.")
	tool(server, checks, "export", readOnly, s.export,
		"The mcpServers entries for the servers, or for those in the given profiles.")
	fsys, err := fs.Sub(adminSkill, "admin")
	if err != nil {
		panic(err)
	}
	set, err := skills.FromFS(fsys, "coatcheck")
	if err != nil {
		panic(err)
	}
	if err := set.AddTo(server); err != nil {
		panic(err)
	}
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true, DisableLocalhostProtection: true})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, mcp.DefaultMaxRequestBodyBytes))
		if r.Header.Get("Origin") != "" && r.Header.Get(BrowserHeader) != "1" && (err != nil || callsTool(body)) {
			http.Error(w, "coatcheck: missing "+BrowserHeader+" header", http.StatusForbidden)
			return
		}
		if err != nil {
			http.Error(w, "coatcheck: the request could not be read", http.StatusRequestEntityTooLarge)
			return
		}
		if quoted(body) {
			http.Error(w, "coatcheck: not a JSON-RPC message the admin MCP takes", http.StatusBadRequest)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		handler.ServeHTTP(w, r)
	})
}

// quoted reports a body whose refusal go-sdk would quote: one it cannot
// decode as JSON-RPC, a message whose params are not an object, or a
// tools/call whose params do not decode. The SDK's error quotes the input,
// which may hold a client_secret or api_key_value, so such a body is
// refused first, with a message that quotes nothing. Only tools/call
// carries secrets, so other methods' params are left to the SDK.
// https://github.com/campfireshuffle/coatcheck/issues/44
func quoted(body []byte) bool {
	if len(bytes.TrimSpace(body)) == 0 {
		return false // the SDK's refusal of an empty body quotes nothing
	}
	var batch []json.RawMessage
	if json.Unmarshal(body, &batch) != nil {
		batch = []json.RawMessage{body}
	}
	for _, raw := range batch {
		msg, err := jsonrpc.DecodeMessage(raw)
		if err != nil {
			return true
		}
		req, ok := msg.(*jsonrpc.Request)
		if !ok {
			continue
		}
		params := bytes.TrimSpace(req.Params)
		if len(params) == 0 || string(params) == "null" {
			continue
		}
		if params[0] != '{' {
			return true
		}
		if req.Method == "tools/call" {
			if _, err := parse(params, &mcp.CallToolParamsRaw{}); err != nil {
				return true
			}
		}
	}
	return false
}

// parse reads the JSON value at the start of raw into v as the SDK does,
// with case-sensitive keys, and returns what follows it.
func parse(raw []byte, v any) (rest []byte, err error) {
	return json.Parse(raw, v, json.DontMatchCaseInsensitiveStructFields)
}

// callsTool reports a body that may call a tool: a tools/call, a batch, or
// anything that is not one JSON-RPC message. It decodes as the SDK does,
// with case-sensitive keys, so "METHOD" never hides a "method".
func callsTool(body []byte) bool {
	var msg struct {
		Method string `json:"method"`
	}
	body = bytes.TrimSpace(body)
	rest, err := parse(body, &msg)
	return len(body) > 0 && (body[0] == '[' || err != nil || len(bytes.TrimSpace(rest)) > 0 || msg.Method == "tools/call")
}

// tool adds a tool whose schema comes from In's tags. Its input is checked
// before the schema is, by In's validate if it has one.
func tool[In, Out any](server *mcp.Server, checks map[string]func(json.RawMessage) error, name string, hints *mcp.ToolAnnotations, run func(context.Context, In) (Out, error), description string) {
	checks[name] = func(raw json.RawMessage) error {
		if err := secretsAreStrings(raw); err != nil {
			return err
		}
		var in In
		if len(raw) > 0 && json.Unmarshal(raw, &in) != nil {
			return nil // the schema says what is wrong
		}
		if input, ok := any(in).(interface{ validate() error }); ok {
			return input.validate()
		}
		return nil
	}
	mcp.AddTool(server, &mcp.Tool{Name: name, Description: description, Annotations: hints, InputSchema: inputSchema[In]()},
		func(ctx context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
			out, err := run(ctx, in)
			if err != nil {
				return refusal(err), out, nil
			}
			return nil, out, nil
		})
}

// secretsAreStrings refuses arguments that are not a JSON object, and a
// client_secret or api_key_value that is not a string or null, before the
// schema's check: go-sdk's validation error quotes the value it refuses,
// which would echo the secret. The refusals quote nothing.
// https://github.com/campfireshuffle/coatcheck/issues/44
func secretsAreStrings(raw json.RawMessage) error {
	if len(raw) > 0 && raw[0] != '{' && string(raw) != "null" {
		return errors.New("arguments must be a JSON object")
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return nil // the schema says what is wrong
	}
	for _, field := range []string{"client_secret", "api_key_value"} {
		if value := fields[field]; len(value) > 0 && value[0] != '"' && string(value) != "null" {
			return refuse(field, errors.New(field+" must be a string"))
		}
	}
	return nil
}

// refusal is the result of a call that failed with err.
func refusal(err error) *mcp.CallToolResult {
	res := &mcp.CallToolResult{}
	var failed signInError
	var field config.FieldError
	switch {
	case errors.As(err, &failed):
		res.StructuredContent = failed.why
	case errors.As(err, &field):
		res.StructuredContent = field
	}
	res.SetError(err)
	return res
}
