package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/zalando/go-keyring"
)

// Whether a sign-in is offered is the last check, or tokenless answer, of
// a URL: every server on the URL shows the same. Adding a server, copying
// one or moving one to a URL checks that URL again, even when another
// server already uses it.
func TestSignInOfferedBelongsToTheURL(t *testing.T) {
	keyring.MockInit()
	var initializes atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if resource, ok := strings.CutPrefix(r.URL.Path, "/.well-known/oauth-protected-resource"); ok {
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"resource":"http://` + r.Host + resource + `","authorization_servers":["http://` + r.Host + `"]}`))
			return
		}
		var call struct{ Method string }
		json.NewDecoder(r.Body).Decode(&call)
		if call.Method != "initialize" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		initializes.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{}}`))
	}))
	t.Cleanup(upstream.Close)
	url := upstream.URL + "/mcp"
	cfg, path := credentialConfig(t, url)
	s := New(path, cfg, nil)
	s.CheckUpstreams()
	settle(s)
	r := &recorder{t: t, h: s.Handler()}
	r.must("set_server", `{"name":"g2","url":"`+url+`"}`)
	settle(s)
	same := func(when, state string, names ...string) {
		t.Helper()
		for _, name := range names {
			if got := r.server(name); got.State != state || got.SignInOffered != (state == "available") {
				t.Fatalf("%s: %s state=%s offered=%v", when, name, got.State, got.SignInOffered)
			}
		}
	}
	same("both added", "available", "work", "g2")
	if code := mcpCall(s.Handler(), xWorkPath); code != http.StatusServiceUnavailable {
		t.Fatalf("a refused call = %d", code)
	}
	same("after work's call is refused", "signedOut", "work", "g2")
	for _, change := range []struct{ name, tool, args string }{
		{"an add", "set_server", `{"name":"g3","url":"` + url + `"}`},
		{"a copy", "duplicate_server", `{"server":"g2"}`},
		{"a move", "set_server", `{"server":"work","url":"` + upstream.URL + `/other"}`},
		{"a move back", "set_server", `{"server":"work","url":"` + url + `"}`},
	} {
		g2 := r.server("g2").Endpoint
		mcpCall(s.Handler(), g2[strings.Index(g2, "/v1/mcp/"):])
		same("before "+change.name, "signedOut", "g2")
		before := initializes.Load()
		out := changeOf(t, r.must(change.tool, change.args))
		if initializes.Load() == before {
			t.Fatalf("%s did not check the URL", change.name)
		}
		if out.State != "available" || !out.SignInOffered {
			t.Fatalf("%s answered state=%s offered=%v", change.name, out.State, out.SignInOffered)
		}
		if out.URL == url {
			same("after "+change.name, "available", "g2")
		}
	}
}

// An API key server is never checked, so another server's check of its URL
// leaves it as its key says: never checking.
func TestAPIKeyServerIsNotCheckingAnotherServersCheck(t *testing.T) {
	keyring.MockInit()
	release := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-release }))
	t.Cleanup(upstream.Close)
	t.Cleanup(func() { close(release) })
	cfg, path := credentialConfig(t, upstream.URL+"/mcp")
	s := New(path, cfg, nil)
	r := &recorder{t: t, h: s.Handler()}
	r.must("set_server", `{"name":"keyed","url":"`+upstream.URL+`/mcp","api_key":"X-Api-Key","api_key_value":"ak-1"}`)
	s.CheckUpstreams()
	if got := r.server("work"); !got.Checking {
		t.Fatalf("setup: work is not checking: %+v", got)
	}
	if got := r.server("keyed"); got.Checking || got.State != "available" || got.SignInState != StateKeySet {
		t.Fatalf("keyed while work is checked: state=%s checking=%v %+v", got.State, got.Checking, got.SignInView)
	}
}
