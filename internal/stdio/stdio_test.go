package stdio

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const serverID = "server-1"

var baseEnv = []string{"PATH=" + os.Getenv("PATH"), "BASE=login"}

func childSpec(mode string, env map[string]string) Spec {
	// Under -race a child would otherwise sleep a second as it exits.
	own := map[string]string{"TEST_CHILD": mode, "GORACE": "atexit_sleep_ms=0"}
	for k, v := range env {
		own[k] = v
	}
	self, _ := filepath.Abs(os.Args[0])
	return Spec{Name: "child", Command: "'" + self + "' -test.run=none", Env: own}
}

// harness is a host behind an HTTP endpoint, as CoatCheck serves it.
type harness struct {
	t    *testing.T
	host *Host
	url  string
}

func newHarness(t *testing.T, spec Spec, configure ...func(*Host)) *harness {
	t.Helper()
	h := New(func() []string { return baseEnv }, map[string]Spec{serverID: spec})
	<-h.Checked(serverID)
	for _, f := range configure {
		f(h)
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { h.ServeHTTP(w, r, serverID) }))
	t.Cleanup(func() {
		ts.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		h.Close(ctx)
	})
	return &harness{t, h, ts.URL}
}

type reply struct {
	status   int
	session  string
	body     string
	messages []map[string]any
}

// send posts one message, or sends method with no body, and reads every
// message the response carries.
func (c *harness) send(method, session, body string) reply {
	c.t.Helper()
	req, err := http.NewRequest(method, c.url, strings.NewReader(body))
	if err != nil {
		c.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if session != "" {
		req.Header.Set("Mcp-Session-Id", session)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		c.t.Fatal(err)
	}
	out := reply{status: resp.StatusCode, session: resp.Header.Get("Mcp-Session-Id"), body: string(raw)}
	if strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		lines := bufio.NewScanner(bytes.NewReader(raw))
		lines.Buffer(nil, 64<<20)
		for lines.Scan() {
			if data, ok := strings.CutPrefix(lines.Text(), "data: "); ok {
				var msg map[string]any
				if err := json.Unmarshal([]byte(data), &msg); err != nil {
					c.t.Fatal(err)
				}
				out.messages = append(out.messages, msg)
			}
		}
	}
	return out
}

const initializeBody = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`

func (c *harness) initialize() string {
	c.t.Helper()
	r := c.send("POST", "", initializeBody)
	if r.status != 200 || r.session == "" || len(r.messages) != 1 || r.messages[0]["result"] == nil {
		c.t.Fatalf("initialize: %d %q %s", r.status, r.session, r.body)
	}
	if r := c.send("POST", r.session, `{"jsonrpc":"2.0","method":"notifications/initialized"}`); r.status != 202 {
		c.t.Fatalf("initialized: %d %s", r.status, r.body)
	}
	return r.session
}

// call sends a request and returns its one response.
func (c *harness) call(session, body string) map[string]any {
	c.t.Helper()
	r := c.send("POST", session, body)
	if r.status != 200 || len(r.messages) != 1 {
		c.t.Fatalf("%s: %d %s", body, r.status, r.body)
	}
	return r.messages[0]
}

func tool(id int, name, arguments string) string {
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": "tools/call", "params": json.RawMessage(`{"name":"` + name + `","arguments":` + arguments + `}`)})
	return string(body)
}

func structured(t *testing.T, msg map[string]any) map[string]any {
	t.Helper()
	result, _ := msg["result"].(map[string]any)
	content, ok := result["structuredContent"].(map[string]any)
	if !ok {
		t.Fatalf("no structured content: %v", msg)
	}
	return content
}

// direct runs the same child over a CommandTransport and returns each
// request's response, decoded the same way.
func direct(t *testing.T, spec Spec, bodies []string) []map[string]any {
	t.Helper()
	h := New(func() []string { return baseEnv }, nil)
	cmd, err := h.command(spec)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := (&mcp.CommandTransport{Command: cmd}).Connect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ctx := context.Background()
	var out []map[string]any
	for _, body := range bodies {
		msg, err := jsonrpc.DecodeMessage([]byte(body))
		if err != nil {
			t.Fatal(err)
		}
		if err := conn.Write(ctx, msg); err != nil {
			t.Fatal(err)
		}
		if !msg.(*jsonrpc.Request).IsCall() {
			continue
		}
		answer, err := conn.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := jsonrpc.EncodeMessage(answer)
		var decoded map[string]any
		json.Unmarshal(raw, &decoded)
		out = append(out, decoded)
	}
	return out
}

// Every answer through the endpoint equals the child's own over a
// CommandTransport: unknown fields, _meta, error code and data, Unicode and a
// large message.
func TestFidelity(t *testing.T) {
	spec := childSpec("serve", nil)
	bodies := []string{
		initializeBody,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{"_meta":{"x-list":"ü"}}}`,
		`{"jsonrpc":"2.0","id":"three","method":"tools/call","params":{"name":"echo","arguments":{"text":"héllo 🧥 <&>","x-unknown":{"nested":[1,"二",null]}},"_meta":{"progressToken":7,"x-meta":"✓"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"fail","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"big","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"resources/read","params":{"uri":"file:///missing"}}`,
	}
	want := direct(t, spec, bodies)

	c := newHarness(t, spec)
	first := c.send("POST", "", bodies[0])
	got := first.messages
	for _, body := range bodies[1:] {
		r := c.send("POST", first.session, body)
		got = append(got, r.messages...)
	}
	if len(got) != len(want) {
		t.Fatalf("got %d answers, want %d", len(got), len(want))
	}
	for i := range want {
		if !reflect.DeepEqual(got[i], want[i]) {
			a, _ := json.Marshal(got[i])
			b, _ := json.Marshal(want[i])
			t.Errorf("answer %d differs:\n got %.300s\nwant %.300s", i, a, b)
		}
	}
	if fail := got[3]["error"].(map[string]any); fail["code"] != float64(-32042) || fail["data"] == nil {
		t.Errorf("error lost its code or data: %v", fail)
	}
}

// A go-sdk client that tries the sessionless protocol first gets a 400 and
// falls back to initialize.
func TestClientFallsBackToInitialize(t *testing.T) {
	c := newHarness(t, childSpec("serve", nil))
	if r := c.send("POST", "", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`); r.status != 400 {
		t.Fatalf("sessionless request: %d %s", r.status, r.body)
	}
	if r := c.send("GET", "", ""); r.status != 400 {
		t.Fatalf("GET without a session: %d", r.status)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: c.url, MaxRetries: -1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "echo", Arguments: map[string]string{"a": "b"}})
	if err != nil || res.Content[0].(*mcp.TextContent).Text != `{"a":"b"}` {
		t.Fatalf("call: %v %v", res, err)
	}
}

// Two sessions get two children with their own state, and the same request
// ids don't collide.
func TestSessionsAreIsolated(t *testing.T) {
	c := newHarness(t, childSpec("serve", nil))
	a, b := c.initialize(), c.initialize()
	var pids []any
	for _, session := range []string{a, b} {
		for want := 1; want <= 2; want++ {
			got := structured(t, c.call(session, tool(7, "count", "{}")))
			if got["count"] != float64(want) {
				t.Fatalf("session %s count %v, want %d", session, got["count"], want)
			}
			pids = append(pids, got["pid"])
		}
	}
	if pids[0] != pids[1] || pids[2] != pids[3] || pids[0] == pids[2] {
		t.Fatalf("pids %v: want one child per session", pids)
	}
}

// group starts a grandchild in a session and returns the child's pid and a
// channel closed when the grandchild is gone.
func group(t *testing.T, c *harness, session string, fifo string, arguments ...string) (int, <-chan struct{}) {
	t.Helper()
	gone := make(chan struct{})
	go func() {
		defer close(gone)
		f, err := os.Open(fifo)
		if err != nil {
			return
		}
		io.Copy(io.Discard, f) // EOF once the grandchild, the only writer, dies
		f.Close()
	}()
	got := structured(t, c.call(session, tool(8, "spawn", append(arguments, "{}")[0])))
	t.Cleanup(func() { syscall.Kill(int(got["grandchild"].(float64)), syscall.SIGKILL) })
	return int(got["pid"].(float64)), gone
}

// detached starts, from a session's child, a helper in the group or in a
// session of its own, which starts a sleep in a session of its own. It
// returns a channel closed when the sleep is gone.
func detached(t *testing.T, c *harness, session, fifo, where string) (int, <-chan struct{}) {
	t.Helper()
	got := structured(t, c.call(session, tool(8, "spawn", `{"detach":"`+where+`"}`)))
	t.Cleanup(func() { syscall.Kill(int(got["grandchild"].(float64)), syscall.SIGKILL) })
	return int(got["pid"].(float64)), sleeper(t, fifo)
}

// sleeper reads the pids on the FIFO's first line, which the test kills
// when it ends, and returns a channel closed when the first of them, the
// FIFO's only writer, is gone.
func sleeper(t *testing.T, fifo string) <-chan struct{} {
	t.Helper()
	f, err := os.Open(fifo)
	if err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(f).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range strings.Fields(line) {
		pid, _ := strconv.Atoi(field)
		t.Cleanup(func() { syscall.Kill(pid, syscall.SIGKILL) })
	}
	gone := make(chan struct{})
	go func() {
		defer close(gone)
		io.Copy(io.Discard, f)
		f.Close()
	}()
	return gone
}

func fifoSpec(t *testing.T) (Spec, string) {
	fifo := filepath.Join(t.TempDir(), "fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	return childSpec("serve", map[string]string{"FIFO": fifo}), fifo
}

func waitGone(t *testing.T, gone <-chan struct{}) {
	t.Helper()
	select {
	case <-gone:
	case <-time.After(10 * time.Second):
		t.Fatal("the grandchild still runs")
	}
}

func alive(pid int) bool { return syscall.Kill(pid, 0) == nil }

func TestStopsKillTheGroup(t *testing.T) {
	stops := map[string]func(c *harness, session string){
		"delete": func(c *harness, session string) {
			if r := c.send("DELETE", session, ""); r.status != 204 {
				t.Fatalf("DELETE: %d", r.status)
			}
		},
		"idle": func(c *harness, session string) {
			c.host.mu.Lock()
			s := c.host.programs[serverID].sessions[session]
			c.host.mu.Unlock()
			s.idle.Reset(0)
			// The end removes the session after joining the stopping group,
			// so the Wait below comes after that.
			deadline := time.Now().Add(10 * time.Second)
			for gone := false; !gone && time.Now().Before(deadline); runtime.Gosched() {
				c.host.mu.Lock()
				_, ok := c.host.programs[serverID].sessions[session]
				c.host.mu.Unlock()
				gone = !ok
			}
		},
		"config change": func(c *harness, session string) {
			spec := c.host.programs[serverID].spec
			spec.Env = map[string]string{"TEST_CHILD": "serve", "FIFO": spec.Env["FIFO"], "NEW": "1"}
			c.host.Configure(map[string]Spec{serverID: spec})
			c.host.stopping.Wait()
		},
		"removal": func(c *harness, session string) {
			c.host.Configure(nil)
			c.host.stopping.Wait()
		},
		"shutdown": func(c *harness, session string) {
			if err := c.host.Close(context.Background()); err != nil {
				t.Fatal(err)
			}
		},
	}
	// A grandchild in the group, or one level or two down in a session of
	// its own.
	starts := map[string]func(c *harness, session, fifo string) (int, <-chan struct{}){
		"": func(c *harness, session, fifo string) (int, <-chan struct{}) { return group(t, c, session, fifo) },
		", detached": func(c *harness, session, fifo string) (int, <-chan struct{}) {
			return detached(t, c, session, fifo, "own")
		},
		", detached deeper": func(c *harness, session, fifo string) (int, <-chan struct{}) {
			return detached(t, c, session, fifo, "group")
		},
	}
	for name, stop := range stops {
		for kind, start := range starts {
			t.Run(name+kind, func(t *testing.T) {
				spec, fifo := fifoSpec(t)
				c := newHarness(t, spec)
				session := c.initialize()
				pid, gone := start(c, session, fifo)
				stop(c, session)
				waitGone(t, gone)
				c.host.stopping.Wait()
				if alive(pid) {
					t.Fatalf("child %d still runs", pid)
				}
				if r := c.send("POST", session, tool(9, "count", "{}")); name != "shutdown" && r.status != 404 {
					t.Fatalf("after %s: %d %s", name, r.status, r.body)
				}
			})
		}
	}
}

// A call in flight when CoatCheck stops its session gets an error, which
// says when the whole host is stopping; a new session then gets it too.
func TestStopFailsCalls(t *testing.T) {
	for name, tc := range map[string]struct {
		stop func(*Host)
		want string
	}{
		"server removed": {func(h *Host) { h.Configure(nil) }, "coatcheck: child: stopped"},
		"host stopping":  {(*Host).Stop, "coatcheck: shutting down; try again once it restarts"},
	} {
		t.Run(name, func(t *testing.T) {
			spec, fifo := fifoSpec(t)
			c := newHarness(t, spec)
			session := c.initialize()
			answered := make(chan map[string]any)
			go func() { answered <- c.call(session, tool(2, "hang", "{}")) }()
			f, err := os.Open(fifo) // the call has reached the child
			if err != nil {
				t.Fatal(err)
			}
			f.Close()
			tc.stop(c.host)
			select {
			case got := <-answered:
				failure, _ := got["error"].(map[string]any)
				if msg, _ := failure["message"].(string); msg != tc.want {
					t.Fatalf("hang answered %v", got)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("the call hangs after its session stopped")
			}
			if name == "host stopping" {
				if r := c.send("POST", "", initializeBody); r.status != 503 || r.body != tc.want+"\n" {
					t.Fatalf("new session: %d %s", r.status, r.body)
				}
			}
		})
	}
}

// A session that idles out as the host closes is either ended by Close or
// by its timer, and Close waits for it.
func TestIdleAtClose(t *testing.T) {
	c := newHarness(t, childSpec("serve", nil))
	session := c.initialize()
	c.host.mu.Lock()
	c.host.programs[serverID].sessions[session].idle.Reset(0)
	waiting := waitLocking("stdio.(*Host).expire(", "stdio.(*Host).end(")
	c.host.mu.Unlock()
	if !waiting {
		t.Fatal("the timer never fired")
	}
	if err := c.host.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// waitLocking reports whether, within 10 seconds, a goroutine running one
// of these functions waits for a mutex.
func waitLocking(functions ...string) bool {
	buf := make([]byte, 1<<20)
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); runtime.Gosched() {
		for _, g := range strings.Split(string(buf[:runtime.Stack(buf, true)]), "\n\n") {
			if strings.Contains(g, "[sync.Mutex.Lock") && slices.ContainsFunc(functions, func(f string) bool { return strings.Contains(g, f) }) {
				return true
			}
		}
	}
	return false
}

// Requests keep a session alive past the idle timeout; without them it ends.
func TestRequestsResetIdle(t *testing.T) {
	spec, fifo := fifoSpec(t)
	c := newHarness(t, spec, func(h *Host) { h.idle = 500 * time.Millisecond })
	session := c.initialize()
	_, gone := group(t, c, session, fifo)
	for deadline := time.Now().Add(3 * c.host.idle); time.Now().Before(deadline); time.Sleep(c.host.idle / 5) {
		if r := c.send("POST", session, `{"jsonrpc":"2.0","method":"notifications/initialized"}`); r.status != 202 {
			t.Fatalf("a session in use ended: %d %s", r.status, r.body)
		}
	}
	waitGone(t, gone)
	if r := c.send("POST", session, tool(9, "count", "{}")); r.status != 404 {
		t.Fatalf("after idling: %d %s", r.status, r.body)
	}
}

// A harness's open GET stream keeps its session past the idle timeout, so a
// short timeout never ends a session in use; once the stream closes, as when
// the harness quits without a DELETE, the session idles out.
func TestOpenStreamKeepsSession(t *testing.T) {
	spec, fifo := fifoSpec(t)
	c := newHarness(t, spec, func(h *Host) { h.idle = 500 * time.Millisecond })
	session := c.initialize()
	_, gone := group(t, c, session, fifo)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", c.url, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Mcp-Session-Id", session)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 {
		t.Fatalf("GET stream: %d", resp.StatusCode)
	}
	go io.Copy(io.Discard, resp.Body)

	select {
	case <-gone:
		t.Fatal("a session with an open stream idled out")
	case <-time.After(4 * c.host.idle):
	}
	if r := c.send("POST", session, `{"jsonrpc":"2.0","method":"notifications/initialized"}`); r.status != 202 {
		t.Fatalf("a session with an open stream ended: %d %s", r.status, r.body)
	}
	cancel()
	resp.Body.Close()
	waitGone(t, gone)
	if r := c.send("POST", session, tool(9, "count", "{}")); r.status != 404 {
		t.Fatalf("after the stream closed: %d %s", r.status, r.body)
	}
}

// Past the cap, a new session ends the least recently used idle one and
// leaves the rest.
func TestSessionCap(t *testing.T) {
	c := newHarness(t, childSpec("serve", nil), func(h *Host) { h.most = 2 })
	first, second := c.initialize(), c.initialize()
	c.call(first, tool(2, "count", "{}")) // second is now the least recently used
	third := c.initialize()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if r := c.send("POST", second, tool(3, "count", "{}")); r.status == 404 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the least recently used session outlived the cap")
		}
	}
	for _, s := range []string{first, third} {
		structured(t, c.call(s, tool(4, "count", "{}")))
	}
	c.host.mu.Lock()
	n := len(c.host.programs[serverID].sessions)
	c.host.mu.Unlock()
	if n != 2 {
		t.Fatalf("%d sessions, want 2", n)
	}
}

// A session with a request in flight is never evicted, even past the cap.
func TestCapSparesBusySessions(t *testing.T) {
	c := newHarness(t, childSpec("serve", nil), func(h *Host) { h.most = 1 })
	first := c.initialize()
	ctx, drop := context.WithCancel(context.Background())
	defer drop()
	req, _ := http.NewRequestWithContext(ctx, "GET", c.url, nil)
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Mcp-Session-Id", first)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	second := c.initialize()
	time.Sleep(200 * time.Millisecond)
	for _, s := range []string{first, second} {
		structured(t, c.call(s, tool(2, "count", "{}")))
	}
}

// A child that dies mid-call fails the call, then its session is gone, and a
// new initialize starts a new child.
func TestCrashEndsTheSession(t *testing.T) {
	c := newHarness(t, childSpec("serve", nil))
	session := c.initialize()
	before := structured(t, c.call(session, tool(2, "count", "{}")))["pid"]
	failure, _ := c.call(session, tool(3, "crash", "{}"))["error"].(map[string]any)
	if msg, _ := failure["message"].(string); !strings.Contains(msg, "coatcheck: child: exited: exit status 3: dying") {
		t.Fatalf("crash answered %v", failure)
	}
	if r := c.send("POST", session, tool(4, "count", "{}")); r.status != 404 {
		t.Fatalf("after the crash: %d %s", r.status, r.body)
	}
	if got := failures(c.host); got != 1 {
		t.Fatalf("a crash within 10s counts %d failures, want 1", got)
	}
	after := structured(t, c.call(c.initialize(), tool(2, "count", "{}")))["pid"]
	if after == before {
		t.Fatalf("reinitialize reused pid %v", before)
	}
	if got := failures(c.host); got != 1 {
		t.Fatalf("an answered initialize changed the failures to %d", got)
	}
	if got := c.host.State(serverID); got.Trouble != "" || !slices.Contains(got.Stderr, "dying") {
		t.Fatalf("state after one crash: %+v", got)
	}
}

// A child that exits while its own child holds stdout ends its session the
// same way, and takes that grandchild with it. One that left the group
// can't be stopped, but the session still ends.
func TestExitWithHeldOutput(t *testing.T) {
	for name, arguments := range map[string]string{
		"in the group":       `{"hold":"stdout"}`,
		"own group":          `{"hold":"stdout","group":"own"}`,
		"own group, writing": `{"hold":"stdout","group":"own","write":true}`,
		"stderr, writing":    `{"hold":"stderr","group":"own","write":true}`,
	} {
		t.Run(name, func(t *testing.T) {
			spec, fifo := fifoSpec(t)
			c := newHarness(t, spec)
			session := c.initialize()
			_, gone := group(t, c, session, fifo, arguments)
			answered := make(chan map[string]any)
			go func() { answered <- c.call(session, tool(3, "crash", "{}")) }()
			select {
			case got := <-answered:
				failure, _ := got["error"].(map[string]any)
				if msg, _ := failure["message"].(string); !strings.Contains(msg, "coatcheck: child: exited: exit status 3: dying") {
					t.Fatalf("crash answered %v", got)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("the call hangs after the child exited")
			}
			if r := c.send("POST", session, tool(4, "count", "{}")); r.status != 404 {
				t.Fatalf("after the exit: %d %s", r.status, r.body)
			}
			structured(t, c.call(c.initialize(), tool(5, "count", "{}"))) // a new session works
			if name != "own group" {                                      // a writer dies once nobody reads
				waitGone(t, gone)
			}
		})
	}
}

// A child that crashes takes with it what its group started in a session
// of its own.
func TestCrashStopsDetached(t *testing.T) {
	spec, fifo := fifoSpec(t)
	c := newHarness(t, spec)
	session := c.initialize()
	_, gone := detached(t, c, session, fifo, "group")
	c.call(session, tool(3, "crash", "{}"))
	waitGone(t, gone)
}

// A child that exits by itself takes with it what its group started in a
// session of its own.
func TestExitStopsDetached(t *testing.T) {
	_, fifo := fifoSpec(t)
	spec := childSpec("leave", map[string]string{"FIFO": fifo})
	h := &Host{env: func() []string { return baseEnv }}
	c, err := h.spawn(&program{spec: spec}, spec)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { syscall.Kill(-c.cmd.Process.Pid, syscall.SIGKILL) })
	gone := sleeper(t, fifo)
	c.stdin.Close()
	<-c.done
	if !c.byItself {
		t.Fatal("the child was signalled")
	}
	waitGone(t, gone)
}

// A process that took the pid of one the child started is left alone.
func TestReusedPidSpared(t *testing.T) {
	stranger := exec.Command("sleep", "1000")
	if err := stranger.Start(); err != nil {
		t.Fatal(err)
	}
	spec := childSpec("serve", nil)
	h := &Host{env: func() []string { return baseEnv }}
	c, err := h.spawn(&program{spec: spec}, spec)
	if err != nil {
		t.Fatal(err)
	}
	c.tree[stranger.Process.Pid] = -1 // started at another time
	c.stop()
	stranger.Process.Signal(syscall.SIGTERM)
	stranger.Wait()
	if got := stranger.ProcessState.Sys().(syscall.WaitStatus).Signal(); got != syscall.SIGTERM {
		t.Fatalf("a process with a reused pid got %v", got)
	}
}

// Every answer a child wrote before it exited reaches the harness.
func TestExitKeepsAnswers(t *testing.T) {
	const calls = 5
	c := newHarness(t, childSpec("answer", map[string]string{"ANSWERS": fmt.Sprint(calls)}))
	session := c.initialize()
	answers := make(chan reply, calls)
	for i := range calls {
		go func() { answers <- c.send("POST", session, tool(10+i, "any", "{}")) }()
	}
	for range calls {
		r := <-answers
		result, _ := r.messages[0]["result"].(map[string]any)
		if content, _ := result["content"].([]any); len(content) != 1 {
			t.Fatalf("answer lost: %d %.300s", r.status, r.body)
		}
	}
}

// A reader that falls behind by more than the grace period after the child
// exits still gets every message the child wrote, and then the end, though
// a writer outside the group still writes.
func TestExitKeepsOutputForSlowReader(t *testing.T) {
	// 100 lines, about 5 KB, fit in a pipe that nobody reads until the child
	// exits; a macOS pipe holds 16 KB, and a child that fills it never exits.
	const lines = 100
	spec := childSpec("lines", nil)
	h := &Host{env: func() []string { return baseEnv }}
	c, err := h.spawn(&program{spec: spec}, spec)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.stop(); c.conn.Close() })
	<-c.done
	writer, _ := strconv.Atoi(c.lastLine())
	t.Cleanup(func() { syscall.Kill(writer, syscall.SIGKILL) })
	time.Sleep(grace + grace/2)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	seen := 0
	for {
		msg, err := c.conn.Read(ctx)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("after %d of %d messages: %v", seen, lines, err)
		}
		if req, ok := msg.(*jsonrpc.Request); ok && req.Method == "n" {
			seen++
		}
	}
	if seen != lines {
		t.Fatalf("got %d of %d messages", seen, lines)
	}
}

// stubborn runs script under sh as a server's command and returns the
// shell's pid once it runs, with the folder holding its files. The test
// kills the shell's group when it ends.
func stubborn(t *testing.T, script string) (Spec, func() int, string) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "pid")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	spec := Spec{Name: "x", Command: `sh -c 'echo $$ > pid; ` + script + `'`, Cwd: dir}
	pid := func() int {
		raw, err := os.ReadFile(fifo)
		if err != nil {
			t.Fatal(err)
		}
		n, _ := strconv.Atoi(strings.TrimSpace(string(raw)))
		t.Cleanup(func() { syscall.Kill(-n, syscall.SIGKILL) }) // its group, even if the test fails
		return n
	}
	return spec, pid, dir
}

// Stopping closes stdin, then sends SIGTERM to the group, then SIGKILL,
// each only if the child is still running.
func TestStopOrder(t *testing.T) {
	cases := map[string]struct{ script, want string }{
		"stdin":   {`trap "echo term > out; exit 0" TERM; cat > /dev/null; echo eof > out`, "eof\n"},
		"SIGTERM": {`trap "echo term > out; exit 0" TERM; while :; do sleep 1 & wait; done`, "term\n"},
		"SIGKILL": {`trap "" TERM; while :; do sleep 1; done`, ""},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			spec, pid, dir := stubborn(t, tc.script)
			h := &Host{env: func() []string { return baseEnv }}
			c, err := h.spawn(&program{spec: spec}, spec)
			if err != nil {
				t.Fatal(err)
			}
			shell := pid()
			c.stop()
			if alive(shell) {
				t.Fatalf("%d still runs", shell)
			}
			if got, _ := os.ReadFile(filepath.Join(dir, "out")); string(got) != tc.want {
				t.Fatalf("the child saw %q, want %q", got, tc.want)
			}
		})
	}
}

// What the child started in a session of its own gets SIGTERM before
// SIGKILL, as the child does.
func TestStopTermsDetached(t *testing.T) {
	_, fifo := fifoSpec(t)
	spec := childSpec("term", map[string]string{"FIFO": fifo})
	spec.Cwd = t.TempDir()
	h := &Host{env: func() []string { return baseEnv }}
	c, err := h.spawn(&program{spec: spec}, spec)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { syscall.Kill(-c.cmd.Process.Pid, syscall.SIGKILL) })
	gone := sleeper(t, fifo)
	c.stop()
	waitGone(t, gone)
	if got, _ := os.ReadFile(filepath.Join(spec.Cwd, "out")); string(got) != "term\n" {
		t.Fatalf("the detached process saw %q, want SIGTERM", got)
	}
}

// A check in progress stops with its server, and at shutdown, within the
// shutdown window.
func TestStopsChecks(t *testing.T) {
	stops := map[string]func(*Host, *testing.T){
		"shutdown": func(h *Host, t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := h.Close(ctx); err != nil {
				t.Fatal(err)
			}
		},
		"removal": func(h *Host, t *testing.T) {
			done := h.Checked(serverID)
			h.Configure(nil)
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("the check still runs")
			}
		},
	}
	for name, stop := range stops {
		t.Run(name+", detached", func(t *testing.T) {
			fifo := filepath.Join(t.TempDir(), "fifo")
			if err := syscall.Mkfifo(fifo, 0o600); err != nil {
				t.Fatal(err)
			}
			h := New(func() []string { return baseEnv }, map[string]Spec{serverID: childSpec("detach", map[string]string{"FIFO": fifo})})
			t.Cleanup(func() { h.Close(context.Background()) })
			gone := sleeper(t, fifo)
			stop(h, t)
			waitGone(t, gone)
		})
		t.Run(name, func(t *testing.T) {
			spec, pid, _ := stubborn(t, "exec sleep 60")
			h := New(func() []string { return baseEnv }, map[string]Spec{serverID: spec})
			t.Cleanup(func() { h.Close(context.Background()) })
			child := pid()
			stop(h, t)
			if alive(child) {
				t.Fatalf("checked child %d still runs", child)
			}
		})
	}
}

// A check cut short by shutdown says so, not how Go cancelled it.
func TestStopEndsCheckAsStopping(t *testing.T) {
	spec, pid, _ := stubborn(t, "exec sleep 60")
	h := New(func() []string { return baseEnv }, map[string]Spec{serverID: spec})
	t.Cleanup(func() { h.Close(context.Background()) })
	done := h.Checked(serverID)
	pid() // the check's child runs
	h.Stop()
	<-done
	if got := h.State(serverID).Trouble; got != ErrStopping.Error() {
		t.Fatalf("trouble %q, want %q", got, ErrStopping)
	}
}

// A check ends its child as a session does: stdin first, so what the child
// writes as it exits still has a reader.
func TestCheckLetsTheChildFinish(t *testing.T) {
	spec := childSpec("farewell", nil)
	spec.Cwd = t.TempDir()
	h := New(func() []string { return baseEnv }, map[string]Spec{serverID: spec})
	t.Cleanup(func() { h.Close(context.Background()) })
	<-h.Checked(serverID)
	if got, _ := os.ReadFile(filepath.Join(spec.Cwd, "farewell")); string(got) != "wrote" {
		t.Fatalf("the child's last write: %q", got)
	}
	if got := h.State(serverID).Trouble; got != "" {
		t.Fatalf("trouble %q", got)
	}
}

// A message over the go-sdk's default line limit passes, as over HTTP.
func TestLargeMessage(t *testing.T) {
	c := newHarness(t, childSpec("serve", nil))
	result, _ := c.call(c.initialize(), tool(2, "huge", "{}"))["result"].(map[string]any)
	if content, _ := result["content"].([]any); len(content) != 1 || len(content[0].(map[string]any)["text"].(string)) != 17<<20 {
		t.Fatalf("huge answered %.300v", result)
	}
}

// Servers known at start are checked, like added ones.
func TestStartChecks(t *testing.T) {
	h := New(func() []string { return baseEnv }, map[string]Spec{serverID: childSpec("exit", nil)})
	if !h.State(serverID).Checking {
		t.Fatal("no check at start")
	}
	<-h.Checked(serverID)
	if got := h.State(serverID).Trouble; got != "exit status 1: boom" {
		t.Fatalf("trouble %q", got)
	}
}

// A child that answers initialize and exits within 10s still fails.
func TestQuickExitAfterAnswer(t *testing.T) {
	c := newHarness(t, childSpec("serve", nil))
	for range maxFailures {
		c.call(c.initialize(), tool(2, "crash", "{}"))
	}
	if r := c.send("POST", "", initializeBody); r.status != 503 {
		t.Fatalf("after %d answered quick exits: %d %s", maxFailures, r.status, r.body)
	}
}

// A child still alive 10s after it started clears the failures, whether
// or not it answered, however its session ends.
func TestAliveResets(t *testing.T) {
	c := newHarness(t, childSpec("serve", nil))
	for range maxFailures {
		c.call(c.initialize(), tool(2, "crash", "{}"))
	}
	p := c.host.programs[serverID]
	c.host.mu.Lock()
	p.until = time.Now() // the backoff has passed
	c.host.quick = 100 * time.Millisecond
	c.host.mu.Unlock()
	session := c.initialize()
	for deadline := time.Now().Add(5 * time.Second); c.host.State(serverID).Trouble != ""; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("a child alive past the quick window left %q", c.host.State(serverID).Trouble)
		}
	}
	c.call(session, tool(3, "crash", "{}"))
	if got := failures(c.host); got != 0 {
		t.Fatalf("a crash after the quick window left %d failures", got)
	}
	if r := c.send("POST", "", initializeBody); r.status != 200 {
		t.Fatalf("initialize after a long-lived child: %d %s", r.status, r.body)
	}
}

func failures(h *Host) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.programs[serverID].failures
}

// Three quick exits in a row make new sessions wait, with stderr's reason;
// the backoff doubles.
func TestCrashLoopBacksOff(t *testing.T) {
	c := newHarness(t, childSpec("exit", nil))
	for range maxFailures {
		r := c.send("POST", "", initializeBody)
		if r.status != 200 || len(r.messages) != 1 || r.messages[0]["error"] == nil {
			t.Fatalf("initialize of a dying child: %d %s", r.status, r.body)
		}
	}
	r := c.send("POST", "", initializeBody)
	if r.status != 503 || r.body != "coatcheck: child: keeps exiting: exit status 1: boom\n" {
		t.Fatalf("after %d failures: %d %s", maxFailures, r.status, r.body)
	}
	if got := c.host.State(serverID); got.Trouble != "keeps exiting: exit status 1: boom" || len(got.Stderr) != stderrLines || got.Stderr[stderrLines-1] != "boom" {
		t.Fatalf("state %+v", got)
	}
	p := c.host.programs[serverID]
	c.host.mu.Lock()
	p.until = time.Now() // the backoff has passed
	c.host.mu.Unlock()
	c.send("POST", "", initializeBody)
	c.host.mu.Lock()
	defer c.host.mu.Unlock()
	if p.backoff != 2*time.Second {
		t.Fatalf("backoff %s after another failure, want 2s", p.backoff)
	}
}

// A command that can't start says so, not that it keeps exiting.
func TestCantStart(t *testing.T) {
	c := newHarness(t, Spec{Name: "x", Command: "sh -c 'exit 0'", Cwd: "/nonexistent/zz"})
	want := "can't start: cwd /nonexistent/zz: no such file or directory"
	for range maxFailures {
		if r := c.send("POST", "", initializeBody); r.status != 503 || r.body != "coatcheck: x: "+want+"\n" {
			t.Fatalf("failed start: %d %s", r.status, r.body)
		}
	}
	if r := c.send("POST", "", initializeBody); r.status != 503 || r.body != "coatcheck: x: "+want+"\n" {
		t.Fatalf("after %d failures: %d %s", maxFailures, r.status, r.body)
	}
	if got := c.host.State(serverID).Trouble; got != want {
		t.Fatalf("trouble %q", got)
	}
}

// A child gets the login environment plus its server's variables, in its folder.
func TestEnvironment(t *testing.T) {
	dir := t.TempDir()
	spec := childSpec("serve", map[string]string{"OWN": "server", "BASE": "overridden"})
	spec.Cwd = dir
	c := newHarness(t, spec)
	got := structured(t, c.call(c.initialize(), tool(2, "env", "{}")))
	var env []string
	for _, e := range got["env"].([]any) {
		env = append(env, e.(string))
	}
	want := merge(baseEnv, spec.Env)
	slices.Sort(env)
	if !slices.Equal(env, want) {
		t.Fatalf("env %v, want %v", env, want)
	}
	if real, _ := filepath.EvalSymlinks(dir); got["cwd"] != real {
		t.Fatalf("cwd %v, want %s", got["cwd"], real)
	}
}

func TestReadEnv(t *testing.T) {
	dir := t.TempDir()
	shell := filepath.Join(dir, "shell")
	os.WriteFile(shell, []byte("#!/bin/sh\nprintf 'motd\\nJUNK=1\\0PATH=/login/bin\\0PWD=/somewhere\\0EMPTY=\\0'\n"), 0o755)
	if got := readEnv(shell, 10*time.Second); !slices.Equal(got, []string{"EMPTY=", "PATH=/login/bin"}) {
		t.Fatalf("login env %v", got)
	}
	t.Setenv("DAEMON_ONLY", "1")
	clean := filepath.Join(dir, "clean")
	os.WriteFile(clean, []byte("#!/bin/sh\nexec /usr/bin/env -0\n"), 0o755)
	if got := readEnv(clean, 10*time.Second); !slices.Contains(got, "PATH="+StandardPath) || slices.Contains(got, "DAEMON_ONLY=1") {
		t.Fatalf("the login shell started from %v", got)
	}
	broken := filepath.Join(dir, "broken")
	os.WriteFile(broken, []byte("#!/bin/sh\nexit 1\n"), 0o755)
	slow := filepath.Join(dir, "slow")
	os.WriteFile(slow, []byte("#!/bin/sh\nexec sleep 100\n"), 0o755)
	for _, shell := range []string{"", broken, slow} {
		got := readEnv(shell, 100*time.Millisecond)
		if !slices.Contains(got, "PATH="+StandardPath) || !slices.ContainsFunc(got, func(e string) bool { return strings.HasPrefix(e, "HOME=/") }) {
			t.Fatalf("fallback from %q: %v", shell, got)
		}
	}
}

// Under env -i a child still gets SHELL and TMPDIR.
func TestBasicsWithoutEnv(t *testing.T) {
	for _, name := range []string{"SHELL", "TMPDIR"} {
		t.Setenv(name, "")
		os.Unsetenv(name)
	}
	broken := filepath.Join(t.TempDir(), "broken")
	os.WriteFile(broken, []byte("#!/bin/sh\nexit 1\n"), 0o755)
	got := readEnv(broken, 10*time.Second)
	if !slices.Contains(got, "SHELL="+broken) || !slices.Contains(got, "TMPDIR="+os.TempDir()) {
		t.Fatalf("basics %v", got)
	}
}

func TestLoginShell(t *testing.T) {
	shell := filepath.Join(t.TempDir(), "shell")
	os.WriteFile(shell, []byte("#!/bin/sh\nprintf 'PATH=/login/bin\\0'\n"), 0o755)
	fromUsers := func() (string, error) { return shell, nil }
	t.Setenv("SHELL", "")
	if got := readEnv(loginShell(fromUsers), 10*time.Second); !slices.Equal(got, []string{"PATH=/login/bin"}) {
		t.Fatalf("without SHELL: %v", got)
	}
	if got := loginShell(func() (string, error) { return "", errors.New("no user") }); got != "" {
		t.Fatalf("lookup failed but got %q", got)
	}
	t.Setenv("SHELL", "/bin/from-env")
	if got := loginShell(fromUsers); got != "/bin/from-env" {
		t.Fatalf("SHELL lost to %q", got)
	}
}

func TestUserShell(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("reads Directory Services")
	}
	if shell, err := userShell(); err != nil || !filepath.IsAbs(shell) {
		t.Fatalf("user shell %q, %v", shell, err)
	}
}

func TestCheck(t *testing.T) {
	cases := map[string]struct {
		spec Spec
		want string
	}{
		"ready":    {childSpec("serve", nil), ""},
		"missing":  {Spec{Name: "x", Command: "definitely-not-a-command --flag"}, "command not found: definitely-not-a-command"},
		"exits":    {childSpec("exit", nil), "exit status 1: boom"},
		"unquoted": {Spec{Name: "x", Command: `sh -c 'echo`}, `command has an unclosed quote, an unquoted ( or ), or a trailing \`},
		"variable": {Spec{Name: "x", Command: "TOKEN=1 npx pkg"}, "set TOKEN in env, not in the command"},
		"a pipe":   {Spec{Name: "x", Command: "npx pkg | tee log"}, "unquoted |: run it with sh -c '…'"},
		"clean":    {Spec{Name: "x", Command: "sh -c 'echo hi >&2'"}, "exited before answering initialize: hi"},
		"not mcp":  {Spec{Name: "x", Command: "sh -c 'echo not json; echo oops >&2; exit 2'"}, "exit status 2: oops"},
		"own PATH": {Spec{Name: "x", Command: "only-on-its-path", Env: map[string]string{"PATH": onlyHere(t)}}, "exit status 4: found"},
		"no cwd":   {Spec{Name: "x", Command: "sh -c 'exit 0'", Cwd: "/nonexistent/zz"}, "cwd /nonexistent/zz: no such file or directory"},
		"file cwd": {Spec{Name: "x", Command: "sh -c 'exit 0'", Cwd: "/etc/hosts"}, "cwd /etc/hosts: not a folder"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			h := New(func() []string { return baseEnv }, nil)
			h.Configure(map[string]Spec{serverID: tc.spec})
			if !h.State(serverID).Checking {
				t.Fatal("no check running")
			}
			<-h.Checked(serverID)
			if got := h.State(serverID).Trouble; got != tc.want {
				t.Fatalf("trouble %q, want %q", got, tc.want)
			}
		})
	}
}

// A program under ~ runs from the home folder.
func TestTildeProgram(t *testing.T) {
	home := onlyHere(t)
	t.Setenv("HOME", home)
	h := New(func() []string { return baseEnv }, map[string]Spec{serverID: {Name: "x", Command: "~/only-on-its-path"}})
	<-h.Checked(serverID)
	if got := h.State(serverID).Trouble; got != "exit status 4: found" {
		t.Fatalf("trouble %q", got)
	}
}

// onlyHere is a folder with a command no other PATH has.
func onlyHere(t *testing.T) string {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "only-on-its-path"), []byte("#!/bin/sh\necho found >&2\nexit 4\n"), 0o755)
	return dir
}

// A child's request with no stream to the harness gets an error at once, so
// the child doesn't wait for an answer that can't come.
func TestChildRequestWithoutStream(t *testing.T) {
	c := newHarness(t, childSpec("serve", nil))
	got := structured(t, c.call(c.initialize(), tool(2, "roots", "{}")))
	if !strings.Contains(got["error"].(string), "no client stream is open") {
		t.Fatalf("roots: %v", got)
	}
}

// A crash while the server is renamed reads the name safely.
func TestCrashDuringRename(t *testing.T) {
	spec := childSpec("serve", nil)
	c := newHarness(t, spec)
	session := c.initialize()
	done := make(chan struct{})
	renamed := make(chan struct{})
	go func() {
		defer close(renamed)
		for i := 0; ; i++ {
			select {
			case <-done:
				return
			default:
			}
			spec.Name = fmt.Sprint("child-", i%2)
			c.host.Configure(map[string]Spec{serverID: spec})
		}
	}()
	c.call(session, tool(2, "crash", "{}"))
	close(done)
	<-renamed
}

// A rename keeps the sessions; it changes nothing that runs.
func TestRenameKeepsSessions(t *testing.T) {
	spec := childSpec("serve", nil)
	c := newHarness(t, spec)
	session := c.initialize()
	spec.Name = "renamed"
	c.host.Configure(map[string]Spec{serverID: spec})
	if c.host.Checked(serverID) != nil {
		t.Fatal("a rename started a check")
	}
	structured(t, c.call(session, tool(2, "count", "{}")))
}

func TestWords(t *testing.T) {
	got, err := Words(`npx -y "@scope/pkg" --dir '~/a b' $HOME`)
	if err != nil || !slices.Equal(got, []string{"npx", "-y", "@scope/pkg", "--dir", "~/a b", "$HOME"}) {
		t.Fatalf("%q %v", got, err)
	}
	if _, err := Words("  "); err == nil {
		t.Fatal("an empty command split")
	}
	if got, err := Words(`sh -c 'npx pkg | tee log' "a&b" x\;y`); err != nil || len(got) != 5 {
		t.Fatalf("quoted operators: %q %v", got, err)
	}
	for command, operator := range map[string]string{
		"npx -y pkg | tee log":          "|",
		"node server.js > out.log":      ">",
		"uvx pkg; echo hi":              ";",
		"a&b":                           "&",
		"op run -- npx pkg 2>/dev/null": ">",
		"x < in":                        "<",
	} {
		_, err := Words(command)
		want := "unquoted " + operator + ": run it with sh -c '…'"
		if err == nil || err.Error() != want {
			t.Errorf("%q: %v, want %q", command, err, want)
		}
	}
	for _, command := range []string{`sh -c 'echo`, `npx "pkg`, `npx pkg\`, "echo `date", "npx (pkg)", "npx $(pkg"} {
		want := `command has an unclosed quote, an unquoted ( or ), or a trailing \`
		if _, err := Words(command); err == nil || err.Error() != want {
			t.Errorf("%q: %v, want %q", command, err, want)
		}
	}
}

// abandon starts script as a server's command, sends initialize and gives
// up once the child runs. It returns the child's pid, its folder, and a
// channel closed when the endpoint has returned.
func abandon(t *testing.T, script string) (int, string, <-chan struct{}) {
	spec, pid, dir := stubborn(t, script)
	_, url, returned := endpoint(t, spec)
	ctx, cancel := context.WithCancel(context.Background())
	req := initializeRequest(ctx, url, initializeBody)
	go func() {
		if resp, err := http.DefaultClient.Do(req); err == nil {
			resp.Body.Close()
		}
	}()
	child := pid()
	cancel()
	return child, dir, returned
}

// endpoint serves spec once its start check is over. It returns the host,
// the URL and a channel closed when a request to it has returned.
func endpoint(t *testing.T, spec Spec) (*Host, string, <-chan struct{}) {
	h := New(func() []string { return baseEnv }, map[string]Spec{serverID: spec})
	t.Cleanup(func() { h.Close(context.Background()) })
	checked := h.Checked(serverID)
	h.mu.Lock()
	h.programs[serverID].stopCheck(nil)
	h.mu.Unlock()
	<-checked
	returned := make(chan struct{})
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r, serverID)
		close(returned)
	}))
	t.Cleanup(ts.Close)
	return h, ts.URL, returned
}

func initializeRequest(ctx context.Context, url, body string) *http.Request {
	req, _ := http.NewRequestWithContext(ctx, "POST", url, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	return req
}

func waitExit(t *testing.T, pid int) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); alive(pid); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("child %d still runs", pid)
		}
	}
}

// A harness that gives up before the child answers initialize never gets
// the session, so the session ends and its child stops.
func TestAbandonedInitialize(t *testing.T) {
	child, _, _ := abandon(t, "exec sleep 60")
	waitExit(t, child)
}

// An answer that comes after the harness gave up ends nothing late: the
// session has already ended.
func TestLateInitializeAnswer(t *testing.T) {
	answer := `{\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"protocolVersion\":\"2025-11-25\",\"capabilities\":{},\"serverInfo\":{\"name\":\"x\",\"version\":\"1\"}}}`
	child, dir, returned := abandon(t, `read line; while [ ! -e go ]; do sleep 0.01; done; echo "`+answer+`"; exec cat`)
	<-returned
	if err := os.WriteFile(filepath.Join(dir, "go"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitExit(t, child)
}

// An initialize the transport refuses gives the harness no session, so the
// session ends, which stops its child, before the request returns.
func TestRefusedInitialize(t *testing.T) {
	h, url, returned := endpoint(t, Spec{Name: "x", Command: "sleep 60", Cwd: t.TempDir()})
	body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2025-06-18"},"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`
	resp, err := http.DefaultClient.Do(initializeRequest(context.Background(), url, body))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status %d, want 400", resp.StatusCode)
	}
	<-returned
	h.mu.Lock()
	defer h.mu.Unlock()
	if n := len(h.programs[serverID].sessions); n != 0 {
		t.Fatalf("%d sessions left", n)
	}
}
