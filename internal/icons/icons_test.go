package icons

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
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

// stub is a Cache whose sites are a map. A host mapped to nil answers with
// no icon; a host not in the map is unreachable, like every host while
// offline. check reads host's version and waits for the fetch that starts,
// if any; asked is every host asked so far.
type stub struct {
	*Cache
	t     *testing.T
	asked []string
}

func newStub(t *testing.T, sites map[string]string) *stub {
	s := &stub{t: t}
	s.Cache = With(t.TempDir(), func(host string) ([]byte, string, error) {
		s.asked = append(s.asked, host)
		if data, ok := sites[host]; ok {
			return []byte(data), "png", nil
		}
		return nil, "", errors.New("unreachable")
	})
	return s
}

func (s *stub) check(host string) string {
	v := s.Version(host)
	<-s.going.DoChan(host, func() (any, error) { return nil, nil })
	return v
}

// later moves the cache's clock to d from now.
func (s *stub) later(d time.Duration) { s.now = func() time.Time { return time.Now().Add(d) } }

func (s *stub) wantAsked(hosts ...string) {
	s.t.Helper()
	if !slices.Equal(s.asked, hosts) {
		s.t.Fatalf("asked %q, want %q", s.asked, hosts)
	}
}

func (s *stub) get(host string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	s.Serve(w, httptest.NewRequest("GET", "/", nil), host)
	return w
}

func (s *stub) markedMissing(host string) bool {
	_, err := os.Stat(s.path(host, "none"))
	return err == nil
}

func TestIconIsFetchedOnceThenServed(t *testing.T) {
	c := newStub(t, map[string]string{"mcp.example.com": "\x89PNG one"})
	if v := c.check("mcp.example.com"); v != "" {
		t.Fatalf("version before the fetch = %q", v)
	}
	if c.check("mcp.example.com") == "" {
		t.Fatal("no version after the fetch")
	}
	c.wantAsked("mcp.example.com")
	w := c.get("mcp.example.com")
	if w.Code != 200 || w.Body.String() != "\x89PNG one" || w.Header().Get("Content-Type") != "image/png" || w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("served %d %q %v", w.Code, w.Body, w.Header())
	}
}

func TestParentDomainIsTheFallback(t *testing.T) {
	c := newStub(t, map[string]string{"example.com": "parent"})
	c.check("mcp.example.com")
	if c.check("mcp.example.com") == "" {
		t.Fatal("no icon from the parent")
	}
	c.wantAsked("mcp.example.com", "example.com")
}

// A new icon in another format replaces the old one, or the mark for none.
func TestOneFilePerHost(t *testing.T) {
	c := newStub(t, nil)
	for _, format := range []string{"png", "", "ico"} {
		c.save("example.com", []byte(format), format)
		if files, _ := os.ReadDir(c.dir); len(files) != 1 {
			t.Fatalf("after %q: %v", format, files)
		}
	}
	if w := c.get("example.com"); w.Body.String() != "ico" || w.Header().Get("Content-Type") != "image/x-icon" {
		t.Fatalf("served %q %v", w.Body, w.Header())
	}
}

// A site with no icon is not asked again until a day has passed.
func TestMissingIconIsRememberedForADay(t *testing.T) {
	c := newStub(t, map[string]string{"example.com": ""})
	c.check("example.com")
	c.later(23 * time.Hour)
	if v := c.check("example.com"); v != "" {
		t.Fatalf("version of a missing icon = %q", v)
	}
	c.wantAsked("example.com")
	c.later(25 * time.Hour)
	c.check("example.com")
	c.wantAsked("example.com", "example.com")
	if w := c.get("example.com"); w.Code != 404 {
		t.Fatalf("served a missing icon: %d", w.Code)
	}
}

// Too large, or in a format an <img> could run, is kept as no icon.
func TestUnsafeIconsAreNotKept(t *testing.T) {
	c := newStub(t, nil)
	c.save("big.example.com", make([]byte, maxBytes+1), "png")
	c.save("svg.example.com", []byte("<svg onload=alert(1)>"), "svg")
	for _, host := range []string{"big.example.com", "svg.example.com"} {
		if v := c.Version(host); v != "" || !c.markedMissing(host) {
			t.Errorf("%s: version %q, marked missing %v", host, v, c.markedMissing(host))
		}
	}
}

func TestServeRefusesOddHosts(t *testing.T) {
	c := newStub(t, nil)
	os.WriteFile(filepath.Join(filepath.Dir(c.dir), "secret.png"), []byte("x"), 0o600)
	for _, host := range []string{"../secret", "..", ".png", "a/b"} {
		if w := c.get(host); w.Code != 404 {
			t.Errorf("Serve(%q) = %d", host, w.Code)
		}
	}
}

// A kept icon past its month, re-checked while its site can't be reached,
// stays and is served; the check is tried again after an hour, not a month.
func TestExpiredIconIsKeptWhileTheSiteIsUnreachable(t *testing.T) {
	c := newStub(t, nil)
	png, old := c.path("mcp.example.com", "png"), time.Now().Add(-31*24*time.Hour)
	os.WriteFile(png, []byte("\x89PNG old"), 0o600)
	os.Chtimes(png, old, old)
	before := c.check("mcp.example.com")
	if v := c.check("mcp.example.com"); v == "" || v != before {
		t.Fatalf("version %q after a failed re-check, was %q", v, before)
	}
	if c.markedMissing("mcp.example.com") {
		t.Fatal("a failed re-check marked the icon missing")
	}
	if w := c.get("mcp.example.com"); w.Code != 200 || w.Body.String() != "\x89PNG old" {
		t.Fatalf("served %d %q", w.Code, w.Body)
	}
	c.wantAsked("mcp.example.com", "example.com")
	c.later(61 * time.Minute)
	c.check("mcp.example.com")
	c.wantAsked("mcp.example.com", "example.com", "mcp.example.com", "example.com")
}

// A host never seen whose site, or its parent's, can't be reached is not
// marked missing: it is tried again after an hour, not a day.
func TestUnreachableSiteIsTriedAgainSooner(t *testing.T) {
	for _, answered := range []string{"", "mcp.example.com", "example.com"} {
		c := newStub(t, map[string]string{answered: ""})
		c.check("mcp.example.com")
		c.check("mcp.example.com")
		if c.markedMissing("mcp.example.com") {
			t.Errorf("marked missing when only %q answered", answered)
		}
		c.wantAsked("mcp.example.com", "example.com")
		c.later(61 * time.Minute)
		c.check("mcp.example.com")
		c.wantAsked("mcp.example.com", "example.com", "mcp.example.com", "example.com")
	}
}

// Many reads of status at once ask a site that doesn't answer only once.
func TestUnansweredSiteIsAskedOnceAnHour(t *testing.T) {
	for range 20000 {
		var asked atomic.Int32
		c := With("", func(string) ([]byte, string, error) {
			asked.Add(1)
			return nil, "", errors.New("unreachable")
		})
		now := time.Now()
		var reads sync.WaitGroup
		for range 8 {
			reads.Go(func() { c.start("example.com", now) })
		}
		reads.Wait()
		<-c.going.DoChan("example.com", func() (any, error) { return nil, nil })
		if n := asked.Load(); n != 1 {
			t.Fatalf("asked %d times", n)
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
		{"redirect breaks off, icons 404", fakeNet{"1.1.1.1": {"*": {status: 301, body: "https://8.8.8.8/", broken: true}}, "8.8.8.8": {}}, false, false},
		{"redirect breaks off, icon found", fakeNet{"1.1.1.1": {"*": {status: 301, body: "https://8.8.8.8/", broken: true}}, "8.8.8.8": {"/": page, "/fav.png": {status: 200, body: icon}}}, true, false},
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
