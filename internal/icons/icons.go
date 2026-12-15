// Package icons finds and keeps the icon of each HTTP server's site, so a
// row can show it instead of its type's glyph. The daemon fetches each site
// itself: no host name is sent to a third-party favicon service.
package icons

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mat/besticon/v3/besticon"

	"github.com/campfireshuffle/coatcheck/internal/files"
)

const (
	// A found icon is fetched again after a month, a missing one after a day.
	keepFound   = 30 * 24 * time.Hour
	keepMissing = 24 * time.Hour
	// A check the site didn't answer is tried again after an hour.
	retryUnanswered = time.Hour
	// The largest icon kept; besticon's own limit is 10 MB.
	maxBytes = 256 << 10
)

// Formats an <img> shows without running anything. SVG can carry script, so it is never kept.
var formats = map[string]string{"png": "image/png", "ico": "image/x-icon", "gif": "image/gif", "jpg": "image/jpeg"}

// Cache keeps one icon per host in dir, as <host>.<format>, or an empty
// <host>.none when the site has none.
type Cache struct {
	dir   string
	find  func(ctx context.Context, host string) (data []byte, format string, err error)
	now   func() time.Time
	mu    sync.Mutex
	going map[string]bool      // hosts being fetched
	retry map[string]time.Time // hosts whose site didn't answer, and when to ask again; for the daemon's life
	done  func()               // runs after each fetch; tests wait on it
}

// errUnanswered is a fetch with a request that got no answer: offline, DNS,
// a refused or timed-out connection, or a 5xx, for the page, a redirect or
// an icon.
var errUnanswered = errors.New("site did not answer")

// New keeps icons in dir, fetching each from its site.
func New(dir string) *Cache {
	return With(dir, func(_ context.Context, host string) ([]byte, string, error) { return fetch(host) })
}

// With keeps icons in dir, asking find for each: its image and format (png,
// ico, gif or jpg), nothing when the site has no icon, or an error when the
// site didn't answer.
func With(dir string, find func(ctx context.Context, host string) ([]byte, string, error)) *Cache {
	return &Cache{dir: dir, find: find, now: time.Now, going: map[string]bool{}, retry: map[string]time.Time{}}
}

// Host is the host of rawURL whose icon a row can show, or "" for an
// address with no site of its own: an IP, localhost or a single label.
func Host(rawURL string) string {
	rest, ok := strings.CutPrefix(rawURL, "https://")
	if !ok {
		return ""
	}
	host := strings.ToLower(rest)
	if i := strings.IndexAny(host, "/?#"); i >= 0 {
		host = host[:i]
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	if net.ParseIP(strings.Trim(host, "[]")) != nil || !strings.Contains(host, ".") || host == "localhost" || strings.HasSuffix(host, ".localhost") || !valid(host) {
		return ""
	}
	return host
}

// valid reports whether host is safe as a file name: letters, digits, dots and hyphens only.
func valid(host string) bool {
	for _, r := range host {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '.' || r == '-') {
			return false
		}
	}
	return host != "" && host[0] != '.' && !strings.Contains(host, "..")
}

// Version is what the icon of host has now: "" while there is none, else
// a token that changes when the icon does. Without a fresh answer it starts
// a fetch, which a later call sees.
func (c *Cache) Version(host string) string {
	if host == "" {
		return ""
	}
	path, info := c.stored(host)
	if info == nil || c.now().Sub(info.ModTime()) > keep(path) {
		c.start(host, c.now())
	}
	if info == nil || strings.HasSuffix(path, ".none") {
		return ""
	}
	return strconv.FormatInt(info.ModTime().UnixMilli(), 36)
}

// NotFound answers that there is no icon.
func NotFound(w http.ResponseWriter) {
	http.Error(w, "coatcheck: no site icon", http.StatusNotFound)
}

// Serve writes host's icon, or 404 when there is none.
func (c *Cache) Serve(w http.ResponseWriter, r *http.Request, host string) {
	path, info := c.stored(host)
	format := strings.TrimPrefix(filepath.Ext(path), ".")
	if info == nil || formats[format] == "" || !valid(host) {
		NotFound(w)
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		NotFound(w)
		return
	}
	w.Header().Set("Content-Type", formats[format])
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	// The URL carries the version, so a changed icon has a new URL.
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	w.Write(data)
}

// stored is the file kept for host and its info, or nil when there is none.
func (c *Cache) stored(host string) (string, fs.FileInfo) {
	if !valid(host) {
		return "", nil
	}
	matches, _ := filepath.Glob(filepath.Join(c.dir, host+".*"))
	var path string
	var info fs.FileInfo
	for _, m := range matches {
		ext := strings.TrimPrefix(filepath.Ext(m), ".")
		if strings.TrimSuffix(filepath.Base(m), "."+ext) != host || formats[ext] == "" && ext != "none" {
			continue
		}
		if i, err := os.Stat(m); err == nil && (info == nil || i.ModTime().After(info.ModTime())) {
			path, info = m, i
		}
	}
	return path, info
}

func keep(path string) time.Duration {
	if strings.HasSuffix(path, ".none") {
		return keepMissing
	}
	return keepFound
}

// start fetches host's icon in the background, unless that is running or
// its site didn't answer less than an hour before now.
func (c *Cache) start(host string, now time.Time) {
	c.mu.Lock()
	if c.going[host] || now.Before(c.retry[host]) {
		c.mu.Unlock()
		return
	}
	c.going[host] = true
	c.mu.Unlock()
	go func() {
		defer func() {
			c.mu.Lock()
			delete(c.going, host)
			done := c.done
			c.mu.Unlock()
			if done != nil {
				done()
			}
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		data, format, err := c.find(ctx, host)
		// An MCP host often has no site; its parent domain usually does.
		if parent, ok := parentDomain(host); ok && len(data) == 0 {
			var perr error
			if data, format, perr = c.find(ctx, parent); len(data) > 0 {
				err = nil
			} else {
				err = errors.Join(err, perr)
			}
		}
		// No icon and a site that didn't answer: keep what is kept, ask again later.
		if len(data) == 0 && err != nil {
			c.mu.Lock()
			c.retry[host] = now.Add(retryUnanswered)
			c.mu.Unlock()
			return
		}
		c.mu.Lock()
		delete(c.retry, host)
		c.mu.Unlock()
		c.save(host, data, format)
	}()
}

// save keeps data as host's icon, replacing any other, or marks it as having none.
func (c *Cache) save(host string, data []byte, format string) {
	ext := format
	if formats[format] == "" || len(data) == 0 || len(data) > maxBytes {
		ext, data = "none", nil
	}
	if err := os.MkdirAll(c.dir, 0o700); err != nil {
		return
	}
	path := filepath.Join(c.dir, host+"."+ext)
	if files.Replace(path, 0o600, data) != nil {
		return
	}
	for other := range formats {
		if other != ext {
			os.Remove(filepath.Join(c.dir, host+"."+other))
		}
	}
	if ext != "none" {
		os.Remove(filepath.Join(c.dir, host+".none"))
	}
}

// parentDomain drops the first label: mcp.example.com is example.com. A
// two-label host has none.
func parentDomain(host string) (string, bool) {
	_, parent, ok := strings.Cut(host, ".")
	return parent, ok && strings.Contains(parent, ".")
}

// fetch asks besticon for host's best icon between 16 and 256 pixels, or
// errUnanswered unless every request got an answer. besticon reports a site
// or icon it couldn't reach as no icon, so fetch watches its requests.
func fetch(host string) ([]byte, string, error) {
	return fetchWith(host, besticon.NewDefaultHTTPClient().Transport)
}

// fetchWith is fetch whose requests go through transport.
func fetchWith(host string, transport http.RoundTripper) ([]byte, string, error) {
	client := besticon.NewDefaultHTTPClient()
	rec := &answers{inner: transport}
	client.Transport = rec
	finder := besticon.New(besticon.WithLogger(rec), besticon.WithDefaultFormats("png", "ico", "gif", "jpg"), besticon.WithHTTPClient(client))
	f := finder.NewIconFinder()
	_, err := f.FetchIcons("https://" + host)
	icon := f.IconInSizeRange(besticon.SizeRange{Min: 16, Perfect: 64, Max: 256})
	switch {
	case icon != nil && len(icon.ImageData) > 0:
		return icon.ImageData, icon.Format, nil
	case rec.failed.Load() || !rec.answered.Load():
		return nil, "", errors.Join(errUnanswered, err)
	}
	return nil, "", nil
}

// answers watches besticon's requests: whether any got an answer, a
// response below 500, and whether any failed: no response, a 5xx, or a body
// that broke off. It is besticon's logger, which sees each request's end
// after its redirects and logs nothing, and the transport under it, which
// sees its body.
type answers struct {
	inner    http.RoundTripper
	answered atomic.Bool
	failed   atomic.Bool
}

func (a *answers) LogResponse(_ *http.Request, resp *http.Response, _ time.Duration, err error) {
	if err != nil || resp.StatusCode >= 500 {
		a.failed.Store(true)
	} else {
		a.answered.Store(true)
	}
}

func (a *answers) LogError(error) {}

func (a *answers) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := a.inner.RoundTrip(r)
	if err == nil {
		resp.Body = watched{resp.Body, a}
	}
	return resp, err
}

// watched is a response body that notes when reading it fails.
type watched struct {
	io.ReadCloser
	a *answers
}

func (w watched) Read(p []byte) (int, error) {
	n, err := w.ReadCloser.Read(p)
	if err != nil && err != io.EOF {
		w.a.failed.Store(true)
	}
	return n, err
}
