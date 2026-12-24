package proxy_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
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

// provider is an upstream MCP server and its authorization server, which
// takes each refresh token once. Its MCP endpoint accepts only the access
// tokens it issued and has not revoked.
type provider struct {
	*httptest.Server
	expiresIn int // 0: no expires_in
	refuse    bool
	down      bool // the token endpoint answers 503
	// answers are the token endpoint's next answers, each status and body.
	answers []answer
	// hold, when set, keeps each refresh until it is closed.
	hold chan struct{}

	mu        sync.Mutex
	seq       int
	valid     map[string]bool
	refresh   map[string]bool
	refreshes int
}

func newProvider(t *testing.T, expiresIn int, mcp http.HandlerFunc) *provider {
	t.Helper()
	p := &provider{expiresIn: expiresIn, valid: map[string]bool{}, refresh: map[string]bool{"refresh-0": true}}
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			p.token(w, r)
			return
		}
		p.mu.Lock()
		ok := p.valid[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
		p.mu.Unlock()
		if !ok {
			w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
			w.WriteHeader(401)
			return
		}
		mcp(w, r)
	}))
	t.Cleanup(p.Close)
	return p
}

type answer struct {
	status      int
	contentType string
	body        string
}

func (p *provider) token(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	p.mu.Lock()
	hold := p.hold
	p.refreshes++
	p.mu.Unlock()
	if hold != nil {
		<-hold
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.answers) > 0 {
		a := p.answers[0]
		p.answers = p.answers[1:]
		w.Header().Set("Content-Type", a.contentType)
		w.WriteHeader(a.status)
		fmt.Fprint(w, a.body)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	rt := r.PostForm.Get("refresh_token")
	if p.down {
		w.WriteHeader(503)
		fmt.Fprint(w, `{"error":"temporarily_unavailable"}`)
		return
	}
	if p.refuse || !p.refresh[rt] {
		w.WriteHeader(400)
		fmt.Fprint(w, `{"error":"invalid_grant"}`)
		return
	}
	delete(p.refresh, rt)
	p.seq++
	at, next := fmt.Sprintf("access-%d", p.seq), fmt.Sprintf("refresh-%d", p.seq)
	p.valid[at], p.refresh[next] = true, true
	tok := map[string]any{"access_token": at, "refresh_token": next, "token_type": "Bearer"}
	if p.expiresIn > 0 {
		tok["expires_in"] = p.expiresIn
	}
	json.NewEncoder(w).Encode(tok)
}

func (p *provider) refreshed() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.refreshes
}

// signedIn routes to work, at the provider's /mcp, signed in with tok.
type signedIn struct {
	handler  http.Handler
	endpoint string
	auth     *auth.Manager
	store    *vault.Store
	dir      string // the store's
	id       string
}

func signIn(t *testing.T, p *provider, tok *oauth2.Token) *signedIn {
	t.Helper()
	keyring.MockInit()
	cfg := &config.Config{Listen: config.DefaultListen}
	if _, err := cfg.ReplaceServer("work", &config.Server{URL: p.URL + "/mcp"}, nil); err != nil {
		t.Fatal(err)
	}
	srv := cfg.Server("work")
	dir := t.TempDir()
	store := vault.NewStore(dir)
	session := vault.NewSession(&oauth2.Config{ClientID: "client", Endpoint: oauth2.Endpoint{TokenURL: p.URL + "/token", AuthStyle: oauth2.AuthStyleInParams}}, tok)
	session.ResourceOrigin = vault.Origin(p.URL)
	if err := store.Save(srv.ID, session); err != nil {
		t.Fatal(err)
	}
	m := auth.NewManager("http://"+cfg.Listen+"/oauth/callback", store)
	m.Configure(map[string]string{srv.ID: srv.URL})
	mux := http.NewServeMux()
	mux.Handle("/v1/mcp/{server}", &proxy.Proxy{Config: func() *config.Config { return cfg }, Auth: m})
	return &signedIn{mux, strings.TrimPrefix(cfg.Endpoint(srv), "http://"+cfg.Listen), m, store, dir, srv.ID}
}

func (s *signedIn) call(body, query string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	s.handler.ServeHTTP(w, httptest.NewRequest("POST", s.endpoint+query, strings.NewReader(body)))
	return w
}

func echo(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	w.Write(b)
}

// A token the server rejects before it expires is refreshed once, and the
// request is sent again with its body.
func TestRejectedTokenIsRenewed(t *testing.T) {
	for name, expiresIn := range map[string]int{"expires": 3600, "no expiry": 0} {
		t.Run(name, func(t *testing.T) {
			p := newProvider(t, expiresIn, echo)
			tok := &oauth2.Token{AccessToken: "revoked", RefreshToken: "refresh-0", TokenType: "Bearer"}
			if expiresIn > 0 {
				tok.Expiry = time.Now().Add(time.Hour)
			}
			s := signIn(t, p, tok)
			for i := range 2 {
				if w := s.call(`{"id":1}`, ""); w.Code != 200 || w.Body.String() != `{"id":1}` {
					t.Fatalf("call %d = %d %q", i, w.Code, w.Body)
				}
			}
			if n := p.refreshed(); n != 1 {
				t.Fatalf("%d refreshes, want 1", n)
			}
			if saved, _ := s.store.Load(s.id); saved == nil || saved.Token.RefreshToken != "refresh-1" {
				t.Fatalf("renewed token not saved: %+v", saved)
			}
		})
	}
}

// Requests that all get their token rejected at once refresh it once.
func TestRenewIsSingleFlight(t *testing.T) {
	p := newProvider(t, 3600, echo)
	s := signIn(t, p, &oauth2.Token{AccessToken: "revoked", RefreshToken: "refresh-0", TokenType: "Bearer", Expiry: time.Now().Add(time.Hour)})
	var wg sync.WaitGroup
	codes := make(chan int, 30)
	for range 30 {
		wg.Go(func() { codes <- s.call(`{}`, "").Code })
	}
	wg.Wait()
	close(codes)
	for code := range codes {
		if code != 200 {
			t.Errorf("call = %d", code)
		}
	}
	if n := p.refreshed(); n != 1 {
		t.Fatalf("%d refreshes, want 1", n)
	}
}

// A refresh the authorization server refuses answers 503 from then on, with
// no more refreshes, and status says why a sign-in is needed.
func TestRefusedRenewNeedsSignIn(t *testing.T) {
	for name, tok := range map[string]*oauth2.Token{
		"expired":  {AccessToken: "old", RefreshToken: "refresh-0", TokenType: "Bearer", Expiry: time.Unix(1, 0)},
		"rejected": {AccessToken: "revoked", RefreshToken: "refresh-0", TokenType: "Bearer", Expiry: time.Now().Add(time.Hour)},
	} {
		t.Run(name, func(t *testing.T) {
			p := newProvider(t, 3600, echo)
			p.refuse = true
			s := signIn(t, p, tok)
			for range 3 {
				if w := s.call(`{}`, ""); w.Code != http.StatusServiceUnavailable {
					t.Fatalf("call = %d %s", w.Code, w.Body)
				}
			}
			if n := p.refreshed(); n != 1 {
				t.Fatalf("%d refreshes, want 1", n)
			}
			signedIn, refused, err := s.auth.State(s.id)
			if signedIn || err != nil || refused == nil || refused.Detail != "invalid_grant" {
				t.Fatalf("State = %v %#v %v", signedIn, refused, err)
			}
			if saved, _ := s.store.Load(s.id); saved == nil {
				t.Fatal("the file is gone")
			}
		})
	}
}

// A redirect on the upstream's origin is followed with the token and the
// body. The harness never gets an upstream Location, and no token leaves
// the upstream's origin.
func TestRedirectsAreFollowed(t *testing.T) {
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("another origin reached, Authorization %q", r.Header.Get("Authorization"))
	}))
	defer elsewhere.Close()
	var p *provider
	p = newProvider(t, 3600, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/mcp":
			w.Header().Set("Location", r.URL.Query().Get("to"))
			code := http.StatusTemporaryRedirect
			if c := r.URL.Query().Get("code"); c != "" {
				fmt.Sscan(c, &code)
			}
			w.WriteHeader(code)
		case "/loop":
			http.Redirect(w, r, "/loop", http.StatusTemporaryRedirect)
		default:
			fmt.Fprintf(w, "%s %s ", r.Method, r.URL.Path)
			echo(w, r)
		}
	})
	p.valid["good"] = true
	s := signIn(t, p, &oauth2.Token{AccessToken: "good", RefreshToken: "refresh-0", TokenType: "Bearer", Expiry: time.Now().Add(time.Hour)})
	for _, tc := range []struct{ to, code, body string }{
		{"/moved", "200", `POST /moved {"id":1}`},
		{"/moved&code=308", "200", `POST /moved {"id":1}`},
		// These would replay the call as a GET without its body.
		{"/moved&code=302", "502", "server moved to /moved; update its URL"},
		{"/moved&code=303", "502", "server moved to /moved; update its URL"},
		{"/moved&code=301", "502", "server moved to /moved; update its URL"},
		{"moved", "200", `POST /moved {"id":1}`},
		{p.URL + "/moved", "200", `POST /moved {"id":1}`},
		{elsewhere.URL + "/moved?key=private", "502", "server moved to /moved; update its URL"},
		{"//" + config.DefaultListen + "/v1/admin/mcp", "502", "server moved to /v1/admin/mcp; update its URL"},
		{"/loop", "502", "redirects"},
		{"http://[::1", "502", "coatcheck: work: upstream error: "},
	} {
		w := s.call(`{"id":1}`, "?to="+tc.to)
		if fmt.Sprint(w.Code) != tc.code || !strings.Contains(w.Body.String(), tc.body) || strings.Contains(w.Body.String(), "private") || strings.Contains(w.Body.String(), p.URL) || w.Header().Get("Location") != "" {
			t.Errorf("redirect to %s = %d %q, Location %q", tc.to, w.Code, w.Body, w.Header().Get("Location"))
		}
	}
}

// A server signed out answers 503 with the next step, not 401, which would
// start the harness's own sign-in.
func TestSignedOutSaysSignIn(t *testing.T) {
	p := newProvider(t, 3600, echo)
	s := signIn(t, p, &oauth2.Token{AccessToken: "good", RefreshToken: "refresh-0", TokenType: "Bearer", Expiry: time.Now().Add(time.Hour)})
	if err := s.auth.SignOut(s.id); err != nil {
		t.Fatal(err)
	}
	if w := s.call(`{}`, ""); w.Code != http.StatusServiceUnavailable || w.Body.String() != "coatcheck: work: not signed in; next: coatcheck sign-in --server work\n" {
		t.Fatalf("call = %d %q", w.Code, w.Body)
	}
}

// An unreachable upstream's error names neither its URL nor the query.
func TestUpstreamErrorKeepsTheQuery(t *testing.T) {
	p := newProvider(t, 3600, echo)
	s := signIn(t, p, &oauth2.Token{AccessToken: "revoked", RefreshToken: "refresh-0", TokenType: "Bearer", Expiry: time.Now().Add(time.Hour)})
	p.Close()
	w := s.call(`{}`, "?key=private")
	if w.Code != 502 || strings.Contains(w.Body.String(), "private") || strings.Contains(w.Body.String(), "://") {
		t.Fatalf("call = %d %q", w.Code, w.Body)
	}
}

// restart is the proxy after a restart: a new manager on the same files.
func (s *signedIn) restart(t *testing.T, p *provider) *signedIn {
	t.Helper()
	cfg := &config.Config{Listen: config.DefaultListen}
	if _, err := cfg.ReplaceServer("work", &config.Server{URL: p.URL + "/mcp"}, nil); err != nil {
		t.Fatal(err)
	}
	cfg.Server("work").ID = s.id
	m := auth.NewManager("http://"+cfg.Listen+"/oauth/callback", s.store)
	m.Configure(map[string]string{s.id: p.URL + "/mcp"})
	mux := http.NewServeMux()
	mux.Handle("/v1/mcp/{server}", &proxy.Proxy{Config: func() *config.Config { return cfg }, Auth: m})
	return &signedIn{mux, strings.TrimPrefix(cfg.Endpoint(cfg.Server("work")), "http://"+cfg.Listen), m, s.store, s.dir, s.id}
}

// ended checks that calls get 503 with why the sign-in ended, as status
// shows it, without asking the token endpoint, before and after a restart.
func ended(t *testing.T, p *provider, s *signedIn, cause, detail string) {
	t.Helper()
	refreshes := p.refreshed()
	for _, s := range []*signedIn{s, s.restart(t, p)} {
		for range 3 {
			if w := s.call(`{}`, ""); w.Code != http.StatusServiceUnavailable || w.Body.String() != "coatcheck: work: "+cause+": "+detail+"; next: coatcheck sign-in --server work\n" {
				t.Fatalf("call = %d %s", w.Code, w.Body)
			}
		}
		signedIn, refused, err := s.auth.State(s.id)
		if signedIn || err != nil || refused == nil || refused.Cause != cause || refused.Detail != detail {
			t.Fatalf("State = %v %#v %v", signedIn, refused, err)
		}
	}
	if n := p.refreshed(); n != refreshes {
		t.Fatalf("%d more refreshes, want none", n-refreshes)
	}
}

// A token that expires with no refresh token ends the sign-in.
func TestExpiryWithoutRefreshTokenNeedsSignIn(t *testing.T) {
	t.Run("at start", func(t *testing.T) {
		p := newProvider(t, 3600, echo)
		p.valid["once"] = true
		s := signIn(t, p, &oauth2.Token{AccessToken: "once", TokenType: "Bearer", Expiry: time.Unix(1, 0)})
		ended(t, p, s, "sign-in expired", "no refresh token")
	})
	t.Run("while running", func(t *testing.T) {
		p := newProvider(t, 3600, echo)
		p.valid["once"] = true
		// oauth2 treats a token as expired 10 seconds early.
		expiry := time.Now().Add(12 * time.Second)
		s := signIn(t, p, &oauth2.Token{AccessToken: "once", TokenType: "Bearer", Expiry: expiry})
		if w := s.call(`{}`, ""); w.Code != 200 {
			t.Fatalf("call before expiry = %d %s", w.Code, w.Body)
		}
		for time.Until(expiry) > 10*time.Second {
			time.Sleep(10 * time.Millisecond)
		}
		ended(t, p, s, "sign-in expired", "no refresh token")
	})
}

// A server that rejects a token just renewed has its 401 passed on, after
// one refresh however many calls it rejects at once, and no more until the
// backoff ends. The sign-in is kept, and nothing about it is saved.
func TestRejectedRenewedTokenIsBackedOff(t *testing.T) {
	p := newProvider(t, 3600, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
		w.WriteHeader(401)
	})
	s := signIn(t, p, &oauth2.Token{AccessToken: "revoked", RefreshToken: "refresh-0", TokenType: "Bearer", Expiry: time.Now().Add(time.Hour)})
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if w := s.call(`{}`, ""); w.Code != 401 || w.Header().Get("WWW-Authenticate") != "" {
				t.Errorf("call = %d, challenge %q", w.Code, w.Header().Get("WWW-Authenticate"))
			}
		})
	}
	wg.Wait()
	for range 3 {
		if w := s.call(`{}`, ""); w.Code != 401 {
			t.Fatalf("call = %d %s", w.Code, w.Body)
		}
	}
	if n := p.refreshed(); n != 1 {
		t.Fatalf("%d refreshes, want 1", n)
	}
	if signedIn, why, err := s.auth.State(s.id); !signedIn || err != nil || why == nil || why.Line() != "renewing: server rejected a renewed token" {
		t.Fatalf("State = %v %#v %v", signedIn, why, err)
	}
	if saved, _ := s.store.Load(s.id); saved == nil || saved.Refused != nil || saved.Token.RefreshToken != "refresh-1" {
		t.Fatalf("saved %+v", saved)
	}
	if signedIn, _, _ := s.restart(t, p).auth.State(s.id); !signedIn {
		t.Fatal("not signed in after a restart")
	}
}

// One call the server answers 401 whatever the token leaves the sign-in
// working for the others, with or without a refresh token.
func TestOneRejectedCallKeepsTheSignIn(t *testing.T) {
	for refreshToken, refreshes := range map[string]int{"refresh-0": 1, "": 0} {
		t.Run(fmt.Sprintf("%d refreshes", refreshes), func(t *testing.T) {
			p := newProvider(t, 3600, refuseOn("refuse"))
			p.valid["good"] = true
			s := signIn(t, p, &oauth2.Token{AccessToken: "good", RefreshToken: refreshToken, TokenType: "Bearer", Expiry: time.Now().Add(time.Hour)})
			if w := s.call(`{}`, "?refuse"); w.Code != 401 {
				t.Fatalf("refused call = %d %s", w.Code, w.Body)
			}
			for _, s := range []*signedIn{s, s.restart(t, p)} {
				for range 2 {
					if w := s.call(`{}`, ""); w.Code != 200 {
						t.Fatalf("call = %d %s", w.Code, w.Body)
					}
				}
				if signedIn, why, _ := s.auth.State(s.id); !signedIn || why != nil {
					t.Fatalf("State = %v %#v", signedIn, why)
				}
			}
			if n := p.refreshed(); n != refreshes {
				t.Fatalf("%d refreshes, want %d", n, refreshes)
			}
		})
	}
}

// A renewal the token endpoint fails keeps the token, and the calls after
// it get the server's 401 without asking the token endpoint again.
func TestFailedRenewalBacksOff(t *testing.T) {
	p := newProvider(t, 3600, echo)
	p.down = true
	s := signIn(t, p, &oauth2.Token{AccessToken: "revoked", RefreshToken: "refresh-0", TokenType: "Bearer", Expiry: time.Now().Add(time.Hour)})
	for i, want := range []int{502, 401, 401} {
		if w := s.call(`{}`, ""); w.Code != want {
			t.Fatalf("call %d = %d %s, want %d", i, w.Code, w.Body, want)
		}
	}
	if signedIn, why, _ := s.auth.State(s.id); !signedIn || why == nil || !strings.HasPrefix(why.Line(), "renewing: sign-in renewal failed") {
		t.Fatalf("State = %v %#v", signedIn, why)
	}
	if n := p.refreshed(); n != 1 {
		t.Fatalf("%d refreshes, want 1", n)
	}
}

// A renewed token the server took and then revoked is not renewed again
// until the wait is over: its 401 is passed on.
func TestRevokedAgainWaits(t *testing.T) {
	p := newProvider(t, 3600, echo)
	s := signIn(t, p, &oauth2.Token{AccessToken: "revoked", RefreshToken: "refresh-0", TokenType: "Bearer", Expiry: time.Now().Add(time.Hour)})
	if w := s.call(`{}`, ""); w.Code != 200 {
		t.Fatalf("call after revocation = %d %s", w.Code, w.Body)
	}
	p.mu.Lock()
	delete(p.valid, "access-1")
	p.mu.Unlock()
	if w := s.call(`{}`, ""); w.Code != 401 {
		t.Fatalf("call after a second revocation = %d %s", w.Code, w.Body)
	}
	if n := p.refreshed(); n != 1 {
		t.Fatalf("%d refreshes, want 1", n)
	}
}

// A tool the server always answers 401, called between calls that work,
// renews once, and status settles: calls that work do not reset the wait.
func TestMixedCallsRenewOnce(t *testing.T) {
	p := newProvider(t, 3600, refuseOn("refuse"))
	p.valid["good"] = true
	s := signIn(t, p, &oauth2.Token{AccessToken: "good", RefreshToken: "refresh-0", TokenType: "Bearer", Expiry: time.Now().Add(time.Hour)})
	var shown []bool
	for range 10 {
		if w := s.call(`{}`, ""); w.Code != 200 {
			t.Fatalf("call = %d %s", w.Code, w.Body)
		}
		if w := s.call(`{}`, "?refuse"); w.Code != 401 {
			t.Fatalf("refused call = %d %s", w.Code, w.Body)
		}
		signedIn, _, _ := s.auth.State(s.id)
		shown = append(shown, signedIn)
	}
	for range 10 {
		s.call(`{}`, "?refuse")
	}
	if n := p.refreshed(); n != 1 {
		t.Fatalf("%d refreshes, want 1", n)
	}
	for i, signedIn := range shown[1:] {
		if !signedIn {
			t.Fatalf("status after pair %d: not signed in, %v", i+2, shown)
		}
	}
}

// Calls at once, half to a tool the server always answers 401, renew once.
func TestConcurrentMixedCallsRenewOnce(t *testing.T) {
	p := newProvider(t, 3600, refuseOn("refuse"))
	p.valid["good"] = true
	s := signIn(t, p, &oauth2.Token{AccessToken: "good", RefreshToken: "refresh-0", TokenType: "Bearer", Expiry: time.Now().Add(time.Hour)})
	for range 3 {
		var wg sync.WaitGroup
		for range 20 {
			wg.Go(func() { s.call(`{}`, "") })
			wg.Go(func() { s.call(`{}`, "?refuse") })
		}
		wg.Wait()
	}
	if n := p.refreshed(); n != 1 {
		t.Fatalf("%d refreshes, want 1", n)
	}
	if w := s.call(`{}`, ""); w.Code != 200 {
		t.Fatalf("call = %d %s", w.Code, w.Body)
	}
}

// refuseOn answers 401 to calls with query, and echoes the rest.
func refuseOn(query string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Has(query) {
			w.WriteHeader(401)
			return
		}
		echo(w, r)
	}
}

// A server slow to take a renewed token answers the first call with 401
// and the next with 200, after one refresh.
func TestLateServerKeepsTheSignIn(t *testing.T) {
	var mu sync.Mutex
	seen := map[string]bool{}
	p := newProvider(t, 3600, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		first := !seen[r.Header.Get("Authorization")]
		seen[r.Header.Get("Authorization")] = true
		mu.Unlock()
		if first {
			w.WriteHeader(401)
			return
		}
		echo(w, r)
	})
	s := signIn(t, p, &oauth2.Token{AccessToken: "revoked", RefreshToken: "refresh-0", TokenType: "Bearer", Expiry: time.Now().Add(time.Hour)})
	for i, want := range []int{401, 200, 200} {
		if w := s.call(`{}`, ""); w.Code != want {
			t.Fatalf("call %d = %d %s, want %d", i, w.Code, w.Body, want)
		}
	}
	if signedIn, why, _ := s.auth.State(s.id); !signedIn || why != nil {
		t.Fatalf("State = %v %#v", signedIn, why)
	}
	if n := p.refreshed(); n != 1 {
		t.Fatalf("%d refreshes, want 1", n)
	}
}

// A refused refresh stays refused after a restart.
func TestRefusalSurvivesRestart(t *testing.T) {
	p := newProvider(t, 3600, echo)
	p.refuse = true
	s := signIn(t, p, &oauth2.Token{AccessToken: "old", RefreshToken: "refresh-0", TokenType: "Bearer", Expiry: time.Unix(1, 0)})
	s.call(`{}`, "")
	ended(t, p, s, "sign-in expired", "invalid_grant")
}

// Only an OAuth error response refuses a refresh. Any other answer, as a
// proxy's 403 page or a 404 during a deploy, is retried, and the sign-in
// stays, also after a restart.
func TestOnlyOAuthErrorsEndASignIn(t *testing.T) {
	page := "<html>Forbidden</html>"
	for _, tc := range []struct {
		name string
		answer
		ends string // the refusal's detail, or "" if it is retried
	}{
		{"403 page", answer{403, "text/html", page}, ""},
		{"404 page", answer{404, "text/html", page}, ""},
		{"400 page", answer{400, "text/html", page}, ""},
		{"403 with a code", answer{403, "application/json", `{"error":"invalid_grant"}`}, ""},
		{"400 temporarily_unavailable", answer{400, "application/json", `{"error":"temporarily_unavailable"}`}, ""},
		{"400 invalid_grant", answer{400, "application/json", `{"error":"invalid_grant"}`}, "invalid_grant"},
		{"401 invalid_client", answer{401, "application/json", `{"error":"invalid_client"}`}, "invalid_client"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newProvider(t, 3600, echo)
			p.answers = []answer{tc.answer}
			s := signIn(t, p, &oauth2.Token{AccessToken: "old", RefreshToken: "refresh-0", TokenType: "Bearer", Expiry: time.Unix(1, 0)})
			if tc.ends != "" {
				if w := s.call(`{}`, ""); w.Code != http.StatusServiceUnavailable {
					t.Fatalf("refused call = %d %s", w.Code, w.Body)
				}
				ended(t, p, s, "sign-in expired", tc.ends)
				return
			}
			if w := s.call(`{}`, ""); w.Code != 502 {
				t.Fatalf("call = %d %s", w.Code, w.Body)
			}
			if signedIn, why, _ := s.auth.State(s.id); !signedIn || why == nil || !strings.HasPrefix(why.Line(), "renewing: ") {
				t.Fatalf("State = %v %#v", signedIn, why)
			}
			if w := s.call(`{}`, ""); w.Code != 200 {
				t.Fatalf("call after the endpoint recovered = %d %s", w.Code, w.Body)
			}
			again := s.restart(t, p)
			if w := again.call(`{}`, ""); w.Code != 200 {
				t.Fatalf("call after a restart = %d %s", w.Code, w.Body)
			}
			if signedIn, why, _ := again.auth.State(s.id); !signedIn || why != nil {
				t.Fatalf("State after a restart = %v %#v", signedIn, why)
			}
		})
	}
}

// A daemon that stops during a refresh waits for its answer and saves the
// new refresh token, which the old one was traded for. Calls after the stop
// start no refresh.
func TestCloseSavesARefreshInFlight(t *testing.T) {
	p := newProvider(t, 3600, echo)
	p.hold = make(chan struct{})
	var release sync.Once
	t.Cleanup(func() { release.Do(func() { close(p.hold) }) })
	s := signIn(t, p, &oauth2.Token{AccessToken: "old", RefreshToken: "refresh-0", TokenType: "Bearer", Expiry: time.Unix(1, 0)})
	called := make(chan int)
	go func() { called <- s.call(`{}`, "").Code }()
	for p.refreshed() == 0 {
		time.Sleep(time.Millisecond)
	}
	closed := make(chan error)
	go func() { closed <- s.auth.Close(context.Background()) }()
	select {
	case err := <-closed:
		t.Fatalf("Close returned before the refresh was answered: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	release.Do(func() { close(p.hold) })
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
	<-called
	if saved, _ := s.store.Load(s.id); saved == nil || saved.Token.RefreshToken != "refresh-1" {
		t.Fatalf("saved %+v", saved)
	}
	if w := s.restart(t, p).call(`{}`, ""); w.Code != 200 {
		t.Fatalf("call after a restart = %d %s", w.Code, w.Body)
	}
}

// After Close, a call starts no refresh.
func TestNoRefreshAfterClose(t *testing.T) {
	p := newProvider(t, 3600, echo)
	s := signIn(t, p, &oauth2.Token{AccessToken: "old", RefreshToken: "refresh-0", TokenType: "Bearer", Expiry: time.Unix(1, 0)})
	if err := s.auth.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if w := s.call(`{}`, ""); w.Code != 502 || p.refreshed() != 0 {
		t.Fatalf("call after Close = %d %s, %d refreshes", w.Code, w.Body, p.refreshed())
	}
}

// Close gives up on a refresh that is never answered once its context ends.
func TestCloseIsBounded(t *testing.T) {
	p := newProvider(t, 3600, echo)
	p.hold = make(chan struct{})
	t.Cleanup(func() { close(p.hold) })
	s := signIn(t, p, &oauth2.Token{AccessToken: "old", RefreshToken: "refresh-0", TokenType: "Bearer", Expiry: time.Unix(1, 0)})
	go s.call(`{}`, "")
	for p.refreshed() == 0 {
		time.Sleep(time.Millisecond)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := s.auth.Close(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Close = %v", err)
	}
}

// A refreshed token that cannot be saved is still used, and saved on the
// next call once the store works again. Status says it is not saved.
func TestUnsavedTokenIsUsed(t *testing.T) {
	p := newProvider(t, 3600, echo)
	s := signIn(t, p, &oauth2.Token{AccessToken: "old", RefreshToken: "refresh-0", TokenType: "Bearer", Expiry: time.Unix(1, 0)})
	dir := s.dir
	os.Chmod(dir, 0o500)
	t.Cleanup(func() { os.Chmod(dir, 0o700) })
	if w := s.call(`{}`, ""); w.Code != 200 {
		t.Fatalf("call = %d %s", w.Code, w.Body)
	}
	if signedIn, why, err := s.auth.State(s.id); !signedIn || err != nil || why == nil || why.Cause != "could not save the sign-in" {
		t.Fatalf("State = %v %#v %v", signedIn, why, err)
	}
	os.Chmod(dir, 0o700)
	if w := s.call(`{}`, ""); w.Code != 200 {
		t.Fatalf("call = %d %s", w.Code, w.Body)
	}
	if signedIn, why, _ := s.auth.State(s.id); !signedIn || why != nil {
		t.Fatalf("State after the save = %v %#v", signedIn, why)
	}
	if saved, _ := s.store.Load(s.id); saved == nil || saved.Token.RefreshToken != "refresh-1" {
		t.Fatalf("saved %+v", saved)
	}
}

// A failed refresh is logged once, by the server's name, with the error
// code but not the authorization server's own text.
func TestRefreshFailureIsLoggedByName(t *testing.T) {
	var logged bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	p := newProvider(t, 3600, echo)
	p.answers = []answer{{403, "application/json", `{"error":"invalid_grant","error_description":"private-provider-text"}`}}
	s := signIn(t, p, &oauth2.Token{AccessToken: "old", RefreshToken: "refresh-0", TokenType: "Bearer", Expiry: time.Unix(1, 0)})
	for range 3 {
		s.call(`{}`, "")
	}
	var failed []string
	for _, line := range strings.Split(logged.String(), "\n") {
		if strings.Contains(line, "refresh failed") {
			failed = append(failed, line)
		}
	}
	if len(failed) != 1 || !strings.Contains(failed[0], "server=work ") || !strings.Contains(failed[0], "invalid_grant") || strings.Contains(logged.String(), "private-provider-text") {
		t.Fatalf("log: %s", logged.String())
	}
}
