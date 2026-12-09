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
		r := httptest.NewRequest("POST", "http://"+cfg.Listen+endpointPath(cfg, "linear", "work"), strings.NewReader(body))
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
	for _, target := range [][2]string{{"linear", "work"}, {"linear", "personal"}, {"other", "work"}} {
		if err := cfg.SetServer(target[0], target[1], "https://example.com/mcp"); err != nil {
			t.Fatal(err)
		}
	}
	s := New("", cfg, nil)
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	for _, tc := range []struct {
		server, profile, client, method string
		age                             time.Duration
		status                          int
	}{
		{"linear", "work", "zeta", "initialize", 0, 200},
		{"linear", "work", "alpha", "initialize", 10 * time.Minute, 200},
		{"linear", "work", "zeta", "initialize", time.Minute, 200},
		{"linear", "personal", "personal-client", "initialize", 0, 200},
		{"other", "work", "other-client", "initialize", 0, 200},
		{"linear", "work", "expired", "initialize", 10*time.Minute + time.Nanosecond, 200},
		{"linear", "work", "future", "initialize", -time.Nanosecond, 200},
		{"linear", "work", "failed", "initialize", 0, 503},
		{"linear", "work", "not-success", "initialize", 0, 100},
		{"linear", "work", "redirect", "initialize", 0, 302},
		{"linear", "work", "not-initialize", "tools/list", 0, 200},
		{"linear", "work", "", "initialize", 0, 200},
	} {
		srv, profile := cfg.Member(tc.server, tc.profile)
		s.log.Add(activity.Event{Time: now.Add(-tc.age), ServerID: srv.ID, ProfileID: profile.ID, Client: tc.client, Method: tc.method, Status: tc.status})
	}
	w := credentialRequest(s.Handler(), "GET", "/v1/status", "")
	var status struct {
		Servers []struct {
			Name     string
			Profiles []struct {
				Name    string
				Clients []string
			}
		}
	}
	if err := json.Unmarshal(w.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"linear/work": "alpha,zeta", "linear/personal": "personal-client", "other/work": "other-client"}
	for _, srv := range status.Servers {
		for _, p := range srv.Profiles {
			key := srv.Name + "/" + p.Name
			if got := strings.Join(p.Clients, ","); got != want[key] {
				t.Errorf("%s clients = %q; want %q", key, got, want[key])
			}
			delete(want, key)
		}
	}
	if len(want) != 0 {
		t.Fatal("missing targets", want)
	}
	// The log is the only source of client observation, including after eviction.
	s.log = activity.NewLog(1)
	srv, profile := cfg.Member("linear", "work")
	s.log.Add(activity.Event{Time: now, ServerID: srv.ID, ProfileID: profile.ID, Client: "evicted", Method: "initialize", Status: 200})
	s.log.Add(activity.Event{Time: now, ServerID: srv.ID, ProfileID: profile.ID, Method: "tools/list", Status: 200})
	w = credentialRequest(s.Handler(), "GET", "/v1/status", "")
	if strings.Contains(w.Body.String(), `"clients"`) {
		t.Fatalf("client observation outlived activity: %s", w.Body.String())
	}
}
