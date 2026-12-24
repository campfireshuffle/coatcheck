package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/vault"
	"github.com/zalando/go-keyring"
	"golang.org/x/oauth2"
)

// rotating is an upstream and its token endpoint, which takes each refresh
// token once. A refresh waits for hold.
type rotating struct {
	*httptest.Server
	hold      chan struct{}
	refreshed chan struct{} // closed when the first refresh arrives

	mu    sync.Mutex
	seq   int
	valid map[string]bool // refresh and access tokens
}

func newRotating(t *testing.T) *rotating {
	r := &rotating{hold: make(chan struct{}), refreshed: make(chan struct{}), valid: map[string]bool{"refresh-0": true}}
	var once sync.Once
	r.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/token" {
			req.ParseForm()
			once.Do(func() { close(r.refreshed) })
			<-r.hold
			r.mu.Lock()
			defer r.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			if rt := req.PostForm.Get("refresh_token"); !r.valid[rt] {
				w.WriteHeader(400)
				fmt.Fprint(w, `{"error":"invalid_grant"}`)
				return
			}
			delete(r.valid, req.PostForm.Get("refresh_token"))
			r.seq++
			r.valid[fmt.Sprintf("access-%d", r.seq)], r.valid[fmt.Sprintf("refresh-%d", r.seq)] = true, true
			fmt.Fprintf(w, `{"access_token":"access-%d","refresh_token":"refresh-%d","token_type":"Bearer","expires_in":3600}`, r.seq, r.seq)
			return
		}
		r.mu.Lock()
		ok := r.valid[strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer ")]
		r.mu.Unlock()
		if !ok {
			w.Header().Set("WWW-Authenticate", "Bearer")
			w.WriteHeader(401)
			return
		}
		fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":{}}`)
	}))
	t.Cleanup(r.Close)
	return r
}

// start runs serve until the returned stop, which waits for it to return.
func start(t *testing.T) (address string, stop func() error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serve(ctx) }()
	path, _ := config.Path()
	for address == "" {
		raw, _ := os.ReadFile(config.DaemonFile(path))
		address = strings.TrimSpace(string(raw))
		time.Sleep(5 * time.Millisecond)
	}
	return address, func() error { cancel(); return <-done }
}

// A daemon stopped during a refresh saves the refresh token it was given
// for the one the token endpoint retired, so it is signed in after a restart.
func TestStopDuringRefreshKeepsTheSignIn(t *testing.T) {
	keyring.MockInit()
	up := newRotating(t)
	var release sync.Once
	t.Cleanup(func() { release.Do(func() { close(up.hold) }) })
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	free.Close()
	cfg := &config.Config{Listen: free.Addr().String()}
	if _, err := cfg.ReplaceServer("work", &config.Server{URL: up.URL + "/mcp"}, nil); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	t.Setenv("COATCHECK_CONFIG", path)
	srv := cfg.Servers[0]
	session := vault.NewSession(&oauth2.Config{Endpoint: oauth2.Endpoint{TokenURL: up.URL + "/token", AuthStyle: oauth2.AuthStyleInParams}},
		&oauth2.Token{AccessToken: "old", RefreshToken: "refresh-0", TokenType: "Bearer", Expiry: time.Unix(1, 0)})
	session.ResourceOrigin = vault.Origin(up.URL)
	if err := vault.NewStore(config.Sessions(path)).Save(srv.ID, session); err != nil {
		t.Fatal(err)
	}
	endpoint := strings.TrimPrefix(cfg.Endpoint(srv), "http://"+cfg.Listen)
	call := func(address string) (int, error) {
		resp, err := http.Post("http://"+address+endpoint, "application/json", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
		if err != nil {
			return 0, err
		}
		resp.Body.Close()
		return resp.StatusCode, nil
	}

	// The call waits for its refresh, so stopping gives up on its answer
	// at once; what still waits is the refresh.
	previous := answerWait
	answerWait = 10 * time.Millisecond
	t.Cleanup(func() { answerWait = previous })
	address, stop := start(t)
	go call(address)
	<-up.refreshed
	stopped := make(chan error, 1)
	go func() { stopped <- stop() }()
	select {
	case err := <-stopped:
		t.Fatalf("serve returned during a refresh: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	release.Do(func() { close(up.hold) })
	if err := <-stopped; err != nil {
		t.Fatal(err)
	}

	address, stop = start(t)
	defer stop()
	if code, err := call(address); code != 200 {
		t.Fatalf("call after a restart = %d %v", code, err)
	}
}

// A daemon on every address records 127.0.0.1, so the CLI and export reach it there.
func TestServeOnEveryAddress(t *testing.T) {
	keyring.MockInit()
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	free.Close()
	_, port, _ := net.SplitHostPort(free.Addr().String())
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := (&config.Config{Listen: "0.0.0.0:" + port}).Save(path); err != nil {
		t.Fatal(err)
	}
	t.Setenv("COATCHECK_CONFIG", path)
	address, stop := start(t)
	defer stop()
	if address != "127.0.0.1:"+port {
		t.Fatalf("daemon file = %q", address)
	}
	if out, err := runCLI(t, "status", "--json"); err != nil || !strings.Contains(out, `"listen": "0.0.0.0:`+port+`"`) {
		t.Fatalf("status: %v\n%s", err, out)
	}
}

// A call in flight when the daemon stops gets an answer that says so, a
// proxied call as a 503 and an admin call as a tool error, before the
// daemon closes the connection.
func TestStopAnswersCallsInFlight(t *testing.T) {
	keyring.MockInit()
	release := make(chan struct{})
	arrived := make(chan string, 16)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		arrived <- r.Method + " " + r.URL.Path + " " + string(body)
		<-release
	}))
	t.Cleanup(up.Close)
	t.Cleanup(func() { close(release) })
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	free.Close()
	cfg := &config.Config{Listen: free.Addr().String()}
	if _, err := cfg.ReplaceServer("work", &config.Server{URL: up.URL + "/mcp"}, nil); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	t.Setenv("COATCHECK_CONFIG", path)
	address, stop := start(t)
	post := func(path, body string) (int, string) {
		req, _ := http.NewRequest("POST", "http://"+address+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return 0, err.Error()
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(raw)
	}
	type answer struct {
		status int
		body   string
	}
	proxied, admin := make(chan answer, 1), make(chan answer, 1)
	go func() {
		status, body := post(strings.TrimPrefix(cfg.Endpoint(cfg.Servers[0]), "http://"+cfg.Listen), `{"jsonrpc":"2.0","id":7,"method":"ping"}`)
		proxied <- answer{status, body}
	}()
	go func() {
		status, body := post("/v1/admin/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"sign_in","arguments":{"server":"work"}}}`)
		admin <- answer{status, body}
	}()
	// The daemon's own check sends one initialize and the sign-in another,
	// which waits on the upstream, so it never opens a browser.
	for pinged, initializes := false, 0; !pinged || initializes < 2; {
		select {
		case got := <-arrived:
			pinged = pinged || strings.Contains(got, `"method":"ping"`)
			if strings.Contains(got, `"method":"initialize"`) {
				initializes++
			}
		case <-time.After(10 * time.Second):
			t.Fatal("the calls never reached the upstream")
		}
	}
	stopped := make(chan error, 1)
	go func() { stopped <- stop() }()
	const want = "shutting down; try again once it restarts"
	if got := <-proxied; got.status != http.StatusServiceUnavailable || got.body != "coatcheck: "+want+"\n" {
		t.Errorf("proxied call = %d %q", got.status, got.body)
	}
	var res struct {
		Result struct {
			IsError bool
			Content []struct{ Text string }
		}
	}
	if got := <-admin; got.status != http.StatusOK || json.Unmarshal([]byte(got.body), &res) != nil || !res.Result.IsError || len(res.Result.Content) != 1 || res.Result.Content[0].Text != want {
		t.Errorf("admin call = %d %s", got.status, got.body)
	}
	select {
	case err := <-stopped:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(answerWait):
		t.Fatal("serve still stopping")
	}
}
