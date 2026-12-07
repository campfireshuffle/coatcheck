package proxy_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/server"
	"github.com/zalando/go-keyring"
)

func TestQueryMerge(t *testing.T) {
	for _, tc := range []struct{ name, upstream, client, want string }{
		{"semicolon value", "fixed=up;stream", "fixed=client&other=1", "fixed=up;stream&other=1"},
		{"invalid escape value", "fixed=%GG", "fixed=client&other=1", "fixed=%GG&other=1"},
		{"client only", "", "cursor=client%2Fvalue&extension=1", "cursor=client%2Fvalue&extension=1"},
		{"upstream only", "fixed=a%2Fb", "", "fixed=a%2Fb"},
		{"empty upstream pairs", "&&", "=client&other=1", "&&&=client&other=1"},
		{"upstream wins", "fixed=upstream&repeat=1&repeat=2", "z=first&fixed=client&x=one%20two&repeat=3&z=last", "fixed=upstream&repeat=1&repeat=2&z=first&x=one%20two&z=last"},
		{"encoded names", "f%69xed=upstream", "fixed=client&%66ixed=also-client&raw=%2f", "f%69xed=upstream&raw=%2f"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			keyring.MockInit()
			seen := make(chan string, 1)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { seen <- r.URL.RawQuery; w.WriteHeader(200) }))
			defer upstream.Close()
			cfg := &config.Config{Listen: config.DefaultListen}
			if err := cfg.SetServer("work", "x", upstream.URL+"/mcp?"+tc.upstream); err != nil {
				t.Fatal(err)
			}
			r := httptest.NewRequest("POST", "http://"+config.DefaultListen+"/work/x/mcp?"+tc.client, nil)
			w := httptest.NewRecorder()
			server.New("", cfg, nil).Handler().ServeHTTP(w, r)
			if w.Code != 200 {
				t.Fatal(w.Code, w.Body.String())
			}
			if got := <-seen; got != tc.want {
				t.Fatalf("query = %q, want %q", got, tc.want)
			}
		})
	}
}
