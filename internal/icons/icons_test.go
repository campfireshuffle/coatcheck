package icons

import (
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestHost(t *testing.T) {
	for url, want := range map[string]string{
		"https://mcp.example.com/mcp":      "mcp.example.com",
		"https://MCP.Example.com:8443/x?y": "mcp.example.com",
		"https://example.com":              "example.com",
		"http://mcp.example.com/mcp":       "", // plain HTTP is only for loopback
		"https://127.0.0.1:27182/mcp":      "",
		"https://[::1]/mcp":                "",
		"https://localhost/mcp":            "",
		"https://app.localhost/mcp":        "",
		"https://intranet/mcp":             "",
		"https://exa_mple.com/mcp":         "",
		"":                                 "",
	} {
		if got := Host(url); got != want {
			t.Errorf("Host(%q) = %q, want %q", url, got, want)
		}
	}
}

// stub is a Cache whose sites are a map, with a way to wait for fetches.
func stub(t *testing.T, sites map[string][]byte) (*Cache, *[]string, func()) {
	t.Helper()
	var mu sync.Mutex
	var asked []string
	fetched := make(chan struct{}, 16)
	c := &Cache{dir: t.TempDir(), now: time.Now, going: map[string]bool{}, done: func() { fetched <- struct{}{} }}
	c.find = func(_ context.Context, host string) ([]byte, string, error) {
		mu.Lock()
		asked = append(asked, host)
		mu.Unlock()
		if data, ok := sites[host]; ok {
			return data, "png", nil
		}
		return nil, "", errors.New("no site")
	}
	wait := func() {
		select {
		case <-fetched:
		case <-time.After(5 * time.Second):
			t.Fatal("fetch never ended")
		}
	}
	return c, &asked, wait
}

func TestIconIsFetchedOnceThenServed(t *testing.T) {
	c, asked, wait := stub(t, map[string][]byte{"mcp.example.com": []byte("\x89PNG one")})
	if v := c.Version("mcp.example.com"); v != "" {
		t.Fatalf("version before the fetch = %q", v)
	}
	wait()
	v := c.Version("mcp.example.com")
	if v == "" || len(*asked) != 1 {
		t.Fatalf("version %q after asking %q", v, *asked)
	}
	w := httptest.NewRecorder()
	c.Serve(w, httptest.NewRequest("GET", "/", nil), "mcp.example.com")
	if w.Code != 200 || w.Body.String() != "\x89PNG one" || w.Header().Get("Content-Type") != "image/png" || w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("served %d %q %v", w.Code, w.Body, w.Header())
	}
}

func TestParentDomainIsTheFallback(t *testing.T) {
	c, asked, wait := stub(t, map[string][]byte{"example.com": []byte("parent")})
	c.Version("mcp.example.com")
	wait()
	if c.Version("mcp.example.com") == "" || len(*asked) != 2 || (*asked)[1] != "example.com" {
		t.Fatalf("asked %q", *asked)
	}
}

// A site with no icon is not asked again until a day has passed.
func TestMissingIconIsRememberedForADay(t *testing.T) {
	c, asked, wait := stub(t, nil)
	c.Version("example.com")
	wait()
	if v := c.Version("example.com"); v != "" {
		t.Fatalf("version of a missing icon = %q", v)
	}
	if len(*asked) != 1 {
		t.Fatalf("asked again at once: %q", *asked)
	}
	c.now = func() time.Time { return time.Now().Add(25 * time.Hour) }
	c.Version("example.com")
	wait()
	if len(*asked) != 2 {
		t.Fatalf("not asked again after a day: %q", *asked)
	}
	w := httptest.NewRecorder()
	c.Serve(w, httptest.NewRequest("GET", "/", nil), "example.com")
	if w.Code != 404 {
		t.Fatalf("served a missing icon: %d", w.Code)
	}
}

// Too large, or in a format an <img> could run, is kept as no icon.
func TestUnsafeIconsAreNotKept(t *testing.T) {
	c, _, _ := stub(t, nil)
	c.save("big.example.com", make([]byte, maxBytes+1), "png")
	c.save("svg.example.com", []byte("<svg onload=alert(1)>"), "svg")
	for _, host := range []string{"big.example.com", "svg.example.com"} {
		if v := c.Version(host); v != "" {
			t.Errorf("%s: version %q", host, v)
		}
		if _, err := os.Stat(filepath.Join(c.dir, host+".none")); err != nil {
			t.Errorf("%s: not marked as having none: %v", host, err)
		}
	}
}

func TestServeRefusesOddHosts(t *testing.T) {
	c, _, _ := stub(t, nil)
	os.WriteFile(filepath.Join(filepath.Dir(c.dir), "secret.png"), []byte("x"), 0o600)
	for _, host := range []string{"../secret", "..", ".png", "a/b"} {
		w := httptest.NewRecorder()
		c.Serve(w, httptest.NewRequest("GET", "/", nil), host)
		if w.Code != 404 {
			t.Errorf("Serve(%q) = %d", host, w.Code)
		}
	}
}
