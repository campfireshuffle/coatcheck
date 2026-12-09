package server

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/zalando/go-keyring"
)

func TestRESTAndToolsShareOperations(t *testing.T) {
	keyring.MockInit()
	cfg, path := credentialConfig(t, "https://example.com/mcp")
	s := New(path, cfg, nil)
	h := s.Handler()
	calls := map[string]int{}
	target := targetInput{Server: "example", Profile: "work"}
	definition := setServerInput{Server: "example", URL: "https://example.com/mcp", Profiles: []string{"work"}}
	// Swap after both transports have been built, so neither can capture a different implementation.
	s.operations = adminOperations{
		status: func() statusView {
			calls["status"]++
			return statusView{Listen: "shared-status", Servers: []serverView{}}
		},
		setServer: func(in setServerInput) error {
			calls["set_server"]++
			if !reflect.DeepEqual(in, definition) {
				t.Errorf("set = %+v", in)
			}
			return nil
		},
		removeServer: func(in targetInput) error {
			calls["remove_server"]++
			if in != target {
				t.Errorf("remove = %+v", in)
			}
			return nil
		},
		signIn: func(ctx context.Context, in targetInput) (*signInResult, error) {
			calls["sign_in"]++
			if in != target {
				t.Errorf("sign-in = %+v", in)
			}
			return &signInResult{"shared-sign-in"}, nil
		},
		signOut: func(in targetInput) error {
			calls["sign_out"]++
			if in != target {
				t.Errorf("sign-out = %+v", in)
			}
			return nil
		},
		setProfile: func(in setProfileInput) error {
			calls["set_profile"]++
			if in != (setProfileInput{Profile: "work", Name: "office", Icon: "🏢"}) {
				t.Errorf("set profile = %+v", in)
			}
			return nil
		},
		removeProfile: func(in profileInput) error {
			calls["remove_profile"]++
			if in.Profile != "work" {
				t.Errorf("remove profile = %+v", in)
			}
			return nil
		},
	}
	for _, tc := range []struct {
		tool, method, path, body, args string
		status                         int
	}{
		{"status", "GET", "/v1/status", "", `{}`, 200},
		{"set_server", "PUT", "/v1/servers/example", `{"url":"https://example.com/mcp","profiles":["work"]}`, `{"server":"example","url":"https://example.com/mcp","profiles":["work"]}`, 204},
		{"remove_server", "DELETE", "/v1/servers/example?profile=work", "", `{"server":"example","profile":"work"}`, 204},
		{"sign_in", "POST", "/v1/sign-in/work/example", "", `{"server":"example","profile":"work"}`, 200},
		{"sign_out", "POST", "/v1/sign-out/work/example", "", `{"server":"example","profile":"work"}`, 204},
		{"set_profile", "PUT", "/v1/profiles/work", `{"name":"office","icon":"🏢"}`, `{"profile":"work","name":"office","icon":"🏢"}`, 204},
		{"remove_profile", "DELETE", "/v1/profiles/work", "", `{"profile":"work"}`, 204},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			w := credentialRequest(h, tc.method, tc.path, tc.body)
			if w.Code != tc.status {
				t.Fatalf("REST: %d %s", w.Code, w.Body)
			}
			result := adminCall(t, h, "tools/call", `{"name":"`+tc.tool+`","arguments":`+tc.args+`}`)
			if result["isError"] == true {
				t.Fatalf("MCP: %v", result)
			}
			if tc.tool == "status" && (!strings.Contains(w.Body.String(), "shared-status") || !strings.Contains(result["content"].([]any)[0].(map[string]any)["text"].(string), "shared-status")) {
				t.Fatal("status did not return swapped output")
			}
			if calls[tc.tool] != 2 {
				t.Fatalf("shared operation called %d times", calls[tc.tool])
			}
		})
	}
}

func TestAdminGuardsAndDisable(t *testing.T) {
	keyring.MockInit()
	cfg, path := credentialConfig(t, "https://example.com/mcp")
	s := New(path, cfg, nil)
	h := s.Handler()
	for _, tc := range []struct {
		host, origin string
		want         int
	}{
		{config.DefaultListen, "", 200},
		{"evil.example:7777", "", 403},
		{config.DefaultListen, "https://evil.example", 403},
		{config.DefaultListen, "http://" + config.DefaultListen, 200},
	} {
		r := httptest.NewRequest("POST", "http://"+config.DefaultListen+"/v1/admin/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`))
		r.Host = tc.host
		r.Header.Set("Origin", tc.origin)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Errorf("%+v: %d %s", tc, w.Code, w.Body)
		}
	}
	for _, route := range []struct{ method, path string }{
		{"PUT", "/v1/servers/new"}, {"DELETE", "/v1/servers/work"}, {"POST", "/v1/sign-in/x/work"}, {"POST", "/v1/sign-out/x/work"}, {"POST", "/v1/reload"},
	} {
		r := httptest.NewRequest(route.method, "http://"+config.DefaultListen+route.path, nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 403 {
			t.Errorf("unguarded mutation %+v = %d", route, w.Code)
		}
	}
	disabled := false
	cfg.Admin = &disabled
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	loaded, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if w := credentialRequest(New(path, loaded, nil).Handler(), "POST", "/v1/admin/mcp", ""); w.Code != 404 {
		t.Fatalf("disabled = %d %s", w.Code, w.Body)
	}
	// Reload also applies the admin switch without changing the listener.
	if w := credentialRequest(h, "POST", "/v1/reload", ""); w.Code != 204 {
		t.Fatal(w.Code, w.Body)
	}
	if w := credentialRequest(h, "POST", "/v1/admin/mcp", ""); w.Code != 404 {
		t.Fatalf("disabled after reload = %d", w.Code)
	}
}

func TestManagementNeverReturnsStoredToken(t *testing.T) {
	keyring.MockInit()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{"jsonrpc":"2.0","id":0,"result":{}}`)) }))
	defer upstream.Close()
	credentialSession(t, upstream.URL, "", time.Now().Add(time.Hour))
	cfg, path := credentialConfig(t, upstream.URL+"/mcp")
	h := New(path, cfg, nil).Handler()
	assertSafe := func(label string, response any) {
		t.Helper()
		raw, _ := json.Marshal(response)
		for _, token := range []string{"only-for-first-origin", "refresh"} {
			if strings.Contains(string(raw), token) {
				t.Fatalf("%s leaked credential: %s", label, raw)
			}
		}
	}
	for _, tc := range []struct{ method, path, body string }{
		{"GET", "/v1/status", ""}, {"GET", "/v1/activity", ""}, {"GET", "/v1/profiles/x", ""}, {"GET", "/v1/oauth/callback?state=missing", ""},
		{"POST", "/v1/sign-in/x/work", ""}, {"POST", xWorkPath, `{"jsonrpc":"2.0","id":0,"method":"ping"}`},
		{"PUT", "/v1/servers/work", `{"url":"` + upstream.URL + `/mcp","profiles":["x"]}`},
		{"POST", "/v1/reload", ""},
	} {
		w := credentialRequest(h, tc.method, tc.path, tc.body)
		assertSafe(tc.path, map[string]any{"status": w.Code, "headers": w.Header(), "body": w.Body.String()})
	}
	for _, method := range []string{"server/discover", "tools/list", "skills/list", "resources/list"} {
		assertSafe(method, adminCall(t, h, method, `{}`))
	}
	for _, method := range []string{"skills/get", "resources/read"} {
		assertSafe(method, adminCall(t, h, method, `{"uri":"skill://coatcheck/SKILL.md"}`))
	}
	for _, call := range []string{
		`{"name":"status","arguments":{}}`,
		`{"name":"set_server","arguments":{"server":"work","url":"` + upstream.URL + `/mcp","profiles":["x"]}}`,
		`{"name":"sign_in","arguments":{"server":"work","profile":"x"}}`,
		`{"name":"sign_out","arguments":{"server":"work","profile":"x"}}`,
		`{"name":"remove_server","arguments":{"server":"work"}}`,
	} {
		result := adminCall(t, h, "tools/call", call)
		if result["isError"] == true {
			t.Fatalf("%s: %v", call, result)
		}
		assertSafe(call, result)
	}
	for _, tc := range []struct{ method, path string }{{"POST", "/v1/sign-out/x/work"}, {"DELETE", "/v1/servers/work"}} {
		w := credentialRequest(h, tc.method, tc.path, "")
		assertSafe(tc.path, w.Body.String())
	}
}

func TestSetFolderAndRejectInvalidDefinitions(t *testing.T) {
	keyring.MockInit()
	cfg, path := credentialConfig(t, "https://example.com/mcp")
	h := New(path, cfg, nil).Handler()
	if w := credentialRequest(h, "PUT", "/v1/profiles/team", `{}`); w.Code != 204 {
		t.Fatal(w.Code, w.Body)
	}
	dir := t.TempDir()
	folder := filepath.Join(dir, "review")
	if err := os.Mkdir(folder, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "SKILL.md"), []byte("---\nname: review\ndescription: Review code.\n---\nReview."), 0600); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{"dir": dir, "profiles": []string{"team"}})
	if w := credentialRequest(h, "PUT", "/v1/servers/local", string(body)); w.Code != 204 {
		t.Fatal(w.Code, w.Body)
	}
	if w := credentialRequest(h, "POST", "/v1/sign-in/team/local", ""); w.Code != 200 || !strings.Contains(w.Body.String(), "no sign-in needed") {
		t.Fatal(w.Code, w.Body)
	}
	cfg, _ = config.Load(path)
	if w := credentialRequest(h, "POST", endpointPath(cfg, "local", "team"), `{"jsonrpc":"2.0","id":1,"method":"skills/list"}`); w.Code != 200 || !strings.Contains(w.Body.String(), "review") {
		t.Fatal(w.Code, w.Body)
	}
	for _, body := range []string{
		`{}`,
		`{"url":"https://example.com","dir":"` + dir + `"}`,
		`{"dir":"` + filepath.Join(dir, "missing") + `"}`,
		`{"url":"https://example.com","profiles":["team","team"]}`,
		`{"url":"https://example.com","unexpected":true}`,
		`{"url":"https://example.com"} {}`,
		strings.Repeat(" ", 1<<20) + `{"url":"https://example.com"}`,
	} {
		if w := credentialRequest(h, "PUT", "/v1/servers/local", body); w.Code != 400 {
			t.Fatalf("invalid %s = %d %s", body, w.Code, w.Body)
		}
	}
	loaded, err := config.Load(path)
	if err != nil || member(loaded, "local", "team") == nil || member(loaded, "local", "team").Dir != dir {
		t.Fatalf("invalid replacement modified config: %+v %v", loaded, err)
	}
}

func TestGuardAcceptsEveryValidListen(t *testing.T) {
	keyring.MockInit()
	for _, host := range []string{"[::1]", "127.0.0.1", "localhost"} {
		t.Run(host, func(t *testing.T) {
			ln, err := net.Listen("tcp", host+":0")
			if err != nil {
				t.Fatal(err)
			}
			_, port, _ := net.SplitHostPort(ln.Addr().String())
			cfg, path := credentialConfig(t, "https://example.com/mcp")
			cfg.Listen = host + ":" + port
			hs := &http.Server{Handler: New(path, cfg, nil).Handler()}
			go hs.Serve(ln)
			defer hs.Close()
			for _, tc := range []struct {
				host, origin string
				want         int
			}{
				{cfg.Listen, "", 200},
				{cfg.Listen, "http://" + cfg.Listen, 200},
				{"evil.example:" + port, "", 403},
				{cfg.Listen, "http://evil.example:" + port, 403},
			} {
				r, _ := http.NewRequest("GET", "http://"+cfg.Listen+"/v1/status", nil)
				r.Host = tc.host
				r.Header.Set(APIHeader, "1")
				r.Header.Set("Origin", tc.origin)
				res, err := http.DefaultClient.Do(r)
				if err != nil {
					t.Fatal(err)
				}
				res.Body.Close()
				if res.StatusCode != tc.want {
					t.Errorf("%+v: %d", tc, res.StatusCode)
				}
			}
		})
	}
}
