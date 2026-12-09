// Package vault keeps OAuth sessions safe at rest.
//
// By default each session is a macOS Keychain item. After UseFiles, the
// Keychain holds one random key and each session is a file encrypted with it,
// so sessions of any size fit and the Keychain gains a single item.
//
// go-keyring drives /usr/bin/security, so Keychain access rules point at
// Apple's binary and survive CoatCheck upgrades without new prompts.
package vault

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"strconv"
	"strings"

	"github.com/zalando/go-keyring"
	"golang.org/x/oauth2"
)

const service = "coatcheck"

// Session is everything needed to refresh a token without signing in again.
type Session struct {
	ResourceOrigin string `json:"resource_origin"`
	// Resource is the server URL the token was issued for, sent again when
	// the token is refreshed (RFC 8707). Older sessions leave it empty.
	Resource     string           `json:"resource,omitempty"`
	ClientID     string           `json:"client_id"`
	ClientSecret string           `json:"client_secret,omitempty"`
	AuthURL      string           `json:"auth_url"`
	TokenURL     string           `json:"token_url"`
	AuthStyle    oauth2.AuthStyle `json:"auth_style"`
	RedirectURL  string           `json:"redirect_url"`
	Scopes       []string         `json:"scopes,omitempty"`
	Token        *oauth2.Token    `json:"token"`
}

func (s *Session) Config() *oauth2.Config {
	return &oauth2.Config{
		ClientID:     s.ClientID,
		ClientSecret: s.ClientSecret,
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
		ClientID:     cfg.ClientID,
		ClientSecret: cfg.ClientSecret,
		AuthURL:      cfg.Endpoint.AuthURL,
		TokenURL:     cfg.Endpoint.TokenURL,
		AuthStyle:    cfg.Endpoint.AuthStyle,
		RedirectURL:  cfg.RedirectURL,
		Scopes:       cfg.Scopes,
		Token:        tok,
	}
}

// Load returns the stored session for key, or nil if there is none.
func Load(key string) (*Session, error) {
	raw, err := get(key)
	if errors.Is(err, keyring.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var s Session
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		return nil, err
	}
	if s.Token == nil || s.Token.AccessToken == "" {
		return nil, errors.New("stored session has no access token")
	}
	return &s, nil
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

func Save(key string, s *Session) error {
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return set(key, string(raw))
}

func Delete(key string) error {
	err := remove(key)
	if errors.Is(err, keyring.ErrNotFound) {
		return nil
	}
	return err
}

// NewID returns a random ID for a new session.
func NewID() string {
	b := make([]byte, 16)
	rand.Read(b)
	return hex.EncodeToString(b)
}
