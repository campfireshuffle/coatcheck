package auth

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// hooked serves p behind hook, which answers first: true when it did.
func hooked(t *testing.T, p *provider, hook func(w http.ResponseWriter, r *http.Request) bool) *provider {
	t.Helper()
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !hook(w, r) {
			p.serve(w, r)
		}
	}))
	t.Cleanup(p.Close)
	return p
}

// reads counts the GETs of each path.
type reads struct {
	mu    sync.Mutex
	paths map[string]int
}

func (c *reads) add(path string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.paths == nil {
		c.paths = map[string]int{}
	}
	c.paths[path]++
}

func (c *reads) of(path string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.paths[path]
}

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
// "when present; otherwise" the well-known URLs). When it fails, even with
// a 404, the sign-in ends with its cause: no well-known URL is read, no
// browser opens.
func TestChallengedMetadataIsTheOnlySource(t *testing.T) {
	cases := append(metadataFailures[:len(metadataFailures):len(metadataFailures)], struct {
		name, cause string
		answer      func(w http.ResponseWriter, r *http.Request)
	}{"404", "sign-in metadata unavailable", http.NotFound})
	for _, tc := range cases {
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

// Without a challenged URL, the path-aware well-known URL is read first
// and the root only after it answers 404 Not Found: any other failure
// ends the sign-in with its cause, and the root is not read.
func TestRootMetadataOnlyAfterNotFound(t *testing.T) {
	root := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"resource": "http://" + r.Host, "authorization_servers": []string{"http://" + r.Host}})
	}
	serve := func(t *testing.T, pathAware func(w http.ResponseWriter, r *http.Request)) (*provider, *reads) {
		var read reads
		return hooked(t, &provider{dcr: true}, func(w http.ResponseWriter, r *http.Request) bool {
			read.add(r.URL.Path)
			switch r.URL.Path {
			case "/mcp":
				w.Header().Set("WWW-Authenticate", "Bearer")
				w.WriteHeader(401)
			case "/.well-known/oauth-protected-resource/mcp":
				pathAware(w, r)
			case "/.well-known/oauth-protected-resource":
				root(w, r)
			default:
				return false
			}
			return true
		}), &read
	}
	t.Run("404", func(t *testing.T) {
		p, read := serve(t, http.NotFound)
		if _, err := p.signIn(t, Client{}, ""); err != nil {
			t.Fatal(err)
		}
		if read.of("/.well-known/oauth-protected-resource") == 0 || p.token == nil || p.authorize.Get("resource") != p.URL {
			t.Fatalf("root read %d times, token %v, resource %q", read.of("/.well-known/oauth-protected-resource"), p.token, p.authorize.Get("resource"))
		}
	})
	for _, tc := range metadataFailures {
		t.Run(tc.name, func(t *testing.T) {
			p, read := serve(t, tc.answer)
			_, err := p.signIn(t, Client{}, "")
			if got := (*Error)(nil); !errors.As(err, &got) || got.Cause != tc.cause {
				t.Fatalf("Login = %#v, want %q", err, tc.cause)
			}
			if n := read.of("/.well-known/oauth-protected-resource"); n != 0 || p.authorize != nil {
				t.Fatalf("root read %d times, authorized %v: want none", n, p.authorize)
			}
		})
	}
}
