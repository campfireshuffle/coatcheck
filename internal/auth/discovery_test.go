package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/campfireshuffle/coatcheck/internal/config"
)

// metadataFailures are the ways a protected resource metadata URL fails,
// each with the cause a sign-in ends with.
var metadataFailures = []struct {
	name, cause string
	answer      func(w http.ResponseWriter, r *http.Request)
}{
	{"500", "sign-in metadata unavailable", func(w http.ResponseWriter, r *http.Request) { http.Error(w, "boom", 500) }},
	{"401", "sign-in metadata unavailable", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(401) }},
	{"another resource", "sign-in metadata refused", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"resource": "http://" + r.Host + "/other", "authorization_servers": []string{"http://" + r.Host}})
	}},
}

// With a challenge that names resource_metadata, that URL is the only
// source of protected resource metadata (MCP 2025-11-25: the header's URL
// "when present; otherwise" the well-known URLs). When it fails other than
// with a 404, the sign-in ends with its cause, even with a configured
// authorization server: no well-known URL is read, no browser opens.
func TestChallengedMetadataIsTheOnlySource(t *testing.T) {
	for _, tc := range metadataFailures {
		t.Run(tc.name, func(t *testing.T) {
			var read reads
			p := hooked(t, &provider{dcr: true}, func(w http.ResponseWriter, r *http.Request) bool {
				read.add(r.URL.Path)
				switch r.URL.Path {
				case "/mcp":
					w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="http://`+r.Host+`/challenged"`)
					w.WriteHeader(401)
				case "/challenged":
					tc.answer(w, r)
				default:
					return false
				}
				return true
			})
			_, err := p.signIn(t, Client{AuthorizationServer: p.URL}, "")
			if got := (*Error)(nil); !errors.As(err, &got) || got.Cause != tc.cause {
				t.Fatalf("Login = %#v, want %q", err, tc.cause)
			}
			if n := read.of("/.well-known/oauth-protected-resource/mcp") + read.of("/.well-known/oauth-protected-resource"); n != 0 || p.authorize != nil {
				t.Fatalf("%d well-known reads, authorized %v: want none", n, p.authorize)
			}
		})
	}
}

// A challenged URL that does not parse is still the one the header names:
// the sign-in ends there, and no well-known URL stands in for it. The
// refusal does not repeat it, as its query may hold a key.
func TestUnparsableChallengedMetadataEndsTheSignIn(t *testing.T) {
	for _, challenged := range []string{"https://example.com/%zz?key=sekrit", "http://127.0.0.1:x/meta?key=sekrit"} {
		t.Run(challenged, func(t *testing.T) {
			p := hooked(t, &provider{dcr: true}, func(w http.ResponseWriter, r *http.Request) bool {
				if r.URL.Path != "/mcp" {
					return false
				}
				w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+challenged+`"`)
				w.WriteHeader(401)
				return true
			})
			_, err := p.signIn(t, Client{AuthorizationServer: p.URL}, "")
			if got := (*Error)(nil); !errors.As(err, &got) || got.Cause != "sign-in metadata unavailable" || strings.Contains(got.Detail, "sekrit") {
				t.Fatalf("Login = %#v, want the metadata unavailable, without its query", err)
			}
			if p.reads != 0 || p.authorize != nil {
				t.Fatalf("%d well-known reads, authorized %v: want none", p.reads, p.authorize)
			}
		})
	}
}

// cancelsAt cancels a sign-in once the answer from path starts.
type cancelsAt struct {
	path   string
	cancel context.CancelFunc
}

func (c cancelsAt) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := http.DefaultTransport.RoundTrip(req)
	if req.URL.Path == c.path {
		c.cancel()
	}
	return resp, err
}

// Metadata whose body fails partway says how the read failed, not that the
// document is a bad one.
func TestMetadataCutShortSaysWhy(t *testing.T) {
	for _, tc := range []struct{ name, cause string }{
		{"stalls", "timed out"},
		{"canceled", "canceled"},
		{"reset", "authorization failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			p := hooked(t, &provider{metadataPath: "/meta"}, func(w http.ResponseWriter, r *http.Request) bool {
				if r.URL.Path != "/meta" {
					return false
				}
				w.Header().Set("Content-Type", "application/json")
				w.Write([]byte(`{"resource":`))
				w.(http.Flusher).Flush()
				if tc.name == "reset" {
					panic(http.ErrAbortHandler)
				}
				<-r.Context().Done() // the client gave up
				return true
			})
			m, _ := newManager(t, defaultRedirect, p.URL+"/mcp")
			switch tc.name {
			case "stalls":
				m.client.Timeout = 500 * time.Millisecond
			case "canceled":
				m.client.Transport = cancelsAt{"/meta", cancel}
			}
			m.open = func(context.Context, string) error { return errors.New("opened a browser") }
			err := m.Login(ctx, serverID, p.URL+"/mcp", Client{})
			if got := (*Error)(nil); !errors.As(err, &got) || got.Cause != tc.cause {
				t.Fatalf("Login = %#v, want %q", err, tc.cause)
			}
		})
	}
}

// Without a challenged URL, the path-aware well-known URL is read first
// and the root next (MCP 2025-11-25, "Protected Resource Metadata
// Discovery Requirements"): a path-aware URL that fails for any reason, a
// 404 or not, moves on to the root, whose metadata the sign-in uses.
func TestRootMetadataAfterThePathAwareFails(t *testing.T) {
	root := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"resource": "http://" + r.Host, "authorization_servers": []string{"http://" + r.Host}})
	}
	failures := append([]struct {
		name, cause string
		answer      func(w http.ResponseWriter, r *http.Request)
	}{{"404", "", http.NotFound}}, metadataFailures...)
	for _, tc := range failures {
		t.Run(tc.name, func(t *testing.T) {
			var read reads
			p := hooked(t, &provider{dcr: true}, func(w http.ResponseWriter, r *http.Request) bool {
				read.add(r.URL.Path)
				switch r.URL.Path {
				case "/mcp":
					w.Header().Set("WWW-Authenticate", "Bearer")
					w.WriteHeader(401)
				case "/.well-known/oauth-protected-resource/mcp":
					tc.answer(w, r)
				case "/.well-known/oauth-protected-resource":
					root(w, r)
				default:
					return false
				}
				return true
			})
			if _, err := p.signIn(t, Client{}, ""); err != nil {
				t.Fatal(err)
			}
			if read.of("/.well-known/oauth-protected-resource") == 0 || p.token == nil || p.authorize.Get("resource") != p.URL {
				t.Fatalf("root read %d times, token %v, resource %q", read.of("/.well-known/oauth-protected-resource"), p.token, p.authorize.Get("resource"))
			}
		})
	}
}

// Metadata not found, a 404 at the challenge's resource_metadata URL (the
// shape decision 004 is for) or at every well-known URL, means the server
// publishes none: a configured authorization server stands in (MCP
// 2025-11-25: "Abort or use pre-configured values"), and without one the
// refusal names the setting. A challenged 404 reads no well-known URL.
func TestMetadataNotFoundUsesTheConfiguredServer(t *testing.T) {
	wellKnown := []string{"/.well-known/oauth-protected-resource/mcp", "/.well-known/oauth-protected-resource"}
	for _, challenged := range []bool{true, false} {
		serve := func(t *testing.T) (*provider, *reads) {
			var read reads
			return hooked(t, &provider{dcr: true}, func(w http.ResponseWriter, r *http.Request) bool {
				read.add(r.URL.Path)
				switch r.URL.Path {
				case "/mcp":
					challenge := "Bearer"
					if challenged {
						challenge += ` resource_metadata="http://` + r.Host + `/challenged"`
					}
					w.Header().Set("WWW-Authenticate", challenge)
					w.WriteHeader(401)
				case "/challenged", wellKnown[0], wellKnown[1]:
					http.NotFound(w, r)
				default:
					return false
				}
				return true
			}), &read
		}
		check := func(t *testing.T, read *reads) {
			t.Helper()
			if n := read.of(wellKnown[0]) + read.of(wellKnown[1]); challenged && n != 0 {
				t.Fatalf("%d well-known reads after a challenged 404: want none", n)
			}
		}
		name := map[bool]string{true: "challenged 404", false: "well-known 404"}[challenged]
		t.Run(name+"/configured", func(t *testing.T) {
			as := newProvider(t, &provider{dcr: true})
			p, read := serve(t)
			if _, err := p.signIn(t, Client{AuthorizationServer: as.URL}, ""); err != nil || as.token == nil {
				t.Fatalf("Login = %v, configured server's token %v", err, as.token)
			}
			check(t, read)
		})
		t.Run(name+"/not configured", func(t *testing.T) {
			p, read := serve(t)
			_, err := p.signIn(t, Client{Server: "work"}, "")
			if got := (*Error)(nil); !errors.As(err, &got) || got.Cause != NoSignInMetadata || got.Detail != "next: coatcheck server edit --server work --authorization-server URL" {
				t.Fatalf("Login = %#v, want %q naming --authorization-server", err, NoSignInMetadata)
			}
			if p.authorize != nil || p.registered != 0 || p.token != nil {
				t.Fatalf("signed in at the server's origin: authorized %v", p.authorize)
			}
			check(t, read)
		})
	}
}

// A server's metadata names it whatever the case of the scheme and host it
// publishes or the user typed (MCP 2025-11-25, "Canonical Server URI":
// "implementations SHOULD accept uppercase scheme and host components"),
// at a challenged or a well-known URL, and the sign-in asks for the
// canonical resource. The path still counts as published.
func TestPublishedResourceInUppercase(t *testing.T) {
	for _, tc := range []struct {
		name, typed, resource, challenged string // PORT stands for the server's
		named                             string // the resource asked for, or "" when refused
	}{
		{"typed upper", "HTTP://localhost:PORT/mcp", "HTTP://LOCALHOST:PORT/mcp", "http://localhost:PORT/challenged", "http://localhost:PORT/mcp"},
		{"typed lower", "http://localhost:PORT/mcp", "HTTP://LOCALHOST:PORT/mcp", "http://localhost:PORT/challenged", "http://localhost:PORT/mcp"},
		{"challenged at an uppercase scheme", "http://localhost:PORT/mcp", "HTTP://LOCALHOST:PORT/mcp", "HTTP://localhost:PORT/challenged", "http://localhost:PORT/mcp"},
		{"path-aware", "http://localhost:PORT/mcp", "HTTP://LOCALHOST:PORT/mcp", "", "http://localhost:PORT/mcp"},
		{"root", "http://localhost:PORT/mcp", "HTTP://LOCALHOST:PORT", "", "http://localhost:PORT"},
		{"another path", "http://localhost:PORT/mcp", "HTTP://LOCALHOST:PORT/MCP", "http://localhost:PORT/challenged", ""},
		{"another host", "http://localhost:PORT/mcp", "HTTP://127.0.0.1:PORT/mcp", "http://localhost:PORT/challenged", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			at := func(s, host string) string {
				return strings.ReplaceAll(s, "PORT", host[strings.LastIndex(host, ":")+1:])
			}
			p := hooked(t, &provider{dcr: true}, func(w http.ResponseWriter, r *http.Request) bool {
				switch path := r.URL.Path; {
				case path == "/mcp":
					challenge := "Bearer"
					if tc.challenged != "" {
						challenge += ` resource_metadata="` + at(tc.challenged, r.Host) + `"`
					}
					w.Header().Set("WWW-Authenticate", challenge)
					w.WriteHeader(401)
				case path == "/challenged", strings.HasPrefix(path, "/.well-known/oauth-protected-resource"):
					w.Header().Set("Content-Type", "application/json")
					json.NewEncoder(w).Encode(map[string]any{"resource": at(tc.resource, r.Host), "authorization_servers": []string{"http://" + r.Host}})
				default:
					return false
				}
				return true
			})
			path := filepath.Join(t.TempDir(), "config.toml")
			if err := os.WriteFile(path, []byte("[[servers]]\nid = '"+serverID+"'\nname = 'work'\nurl = '"+at(tc.typed, p.URL)+"'\n"), 0600); err != nil {
				t.Fatal(err)
			}
			cfg, err := config.Load(path)
			if err != nil {
				t.Fatal(err)
			}
			p.URL = strings.TrimSuffix(cfg.Server("work").URL, "/mcp")
			_, err = p.signIn(t, Client{}, "")
			if tc.named == "" {
				if got := (*Error)(nil); !errors.As(err, &got) || got.Cause != "sign-in metadata refused" || p.authorize != nil {
					t.Fatalf("Login = %v, authorized %v, want it refused", err, p.authorize)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if want := at(tc.named, p.URL); p.authorize.Get("resource") != want || p.token.Get("resource") != want {
				t.Fatalf("asked for %q, then %q, want %q", p.authorize.Get("resource"), p.token.Get("resource"), want)
			}
		})
	}
}
