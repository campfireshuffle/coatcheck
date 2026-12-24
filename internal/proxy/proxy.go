// Package proxy forwards /v1/mcp/{server} to the upstream server,
// unchanged except for its credential (an OAuth token, or the server's API
// key in its header) and two headers that keep upstream content from
// running as a page on CoatCheck's origin. Redirects
// on the upstream's origin are followed; the harness never sees one.
package proxy

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"time"

	"golang.org/x/oauth2"

	"github.com/campfireshuffle/coatcheck/internal/auth"
	"github.com/campfireshuffle/coatcheck/internal/config"
)

const maxBody = 16 << 20

var errSignIn = auth.ErrSignedOut

// errNoKey is an API-key server's call when it has no key stored.
var errNoKey = errors.New("needs an API key")

// transport never asks for compression the harness did not, so the upstream's
// encoding and Content-Length pass through as sent.
var transport = func() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.DisableCompression = true
	return t
}()

type Proxy struct {
	Config func() *config.Config
	Auth   *auth.Manager
	// Refused, if set, takes the URL of a server that answered a call made
	// without a token with 401: it needs a sign-in.
	Refused func(rawURL string)
}

func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	srv := p.Config().Route(r.PathValue("server"))
	if srv == nil {
		http.Error(w, "coatcheck: no such server; next: coatcheck status", http.StatusNotFound)
		return
	}
	upstream, err := url.Parse(srv.URL)
	if err != nil {
		http.Error(w, "coatcheck: "+srv.Name+": bad upstream url", http.StatusInternalServerError)
		return
	}

	var body []byte
	if r.Body != nil {
		body, err = io.ReadAll(io.LimitReader(r.Body, maxBody+1))
		if err != nil || len(body) > maxBody {
			http.Error(w, "coatcheck: request body too large", http.StatusRequestEntityTooLarge)
			return
		}
	}
	start := time.Now()
	// The UI shares this origin, so upstream HTML must never run as a page here.
	w.Header().Set("Content-Security-Policy", "sandbox")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	status := 0

	rp := &httputil.ReverseProxy{
		FlushInterval: -1,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme = upstream.Scheme
			pr.Out.URL.Host = upstream.Host
			pr.Out.URL.Path = upstream.Path
			pr.Out.URL.RawPath = upstream.RawPath
			pr.Out.URL.RawQuery = pr.In.URL.RawQuery
			pr.Out.Host = upstream.Host
			pr.Out.RequestURI = "" // sent through a client, which follows redirects
			// Never forward the harness's own credentials or browser context.
			pr.Out.Header.Del("Authorization")
			pr.Out.Header.Del("Cookie")
			pr.Out.Header.Del("Origin")
			// The body goes up whole with its length, so no trailers: one could
			// carry the harness's credential past the headers deleted above.
			pr.Out.Trailer = nil
			pr.Out.GetBody = func() (io.ReadCloser, error) {
				if len(body) == 0 {
					return http.NoBody, nil // sent with Content-Length: 0, not chunked
				}
				return io.NopCloser(bytes.NewReader(body)), nil
			}
			pr.Out.Body, _ = pr.Out.GetBody()
			pr.Out.ContentLength = int64(len(body))
		},
		Transport: redirects(credential(p, srv, upstream), upstream),
		ModifyResponse: func(resp *http.Response) error {
			if err := rebase(resp); err != nil {
				resp.Body.Close()
				return err
			}
			resp.Header.Del("X-Content-Type-Options")
			// The harness signs in only through CoatCheck: an upstream's
			// challenge would lead it to sign in around CoatCheck.
			resp.Header.Del("WWW-Authenticate")
			status = resp.StatusCode
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			// A call the daemon ended, as when it stops, says why; a harness
			// that hung up leaves the plain cancellation.
			if ctx := r.Context(); ctx.Err() != nil && context.Cause(ctx) != ctx.Err() {
				status = http.StatusServiceUnavailable
				http.Error(w, "coatcheck: "+context.Cause(ctx).Error(), http.StatusServiceUnavailable)
				return
			}
			// Not 401: that would make the harness start its own OAuth flow.
			if errors.Is(err, errNoKey) {
				status = http.StatusServiceUnavailable
				http.Error(w, fmt.Sprintf("coatcheck: %s: needs an API key; next: coatcheck server edit --server %s --api-key", srv.Name, srv.Name), http.StatusServiceUnavailable)
				return
			}
			if errors.Is(err, errSignIn) {
				status = http.StatusServiceUnavailable
				why := "not signed in"
				if ended := (*auth.Ended)(nil); errors.As(err, &ended) {
					why = ended.Why.Line()
				}
				http.Error(w, fmt.Sprintf("coatcheck: %s: %s; next: coatcheck sign-in --server %s", srv.Name, why, srv.Name), http.StatusServiceUnavailable)
				return
			}
			// The client's error names the request URL, and with it the harness's query.
			if inner := (*url.Error)(nil); errors.As(err, &inner) {
				err = inner.Err
			}
			status = http.StatusBadGateway
			http.Error(w, "coatcheck: "+srv.Name+": upstream error: "+err.Error(), http.StatusBadGateway)
		},
	}
	rp.ServeHTTP(w, r)

	slog.Info("call", "server", srv.Name, "http", r.Method, "status", status, "ms", time.Since(start).Milliseconds())
}

// redirects follows redirects on the upstream's origin through next, which
// signs each hop in. Any other redirect is answered as it came, for rebase.
func redirects(next http.RoundTripper, upstream *url.URL) http.RoundTripper {
	client := &http.Client{
		Transport: next,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			// Follow only within the upstream's origin, and only when the method is
			// kept: a 301, 302 or 303 turns a POST into a GET and drops the body.
			if req.URL.Scheme != upstream.Scheme || req.URL.Host != upstream.Host || req.Method != via[0].Method {
				return http.ErrUseLastResponse
			}
			if len(via) >= 10 {
				return errors.New("too many redirects")
			}
			return nil
		},
	}
	return roundTripper(func(req *http.Request) (*http.Response, error) {
		return client.Do(req)
	})
}

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

// rebase keeps every upstream Location from the harness: one that follows
// the harness would reach the upstream without CoatCheck's token. A redirect
// that leaves the upstream's origin says where it points, without its query.
func rebase(resp *http.Response) error {
	location := resp.Header.Get("Location")
	if location == "" {
		return nil
	}
	resp.Header.Del("Location")
	if resp.StatusCode/100 != 3 {
		return nil
	}
	target, err := resp.Request.URL.Parse(location)
	if err != nil {
		return errors.New("server moved; update its URL")
	}
	return fmt.Errorf("server moved to %s; update its URL", target.Path)
}

// credential is what signs each of srv's requests in: its API key when it
// has an api_key header, and its OAuth sign-in otherwise, never both.
func credential(p *Proxy, srv *config.Server, upstream *url.URL) http.RoundTripper {
	if srv.APIKey != "" {
		return &keyTransport{proxy: p, server: srv}
	}
	return &tokenTransport{proxy: p, server: srv.ID, name: srv.Name, url: srv.URL, origin: upstream.Scheme + "://" + upstream.Host}
}

// keyTransport sends each request with the server's stored API key as the
// only value of its header. A 401 is the upstream's answer to that key:
// there is nothing to renew, so it goes to the harness as it is, without
// its challenge, as every answer goes.
type keyTransport struct {
	proxy  *Proxy
	server *config.Server
}

func (t *keyTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	key, err := t.proxy.Auth.APIKey(t.server.ID, t.server.URL)
	if err != nil {
		return nil, errors.New("credential store unavailable")
	}
	if key == "" {
		return nil, errNoKey
	}
	req = req.Clone(req.Context())
	req.Header.Set(t.server.APIKey, t.server.KeyValue(key))
	return t.proxy.send(req)
}

type tokenTransport struct {
	proxy  *Proxy
	server string
	name   string
	url    string
	origin string
}

func (t *tokenTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	src, err := t.proxy.Auth.TokenSource(req.Context(), t.server, t.origin)
	if errors.Is(err, auth.ErrSignedOut) {
		return nil, err
	}
	if err != nil {
		return nil, errors.New("credential store unavailable")
	}
	if src == nil {
		resp, err := t.proxy.send(req)
		if err == nil && resp.StatusCode == http.StatusUnauthorized {
			resp.Body.Close()
			if t.proxy.Refused != nil {
				t.proxy.Refused(t.url)
			}
			return nil, errSignIn
		}
		return resp, err
	}
	tok, err := src.Token()
	if err != nil {
		return nil, t.refreshFailed(err)
	}
	resp, err := t.proxy.send(signed(req, tok))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusUnauthorized {
		return t.accepted(src, tok, resp), nil
	}
	// The server rejected a token before it expired, as when it was revoked.
	// Refresh it and send the request once more.
	renewed, err := src.Renew(tok)
	if errors.Is(err, auth.ErrRenewLater) {
		return resp, nil
	}
	resp.Body.Close()
	if err != nil {
		return nil, t.refreshFailed(err)
	}
	again := req.Clone(req.Context())
	if req.GetBody != nil {
		if again.Body, err = req.GetBody(); err != nil {
			return nil, err
		}
	}
	resp, err = t.proxy.send(signed(again, renewed))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusUnauthorized {
		src.Reject(renewed)
		return resp, nil
	}
	return t.accepted(src, renewed, resp), nil
}

// accepted is resp, the server's answer to a call it took tok for. A 403
// may ask CoatCheck's sign-in for a step-up.
func (t *tokenTransport) accepted(src auth.Source, tok *oauth2.Token, resp *http.Response) *http.Response {
	src.Accept(tok)
	if resp.StatusCode == http.StatusForbidden {
		t.proxy.Auth.StepUp(t.server, src, resp.Header.Values("WWW-Authenticate"))
	}
	return resp
}

// send sends req upstream, unless it would reach CoatCheck itself.
func (p *Proxy) send(req *http.Request) (*http.Response, error) {
	return auth.Guard{Listen: p.Config().Listen, Base: transport}.RoundTrip(req)
}

// signed is req with tok as its only credential.
func signed(req *http.Request, tok *oauth2.Token) *http.Request {
	req = req.Clone(req.Context())
	tok.SetAuthHeader(req)
	return req
}

func (t *tokenTransport) refreshFailed(err error) error {
	slog.Warn("refresh failed", "server", t.name, "detail", auth.RefreshDetail(err))
	if errors.Is(err, auth.ErrSignedOut) {
		return err
	}
	// Token endpoint errors may echo credentials in their response bodies.
	var rejected *oauth2.RetrieveError
	if errors.As(err, &rejected) && rejected.ErrorCode == "temporarily_unavailable" {
		return errors.New("refresh upstream token: temporarily_unavailable")
	}
	return errors.New("refresh upstream token failed")
}
