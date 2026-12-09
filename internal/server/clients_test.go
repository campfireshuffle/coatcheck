package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/campfireshuffle/coatcheck/internal/activity"
	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/zalando/go-keyring"
)

func TestInitializeClientObservation(t *testing.T) {
	keyring.MockInit()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Mcp-Session-Id", "same-session")
		w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{}}`))
	}))
	defer up.Close()
	cfg := &config.Config{Listen: config.DefaultListen}
	if err := cfg.SetServer("linear", "work", up.URL); err != nil {
		t.Fatal(err)
	}
	s := New("", cfg, fstest.MapFS{"index.html": {Data: []byte("UI")}})
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	h := s.Handler()
	for _, method := range []string{"initialize", "tools/list"} {
		body := `{"jsonrpc":"2.0","id":1,"method":"` + method + `","params":{"clientInfo":{"name":"harness","version":"secret-version"}}}`
		r := httptest.NewRequest("POST", "http://"+cfg.Listen+endpointPath(cfg, "linear"), strings.NewReader(body))
		r.Header.Set("Mcp-Session-Id", "same-session")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	w := credentialRequest(h, "GET", "/v1/activity", "")
	var events []struct{ Method, Client, Profile string }
	if err := json.Unmarshal(w.Body.Bytes(), &events); err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || events[0].Method != "tools/list" || events[0].Client != "" || events[1].Client != "harness" || events[1].Profile != "work" {
		t.Fatalf("initialize-only client attribution: %s", w.Body.String())
	}
	if strings.Contains(w.Body.String(), "secret-version") {
		t.Fatal("client version leaked to activity")
	}
	w = credentialRequest(h, "GET", "/v1/status", "")
	if !strings.Contains(w.Body.String(), `"clients":["harness"]`) {
		t.Fatalf("missing client in status: %s", w.Body.String())
	}
	if got := s.log.Recent()[0].Time; !got.Equal(now) {
		t.Fatalf("proxy did not use injected clock: %v", got)
	}
	now = now.Add(10*time.Minute + time.Nanosecond)
	w = credentialRequest(h, "GET", "/v1/status", "")
	if strings.Contains(w.Body.String(), `"clients"`) {
		t.Fatalf("expired client retained without new activity: %s", w.Body.String())
	}
}

func TestRecentClientsFromActivity(t *testing.T) {
	keyring.MockInit()
	cfg := &config.Config{Listen: config.DefaultListen}
	for _, target := range [][2]string{{"alpha", "work"}, {"alpha-home", "home"}, {"beta", "work"}} {
		if err := cfg.SetServer(target[0], target[1], "https://example.com/mcp"); err != nil {
			t.Fatal(err)
		}
	}
	s := New("", cfg, nil)
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	for _, tc := range []struct {
		server, client, method string
		age                    time.Duration
		status                 int
	}{
		{"alpha", "zeta", "initialize", 0, 200},
		{"alpha", "alpha", "initialize", 10 * time.Minute, 200},
		{"alpha", "zeta", "initialize", time.Minute, 200},
		{"alpha-home", "home-client", "initialize", 0, 200},
		{"beta", "beta-client", "initialize", 0, 200},
		{"alpha", "expired", "initialize", 10*time.Minute + time.Nanosecond, 200},
		{"alpha", "future", "initialize", -time.Nanosecond, 200},
		{"alpha", "failed", "initialize", 0, 503},
		{"alpha", "not-success", "initialize", 0, 100},
		{"alpha", "redirect", "initialize", 0, 302},
		{"alpha", "not-initialize", "tools/list", 0, 200},
		{"alpha", "", "initialize", 0, 200},
	} {
		srv := cfg.Server(tc.server)
		s.log.Add(activity.Event{Time: now.Add(-tc.age), ServerID: srv.ID, ProfileID: srv.Profile, Client: tc.client, Method: tc.method, Status: tc.status})
	}
	w := credentialRequest(s.Handler(), "GET", "/v1/status", "")
	var status struct {
		Servers []struct {
			Name    string
			Clients []string
		}
	}
	if err := json.Unmarshal(w.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"alpha": "alpha,zeta", "alpha-home": "home-client", "beta": "beta-client"}
	for _, srv := range status.Servers {
		if got := strings.Join(srv.Clients, ","); got != want[srv.Name] {
			t.Errorf("%s clients = %q; want %q", srv.Name, got, want[srv.Name])
		}
		delete(want, srv.Name)
	}
	if len(want) != 0 {
		t.Fatal("missing targets", want)
	}
	// The log is the only source of client observation, including after eviction.
	s.log = activity.NewLog(1)
	srv := cfg.Server("alpha")
	s.log.Add(activity.Event{Time: now, ServerID: srv.ID, ProfileID: srv.Profile, Client: "evicted", Method: "initialize", Status: 200})
	s.log.Add(activity.Event{Time: now, ServerID: srv.ID, ProfileID: srv.Profile, Method: "tools/list", Status: 200})
	w = credentialRequest(s.Handler(), "GET", "/v1/status", "")
	if strings.Contains(w.Body.String(), `"clients"`) {
		t.Fatalf("client observation outlived activity: %s", w.Body.String())
	}
}
