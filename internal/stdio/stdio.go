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
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/mattn/go-shellwords"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/sys/unix"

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
	spec     Spec
	sessions map[string]*session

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
			p.spec.Name = spec.Name
			continue
		}
		delete(h.programs, id)
		p.stopCheck(nil)
		for _, s := range p.sessions {
			h.stopping.Go(func() { h.end(s, nil) })
		}
	}
	for id, spec := range specs {
		if h.programs[id] == nil {
			p := &program{spec: spec, sessions: map[string]*session{}}
			h.programs[id] = p
			h.check(p)
		}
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
	st := State{Checking: p.checking != nil, Stderr: append([]string(nil), p.stderr...)}
	switch {
	case p.failures >= maxFailures:
		st.Trouble = p.trouble
	case p.checkErr != nil:
		st.Trouble = p.checkErr.Error()
	}
	return st
}

// Checked is closed when the server's check ends, or nil when none runs.
func (h *Host) Checked(id string) <-chan struct{} {
	h.mu.Lock()
	defer h.mu.Unlock()
	if p := h.programs[id]; p != nil && p.checking != nil {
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
		p.stopCheck(ErrStopping)
		for _, s := range p.sessions {
			h.stopping.Go(func() { h.end(s, nil) })
		}
	}
}

// Close stops the host and waits for its children to stop, until ctx ends.
func (h *Host) Close(ctx context.Context) error {
	h.Stop()
	done := make(chan struct{})
	go func() {
		h.stopping.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ServeHTTP serves the endpoint of the server with this ID.
func (h *Host) ServeHTTP(w http.ResponseWriter, r *http.Request, id string) {
	if sid := r.Header.Get("Mcp-Session-Id"); sid != "" {
		h.mu.Lock()
		var s *session
		if p := h.programs[id]; p != nil {
			s = p.sessions[sid]
		}
		h.mu.Unlock()
		switch {
		case s == nil:
			http.Error(w, "coatcheck: session not found; start a new one with initialize", http.StatusNotFound)
		case r.Method == http.MethodDelete:
			h.end(s, nil)
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet || r.Method == http.MethodPost:
			h.busy(s)
			defer h.free(s)
			r.Body = http.MaxBytesReader(w, r.Body, maxBody)
			s.http.ServeHTTP(w, r)
		default:
			w.Header().Set("Allow", "GET, POST, DELETE")
			http.Error(w, "coatcheck: method not allowed", http.StatusMethodNotAllowed)
		}
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		http.Error(w, "coatcheck: request body too large", http.StatusRequestEntityTooLarge)
		return
	}
	if msg, err := jsonrpc.DecodeMessage(body); r.Method != http.MethodPost || err != nil || !initialize(msg) {
		http.Error(w, "coatcheck: this server needs a session; send initialize first", http.StatusBadRequest)
		return
	}
	s, err := h.start(id)
	var busy backingOff
	switch {
	case errors.As(err, &busy):
		w.Header().Set("Retry-After", fmt.Sprint(int(busy.wait.Seconds())+1))
		http.Error(w, "coatcheck: "+err.Error(), http.StatusServiceUnavailable)
		return
	case err != nil:
		http.Error(w, "coatcheck: "+err.Error(), http.StatusServiceUnavailable)
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	answer := &delivery{ResponseWriter: w}
	s.http.ServeHTTP(answer, r)
	if !answer.wrote || answer.status >= 300 {
		h.end(s, nil) // the harness has no session it can reach
	}
}

// delivery notes the status of a response and whether any of it was written.
type delivery struct {
	http.ResponseWriter
	status int
	wrote  bool
}

func (d *delivery) WriteHeader(status int) {
	if d.status == 0 {
		d.status = status
	}
	d.ResponseWriter.WriteHeader(status)
}

func (d *delivery) Write(b []byte) (int, error) {
	n, err := d.ResponseWriter.Write(b)
	d.wrote = d.wrote || n > 0 && err == nil
	return n, err
}

func (d *delivery) Unwrap() http.ResponseWriter { return d.ResponseWriter }

func initialize(msg jsonrpc.Message) bool {
	req, ok := msg.(*jsonrpc.Request)
	return ok && req.IsCall() && req.Method == "initialize"
}

type backingOff struct {
	name, trouble string
	wait          time.Duration
}

func (e backingOff) Error() string { return e.name + ": " + e.trouble }

// session is one harness session and the child that serves it.
type session struct {
	id      string
	program *program
	http    *mcp.StreamableServerTransport
	up      mcp.Connection // the harness
	child   *child
	started time.Time
	idle    *time.Timer
	settled *time.Timer // fires once the child has outlived the quick window
	end     sync.Once

	mu       sync.Mutex
	calls    map[jsonrpc.ID]bool // the harness's, still unanswered
	answered bool                // the child answered initialize
	open     int                 // the harness's requests in progress
	used     time.Time           // when its last request ended, or it started
}

// start runs a child for a new session of the server with this ID.
func (h *Host) start(id string) (*session, error) {
	h.mu.Lock()
	p := h.programs[id]
	switch {
	case h.closed:
		h.mu.Unlock()
		return nil, ErrStopping
	case p == nil:
		h.mu.Unlock()
		return nil, errors.New("no such server")
	}
	if wait := time.Until(p.until); p.failures >= maxFailures && wait > 0 {
		h.mu.Unlock()
		return nil, backingOff{p.spec.Name, p.trouble, wait}
	}
	spec, quick := p.spec, h.quick
	h.mu.Unlock()

	s := &session{id: rand.Text(), program: p, started: time.Now(), calls: map[jsonrpc.ID]bool{}}
	s.used = s.started
	var err error
	s.child, err = h.spawn(p, spec)
	if err != nil {
		h.failed(p, err.Error())
		return nil, fmt.Errorf("%s: can't start: %w", spec.Name, err)
	}
	s.http = &mcp.StreamableServerTransport{SessionID: s.id}
	s.up, _ = s.http.Connect(context.Background()) // fails only when connected twice
	s.idle = time.AfterFunc(h.idle, func() { h.expire(s) })
	s.settled = time.AfterFunc(quick, func() { h.settled(s) })

	h.mu.Lock()
	running := h.programs[id] == p && !h.closed
	if running {
		p.sessions[s.id] = s
		h.evictLocked(p, s)
	}
	h.mu.Unlock()
	if !running {
		h.end(s, nil)
		return nil, errors.New("no such server")
	}
	go h.fromHarness(s)
	go h.fromChild(s)
	return s, nil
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
	env := merge(h.env(), spec.Env)
	path := ""
	for _, entry := range env {
		if value, ok := strings.CutPrefix(entry, "PATH="); ok {
			path = value
		}
	}
	program, err := lookPath(words[0], path)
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
// whole life is in spawn, run and stop.
type child struct {
	conn   mcp.Connection // its stdin and stdout
	cmd    *exec.Cmd
	stdin  io.Closer
	stdout *output
	stderr *output
	last   <-chan string // its last line of stderr, once stderr ends

	exited   chan struct{} // the child has exited and been reaped
	stopping chan struct{} // closed by stop
	stop1    sync.Once
	done     chan struct{} // the group is gone; byItself is set
	byItself bool          // the child exited before it was signalled
	tree     map[int]int64 // the processes it started outside its group, by pid, with their start times
}

// spawn starts spec's command. Stdout and stderr are pipes of the host's
// own, so waiting for the child never closes them: run counts what is left
// to read. Stderr goes to the log and to p's last lines.
func (h *Host) spawn(p *program, spec Spec) (*child, error) {
	cmd, err := h.command(spec)
	if err != nil {
		return nil, err
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	outRead, outWrite, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	errRead, errWrite, err := os.Pipe()
	if err != nil {
		outRead.Close()
		outWrite.Close()
		return nil, err
	}
	cmd.Stdout, cmd.Stderr = outWrite, errWrite
	err = cmd.Start()
	outWrite.Close()
	errWrite.Close()
	if err != nil {
		outRead.Close()
		errRead.Close()
		return nil, err
	}
	c := &child{
		cmd: cmd, stdin: stdin, stdout: newOutput(outRead), stderr: newOutput(errRead),
		exited: make(chan struct{}), stopping: make(chan struct{}), done: make(chan struct{}),
		tree: map[int]int64{},
	}
	c.last = h.logStderr(p, c.stderr)
	// No cap on a message's size, as over HTTP.
	c.conn, _ = (&mcp.IOTransport{Reader: c.stdout, Writer: stdin, MaxLineLength: -1}).Connect(context.Background())
	go func() {
		cmd.Wait()
		close(c.exited)
	}()
	go c.run()
	return c, nil
}

// run ends the child's process group and its descendants once the child
// exits or stop asks:
//
//	child exits ──────────────────────────────────────────────────────┐
//	stop ─▶ trace ─▶ close stdin ─▶ 1 s ─▶ SIGTERM tree ─▶ 1 s ───────┴─▶ SIGKILL tree
//
// A child can't exit while it is writing, so once it has exited, all it
// wrote is read or in its pipes. The readers get exactly those bytes, at
// their own pace; whatever comes later is from outside the group and is
// dropped.
func (c *child) run() {
	select {
	case <-c.exited:
		c.byItself = true
	case <-c.stopping:
		c.byItself = c.ask()
	}
	c.signal(syscall.SIGKILL)
	<-c.exited
	c.stdout.count()
	c.stderr.count()
	close(c.done)
}

// output is a child's stdout or stderr. Once counted, it ends after the
// bytes that were in the pipe when the child exited.
type output struct {
	file    *os.File
	mu      sync.Mutex // held for each read of file, so the count is exact
	left    int        // bytes left to read once counted, else -1
	counted chan struct{}
}

func newOutput(file *os.File) *output {
	return &output{file: file, left: -1, counted: make(chan struct{})}
}

func (o *output) Read(b []byte) (int, error) {
	for {
		o.mu.Lock()
		if o.left == 0 {
			o.mu.Unlock()
			return 0, io.EOF
		}
		counted := o.left > 0
		if counted {
			b = b[:min(len(b), o.left)]
		}
		n, err := o.file.Read(b)
		if counted {
			o.left -= n
		}
		o.mu.Unlock()
		if counted || !errors.Is(err, os.ErrDeadlineExceeded) {
			return n, err
		}
		<-o.counted // count stopped this read; read again with the count
	}
}

// count stops a read in progress and notes how many bytes are in the pipe.
func (o *output) count() {
	o.file.SetReadDeadline(time.Now())
	o.mu.Lock()
	o.left = 0
	if raw, err := o.file.SyscallConn(); err == nil {
		raw.Control(func(fd uintptr) { o.left, _ = unix.IoctlGetInt(int(fd), fionread) })
	}
	o.file.SetReadDeadline(time.Time{})
	o.mu.Unlock()
	close(o.counted)
}

func (o *output) Close() error { return o.file.Close() }

// ask closes the child's stdin, then sends SIGTERM to all it started, each
// with the grace period to exit. It reports whether the child exited before SIGTERM.
func (c *child) ask() bool {
	c.trace() // while the processes it started still have it as their parent
	c.stdin.Close()
	if c.exitsWithin(grace) {
		return true
	}
	c.signal(syscall.SIGTERM)
	c.exitsWithin(grace)
	return false
}

// process is an entry of the process table.
type process struct {
	parent, group int
	start         int64 // tells it from a later process with the same pid
}

// trace adds to the tree every descendant of the child's group that left
// it, and returns the table it read. One whose parent had exited before
// it was traced can't be found.
func (c *child) trace() map[int]process {
	all := processes()
	children := map[int][]int{}
	var next []int
	for pid, p := range all {
		children[p.parent] = append(children[p.parent], pid)
		if p.group == c.cmd.Process.Pid {
			next = append(next, pid)
		}
	}
	seen := map[int]bool{}
	for len(next) > 0 {
		pid := next[len(next)-1]
		next = next[:len(next)-1]
		if seen[pid] {
			continue
		}
		seen[pid] = true
		if all[pid].group != c.cmd.Process.Pid {
			c.tree[pid] = all[pid].start
		}
		next = append(next, children[pid]...)
	}
	return all
}

// signal sends sig to the child's group, and by pid to each process that
// left it and still runs.
func (c *child) signal(sig syscall.Signal) {
	all := c.trace()
	syscall.Kill(-c.cmd.Process.Pid, sig)
	for pid, start := range c.tree {
		if p, ok := all[pid]; ok && p.start == start {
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

// stop ends the child and what it started and reports whether the child exited
// by itself. Messages it wrote can still be read.
func (c *child) stop() bool {
	c.stop1.Do(func() { close(c.stopping) })
	<-c.done
	return c.byItself
}

// lastLine is the child's last line of stderr, once it has stopped.
func (c *child) lastLine() string { return <-c.last }

// logStderr logs each line from read and keeps the last ones in p; the
// channel gets the last line once read ends.
func (h *Host) logStderr(p *program, read io.ReadCloser) <-chan string {
	last := make(chan string, 1)
	go func() {
		defer read.Close()
		line := ""
		lines := bufio.NewScanner(read)
		lines.Buffer(nil, 64<<10)
		for lines.Scan() {
			line = strings.TrimSpace(lines.Text())
			if line == "" {
				continue
			}
			h.mu.Lock()
			slog.Info("[" + p.spec.Name + "] " + line)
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
			s.mu.Lock()
			s.calls[req.ID] = true
			s.mu.Unlock()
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
			s.mu.Lock()
			delete(s.calls, resp.ID)
			first := !s.answered
			s.answered = true
			s.mu.Unlock()
			if first {
				h.answered(s.program)
			}
		}
		if err := s.up.Write(ctx, msg); err != nil {
			if req, ok := msg.(*jsonrpc.Request); ok && req.IsCall() {
				refusal := &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: "no client stream is open for this request"}
				s.child.conn.Write(ctx, &jsonrpc.Response{ID: req.ID, Error: refusal})
			}
		}
	}
}

// busy holds s's idle timer while a request of the harness is open, such as
// its GET stream, so only a harness that has gone quiet or away idles out.
func (h *Host) busy(s *session) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.open++
	s.idle.Stop()
}

// free starts s's idle timer again once its last open request ends.
func (h *Host) free(s *session) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.used = time.Now()
	if s.open--; s.open == 0 {
		s.idle.Reset(h.idle)
	}
}

// evictLocked ends, while p has more than h.most sessions, the least
// recently used of those with no request open, other than keep. A session
// in use is never ended, even if p stays over the cap. The caller holds h.mu.
func (h *Host) evictLocked(p *program, keep *session) {
	for len(p.sessions) > h.most {
		var oldest *session
		var oldestUsed time.Time
		for _, s := range p.sessions {
			s.mu.Lock()
			idle, used := s.open == 0, s.used
			s.mu.Unlock()
			if s != keep && idle && (oldest == nil || used.Before(oldestUsed)) {
				oldest, oldestUsed = s, used
			}
		}
		if oldest == nil {
			return
		}
		delete(p.sessions, oldest.id) // end finds it gone and stops the child
		h.stopping.Go(func() { h.end(oldest, nil) })
	}
}

// expire ends an idle session, unless Close has taken over: the stopping
// group only grows under h.mu before Close, so Close waits for all of it.
func (h *Host) expire(s *session) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.closed {
		h.stopping.Go(func() { h.end(s, nil) })
	}
}

// end stops the session's child and its process group, once. lost is why
// the connection to the child broke, or nil when CoatCheck ended the
// session. A lost child counts toward the backoff. The calls left get an
// error before the session closes, so the harness sees why and then a 404.
func (h *Host) end(s *session, lost error) {
	s.end.Do(func() {
		h.mu.Lock()
		if s.program.sessions[s.id] == s {
			delete(s.program.sessions, s.id)
		}
		name, closed := s.program.spec.Name, h.closed
		h.mu.Unlock()
		s.idle.Stop()
		s.settled.Stop()
		byItself := s.child.stop()
		last := s.child.lastLine()
		why := "coatcheck: " + name + ": stopped"
		switch {
		case lost != nil:
			cause := reason(s.child.cmd, byItself, lost, last)
			h.exited(s, cause)
			why = "coatcheck: " + name + ": exited: " + cause
		case closed:
			why = "coatcheck: " + ErrStopping.Error()
		}
		s.mu.Lock()
		for id := range s.calls {
			failure := &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: why}
			s.up.Write(context.Background(), &jsonrpc.Response{ID: id, Error: failure})
		}
		s.mu.Unlock()
		s.up.Close()
	})
}

// reason is why a child ended: its exit status when it exited by itself,
// else what broke, and its last line of stderr.
func reason(cmd *exec.Cmd, byItself bool, lost error, last string) string {
	why := lost.Error()
	if byItself {
		why = cmd.ProcessState.String()
	}
	if last != "" {
		why += ": " + last
	}
	return why
}

// exited records why s's child ended.
func (h *Host) exited(s *session, why string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	p := s.program
	p.trouble = "keeps exiting: " + why
	if quick := time.Since(s.started) < h.quick; quick {
		h.failLocked(p)
	}
}

// settled resets the failures once s's child is still alive past the quick
// window, answered or not.
func (h *Host) settled(s *session) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if s.program.sessions[s.id] == s {
		s.program.failures, s.program.backoff = 0, 0
	}
}

// failed records a child that could not start.
func (h *Host) failed(p *program, why string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	p.trouble = "can't start: " + why
	h.failLocked(p)
}

func (h *Host) failLocked(p *program) {
	p.failures++
	if p.failures >= maxFailures {
		p.backoff = min(max(time.Second, 2*p.backoff), maxBackoff)
		p.until = time.Now().Add(p.backoff)
	}
}

// answered clears a failed check once a child answers initialize.
func (h *Host) answered(p *program) {
	h.mu.Lock()
	defer h.mu.Unlock()
	p.checkErr = nil
}

// check starts p's command once and initializes it, as a harness would,
// within 10 seconds, unless p.stopCheck ends it first. The caller holds h.mu.
func (h *Host) check(p *program) {
	stopped, stop := context.WithCancelCause(context.Background())
	ctx, cancel := context.WithTimeoutCause(stopped, 10*time.Second, errors.New("no answer to initialize within 10s"))
	done := make(chan struct{})
	p.checking, p.stopCheck = done, stop
	spec := p.spec
	h.stopping.Go(func() {
		defer cancel()
		err := h.probe(ctx, spec, p)
		h.mu.Lock()
		p.checking, p.checkErr = nil, err
		h.mu.Unlock()
		close(done)
	})
}

func (h *Host) probe(ctx context.Context, spec Spec, p *program) error {
	c, err := h.spawn(p, spec)
	if err != nil {
		return err
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "coatcheck"}, nil)
	session, err := client.Connect(ctx, connected{c.conn}, &mcp.ClientSessionOptions{ProtocolVersion: "2025-11-25"})
	// As a session ends: the child gets to exit while its stdout is read.
	byItself := c.stop()
	if err == nil {
		session.Close()
	}
	c.conn.Close()
	switch {
	case err == nil:
		return nil
	case ctx.Err() != nil:
		return context.Cause(ctx)
	case byItself && c.cmd.ProcessState.Success(): // "exit status 0" reads like success
		byItself, err = false, errors.New("exited before answering initialize")
	}
	return errors.New(reason(c.cmd, byItself, err, c.lastLine()))
}

// connected is a transport whose connection is already open.
type connected struct{ conn mcp.Connection }

func (c connected) Connect(context.Context) (mcp.Connection, error) { return c.conn, nil }
