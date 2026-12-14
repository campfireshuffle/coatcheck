package bench

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/server"
	"github.com/zalando/go-keyring"
)

const requestBody = `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`
const responseBody = `{"jsonrpc":"2.0","id":1,"result":{"tools":[]}}` + "\n"

// All listeners are explicit so this suite stays within its allocated port range.
type fixture struct {
	direct, proxy, router string
	cfg                   *config.Config
	client                *http.Client
	connections           atomic.Int64
	ack                   chan struct{}
	epoch                 time.Time
}

func startHTTP(tb testing.TB, port int, handler http.Handler, state func(net.Conn, http.ConnState)) string {
	tb.Helper()
	listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		tb.Fatal(err)
	}
	s := &http.Server{Handler: handler, ConnState: state, ReadHeaderTimeout: 5 * time.Second}
	done := make(chan error, 1)
	go func() { done <- s.Serve(listener) }()
	tb.Cleanup(func() {
		s.Close()
		if err := <-done; err != http.ErrServerClosed {
			tb.Error(err)
		}
	})
	return "http://" + listener.Addr().String()
}

func port(tb testing.TB) int {
	tb.Helper()
	p := 17830
	if raw := os.Getenv("COATCHECK_BENCH_PORT"); raw != "" {
		var err error
		p, err = strconv.Atoi(raw)
		if err != nil || p < 1024 || p > 65533 {
			tb.Fatal("COATCHECK_BENCH_PORT must be 1024..65533")
		}
	}
	return p
}

func newFixture(tb testing.TB) *fixture {
	tb.Helper()
	keyring.MockInit()
	oldLogger := slog.Default()
	// Keep logging work on the path, without flooding the benchmark transcript.
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	tb.Cleanup(func() { slog.SetDefault(oldLogger) })
	f := &fixture{ack: make(chan struct{}), epoch: time.Now()}
	state := func(_ net.Conn, s http.ConnState) {
		switch s {
		case http.StateNew:
			f.connections.Add(1)
		case http.StateClosed, http.StateHijacked:
			f.connections.Add(-1)
		}
	}
	upstream := startHTTP(tb, port(tb)+1, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		if r.Header.Get("Accept") == "text/event-stream" {
			w.Header().Set("Content-Type", "text/event-stream")
			for i := 0; i < 1000; i++ {
				fmt.Fprintf(w, "data: %d\n\n", time.Since(f.epoch).Nanoseconds())
				w.(http.Flusher).Flush()
				// Each receipt releases the next event. No timer-based stream assertions.
				select {
				case <-f.ack:
				case <-r.Context().Done():
					return
				}
			}
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, responseBody)
	}), state)
	f.direct = upstream + "/mcp"
	f.cfg = &config.Config{Listen: fmt.Sprintf("127.0.0.1:%d", port(tb)+2)}
	profile := fmt.Sprintf("perf-check-%d", os.Getpid())
	for i := 0; i < 30; i++ {
		if _, err := f.cfg.SetProfile(profile, config.Profile{}); err != nil {
			tb.Fatal(err)
		}
		if _, err := f.cfg.ReplaceServer(fmt.Sprintf("server-%02d", i), &config.Server{URL: f.direct}, []string{profile}); err != nil {
			tb.Fatal(err)
		}
	}
	f.router = startHTTP(tb, port(tb)+2, server.New("", f.cfg, fstest.MapFS{}).Handler(), state)
	f.proxy = f.cfg.Endpoint(f.cfg.Server("server-00"))
	f.client = newClient(tb)
	return f
}

func newClient(tb testing.TB) *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.MaxIdleConnsPerHost = 16
	tb.Cleanup(transport.CloseIdleConnections)
	return &http.Client{Transport: transport, Timeout: 30 * time.Second}
}

func request(client *http.Client, endpoint string) (time.Duration, error) {
	req, err := http.NewRequest(http.MethodPost, endpoint, strings.NewReader(requestBody))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	elapsed := time.Since(start)
	if err != nil {
		return elapsed, err
	}
	if resp.StatusCode != 200 || string(body) != responseBody {
		return elapsed, fmt.Errorf("HTTP %d, body %q", resp.StatusCode, body)
	}
	return elapsed, nil
}

func mustRequest(tb testing.TB, client *http.Client, endpoint string) time.Duration {
	tb.Helper()
	d, err := request(client, endpoint)
	if err != nil {
		tb.Fatal(err)
	}
	return d
}

func percentile(samples []time.Duration, p float64) time.Duration {
	copy := append([]time.Duration(nil), samples...)
	sort.Slice(copy, func(i, j int) bool { return copy[i] < copy[j] })
	return copy[int(math.Ceil(float64(len(copy))*p))-1]
}

func limit(t *testing.T, name string, value, maximum time.Duration) {
	t.Helper()
	t.Logf("%s = %.6f ms; range <= %.3f ms", name, float64(value)/float64(time.Millisecond), float64(maximum)/float64(time.Millisecond))
	if value > maximum {
		t.Errorf("%s over limit: %s > %s", name, value, maximum)
	}
}

func TestPercentile(t *testing.T) {
	samples := []time.Duration{4, 1, 3, 2}
	if percentile(samples, .5) != 2 || percentile(samples, .99) != 4 || samples[0] != 4 {
		t.Fatal("nearest-rank percentile or input preservation failed")
	}
}

func TestPerformance(t *testing.T) {
	if os.Getenv("COATCHECK_BENCH_BINARY") == "" {
		t.Skip("run bench/run.sh to build and measure the real daemon too")
	}
	f := newFixture(t)
	t.Logf("machine-dependent timings: %s/%s, CPUs=%d, %s", runtime.GOOS, runtime.GOARCH, runtime.NumCPU(), runtime.Version())
	t.Run("JSONAndResources", func(t *testing.T) { jsonAndResources(t, f) })
	t.Run("SSE", func(t *testing.T) { stream(t, f) })
	t.Run("Load", func(t *testing.T) { load(t, f) })
	t.Run("StatusMockReference", func(t *testing.T) { mockStatus(t, f) })
	t.Run("RealDaemon", func(t *testing.T) { daemon(t, f) })
}

func jsonAndResources(t *testing.T, f *fixture) {
	for i := 0; i < 200; i++ {
		mustRequest(t, f.client, f.direct)
		mustRequest(t, f.client, f.proxy)
	}
	runtime.GC()
	beforeG, beforeC := runtime.NumGoroutine(), f.connections.Load()
	direct := make([]time.Duration, 10000)
	proxied := make([]time.Duration, len(direct))
	added := make([]time.Duration, len(direct))
	reference := make([]time.Duration, len(direct))
	for i := range direct {
		// Alternate order to avoid assigning all drift to one path.
		if i%2 == 0 {
			direct[i] = mustRequest(t, f.client, f.direct)
			proxied[i] = mustRequest(t, f.client, f.proxy)
		} else {
			proxied[i] = mustRequest(t, f.client, f.proxy)
			direct[i] = mustRequest(t, f.client, f.direct)
		}
		added[i] = proxied[i] - direct[i]
		reference[i] = mustRequest(t, f.client, f.direct) - direct[i]
	}
	limit(t, "JSON direct/direct reference p50", percentile(reference, .5), 500*time.Microsecond)
	limit(t, "JSON direct/direct reference p99", percentile(reference, .99), 2*time.Millisecond)
	t.Logf("JSON samples: direct=%d proxied=%d (10k measured proxied requests)", len(direct), len(proxied))
	for _, p := range []float64{.5, .99} {
		t.Logf("JSON direct p%.0f=%.6f ms; proxy p%.0f=%.6f ms (reference, no limit)", p*100, float64(percentile(direct, p))/1e6, p*100, float64(percentile(proxied, p))/1e6)
	}
	limit(t, "JSON paired added p50", percentile(added, .5), 500*time.Microsecond)
	limit(t, "JSON paired added p99", percentile(added, .99), 2*time.Millisecond)
	// HTTP completion can precede the proxy's final log line. Yield until
	// those goroutines return to the warmed baseline, with a bounded deadline.
	deadline := time.Now().Add(2 * time.Second)
	for runtime.NumGoroutine() > beforeG && time.Now().Before(deadline) {
		runtime.Gosched()
	}
	runtime.GC()
	afterG, afterC := runtime.NumGoroutine(), f.connections.Load()
	t.Logf("machine-independent resources: goroutines before=%d after=%d delta=%+d; range delta <= 0", beforeG, afterG, afterG-beforeG)
	t.Logf("machine-independent resources: open accepted TCP connections before=%d after=%d delta=%+d; range delta <= 0", beforeC, afterC, afterC-beforeC)
	if afterG > beforeG || afterC > beforeC {
		t.Errorf("resource growth after 10k proxied requests")
	}
}

func streamSamples(t testing.TB, f *fixture, endpoint string) []time.Duration {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, endpoint, strings.NewReader(requestBody))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Content-Type", "application/json")
	resp, err := f.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("bad SSE response: %d %v", resp.StatusCode, resp.Header)
	}
	var samples []time.Duration
	scanner := bufio.NewScanner(resp.Body)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		now := time.Since(f.epoch).Nanoseconds()
		sent, err := strconv.ParseInt(strings.TrimPrefix(line, "data: "), 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		samples = append(samples, time.Duration(now-sent))
		select {
		case f.ack <- struct{}{}:
		case <-time.After(5 * time.Second):
			t.Fatal("SSE producer did not accept receipt acknowledgement")
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	if len(samples) != 1000 {
		t.Fatalf("received %d SSE events, want 1000", len(samples))
	}
	return samples
}

func stream(t *testing.T, f *fixture) {
	direct := streamSamples(t, f, f.direct)
	proxied := streamSamples(t, f, f.proxy)
	for _, p := range []float64{.5, .99, 1} {
		t.Logf("SSE direct p%.0f=%.6f ms; proxied p%.0f=%.6f ms; quantile difference=%.6f ms", p*100, float64(percentile(direct, p))/1e6, p*100, float64(percentile(proxied, p))/1e6, float64(percentile(proxied, p)-percentile(direct, p))/1e6)
	}
	limit(t, "SSE direct reference each event", percentile(direct, 1), time.Millisecond)
	limit(t, "SSE each event (max server-send to client-receive)", percentile(proxied, 1), time.Millisecond)
}

func load(t *testing.T, f *fixture) {
	const total = 1500 // 50 request pairs/s for exactly 30 seconds of scheduled arrivals.
	clients := make([]*http.Client, 6)
	jobs := make([]chan int, len(clients))
	added := make([]time.Duration, total)
	var errors atomic.Int64
	var wg sync.WaitGroup
	for i := range clients {
		clients[i] = newClient(t)
		jobs[i] = make(chan int, total/len(clients))
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for n := range jobs[i] {
				endpoint := strings.Replace(f.proxy, "server-00", fmt.Sprintf("server-%02d", (n/6)%30), 1) + "?perf-load=1"
				var d, p time.Duration
				var de, pe error
				if n%2 == 0 {
					d, de = request(clients[i], f.direct)
					p, pe = request(clients[i], endpoint)
				} else {
					p, pe = request(clients[i], endpoint)
					d, de = request(clients[i], f.direct)
				}
				if de != nil || pe != nil {
					errors.Add(1)
				}
				added[n] = p - d
			}
		}(i)
	}
	start := time.Now()
	ticker := time.NewTicker(time.Second / 50)
	defer ticker.Stop()
	for n := 0; n < total; n++ {
		<-ticker.C
		jobs[n%len(clients)] <- n
	}
	for _, ch := range jobs {
		close(ch)
	}
	wg.Wait()
	t.Logf("load: 6 clients x 30 configured routes, %d proxied requests, elapsed=%.3f s, target=50 req/s for 30 s", total, time.Since(start).Seconds())
	t.Logf("machine-independent load errors=%d; range = 0", errors.Load())
	if errors.Load() != 0 {
		t.Error("load had request errors")
	}
	limit(t, "load paired added p99", percentile(added, .99), 5*time.Millisecond)
}

// statusRequest calls the status tool on the router at base.
func statusRequest(base string) (*http.Request, error) {
	req, err := http.NewRequest(http.MethodPost, base+"/v1/admin/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"status","arguments":{}}}`))
	if err == nil {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
	}
	return req, err
}

func mockStatus(t *testing.T, f *fixture) {
	var samples []time.Duration
	for i := 0; i < 10; i++ {
		req, err := statusRequest(f.router)
		if err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		resp, err := f.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		samples = append(samples, time.Since(start))
		if err != nil || resp.StatusCode != 200 || !bytes.Contains(body, []byte("server-29")) {
			t.Fatalf("mock status failed: HTTP %d %v", resp.StatusCode, err)
		}
	}
	limit(t, "status 30-profile mock-Keychain reference max", percentile(samples, 1), 20*time.Millisecond)
}

func daemon(t *testing.T, f *fixture) {
	scratch := os.Getenv("COATCHECK_BENCH_DIR")
	if scratch == "" {
		t.Fatal("COATCHECK_BENCH_DIR is required")
	}
	cfg := &config.Config{Listen: fmt.Sprintf("127.0.0.1:%d", port(t)), Profiles: f.cfg.Profiles, Servers: f.cfg.Servers}
	path := filepath.Join(scratch, "config.toml")
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	log, err := os.Create(filepath.Join(scratch, "daemon.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	cmd := exec.Command(os.Getenv("COATCHECK_BENCH_BINARY"), "serve")
	cmd.Env = append(os.Environ(), "COATCHECK_CONFIG="+path)
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cmd.Process.Kill()
		cmd.Wait()
	}()
	address := cfg.Listen
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", address)
		if err == nil {
			conn.Close()
			break
		}
		if ctx.Err() != nil {
			t.Fatal("daemon failed to listen: ", err)
		}
		runtime.Gosched()
	}
	var maxRSS int64
	for i := 0; i < 5; i++ {
		out, err := exec.Command("ps", "-o", "rss=", "-p", strconv.Itoa(cmd.Process.Pid)).Output()
		if err != nil {
			t.Fatal(err)
		}
		kb, err := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		if kb*1024 > maxRSS {
			maxRSS = kb * 1024
		}
	}
	t.Logf("machine-dependent idle real-daemon RSS (maximum of 5 ps samples) = %.6f MB; range <= 30 MB (decimal)", float64(maxRSS)/1e6)
	if maxRSS > 30_000_000 {
		t.Error("idle RSS over limit")
	}
	client := newClient(t)
	var samples []time.Duration
	for i := 0; i < 10; i++ {
		req, err := statusRequest("http://" + address)
		if err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		samples = append(samples, time.Since(start))
		if err != nil || resp.StatusCode != 200 {
			t.Fatalf("status failed: %d %v", resp.StatusCode, err)
		}
		var response struct {
			Result struct {
				StructuredContent struct {
					Servers []struct {
						SignedIn    bool
						Unavailable string
					}
				}
			}
		}
		status := &response.Result.StructuredContent
		if err := json.Unmarshal(body, &response); err != nil {
			t.Fatal(err)
		}
		for _, srv := range status.Servers {
			if srv.Unavailable != "" {
				t.Fatal(srv.Unavailable)
			}
			if srv.SignedIn {
				t.Fatal("fixture key unexpectedly exists in real Keychain; choose a fresh profile")
			}
		}
		if count := len(status.Servers); count != 30 {
			t.Fatalf("status returned %d servers, want 30", count)
		}
	}
	t.Logf("real status tool: 30 profiles, 10 calls; no Keychain access; p50=%.6f ms p99=%.6f ms", float64(percentile(samples, .5))/1e6, float64(percentile(samples, .99))/1e6)
	limit(t, "real status tool each call (max)", percentile(samples, 1), 20*time.Millisecond)
}

func BenchmarkJSON(b *testing.B) {
	f := newFixture(b)
	for _, endpoint := range []struct{ name, url string }{{"direct", f.direct}, {"proxy", f.proxy}} {
		b.Run(endpoint.name, func(b *testing.B) {
			mustRequest(b, f.client, endpoint.url)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				mustRequest(b, f.client, endpoint.url)
			}
		})
	}
}

func BenchmarkSSE(b *testing.B) {
	f := newFixture(b)
	for _, endpoint := range []struct{ name, url string }{{"direct", f.direct}, {"proxy", f.proxy}} {
		b.Run(endpoint.name, func(b *testing.B) {
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				streamSamples(b, f, endpoint.url)
			}
			b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N*1000), "ns/event")
		})
	}
}

func BenchmarkStatus30MockKeychain(b *testing.B) {
	f := newFixture(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req, err := statusRequest(f.router)
		if err != nil {
			b.Fatal(err)
		}
		resp, err := f.client.Do(req)
		if err != nil {
			b.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || resp.StatusCode != 200 || !bytes.Contains(body, []byte("server-29")) {
			b.Fatalf("bad status response: HTTP %d %v", resp.StatusCode, err)
		}
	}
}
