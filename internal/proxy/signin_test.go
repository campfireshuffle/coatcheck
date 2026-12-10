package proxy_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zalando/go-keyring"
	"golang.org/x/oauth2"

	"github.com/campfireshuffle/coatcheck/internal/activity"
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

func (p *provider) token(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	p.mu.Lock()
	defer p.mu.Unlock()
	p.refreshes++
	w.Header().Set("Content-Type", "application/json")
	rt := r.PostForm.Get("refresh_token")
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
	id       string
	log      *activity.Log
}

func signIn(t *testing.T, p *provider, tok *oauth2.Token) *signedIn {
	t.Helper()
	keyring.MockInit()
	cfg := &config.Config{Listen: config.DefaultListen}
	if err := cfg.SetServer("work", "x", p.URL+"/mcp"); err != nil {
		t.Fatal(err)
	}
	srv := cfg.Server("work")
	store := vault.NewStore(t.TempDir())
	session := vault.NewSession(&oauth2.Config{ClientID: "client", Endpoint: oauth2.Endpoint{TokenURL: p.URL + "/token", AuthStyle: oauth2.AuthStyleInParams}}, tok)
	session.ResourceOrigin = vault.Origin(p.URL)
	if err := store.Save(srv.ID, session); err != nil {
		t.Fatal(err)
	}
	m := auth.NewManager("http://"+cfg.Listen+"/v1/oauth/callback", store)
	m.Configure(map[string]string{srv.ID: srv.URL})
	log := activity.NewLog(100)
	mux := http.NewServeMux()
	mux.Handle("/v1/mcp/{server}", &proxy.Proxy{Config: func() *config.Config { return cfg }, Auth: m, Log: log, Now: time.Now})
	return &signedIn{mux, strings.TrimPrefix(cfg.Endpoint(srv), "http://"+cfg.Listen), m, store, srv.ID, log}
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
