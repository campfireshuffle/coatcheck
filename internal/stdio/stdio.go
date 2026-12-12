// Package stdio serves stdio MCP servers over Streamable HTTP. Each HTTP
// session gets its own child process, started by its initialize. The go-sdk
// transports speak both sides; a pump passes messages between them
// unchanged.
//
//	harness ── HTTP ──▶ StreamableServerTransport ◀─ pump ─▶ CommandTransport ── stdin/stdout ──▶ child
package stdio

import (
	"bufio"
	"bytes"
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
// anything. A pipe, list or redirect needs a shell, so it is an error.
func Words(command string) ([]string, error) {
	parser := shellwords.NewParser()
	words, err := parser.Parse(command)
	switch {
	case err != nil:
		return nil, err
	case parser.Position >= 0:
		operator := strings.TrimLeft(command[parser.Position:], "0123456789")[:1]
		return nil, fmt.Errorf("unquoted %s: run it with sh -c '…'", operator)
	case len(words) == 0:
		return nil, errors.New("command is empty")
	}
	return words, nil
}

const (
	maxBody     = 16 << 20
	stderrLines = 20
	// A child that exits this soon after starting failed; one that lived
	// longer resets the count. After maxFailures in a row new sessions wait.
	quickExit   = 10 * time.Second
	maxFailures = 3
	maxBackoff  = 5 * time.Minute
)

// Host runs the children of every stdio server.
type Host struct {
	env  func() []string
	idle time.Duration // a session with no requests for this long ends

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
	exited   string    // why the last child ended on its own
	stderr   []string  // the last lines any child wrote

	checking chan struct{} // closed when the check ends
	checkErr error
}

// New is a host for specs, by server ID, whose children get env plus their own variables.
func New(env func() []string, specs map[string]Spec) *Host {
	h := &Host{env: env, idle: 8 * time.Hour, programs: map[string]*program{}}
	for id, spec := range specs {
		h.programs[id] = &program{spec: spec, sessions: map[string]*session{}}
	}
	return h
}

// Configure switches to specs. A server removed or running something else
// loses its sessions; a new or changed one is checked.
func (h *Host) Configure(specs map[string]Spec) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for id, p := range h.programs {
		if spec, ok := specs[id]; ok && spec.same(p.spec) {
			p.spec.Name = spec.Name
			continue
		}
		delete(h.programs, id)
		for _, s := range p.sessions {
			h.stopping.Go(func() { h.end(s, false) })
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
		st.Trouble = "keeps exiting: " + p.exited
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

// Close ends every session and waits for the children to stop, until ctx ends.
func (h *Host) Close(ctx context.Context) error {
	h.mu.Lock()
	h.closed = true
	for _, p := range h.programs {
		for _, s := range p.sessions {
			h.stopping.Go(func() { h.end(s, false) })
		}
	}
	h.mu.Unlock()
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
			http.Error(w, "session not found", http.StatusNotFound)
		case r.Method == http.MethodDelete:
			h.end(s, false)
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet || r.Method == http.MethodPost:
			s.idle.Reset(h.idle)
			r.Body = http.MaxBytesReader(w, r.Body, maxBody)
			s.http.ServeHTTP(w, r)
		default:
			w.Header().Set("Allow", "GET, POST, DELETE")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		http.Error(w, err.Error(), http.StatusRequestEntityTooLarge)
		return
	}
	if msg, err := jsonrpc.DecodeMessage(body); r.Method != http.MethodPost || err != nil || !initialize(msg) {
		http.Error(w, "send initialize first: this server needs a session", http.StatusBadRequest)
		return
	}
	s, err := h.start(id)
	var busy backingOff
	switch {
	case errors.As(err, &busy):
		w.Header().Set("Retry-After", fmt.Sprint(int(busy.wait.Seconds())+1))
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	case err != nil:
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	s.http.ServeHTTP(w, r)
}

func initialize(msg jsonrpc.Message) bool {
	req, ok := msg.(*jsonrpc.Request)
	return ok && req.IsCall() && req.Method == "initialize"
}

type backingOff struct {
	name, why string
	wait      time.Duration
}

func (e backingOff) Error() string { return e.name + " keeps exiting: " + e.why }

// session is one harness session and the child that serves it.
type session struct {
	id      string
	program *program
	http    *mcp.StreamableServerTransport
	up      mcp.Connection // the harness
	child   mcp.Connection
	cmd     *exec.Cmd
	stderr  <-chan string // its last line, once the child and its group stop writing
	started time.Time
	idle    *time.Timer
	end     sync.Once

	mu       sync.Mutex
	calls    map[jsonrpc.ID]bool // the harness's, still unanswered
	answered bool                // the child answered initialize
}

// start runs a child for a new session of the server with this ID.
func (h *Host) start(id string) (*session, error) {
	h.mu.Lock()
	p := h.programs[id]
	if p == nil || h.closed {
		h.mu.Unlock()
		return nil, errors.New("no such server")
	}
	if wait := time.Until(p.until); p.failures >= maxFailures && wait > 0 {
		h.mu.Unlock()
		return nil, backingOff{p.spec.Name, p.exited, wait}
	}
	spec := p.spec
	h.mu.Unlock()

	s := &session{id: rand.Text(), program: p, started: time.Now(), calls: map[jsonrpc.ID]bool{}}
	cmd, err := h.command(spec)
	if err == nil {
		s.cmd = cmd
		s.child, s.stderr, err = h.run(p, cmd, 0)
	}
	if err != nil {
		h.failed(p, err.Error())
		return nil, err
	}
	s.http = &mcp.StreamableServerTransport{SessionID: s.id}
	s.up, _ = s.http.Connect(context.Background()) // fails only when connected twice
	s.idle = time.AfterFunc(h.idle, func() { h.stopping.Go(func() { h.end(s, false) }) })

	h.mu.Lock()
	running := h.programs[id] == p && !h.closed
	if running {
		p.sessions[s.id] = s
	}
	h.mu.Unlock()
	if !running {
		h.end(s, false)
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
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	dir := home
	switch {
	case spec.Cwd == "~":
	case strings.HasPrefix(spec.Cwd, "~/"):
		dir = home + spec.Cwd[1:]
	case spec.Cwd != "":
		dir = spec.Cwd
	}
	return &exec.Cmd{Path: program, Args: words, Env: env, Dir: dir, SysProcAttr: &syscall.SysProcAttr{Setpgid: true}}, nil
}

// run starts cmd over a CommandTransport. Its stderr goes to the log and
// to p's last lines; the channel gets the last line once every process
// holding stderr has closed it.
func (h *Host) run(p *program, cmd *exec.Cmd, terminate time.Duration) (mcp.Connection, <-chan string, error) {
	read, write, err := os.Pipe()
	if err != nil {
		return nil, nil, err
	}
	cmd.Stderr = write
	conn, err := (&mcp.CommandTransport{Command: cmd, TerminateDuration: terminate}).Connect(context.Background())
	write.Close()
	if err != nil {
		read.Close()
		return nil, nil, err
	}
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
	return conn, last, nil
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
		if err := s.child.Write(ctx, msg); err != nil {
			h.end(s, true)
			return
		}
	}
}

// fromChild passes the child's messages to the harness. Its requests that
// can't reach the harness get an error, so the child never waits for them.
func (h *Host) fromChild(s *session) {
	ctx := context.Background()
	for {
		msg, err := s.child.Read(ctx)
		if err != nil {
			h.end(s, true)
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
				s.child.Write(ctx, &jsonrpc.Response{ID: req.ID, Error: refusal})
			}
		}
	}
}

// end stops the session's child and its process group, once. A child that
// exited on its own counts toward the backoff, and the calls it left get an
// error before the session closes, so the harness sees why and then a 404.
func (h *Host) end(s *session, exited bool) {
	s.end.Do(func() {
		h.mu.Lock()
		if s.program.sessions[s.id] == s {
			delete(s.program.sessions, s.id)
		}
		h.mu.Unlock()
		s.idle.Stop()
		err := s.child.Close()
		syscall.Kill(-s.cmd.Process.Pid, syscall.SIGKILL)
		last := ""
		select {
		case last = <-s.stderr:
		case <-time.After(time.Second): // something outside the group holds stderr
		}
		if exited {
			why := reason(s.cmd, err, last)
			name := h.exited(s, why)
			s.mu.Lock()
			for id := range s.calls {
				failure := &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: name + " exited: " + why}
				s.up.Write(context.Background(), &jsonrpc.Response{ID: id, Error: failure})
			}
			s.mu.Unlock()
		}
		s.up.Close()
	})
}

// reason is why a child ended: its exit status and last line of stderr.
func reason(cmd *exec.Cmd, err error, last string) string {
	why := "exited"
	switch {
	case cmd.ProcessState != nil:
		why = cmd.ProcessState.String()
	case err != nil:
		why = err.Error()
	}
	if last != "" {
		why += ": " + last
	}
	return why
}

// exited records why s's child ended and returns its server's name.
func (h *Host) exited(s *session, why string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	s.mu.Lock()
	quick := time.Since(s.started) < quickExit
	s.mu.Unlock()
	p := s.program
	p.exited = why
	if quick {
		h.failLocked(p)
	} else {
		p.failures, p.backoff = 0, 0
	}
	return p.spec.Name
}

// failed records a child that could not start.
func (h *Host) failed(p *program, why string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	p.exited = why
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
// within 10 seconds. The caller holds h.mu.
func (h *Host) check(p *program) {
	done := make(chan struct{})
	p.checking = done
	spec := p.spec
	go func() {
		err := h.probe(spec, p)
		h.mu.Lock()
		p.checking, p.checkErr = nil, err
		h.mu.Unlock()
		close(done)
	}()
}

func (h *Host) probe(spec Spec, p *program) error {
	cmd, err := h.command(spec)
	if err != nil {
		return err
	}
	conn, last, err := h.run(p, cmd, time.Second)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "coatcheck"}, nil)
	session, err := client.Connect(ctx, connected{conn}, &mcp.ClientSessionOptions{ProtocolVersion: "2025-11-25"})
	if err == nil {
		session.Close()
	} else {
		conn.Close()
	}
	syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	if err == nil {
		return nil
	}
	line := ""
	select {
	case line = <-last:
	case <-time.After(time.Second):
	}
	if ctx.Err() != nil {
		return errors.New("no answer to initialize within 10s")
	}
	return errors.New(reason(cmd, err, line))
}

// connected is a transport whose connection is already open.
type connected struct{ conn mcp.Connection }

func (c connected) Connect(context.Context) (mcp.Connection, error) { return c.conn, nil }
