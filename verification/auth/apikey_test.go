package authcheck

import (
	"bytes"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/zalando/go-keyring"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/server"
	"github.com/campfireshuffle/coatcheck/internal/vault"
)

const liveKey = "live-api-key-must-stay-secret"

// keyUpstream is an MCP server that takes only liveKey in its header, and
// records every request's headers.
type keyUpstream struct {
	header, want string
	mu           sync.Mutex
	seen         []http.Header
}

func (u *keyUpstream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	u.mu.Lock()
	u.seen = append(u.seen, r.Header.Clone())
	u.mu.Unlock()
	if got := r.Header.Values(u.header); len(got) != 1 || got[0] != u.want {
		w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="http://`+r.Host+`/.well-known/oauth-protected-resource"`)
		w.WriteHeader(http.StatusUnauthorized)
		io.WriteString(w, `{"error":"bad key"}`)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{"tools":[]}}`)
}

func (u *keyUpstream) requests() []http.Header {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]http.Header(nil), u.seen...)
}

type keyDaemon struct {
	local    *httptest.Server
	endpoint string
	logs     *lockedBuffer
}

// keyDaemon runs CoatCheck with one server, "keyed", at u's /mcp, whose
// api_key is u.header, with key stored ("" for none).
func startKeyDaemon(t *testing.T, u *keyUpstream, key string) *keyDaemon {
	t.Helper()
	keyring.MockInit()
	logs := &lockedBuffer{}
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })
	upstream := httptest.NewServer(u)
	t.Cleanup(upstream.Close)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{Listen: ln.Addr().String()}
	if _, err := cfg.ReplaceServer("keyed", &config.Server{URL: upstream.URL + "/mcp"}, nil); err != nil {
		t.Fatal(err)
	}
	s := cfg.Server("keyed")
	s.APIKey = u.header
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	if key != "" {
		if err := vault.NewStore(config.Sessions(path)).SetSecret(s.ID, vault.Owner{Origin: vault.Origin(s.URL)}, vault.APIKey, key); err != nil {
			t.Fatal(err)
		}
	}
	coatcheck := server.New(path, cfg, fstest.MapFS{"index.html": {Data: []byte("test")}})
	coatcheck.CheckUpstreams()
	local := httptest.NewUnstartedServer(coatcheck.Handler())
	local.Listener = ln
	local.Start()
	t.Cleanup(local.Close)
	return &keyDaemon{local, cfg.Endpoint(s), logs}
}

// call is a harness's call, with its own value in header and Authorization.
func (d *keyDaemon) call(t *testing.T, header string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest("POST", d.endpoint, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.URL.Host = d.local.Listener.Addr().String()
	req.Header.Set("Authorization", "Bearer "+harnessCredential)
	req.Header.Set(header, harnessCredential)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp, string(body)
}

// status is the admin status result, as text.
func (d *keyDaemon) status(t *testing.T) string {
	t.Helper()
	req, _ := http.NewRequest("POST", d.local.URL+"/v1/admin/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"status","arguments":{}}}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return string(body)
}

func (d *keyDaemon) noLeak(t *testing.T, seen ...string) {
	t.Helper()
	for _, s := range append(seen, d.logs.String(), d.status(t)) {
		if strings.Contains(s, liveKey) {
			t.Errorf("the key leaked: %s", s)
		}
	}
}

// A daemon sends an API-key server's key, never the harness's value, and
// never anything from OAuth, on each call.
func TestAPIKeyServerLive(t *testing.T) {
	for _, tc := range []struct{ header, want string }{
		{"Authorization", "Bearer " + liveKey},
		{"X-Api-Key", liveKey},
		{"x-api-key", liveKey},
	} {
		t.Run(tc.header, func(t *testing.T) {
			u := &keyUpstream{header: tc.header, want: tc.want}
			d := startKeyDaemon(t, u, liveKey)
			before := len(u.requests())
			for i := range 2 {
				resp, body := d.call(t, tc.header)
				if resp.StatusCode != 200 || !strings.Contains(body, `"tools"`) {
					t.Fatalf("call %d = %d %s", i, resp.StatusCode, body)
				}
			}
			seen := u.requests()[before:]
			if len(seen) != 2 {
				t.Fatalf("%d calls upstream, want 2", len(seen))
			}
			for _, h := range seen {
				var all bytes.Buffer
				h.Write(&all)
				if strings.Contains(all.String(), harnessCredential) {
					t.Errorf("the harness's value reached the upstream: %s", all.String())
				}
				if got := h.Values(tc.header); len(got) != 1 || got[0] != tc.want {
					t.Errorf("%s = %q", tc.header, got)
				}
			}
			d.noLeak(t)
		})
	}
}

// An upstream that rejects the key answers the harness 401 as it is,
// without its challenge, and is called once.
func TestAPIKeyRejectedLive(t *testing.T) {
	u := &keyUpstream{header: "Authorization", want: "Bearer another-key"}
	d := startKeyDaemon(t, u, liveKey)
	before := len(u.requests())
	resp, body := d.call(t, "Authorization")
	if resp.StatusCode != http.StatusUnauthorized || body != `{"error":"bad key"}` {
		t.Fatalf("call = %d %s", resp.StatusCode, body)
	}
	if got := resp.Header.Values("WWW-Authenticate"); len(got) != 0 {
		t.Fatalf("challenge reached the harness: %q", got)
	}
	if n := len(u.requests()) - before; n != 1 {
		t.Fatalf("%d calls upstream, want 1", n)
	}
	d.noLeak(t, body)
}

// With no key stored, the harness gets 503 (not 401, which can start its
// own OAuth against CoatCheck) and what to do, and nothing goes up.
func TestAPIKeyMissingLive(t *testing.T) {
	u := &keyUpstream{header: "X-Api-Key", want: liveKey}
	d := startKeyDaemon(t, u, "")
	before := len(u.requests())
	resp, body := d.call(t, "X-Api-Key")
	want := "coatcheck: keyed: needs an API key; next: coatcheck server edit --server keyed --api-key\n"
	if resp.StatusCode != http.StatusServiceUnavailable || body != want {
		t.Fatalf("call = %d %q, want 503 %q", resp.StatusCode, body, want)
	}
	if got := resp.Header.Values("WWW-Authenticate"); len(got) != 0 {
		t.Fatalf("challenge %q", got)
	}
	if n := len(u.requests()) - before; n != 0 {
		t.Fatalf("%d calls upstream, want none", n)
	}
}
