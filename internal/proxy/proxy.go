// Package proxy forwards /v1/mcp/{server} to the upstream server,
// unchanged except for the Authorization header, redirects and two headers
// that keep upstream content from running as a page on CoatCheck's origin.
package proxy

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"time"

	"golang.org/x/oauth2"

	"github.com/campfireshuffle/coatcheck/internal/activity"
	"github.com/campfireshuffle/coatcheck/internal/auth"
	"github.com/campfireshuffle/coatcheck/internal/config"
)

const maxBody = 16 << 20

var errSignIn = errors.New("sign-in needed")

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
	Log    *activity.Log
	Now    func() time.Time
}

func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	srv := p.Config().Route(r.PathValue("server"))
	if srv == nil {
		http.Error(w, "coatcheck: no such server", http.StatusNotFound)
		return
	}
	upstream, err := url.Parse(srv.URL)
	if err != nil {
		http.Error(w, "coatcheck: bad upstream url", http.StatusInternalServerError)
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
	method, tool, client := activity.Peek(body)
	start := time.Now()
	// The UI shares this origin, so upstream HTML must never run as a page here.
	w.Header().Set("Content-Security-Policy", "sandbox")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	ev := activity.Event{Time: p.Now(), Server: srv.Name, ServerID: srv.ID, HTTP: r.Method, Method: method, Tool: tool, Client: client}

	rp := &httputil.ReverseProxy{
		FlushInterval: -1,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme = upstream.Scheme
			pr.Out.URL.Host = upstream.Host
			pr.Out.URL.Path = upstream.Path
			pr.Out.URL.RawPath = upstream.RawPath
			pr.Out.URL.RawQuery = pr.In.URL.RawQuery
			pr.Out.Host = upstream.Host
			// Never forward the harness's own credentials or browser context.
			pr.Out.Header.Del("Authorization")
			pr.Out.Header.Del("Cookie")
			pr.Out.Header.Del("Origin")
			pr.Out.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(body)), nil }
			pr.Out.Body, _ = pr.Out.GetBody()
			pr.Out.ContentLength = int64(len(body))
		},
		Transport: &tokenTransport{proxy: p, server: srv.ID, origin: upstream.Scheme + "://" + upstream.Host},
		ModifyResponse: func(resp *http.Response) error {
			if resp.StatusCode == http.StatusUnauthorized {
				resp.Body.Close()
				return errSignIn
			}
			if err := rebase(resp, upstream); err != nil {
				resp.Body.Close()
				return err
			}
			resp.Header.Del("X-Content-Type-Options")
			ev.Status = resp.StatusCode
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if errors.Is(err, errSignIn) {
				// Not 401: that would make the harness start its own OAuth flow.
				ev.Status = http.StatusServiceUnavailable
				ev.Error = "sign-in needed"
				http.Error(w, fmt.Sprintf("coatcheck: sign in first: coatcheck sign-in --server %s", srv.Name), http.StatusServiceUnavailable)
				return
			}
			ev.Status = http.StatusBadGateway
			ev.Error = err.Error()
			http.Error(w, "coatcheck: upstream error: "+err.Error(), http.StatusBadGateway)
		},
	}
	rp.ServeHTTP(w, r)

	ev.Duration = time.Since(start).Milliseconds()
	p.Log.Add(ev)
	slog.Info("call", "server", srv.Name, "http", r.Method, "method", method, "tool", tool, "status", ev.Status, "ms", ev.Duration)
}

// rebase makes Location absolute. A relative one would resolve against
// CoatCheck's own API, so only targets on the upstream's origin are relayed.
func rebase(resp *http.Response, upstream *url.URL) error {
	location := resp.Header.Get("Location")
	if location == "" {
		return nil
	}
	target, err := resp.Request.URL.Parse(location)
	if err != nil || target.Scheme != upstream.Scheme || target.Host != upstream.Host {
		return errors.New("redirect leaves the upstream")
	}
	resp.Header.Set("Location", target.String())
	return nil
}

type tokenTransport struct {
	proxy  *Proxy
	server string
	origin string
}

func (t *tokenTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	src, err := t.proxy.Auth.TokenSource(req.Context(), t.server, t.origin)
	if errors.Is(err, auth.ErrSignedOut) {
		return nil, errSignIn
	}
	if err != nil {
		return nil, errors.New("credential store unavailable")
	}
	if src == nil {
		return t.send(req)
	}
	tok, err := src.Token()
	if err != nil {
		return nil, refreshFailed(err)
	}
	resp, err := t.send(signed(req, tok))
	if err != nil || resp.StatusCode != http.StatusUnauthorized {
		return resp, err
	}
	// The server rejected a token before it expired, as when it was revoked.
	// Refresh it and send the request once more.
	resp.Body.Close()
	tok, err = src.Renew(tok)
	if err != nil {
		return nil, refreshFailed(err)
	}
	again := req.Clone(req.Context())
	if req.GetBody != nil {
		if again.Body, err = req.GetBody(); err != nil {
			return nil, err
		}
	}
	return t.send(signed(again, tok))
}

func (t *tokenTransport) send(req *http.Request) (*http.Response, error) {
	return auth.Guard{Listen: t.proxy.Config().Listen, Base: transport}.RoundTrip(req)
}

// signed is req with tok as its only credential.
func signed(req *http.Request, tok *oauth2.Token) *http.Request {
	req = req.Clone(req.Context())
	tok.SetAuthHeader(req)
	return req
}

func refreshFailed(err error) error {
	if errors.Is(err, auth.ErrSignedOut) {
		return errSignIn
	}
	// Token endpoint errors may echo credentials in their response bodies.
	var rejected *oauth2.RetrieveError
	if errors.As(err, &rejected) && rejected.ErrorCode == "temporarily_unavailable" {
		return errors.New("refresh upstream token: temporarily_unavailable")
	}
	return errors.New("refresh upstream token failed")
}
