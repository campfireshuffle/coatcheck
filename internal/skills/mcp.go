package skills

import (
	"context"
	"io/fs"
	"net/http"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Extension is the MCP Skills extension identifier.
const Extension = "io.modelcontextprotocol/skills"

// The snapshot only changes on config reload.
const ttlMs = 60_000

// ServeHTTP answers MCP requests from the snapshot through the SDK's stateless
// Streamable HTTP handler.
func (s *Set) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.handler.ServeHTTP(w, r) }

// serve makes the handler: resources and the Skills extension, no tools.
func (s *Set) serve() error {
	caps := &mcp.ServerCapabilities{Resources: &mcp.ResourceCapabilities{}}
	caps.AddExtension(Extension, map[string]any{}) // directoryRead defaults to false
	server := mcp.NewServer(&mcp.Implementation{Name: "coatcheck", Version: "1"}, &mcp.ServerOptions{
		Capabilities: caps,
		SetCacheable: func(_ context.Context, _ mcp.Request, c *mcp.Cacheable) { c.TTLMs, c.CacheScope = ttlMs, "private" },
	})
	if err := s.AddTo(server); err != nil {
		return err
	}
	s.handler = mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true, DisableLocalhostProtection: true})
	return nil
}

// FromFS snapshots one bundled skill using the same validation as folder servers.
func FromFS(fsys fs.FS, name string) (*Set, error) {
	sk, files, err := loadSkill(fsys, name)
	if err != nil {
		return nil, err
	}
	set := &Set{skills: []*skill{sk}, files: map[string]*file{}}
	for _, f := range files {
		set.files[f.uri] = f
	}
	return set, nil
}

type skillParams struct {
	mcp.ParamsBase
	URI string `json:"uri,omitempty"`
}

type skillResult struct {
	mcp.ResultBase
	Skills     []*skill `json:"skills,omitempty"`
	Skill      *skill   `json:"skill,omitempty"`
	ResultType string   `json:"resultType"`
	TTL        int      `json:"ttlMs"`
	CacheScope string   `json:"cacheScope"`
}

// AddTo registers the Skills extension and its immutable resources with the SDK.
// The server must declare Extension in its capabilities before calling AddTo.
func (s *Set) AddTo(server *mcp.Server) error {
	for _, method := range []string{"skills/list", "skills/get"} {
		err := mcp.AddReceivingCustomMethod(server, method, func(ctx context.Context, session *mcp.ServerSession, in *skillParams) (*skillResult, error) {
			out := &skillResult{ResultType: "complete", TTL: ttlMs, CacheScope: "private"}
			if method == "skills/list" {
				out.Skills = s.skills
				return out, nil
			}
			for _, sk := range s.skills {
				if sk.URI == in.URI {
					out.Skill = sk
					return out, nil
				}
			}
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "unknown skill"}
		})
		if err != nil {
			return err
		}
	}
	for _, sk := range s.skills {
		for _, res := range sk.Resources {
			f := s.files[res.URI]
			resource := &mcp.Resource{URI: f.uri, Name: f.name, MIMEType: f.mime, Size: int64(len(f.data))}
			if f.uri == sk.URI {
				resource.Name = sk.Frontmatter["name"].(string)
				resource.Description = sk.Frontmatter["description"].(string)
			}
			server.AddResource(resource, func(context.Context, *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
				content := &mcp.ResourceContents{URI: f.uri, MIMEType: f.mime}
				if utf8.Valid(f.data) {
					content.Text = string(f.data)
				} else {
					content.Blob = f.data
				}
				return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{content}}, nil
			})
		}
	}
	return nil
}
