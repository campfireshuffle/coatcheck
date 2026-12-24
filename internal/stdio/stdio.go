// Package stdio serves stdio MCP servers over Streamable HTTP. Each HTTP
// session gets its own child process, started by its initialize. The go-sdk
// transports speak both sides; a pump passes messages between them
// unchanged. When a child exits, its process group and every process
// descended from it are killed, and the host reads exactly what the child
// wrote, so its session ends even if something it started still holds
// stdout.
//
//	harness ── HTTP ──▶ StreamableServerTransport ◀─ pump ─▶ IOTransport ── stdin/stdout ──▶ child
package stdio

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/felixge/httpsnoop"
	"github.com/mattn/go-shellwords"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/campfireshuffle/coatcheck/internal/files"
)

// Spec is what a stdio server runs.
type Spec struct {
	Name    string
	Command string // split like a shell would, then run without one
	Env     map[string]string
	Cwd     string // the home folder when empty
}

// same reports whether s and o run the same process; a rename doesn't change it.
func (s Spec) same(o Spec) bool {
	return s.Command == o.Command && maps.Equal(s.Env, o.Env) && s.Cwd == o.Cwd
}

// Words splits a command line the way a shell would, without expanding
// anything. A pipe, list, redirect or variable needs a shell, so it is an
// error.
func Words(command string) ([]string, error) {
	parser := shellwords.NewParser()
	words, err := parser.Parse(command)
	switch {
	case err != nil: // the parser's one error, for every syntax it can't split
		return nil, errors.New(`command has an unclosed quote, an unquoted ( or ), or a trailing \`)
	case parser.Position >= 0:
		operator := strings.TrimLeft(command[parser.Position:], "0123456789")[:1]
		return nil, fmt.Errorf("unquoted %s: run it with sh -c '…'", operator)
	case len(words) == 0:
		return nil, errors.New("command is empty")
	}
	if name, _, ok := strings.Cut(words[0], "="); ok && ValidEnvName(name) {
		return nil, fmt.Errorf("set %s in env, not in the command", name)
	}
	return words, nil
}

const (
	maxBody     = 16 << 20
	maxPipe     = 1 << 20 // the most a pipe holds: 64 KB on macOS, 1 MB on Linux
	stderrLines = 20
	// A child that exits this soon after starting failed; one still alive
	// then resets the count. After maxFailures in a row new sessions wait.
	quickExit   = 10 * time.Second
	maxFailures = 3
	maxBackoff  = 5 * time.Minute
	// A child stopped gets this long to exit after its stdin closes, and
	// again after SIGTERM; then everything it started is killed.
	grace = time.Second
	// A session with no request open for this long ends. A harness that
	// holds its GET stream open keeps its session for as long as it lives;
	// one that quits without a DELETE loses its child this long after.
	idleTimeout = 15 * time.Minute
	// A server keeps at most this many sessions. A new one ends the least
	// recently used of those with no request open, so a harness that opens
	// sessions faster than they idle out can't pile up children.
	maxSessions = 16
)

// Host runs the children of every stdio server.
type Host struct {
	env   func() []string
	idle  time.Duration // a session with no request open for this long ends
	quick time.Duration // a child that exits sooner after starting failed
	most  int           // sessions a server keeps; past it the least recently used idle one ends

	mu       sync.Mutex
	programs map[string]*program // by server ID
	closed   bool
	stopping sync.WaitGroup
}

// program is one server's spec, its sessions and how its children fared.
// A change of spec makes a new program.
type program struct {
	spec     Spec // never changes
	name     string
	sessions map[string]*session
	quiet    []*session // those with no request open, least recently used first

	failures int // quick exits in a row
	backoff  time.Duration
	until    time.Time // no new session before this, while failing
	trouble  string    // what went wrong with the last child, as status shows it
	stderr   []string  // the last lines any child wrote

	checking  chan struct{}           // closed when the check ends
	stopCheck context.CancelCauseFunc // the cause is what the check reports
	checkErr  error
}

// New is a host for specs, by server ID, whose children get env plus
// their own variables. Each server is checked, as when it is added.
func New(env func() []string, specs map[string]Spec) *Host {
	h := &Host{env: env, idle: idleTimeout, quick: quickExit, most: maxSessions, programs: map[string]*program{}}
	h.Configure(specs)
	return h
}

// Configure switches to specs. A server removed or running something else
// loses its sessions; a new or changed one is checked.
func (h *Host) Configure(specs map[string]Spec) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	for id, p := range h.programs {
		if spec, ok := specs[id]; ok && spec.same(p.spec) {
			p.name = spec.Name
			continue
		}
		delete(h.programs, id)
		h.stopLocked(p, nil)
	}
	for id, spec := range specs {
		if h.programs[id] == nil {
			p := &program{spec: spec, name: spec.Name, sessions: map[string]*session{}}
			h.programs[id] = p
			h.check(p)
		}
	}
}

// stopLocked ends p's check, for this reason, and its sessions, without
// waiting. The caller holds h.mu.
func (h *Host) stopLocked(p *program, why error) {
	p.stopCheck(why)
	for _, s := range p.sessions {
		h.endSoon(s)
	}
}

// State is how a server's children are doing.
type State struct {
	Checking bool
	Trouble  string   // why new sessions are failing
	Stderr   []string // the last lines a child wrote
}

func (h *Host) State(id string) State {
	h.mu.Lock()
	defer h.mu.Unlock()
	p := h.programs[id]
	if p == nil {
		return State{}
	}
	st := State{Checking: p.checking != nil, Stderr: slices.Clone(p.stderr)}
	if p.failures >= maxFailures {
		st.Trouble = p.trouble
	} else if p.checkErr != nil {
		st.Trouble = p.checkErr.Error()
	}
	return st
}

// Checked is closed when the server's check ends, or nil when none runs.
func (h *Host) Checked(id string) <-chan struct{} {
	h.mu.Lock()
	defer h.mu.Unlock()
	if p := h.programs[id]; p != nil {
		return p.checking
	}
	return nil
}

// ErrStopping answers the calls in flight, and any new one, once the host
// stops.
var ErrStopping = errors.New("shutting down; try again once it restarts")

// Stop ends every session and check without waiting. Each call in flight
// gets ErrStopping once its child stops.
func (h *Host) Stop() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed = true
	for _, p := range h.programs {
		h.stopLocked(p, ErrStopping)
	}
}

// Close stops the host and waits for its children to stop, until ctx ends.
func (h *Host) Close(ctx context.Context) error {
	h.Stop()
	stopped, done := context.WithCancel(ctx)
	go func() {
		h.stopping.Wait()
		done()
	}()
	<-stopped.Done()
	return ctx.Err()
}

// ServeHTTP serves the endpoint of the server with this ID.
func (h *Host) ServeHTTP(w http.ResponseWriter, r *http.Request, id string) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	if sid := r.Header.Get("Mcp-Session-Id"); sid != "" {
		s := h.open(id, sid)
		if s == nil {
			http.Error(w, "coatcheck: session not found; start a new one with initialize", http.StatusNotFound)
			return
		}
		defer h.free(s)
		switch r.Method {
		case http.MethodDelete:
			h.end(s, nil)
			w.WriteHeader(http.StatusNoContent)
		case http.MethodGet, http.MethodPost:
			s.http.ServeHTTP(w, r)
		default:
			w.Header().Set("Allow", "GET, POST, DELETE")
			http.Error(w, "coatcheck: method not allowed", http.StatusMethodNotAllowed)
		}
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "coatcheck: request body too large", http.StatusRequestEntityTooLarge)
		return
	}
	msg, _ := jsonrpc.DecodeMessage(body)
	if req, ok := msg.(*jsonrpc.Request); r.Method != http.MethodPost || !ok || !req.IsCall() || req.Method != "initialize" {
		http.Error(w, "coatcheck: this server needs a session; send initialize first", http.StatusBadRequest)
		return
	}
	s, wait, err := h.start(id)
	if err != nil {
		if wait > 0 {
			w.Header().Set("Retry-After", fmt.Sprint(int(wait.Seconds())+1))
		}
		http.Error(w, "coatcheck: "+err.Error(), http.StatusServiceUnavailable)
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	if answer := httpsnoop.CaptureMetrics(s.http, w, r); answer.Written == 0 || answer.Code >= 300 {
		h.end(s, nil) // the harness has no session it can reach
	}
}

// session is one harness session and the child that serves it.
type session struct {
	id      string
	program *program
	http    *mcp.StreamableServerTransport
	up      mcp.Connection // the harness
	child   *child
	started time.Time
	idle    *time.Timer
	ending  sync.Once

	// Under Host.mu.
	calls    map[jsonrpc.ID]bool // the harness's, still unanswered
	answered bool                // the child answered initialize
	requests int                 // the harness's, in progress
}

// start runs a child for a new session of the server with this ID. While
// its children keep failing, it returns how long until it will.
func (h *Host) start(id string) (*session, time.Duration, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	p := h.programs[id]
	switch {
	case h.closed:
		return nil, 0, ErrStopping
	case p == nil:
		return nil, 0, errors.New("no such server")
	}
	if wait := time.Until(p.until); p.failures >= maxFailures && wait > 0 {
		return nil, wait, errors.New(p.name + ": " + p.trouble)
	}
	h.mu.Unlock()
	now := time.Now()
	c, err := h.spawn(p)
	h.mu.Lock()
	if err != nil {
		p.failLocked("can't start: "+err.Error(), true)
		return nil, 0, errors.New(p.name + ": " + p.trouble)
	}
	if h.programs[id] != p || h.closed {
		h.mu.Unlock()
		c.stop()
		c.conn.Close()
		h.mu.Lock()
		return nil, 0, errors.New("no such server")
	}

	s := &session{id: rand.Text(), program: p, child: c, started: now, calls: map[jsonrpc.ID]bool{}}
	s.http = &mcp.StreamableServerTransport{SessionID: s.id}
	s.up, _ = s.http.Connect(context.Background()) // fails only when connected twice
	s.idle = time.AfterFunc(h.idle, func() { h.expire(s) })
	// A child still alive past the quick window, answered or not, resets
	// the failures.
	time.AfterFunc(h.quick, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if p.sessions[s.id] == s {
			p.failures, p.backoff = 0, 0
		}
	})
	p.sessions[s.id] = s
	// A session in use is never ended, even if p stays over the cap.
	for len(p.sessions) > h.most && len(p.quiet) > 0 {
		oldest := p.quiet[0]
		p.quiet = p.quiet[1:]
		delete(p.sessions, oldest.id)
		h.endSoon(oldest)
	}
	p.quiet = append(p.quiet, s)
	go h.fromHarness(s)
	go h.fromChild(s)
	return s, 0, nil
}

// command is the child for spec, in a process group of its own so that
// stopping it stops what it started.
func (h *Host) command(spec Spec) (*exec.Cmd, error) {
	words, err := Words(spec.Command)
	if err != nil {
		return nil, err
	}
	if words[0], err = files.ExpandHome(words[0]); err != nil {
		return nil, err
	}
	env := slices.Clone(h.env())
	for name, value := range spec.Env {
		env = append(env, name+"="+value)
	}
	program, err := lookPath(words[0], lookup(env, "PATH"))
	if err != nil {
		return nil, err
	}
	dir, err := files.ExpandHome(cmp.Or(spec.Cwd, "~"))
	if err != nil {
		return nil, err
	}
	switch info, err := os.Stat(dir); {
	case err != nil:
		return nil, fmt.Errorf("cwd %s: %w", spec.Cwd, errors.Unwrap(err))
	case !info.IsDir():
		return nil, fmt.Errorf("cwd %s: not a folder", spec.Cwd)
	}
	return &exec.Cmd{Path: program, Args: words, Env: env, Dir: dir, SysProcAttr: &syscall.SysProcAttr{Setpgid: true}}, nil
}

// child is a running command, its process group and its descendants. Its
// whole life is in spawn and stop.
type child struct {
	conn   mcp.Connection // its stdin and stdout
	cmd    *exec.Cmd
	stdin  io.Closer
	stdout *output
	stderr *output
	last   <-chan string // its last line of stderr, once stderr ends

	exited   chan struct{} // the child has exited and its output is drained
	stopping sync.Once
	byItself bool          // the child exited before it was signalled; set by stop
	tree     map[int]int64 // start times of what it started outside its group, by pid
}

// spawn starts p's command. Stderr goes to the log and to p's last lines.
func (h *Host) spawn(p *program) (*child, error) {
	cmd, err := h.command(p.spec)
	if err != nil {
		return nil, err
	}
	stdin, inErr := cmd.StdinPipe()
	stdout, outErr := cmd.StdoutPipe()
	stderr, errErr := cmd.StderrPipe()
	if err := cmp.Or(inErr, outErr, errErr); err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	c := &child{
		cmd: cmd, stdin: stdin, stdout: newOutput(stdout), stderr: newOutput(stderr),
		exited: make(chan struct{}), tree: map[int]int64{},
	}
	c.last = h.logStderr(p, c.stderr)
	// No cap on a message's size, as over HTTP.
	c.conn, _ = (&mcp.IOTransport{Reader: c.stdout, Writer: stdin, MaxLineLength: -1}).Connect(context.Background())
	go func() {
		cmd.ProcessState, _ = cmd.Process.Wait() // cmd.Wait would close the pipes unread
		c.stdout.drain()
		c.stderr.drain()
		close(c.exited)
		c.stop()
	}()
	return c, nil
}

// stop ends the child's process group and its descendants, once the child
// exits or before:
//
//	trace ─▶ close stdin ─▶ 1 s ─▶ SIGTERM tree ─▶ 1 s ─▶ SIGKILL tree
//	                         └── child has exited ────────┘
//
// A child can't exit while it is writing, so once it has exited, all it
// wrote is read or in its pipes. The readers get exactly those bytes, at
// their own pace; whatever comes later is from what outlived the child and
// is dropped.
func (c *child) stop() {
	c.stopping.Do(func() {
		c.trace() // while the processes it started still have it as their parent
		c.stdin.Close()
		if c.byItself = c.exitsWithin(grace); !c.byItself {
			c.signal(syscall.SIGTERM)
			c.exitsWithin(grace)
		}
		c.signal(syscall.SIGKILL)
		<-c.exited
	})
}

// output is a child's stdout or stderr. Once drained, it ends after the
// bytes that were in the pipe when the child exited.
type output struct {
	file    *os.File
	mu      sync.Mutex // held for each read of the pipe, so drain comes after it
	rest    bytes.Buffer
	drained chan struct{}
}

func newOutput(pipe io.ReadCloser) *output {
	return &output{file: pipe.(*os.File), drained: make(chan struct{})}
}

func (o *output) Read(b []byte) (int, error) {
	o.mu.Lock()
	n, err := o.file.Read(b)
	o.mu.Unlock()
	if !errors.Is(err, os.ErrDeadlineExceeded) {
		return n, err
	}
	<-o.drained
	return o.rest.Read(b)
}

// drain ends reads of the pipe, for good, and takes what is left in it.
func (o *output) drain() {
	defer close(o.drained)
	o.file.SetReadDeadline(time.Now())
	o.mu.Lock()
	defer o.mu.Unlock()
	if raw, err := o.file.SyscallConn(); err == nil {
		left := make([]byte, maxPipe)
		raw.Control(func(fd uintptr) {
			n, _ := syscall.Read(int(fd), left)
			o.rest.Write(left[:max(n, 0)])
		})
	}
}

func (o *output) Close() error { return o.file.Close() }

// process is an entry of the process table.
type process struct {
	parent, group int
	start         int64 // tells it from a later process with the same pid
}

// trace adds to the tree every descendant of the child's group that left
// it, and returns the process table it read, one snapshot. One whose
// parent had exited before it was traced can't be found.
func (c *child) trace() map[int]process {
	all := processes()
	found := map[int]bool{}
	for more := true; more; {
		more = false
		for pid, p := range all {
			inGroup := p.group == c.cmd.Process.Pid
			if found[pid] || !inGroup && !found[p.parent] {
				continue
			}
			found[pid], more = true, true
			if !inGroup {
				c.tree[pid] = p.start
			}
		}
	}
	return all
}

// signal sends sig to the child's group, and by pid to each process that
// left it and still runs.
func (c *child) signal(sig syscall.Signal) {
	all := c.trace()
	syscall.Kill(-c.cmd.Process.Pid, sig)
	for pid, start := range c.tree {
		if p, ok := all[pid]; ok && p.start == start { // not a later process with its pid
			syscall.Kill(pid, sig)
		}
	}
}

func (c *child) exitsWithin(d time.Duration) bool {
	select {
	case <-c.exited:
		return true
	case <-time.After(d):
		return false
	}
}

// logStderr logs each line from read and keeps the last ones in p; the
// channel gets the last line once read ends.
func (h *Host) logStderr(p *program, read *output) <-chan string {
	last := make(chan string, 1)
	go func() {
		defer read.Close()
		line := ""
		lines := bufio.NewScanner(read)
		for lines.Scan() {
			line = strings.TrimSpace(lines.Text())
			if line == "" {
				continue
			}
			h.mu.Lock()
			slog.Info("[" + p.name + "] " + line)
			p.stderr = append(p.stderr, line)
			p.stderr = p.stderr[max(0, len(p.stderr)-stderrLines):]
			h.mu.Unlock()
		}
		io.Copy(io.Discard, read) // past a line too long to keep
		last <- line
	}()
	return last
}

// fromHarness passes the harness's messages to the child.
func (h *Host) fromHarness(s *session) {
	ctx := context.Background()
	for {
		msg, err := s.up.Read(ctx)
		if err != nil {
			return // the session ended
		}
		if req, ok := msg.(*jsonrpc.Request); ok && req.IsCall() {
			h.mu.Lock()
			s.calls[req.ID] = true
			h.mu.Unlock()
		}
		if err := s.child.conn.Write(ctx, msg); err != nil {
			s.child.stop() // its stdout then ends, and with it the session
			return
		}
	}
}

// fromChild passes the child's messages to the harness until its stdout
// ends, then ends the session. Its requests that can't reach the harness
// get an error, so the child never waits for them.
func (h *Host) fromChild(s *session) {
	ctx := context.Background()
	for {
		msg, err := s.child.conn.Read(ctx)
		if err != nil {
			s.child.conn.Close()
			h.end(s, err)
			return
		}
		if resp, ok := msg.(*jsonrpc.Response); ok {
			h.mu.Lock()
			delete(s.calls, resp.ID)
			if !s.answered {
				s.answered, s.program.checkErr = true, nil
			}
			h.mu.Unlock()
		}
		if err := s.up.Write(ctx, msg); err != nil {
			if req, ok := msg.(*jsonrpc.Request); ok && req.IsCall() {
				refusal := &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: "no client stream is open for this request"}
				s.child.conn.Write(ctx, &jsonrpc.Response{ID: req.ID, Error: refusal})
			}
		}
	}
}

// open finds a session for one more request of the harness, or returns nil.
// Its idle timer stops while one is open, such as its GET stream, so only a
// harness that has gone quiet or away idles out.
func (h *Host) open(id, sid string) *session {
	h.mu.Lock()
	defer h.mu.Unlock()
	p := h.programs[id]
	if p == nil || p.sessions[sid] == nil {
		return nil
	}
	s := p.sessions[sid]
	s.requests++
	s.idle.Stop()
	p.unquiet(s)
	return s
}

// free starts s's idle timer again once its last open request ends.
func (h *Host) free(s *session) {
	h.mu.Lock()
	defer h.mu.Unlock()
	s.requests--
	if p := s.program; s.requests == 0 && p.sessions[s.id] == s {
		s.idle.Reset(h.idle)
		p.quiet = append(p.quiet, s)
	}
}

func (p *program) unquiet(s *session) {
	p.quiet = slices.DeleteFunc(p.quiet, func(q *session) bool { return q == s })
}

// expire ends an idle session, unless Close has taken over: the stopping
// group only grows under h.mu before Close, so Close waits for all of it.
func (h *Host) expire(s *session) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.closed {
		h.endSoon(s)
	}
}

// endSoon ends s without waiting. The caller holds h.mu.
func (h *Host) endSoon(s *session) {
	h.stopping.Go(func() { h.end(s, nil) })
}

// end stops the session's child and its process group, once. lost is why
// the connection to the child broke, or nil when CoatCheck ended the
// session. A lost child counts toward the backoff. The calls left get an
// error before the session closes, so the harness sees why and then a 404.
func (h *Host) end(s *session, lost error) {
	s.ending.Do(func() {
		p := s.program
		h.mu.Lock()
		delete(p.sessions, s.id)
		p.unquiet(s)
		h.mu.Unlock()
		s.idle.Stop()
		s.child.stop()
		cause := s.child.reason(lost)

		h.mu.Lock()
		why := p.name + ": stopped"
		switch {
		case lost != nil:
			why = p.name + ": exited: " + cause
			p.failLocked("keeps exiting: "+cause, time.Since(s.started) < h.quick)
		case h.closed:
			why = ErrStopping.Error()
		}
		calls := slices.Collect(maps.Keys(s.calls))
		h.mu.Unlock()
		for _, id := range calls {
			failure := &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: "coatcheck: " + why}
			s.up.Write(context.Background(), &jsonrpc.Response{ID: id, Error: failure})
		}
		s.up.Close()
	})
}

// reason is why a stopped child ended: its exit status when it exited by
// itself, else lost, and its last line of stderr.
func (c *child) reason(lost error) string {
	last := <-c.last
	why := fmt.Sprint(lost)
	if c.byItself {
		why = c.cmd.ProcessState.String()
	}
	if last != "" {
		why += ": " + last
	}
	return why
}

// failLocked records what went wrong with a child, a failure if it was
// quick; the caller holds Host.mu.
func (p *program) failLocked(trouble string, quick bool) {
	p.trouble = trouble
	if !quick {
		return
	}
	p.failures++
	if p.failures >= maxFailures {
		p.backoff = min(max(time.Second, 2*p.backoff), maxBackoff)
		p.until = time.Now().Add(p.backoff)
	}
}

// check starts p's command once and initializes it, as a harness would,
// within 10 seconds, unless p.stopCheck ends it first. The caller holds h.mu.
func (h *Host) check(p *program) {
	stopped, stop := context.WithCancelCause(context.Background())
	ctx, cancel := context.WithTimeoutCause(stopped, 10*time.Second, errors.New("no answer to initialize within 10s"))
	done := make(chan struct{})
	p.checking, p.stopCheck = done, stop
	h.stopping.Go(func() {
		defer cancel()
		err := h.probe(ctx, p)
		h.mu.Lock()
		p.checking, p.checkErr = nil, err
		h.mu.Unlock()
		close(done)
	})
}

func (h *Host) probe(ctx context.Context, p *program) error {
	c, err := h.spawn(p)
	if err != nil {
		return err
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "coatcheck"}, nil)
	session, err := client.Connect(ctx, connected{c.conn}, &mcp.ClientSessionOptions{ProtocolVersion: "2025-11-25"})
	// As a session ends: the child gets to exit while its stdout is read.
	c.stop()
	if err == nil {
		session.Close()
	}
	c.conn.Close()
	switch {
	case err == nil:
		return nil
	case ctx.Err() != nil:
		return context.Cause(ctx)
	case c.byItself && c.cmd.ProcessState.Success(): // "exit status 0" reads like success
		c.byItself, err = false, errors.New("exited before answering initialize")
	}
	return errors.New(c.reason(err))
}

// connected is a transport whose connection is already open.
type connected struct{ conn mcp.Connection }

func (c connected) Connect(context.Context) (mcp.Connection, error) { return c.conn, nil }
