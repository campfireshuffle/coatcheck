package proxy_test

import (
	"bytes"
	"compress/gzip"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/server"
	"github.com/zalando/go-keyring"
)

// call sends one request through coatcheck to an upstream served by h and
// returns the response with the upstream's origin.
func call(t *testing.T, h http.HandlerFunc, header http.Header) (*httptest.ResponseRecorder, string) {
	t.Helper()
	keyring.MockInit()
	upstream := httptest.NewServer(h)
	t.Cleanup(upstream.Close)
	cfg := &config.Config{Listen: config.DefaultListen}
	if _, err := cfg.ReplaceServer("work", &config.Server{URL: upstream.URL + "/mcp"}, nil); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", cfg.Endpoint(cfg.Server("work")), nil)
	for k, v := range header {
		r.Header[k] = v
	}
	w := httptest.NewRecorder()
	server.New("", cfg, nil).Handler().ServeHTTP(w, r)
	return w, upstream.URL
}

func TestResponsesNeverRunAsPages(t *testing.T) {
	for _, tc := range []struct {
		name string
		h    http.HandlerFunc
	}{
		{"html", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			w.Write([]byte("<script>fetch('/v1/status')</script>"))
		}},
		{"upstream policy", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Security-Policy", "default-src 'self'")
			w.Header().Set("X-Content-Type-Options", "nosniff")
		}},
		{"upstream error", func(w http.ResponseWriter, r *http.Request) { panic(http.ErrAbortHandler) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, _ := call(t, tc.h, nil)
			if got := w.Header().Values("Content-Security-Policy"); len(got) == 0 || got[0] != "sandbox" {
				t.Fatalf("Content-Security-Policy = %q, want sandbox first", got)
			}
			if got := w.Header().Values("X-Content-Type-Options"); len(got) != 1 || got[0] != "nosniff" {
				t.Fatalf("X-Content-Type-Options = %q, want one nosniff", got)
			}
			if tc.name == "upstream policy" && len(w.Header().Values("Content-Security-Policy")) != 2 {
				t.Fatal("upstream policy dropped")
			}
		})
	}
}

func TestEncodingPassesThrough(t *testing.T) {
	var zipped bytes.Buffer
	z := gzip.NewWriter(&zipped)
	z.Write([]byte(`{"jsonrpc":"2.0"}`))
	z.Close()
	for _, tc := range []struct{ name, accept string }{{"none", ""}, {"gzip", "gzip"}, {"identity", "identity"}} {
		t.Run(tc.name, func(t *testing.T) {
			var header http.Header
			if tc.accept != "" {
				header = http.Header{"Accept-Encoding": {tc.accept}}
			}
			w, _ := call(t, func(w http.ResponseWriter, r *http.Request) {
				if got := r.Header.Get("Accept-Encoding"); got != tc.accept {
					t.Errorf("upstream saw Accept-Encoding %q, want %q", got, tc.accept)
				}
				w.Header().Set("Content-Encoding", "gzip")
				w.Header().Set("Content-Length", strconv.Itoa(zipped.Len()))
				w.Write(zipped.Bytes())
			}, header)
			if got := w.Header().Get("Content-Encoding"); got != "gzip" {
				t.Errorf("Content-Encoding = %q, want gzip", got)
			}
			if got := w.Header().Get("Content-Length"); got != strconv.Itoa(zipped.Len()) {
				t.Errorf("Content-Length = %q, want %d", got, zipped.Len())
			}
			if !bytes.Equal(w.Body.Bytes(), zipped.Bytes()) {
				t.Error("body changed")
			}
		})
	}
}

// A request with no body goes upstream with Content-Length: 0, as it came.
func TestEmptyBodyHasALength(t *testing.T) {
	w, _ := call(t, func(w http.ResponseWriter, r *http.Request) {
		if r.ContentLength != 0 || len(r.TransferEncoding) != 0 || r.Header.Get("Content-Length") != "0" {
			t.Errorf("upstream got Content-Length %q, Transfer-Encoding %q", r.Header.Get("Content-Length"), r.TransferEncoding)
		}
	}, nil)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
}
