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
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	if err != nil || len(body) > maxBody {
		http.Error(w, "coatcheck: request body too large", http.StatusRequestEntityTooLarge)
		return
	}
	start := time.Now()
	// The UI shares this origin, so upstream HTML must never run as a page here.
	w.Header().Set("Content-Security-Policy", "sandbox")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	status := 0

	rp := &httputil.ReverseProxy{
		FlushInterval: -1,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme, pr.Out.URL.Host = upstream.Scheme, upstream.Host
			pr.Out.URL.Path, pr.Out.URL.RawPath = upstream.Path, upstream.RawPath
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
			// NewRequest gives no body as Content-Length: 0, not chunked.
			whole, _ := http.NewRequest("", "", bytes.NewReader(body))
			pr.Out.Body, pr.Out.GetBody, pr.Out.ContentLength = whole.Body, whole.GetBody, whole.ContentLength
		},
		Transport: follower{client(&signer{p, srv}, upstream)},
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
			var why string
			why, status = explain(r.Context(), srv.Name, err)
			http.Error(w, why, status)
		},
	}
	rp.ServeHTTP(w, r)

	slog.Info("call", "server", srv.Name, "http", r.Method, "status", status, "ms", time.Since(start).Milliseconds())
}

// explain says why a call to the server name failed, and with what status.
// Never 401: that would make the harness start its own OAuth flow.
func explain(ctx context.Context, name string, err error) (string, int) {
	var ended *auth.Ended
	var inner *url.Error
	switch {
	// A call the daemon ended, as when it stops, says why; a harness that
	// hung up leaves the plain cancellation.
	case ctx.Err() != nil && context.Cause(ctx) != ctx.Err():
		return "coatcheck: " + context.Cause(ctx).Error(), http.StatusServiceUnavailable
	case errors.Is(err, errNoKey):
		return fmt.Sprintf("coatcheck: %s: needs an API key; next: coatcheck server edit --server %s --api-key", name, name), http.StatusServiceUnavailable
	case errors.Is(err, auth.ErrSignedOut):
		why := "not signed in"
		if errors.As(err, &ended) {
			why = ended.Why.Line()
		}
		return fmt.Sprintf("coatcheck: %s: %s; next: coatcheck sign-in --server %s", name, why, name), http.StatusServiceUnavailable
	// The client's error names the request URL, and with it the harness's query.
	case errors.As(err, &inner):
		err = inner.Err
	}
	return "coatcheck: " + name + ": upstream error: " + err.Error(), http.StatusBadGateway
}

// follower is a transport that follows redirects as its client does.
type follower struct{ *http.Client }

func (f follower) RoundTrip(req *http.Request) (*http.Response, error) { return f.Do(req) }

// client follows redirects on the upstream's origin through next, which
// signs each hop in. Any other redirect is answered as it came, for rebase.
func client(next http.RoundTripper, upstream *url.URL) *http.Client {
	return &http.Client{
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
}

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

// signer signs each of srv's requests in: with its API key when it has an
// api_key header, and with its OAuth sign-in otherwise, never both.
type signer struct {
	*Proxy
	srv *config.Server
}

func (s *signer) RoundTrip(req *http.Request) (*http.Response, error) {
	if s.srv.APIKey != "" {
		return s.withKey(req)
	}
	src, err := s.Auth.TokenSource(req.Context(), s.srv.ID, s.srv.URL)
	if errors.Is(err, auth.ErrSignedOut) {
		return nil, err
	}
	if err != nil {
		return nil, errors.New("credential store unavailable")
	}
	if src == nil {
		resp, err := s.send(req)
		if err != nil || resp.StatusCode != http.StatusUnauthorized {
			return resp, err
		}
		resp.Body.Close()
		if s.Refused != nil {
			s.Refused(s.srv.URL)
		}
		return nil, auth.ErrSignedOut
	}
	tok, err := src.Token()
	if err != nil {
		return nil, s.refreshFailed(err)
	}
	resp, err := s.withToken(req, src, tok)
	if err != nil || resp.StatusCode != http.StatusUnauthorized {
		return resp, err
	}
	// The server rejected a token before it expired, as when it was revoked.
	// Refresh it and send the request once more.
	renewed, err := src.Renew(tok)
	if errors.Is(err, auth.ErrRenewLater) {
		return resp, nil
	}
	resp.Body.Close()
	if err != nil {
		return nil, s.refreshFailed(err)
	}
	resp, err = s.withToken(req, src, renewed)
	if err == nil && resp.StatusCode == http.StatusUnauthorized {
		src.Reject(renewed)
	}
	return resp, err
}

// withKey sends req with the server's stored API key as the only value of
// its header. A 401 is the upstream's answer to that key: there is nothing
// to renew, so it goes to the harness as it is, without its challenge, as
// every answer goes.
func (s *signer) withKey(req *http.Request) (*http.Response, error) {
	key, err := s.Auth.APIKey(s.srv.ID, s.srv.URL)
	if err != nil {
		return nil, errors.New("credential store unavailable")
	}
	if key == "" {
		return nil, errNoKey
	}
	req = req.Clone(req.Context())
	req.Header.Set(s.srv.APIKey, s.srv.KeyValue(key))
	return s.send(req)
}

// withToken sends req, its body whole, with tok as its only credential, and
// tells src when the server took it. A 403 may ask CoatCheck's sign-in for
// a step-up.
func (s *signer) withToken(req *http.Request, src auth.Source, tok *oauth2.Token) (*http.Response, error) {
	req = req.Clone(req.Context())
	if req.GetBody != nil {
		req.Body, _ = req.GetBody() // from memory, so it can't fail
	}
	tok.SetAuthHeader(req)
	resp, err := s.send(req)
	if err != nil || resp.StatusCode == http.StatusUnauthorized {
		return resp, err
	}
	src.Accept(tok)
	if resp.StatusCode == http.StatusForbidden {
		s.Auth.StepUp(s.srv.ID, src, resp.Header.Values("WWW-Authenticate"))
	}
	return resp, nil
}

// send sends req upstream, unless it would reach CoatCheck itself.
func (p *Proxy) send(req *http.Request) (*http.Response, error) {
	return auth.Guard{Listen: p.Config().Listen, Base: transport}.RoundTrip(req)
}

func (s *signer) refreshFailed(err error) error {
	slog.Warn("refresh failed", "server", s.srv.Name, "detail", auth.RefreshDetail(err))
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
