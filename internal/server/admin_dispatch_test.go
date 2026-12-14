package server

import (
	"encoding/json"
	"fmt"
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

func TestAdminGuards(t *testing.T) {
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
		r.Header.Set(BrowserHeader, "1")
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Errorf("%+v: %d %s", tc, w.Code, w.Body)
		}
	}
}

// A loopback listener answers only Hosts that name this machine or its
// local network; any other listener answers every Host. Either refuses a
// cross-site Origin.
func TestHostGuard(t *testing.T) {
	keyring.MockInit()
	if reflect.ValueOf(hostname).Pointer() != reflect.ValueOf(os.Hostname).Pointer() {
		t.Fatal("localHost must look up the machine name with os.Hostname")
	}
	// A hostname no suffix rule accepts, so only the exact-name rule allows it.
	name := "Workstation"
	hostname = func() (string, error) { return name, nil }
	t.Cleanup(func() { hostname = os.Hostname })
	own := "" // an address of this machine that is neither loopback nor private
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if ip := a.(*net.IPNet).IP; !ip.IsLoopback() && !ip.IsPrivate() {
			own = net.JoinHostPort(ip.String(), "7777")
		}
	}
	local := []string{"127.0.0.1:7777", "127.9.9.9", "[::1]:7777", "localhost:7777", "LOCALHOST", "10.0.0.5:7777", "192.168.1.5", "172.16.0.1:1", "[fd00::1]:7777", "[::1]", "[fd00::1]", "[::ffff:127.0.0.1]:7777", "0.0.0.0:7777", "[::]:7777",
		strings.ToLower(name) + ":7777", strings.ToUpper(name), "app.localhost:7777", "box.local", "svc.internal:7777", ""}
	if own != "" {
		local = append(local, own)
	}
	foreign := []string{"evil.example.com:7777", "evil.example.com", "8.8.8.8:7777", "localhost.evil.com", "local", "evil.example.local.com", "[2001:4860::1]:7777"}
	for _, tc := range []struct {
		listen string
		hosts  map[string][]string // want status: hosts
	}{
		{"127.0.0.1:7777", map[string][]string{"200": local, "403": foreign}},
		{"localhost:7777", map[string][]string{"200": local, "403": foreign}},
		{"0.0.0.0:7777", map[string][]string{"200": append(local, foreign...)}},
		{"[::]:7777", map[string][]string{"200": append(local, foreign...)}},
		{"192.168.1.5:7777", map[string][]string{"200": append(local, foreign...)}},
	} {
		cfg, path := credentialConfig(t, "https://example.com/mcp")
		cfg.Listen = tc.listen
		h := New(path, cfg, nil).Handler()
		send := func(host, origin string) int {
			r := httptest.NewRequest("POST", "http://127.0.0.1:7777/v1/admin/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
			r.Host = host
			r.Header.Set("Origin", origin)
			r.Header.Set(BrowserHeader, "1")
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Accept", "application/json, text/event-stream")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			return w.Code
		}
		for want, hosts := range tc.hosts {
			for _, host := range hosts {
				if got := send(host, ""); fmt.Sprint(got) != want {
					t.Errorf("listen %s, Host %q: %d, want %s", tc.listen, host, got, want)
				}
			}
		}
		for _, origin := range []string{"https://evil.example.com", "http://evil.example.com:7777", "http://box.local:7777", "null"} {
			if got := send("127.0.0.1:7777", origin); got != 403 {
				t.Errorf("listen %s, Origin %q: %d, want 403", tc.listen, origin, got)
			}
		}
		if got := send("127.0.0.1:7777", "http://127.0.0.1:7777"); got != 200 {
			t.Errorf("listen %s, own Origin: %d", tc.listen, got)
		}
	}
}

// Over a real loopback connection, every Host the guard allows reaches the
// admin MCP and a skills server too.
func TestHostGuardOnListener(t *testing.T) {
	keyring.MockInit()
	folder := t.TempDir()
	writeFolderSkill(t, folder, "Reviews code.")
	path := folderConfig(t, folder)
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	listener := httptest.NewUnstartedServer(nil)
	cfg.Listen = listener.Listener.Addr().String()
	listener.Config.Handler = New(path, cfg, nil).Handler()
	listener.Start()
	defer listener.Close()
	for _, route := range []string{"/v1/admin/mcp", "/v1/mcp/team-" + config.Suffix(alphaID)} {
		for _, host := range []string{"localhost", "box.local", "host.docker.internal", "10.0.0.5:7777"} {
			r, _ := http.NewRequest("POST", listener.URL+route, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
			r.Host = host
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Accept", "application/json, text/event-stream")
			resp, err := http.DefaultClient.Do(r)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != 200 {
				t.Errorf("%s, Host %q: %d", route, host, resp.StatusCode)
			}
		}
	}
}

func TestManagementNeverReturnsStoredToken(t *testing.T) {
	keyring.MockInit()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{"jsonrpc":"2.0","id":0,"result":{}}`)) }))
	defer upstream.Close()
	cfg, path := credentialConfig(t, upstream.URL+"/mcp")
	credentialSession(t, path, upstream.URL, "", time.Now().Add(time.Hour))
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
		{"GET", "/oauth/callback?state=missing", ""}, {"POST", xWorkPath, `{"jsonrpc":"2.0","id":0,"method":"ping"}`},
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
		`{"name":"duplicate_server","arguments":{"server":"work"}}`,
		`{"name":"export","arguments":{}}`,
		`{"name":"sign_in","arguments":{"server":"work"}}`,
		`{"name":"sign_out","arguments":{"server":"work"}}`,
		`{"name":"remove_server","arguments":{"server":"work"}}`,
	} {
		result := adminCall(t, h, "tools/call", call)
		if result["isError"] == true {
			t.Fatalf("%s: %v", call, result)
		}
		assertSafe(call, result)
	}
	for _, name := range []string{"sign_out", "remove_server"} {
		_, err := callTool(h, name, `{"server":"work"}`)
		assertSafe(name, err.Error())
	}
}

func TestSetFolderAndRejectInvalidDefinitions(t *testing.T) {
	keyring.MockInit()
	cfg, path := credentialConfig(t, "https://example.com/mcp")
	h := New(path, cfg, nil).Handler()
	mustTool(t, h, "set_profile", `{"name":"team"}`)
	dir := t.TempDir()
	folder := filepath.Join(dir, "review")
	if err := os.Mkdir(folder, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "SKILL.md"), []byte("---\nname: review\ndescription: Review code.\n---\nReview."), 0600); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{"name": "local", "dir": dir, "profiles": []string{"team"}})
	mustTool(t, h, "set_server", string(body))
	if out := mustTool(t, h, "sign_in", `{"server":"local"}`); !strings.Contains(string(out), "no sign-in needed") {
		t.Fatal(string(out))
	}
	cfg, _ = config.Load(path)
	if w := credentialRequest(h, "POST", endpointPath(cfg, "local"), `{"jsonrpc":"2.0","id":1,"method":"skills/list"}`); w.Code != 200 || !strings.Contains(w.Body.String(), "review") {
		t.Fatal(w.Code, w.Body)
	}
	for _, args := range []string{
		`{"name":"local","url":"https://example.com"}`,
		`{"name":"other"}`,
		`{"server":"local","url":"https://example.com","dir":"` + dir + `"}`,
		`{"server":"local","dir":"` + filepath.Join(dir, "missing") + `"}`,
		`{"server":"local","url":"https://example.com","profiles":["nobody"]}`,
		`{"server":"local","url":"https://example.com","unexpected":true}`,
		`{"server":"local","url":"ftp://example.com"}`,
		`{"server":"local","name":"Local"}`,
		`{"server":"missing","url":"https://example.com"}`,
	} {
		if _, err := callTool(h, "set_server", args); err == nil {
			t.Fatalf("invalid %s accepted", args)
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
				r, _ := http.NewRequest("POST", "http://"+cfg.Listen+"/v1/admin/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
				r.Host = tc.host
				r.Header.Set(BrowserHeader, "1")
				r.Header.Set("Content-Type", "application/json")
				r.Header.Set("Accept", "application/json, text/event-stream")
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
