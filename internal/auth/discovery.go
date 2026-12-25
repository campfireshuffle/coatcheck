package auth

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"

	"github.com/campfireshuffle/coatcheck/internal/config"
)

// Client is how a server's config says to sign in to it.
type Client struct {
	// Server is the server's name, which a refusal's next step names.
	Server string
	// ID is a pre-registered OAuth client. "" lets the authorization server
	// take CoatCheck's client metadata document, or register a client.
	ID string
	// Scopes, when set, are asked for instead of the ones discovered.
	Scopes []string
	// AuthorizationServer is the issuer to sign in at when the server
	// publishes no protected resource metadata, and only then.
	AuthorizationServer string
}

// ClientMetadataURL is CoatCheck's OAuth client ID metadata document, its
// client_id at an authorization server that takes one.
const ClientMetadataURL = "https://campfireshuffle.github.io/coatcheck/client-metadata.json"

// clientMetadata is the document published at ClientMetadataURL, from
// docs/client-metadata.json; a test keeps the two the same. An
// authorization server redirects only to its redirect_uris, so a daemon
// whose redirect URL it lacks registers instead.
var clientMetadata = struct {
	ClientID string `json:"client_id"`
	oauthex.ClientRegistrationMetadata
}{
	ClientID: ClientMetadataURL,
	ClientRegistrationMetadata: oauthex.ClientRegistrationMetadata{
		ClientName:              "CoatCheck",
		ClientURI:               "https://github.com/campfireshuffle/coatcheck",
		LogoURI:                 "https://raw.githubusercontent.com/campfireshuffle/coatcheck/main/web/public/apple-touch-icon.png",
		RedirectURIs:            []string{"http://127.0.0.1:7777/oauth/callback", "http://localhost:7777/oauth/callback"},
		GrantTypes:              []string{"authorization_code", "refresh_token"},
		ResponseTypes:           []string{"code"},
		TokenEndpointAuthMethod: "none",
	},
}

// flow is the HTTP side of one check or sign-in, used by one goroutine. It
// remembers its last request, to say what failed.
//
// Discovery pins each metadata URL it read to the document it chose there,
// then seals the flow: the SDK's own metadata reads get those documents, so
// no later answer (another authorization server, or none) changes what it
// signs in to. A GET of any other URL is refused, and so is every request
// after it, so the SDK never reads a document CoatCheck did not choose, nor
// falls back to the 2025-03-26 defaults it takes when a read fails (the
// server's origin as the authorization server, default endpoints).
type flow struct {
	http.Client // sends through the flow
	base        http.RoundTripper
	resource    string // whose protected resource metadata is being read, or ""

	pins    map[string]any // by URL; nil where discovery found no metadata
	sealed  bool
	refused string // the first request refused since, as host and path

	last   string // the last request and its answer, without its query
	status int    // that answer's, or 0
	err    error  // the error it failed with
}

func (m *Manager) flow() *flow {
	f := &flow{base: m.client.Transport, pins: map[string]any{}}
	f.Client = http.Client{Timeout: m.client.Timeout, Transport: f}
	return f
}

var errNotDiscovered = errors.New("metadata discovery did not read")

func (f *flow) RoundTrip(req *http.Request) (*http.Response, error) {
	where := req.URL.Host + req.URL.Path
	if f.sealed {
		document, pinned := f.pins[req.URL.String()]
		switch get := req.Method == http.MethodGet; {
		case f.refused != "" || get && !pinned:
			f.refused = cmp.Or(f.refused, where)
			if req.Body != nil {
				req.Body.Close()
			}
			return nil, errNotDiscovered
		case get:
			// One pinned to nil reads "null", which the SDK takes for no metadata.
			f.last = "GET " + where + ": answer refused"
			body, _ := json.Marshal(document)
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
				Body: io.NopCloser(bytes.NewReader(body)), Request: req}, nil
		}
	}
	resp, err := f.base.RoundTrip(req)
	f.last, f.status, f.err = req.Method+" "+where, 0, err
	var op *net.OpError
	switch {
	case errors.As(err, &op):
		f.last += ": " + op.Error()
	case err != nil:
		f.last += ": failed"
	default:
		f.status = resp.StatusCode
		if f.status >= 400 {
			f.last += fmt.Sprintf(": HTTP %d", f.status)
			break
		}
		f.last += ": answer refused"
		if f.resource != "" {
			if cut := canonical(resp, f.resource); cut != nil {
				// A read that the context ends may only say its connection closed.
				f.err = cmp.Or(req.Context().Err(), cut)
			}
		}
	}
	return resp, err
}

// canonical rewrites the resource a metadata answer names as resource is
// written, when the two differ only in the case of their scheme and host
// (MCP 2025-11-25, "Canonical Server URI": "implementations SHOULD accept
// uppercase scheme and host components"): the SDK compares them byte by byte.
// It returns the error that cut the answer short, if one did; the SDK meets
// that error too, after what was read.
func canonical(resp *http.Response, resource string) error {
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20)) // as much as the SDK reads
	if named := gjson.GetBytes(body, "resource"); named.Type == gjson.String && config.CanonicalURL(named.Str) == config.CanonicalURL(resource) {
		body, _ = sjson.SetBytes(body, "resource", resource)
	}
	resp.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(body), resp.Body), resp.Body}
	return err
}

// probe sends serverURL an initialize without credentials. It returns nil if
// the server answers as MCP and needs no sign-in, and an *Error saying why
// it is unavailable if it does not. With ErrSignedOut or ErrSignInOffered,
// the request and response start a sign-in: the server's OAuth challenge,
// or, when it answers without asking for a token but publishes protected
// resource metadata that names an authorization server, a bare 401, from
// which that metadata is found. Such a server may refuse every other call.
func (f *flow) probe(ctx context.Context, serverURL string) (*http.Request, *http.Response, error) {
	const body = `{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"coatcheck","version":"0"}}}`
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, serverURL, strings.NewReader(body))
	if err != nil {
		return nil, nil, &Error{Cause: "invalid server URL"}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := f.Do(req)
	if err != nil {
		return nil, nil, failure(err, "")
	}
	if challenged(resp) {
		return req, resp, ErrSignedOut
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return nil, nil, &Error{Cause: fmt.Sprintf("server returned %d", resp.StatusCode)}
	}
	if !initialized(resp) {
		return nil, nil, &Error{Cause: "not an MCP server", Detail: resp.Header.Get("Content-Type")}
	}
	if found, _ := f.protectedResource(ctx, serverURL, ""); found != nil && len(found.AuthorizationServers) > 0 {
		return req, &http.Response{StatusCode: http.StatusUnauthorized, Header: http.Header{}, Body: http.NoBody}, ErrSignInOffered
	}
	return nil, nil, nil
}

// Check probes serverURL: see probe for what its answers mean.
func (m *Manager) Check(ctx context.Context, serverURL string) error {
	_, resp, err := m.flow().probe(ctx, serverURL)
	if resp != nil {
		resp.Body.Close()
	}
	return err
}

func challenged(resp *http.Response) bool {
	challenges, _ := oauthex.ParseWWWAuthenticate(resp.Header.Values("WWW-Authenticate"))
	bearer := slices.ContainsFunc(challenges, func(c oauthex.Challenge) bool { return c.Scheme == "bearer" })
	// Servers before 2025-06-18 announce OAuth only through well-known metadata.
	return resp.StatusCode == http.StatusUnauthorized && (bearer || len(challenges) == 0) ||
		resp.StatusCode == http.StatusForbidden && bearer
}

// initialized reports whether resp answers initialize as JSON-RPC, directly
// or as the first event of a stream.
func initialized(resp *http.Response) bool {
	var body io.Reader = io.LimitReader(resp.Body, 1<<20)
	if mediaType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); mediaType == "text/event-stream" {
		lines := bufio.NewScanner(body)
		for lines.Scan() {
			if data, ok := strings.CutPrefix(lines.Text(), "data:"); ok {
				body = strings.NewReader(data)
				break
			}
		}
	}
	var msg struct {
		JSONRPC string          `json:"jsonrpc"`
		Result  json.RawMessage `json:"result"`
	}
	return json.NewDecoder(body).Decode(&msg) == nil && msg.JSONRPC == "2.0" && len(msg.Result) > 0
}

// metadata is what discovery found before a sign-in: one per sign-in, never kept.
type metadata struct {
	server *oauthex.AuthServerMeta
	// resource is what the sign-in asks for a token for (RFC 8707).
	resource string
	// openID says the authorization server publishes OpenID Connect discovery metadata.
	openID bool
	// published says the server publishes protected resource metadata, so
	// a configured authorization server is not used.
	published bool
}

// discover reads what a sign-in to serverURL starts from (MCP 2025-11-25,
// "Authorization Server Discovery"), and seals the flow: the protected
// resource metadata; its first authorization server, or, when the server
// publishes none, the configured one (the spec's "Root metadata not found →
// Abort or use pre-configured values"); and that server's metadata, in the
// spec's order of RFC 8414 and OpenID Connect URLs. Without the metadata
// and a configured server, or without the authorization server's metadata,
// it refuses: nothing stands in for either.
func (f *flow) discover(ctx context.Context, serverURL, challenged string, client Client) (found metadata, err error) {
	resource, err := f.protectedResource(ctx, serverURL, challenged)
	switch {
	case err != nil:
		return found, err
	case resource != nil && len(resource.AuthorizationServers) == 0:
		return found, &Error{Cause: "names no authorization server", Detail: "its protected resource metadata lists none"}
	case resource == nil && client.AuthorizationServer == "":
		return found, needs(NoSignInMetadata, client, "--authorization-server URL")
	case resource == nil:
		// The SDK reads the path-aware well-known URL whatever the challenge
		// names, and finds the pre-configured values there.
		resource = &oauthex.ProtectedResourceMetadata{Resource: serverURL, AuthorizationServers: []string{client.AuthorizationServer}}
		f.pins[resourceMetadataURLs(serverURL, "")[0].metadata] = resource
	default:
		found.published = true
	}
	found.resource = resource.Resource
	issuer := resource.AuthorizationServers[0]
	urls := authorizationServerURLs(issuer)
	for i, u := range urls {
		meta, err := oauthex.GetAuthServerMeta(ctx, u, issuer, &f.Client)
		if err != nil && found.server == nil {
			return found, err
		}
		if meta == nil {
			continue
		}
		found.server = cmp.Or(found.server, meta)
		if found.openID = i > 0; found.openID {
			break
		}
	}
	if found.server == nil {
		return found, &Error{Cause: "authorization server publishes no metadata"}
	}
	f.pins[urls[0]] = found.server // the first the SDK reads
	f.sealed = true
	return found, nil
}

// candidate is a URL that may hold the protected resource metadata, and
// the resource the metadata found there must name.
type candidate struct{ metadata, resource string }

// resourceMetadataURLs are where serverURL's protected resource metadata
// may be (MCP 2025-11-25, "Protected Resource Metadata Discovery
// Requirements"): the challenge's resource_metadata URL when it names one,
// and otherwise the path-aware, then the root, well-known URL (RFC 9728
// §3.1), the order the SDK reads them in too.
func resourceMetadataURLs(serverURL, challenged string) []candidate {
	if challenged != "" {
		u, _ := url.Parse(challenged)               // protectedResource checked it
		return []candidate{{u.String(), serverURL}} // as a request writes it
	}
	const wellKnown = "/.well-known/oauth-protected-resource"
	u, _ := url.Parse(serverURL)
	root := url.URL{Scheme: u.Scheme, Host: u.Host}
	path := *u
	path.Path, path.RawPath = wellKnown+"/"+strings.TrimLeft(u.Path, "/"), ""
	return []candidate{{path.String(), serverURL}, {root.String() + wellKnown, root.String()}}
}

// protectedResource reads serverURL's protected resource metadata from the
// first of its URLs that has it. The path-aware well-known URL moves on to
// the root however it fails. The last URL, the challenged one alone if the
// challenge names one, decides: a 404 Not Found there means the server
// publishes none, which is nil with no error; any other failure ends
// discovery with its cause, as does a challenged URL that does not parse.
func (f *flow) protectedResource(ctx context.Context, serverURL, challenged string) (*oauthex.ProtectedResourceMetadata, error) {
	if _, err := url.Parse(challenged); err != nil {
		return nil, &Error{Cause: "sign-in metadata unavailable", Detail: "the challenge's resource_metadata is not a URL"}
	}
	defer func() { f.resource = "" }()
	var at string
	var failed error // the SDK's: the client around the flow marks its own timeout there
	for _, c := range resourceMetadataURLs(serverURL, challenged) {
		at, f.resource, f.status, f.err = c.metadata, c.resource, 0, nil
		found, err := oauthex.GetProtectedResourceMetadata(ctx, c.metadata, c.resource, &f.Client)
		if err == nil {
			f.pins[c.metadata] = found
			return found, nil
		}
		failed = err
		f.pins[c.metadata] = nil
	}
	if u, err := url.Parse(at); err == nil {
		at = "GET " + u.Host + u.Path // the query may hold a key
	}
	switch {
	case f.err != nil:
		return nil, failure(errors.Join(f.err, failed), at)
	case f.status == http.StatusNotFound:
		return nil, nil
	case f.status != http.StatusOK:
		return nil, &Error{Cause: "sign-in metadata unavailable", Detail: fmt.Sprintf("%s: HTTP %d", at, f.status)}
	}
	return nil, &Error{Cause: "sign-in metadata refused", Detail: at + ": not protected resource metadata for this server"}
}

// authorizationServerURLs are where issuer publishes its metadata, in the
// order the spec and the SDK read them: as RFC 8414 says, then as OpenID
// Connect discovery metadata, inserted before the issuer's path (RFC 8414
// §5) or appended to it (OpenID Connect Discovery 1.0 §4).
func authorizationServerURLs(issuer string) []string {
	u, _ := url.Parse(issuer) // the SDK, or the config, checked it
	at := func(path string) string {
		next := *u
		next.Path, next.RawPath = path, ""
		return next.String()
	}
	const oauth, openID = "/.well-known/oauth-authorization-server", "/.well-known/openid-configuration"
	path := strings.Trim(u.Path, "/")
	if path == "" {
		return []string{at(oauth), at(openID)}
	}
	return []string{at(oauth + "/" + path), at(openID + "/" + path), at("/" + path + openID)}
}

// registers reports whether a sign-in without a client ID can start: the
// authorization server takes CoatCheck's client metadata document, when
// documented says it lists the daemon's redirect URL, or a registration.
func (found metadata) registers(documented bool) bool {
	return documented && found.server.ClientIDMetadataDocumentSupported || found.server.RegistrationEndpoint != ""
}

// refreshes reports whether to ask for offline_access: the authorization
// server advertises it, or is an OpenID provider, which issues refresh
// tokens for it with prompt=consent (OpenID Connect Core 1.0 §11).
func (found metadata) refreshes() bool {
	return found.openID || slices.Contains(found.server.ScopesSupported, offlineAccess)
}

const offlineAccess = "offline_access"

// scopes picks the scopes a sign-in asks for (MCP 2025-11-25, "Scope
// Selection Strategy" and "Step-Up Authorization Flow"): the configured
// ones, as they are; else, for a step-up, the ones the sign-in it adds to
// asked for (granted); else the discovered ones (the challenge's, else the
// protected resource's scopes_supported); else none: the scope parameter
// is left out. A step-up (stepUp not nil) adds the scopes its
// insufficient_scope challenges named. offline_access is added to a
// request that asks for something when the authorization server issues
// refresh tokens for it; discovered and configured scopes are asked for as
// they are, offline_access alone too (the challenge's are authoritative).
func scopes(configured, granted, stepUp, discovered []string, found metadata) []string {
	base := discovered
	switch {
	case len(configured) > 0:
		base = configured
	case stepUp != nil && len(granted) > 0:
		base = granted
	}
	asked := union(base, stepUp)
	if len(asked) > 0 && found.refreshes() && !slices.Contains(asked, offlineAccess) {
		asked = append(asked, offlineAccess)
	}
	return asked
}

// union is a's scopes, then b's that a lacks. It is never nil.
func union(a, b []string) []string {
	all := append([]string{}, a...)
	for _, scope := range b {
		if !slices.Contains(all, scope) {
			all = append(all, scope)
		}
	}
	return all
}
