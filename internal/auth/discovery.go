package auth

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"

	mcpauth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/oauthex"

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

// The causes of a sign-in that needs a field of the server's config first,
// which status names.
const (
	NeedsClientID    = "server needs a client ID"
	NoSignInMetadata = "publishes no sign-in metadata"
)

// needsClientID is a sign-in that no registration method the spec names can
// start: no client_id in the config, and an authorization server that takes
// neither a client metadata document nor a registration.
func needsClientID(server string) *Error {
	return &Error{Cause: NeedsClientID, Detail: "next: coatcheck server edit --server " + server + " --client-id ID"}
}

// noSignInMetadata is a server that publishes no protected resource
// metadata, with no authorization_server configured: the spec's other
// choice is to abort.
func noSignInMetadata(server string) *Error {
	return &Error{Cause: NoSignInMetadata, Detail: "next: coatcheck server edit --server " + server + " --authorization-server URL"}
}

var (
	noAuthorizationServer = &Error{Cause: "names no authorization server", Detail: "its protected resource metadata lists none"}
	noServerMetadata      = &Error{Cause: "authorization server publishes no metadata"}
)

// metadata is what discovery found before a sign-in, which the SDK's flow
// then reads: one per sign-in, never kept.
type metadata struct {
	// server is the authorization server's metadata.
	server *oauthex.AuthServerMeta
	// openID says the authorization server publishes OpenID Connect discovery metadata.
	openID bool
	// published says the server publishes protected resource metadata, so
	// a configured authorization server is not used.
	published bool
}

// discover reads what a sign-in to serverURL starts from (MCP 2025-11-25,
// "Authorization Server Discovery"): the protected resource metadata, from
// the challenge's resource_metadata URL when it names one, and otherwise
// from the path-aware, then the root, well-known URL (RFC 9728); its first
// authorization server, or, when the metadata was not found (404 Not Found
// at the challenged URL, or at the root well-known URL), the configured one
// (the spec's "Root metadata not found → Abort or use pre-configured
// values"); and that server's metadata, in the spec's order of RFC 8414
// and OpenID Connect URLs. Metadata that failed to read any other way ends
// the sign-in with that cause. Without the metadata and a configured server,
// or without the authorization server's metadata, it refuses: nothing
// stands in for either.
func discover(ctx context.Context, web *http.Client, read *snapshot, serverURL, challenged string, client Client) (metadata, error) {
	var found metadata
	metadataURL, resource, err := protectedResource(ctx, web, serverURL, challenged)
	if err != nil {
		return found, err
	}
	issuer := client.AuthorizationServer
	switch {
	case resource != nil && len(resource.AuthorizationServers) == 0:
		return found, noAuthorizationServer
	case resource != nil:
		issuer = resource.AuthorizationServers[0]
		found.published = true
		// The SDK compares the resource byte by byte: it reads the matched one.
		read.set(metadataURL, resource)
	case issuer == "":
		return found, noSignInMetadata(client.Server)
	default:
		// The spec's "pre-configured values": the SDK, which reads the
		// path-aware well-known URL next, finds them there.
		read.set(resourceMetadataURLs(serverURL, "")[0].metadata, oauthex.ProtectedResourceMetadata{Resource: serverURL, AuthorizationServers: []string{issuer}})
	}
	server, err := mcpauth.GetAuthServerMetadata(ctx, issuer, web)
	switch {
	case err != nil:
		return found, err
	case server == nil:
		return found, noServerMetadata
	}
	found.server = server
	for _, u := range openIDURLs(issuer) {
		if meta, err := oauthex.GetAuthServerMeta(ctx, u, issuer, web); err == nil && meta != nil {
			found.openID = true
			break
		}
	}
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
		return []candidate{{challenged, serverURL}}
	}
	u, err := url.Parse(serverURL)
	if err != nil {
		return nil
	}
	path, root := *u, url.URL{Scheme: u.Scheme, Host: u.Host}
	path.Path, path.RawPath = "/.well-known/oauth-protected-resource/"+strings.TrimLeft(u.Path, "/"), ""
	rootMetadata := root
	rootMetadata.Path = "/.well-known/oauth-protected-resource"
	return []candidate{{path.String(), serverURL}, {rootMetadata.String(), root.String()}}
}

// protectedResource reads serverURL's protected resource metadata from the
// first of its URLs that has it, and returns that URL. The path-aware
// well-known URL moves on to the root however it fails. The last URL, the
// challenged one alone if the challenge names one, decides: a 404 Not
// Found there means the server publishes none, and the error is nil; any
// other failure ends discovery with its cause. The resource may be
// published with its scheme and host in uppercase; the metadata returned
// names serverURL's own form.
func protectedResource(ctx context.Context, client *http.Client, serverURL, challenged string) (string, *oauthex.ProtectedResourceMetadata, error) {
	last := &lastAnswer{base: cmp.Or[http.RoundTripper](client.Transport, http.DefaultTransport)}
	reading := *client
	reading.Transport = last
	candidates := resourceMetadataURLs(serverURL, challenged)
	for i, c := range candidates {
		last.resource = c.resource
		found, err := oauthex.GetProtectedResourceMetadata(ctx, c.metadata, c.resource, &reading)
		switch {
		case err == nil && found != nil:
			return c.metadata, found, nil
		case i < len(candidates)-1:
		case last.err != nil || last.status != http.StatusNotFound:
			return "", nil, unreadable(c.metadata, last)
		}
	}
	return "", nil, nil
}

// lastAnswer remembers how its last request was answered: a status, or
// the error it failed with. Metadata for resource passes through naming it
// exactly as resource does.
type lastAnswer struct {
	base     http.RoundTripper
	resource string
	status   int
	err      error
}

func (l *lastAnswer) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := l.base.RoundTrip(req)
	l.status, l.err = 0, err
	if err == nil {
		l.status = resp.StatusCode
	}
	if l.status == http.StatusOK {
		// The SDK reads at most 1 MiB; it meets a read's error itself.
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body = struct {
			io.Reader
			io.Closer
		}{io.MultiReader(bytes.NewReader(named(body, l.resource)), resp.Body), resp.Body}
	}
	return resp, err
}

// named is a metadata document with its resource written as resource is,
// when the two differ only in the case of their scheme and host (MCP
// 2025-11-25, "Canonical Server URI": "implementations SHOULD accept
// uppercase scheme and host components"). Any other document is unchanged.
func named(document []byte, resource string) []byte {
	var fields map[string]json.RawMessage
	var published string
	if json.Unmarshal(document, &fields) != nil || json.Unmarshal(fields["resource"], &published) != nil ||
		published == resource || config.CanonicalURL(published) != config.CanonicalURL(resource) {
		return document
	}
	fields["resource"], _ = json.Marshal(resource)
	document, _ = json.Marshal(fields)
	return document
}

// unreadable says why the protected resource metadata at metadataURL,
// which got last, could not be used. It names no query.
func unreadable(metadataURL string, last *lastAnswer) error {
	what := "GET " + metadataURL
	if u, err := url.Parse(metadataURL); err == nil {
		what = "GET " + u.Host + u.Path
	}
	switch {
	case last.err != nil:
		return failure(last.err, what)
	case last.status != http.StatusOK:
		return &Error{Cause: "sign-in metadata unavailable", Detail: fmt.Sprintf("%s: HTTP %d", what, last.status)}
	}
	return &Error{Cause: "sign-in metadata refused", Detail: what + ": not protected resource metadata for this server"}
}

// unchallenged is the URL of the protected resource metadata that
// serverURL, which answered without a challenge, publishes at its
// well-known URLs, or "" if it publishes none that names an authorization
// server. Such a server may answer initialize and refuse every call.
func unchallenged(ctx context.Context, client *http.Client, serverURL string) string {
	metadataURL, found, _ := protectedResource(ctx, client, serverURL, "")
	if found == nil || len(found.AuthorizationServers) == 0 {
		return ""
	}
	return metadataURL
}

// openIDURLs are where an issuer publishes OpenID Connect discovery
// metadata: appended to its path (OpenID Connect Discovery 1.0 §4), or
// inserted before it (RFC 8414 §5).
func openIDURLs(issuer string) []string {
	u, err := url.Parse(issuer)
	if err != nil {
		return nil
	}
	path := strings.Trim(u.Path, "/")
	u.RawPath = ""
	if path == "" {
		u.Path = "/.well-known/openid-configuration"
		return []string{u.String()}
	}
	inserted, appended := *u, *u
	inserted.Path = "/.well-known/openid-configuration/" + path
	appended.Path = "/" + path + "/.well-known/openid-configuration"
	return []string{appended.String(), inserted.String()}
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
	case stepUp != nil && granted != nil:
		base = granted
	}
	asked := union(base, stepUp)
	if len(asked) > 0 && found.refreshes() && !slices.Contains(asked, offlineAccess) {
		asked = append(asked, offlineAccess)
	}
	return asked
}

// union is a's scopes, then b's that a lacks.
func union(a, b []string) []string {
	all := slices.Clone(a)
	for _, scope := range b {
		if !slices.Contains(all, scope) {
			all = append(all, scope)
		}
	}
	return all
}

// snapshot answers each metadata GET of one sign-in the way it was first
// answered, so the SDK's flow reads the documents discovery read, and no
// later answer (another authorization server, or none) changes what it
// signs in to. Once sealed, after discovery, it is the only source of
// metadata: a GET discovery did not make is refused, so the SDK never
// reads a document CoatCheck did not choose, nor falls back to the
// 2025-03-26 defaults it takes when a read fails (the server's origin as
// the authorization server, default endpoints); after a refusal, every
// request is. Other requests go to base.
//
// Lifetime: answers is set by the sign-in's first read of each URL, or by
// set; nothing invalidates it during the sign-in. seal stops new reads,
// and a refusal stops every request, until the sign-in ends; forget then
// deletes it all, after which the refreshes that share its client pass
// straight through.
type snapshot struct {
	base    http.RoundTripper
	mu      sync.Mutex
	answers map[string]*answer
	sealed  bool
	refused string // the first GET refused, as host and path
}

var errNotDiscovered = errors.New("metadata discovery did not read")

// answer is a GET's response, or the error it failed with.
type answer struct {
	status int
	header http.Header
	body   []byte
	err    error
}

func newSnapshot(base http.RoundTripper) *snapshot {
	return &snapshot{base: base, answers: map[string]*answer{}}
}

func (s *snapshot) RoundTrip(req *http.Request) (*http.Response, error) {
	key := req.URL.String()
	s.mu.Lock()
	known, open := s.answers[key], s.answers != nil
	switch {
	case open && s.refused == "" && s.sealed && known == nil && req.Method == http.MethodGet:
		s.refused = req.URL.Host + req.URL.Path
		fallthrough
	case open && s.refused != "":
		s.mu.Unlock()
		if req.Body != nil {
			req.Body.Close()
		}
		return nil, errNotDiscovered
	}
	s.mu.Unlock()
	if req.Method != http.MethodGet {
		return s.base.RoundTrip(req)
	}
	if known != nil {
		return known.response(req)
	}
	resp, err := s.base.RoundTrip(req)
	if !open {
		return resp, err
	}
	got := &answer{err: err}
	if err == nil {
		got.status, got.header = resp.StatusCode, resp.Header.Clone()
		// The SDK reads at most 1 MiB of a metadata document.
		got.body, got.err = io.ReadAll(io.LimitReader(resp.Body, 1<<20+1))
		resp.Body.Close()
	}
	s.mu.Lock()
	if s.answers != nil {
		s.answers[key] = got
	}
	s.mu.Unlock()
	return got.response(req)
}

// set makes document the answer at metadataURL.
func (s *snapshot) set(metadataURL string, document any) {
	if u, err := url.Parse(metadataURL); err == nil {
		metadataURL = u.String() // as RoundTrip keys it
	}
	body, _ := json.Marshal(document)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.answers[metadataURL] = &answer{status: http.StatusOK, header: http.Header{"Content-Type": {"application/json"}}, body: body}
}

// seal makes the snapshot the only source of metadata: discovery is done.
func (s *snapshot) seal() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sealed = true
}

// refusal is the first GET refused since seal, as host and path, or "".
func (s *snapshot) refusal() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.refused
}

// forget ends the snapshot: every request then goes to base.
func (s *snapshot) forget() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.answers = nil
}

func (a *answer) response(req *http.Request) (*http.Response, error) {
	if a.err != nil {
		return nil, a.err
	}
	return &http.Response{StatusCode: a.status, Status: http.StatusText(a.status), Header: a.header.Clone(), Body: io.NopCloser(bytes.NewReader(a.body)),
		ContentLength: int64(len(a.body)), Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1, Request: req}, nil
}
