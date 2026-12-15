package icons

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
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

// stub is a Cache whose sites are a map, with a way to wait for fetches. A
// host mapped to nil answers with no icon; a host not in the map is
// unreachable, like every host while offline.
func stub(t *testing.T, sites map[string][]byte) (*Cache, *[]string, func()) {
	t.Helper()
	var mu sync.Mutex
	var asked []string
	fetched := make(chan struct{}, 16)
	c := With(t.TempDir(), func(_ context.Context, host string) ([]byte, string, error) {
		mu.Lock()
		asked = append(asked, host)
		mu.Unlock()
		if data, ok := sites[host]; ok {
			return data, "png", nil
		}
		return nil, "", errors.New("unreachable")
	})
	c.done = func() { fetched <- struct{}{} }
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
	c, asked, wait := stub(t, map[string][]byte{"example.com": nil})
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

// A kept icon past its month, re-checked while its site can't be reached,
// stays and is served; the check is tried again after an hour, not a month.
func TestExpiredIconIsKeptWhileTheSiteIsUnreachable(t *testing.T) {
	c, asked, wait := stub(t, nil)
	png := filepath.Join(c.dir, "mcp.example.com.png")
	os.WriteFile(png, []byte("\x89PNG old"), 0o600)
	old := time.Now().Add(-31 * 24 * time.Hour)
	os.Chtimes(png, old, old)
	before := c.Version("mcp.example.com")
	wait()
	if v := c.Version("mcp.example.com"); v == "" || v != before {
		t.Fatalf("version %q after a failed re-check, was %q", v, before)
	}
	if _, err := os.Stat(png); err != nil {
		t.Fatalf("a failed re-check deleted the icon: %v", err)
	}
	if _, err := os.Stat(filepath.Join(c.dir, "mcp.example.com.none")); err == nil {
		t.Fatal("a failed re-check marked the icon missing")
	}
	w := httptest.NewRecorder()
	c.Serve(w, httptest.NewRequest("GET", "/", nil), "mcp.example.com")
	if w.Code != 200 || w.Body.String() != "\x89PNG old" {
		t.Fatalf("served %d %q", w.Code, w.Body)
	}
	if len(*asked) != 2 {
		t.Fatalf("asked again at once: %q", *asked)
	}
	c.now = func() time.Time { return time.Now().Add(61 * time.Minute) }
	c.Version("mcp.example.com")
	wait()
	if len(*asked) != 4 {
		t.Fatalf("not asked again after an hour: %q", *asked)
	}
}

// A host never seen whose site can't be reached is not marked missing: it
// is tried again after an hour, not a day.
func TestUnreachableSiteIsTriedAgainSooner(t *testing.T) {
	c, asked, wait := stub(t, nil)
	c.Version("example.com")
	wait()
	if _, err := os.Stat(filepath.Join(c.dir, "example.com.none")); err == nil {
		t.Fatal("an unreachable site was marked as having no icon")
	}
	c.Version("example.com")
	if len(*asked) != 1 {
		t.Fatalf("asked again at once: %q", *asked)
	}
	c.now = func() time.Time { return time.Now().Add(61 * time.Minute) }
	c.Version("example.com")
	wait()
	if len(*asked) != 2 {
		t.Fatalf("not asked again after an hour: %q", *asked)
	}
}

// One unreachable site of the two asked leaves the cache as it was: the
// other might have had the icon.
func TestHalfAnsweredCheckKeepsTheCache(t *testing.T) {
	for _, answered := range []string{"mcp.example.com", "example.com"} {
		c, _, wait := stub(t, map[string][]byte{answered: nil})
		c.Version("mcp.example.com")
		wait()
		if _, err := os.Stat(filepath.Join(c.dir, "mcp.example.com.none")); err == nil {
			t.Errorf("marked missing when only %s answered", answered)
		}
	}
}

// fakeNet is a fake network for fetchWith: each host's replies by path, "*"
// for any path. A host not in it is down; a path not in it is 404.
type fakeNet map[string]map[string]reply

type reply struct {
	status int
	body   string // or, for a redirect, where to
	broken bool   // the body breaks off after the headers
}

func (n fakeNet) RoundTrip(r *http.Request) (*http.Response, error) {
	paths, ok := n[r.URL.Hostname()]
	if !ok {
		return nil, errors.New("connection refused")
	}
	path := r.URL.Path
	if path == "" {
		path = "/"
	}
	rep, ok := paths[path]
	if !ok {
		if rep, ok = paths["*"]; !ok {
			rep = reply{status: 404}
		}
	}
	resp := &http.Response{StatusCode: rep.status, Header: http.Header{}, Request: r, Body: io.NopCloser(strings.NewReader(rep.body))}
	if rep.status >= 300 && rep.status < 400 {
		resp.Header.Set("Location", rep.body)
	}
	if rep.broken {
		resp.Body = io.NopCloser(iotest.ErrReader(errors.New("connection reset")))
	}
	return resp, nil
}

// A check writes "missing" only when every request was answered without an
// icon; a page that answers while its icon, or where it redirects to, can't
// be reached is no answer.
func TestFetchTellsMissingFromUnanswered(t *testing.T) {
	var buf bytes.Buffer
	png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 32, 32)))
	icon := buf.String()
	// 1.1.1.1 is the site, 8.8.8.8 its icon host: public IP literals, so
	// besticon's address check needs no DNS.
	page := reply{status: 200, body: `<html><head><link rel="icon" href="https://8.8.8.8/fav.png"></head></html>`}
	for _, tc := range []struct {
		name    string
		net     fakeNet
		icon    bool
		missing bool
	}{
		{"all down", fakeNet{}, false, false},
		{"no request made", nil, false, false}, // besticon refuses 10.0.0.1 before asking

		{"all 500", fakeNet{"1.1.1.1": {"*": {status: 500}}}, false, false},
		{"page OK, icon host down", fakeNet{"1.1.1.1": {"/": page}}, false, false},
		{"page OK, icon host 503", fakeNet{"1.1.1.1": {"/": page}, "8.8.8.8": {"*": {status: 503}}}, false, false},
		{"page OK, icon breaks off", fakeNet{"1.1.1.1": {"/": page}, "8.8.8.8": {"/fav.png": {status: 200, broken: true}}}, false, false},
		{"redirect to a down host", fakeNet{"1.1.1.1": {"*": {status: 301, body: "https://8.8.4.4/"}}}, false, false},
		{"page OK, icons 404", fakeNet{"1.1.1.1": {"/": page}, "8.8.8.8": {}}, false, true},
		{"no page, icons 404", fakeNet{"1.1.1.1": {}}, false, true},
		{"page OK, icon found", fakeNet{"1.1.1.1": {"/": page}, "8.8.8.8": {"/fav.png": {status: 200, body: icon}}}, true, false},
	} {
		host := "1.1.1.1"
		if tc.net == nil {
			host = "10.0.0.1"
		}
		data, format, err := fetchWith(host, tc.net)
		switch {
		case tc.icon && (string(data) != icon || format != "png" || err != nil):
			t.Errorf("%s: got %d bytes of %q, err %v; want the icon", tc.name, len(data), format, err)
		case tc.missing && (len(data) > 0 || err != nil):
			t.Errorf("%s: got %d bytes, err %v; want missing", tc.name, len(data), err)
		case !tc.icon && !tc.missing && (len(data) > 0 || !errors.Is(err, errUnanswered)):
			t.Errorf("%s: got %d bytes, err %v; want unanswered (keep the old icon)", tc.name, len(data), err)
		}
	}
}
