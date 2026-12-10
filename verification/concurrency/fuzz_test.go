// Package concurrency drives config changes, hand edits, sign-outs, reloads,
// restarts and proxy requests against one in-process server while a scripted
// Keychain holds, fails and refuses calls. After every step, the config and
// state on disk, the config in memory, the Keychain and the status API must
// agree: a server keeps its sign-in unless a saved change signed it out, every
// sign-in the state refers to belongs to that server, no other sign-in is
// reachable, and only a change to what the config declares rewrites its file.
package concurrency

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"maps"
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

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/server"
	"github.com/campfireshuffle/coatcheck/internal/vault"
	"github.com/zalando/go-keyring"
	"golang.org/x/oauth2"
)

var soak = flag.Duration("concurrency-soak", 0, "run fresh seeds for this long")

var errLocked = errors.New("keychain locked")

// keychain is an in-memory Keychain that can hold the nth call, fail the nth
// call of one kind, and refuse to delete one item.
type keychain struct {
	mu       sync.Mutex
	items    map[string]string
	calls    map[string]int
	failKind string
	failAt   int
	keep     string
	stuck    string // refuses every Delete until changed
	holdAt   int
	held     chan struct{}
	release  chan struct{}
	released bool
	failed   int
}

func newKeychain() *keychain {
	k := &keychain{items: map[string]string{}}
	k.arm("", 0, "", 0)
	return k
}

// arm counts calls from now: call holdAt waits for unhold, the failAt-th call
// of failKind fails, and every Delete of keep fails.
func (k *keychain) arm(failKind string, failAt int, keep string, holdAt int) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.calls, k.failKind, k.failAt, k.keep, k.holdAt, k.failed = map[string]int{}, failKind, failAt, keep, holdAt, 0
	k.held, k.release, k.released = make(chan struct{}), make(chan struct{}), false
}

func (k *keychain) unhold() {
	k.mu.Lock()
	defer k.mu.Unlock()
	if !k.released {
		k.released = true
		close(k.release)
	}
}

func (k *keychain) call(kind, user string) bool {
	k.mu.Lock()
	k.calls[""]++
	k.calls[kind]++
	fail := kind == k.failKind && k.calls[kind] == k.failAt || kind == "Delete" && (user == k.keep || user == k.stuck)
	hold := k.calls[""] == k.holdAt
	if fail {
		k.failed++
	}
	held, release := k.held, k.release
	k.mu.Unlock()
	if hold {
		close(held)
		<-release
	}
	return fail
}

func (k *keychain) Get(_, user string) (string, error) {
	if k.call("Get", user) {
		return "", errLocked
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	v, ok := k.items[user]
	if !ok {
		return "", keyring.ErrNotFound
	}
	return v, nil
}

func (k *keychain) Set(_, user, value string) error {
	if k.call("Set", user) {
		return errLocked
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	k.items[user] = value
	return nil
}

func (k *keychain) Delete(_, user string) error {
	if k.call("Delete", user) {
		return errLocked
	}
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

func (k *keychain) snapshot() map[string]string {
	k.mu.Lock()
	defer k.mu.Unlock()
	out := map[string]string{}
	for key, v := range k.items {
		out[key] = v
	}
	return out
}

// authority issues one-use refresh tokens and one-second access tokens bound
// to the upstream origin that issued them. Each sign-in is its own grant.
type authority struct {
	mu     sync.Mutex
	seq    int
	latest map[string]string // grant -> newest refresh token
	owner  map[string]string // refresh token -> grant
	access map[string]string // access token -> origin
	reused []string
}

func (a *authority) issue(key, origin string) *oauth2.Token {
	a.seq++
	at, rt := fmt.Sprintf("access-%d", a.seq), fmt.Sprintf("refresh-%d", a.seq)
	a.latest[key], a.owner[rt], a.access[at] = rt, key, origin
	return &oauth2.Token{AccessToken: at, RefreshToken: rt, TokenType: "Bearer", Expiry: time.Now().Add(time.Second)}
}

// session signs client (a server ID) in to origin as grant.
func (a *authority) session(grant, client, origin string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := &vault.Session{ResourceOrigin: origin, ClientID: client, TokenURL: origin + "/token", AuthStyle: oauth2.AuthStyleInParams, Token: a.issue(grant, origin)}
	raw, _ := json.Marshal(s)
	return string(raw)
}

func (a *authority) upstream(t *testing.T) string {
	var origin string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/token":
			r.ParseForm()
			rt := r.Form.Get("refresh_token")
			key := a.owner[rt]
			if key == "" || a.latest[key] != rt {
				a.reused = append(a.reused, rt)
				w.WriteHeader(http.StatusBadRequest)
				fmt.Fprint(w, `{"error":"invalid_grant"}`)
				return
			}
			tok := a.issue(key, origin)
			json.NewEncoder(w).Encode(map[string]any{"access_token": tok.AccessToken, "refresh_token": tok.RefreshToken, "token_type": "Bearer", "expires_in": 1})
		case "/mcp":
			if a.access[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")] != origin {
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
	signedIn  map[string]string // the model: server ID -> credential
	seq       int
	log       []string
}

func newHarness(t *testing.T, seed int64) *harness {
	h := &harness{
		t:         t,
		rng:       rand.New(rand.NewSource(seed)),
		path:      filepath.Join(t.TempDir(), "config.toml"),
		keychain:  newKeychain(),
		authority: &authority{latest: map[string]string{}, owner: map[string]string{}, access: map[string]string{}},
		signedIn:  map[string]string{},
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

// origins maps each server's ID to its origin.
func origins(cfg *config.Config) map[string]string {
	out := map[string]string{}
	for _, srv := range cfg.Servers {
		out[srv.ID] = vault.Origin(srv.URL)
	}
	return out
}

// references maps each server's ID to the credential the state names for it.
func references(cfg *config.Config) map[string]string {
	out := map[string]string{}
	for _, srv := range cfg.Servers {
		if srv.Credential != "" {
			out[srv.ID] = srv.Credential
		}
	}
	return out
}

// store saves a session for key under a new credential, as sign-in does
// before it commits.
func (h *harness) store(key, origin string) string {
	id := vault.NewID()
	h.keychain.mu.Lock()
	h.keychain.items[id] = h.authority.session(id, key, origin)
	h.keychain.mu.Unlock()
	return id
}

// entries is the saved state, including servers the config no longer has.
func (h *harness) entries() map[string]string {
	dir, err := config.StateDir(h.path)
	if err != nil {
		h.fail("state dir: %v", err)
	}
	st, err := config.ReadState(dir)
	if err != nil {
		h.fail("read state: %v", err)
	}
	return st.Credentials
}

func (h *harness) stateFile() string {
	dir, _ := config.StateDir(h.path)
	raw, _ := os.ReadFile(filepath.Join(dir, "state.json"))
	return string(raw)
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
// file, as a hand edit or a pull would, and reloads. Its sign-in stays in the
// state until the next save.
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
	state := h.stateFile()
	h.reopen()
	if h.stateFile() != state {
		h.fail("a restart after a hand edit changed the state")
	}
}

// restart signs in every server, as a person would, sometimes leaves a
// sign-in that never committed, then starts a new server. Neither writes
// the config file.
func (h *harness) restart() {
	before := h.configFile()
	defer func() {
		if after := h.configFile(); after != before {
			h.fail("signing in and restarting rewrote the config:\n%s", after)
		}
	}()
	cfg := h.load()
	for _, srv := range cfg.Servers {
		if h.signedIn[srv.ID] == "" {
			srv.Credential = h.store(srv.ID, vault.Origin(srv.URL))
			h.signedIn[srv.ID] = srv.Credential
		}
	}
	if err := cfg.Save(h.path); err != nil {
		h.fail("save: %v", err)
	}
	if keys := slices.Sorted(maps.Keys(origins(cfg))); len(keys) > 0 && h.rng.Intn(3) == 0 {
		key := keys[h.rng.Intn(len(keys))]
		h.note("  uncommitted sign-in %s", h.store(key, origins(cfg)[key]))
	}
	h.reopen()
}

// reopen starts a new server on the same config and Keychain.
func (h *harness) reopen() {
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

// A change is one admin tool call.
type change struct{ name, tool, args, server, key string }

// next picks a change to the current config.
func (h *harness) next(cfg *config.Config) change {
	pick := func(n int) int { return h.rng.Intn(n) }
	url := func() string { return h.upstreams[pick(2)] }
	other := func(srv *config.Server) string { return h.upstreams[(slices.Index(h.upstreams, srv.URL)+1)%2] }
	if len(cfg.Servers) == 0 {
		h.seq++
		return change{"add", "set_server", fmt.Sprintf(`{"name":"n%d","url":%q,"profiles":%s}`, h.seq, url(), h.someProfilesJSON(cfg)), "", ""}
	}
	srv := cfg.Servers[pick(len(cfg.Servers))]
	profile := ""
	if len(cfg.Profiles) > 0 {
		profile = cfg.Profiles[pick(len(cfg.Profiles))].Name
	}
	switch pick(8) {
	case 0:
		if len(cfg.Servers) < 4 {
			h.seq++
			return change{"add", "set_server", fmt.Sprintf(`{"name":"n%d","url":%q,"profiles":%s}`, h.seq, url(), h.someProfilesJSON(cfg)), "", ""}
		}
		return change{"remove", "remove_server", fmt.Sprintf(`{"server":%q}`, srv.Name), srv.Name, ""}
	case 1:
		return change{"retarget", "set_server", fmt.Sprintf(`{"server":%q,"url":%q}`, srv.Name, other(srv)), srv.Name, ""}
	case 2:
		return change{"replace", "set_server", fmt.Sprintf(`{"server":%q,"url":%q,"profiles":%s}`, srv.Name, url(), h.someProfilesJSON(cfg)), srv.Name, ""}
	case 3:
		return change{"remove", "remove_server", fmt.Sprintf(`{"server":%q}`, srv.Name), srv.Name, ""}
	case 4:
		if profile != "" && pick(2) == 0 {
			return change{"tag", "link", fmt.Sprintf(`{"server":%q,"profile":%q,"unlink":%t}`, srv.Name, profile, pick(2) == 0), srv.Name, srv.ID}
		}
		return change{"tag", "set_server", fmt.Sprintf(`{"server":%q,"profiles":%s}`, srv.Name, h.someProfilesJSON(cfg)), srv.Name, srv.ID}
	case 5:
		if len(cfg.Profiles) < 4 || profile == "" {
			h.seq++
			return change{"new profile", "set_profile", fmt.Sprintf(`{"name":"q%d"}`, h.seq), "", ""}
		}
		return change{"drop profile", "remove_profile", fmt.Sprintf(`{"profile":%q}`, profile), profile, ""}
	case 6:
		return change{"sign out", "sign_out", fmt.Sprintf(`{"server":%q}`, srv.Name), srv.Name, srv.ID}
	default:
		if len(cfg.Servers) < 4 {
			return change{"duplicate", "duplicate_server", fmt.Sprintf(`{"server":%q}`, srv.Name), srv.Name, ""}
		}
		return change{"sign out", "sign_out", fmt.Sprintf(`{"server":%q}`, srv.Name), srv.Name, srv.ID}
	}
}

// step applies one change, or a restart, while the Keychain holds and fails
// seeded calls and refuses to delete one item for a while, and sends requests
// and reloads while the call is held.
func (h *harness) step(i int) {
	h.annotate()
	items := h.keychain.snapshot()
	if h.rng.Intn(12) == 0 {
		h.dropByHand(i)
		h.deletedOnly(items, nil)
		h.check()
		return
	}
	cfg := h.load()
	before, state, entries := h.configFile(), h.stateFile(), h.entries()
	if h.rng.Intn(10) == 0 {
		h.keychain.mu.Lock()
		h.keychain.stuck = ""
		if ids := slices.Sorted(maps.Keys(h.keychain.items)); len(ids) > 0 && h.rng.Intn(2) == 0 {
			h.keychain.stuck = ids[h.rng.Intn(len(ids))]
		}
		h.note("%d stuck=%s", i, h.keychain.stuck)
		h.keychain.mu.Unlock()
	}
	if h.rng.Intn(4) == 0 {
		if h.rng.Intn(2) == 0 {
			h.note("%d restart", i)
			h.restart()
		} else {
			// A restart without signing in shows what the new server makes reachable.
			failKind, failAt := []string{"Get", "Delete", "Set"}[h.rng.Intn(3)], h.rng.Intn(3)
			h.note("%d reopen fail=%s#%d", i, failKind, failAt)
			h.keychain.arm(failKind, failAt, "", 0)
			h.reopen()
			h.keychain.arm("", 0, "", 0)
		}
		h.deletedOnly(items, nil)
		h.check()
		return
	}
	c := h.next(cfg)
	failKind, failAt, holdAt := []string{"Get", "Set", "Delete"}[h.rng.Intn(3)], h.rng.Intn(4), 1+h.rng.Intn(4)
	keep := ""
	if ids := slices.Sorted(maps.Values(references(cfg))); len(ids) > 0 && h.rng.Intn(2) == 0 {
		failAt, keep = 0, ids[h.rng.Intn(len(ids))]
	}
	readOnly := h.rng.Intn(10) == 0
	h.note("%d %s %s fail=%s#%d keep=%s hold=%d readonly=%v", i, c.tool, c.args, failKind, failAt, keep, holdAt, readOnly)
	if readOnly {
		os.Chmod(filepath.Dir(h.path), 0o500)
	}
	h.keychain.arm(failKind, failAt, keep, holdAt)
	done := make(chan int, 1)
	go func() { done <- h.tool(c.tool, c.args) }()
	var others sync.WaitGroup
	var code int
	select {
	case code = <-done:
	case <-h.keychain.held:
		h.alongside(cfg, c.server, &others)
		h.keychain.unhold()
		code = h.within("the change", func() int { return <-done })
	}
	h.within("requests sent alongside", func() int { others.Wait(); return 0 })
	failed := h.keychain.failed
	h.keychain.arm("", 0, "", 0)
	os.Chmod(filepath.Dir(h.path), 0o700)
	h.note("  = %d", code)
	if code >= 500 && !readOnly {
		h.fail("the Keychain failed a change (%d); only saving the config or state may", code)
	}
	if code >= 300 && (h.configFile() != before || h.stateFile() != state) {
		h.fail("a failed change (%d) changed the saved config or state", code)
	}
	if c.name == "sign out" && h.configFile() != before {
		h.fail("%s rewrote the config:\n%s", c.name, h.configFile())
	}
	if code < 300 {
		saved := h.load()
		for id := range h.entries() {
			if saved.Server(id) == nil {
				h.fail("a saved change kept the sign-in of %s, which the config no longer has", id)
			}
		}
	}
	if c.name == "drop profile" && code < 300 {
		after := h.load()
		for _, srv := range cfg.Servers {
			if after.Server(srv.ID) == nil {
				h.fail("dropping profile %s deleted server %s", c.server, srv.Name)
			}
		}
	}
	if c.name == "tag" && code < 300 {
		if after := references(h.load())[c.key]; after != references(cfg)[c.key] {
			h.fail("tagging %s changed its sign-in from %q to %q", c.server, references(cfg)[c.key], after)
		}
	}
	if c.name == "sign out" && code < 300 {
		if references(h.load())[c.key] != "" {
			h.fail("sign-out kept the reference to %s", c.key)
		}
	}
	var dropped []string
	if code < 300 {
		after := slices.Collect(maps.Values(h.entries()))
		for _, id := range entries {
			if !slices.Contains(after, id) {
				dropped = append(dropped, id)
			}
		}
	}
	h.deletedOnly(items, dropped)
	if failed == 0 {
		h.keychain.mu.Lock()
		stuck := h.keychain.stuck
		h.keychain.mu.Unlock()
		left := h.keychain.snapshot()
		for _, id := range dropped {
			if left[id] != "" && id != stuck {
				h.fail("a saved change dropped %s but the Keychain keeps it", id)
			}
		}
	}
	h.check()
}

// deletedOnly asserts that the Keychain lost no item since items except the
// ones a saved change dropped, so nothing deletes sign-ins it never referred to.
func (h *harness) deletedOnly(items map[string]string, dropped []string) {
	left := h.keychain.snapshot()
	for id := range items {
		if left[id] == "" && !slices.Contains(dropped, id) {
			h.fail("the Keychain lost %s, which this change never referred to", id)
		}
	}
}

// alongside sends a request to one server and maybe to every server the
// change names, and reads the status, while a Keychain call is held, and gives them a moment to reach the
// Keychain or a lock.
func (h *harness) alongside(cfg *config.Config, focus string, wg *sync.WaitGroup) {
	var paths, focused []string
	for _, srv := range cfg.Servers {
		paths = append(paths, endpoint(cfg, srv))
		if focus != "" && (srv.Name == focus || slices.ContainsFunc(cfg.ProfilesOf(srv), func(id string) bool { return cfg.Profile(id).Name == focus })) {
			focused = append(focused, endpoint(cfg, srv))
		}
	}
	finished := make(chan struct{}, len(paths)+3)
	started := 0
	run := func(f func()) {
		started++
		wg.Go(func() { f(); finished <- struct{}{} })
	}
	if h.rng.Intn(2) == 0 {
		// In-flight refreshes save again, which would hide a lost sign-in.
		focused = nil
	}
	if len(paths) > 0 {
		focused = append(focused, paths[h.rng.Intn(len(paths))])
	}
	for _, path := range focused {
		run(func() { h.ping(path) })
	}
	run(func() { h.tool("status", "{}") })
	// A request blocked on a lock never reaches the Keychain; this bounded wait
	// only decides when to release the held call, never what to assert.
	settle := time.After(10 * time.Millisecond)
	for range started {
		select {
		case <-finished:
		case <-settle:
			return
		}
	}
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

// check asserts that disk, memory, Keychain and status agree with the model.
func (h *harness) check() {
	cfg := h.load()
	configured, refs := origins(cfg), references(cfg)
	for key, id := range h.signedIn {
		if refs[key] != id {
			if refs[key] != "" {
				h.fail("%s refers to %s; it signed in as %s", key, refs[key], id)
			}
			delete(h.signedIn, key) // a saved change signed it out
		}
	}
	for key, id := range refs {
		if h.signedIn[key] != id {
			h.fail("%s refers to %s, which it never signed in as", key, id)
		}
	}
	// The Keychain is checked first: requests below may refresh and save again.
	items := h.keychain.snapshot()
	for key, id := range refs {
		var s vault.Session
		if err := json.Unmarshal([]byte(items[id]), &s); err != nil || s.ResourceOrigin != configured[key] {
			h.fail("sign-in %s of %s is gone from the Keychain", id, key)
		}
		if s.ClientID != key {
			h.fail("%s refers to %s, the sign-in of %s", key, id, s.ClientID)
		}
	}
	if unavailable(h.status()) {
		// A failed read is reported until the next change retries it.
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
	items = h.keychain.snapshot()
	for key, id := range h.signedIn {
		var s vault.Session
		json.Unmarshal([]byte(items[id]), &s)
		h.authority.mu.Lock()
		latest := h.authority.latest[id]
		h.authority.mu.Unlock()
		if s.Token == nil || s.Token.RefreshToken != latest {
			h.fail("stored session for %s does not hold the newest refresh token %s", key, latest)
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
