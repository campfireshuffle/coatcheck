package skills

import (
	"context"
	"io/fs"
	"net/http"
	"slices"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Extension is the MCP Skills extension identifier.
const Extension = "io.modelcontextprotocol/skills"

// cacheable is every result's cache hints: the snapshot only changes on config reload.
var cacheable = mcp.Cacheable{TTLMs: 60_000, CacheScope: "private"}

// ServeHTTP answers MCP requests from the snapshot through the SDK's stateless
// Streamable HTTP handler.
func (s *Set) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.handler.ServeHTTP(w, r) }

// serve makes the handler: resources and the Skills extension, no tools.
func (s *Set) serve() error {
	caps := &mcp.ServerCapabilities{Resources: &mcp.ResourceCapabilities{}}
	caps.AddExtension(Extension, map[string]any{}) // directoryRead defaults to false
	server := mcp.NewServer(&mcp.Implementation{Name: "coatcheck", Version: "1"}, &mcp.ServerOptions{
		Capabilities: caps,
		SetCacheable: func(_ context.Context, _ mcp.Request, c *mcp.Cacheable) { *c = cacheable },
	})
	if err := s.AddTo(server); err != nil {
		return err
	}
	s.handler = mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true, DisableLocalhostProtection: true})
	return nil
}

// FromFS snapshots one bundled skill using the same validation as folder servers.
func FromFS(fsys fs.FS, name string) (*Set, error) {
	s, err := loadSkill(fsys, name)
	return &Set{skills: []*skill{s}}, err
}

type skillParams struct {
	mcp.ParamsBase
	URI string `json:"uri,omitempty"`
}

type skillResult struct {
	mcp.ResultBase
	mcp.Cacheable
	Skills     []*skill `json:"skills,omitempty"`
	Skill      *skill   `json:"skill,omitempty"`
	ResultType string   `json:"resultType"`
}

// AddTo registers the Skills extension and its immutable resources with the SDK.
// The server must declare Extension in its capabilities before calling AddTo.
func (s *Set) AddTo(server *mcp.Server) error {
	for _, method := range []string{"skills/list", "skills/get"} {
		err := mcp.AddReceivingCustomMethod(server, method, func(_ context.Context, _ *mcp.ServerSession, in *skillParams) (*skillResult, error) {
			out := &skillResult{ResultType: "complete", Cacheable: cacheable}
			if method == "skills/list" {
				out.Skills = s.skills
			} else if i := slices.IndexFunc(s.skills, func(sk *skill) bool { return sk.URI == in.URI }); i >= 0 {
				out.Skill = s.skills[i]
			} else {
				return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "unknown skill"}
			}
			return out, nil
		})
		if err != nil {
			return err
		}
	}
	for _, sk := range s.skills {
		for _, f := range sk.Resources {
			listed := &mcp.Resource{URI: f.URI, Name: f.name, MIMEType: f.contents.MIMEType, Size: int64(f.Size)}
			if f.URI == sk.URI {
				listed.Name, listed.Description = sk.Frontmatter["name"].(string), sk.Frontmatter["description"].(string)
			}
			server.AddResource(listed, func(context.Context, *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
				return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{f.contents}}, nil
			})
		}
	}
	return nil
}
