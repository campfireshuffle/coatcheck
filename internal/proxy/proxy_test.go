package proxy_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/server"
	"github.com/zalando/go-keyring"
)

func TestRawQueryPassthrough(t *testing.T) {
	for _, tc := range []struct{ name, query string }{
		{"empty", ""},
		{"encoding and order", "cursor=client%2Fvalue&z=1&x=one%20two&z=2&raw=%2f"},
		{"semicolon", "name;part=value;part&other=1"},
		{"invalid escape", "%=value&%GG=value&value=%"},
		{"invalid UTF-8", "\xff=value&value=\xfe&%FF=encoded"},
		{"empty names and pairs", "&&=first&=second&&other=1&"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			keyring.MockInit()
			seen := make(chan string, 1)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { seen <- r.URL.RawQuery; w.WriteHeader(200) }))
			defer upstream.Close()
			cfg := &config.Config{Listen: config.DefaultListen}
			if _, err := cfg.ReplaceServer("work", &config.Server{URL: upstream.URL + "/mcp"}, nil); err != nil {
				t.Fatal(err)
			}
			r := httptest.NewRequest("POST", cfg.Endpoint(cfg.Server("work"))+"?"+tc.query, nil)
			w := httptest.NewRecorder()
			server.New("", cfg, nil).Handler().ServeHTTP(w, r)
			if w.Code != 200 {
				t.Fatal(w.Code, w.Body.String())
			}
			if got := <-seen; got != tc.query {
				t.Fatalf("query = %q, want %q", got, tc.query)
			}
		})
	}
}
