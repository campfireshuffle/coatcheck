// Package icons finds and keeps the icon of each HTTP server's site, so a
// row can show it instead of its type's glyph. The daemon fetches each site
// itself: no host name is sent to a third-party favicon service.
package icons

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mat/besticon/v3/besticon"
	"golang.org/x/sync/singleflight"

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

// The kinds of file kept, by extension: the formats an <img> shows without
// running anything, and none. SVG can carry script, so it is never kept.
var formats = map[string]string{"png": "image/png", "ico": "image/x-icon", "gif": "image/gif", "jpg": "image/jpeg", "none": ""}

// Find gives a host's icon and its format (png, ico, gif or jpg), nothing
// when the site has no icon, or an error when the site didn't answer.
type Find func(host string) (data []byte, format string, err error)

// Cache keeps one icon per host in dir, as <host>.<format>, or an empty
// <host>.none when the site has none.
type Cache struct {
	dir   string
	find  Find
	now   func() time.Time
	going singleflight.Group // by host
	retry sync.Map           // host to when to ask a site that didn't answer again; for the daemon's life
}

// errUnanswered is a fetch with a request that got no answer: offline, DNS,
// a refused or timed-out connection, or a 5xx, for the page, a redirect or
// an icon.
var errUnanswered = errors.New("site did not answer")

// New keeps icons in dir, fetching each from its site.
func New(dir string) *Cache { return With(dir, fetch) }

// With keeps icons in dir, asking find for each.
func With(dir string, find Find) *Cache { return &Cache{dir: dir, find: find, now: time.Now} }

// domain is a name with a dot in it, safe as a file name.
var domain = regexp.MustCompile(`^[a-z0-9-]+(\.[a-z0-9-]+)+\.?$`)

// Host is the host of rawURL whose icon a row can show, or "" for an
// address with no site of its own: an IP, localhost or a single label.
func Host(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if net.ParseIP(host) != nil || strings.HasSuffix(host, ".localhost") || !domain.MatchString(host) {
		return ""
	}
	return host
}

// Version is what the icon of host has now: "" while there is none, else
// a token that changes when the icon does. Without a fresh answer it starts
// a fetch, which a later call sees.
func (c *Cache) Version(host string) string {
	if host == "" {
		return ""
	}
	ext, info := c.stored(host)
	keep := keepFound
	if ext == "none" {
		keep = keepMissing
	}
	if info == nil || c.now().Sub(info.ModTime()) > keep {
		c.start(host, c.now())
	}
	if formats[ext] == "" {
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
	ext, _ := c.stored(host)
	if formats[ext] == "" {
		NotFound(w)
		return
	}
	data, err := os.ReadFile(c.path(host, ext))
	if err != nil {
		NotFound(w)
		return
	}
	w.Header().Set("Content-Type", formats[ext])
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	// The URL carries the version, so a changed icon has a new URL.
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	w.Write(data)
}

func (c *Cache) path(host, ext string) string { return filepath.Join(c.dir, host+"."+ext) }

// stored is the extension and info of the newest file kept for host, or
// nothing when there is none.
func (c *Cache) stored(host string) (ext string, info fs.FileInfo) {
	if !domain.MatchString(host) {
		return "", nil
	}
	for e := range formats {
		if i, err := os.Stat(c.path(host, e)); err == nil && (info == nil || i.ModTime().After(info.ModTime())) {
			ext, info = e, i
		}
	}
	return ext, info
}

// start fetches host's icon in the background, unless that is running or
// its site didn't answer less than an hour before now.
func (c *Cache) start(host string, now time.Time) {
	c.going.DoChan(host, func() (any, error) {
		if until, ok := c.retry.Load(host); ok && now.Before(until.(time.Time)) {
			return nil, nil
		}
		data, format, err := c.find(host)
		// An MCP host often has no site; its parent domain usually does.
		if _, parent, _ := strings.Cut(host, "."); len(data) == 0 && strings.Contains(parent, ".") {
			var perr error
			data, format, perr = c.find(parent)
			err = errors.Join(err, perr)
		}
		// No icon and a site that didn't answer: keep what is kept, ask again later.
		if len(data) == 0 && err != nil {
			c.retry.Store(host, now.Add(retryUnanswered))
			return nil, nil
		}
		c.retry.Delete(host)
		c.save(host, data, format)
		return nil, nil
	})
}

// save keeps data as host's icon, replacing any other, or marks it as having none.
func (c *Cache) save(host string, data []byte, format string) {
	if formats[format] == "" || len(data) == 0 || len(data) > maxBytes {
		format, data = "none", nil
	}
	if os.MkdirAll(c.dir, 0o700) != nil || files.Replace(c.path(host, format), 0o600, data) != nil {
		return
	}
	for other := range formats {
		if other != format {
			os.Remove(c.path(host, other))
		}
	}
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
	f := besticon.New(besticon.WithLogger(rec), besticon.WithDefaultFormats("png", "ico", "gif", "jpg"), besticon.WithHTTPClient(client)).NewIconFinder()
	_, err := f.FetchIcons("https://" + host)
	if icon := f.IconInSizeRange(besticon.SizeRange{Min: 16, Perfect: 64, Max: 256}); icon != nil {
		return icon.ImageData, icon.Format, nil
	}
	if rec.failed.Load() || !rec.answered.Load() {
		return nil, "", errors.Join(errUnanswered, err)
	}
	return nil, "", nil
}

// answers watches besticon's requests: whether any got an answer, a
// response below 500, and whether any failed: no response, a 5xx, or a body
// that broke off. It is besticon's logger, which sees each request's end
// after its redirects and logs nothing, and the transport under it, which
// reads each body whole, so one that breaks off fails its request, unless
// that is a redirect, which is still followed.
type answers struct {
	inner            http.RoundTripper
	answered, failed atomic.Bool
}

func (a *answers) LogError(error) {}

func (a *answers) LogResponse(_ *http.Request, resp *http.Response, _ time.Duration, err error) {
	if err != nil || resp.StatusCode >= 500 {
		a.failed.Store(true)
	} else {
		a.answered.Store(true)
	}
}

func (a *answers) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := a.inner.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 10<<20)) // besticon's own limit
	if err != nil {
		a.failed.Store(true)
		if resp.StatusCode/100 != 3 { // a redirect needs no body
			return nil, err
		}
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))
	return resp, nil
}
