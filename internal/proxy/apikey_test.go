package proxy_test

import (
	"bytes"
	"cmp"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zalando/go-keyring"
	"golang.org/x/oauth2"

	"github.com/campfireshuffle/coatcheck/internal/auth"
	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/proxy"
	"github.com/campfireshuffle/coatcheck/internal/vault"
)

const (
	testKey        = "key-5ecret-value"
	harnessValue   = "harness-own-value"
	keyedSessionAT = "oauth-access-token"
)

// keyed is a proxy to one API-key server, "work", at upstream's /mcp, which
// sends its key in header. key is the stored key, "" for none. The server
// also has a stored OAuth sign-in, which must never be used.
type keyed struct {
	signedIn
	logs *lockedLog
}

type lockedLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *lockedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *lockedLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func keyedServer(t *testing.T, upstream, header, key string) *keyed {
	t.Helper()
	keyring.MockInit()
	logs := &lockedLog{}
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	cfg := &config.Config{Listen: config.DefaultListen}
	if _, err := cfg.SetProfile("x", config.Profile{}); err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.ReplaceServer("work", &config.Server{URL: upstream + "/mcp"}, []string{"x"}); err != nil {
		t.Fatal(err)
	}
	srv := cfg.Server("work")
	srv.APIKey = header
	dir := t.TempDir()
	store := vault.NewStore(dir)
	session := vault.NewSession(&oauth2.Config{ClientID: "client", Endpoint: oauth2.Endpoint{TokenURL: upstream + "/token", AuthStyle: oauth2.AuthStyleInParams}},
		&oauth2.Token{AccessToken: keyedSessionAT, RefreshToken: "refresh-0", TokenType: "Bearer", Expiry: time.Now().Add(time.Hour)})
	session.ResourceOrigin = vault.Origin(upstream)
	if err := store.Save(srv.ID, session); err != nil {
		t.Fatal(err)
	}
	if key != "" {
		if err := store.SetSecret(srv.ID, vault.Owner{Origin: vault.Origin(srv.URL)}, vault.APIKey, key); err != nil {
			t.Fatal(err)
		}
	}
	m := auth.NewManager("http://"+cfg.Listen+"/oauth/callback", store)
	m.Configure(map[string]string{srv.ID: srv.URL})
	mux := http.NewServeMux()
	mux.Handle("/v1/mcp/{server}", &proxy.Proxy{Config: func() *config.Config { return cfg }, Auth: m})
	return &keyed{signedIn{mux, strings.TrimPrefix(cfg.Endpoint(srv), "http://"+cfg.Listen), m, store, dir, srv.ID}, logs}
}

// callWith sends body with the harness's own value in header, and Authorization.
func (k *keyed) callWith(header, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r := httptest.NewRequest("POST", k.endpoint, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+harnessValue)
	r.Header.Set(header, harnessValue)
	k.handler.ServeHTTP(w, r)
	return w
}

// noLeak fails if the key shows in the logs or in what the harness got.
func (k *keyed) noLeak(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	if strings.Contains(k.logs.String(), testKey) {
		t.Errorf("the key is in the logs: %s", k.logs)
	}
	if strings.Contains(w.Body.String(), testKey) || strings.Contains(strings.Join(w.Header().Values("WWW-Authenticate"), ","), testKey) {
		t.Errorf("the key is in the response: %v %s", w.Header(), w.Body)
	}
}

// seen is an upstream that records each request's headers and answers status.
type seen struct {
	*httptest.Server
	mu      sync.Mutex
	headers []http.Header
	paths   []string
}

func upstreamAnswering(t *testing.T, status int) *seen {
	t.Helper()
	s := &seen{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.headers = append(s.headers, r.Header.Clone())
		s.paths = append(s.paths, r.URL.Path)
		s.mu.Unlock()
		if r.URL.RawQuery == "hop" {
			http.Redirect(w, r, "/mcp", http.StatusTemporaryRedirect)
			return
		}
		if status == http.StatusUnauthorized {
			w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="http://`+r.Host+`/.well-known/oauth-protected-resource"`)
		}
		w.WriteHeader(status)
		w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *seen) requests() ([]http.Header, []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.headers, s.paths
}

// Every request to an API-key server carries the key in its header, in
// place of the harness's value: "Bearer <key>" in Authorization, the key as
// it is in any other header. No OAuth token goes up, and no sign-in is used.
func TestAPIKeyIsSent(t *testing.T) {
	for _, tc := range []struct{ header, want string }{
		{"Authorization", "Bearer " + testKey},
		{"authorization", "Bearer " + testKey},
		{"X-Api-Key", testKey},
		{"x-api-key", testKey},
	} {
		t.Run(tc.header, func(t *testing.T) {
			up := upstreamAnswering(t, 200)
			k := keyedServer(t, up.URL, tc.header, testKey)
			for range 2 {
				if w := k.callWith(tc.header, `{"id":1}`); w.Code != 200 {
					t.Fatalf("call = %d %s", w.Code, w.Body)
				}
			}
			headers, _ := up.requests()
			if len(headers) != 2 {
				t.Fatalf("%d requests upstream, want 2", len(headers))
			}
			for _, h := range headers {
				if got := h.Values(tc.header); len(got) != 1 || got[0] != tc.want {
					t.Errorf("%s = %q, want only %q", tc.header, got, tc.want)
				}
				for name, values := range h {
					for _, v := range values {
						if strings.Contains(v, harnessValue) || strings.Contains(v, keyedSessionAT) {
							t.Errorf("upstream got %s: %q", name, v)
						}
					}
				}
			}
			k.noLeak(t, httptest.NewRecorder())
		})
	}
}

// A redirect on the upstream's origin is followed with the key.
func TestAPIKeyOnEveryHop(t *testing.T) {
	up := upstreamAnswering(t, 200)
	k := keyedServer(t, up.URL, "X-Api-Key", testKey)
	k.endpoint += "?hop"
	if w := k.callWith("X-Api-Key", `{}`); w.Code != 200 {
		t.Fatalf("call = %d %s", w.Code, w.Body)
	}
	headers, paths := up.requests()
	if len(headers) != 2 || paths[0] != "/mcp" || paths[1] != "/mcp" {
		t.Fatalf("requests to %q", paths)
	}
	for i, h := range headers {
		if got := h.Values("X-Api-Key"); len(got) != 1 || got[0] != testKey {
			t.Errorf("hop %d: X-Api-Key = %q", i, got)
		}
	}
}

// An upstream 401 to an API-key server reaches the harness as it is, once,
// without the upstream's challenge, and nothing is refreshed.
func TestAPIKeyRejectedPassesThrough(t *testing.T) {
	up := upstreamAnswering(t, http.StatusUnauthorized)
	k := keyedServer(t, up.URL, "Authorization", testKey)
	w := k.callWith("Authorization", `{}`)
	if w.Code != http.StatusUnauthorized || w.Body.String() != `{"ok":true}` {
		t.Fatalf("call = %d %s", w.Code, w.Body)
	}
	if got := w.Header().Values("WWW-Authenticate"); len(got) != 0 {
		t.Fatalf("the harness got the upstream's challenge: %q", got)
	}
	headers, paths := up.requests()
	if len(headers) != 1 {
		t.Fatalf("%d requests upstream (%q), want 1", len(headers), paths)
	}
	if saved, _ := k.store.Load(k.id); saved == nil || saved.Token.AccessToken != keyedSessionAT {
		t.Fatalf("the stored sign-in changed: %+v", saved)
	}
	k.noLeak(t, w)
}

// With no key stored, the proxy answers 503 with what to do next, and
// sends nothing upstream. Not 401: that can make a harness start its own
// OAuth against CoatCheck, as with a missing sign-in.
func TestAPIKeyMissing(t *testing.T) {
	up := upstreamAnswering(t, 200)
	k := keyedServer(t, up.URL, "X-Api-Key", "")
	w := k.callWith("X-Api-Key", `{}`)
	want := "coatcheck: work: needs an API key; next: coatcheck server edit --server work --api-key\n"
	if w.Code != http.StatusServiceUnavailable || w.Body.String() != want {
		t.Fatalf("call = %d %q, want 503 %q", w.Code, w.Body, want)
	}
	if got := w.Header().Values("WWW-Authenticate"); len(got) != 0 {
		t.Fatalf("challenge %q", got)
	}
	if headers, _ := up.requests(); len(headers) != 0 {
		t.Fatalf("%d requests upstream, want none", len(headers))
	}
}

// The harness's credentials never reach the upstream as request trailers
// either: not its value for the api_key header, nor its Authorization,
// Cookie or Origin, for an API-key server or an OAuth one.
func TestHarnessTrailersNeverReachUpstream(t *testing.T) {
	for _, header := range []string{"X-Api-Key", "Authorization", ""} {
		t.Run(cmp.Or(header, "oauth"), func(t *testing.T) {
			var mu sync.Mutex
			var trailers []http.Header
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				io.Copy(io.Discard, r.Body)
				mu.Lock()
				trailers = append(trailers, r.Trailer.Clone())
				mu.Unlock()
				w.Write([]byte(`{"ok":true}`))
			}))
			t.Cleanup(up.Close)
			k := keyedServer(t, up.URL, header, testKey)
			coatcheck := httptest.NewServer(k.handler)
			t.Cleanup(coatcheck.Close)
			sent := []string{"Authorization", "Cookie", "Origin"}
			if header != "" {
				sent = append(sent, header)
			}
			// No length, so the body goes chunked, with its trailers after it.
			req, err := http.NewRequest("POST", coatcheck.URL+k.endpoint, io.MultiReader(strings.NewReader(`{"id":1}`)))
			if err != nil {
				t.Fatal(err)
			}
			req.Trailer = http.Header{}
			for _, name := range sent {
				req.Trailer.Set(name, harnessValue)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode != 200 {
				t.Fatalf("call = %d %s", resp.StatusCode, body)
			}
			mu.Lock()
			defer mu.Unlock()
			if len(trailers) != 1 {
				t.Fatalf("%d requests upstream, want 1", len(trailers))
			}
			for name, values := range trailers[0] {
				if slices.ContainsFunc(values, func(v string) bool { return strings.Contains(v, harnessValue) }) {
					t.Errorf("upstream got the harness's %s as a trailer: %q", name, values)
				}
			}
		})
	}
}
