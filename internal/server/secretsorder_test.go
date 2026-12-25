package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zalando/go-keyring"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/vault"
)

// between runs change once, right after the next commit ends: the window
// between a change's commit and its caller going on.
func between(t *testing.T, change func()) {
	t.Helper()
	ran := false
	afterCommit = func() {
		if !ran {
			ran = true
			change()
		}
	}
	t.Cleanup(func() { afterCommit = func() {} })
}

// secretFiles is the server IDs with a secrets file next to the config at path.
func secretFiles(t *testing.T, path string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(filepath.Dir(config.Sessions(path)), "secrets"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var ids []string
	for _, e := range entries {
		ids = append(ids, e.Name())
	}
	return ids
}

// A server's secrets are written, copied and deleted in the commit of the
// change they belong to, so no change that runs right after it finds the
// config saved and its secret not yet written (decision 001; ARCHITECTURE
// invariants 2 and 3).
func TestSecretIsWrittenInItsCommit(t *testing.T) {
	setup := func(t *testing.T) (http.Handler, string, string) {
		keyring.MockInit()
		upstream := challenging(t)
		cfg, path := credentialConfig(t, upstream)
		h := New(path, cfg, nil).Handler()
		mustTool(t, h, "set_server", `{"server":"work","client_id":"x"}`)
		return h, path, upstream
	}
	app := func(upstream, clientID string) vault.Owner {
		return vault.Owner{Origin: vault.Origin(upstream), ClientID: clientID}
	}

	t.Run("removed right after", func(t *testing.T) {
		h, path, _ := setup(t)
		between(t, func() { mustTool(t, h, "remove_server", `{"server":"work"}`) })
		mustTool(t, h, "set_server", `{"server":"work","client_secret":"SECRET-OF-REMOVED"}`)
		if ids := secretFiles(t, path); len(ids) != 0 {
			t.Fatalf("a removed server kept secrets: %v", ids)
		}
	})

	t.Run("another client right after", func(t *testing.T) {
		h, path, upstream := setup(t)
		between(t, func() {
			mustTool(t, h, "set_server", `{"server":"work","client_id":"y","client_secret":"secret-y"}`)
		})
		mustTool(t, h, "set_server", `{"server":"work","client_secret":"secret-x"}`)
		y, _, err := store(path).ClientSecret(workSrvID, app(upstream, "y"))
		x, _, _ := store(path).ClientSecret(workSrvID, app(upstream, "x"))
		if err != nil || y != "secret-y" || x != "" {
			t.Fatalf("for client y %q (%v), for client x %q", y, err, x)
		}
	})

	t.Run("another origin right after", func(t *testing.T) {
		h, path, upstream := setup(t)
		moved := httptest.NewServer(http.NotFoundHandler())
		t.Cleanup(moved.Close)
		between(t, func() { mustTool(t, h, "set_server", `{"server":"work","url":"`+moved.URL+`/mcp"}`) })
		mustTool(t, h, "set_server", `{"server":"work","client_secret":"SECRET-OF-OLD-ORIGIN"}`)
		old, _, _ := store(path).ClientSecret(workSrvID, app(upstream, "x"))
		if ids := secretFiles(t, path); old != "" || len(ids) != 0 {
			t.Fatalf("the old origin's secret %q stayed: %v", old, ids)
		}
	})

	t.Run("config not saved", func(t *testing.T) {
		h, path, upstream := setup(t)
		mustTool(t, h, "set_server", `{"server":"work","client_secret":"kept"}`)
		if err := os.Chmod(filepath.Dir(path), 0o500); err != nil {
			t.Fatal(err)
		}
		_, err := callTool(h, "set_server", `{"server":"work","name":"renamed","client_secret":"UNSAVED"}`)
		os.Chmod(filepath.Dir(path), 0o700)
		got, _, _ := store(path).ClientSecret(workSrvID, app(upstream, "x"))
		if err == nil || got != "kept" {
			t.Fatalf("a change that was not saved: %v, secret %q", err, got)
		}
	})

	t.Run("copy not written", func(t *testing.T) {
		h, path, _ := setup(t)
		mustTool(t, h, "set_server", `{"server":"work","client_secret":"dup-secret"}`)
		folder := filepath.Join(filepath.Dir(config.Sessions(path)), "secrets")
		if err := os.Chmod(folder, 0o500); err != nil {
			t.Fatal(err)
		}
		change := changeOf(t, mustTool(t, h, "duplicate_server", `{"server":"work","name":"copy"}`))
		os.Chmod(folder, 0o700)
		if change.Warning != "the client secret could not be copied" {
			t.Fatalf("warning %q", change.Warning)
		}
	})

	t.Run("copy removed right after", func(t *testing.T) {
		h, path, upstream := setup(t)
		mustTool(t, h, "set_server", `{"server":"work","client_secret":"dup-secret"}`)
		between(t, func() { mustTool(t, h, "remove_server", `{"server":"copy"}`) })
		change := changeOf(t, mustTool(t, h, "duplicate_server", `{"server":"work","name":"copy"}`))
		if ids := secretFiles(t, path); len(ids) != 1 || ids[0] != workSrvID || change.Warning != "" {
			t.Fatalf("secrets files %v, warning %q", ids, change.Warning)
		}
		if got, _, _ := store(path).ClientSecret(workSrvID, app(upstream, "x")); got != "dup-secret" {
			t.Fatalf("the original lost its secret: %q", got)
		}
	})
}

// adminBody is the whole answer to a tools/call with these raw arguments.
func adminBody(h http.Handler, name, args string) string {
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + name + `","arguments":` + args + `}}`
	r := httptest.NewRequest("POST", "http://"+config.DefaultListen+"/v1/admin/mcp", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Body.String()
}

// No shape of arguments gets a secret quoted back: go-sdk's validation
// quotes what it refuses (#44), so arguments that are not a JSON object
// are refused before it, with a message that quotes nothing.
func TestNoArgumentShapeEchoesASecret(t *testing.T) {
	keyring.MockInit()
	cfg, path := credentialConfig(t, challenging(t))
	h := New(path, cfg, nil).Handler()
	const secret = "SKSECRET99"
	shapes := []string{
		`"` + secret + `"`,
		`["` + secret + `"]`,
		`[{"server":"work","client_secret":"` + secret + `"}]`,
		`"{\"client_secret\":\"` + secret + `\",\"server\":\"work\"}"`,
		`"{\"server\":\"work\",\"client_secret\":\"` + secret + `\"}"`,
		`{"server":"work","client_secret":["` + secret + `"]}`,
		`{"server":"work","api_key_value":{"v":"` + secret + `"}}`,
		`{"server":"work","client_secret":[[{"v":"` + secret + `"}]]}`,
		`{"server":["other"],"client_secret":"` + secret + `"}`,
		`{"server":"work","CLIENT_SECRET":["` + secret + `"]}`,
		`{"server":"work","Client_Secret":"` + secret + `"}`,
		`{"server":"work","client_secret":"` + secret + `","client_secret":["` + secret + `"]}`,
	}
	for _, tool := range []string{"set_server", "duplicate_server", "remove_server", "status", "sign_in"} {
		for _, args := range shapes {
			if body := adminBody(h, tool, args); strings.Contains(body, secret[:4]) {
				t.Errorf("%s %s: %s", tool, args, body)
			}
		}
	}
	for _, args := range shapes[:5] {
		if _, err := callTool(h, "set_server", args); err == nil || err.Error() != "arguments must be a JSON object" {
			t.Errorf("%s: %v", args, err)
		}
	}
	mustTool(t, h, "status", `null`)
}

// No message around the arguments gets a secret quoted back either:
// go-sdk quotes the body it cannot decode, and the params it cannot
// decode (#44), so such a message is refused first, with a message that
// quotes nothing. A well-formed message still goes through.
func TestNoMessageShapeEchoesASecret(t *testing.T) {
	keyring.MockInit()
	cfg, path := credentialConfig(t, challenging(t))
	h := New(path, cfg, nil).Handler()
	const secret = "MSGSECRET77"
	args := `{"server":"work","client_id":"app","client_secret":"` + secret + `"}`
	params := `{"name":"set_server","arguments":` + args + `}`
	quotedParams := `"` + strings.ReplaceAll(params, `"`, `\"`) + `"`
	for _, body := range []string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":` + quotedParams + `}`,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":[` + params + `]}`,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":["set_server"],"arguments":` + args + `}}`,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"set_server","arguments":` + args + `,"_meta":"x"}}`,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"set_server","arguments":{"server":"work","client_secret":"` + secret + `\x"}}}`,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"set_server","arguments":` + args + `}`,
		`{"jsonrpc":"2.0","id":{"v":"` + secret + `"},"method":"tools/call","params":` + params + `}`,
		`{"jsonrpc":"2.0","id":1,"method":["` + secret + `"]}`,
		`[{"jsonrpc":"2.0","id":1,"method":"tools/call","params":` + quotedParams + `}]`,
		`[{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":["set_server"],"arguments":` + args + `}}]`,
		`[{"jsonrpc":"2.0","id":1,"method":"tools/list"},{"jsonrpc":"2.0","id":2,"method":"tools/call","params":"` + secret + `"}]`,
		`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":"` + secret + `"}`,
	} {
		r := httptest.NewRequest("POST", "http://"+config.DefaultListen+"/v1/admin/mcp", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if strings.Contains(w.Body.String(), secret[:4]) {
			t.Errorf("%s: %d %s", body, w.Code, w.Body.String())
		}
	}
	if body := adminBody(h, "set_server", args); strings.Contains(body, secret[:4]) || strings.Contains(body, `"isError":true`) {
		t.Fatalf("a well-formed call: %s", body)
	}
	r := &recorder{t: t, h: h}
	if !r.server("work").ClientSecretSet {
		t.Fatal("a well-formed call was not applied")
	}
	r.leaks(path, secret)
}

// The body check refuses only what the SDK would quote: well-formed
// messages the SDK reads reach it as they are, and a body over the SDK's
// limit is refused as too large.
func TestWellFormedMessagesReachTheSDK(t *testing.T) {
	keyring.MockInit()
	cfg, path := credentialConfig(t, challenging(t))
	h := New(path, cfg, nil).Handler()
	post := func(body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "http://"+config.DefaultListen+"/v1/admin/mcp", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	for _, body := range []string{
		`[{"jsonrpc":"2.0","id":1,"method":"tools/list"},{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"status","arguments":{}}}]`,
		`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":null}`,
		`{"jsonrpc":"2.0","id":1,"result":{}}`,
	} {
		if w := post(body); w.Code == http.StatusBadRequest && strings.Contains(w.Body.String(), "coatcheck:") {
			t.Errorf("%s: refused before the SDK: %d %s", body, w.Code, w.Body.String())
		}
	}
	big := `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{"x":"` + strings.Repeat("a", 5<<20) + `"}}`
	if w := post(big); w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("a body over the limit: %d %.200s", w.Code, w.Body.String())
	}
}

// A change's secrets are written before it is swapped in: a call that
// reaches the server the moment the change is live already sends the API
// key it set (ARCHITECTURE invariant 2).
func TestSecretIsInPlaceWhenItsChangeGoesLive(t *testing.T) {
	keyring.MockInit()
	sent := make(chan string, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if body, _ := io.ReadAll(r.Body); strings.Contains(string(body), `"method":"ping"`) {
			sent <- r.Header.Get("X-Api-Key")
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{}}`))
	}))
	t.Cleanup(upstream.Close)
	cfg, path := credentialConfig(t, upstream.URL+"/mcp")
	h := New(path, cfg, nil).Handler()
	status := 0
	afterSwap = func() {
		if status == 0 {
			status = mcpCall(h, xWorkPath)
		}
	}
	t.Cleanup(func() { afterSwap = func() {} })
	mustTool(t, h, "set_server", `{"server":"work","api_key":"X-Api-Key","api_key_value":"ak-live"}`)
	select {
	case key := <-sent:
		if key != "ak-live" {
			t.Fatalf("the first call after the swap sent key %q", key)
		}
	default:
		t.Fatalf("the call right after the swap never reached the server: status %d", status)
	}
}
