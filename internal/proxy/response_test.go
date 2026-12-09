package proxy_test

import (
	"bytes"
	"compress/gzip"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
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
	if err := cfg.SetServer("work", "x", upstream.URL+"/mcp"); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", cfg.Endpoint(cfg.Member("work", "x")), nil)
	for k, v := range header {
		r.Header[k] = v
	}
	w := httptest.NewRecorder()
	server.New("", cfg, nil).Handler().ServeHTTP(w, r)
	return w, upstream.URL
}

func TestRedirects(t *testing.T) {
	const self = "http://" + config.DefaultListen
	for _, tc := range []struct{ name, location, want string }{
		{"absolute path", "/v1/admin/mcp", "UPSTREAM/v1/admin/mcp"},
		{"relative path", "next?x=1", "UPSTREAM/next?x=1"},
		{"upstream origin", "UPSTREAM/other", "UPSTREAM/other"},
		{"scheme relative", "//" + config.DefaultListen + "/v1/admin/mcp", ""},
		{"coatcheck origin", self + "/v1/admin/mcp", ""},
		{"other origin", "https://elsewhere.example/mcp", ""},
		{"unparsable", "http://[::1", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, origin := call(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Location", strings.Replace(tc.location, "UPSTREAM", "http://"+r.Host, 1))
				w.WriteHeader(http.StatusTemporaryRedirect)
			}, nil)
			got := w.Header().Get("Location")
			if tc.want == "" {
				if w.Code != http.StatusBadGateway || got != "" {
					t.Fatalf("status %d, Location %q: want 502 and no Location", w.Code, got)
				}
				return
			}
			if want := strings.Replace(tc.want, "UPSTREAM", origin, 1); w.Code != http.StatusTemporaryRedirect || got != want {
				t.Fatalf("status %d, Location %q: want 307 to %q", w.Code, got, want)
			}
		})
	}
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
