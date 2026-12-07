// Package proxy forwards /{server}/{account}/mcp to the upstream server,
// unchanged except for the Authorization header.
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

type Proxy struct {
	Config func() *config.Config
	Auth   *auth.Manager
	Log    *activity.Log
}

// Key identifies an account on a server.
func Key(server, account string) string { return server + "/" + account }

func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	serverName, account := r.PathValue("server"), r.PathValue("account")
	srv := p.Config().Server(serverName, account)
	if srv == nil {
		http.Error(w, fmt.Sprintf("coatcheck: no server %s/%s", serverName, account), http.StatusNotFound)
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
	method, tool := activity.Peek(body)
	key := Key(serverName, account)
	start := time.Now()
	ev := activity.Event{Time: start, Account: account, Server: serverName, HTTP: r.Method, Method: method, Tool: tool}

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
			pr.Out.Body = io.NopCloser(bytes.NewReader(body))
			pr.Out.ContentLength = int64(len(body))
		},
		Transport: &tokenTransport{proxy: p, key: key, origin: upstream.Scheme + "://" + upstream.Host},
		ModifyResponse: func(resp *http.Response) error {
			if resp.StatusCode == http.StatusUnauthorized {
				resp.Body.Close()
				return errSignIn
			}
			ev.Status = resp.StatusCode
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if errors.Is(err, errSignIn) {
				// Not 401: that would make the harness start its own OAuth flow.
				ev.Status = http.StatusServiceUnavailable
				ev.Error = "sign-in needed"
				http.Error(w, fmt.Sprintf("coatcheck: sign in first: coatcheck login %s", key), http.StatusServiceUnavailable)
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
	slog.Info("call", "target", key, "http", r.Method, "method", method, "tool", tool, "status", ev.Status, "ms", ev.Duration)
}

type tokenTransport struct {
	proxy  *Proxy
	key    string
	origin string
}

func (t *tokenTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	src, err := t.proxy.Auth.TokenSource(req.Context(), t.key, t.origin)
	if errors.Is(err, auth.ErrSignedOut) {
		return nil, errSignIn
	}
	if err != nil {
		return nil, err
	}
	if src != nil {
		tok, err := src.Token()
		if err != nil {
			var rejected *oauth2.RetrieveError
			if errors.As(err, &rejected) && rejected.ErrorCode == "invalid_grant" {
				return nil, errSignIn
			}
			return nil, fmt.Errorf("refresh upstream token: %w", err)
		}
		tok.SetAuthHeader(req)
	}
	return http.DefaultTransport.RoundTrip(req)
}
