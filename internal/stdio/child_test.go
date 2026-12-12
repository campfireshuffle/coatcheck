package stdio

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The test binary runs itself as the stdio server under test when
// TEST_CHILD is set: "serve" for a go-sdk server, "exit" for one that dies
// at once, "answer" for one that answers ANSWERS calls together and exits,
// "chatter" for one that writes a notification every few milliseconds,
// "farewell" for one that answers initialize and, once its stdin ends,
// writes one more message and notes in its folder whether that worked,
// "lines" for one that starts a chatter outside its group, writes 300
// notifications, prints the chatter's pid on stderr and exits, "detach" for
// one that starts a sleep in a session of its own, holding the FIFO, writes
// the sleep's pid and its own to it and waits, "leave" for one that starts
// a detach in its group and exits once its stdin ends, "term" for one that
// ignores SIGTERM and starts a "trap" in a session of its own, and "trap"
// for one that, holding the FIFO, writes its pid to it and on SIGTERM
// writes term to the file out and exits.
func TestMain(m *testing.M) {
	switch os.Getenv("TEST_CHILD") {
	case "detach":
		fifo, err := os.OpenFile(os.Getenv("FIFO"), os.O_WRONLY, 0)
		if err != nil {
			os.Exit(1)
		}
		sleep := exec.Command("sleep", "1000")
		sleep.Stdout = fifo
		sleep.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := sleep.Start(); err != nil {
			os.Exit(1)
		}
		fmt.Fprintln(fifo, sleep.Process.Pid, os.Getpid())
		fifo.Close()
		time.Sleep(time.Hour)
	case "leave":
		helper := exec.Command(os.Args[0])
		helper.Env = append(os.Environ(), "TEST_CHILD=detach")
		if err := helper.Start(); err != nil {
			os.Exit(1)
		}
		io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	case "term":
		signal.Ignore(syscall.SIGTERM)
		helper := exec.Command(os.Args[0])
		helper.Env = append(os.Environ(), "TEST_CHILD=trap")
		helper.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := helper.Start(); err != nil {
			os.Exit(1)
		}
		time.Sleep(time.Hour)
	case "trap":
		terms := make(chan os.Signal, 1)
		signal.Notify(terms, syscall.SIGTERM)
		fifo, err := os.OpenFile(os.Getenv("FIFO"), os.O_WRONLY, 0)
		if err != nil {
			os.Exit(1)
		}
		fmt.Fprintln(fifo, os.Getpid())
		<-terms
		os.WriteFile("out", []byte("term\n"), 0o600)
		os.Exit(0)
	case "serve":
		serve()
		os.Exit(0)
	case "exit":
		for i := range 25 {
			fmt.Fprintln(os.Stderr, "line", i)
		}
		fmt.Fprintln(os.Stderr, "boom")
		os.Exit(1)
	case "answer":
		answer()
		os.Exit(0)
	case "farewell":
		farewell()
		os.Exit(0)
	case "chatter":
		for {
			if _, err := fmt.Println(`{"jsonrpc":"2.0","method":"notifications/message","params":{"level":"info","data":"still here"}}`); err != nil {
				os.Exit(1)
			}
			time.Sleep(20 * time.Millisecond)
		}
	case "lines":
		chatter := exec.Command(os.Args[0])
		chatter.Env = append(os.Environ(), "TEST_CHILD=chatter")
		chatter.Stdout = os.Stdout
		chatter.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := chatter.Start(); err != nil {
			os.Exit(1)
		}
		for i := range 300 {
			fmt.Printf(`{"jsonrpc":"2.0","method":"n","params":{"i":%d}}`+"\n", i)
		}
		fmt.Fprintln(os.Stderr, chatter.Process.Pid)
		os.Exit(0)
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	os.Exit(m.Run())
}

func serve() {
	server := mcp.NewServer(&mcp.Implementation{Name: "child", Version: "1"}, nil)
	count := 0
	raw := func(name string, handler func(*mcp.CallToolRequest) (*mcp.CallToolResult, error)) {
		server.AddTool(&mcp.Tool{Name: name, InputSchema: json.RawMessage(`{"type":"object","x-unknown":{"ü":"✓"}}`), Meta: mcp.Meta{"x-tool": "🧥"}},
			func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) { return handler(req) })
	}
	raw("echo", func(req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{
			Content:           []mcp.Content{&mcp.TextContent{Text: string(req.Params.Arguments)}},
			StructuredContent: json.RawMessage(req.Params.Arguments),
			Meta:              req.Params.Meta,
		}, nil
	})
	raw("count", func(*mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		count++
		return &mcp.CallToolResult{StructuredContent: map[string]int{"count": count, "pid": os.Getpid()}}, nil
	})
	raw("fail", func(*mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return nil, &jsonrpc.Error{Code: -32042, Message: "needs a sign-in ✓", Data: json.RawMessage(`{"url":"https://example.com/<a>&b","ü":[1,2]}`)}
	})
	raw("big", func(*mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: strings.Repeat("é🧥", 1<<20)}}}, nil
	})
	raw("huge", func(*mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: strings.Repeat("x", 17<<20)}}}, nil
	})
	raw("env", func(*mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		dir, _ := os.Getwd()
		return &mcp.CallToolResult{StructuredContent: map[string]any{"env": os.Environ(), "cwd": dir}}, nil
	})
	// roots asks the client for its roots, which needs a stream to the client.
	raw("roots", func(req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, err := req.Session.ListRoots(ctx, nil)
		return &mcp.CallToolResult{StructuredContent: map[string]string{"error": err.Error()}}, nil
	})
	// hang opens the FIFO, so the caller knows the call arrived, and never answers.
	raw("hang", func(*mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		os.OpenFile(os.Getenv("FIFO"), os.O_WRONLY, 0)
		select {}
	})
	raw("crash", func(*mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		fmt.Fprintln(os.Stderr, "dying")
		os.Exit(3)
		return nil, nil
	})
	// spawn starts a grandchild that holds the FIFO open until it dies, and
	// the child's stdout or stderr too when asked, from its own group if
	// asked, and writes to it if asked.
	raw("spawn", func(req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if where, ok := strings.CutPrefix(string(req.Params.Arguments), `{"detach":`); ok {
			helper := exec.Command(os.Args[0])
			helper.Env = append(os.Environ(), "TEST_CHILD=detach")
			helper.SysProcAttr = &syscall.SysProcAttr{Setsid: where == `"own"}`}
			if err := helper.Start(); err != nil {
				return nil, err
			}
			go helper.Wait()
			return &mcp.CallToolResult{StructuredContent: map[string]int{"pid": os.Getpid(), "grandchild": helper.Process.Pid}}, nil
		}
		fifo, err := os.OpenFile(os.Getenv("FIFO"), os.O_WRONLY, 0)
		if err != nil {
			return nil, err
		}
		defer fifo.Close()
		sleep := exec.Command("sleep", "1000")
		sleep.Stdout = fifo
		switch string(req.Params.Arguments) {
		case `{"hold":"stdout"}`:
			sleep.Stdout, sleep.Stderr = os.Stdout, fifo
		case `{"hold":"stdout","group":"own"}`:
			sleep.Stdout, sleep.Stderr = os.Stdout, fifo
			sleep.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		case `{"hold":"stdout","group":"own","write":true}`:
			sleep = exec.Command(os.Args[0])
			sleep.Env = append(os.Environ(), "TEST_CHILD=chatter")
			sleep.Stdout, sleep.Stderr = os.Stdout, fifo
			sleep.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		case `{"hold":"stderr","group":"own","write":true}`:
			sleep = exec.Command(os.Args[0])
			sleep.Env = append(os.Environ(), "TEST_CHILD=chatter")
			sleep.Stdout, sleep.Stderr = os.Stderr, fifo
			sleep.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		}
		if err := sleep.Start(); err != nil {
			return nil, err
		}
		return &mcp.CallToolResult{StructuredContent: map[string]int{"pid": os.Getpid(), "grandchild": sleep.Process.Pid}}, nil
	})
	server.Run(context.Background(), &mcp.StdioTransport{})
}

// answer answers initialize, then waits for ANSWERS tool calls and writes
// every result at once, each after more log lines than a pipe holds, and
// exits.
func answer() {
	want, _ := strconv.Atoi(os.Getenv("ANSWERS"))
	decoder := json.NewDecoder(os.Stdin)
	var ids []json.RawMessage
	for len(ids) < want {
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if decoder.Decode(&msg) != nil {
			return
		}
		switch msg.Method {
		case "initialize":
			fmt.Printf(`{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{}},"serverInfo":{"name":"child","version":"1"}}}`+"\n", msg.ID)
		case "tools/call":
			ids = append(ids, msg.ID)
		}
	}
	var out strings.Builder
	for _, id := range ids {
		for range 1000 {
			out.WriteString(`{"jsonrpc":"2.0","method":"notifications/message","params":{"level":"info","data":"working"}}` + "\n")
		}
		fmt.Fprintf(&out, `{"jsonrpc":"2.0","id":%s,"result":{"content":[{"type":"text","text":"done"}]}}`+"\n", id)
	}
	os.Stdout.WriteString(out.String())
}

// farewell answers initialize, then, once stdin ends, writes a message and
// records in the file farewell whether it could.
func farewell() {
	signal.Ignore(syscall.SIGPIPE)
	decoder := json.NewDecoder(os.Stdin)
	for {
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if decoder.Decode(&msg) != nil {
			break
		}
		if msg.Method == "initialize" {
			fmt.Printf(`{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-11-25","capabilities":{},"serverInfo":{"name":"child","version":"1"}}}`+"\n", msg.ID)
		}
	}
	result := "wrote"
	if _, err := fmt.Println(`{"jsonrpc":"2.0","method":"notifications/message","params":{"level":"info","data":"bye"}}`); err != nil {
		result = err.Error()
	}
	os.WriteFile("farewell", []byte(result), 0o600)
}
