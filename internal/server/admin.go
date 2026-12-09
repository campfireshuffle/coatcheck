package server

import (
	"context"
	"embed"
	"io/fs"
	"net/http"

	"github.com/campfireshuffle/coatcheck/internal/skills"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

//go:embed admin/coatcheck/SKILL.md
var adminSkill embed.FS

type signInInput struct {
	Server  string `json:"server"`
	Profile string `json:"profile"`
}

func (s *Server) adminMCP() http.Handler {
	caps := &mcp.ServerCapabilities{
		Tools:     &mcp.ToolCapabilities{},
		Resources: &mcp.ResourceCapabilities{},
		Prompts:   &mcp.PromptCapabilities{},
	}
	caps.AddExtension(skills.Extension, map[string]any{})
	server := mcp.NewServer(&mcp.Implementation{Name: "coatcheck", Version: "1"}, &mcp.ServerOptions{Capabilities: caps})
	destructive, nonDestructive := true, false
	mcp.AddTool(server, &mcp.Tool{Name: "status", Description: "List servers, profiles, endpoints and sign-in state.", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}}, func(ctx context.Context, req *mcp.CallToolRequest, in struct{}) (*mcp.CallToolResult, statusView, error) {
		return nil, s.operations.status(), nil
	})
	mcp.AddTool(server, &mcp.Tool{Name: "set_server", Description: "Create, replace or rename (name) a server: URL or skills folder, icon and profiles.", Annotations: &mcp.ToolAnnotations{DestructiveHint: &destructive}}, func(ctx context.Context, req *mcp.CallToolRequest, in setServerInput) (*mcp.CallToolResult, any, error) {
		return nil, map[string]string{"result": "server set"}, s.operations.setServer(in)
	})
	mcp.AddTool(server, &mcp.Tool{Name: "remove_server", Description: "Remove a server and its sign-ins, or just one profile.", Annotations: &mcp.ToolAnnotations{DestructiveHint: &destructive}}, func(ctx context.Context, req *mcp.CallToolRequest, in targetInput) (*mcp.CallToolResult, any, error) {
		return nil, map[string]string{"result": "server removed"}, s.operations.removeServer(in)
	})
	mcp.AddTool(server, &mcp.Tool{Name: "sign_in", Description: "Sign in to a server profile. May open the user's browser.", Annotations: &mcp.ToolAnnotations{DestructiveHint: &nonDestructive, ReadOnlyHint: false, IdempotentHint: false}}, func(ctx context.Context, req *mcp.CallToolRequest, in signInInput) (*mcp.CallToolResult, *signInResult, error) {
		out, err := s.operations.signIn(ctx, targetInput{Server: in.Server, Profile: in.Profile})
		return nil, out, err
	})
	mcp.AddTool(server, &mcp.Tool{Name: "sign_out", Description: "Forget the sign-in for a server profile.", Annotations: &mcp.ToolAnnotations{DestructiveHint: &destructive}}, func(ctx context.Context, req *mcp.CallToolRequest, in signInInput) (*mcp.CallToolResult, any, error) {
		return nil, map[string]string{"result": "signed out"}, s.operations.signOut(targetInput{Server: in.Server, Profile: in.Profile})
	})
	mcp.AddTool(server, &mcp.Tool{Name: "set_profile", Description: "Create, edit or rename (name) a profile. Renaming changes its endpoint names; pasted endpoints keep working.", Annotations: &mcp.ToolAnnotations{DestructiveHint: &destructive}}, func(ctx context.Context, req *mcp.CallToolRequest, in setProfileInput) (*mcp.CallToolResult, any, error) {
		return nil, map[string]string{"result": "profile set"}, s.operations.setProfile(in)
	})
	mcp.AddTool(server, &mcp.Tool{Name: "remove_profile", Description: "Remove a profile. Servers in no other profile move to the default profile with their sign-ins; the others forget this profile's sign-ins. The default profile stays.", Annotations: &mcp.ToolAnnotations{DestructiveHint: &destructive}}, func(ctx context.Context, req *mcp.CallToolRequest, in profileInput) (*mcp.CallToolResult, any, error) {
		return nil, map[string]string{"result": "profile removed"}, s.operations.removeProfile(in)
	})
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
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
}
