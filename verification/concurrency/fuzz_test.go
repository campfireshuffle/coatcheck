// Package concurrency drives config changes, sign-outs, hand edits, restarts
// and proxy requests against one in-process server while a refresh is held in
// flight and files or the Keychain fail. After every step the config on disk,
// the config in memory, the session files and the status must agree with the
// model: a server keeps its sign-in unless a saved change signed it out,
// every file of a server the config has holds that server's newest refresh
// token, no file is deleted but by sign-out or removal, and only a change to
// what the config declares rewrites the config file.
package concurrency

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
	"uuid"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/server"
	"github.com/campfireshuffle/coatcheck/internal/vault"
	"github.com/zalando/go-keyring"
	"golang.org/x/oauth2"
)

var soak = flag.Duration("concurrency-soak", 0, "run fresh seeds for this long")

var errLocked = errors.New("keychain locked")

// keychain is an in-memory Keychain that can be locked.
type keychain struct {
	mu     sync.Mutex
	items  map[string]string
	locked bool
}

func (k *keychain) lock(locked bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.locked = locked
}

func (k *keychain) Get(_, user string) (string, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.locked {
		return "", errLocked
	}
	v, ok := k.items[user]
	if !ok {
		return "", keyring.ErrNotFound
	}
	return v, nil
}

func (k *keychain) Set(_, user, value string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.locked {
		return errLocked
	}
	k.items[user] = value
	return nil
}

func (k *keychain) Delete(_, user string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if _, ok := k.items[user]; !ok {
		return keyring.ErrNotFound
	}
	delete(k.items, user)
	return nil
}

func (k *keychain) DeleteAll(string) error { return errors.New("not supported") }

// Error lets run.sh's go-keyring copy take k as its mock: that copy delegates
// to a mock error that is itself a Keychain.
func (k *keychain) Error() string { return "scripted keychain" }

func install(t *testing.T, k *keychain) {
	t.Helper()
	keyring.MockInitWithError(k)
	t.Cleanup(keyring.MockInit)
	if keyring.Set("coatcheck", "probe", "1") != nil || keyring.Delete("coatcheck", "probe") != nil {
		t.Fatal("run this package through verification/concurrency/run.sh")
	}
}

// gate holds one token request until it is released.
type gate struct {
	held, release chan struct{}
	once          sync.Once
}

func (g *gate) open() { g.once.Do(func() { close(g.release) }) }

// authority issues one-use refresh tokens and one-second access tokens, which
// oauth2 counts as expired, bound to the upstream origin that issued them.
// When mixed, every other token lives an hour. Each sign-in is its own grant.
type authority struct {
	mu     sync.Mutex
	seq    int
	latest map[string]string      // grant -> newest refresh token
	owner  map[string]string      // refresh token -> grant
	access map[string]string      // access token -> origin
	grant  map[string]string      // access token -> grant
	reject map[string]int         // grant -> how many more calls the upstream rejects
	expiry map[string]time.Time   // grant -> when its newest access token expires
	renews map[string][]time.Time // grant -> refreshes of a token that had not expired, since the daemon started
	reused []string
	gate   *gate // the next token request waits on it
	mixed  bool
}

func (a *authority) issue(grant, origin string) *oauth2.Token {
	a.seq++
	at, rt := fmt.Sprintf("access-%d", a.seq), fmt.Sprintf("refresh-%d", a.seq)
	a.latest[grant], a.owner[rt], a.access[at], a.grant[at] = rt, grant, origin, grant
	life := time.Second
	if a.mixed && a.seq%2 == 0 {
		life = time.Hour
	}
	a.expiry[grant] = time.Now().Add(life)
	return &oauth2.Token{AccessToken: at, RefreshToken: rt, TokenType: "Bearer", Expiry: a.expiry[grant]}
}

// session signs server id in to origin as a new grant, which it returns.
func (a *authority) session(id, origin string) (*vault.Session, string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	grant := fmt.Sprintf("grant-%d", a.seq)
	return &vault.Session{ResourceOrigin: origin, ClientID: id, TokenURL: origin + "/token", AuthStyle: oauth2.AuthStyleInParams, Token: a.issue(grant, origin)}, grant
}

// hold makes the next token request wait until the gate opens.
func (a *authority) hold() *gate {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.gate = &gate{held: make(chan struct{}), release: make(chan struct{})}
	return a.gate
}

func (a *authority) unhold() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.gate = nil
}

func (a *authority) upstream(t *testing.T) string {
	var origin string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/token":
			a.mu.Lock()
			g := a.gate
			a.gate = nil
			a.mu.Unlock()
			if g != nil {
				close(g.held)
				<-g.release
			}
			a.mu.Lock()
			defer a.mu.Unlock()
			r.ParseForm()
			rt := r.Form.Get("refresh_token")
			grant := a.owner[rt]
			if grant == "" || a.latest[grant] != rt {
				a.reused = append(a.reused, rt)
				w.WriteHeader(http.StatusBadRequest)
				fmt.Fprint(w, `{"error":"invalid_grant"}`)
				return
			}
			if time.Until(a.expiry[grant]) > time.Minute {
				a.renews[grant] = append(a.renews[grant], time.Now()) // only a 401 renews such a token
			}
			tok := a.issue(grant, origin)
			json.NewEncoder(w).Encode(map[string]any{"access_token": tok.AccessToken, "refresh_token": tok.RefreshToken, "token_type": "Bearer", "expires_in": int(time.Until(tok.Expiry).Round(time.Second).Seconds())})
		case "/mcp":
			a.mu.Lock()
			defer a.mu.Unlock()
			at := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			if grant := a.grant[at]; a.reject[grant] > 0 {
				a.reject[grant]--
				w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			if a.access[at] != origin {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":{}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	origin = vault.Origin(srv.URL)
	return srv.URL + "/mcp"
}

type harness struct {
	t         *testing.T
	rng       *rand.Rand
	path      string
	keychain  *keychain
	authority *authority
	upstreams []string
	handler   http.Handler
	signedIn  map[string]string // the model: server ID -> grant
	kept      map[string]bool   // files of servers the config no longer has
	seq       int
	log       []string
}

func newHarness(t *testing.T, seed int64) *harness {
	h := &harness{
		t:         t,
		rng:       rand.New(rand.NewSource(seed)),
		path:      filepath.Join(t.TempDir(), "config.toml"),
		keychain:  &keychain{items: map[string]string{}},
		authority: &authority{latest: map[string]string{}, owner: map[string]string{}, access: map[string]string{}, grant: map[string]string{}, reject: map[string]int{}, expiry: map[string]time.Time{}, renews: map[string][]time.Time{}},
		signedIn:  map[string]string{},
		kept:      map[string]bool{},
	}
	install(t, h.keychain)
	h.upstreams = []string{h.authority.upstream(t), h.authority.upstream(t)}
	cfg, err := config.Load(h.path)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		if _, err := cfg.SetProfile(fmt.Sprintf("p%d", i), config.Profile{}); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 3 {
		if _, err := cfg.ReplaceServer(fmt.Sprintf("s%d", i), &config.Server{URL: h.upstreams[i%2]}, h.someProfiles(cfg)); err != nil {
			t.Fatal(err)
		}
	}
	if err := cfg.Save(h.path); err != nil {
		t.Fatal(err)
	}
	h.restart()
	return h
}

// someProfiles picks any number of the profiles, possibly none.
func (h *harness) someProfiles(cfg *config.Config) []string {
	names := []string{}
	for _, p := range cfg.Profiles {
		if h.rng.Intn(2) == 0 {
			names = append(names, p.Name)
		}
	}
	return names
}

func (h *harness) someProfilesJSON(cfg *config.Config) string {
	raw, _ := json.Marshal(h.someProfiles(cfg))
	return string(raw)
}

func (h *harness) load() *config.Config {
	cfg, err := config.Load(h.path)
	if err != nil {
		h.fail("load config: %v", err)
	}
	return cfg
}

// store reads the session files as a fresh daemon would.
func (h *harness) store() *vault.Store { return vault.NewStore(config.Sessions(h.path)) }

func (h *harness) sessions() string { return config.Sessions(h.path) }

// signIn writes a sign-in for server id at origin, as sign-in does.
func (h *harness) signIn(id, origin string) string {
	session, grant := h.authority.session(id, origin)
	if err := h.store().Save(id, session); err != nil {
		h.fail("sign in: %v", err)
	}
	return grant
}

func (h *harness) configFile() string {
	raw, _ := os.ReadFile(h.path)
	return string(raw)
}

// annotate adds a comment by hand, which changes nothing the config declares,
// so a write that was not a user change shows.
func (h *harness) annotate() {
	if body := h.configFile(); !strings.HasPrefix(body, "#") {
		os.WriteFile(h.path, []byte("# by hand\n"+body), 0o600)
	}
}

// dropByHand removes one server and its mentions in profiles from the config
// file, as a hand edit or a pull would, then restarts or lets the running
// daemon apply it with the next change. Its file is kept.
func (h *harness) dropByHand(i int) {
	cfg := h.load()
	if len(cfg.Servers) < 2 {
		return
	}
	srv := cfg.Servers[h.rng.Intn(len(cfg.Servers))]
	h.note("%d drop by hand: %s", i, srv.Name)
	var kept []string
	for _, block := range strings.SplitAfter(h.configFile(), "\n\n") {
		if !strings.Contains(block, "[[servers]]") || !strings.Contains(block, srv.ID) {
			kept = append(kept, block)
		}
	}
	body := strings.Join(kept, "")
	for _, mention := range []string{`"` + srv.ID + `", `, `, "` + srv.ID + `"`, `"` + srv.ID + `"`} {
		body = strings.ReplaceAll(body, mention, "")
	}
	os.WriteFile(h.path, []byte(body), 0o600)
	if h.signedIn[srv.ID] != "" {
		h.kept[srv.ID] = true
	}
	delete(h.signedIn, srv.ID)
	if h.rng.Intn(2) == 0 {
		h.note("  applied by a change")
		h.tool("set_profile", `{"name":"by-hand"}`)
		h.tool("remove_profile", `{"profile":"by-hand"}`)
		return
	}
	h.reopen()
	if h.configFile() != body {
		h.fail("a restart after a hand edit rewrote the config")
	}
}

// restart signs in every server, as a person would, sometimes leaves the file
// of a server no config has, then starts a new daemon. Neither writes the
// config file.
func (h *harness) restart() {
	before := h.configFile()
	defer func() {
		if after := h.configFile(); after != before {
			h.fail("signing in and restarting rewrote the config:\n%s", after)
		}
	}()
	for _, srv := range h.load().Servers {
		if h.signedIn[srv.ID] == "" {
			h.signedIn[srv.ID] = h.signIn(srv.ID, vault.Origin(srv.URL))
		}
	}
	if h.rng.Intn(3) == 0 {
		orphan := uuid.NewV7().String()
		h.note("  orphan %s", orphan)
		h.signIn(orphan, vault.Origin(h.upstreams[0]))
		h.kept[orphan] = true
	}
	h.reopen()
}

// reopen starts a new daemon on the same config, files and Keychain.
func (h *harness) reopen() {
	h.authority.mu.Lock()
	clear(h.authority.renews)
	h.authority.mu.Unlock()
	h.handler = server.New(h.path, h.load(), nil).Handler()
}

// tool calls an admin tool: 204 when it succeeds, 400 when it says why not.
func (h *harness) tool(name, args string) int {
	w := h.request("POST", "/v1/admin/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"`+name+`","arguments":`+args+`}}`)
	var out struct{ Result struct{ IsError bool } }
	switch {
	case w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil:
		return w.Code
	case out.Result.IsError:
		return http.StatusBadRequest
	}
	return http.StatusNoContent
}

func (h *harness) request(method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://"+config.DefaultListen+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	w := httptest.NewRecorder()
	h.handler.ServeHTTP(w, r)
	return w
}

func endpoint(cfg *config.Config, srv *config.Server) string {
	return strings.TrimPrefix(cfg.Endpoint(srv), "http://"+cfg.Listen)
}

func (h *harness) ping(path string) int {
	return h.request("POST", path, `{"jsonrpc":"2.0","id":1,"method":"ping"}`).Code
}

// A change is one admin tool call. key is the server it is about, if any.
type change struct{ name, tool, args, server, key, url string }

// next picks a change to the current config.
func (h *harness) next(cfg *config.Config) change {
	pick := func(n int) int { return h.rng.Intn(n) }
	url := func() string { return h.upstreams[pick(2)] }
	other := func(srv *config.Server) string { return h.upstreams[(slices.Index(h.upstreams, srv.URL)+1)%2] }
	add := func() change {
		h.seq++
		return change{"add", "set_server", fmt.Sprintf(`{"name":"n%d","url":%q,"profiles":%s}`, h.seq, url(), h.someProfilesJSON(cfg)), "", "", ""}
	}
	if len(cfg.Servers) == 0 {
		return add()
	}
	srv := cfg.Servers[pick(len(cfg.Servers))]
	profile := ""
	if len(cfg.Profiles) > 0 {
		profile = cfg.Profiles[pick(len(cfg.Profiles))].Name
	}
	remove := change{"remove", "remove_server", fmt.Sprintf(`{"server":%q}`, srv.Name), srv.Name, srv.ID, ""}
	signOut := change{"sign out", "sign_out", fmt.Sprintf(`{"server":%q}`, srv.Name), srv.Name, srv.ID, ""}
	switch pick(8) {
	case 0:
		if len(cfg.Servers) < 4 {
			return add()
		}
		return remove
	case 1:
		to := other(srv)
		return change{"retarget", "set_server", fmt.Sprintf(`{"server":%q,"url":%q}`, srv.Name, to), srv.Name, srv.ID, to}
	case 2:
		to := url()
		return change{"replace", "set_server", fmt.Sprintf(`{"server":%q,"url":%q,"profiles":%s}`, srv.Name, to, h.someProfilesJSON(cfg)), srv.Name, srv.ID, to}
	case 3:
		return remove
	case 4:
		if profile != "" && pick(2) == 0 {
			return change{"tag", "link", fmt.Sprintf(`{"server":%q,"profile":%q,"unlink":%t}`, srv.Name, profile, pick(2) == 0), srv.Name, srv.ID, ""}
		}
		return change{"tag", "set_server", fmt.Sprintf(`{"server":%q,"profiles":%s}`, srv.Name, h.someProfilesJSON(cfg)), srv.Name, srv.ID, ""}
	case 5:
		if len(cfg.Profiles) < 4 || profile == "" {
			h.seq++
			return change{"new profile", "set_profile", fmt.Sprintf(`{"name":"q%d"}`, h.seq), "", "", ""}
		}
		return change{"drop profile", "remove_profile", fmt.Sprintf(`{"profile":%q}`, profile), profile, "", ""}
	case 6:
		return signOut
	default:
		if len(cfg.Servers) < 4 {
			return change{"duplicate", "duplicate_server", fmt.Sprintf(`{"server":%q}`, srv.Name), srv.Name, srv.ID, ""}
		}
		return signOut
	}
}

// step applies one change, a restart or a hand edit. A change may run while
// a refresh of its server is held in flight, while other requests run, and
// while the config folder or the session files cannot be written.
func (h *harness) step(i int) {
	h.annotate()
	if h.rng.Intn(10) == 0 {
		h.upstream401(i)
		h.check()
		return
	}
	if h.rng.Intn(12) == 0 {
		h.dropByHand(i)
		h.check()
		return
	}
	if h.rng.Intn(4) == 0 {
		if h.rng.Intn(2) == 0 {
			h.note("%d restart", i)
			h.restart()
		} else {
			// A restart that cannot read the files shows them unavailable, never signed out.
			h.note("%d reopen locked", i)
			h.keychain.lock(true)
			h.reopen()
			h.keychain.lock(false)
		}
		h.check()
		return
	}
	cfg := h.load()
	before := h.configFile()
	c := h.next(cfg)
	readOnly, stuck := h.rng.Intn(10) == 0, h.rng.Intn(10) == 0
	inFlight := c.key != "" && h.signedIn[c.key] != "" && h.rng.Intn(2) == 0
	h.note("%d %s %s readonly=%v stuck=%v inflight=%v", i, c.tool, c.args, readOnly, stuck, inFlight)

	var held *gate
	var pinged chan int
	if inFlight {
		held = h.authority.hold()
		defer held.open()
		pinged = make(chan int, 1)
		path := endpoint(cfg, cfg.Server(c.key))
		go func() { pinged <- h.ping(path) }()
		select {
		case <-held.held:
		case code := <-pinged:
			pinged <- code // it never refreshed
			h.authority.unhold()
		}
	}
	if readOnly {
		os.Chmod(filepath.Dir(h.path), 0o500)
	}
	if stuck {
		os.Chmod(h.sessions(), 0o500)
	}
	var others sync.WaitGroup
	for _, srv := range cfg.Servers {
		if h.rng.Intn(3) == 0 {
			path := endpoint(cfg, srv)
			others.Go(func() { h.ping(path) })
		}
	}
	others.Go(func() { h.tool("status", "{}") })
	code := h.within("the change", func() int { return h.tool(c.tool, c.args) })
	os.Chmod(filepath.Dir(h.path), 0o700)
	os.Chmod(h.sessions(), 0o700)
	if pinged != nil {
		held.open()
		h.within("the request in flight", func() int { return <-pinged })
	}
	h.within("requests sent alongside", func() int { others.Wait(); return 0 })
	h.note("  = %d", code)

	if code >= 500 && !readOnly && !stuck {
		h.fail("a change failed (%d) with nothing refusing it", code)
	}
	if code >= 300 && h.configFile() != before {
		h.fail("a failed change (%d) changed the config", code)
	}
	if c.name == "sign out" && h.configFile() != before {
		h.fail("sign-out rewrote the config:\n%s", h.configFile())
	}
	if declared(h.load()) == declared(cfg) && h.configFile() != before {
		h.fail("%s declared nothing new but rewrote the config:\n%s", c.name, h.configFile())
	}
	if code >= 300 {
		h.check() // a refused change keeps every sign-in
		return
	}
	dropped := false
	switch c.name {
	case "sign out", "remove":
		dropped = h.signedIn[c.key] != ""
		delete(h.signedIn, c.key)
	case "retarget", "replace":
		if vault.Origin(c.url) != vault.Origin(cfg.Server(c.key).URL) {
			dropped = h.signedIn[c.key] != ""
			delete(h.signedIn, c.key)
		}
	case "drop profile":
		after := h.load()
		for _, srv := range cfg.Servers {
			if after.Server(srv.ID) == nil {
				h.fail("dropping profile %s deleted server %s", c.server, srv.Name)
			}
		}
	}
	// A saved change that cannot delete the file leaves it, never read again.
	if left := filepath.Join(h.sessions(), c.key); dropped && stuck && c.name != "sign out" {
		if _, err := os.Stat(left); err == nil {
			h.kept[c.key] = true
			h.check()
			delete(h.kept, c.key)
			os.Remove(left)
		}
	}
	h.check()
}

// upstream401 has the upstream answer 401 to a signed-in server, then to
// some of many calls at once. A revoked token is renewed and the call
// answered. A server that rejects the renewed token too gets its 401 passed
// on, without its challenge, and status shows the server not signed in
// until a token works again, which check asserts. Neither ends the sign-in,
// and a 401 renews at most once per wait, whatever other calls answer.
func (h *harness) upstream401(i int) {
	cfg := h.load()
	var signed []*config.Server
	for _, srv := range cfg.Servers {
		if h.signedIn[srv.ID] != "" {
			signed = append(signed, srv)
		}
	}
	if len(signed) == 0 {
		return
	}
	srv := signed[h.rng.Intn(len(signed))]
	grant, path := h.signedIn[srv.ID], endpoint(cfg, srv)
	a := h.authority
	a.mu.Lock()
	renews := a.renews[grant]
	waiting := len(renews) > 0 && time.Since(renews[len(renews)-1]) < firstWait
	a.mu.Unlock()
	switch {
	case waiting:
	case h.rng.Intn(2) == 0:
		h.note("%d revoke %s", i, srv.Name)
		a.mu.Lock()
		for at, g := range a.grant {
			if g == grant {
				delete(a.access, at)
			}
		}
		a.mu.Unlock()
		if code := h.ping(path); code != http.StatusOK {
			h.fail("%s answered %d after its token was revoked", srv.Name, code)
		}
	default:
		h.note("%d upstream rejects %s", i, srv.Name)
		a.mu.Lock()
		a.reject[grant] = 2 // the call and its retry with the renewed token
		a.mu.Unlock()
		w := h.request("POST", path, `{"jsonrpc":"2.0","id":1,"method":"ping"}`)
		if w.Code != http.StatusUnauthorized || w.Header().Get("WWW-Authenticate") != "" {
			h.fail("%s answered %d, challenge %q, while the upstream rejects it", srv.Name, w.Code, w.Header().Get("WWW-Authenticate"))
		}
		for _, st := range h.status().Servers {
			if st.ID == srv.ID && (!st.SignedIn || st.SignInError == nil || st.SignInError.Cause != "renewing") {
				h.fail("status shows %s as %v %+v while the upstream rejects it, want renewing", srv.Name, st.SignedIn, st.SignInError)
			}
		}
	}
	calls := 2 + h.rng.Intn(20)
	rejects := 1 + h.rng.Intn(calls) // every rejection meets a call
	h.note("%d upstream rejects %d of %d calls to %s", i, rejects, calls, srv.Name)
	a.mu.Lock()
	a.reject[grant] = rejects
	a.mu.Unlock()
	var wg sync.WaitGroup
	for range calls {
		wg.Go(func() {
			w := h.request("POST", path, `{"jsonrpc":"2.0","id":1,"method":"ping"}`)
			if w.Code != http.StatusOK && (w.Code != http.StatusUnauthorized || w.Header().Get("WWW-Authenticate") != "") {
				h.t.Errorf("%s answered %d, challenge %q", srv.Name, w.Code, w.Header().Get("WWW-Authenticate"))
			}
		})
	}
	h.within("calls the upstream rejects some of", func() int { wg.Wait(); return 0 })
	if h.t.Failed() {
		h.fail("a call failed")
	}
	// Every rejection met a call, so the next one works and ends any backoff.
	if code := h.ping(path); code != http.StatusOK {
		h.fail("%s answered %d after the upstream stopped rejecting it", srv.Name, code)
	}
	for _, st := range h.status().Servers {
		if st.ID == srv.ID && (!st.SignedIn || st.SignInError != nil) {
			h.fail("status shows %s as %v %+v once a token works", srv.Name, st.SignedIn, st.SignInError)
		}
	}
	h.renewedOncePerWait()
}

// firstWait is CoatCheck's shortest wait between renewals after a 401.
const firstWait = 30 * time.Second

// renewedOncePerWait asserts that no two renewals of a sign-in since the
// daemon started are closer than the shortest wait.
func (h *harness) renewedOncePerWait() {
	h.authority.mu.Lock()
	defer h.authority.mu.Unlock()
	for grant, times := range h.authority.renews {
		for i := 1; i < len(times); i++ {
			if gap := times[i].Sub(times[i-1]); gap < firstWait {
				h.fail("%s renewed %d times, %v apart", grant, len(times), gap)
			}
		}
	}
}

// declared is what cfg declares, in order.
func declared(cfg *config.Config) string {
	var b strings.Builder
	fmt.Fprintln(&b, cfg.Listen)
	for _, srv := range cfg.Servers {
		fmt.Fprintln(&b, srv.ID, srv.Name, srv.URL, srv.Dir, srv.Icon)
	}
	for _, p := range cfg.Profiles {
		fmt.Fprintln(&b, p.ID, p.Name, p.Icon, p.Servers)
	}
	return b.String()
}

func (h *harness) within(what string, f func() int) int {
	out := make(chan int, 1)
	go func() { out <- f() }()
	select {
	case v := <-out:
		return v
	case <-time.After(10 * time.Second):
		buf := make([]byte, 1<<20)
		h.fail("%s did not finish:\n%s", what, buf[:runtime.Stack(buf, true)])
		return 0
	}
}

type Status struct {
	Profiles []struct {
		ID      string   `json:"id"`
		Servers []string `json:"servers"`
	} `json:"profiles"`
	Servers []statusServer `json:"servers"`
}

type statusServer struct {
	ID          string   `json:"id"`
	URL         string   `json:"url"`
	Profiles    []string `json:"profiles"`
	SignedIn    bool     `json:"signedIn"`
	Unavailable string   `json:"unavailable"`
	SignInError *struct {
		Cause string `json:"cause"`
	} `json:"signInError"`
}

func (h *harness) status() Status {
	var out Status
	var response struct {
		Result struct{ StructuredContent json.RawMessage }
	}
	w := h.request("POST", "/v1/admin/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"status","arguments":{}}}`)
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		h.fail("status: %v", err)
	}
	if err := json.Unmarshal(response.Result.StructuredContent, &out); err != nil {
		h.fail("status: %v", err)
	}
	return out
}

func unavailable(st Status) bool {
	return slices.ContainsFunc(st.Servers, func(srv statusServer) bool { return srv.Unavailable != "" })
}

// check asserts that the config on disk and in memory, the files and the
// status agree with the model.
func (h *harness) check() {
	cfg := h.load()
	files, err := os.ReadDir(h.sessions())
	if err != nil && !os.IsNotExist(err) {
		h.fail("list files: %v", err)
	}
	for _, file := range files {
		id := file.Name()
		if strings.HasPrefix(id, ".") || h.kept[id] {
			continue
		}
		if srv := cfg.Server(id); srv == nil || srv.ID != id || srv.Dir != "" {
			h.fail("the file of %s, which the config does not have, is kept", id)
		}
		if h.signedIn[id] == "" {
			h.fail("%s has a file but signed out", id)
		}
	}
	for id := range h.kept {
		if _, err := os.Stat(filepath.Join(h.sessions(), id)); err != nil {
			h.fail("the file of %s, which only the config dropped, is gone: %v", id, err)
		}
	}
	for id := range h.signedIn {
		srv := cfg.Server(id)
		if srv == nil {
			h.fail("model: %s signed in but gone", id)
		}
		session, err := h.store().Load(id)
		if err != nil || session == nil || session.ClientID != id || session.ResourceOrigin != vault.Origin(srv.URL) {
			h.fail("the sign-in of %s is lost or not its own: %+v %v", srv.Name, session, err)
		}
	}
	if unavailable(h.status()) {
		// A failed read is reported until the next change reads again.
		h.tool("set_profile", `{"name":"retry"}`)
		h.tool("remove_profile", `{"profile":"retry"}`)
	}

	var disk, memory []string
	for _, srv := range cfg.Servers {
		disk = append(disk, srv.ID+" "+srv.URL+" "+strings.Join(cfg.ProfilesOf(srv), ","))
	}
	for _, p := range cfg.Profiles {
		disk = append(disk, p.ID+" "+strings.Join(p.Servers, ","))
	}
	st := h.status()
	for _, srv := range st.Servers {
		memory = append(memory, srv.ID+" "+srv.URL+" "+strings.Join(srv.Profiles, ","))
	}
	for _, p := range st.Profiles {
		memory = append(memory, p.ID+" "+strings.Join(p.Servers, ","))
	}
	sort.Strings(disk)
	sort.Strings(memory)
	if !slices.Equal(disk, memory) {
		h.fail("memory differs from disk:\n disk   %v\n memory %v", disk, memory)
	}

	for _, srv := range cfg.Servers {
		w := h.request("POST", endpoint(cfg, srv), `{"jsonrpc":"2.0","id":1,"method":"ping"}`)
		if (w.Code == http.StatusOK) != (h.signedIn[srv.ID] != "") {
			h.fail("%s answered %d %s; signed in %v", srv.Name, w.Code, w.Body, h.signedIn[srv.ID] != "")
		}
	}
	st = h.status()
	for _, srv := range st.Servers {
		if srv.Unavailable != "" || srv.SignedIn != (h.signedIn[srv.ID] != "") {
			h.fail("status of %s: signed in %v, unavailable %q; want signed in %v", srv.ID, srv.SignedIn, srv.Unavailable, h.signedIn[srv.ID] != "")
		}
	}
	for id, grant := range h.signedIn {
		session, _ := h.store().Load(id)
		h.authority.mu.Lock()
		latest := h.authority.latest[grant]
		h.authority.mu.Unlock()
		if session == nil || session.Token.RefreshToken != latest {
			h.fail("the file of %s does not hold the newest refresh token %s", id, latest)
		}
	}
	h.authority.mu.Lock()
	reused := slices.Clone(h.authority.reused)
	h.authority.mu.Unlock()
	if len(reused) > 0 {
		h.fail("refresh tokens presented again: %v", reused)
	}
}

func (h *harness) note(format string, args ...any) {
	h.log = append(h.log, fmt.Sprintf(format, args...))
}

func (h *harness) fail(format string, args ...any) {
	h.t.Helper()
	start := max(0, len(h.log)-12)
	h.t.Fatalf("%s\nlast steps:\n%s", fmt.Sprintf(format, args...), strings.Join(h.log[start:], "\n"))
}

func run(t *testing.T, seed int64, steps int) {
	h := newHarness(t, seed)
	h.authority.mixed = true
	for i := range steps {
		h.step(i)
	}
}

func TestSeeds(t *testing.T) {
	for _, seed := range []int64{1, 2, 3, 42, 20251208} {
		t.Run(fmt.Sprint(seed), func(t *testing.T) { run(t, seed, 1000) })
	}
}

func TestFreshSeeds(t *testing.T) {
	if *soak == 0 {
		t.Skip("set -concurrency-soak")
	}
	for end := time.Now().Add(*soak); time.Now().Before(end); {
		seed := time.Now().UnixNano()
		if !t.Run(fmt.Sprint(seed), func(t *testing.T) { run(t, seed, 1000) }) {
			return
		}
	}
}
