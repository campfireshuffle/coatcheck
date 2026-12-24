package proxy_test

import (
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/server"
	"github.com/zalando/go-keyring"
)

func TestRawQueryDifferential(t *testing.T) {
	keyring.MockInit()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, r.URL.RawQuery)
	}))
	defer upstream.Close()
	cfg := &config.Config{Listen: config.DefaultListen}
	if _, err := cfg.ReplaceServer("work", &config.Server{URL: upstream.URL + "/mcp"}, nil); err != nil {
		t.Fatal(err)
	}
	routed := httptest.NewServer(server.New("", cfg, nil).Handler())
	defer routed.Close()

	queries := []string{
		"cursor=client%2Fvalue&z=1&x=one%20two&z=2&raw=%2f", "name;part=value;part&other=1", "%=value&%GG=value&value=%",
		"", "?", ";", "%", "x=#%", "x=#%GG", "&&=first&&=second&", "\xff=\xfe&%=;%GG&%FF=%00", "x=one+two&x=one%20two&=\x80",
	}
	alphabet := []byte("&&==;;%%++")
	for b := 33; b <= 255; b++ {
		if b != 127 {
			alphabet = append(alphabet, byte(b))
		}
	}
	for b := 0; b < 256; b++ {
		queries = append(queries, fmt.Sprintf("%%=%c&encoded=%%%02X&=", 128+b%128, b))
	}
	rng := rand.New(rand.NewSource(0x1234abcd))
	for i := 0; i < 3000; i++ {
		q := make([]byte, rng.Intn(160))
		for j := range q {
			q[j] = alphabet[rng.Intn(len(alphabet))]
		}
		queries = append(queries, string(q))
	}

	fetch := func(endpoint, query string) string {
		t.Helper()
		req, err := http.NewRequest("POST", endpoint, nil)
		if err != nil {
			t.Fatal(err)
		}
		// Set RawQuery directly: parsing it as a URL would reinterpret literal '#'.
		req.URL.RawQuery = query
		req.Host = config.DefaultListen
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("query %q: %v", query, err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("query %q: status %d body %q", query, resp.StatusCode, body)
		}
		return string(body)
	}
	for _, query := range queries {
		if direct := fetch(upstream.URL+"/mcp", query); direct != query {
			t.Fatalf("direct query = %q, want %q", direct, query)
		}
		if got := fetch(routed.URL+strings.TrimPrefix(cfg.Endpoint(cfg.Server("work")), "http://"+cfg.Listen), query); got != query {
			t.Fatalf("routed query = %q, want %q", got, query)
		}
	}
	t.Logf("byte-identical direct and routed queries: %d/%d", len(queries), len(queries))
}
