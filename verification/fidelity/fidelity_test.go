package fidelity

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/server"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/zalando/go-keyring"
)

var soak = flag.Duration("fidelity-soak", 0, "run fresh differential seeds for this duration")

func TestMain(m *testing.M) {
	keyring.MockInit()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	os.Exit(m.Run())
}

type exchange struct {
	Method, Query, Body string
	Headers             http.Header
	Status              int
	ResponseHeaders     http.Header
	Response            string
}

type journal struct {
	mu        sync.Mutex
	requests  []exchange
	responses []*responseRecord
	events    []string
}

type responseRecord struct {
	mu sync.Mutex
	exchange
	rawHeaders http.Header
	data       bytes.Buffer
}

func encode(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(fmt.Errorf("invalid transcript fixture: %w", err))
	}
	return string(b)
}

func (j *journal) event(kind string, v any) {
	entry := kind + ":" + encode(v)
	j.mu.Lock()
	defer j.mu.Unlock()
	j.events = append(j.events, entry)
}

// Authorization/Cookie/Origin are the only permitted application differences.
// Date is generated separately per run. HTTP requires intermediaries to remove
// Connection (RFC 9110 section 7.6.1); record that transport qualification in the
// README rather than silently treating it as an application exception.
func headers(h http.Header, response bool) http.Header {
	h = h.Clone()
	if response {
		h.Del("Date")
		h.Del("Connection") // Hop-by-hop, not an end-to-end application header.
	} else {
		for _, k := range []string{"Authorization", "Cookie", "Origin"} {
			h.Del(k)
		}
	}
	return h
}

func requestRecord(r *http.Request, body []byte) exchange {
	return exchange{Method: r.Method, Query: r.URL.RawQuery, Headers: headers(r.Header, false), Body: string(body)}
}

func (j *journal) upstream(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "fixture read: "+err.Error(), http.StatusBadRequest)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(b))
		j.mu.Lock()
		j.requests = append(j.requests, requestRecord(r, b))
		j.mu.Unlock()
		w.Header().Set("X-Fidelity-Response", "preserve-me")
		next.ServeHTTP(w, r)
	})
}

type transport struct {
	j    *journal
	base http.RoundTripper
}

func (t transport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header = r.Header.Clone()
	r.Header.Set("X-Fidelity-Request", "preserve-me")
	r.Header.Set("Authorization", "Bearer harness-only")
	r.Header.Set("Cookie", "harness=only")
	r.Header.Set("Origin", "http://"+r.URL.Host)
	var b []byte
	if r.Body != nil {
		var err error
		b, err = io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		r.Body = io.NopCloser(bytes.NewReader(b))
	}
	rec := &responseRecord{exchange: requestRecord(r, b)}
	resp, err := t.base.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	rec.Status = resp.StatusCode
	rec.rawHeaders = resp.Header.Clone()
	rec.ResponseHeaders = headers(resp.Header, true)
	t.j.mu.Lock()
	t.j.responses = append(t.j.responses, rec)
	t.j.mu.Unlock()
	resp.Body = &recordBody{ReadCloser: resp.Body, rec: rec}
	return resp, nil
}

type recordBody struct {
	io.ReadCloser
	rec *responseRecord
}

func (b *recordBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.rec.mu.Lock()
	b.rec.data.Write(p[:n])
	b.rec.mu.Unlock()
	return n, err
}

func (j *journal) snapshot() []string {
	j.mu.Lock()
	defer j.mu.Unlock()
	var result []string
	for _, r := range j.requests {
		result = append(result, "upstream:"+encode(r))
	}
	for _, r := range j.responses {
		r.mu.Lock()
		e := r.exchange
		e.Response = r.data.String()
		r.mu.Unlock()
		result = append(result, "downstream:"+encode(e))
	}
	// Independent HTTP streams may complete in either order. Body order within
	// each stream is retained, as is the exact JSON and SSE framing.
	sort.Strings(result)
	return append(result, j.events...)
}

type input struct {
	Text string `json:"text"`
}

func result(text string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}
}

type runResult struct {
	trace              []string
	rawResponseHeaders []string
	streamed           bool
	deletes            int
}

func listener(port int) (*httptest.Server, error) {
	s := httptest.NewUnstartedServer(nil)
	s.Listener.Close()
	var err error
	s.Listener, err = net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	return s, err
}

func run(ctx context.Context, seed uint64, proxied bool, mutant string, query string) (out runResult, err error) {
	j := new(journal)
	var finished atomic.Bool
	var early atomic.Bool
	gate := make(chan struct{})
	var release sync.Once
	unblock := func() { release.Do(func() { close(gate) }) }
	changed := make(chan struct{}, 1)
	progressDone := make(chan struct{}, 1)
	s := mcp.NewServer(&mcp.Implementation{Name: "fidelity-server", Version: "1"}, &mcp.ServerOptions{
		GetSessionID:              func() string { return fmt.Sprintf("fidelity-%d", seed) },
		SupportedProtocolVersions: []string{"2025-11-25"},
	})
	mcp.AddTool(s, &mcp.Tool{Name: "echo"}, func(_ context.Context, _ *mcp.CallToolRequest, in input) (*mcp.CallToolResult, any, error) {
		return result(in.Text), nil, nil
	})
	mcp.AddTool(s, &mcp.Tool{Name: "progress"}, func(ctx context.Context, req *mcp.CallToolRequest, in input) (*mcp.CallToolResult, any, error) {
		if err := req.Session.NotifyProgress(ctx, &mcp.ProgressNotificationParams{ProgressToken: req.Params.GetProgressToken(), Progress: 1, Total: 2, Message: in.Text}); err != nil {
			return nil, nil, err
		}
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		}
		finished.Store(true)
		if err := req.Session.NotifyProgress(ctx, &mcp.ProgressNotificationParams{ProgressToken: req.Params.GetProgressToken(), Progress: 2, Total: 2, Message: in.Text}); err != nil {
			return nil, nil, err
		}
		return result("progress-complete"), nil, nil
	})
	mcp.AddTool(s, &mcp.Tool{Name: "sample"}, func(ctx context.Context, req *mcp.CallToolRequest, in input) (*mcp.CallToolResult, any, error) {
		r, err := req.Session.CreateMessage(ctx, &mcp.CreateMessageParams{MaxTokens: 7, Messages: []*mcp.SamplingMessage{{Role: "user", Content: &mcp.TextContent{Text: in.Text}}}})
		if err != nil {
			return nil, nil, err
		}
		return result(r.Content.(*mcp.TextContent).Text), nil, nil
	})
	mcp.AddTool(s, &mcp.Tool{Name: "change"}, func(_ context.Context, _ *mcp.CallToolRequest, _ input) (*mcp.CallToolResult, any, error) {
		mcp.AddTool(s, &mcp.Tool{Name: "added"}, func(_ context.Context, _ *mcp.CallToolRequest, in input) (*mcp.CallToolResult, any, error) {
			return result(in.Text), nil, nil
		})
		return result("changed"), nil, nil
	})
	s.AddResource(&mcp.Resource{URI: "test://fidelity/data", Name: "data", MIMEType: "text/plain"}, func(_ context.Context, _ *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: "test://fidelity/data", MIMEType: "text/plain", Text: fmt.Sprintf("seed=%d\n雪\x00", seed)}}}, nil
	})
	s.AddPrompt(&mcp.Prompt{Name: "greet", Arguments: []*mcp.PromptArgument{{Name: "name", Required: true}}}, func(_ context.Context, r *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		return &mcp.GetPromptResult{Messages: []*mcp.PromptMessage{{Role: "user", Content: &mcp.TextContent{Text: r.Params.Arguments["name"]}}}}, nil
	})
	upstream, err := listener(17810)
	if err != nil {
		return out, err
	}
	upstream.Config.Handler = j.upstream(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s }, nil))
	upstream.Start()
	defer upstream.Close()
	endpoint := upstream.URL + "/mcp" + query
	var route *httptest.Server
	if proxied {
		route, err = listener(17811)
		if err != nil {
			return out, err
		}
		cfg := &config.Config{Listen: route.Listener.Addr().String(), Profiles: map[string]*config.Profile{"test": {Servers: map[string]*config.Server{"mock": {URL: upstream.URL + "/mcp"}}}}}
		h := server.New("unused", cfg, fstest.MapFS{"index.html": {Data: []byte("test")}}).Handler()
		route.Config.Handler = mutate(h, mutant, unblock)
		route.Start()
		endpoint = route.URL + "/test/mock/mcp" + query
	}
	base := http.DefaultTransport.(*http.Transport).Clone()
	client := mcp.NewClient(&mcp.Implementation{Name: "fidelity-client", Version: "1"}, &mcp.ClientOptions{
		CreateMessageHandler: func(_ context.Context, r *mcp.CreateMessageRequest) (*mcp.CreateMessageResult, error) {
			j.event("sampling-request", r.Params)
			res := &mcp.CreateMessageResult{Role: "assistant", Model: "fixture", Content: &mcp.TextContent{Text: "sampled:" + r.Params.Messages[0].Content.(*mcp.TextContent).Text}, StopReason: "endTurn"}
			j.event("sampling-response", res)
			return res, nil
		},
		ProgressNotificationHandler: func(_ context.Context, r *mcp.ProgressNotificationClientRequest) {
			j.event("progress", r.Params)
			if r.Params.Progress == 1 {
				early.Store(!finished.Load())
				unblock()
			} else if r.Params.Progress == 2 {
				progressDone <- struct{}{}
			}
		},
		ToolListChangedHandler: func(_ context.Context, r *mcp.ToolListChangedRequest) {
			j.event("tools/list_changed", r.Params)
			select {
			case changed <- struct{}{}:
			default:
			}
		},
	})
	var session *mcp.ClientSession
	defer func() {
		unblock()
		if session != nil {
			if e := session.Close(); err == nil {
				err = e
			}
		}
		if route != nil {
			route.Close()
		}
		upstream.Close()
		base.CloseIdleConnections()
		out.trace = j.snapshot()
		for _, r := range j.responses {
			h := r.rawHeaders.Clone()
			h.Del("Date")
			out.rawResponseHeaders = append(out.rawResponseHeaders, r.Method+":"+r.Body+":"+encode(h))
		}
		sort.Strings(out.rawResponseHeaders)
		out.streamed = early.Load()
		for _, r := range j.requests {
			if r.Method == http.MethodDelete {
				out.deletes++
			}
		}
	}()
	session, err = client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: endpoint, HTTPClient: &http.Client{Transport: transport{j, base}}, MaxRetries: -1}, &mcp.ClientSessionOptions{ProtocolVersion: "2025-11-25"})
	if err != nil {
		return out, fmt.Errorf("connect: %w", err)
	}
	j.event("initialize", session.InitializeResult())
	rng := rand.New(rand.NewPCG(seed, seed^0x5eed))
	text := fmt.Sprintf("value-%x 雪 \" \\ \n", rng.Uint64())
	ops := []func() error{
		func() error { v, e := session.ListTools(ctx, nil); j.event("tools/list", v); return e },
		func() error { v, e := session.ListResources(ctx, nil); j.event("resources/list", v); return e },
		func() error {
			v, e := session.ReadResource(ctx, &mcp.ReadResourceParams{URI: "test://fidelity/data"})
			j.event("resources/read", v)
			return e
		},
		func() error { v, e := session.ListPrompts(ctx, nil); j.event("prompts/list", v); return e },
		func() error {
			v, e := session.GetPrompt(ctx, &mcp.GetPromptParams{Name: "greet", Arguments: map[string]string{"name": text}})
			j.event("prompts/get", v)
			return e
		},
	}
	rng.Shuffle(len(ops), func(i, k int) { ops[i], ops[k] = ops[k], ops[i] })
	for _, op := range ops {
		if err = op(); err != nil {
			return out, err
		}
	}
	for _, name := range []string{"echo", "progress", "sample", "change", "added", "missing"} {
		v, e := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: input{Text: text}, Meta: mcp.Meta{"progressToken": "token-1", "fidelity": map[string]any{"seed": fmt.Sprint(seed)}}})
		if name == "missing" {
			if e == nil {
				return out, fmt.Errorf("missing tool unexpectedly succeeded")
			}
			j.event("tool-error", e.Error())
			continue
		}
		if e != nil {
			return out, fmt.Errorf("tool %s: %w", name, e)
		}
		if name == "progress" {
			select {
			case <-progressDone:
			case <-ctx.Done():
				return out, ctx.Err()
			}
		}
		if name == "change" {
			select {
			case <-changed:
			case <-ctx.Done():
				return out, ctx.Err()
			}
		}
		j.event("tool/"+name, v)
	}
	return out, nil
}

// Mutants live exclusively in the check. For the buffering mutant, Flush
// releases the server's progress gate without delivering bytes. This avoids a
// deadlock/timeout verdict: the client observes progress only after completion.
func mutate(next http.Handler, kind string, unblock func()) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if kind == "drop-header" {
			r.Header.Del("X-Fidelity-Request")
		}
		if kind == "rewrite-body" && r.Body != nil {
			b, err := io.ReadAll(r.Body)
			if err != nil {
				http.Error(w, "mutant read: "+err.Error(), http.StatusBadRequest)
				return
			}
			b = bytes.ReplaceAll(b, []byte("value-"), []byte("MUTANT"))
			r.Body = io.NopCloser(bytes.NewReader(b))
		}
		if kind == "buffer" && r.Method == http.MethodPost {
			b, err := io.ReadAll(r.Body)
			if err != nil {
				http.Error(w, "mutant read: "+err.Error(), http.StatusBadRequest)
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(b))
			if bytes.Contains(b, []byte(`"name":"progress"`)) {
				bw := &bufferedWriter{header: make(http.Header), unblock: unblock}
				next.ServeHTTP(bw, r)
				for k, v := range bw.header {
					w.Header()[k] = v
				}
				w.WriteHeader(bw.status)
				w.Write(bw.body.Bytes())
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

type bufferedWriter struct {
	header  http.Header
	body    bytes.Buffer
	status  int
	unblock func()
}

func (b *bufferedWriter) Header() http.Header { return b.header }
func (b *bufferedWriter) WriteHeader(s int) {
	if b.status == 0 {
		b.status = s
	}
}
func (b *bufferedWriter) Write(p []byte) (int, error) {
	if b.status == 0 {
		b.status = 200
	}
	return b.body.Write(p)
}
func (b *bufferedWriter) Flush() { b.unblock() }

func difference(a, b []string) string {
	if reflect.DeepEqual(a, b) {
		return ""
	}
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] != b[i] {
			return fmt.Sprintf("entry %d\ndirect: %s\nproxy:  %s", i, a[i], b[i])
		}
	}
	return fmt.Sprintf("trace lengths: direct %d proxy %d", len(a), len(b))
}

func TestFidelity(t *testing.T) {
	for _, seed := range []uint64{1, 7, 42, 20250326} {
		t.Run(fmt.Sprint(seed), func(t *testing.T) { checkSeed(t, seed) })
	}
}
func checkSeed(t *testing.T, seed uint64) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	a, e := run(ctx, seed, false, "", "")
	if e != nil {
		t.Fatalf("direct reference: %v", e)
	}
	b, e := run(ctx, seed, true, "", "")
	if e != nil {
		t.Fatalf("proxy run: %v", e)
	}
	if !a.streamed || !b.streamed {
		t.Error("SSE progress was not delivered before tool completion")
	}
	if a.deletes != 1 || b.deletes != 1 {
		t.Errorf("DELETE on close: direct=%d proxy=%d", a.deletes, b.deletes)
	}
	if diff := difference(a.trace, b.trace); diff != "" {
		t.Error(diff)
	}
}

func TestReference(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	a, err := run(ctx, 42, false, "", "?cursor=client%2Fvalue&extension=1")
	if err != nil {
		t.Fatal(err)
	}
	b, err := run(ctx, 42, false, "", "?cursor=client%2Fvalue&extension=1")
	if err != nil {
		t.Fatal(err)
	}
	if !a.streamed || a.deletes != 1 {
		t.Fatal("direct reference did not stream and delete")
	}
	if diff := difference(a.trace, b.trace); diff != "" {
		t.Fatal(diff)
	}
}

// Keep the literal header anchor visible, even though Connection is hop-by-hop.
// This is a QUESTION about the anchor's scope, not an application defect.
func TestLiteralResponseHeaders(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	a, err := run(ctx, 42, false, "", "")
	if err != nil {
		t.Fatal(err)
	}
	b, err := run(ctx, 42, true, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if diff := difference(a.rawResponseHeaders, b.rawResponseHeaders); diff != "" {
		t.Error(diff)
	}
}

func TestDoctors(t *testing.T) {
	checkSeed(t, 42) // Reject a broken differential reference before injecting faults.
	for _, kind := range []string{"drop-header", "rewrite-body", "buffer"} {
		t.Run(kind, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			a, e := run(ctx, 42, false, "", "")
			if e != nil {
				t.Fatal(e)
			}
			b, e := run(ctx, 42, true, kind, "")
			if e != nil {
				t.Fatalf("mutant must fail the property, not setup/timeout: %v", e)
			}
			switch kind {
			case "buffer":
				if !a.streamed || b.streamed {
					t.Fatal("streaming doctor did not discriminate buffering")
				}
				t.Log("rejected: first progress arrived after server marked tool complete")
			default:
				if diff := difference(a.trace, b.trace); diff == "" {
					t.Fatal("transcript doctor accepted mutant")
				} else {
					t.Logf("rejected transcript mutation: %s", diff)
				}
			}
		})
	}
}

func TestFreshSeeds(t *testing.T) {
	if *soak <= 0 {
		t.Skip("set -fidelity-soak=10m for the fresh-seed campaign")
	}
	start := time.Now()
	initial := uint64(start.UnixNano())
	count := 0
	// Pace socket churn below the host's ephemeral-port limit. This ticker is
	// campaign load control, never the evidence for a fidelity assertion.
	pace := time.NewTicker(100 * time.Millisecond)
	defer pace.Stop()
	for time.Since(start) < *soak {
		<-pace.C
		seed := initial + uint64(count)
		if !t.Run(fmt.Sprint(seed), func(t *testing.T) { checkSeed(t, seed) }) {
			return
		}
		count++
	}
	t.Logf("fresh campaign: %d seeds, initial=%d, elapsed=%s", count, initial, time.Since(start))
}

// This separately probes the no-query-rewrite part of the passthrough anchor.
func TestQueryFidelity(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	a, e := run(ctx, 42, false, "", "?cursor=client%2Fvalue&extension=1")
	if e != nil {
		t.Fatal(e)
	}
	b, e := run(ctx, 42, true, "", "?cursor=client%2Fvalue&extension=1")
	if e != nil {
		t.Fatal(e)
	}
	if diff := difference(a.trace, b.trace); diff != "" {
		t.Error(diff)
	}
}
