// Package vault keeps OAuth sessions safe at rest: one file per server,
// encrypted with a random key that the macOS Keychain holds, so sessions of
// any size fit and the Keychain holds a single item.
//
// go-keyring drives /usr/bin/security, so Keychain access rules point at
// Apple's binary and survive CoatCheck upgrades without new prompts.
package vault

import (
	"net"
	"net/url"
	"strconv"
	"strings"

	"golang.org/x/oauth2"
)

const service = "coatcheck"

// Session is everything needed to refresh a token without signing in again,
// but a client secret the user typed: a refresh reads that from the secret
// store, so a secret cleared or changed there is never sent from here.
type Session struct {
	ResourceOrigin string `json:"resource_origin"`
	// Resource is the server URL the token was issued for, sent again when
	// the token is refreshed (RFC 8707).
	Resource string `json:"resource"`
	ClientID string `json:"client_id"`
	// Issuer is the authorization server the sign-in is with: a client
	// secret bound to another one is not sent on a refresh.
	Issuer      string           `json:"issuer,omitempty"`
	AuthURL     string           `json:"auth_url"`
	TokenURL    string           `json:"token_url"`
	AuthStyle   oauth2.AuthStyle `json:"auth_style"`
	RedirectURL string           `json:"redirect_url"`
	Scopes      []string         `json:"scopes,omitempty"`
	Token       *oauth2.Token    `json:"token"`
	// RegisteredClientSecret is the client secret dynamic registration
	// issued with ClientID (RFC 7591 §3.2.1): the sign-in's, gone with it.
	RegisteredClientSecret string `json:"registered_client_secret,omitempty"`
	// Preregistered says the sign-in used the server's configured client_id
	// (MCP 2025-11-25, "Client Registration Approaches"), not a client ID
	// metadata document or a registration, whose ClientID says which.
	Preregistered bool `json:"preregistered,omitempty"`
	// Refused says why the sign-in ended, as when its refresh was refused.
	// The token is not used again until a sign-in replaces the file.
	Refused *Refusal `json:"refused,omitempty"`
}

// Refusal is why a saved sign-in ended: one plain line and the step.
type Refusal struct {
	Cause  string `json:"cause"`
	Detail string `json:"detail,omitempty"`
}

func (s *Session) Config() *oauth2.Config {
	return &oauth2.Config{
		ClientID: s.ClientID,
		Endpoint: oauth2.Endpoint{
			AuthURL:   s.AuthURL,
			TokenURL:  s.TokenURL,
			AuthStyle: s.AuthStyle,
		},
		RedirectURL: s.RedirectURL,
		Scopes:      s.Scopes,
	}
}

func NewSession(cfg *oauth2.Config, tok *oauth2.Token) *Session {
	return &Session{
		ClientID:    cfg.ClientID,
		AuthURL:     cfg.Endpoint.AuthURL,
		TokenURL:    cfg.Endpoint.TokenURL,
		AuthStyle:   cfg.Endpoint.AuthStyle,
		RedirectURL: cfg.RedirectURL,
		Scopes:      cfg.Scopes,
		Token:       tok,
	}
}

// Origin identifies the only resource origin allowed to receive a session's token.
func Origin(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return ""
	}
	port := u.Port()
	if port == "" {
		if u.Scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	number, err := strconv.ParseUint(port, 10, 16)
	if err != nil || number == 0 {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if ip := net.ParseIP(host); ip != nil {
		host = ip.String()
	}
	return u.Scheme + "://" + net.JoinHostPort(host, strconv.FormatUint(number, 10))
}
