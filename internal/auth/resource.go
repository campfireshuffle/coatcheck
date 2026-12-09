package auth

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"

	"golang.org/x/oauth2"
)

// withResource returns a client that adds the resource parameter (RFC 8707)
// to refresh-token requests, as the MCP authorization spec asks. Some servers
// refuse a refresh without it.
func withResource(client *http.Client, resource string) *http.Client {
	next := *client
	base := client.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	next.Transport = resourceTransport{base: base, resource: resource}
	return &next
}

type resourceTransport struct {
	base     http.RoundTripper
	resource string
}

func (t resourceTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != http.MethodPost || req.Body == nil || t.resource == "" ||
		!strings.HasPrefix(req.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
		return t.base.RoundTrip(req)
	}
	body, err := io.ReadAll(req.Body)
	req.Body.Close()
	if err != nil {
		return nil, err
	}
	form, err := url.ParseQuery(string(body))
	if err == nil && form.Get("grant_type") == "refresh_token" && !form.Has("resource") {
		form.Set("resource", t.resource)
		body = []byte(form.Encode())
	}
	req = req.Clone(req.Context())
	req.Body = io.NopCloser(bytes.NewReader(body))
	req.ContentLength = int64(len(body))
	req.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(body)), nil }
	return t.base.RoundTrip(req)
}

// refreshDetail describes a failed refresh without its token values.
func refreshDetail(err error) string {
	var re *oauth2.RetrieveError
	if errors.As(err, &re) && re.Response != nil {
		detail := re.Response.Status
		if re.ErrorCode != "" {
			detail += " " + re.ErrorCode
		}
		if re.ErrorDescription != "" {
			detail += ": " + re.ErrorDescription
		}
		return detail
	}
	return err.Error()
}
